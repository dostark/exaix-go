package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	pass1BaseSHA      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	pass1CandidateSHA = "dddddddddddddddddddddddddddddddddddddddd"
	pass1Image        = "docker.io/library/golang@sha256:" +
		"1111111111111111111111111111111111111111111111111111111111111111"
	pass1BaseSource = "package main\nfunc main() { println(\"base\") }\n"
	pass1BaseTest   = "package pkg\nfunc TestA(t *testing.T) {}\n"
)

func pass1RunConfig() schemas.RunCommandConfig {
	return schemas.RunCommandConfig{
		Enabled: true, Image: pass1Image, TimeoutMS: 120000, StallTimeoutMS: 30000,
		MaxOutputBytes: 1 << 20, MemoryLimit: "2g", CPULimit: "2.0", PIDsLimit: 64,
		TmpfsLimit: "256m", WorkDiskLimit: "1g",
	}
}

func pass1Entry(t *testing.T, path, body string) (entry l0.TreeEntry, raw []byte) {
	t.Helper()
	raw = []byte(body)
	oid, err := l0.BlobOID(l0.GitObjectFormatSHA1, raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	entry = l0.TreeEntry{
		Path: path, Kind: l0.TreeEntryKindFile, Mode: 0o100644,
		Size: int64(len(raw)), GitOID: oid, SHA256: leaf.Digest(hex.EncodeToString(sum[:])),
	}
	return entry, raw
}

func pass1Manifest(t *testing.T, files map[string]string) l0.TreeManifest {
	t.Helper()
	entries := make([]l0.TreeEntry, 0, len(files))
	for path, body := range files {
		entry, _ := pass1Entry(t, path, body)
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(left, right l0.TreeEntry) int {
		return strings.Compare(left.Path, right.Path)
	})
	return l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1, Entries: entries}
}

type pass1FakeBroker struct {
	base          l0.BaseExport
	candidate     l0.BaseExport
	content       map[l0.GitOID]map[string]string
	mergeErr      error
	mergeCalls    []broker.LocalMergeRequest
	mergedBaseRef l0.GitOID
}

func (b *pass1FakeBroker) ExportBase(
	ctx context.Context, _ broker.PortalRef, commit l0.GitOID, sink broker.BaseTreeSink,
) (l0.BaseExport, error) {
	var export l0.BaseExport
	switch commit {
	case l0.GitOID(pass1BaseSHA):
		export = b.base
	case l0.GitOID(pass1CandidateSHA):
		export = b.candidate
	default:
		return l0.BaseExport{}, broker.ErrExportFailed
	}
	files := b.content[commit]
	for _, entry := range export.Manifest.Entries {
		body := files[entry.Path]
		if err := sink.WriteEntry(ctx, entry, func(emit func([]byte) error) error {
			return emit([]byte(body))
		}); err != nil {
			return l0.BaseExport{}, err
		}
	}
	return export, nil
}

func (b *pass1FakeBroker) MergeLocal(
	_ context.Context, req broker.LocalMergeRequest,
) (broker.LocalMergeResult, error) {
	b.mergeCalls = append(b.mergeCalls, req)
	if b.mergeErr != nil {
		return broker.LocalMergeResult{}, b.mergeErr
	}
	b.mergedBaseRef = req.Candidate
	return broker.LocalMergeResult{TargetRef: "refs/heads/" + req.BaseRef, Commit: req.Candidate}, nil
}

type pass1CaptureSink struct {
	tree *pass1FakeTree
}

func (s pass1CaptureSink) WriteEntry(
	_ context.Context, entry l0.TreeEntry, content func(func([]byte) error) error,
) error {
	if entry.Kind != l0.TreeEntryKindFile {
		return nil
	}
	var data []byte
	if err := content(func(chunk []byte) error {
		data = append(data, chunk...)
		return nil
	}); err != nil {
		return err
	}
	if s.tree.contents == nil {
		s.tree.contents = map[string]string{}
	}
	s.tree.contents[entry.Path] = string(data)
	return nil
}

type pass1FakeTree struct {
	mu            sync.Mutex
	contents      map[string]string
	baseRestored  []string
	released      bool
	releaseCalls  int
	candidateRuns int
	baseRuns      int
}

func (t *pass1FakeTree) WorkRoot() string { return "/validation/work" }
func (t *pass1FakeTree) WorkDir() string  { return "/validation/work" }
func (t *pass1FakeTree) DepsRoot() string { return "/validation/deps" }
func (t *pass1FakeTree) DepsDir() string  { return "/validation/deps" }
func (t *pass1FakeTree) CandidateSink() broker.BaseTreeSink {
	t.mu.Lock()
	t.candidateRuns++
	t.mu.Unlock()
	return pass1CaptureSink{tree: t}
}

func (t *pass1FakeTree) BaseSink() broker.BaseTreeSink {
	t.mu.Lock()
	t.baseRuns++
	t.mu.Unlock()
	return pass1OverwriteSink{tree: t}
}

func (t *pass1FakeTree) Release() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.released = true
	t.releaseCalls++
	return nil
}

func (t *pass1FakeTree) content(path string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.contents[path]
}

type pass1OverwriteSink struct {
	tree *pass1FakeTree
}

func (s pass1OverwriteSink) WriteEntry(
	_ context.Context, entry l0.TreeEntry, content func(func([]byte) error) error,
) error {
	if entry.Kind != l0.TreeEntryKindFile {
		return nil
	}
	var data []byte
	if err := content(func(chunk []byte) error {
		data = append(data, chunk...)
		return nil
	}); err != nil {
		return err
	}
	s.tree.mu.Lock()
	defer s.tree.mu.Unlock()
	if s.tree.contents == nil {
		s.tree.contents = map[string]string{}
	}
	s.tree.contents[entry.Path] = string(data)
	s.tree.baseRestored = append(s.tree.baseRestored, entry.Path)
	return nil
}

type pass1FakeReceipts struct {
	receipt l1.EffectIntentReceipt
	found   bool
	err     error
}

func (r pass1FakeReceipts) EffectIntentReceipt(
	context.Context, leaf.RunID, leaf.EffectID,
) (l1.EffectIntentReceipt, bool, error) {
	return r.receipt, r.found, r.err
}

type pass1FakeTrees struct {
	tree  *pass1FakeTree
	calls int
	id    string
}

func (f *pass1FakeTrees) PrepareValidationTree(
	_ context.Context, id string,
) (daemon.ValidationTree, error) {
	f.calls++
	f.id = id
	if f.tree == nil {
		f.tree = &pass1FakeTree{}
	}
	return f.tree, nil
}

type pass1FakeRunner struct {
	mu     sync.Mutex
	specs  []daemon.CommandRunSpec
	onRun  func(spec daemon.CommandRunSpec) (daemon.CommandRunResult, error)
	result daemon.CommandRunResult
	runErr error
	calls  int
}

func (r *pass1FakeRunner) RunCommand(
	_ context.Context, spec daemon.CommandRunSpec,
) (daemon.CommandRunResult, error) {
	r.mu.Lock()
	r.calls++
	r.specs = append(r.specs, spec)
	fn := r.onRun
	result, runErr := r.result, r.runErr
	r.mu.Unlock()
	if fn != nil {
		return fn(spec)
	}
	return result, runErr
}

type pass1Fixture struct {
	f         *planFixture
	state     *schedulerState
	progress  *schedulerProgress
	executor  *schedulerExecutor
	scheduler *daemon.StepScheduler
	broker    *pass1FakeBroker
	trees     *pass1FakeTrees
	runner    *pass1FakeRunner
	commit    l0.GitOID
	treeOID   l0.GitOID
	receipt   l1.EffectIntentReceipt
	baseManif l0.TreeManifest
	candManif l0.TreeManifest
}

func newPass1Fixture(
	t *testing.T, candidateTests string, commit callCommitOptions,
) *pass1Fixture {
	t.Helper()
	baseFiles := map[string]string{"src/main.go": pass1BaseSource, "pkg/a_test.go": pass1BaseTest}
	candidateFiles := map[string]string{"src/main.go": pass1BaseSource, "pkg/a_test.go": pass1BaseTest}
	if candidateTests != "" {
		candidateFiles["pkg/a_test.go"] = candidateTests
	}
	if commit.source != "" {
		candidateFiles["src/main.go"] = commit.source
	}
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.repository = schemas.RunRepository{
			ID: "portal/" + planAlias, BaseRef: "main", BaseSHA: pass1BaseSHA,
		}
		s.plan = planWithTools("write_file")
	})
	f.config.set(func(snap *daemon.PlanningConfigSnapshot) {
		snap.Config.Tools.RunCommand = pass1RunConfig()
	})
	f.approved()
	f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateExecuting, f.planDigest))
	state := &schedulerState{
		runs: []leaf.RunID{planRunIDValue},
		events: map[leaf.RunID][]schemas.FactoryEvent{
			planRunIDValue: executingStateEvents(t, planRunIDValue, f.planDigest),
		},
	}
	progress := &schedulerProgress{progress: map[leaf.RunID]l1.StepProgress{
		planRunIDValue: {PendingStep: 1, PendingRound: 1},
	}}
	commitOID := l0.GitOID(pass1CandidateSHA)
	candManifest := pass1Manifest(t, candidateFiles)
	treeOID, err := l0.TreeObjectOID(candManifest)
	if err != nil {
		t.Fatal(err)
	}
	baseManifest := pass1Manifest(t, baseFiles)
	brokerFake := &pass1FakeBroker{
		base: l0.BaseExport{
			Commit: pass1BaseSHA, TreeOID: "base-tree",
			ObjectFormat: l0.GitObjectFormatSHA1, Manifest: baseManifest,
		},
		candidate: l0.BaseExport{
			Commit: commitOID, TreeOID: treeOID,
			ObjectFormat: l0.GitObjectFormatSHA1, Manifest: candManifest,
		},
		content: map[l0.GitOID]map[string]string{
			l0.GitOID(pass1BaseSHA): baseFiles, commitOID: candidateFiles,
		},
	}
	effectID, err := l1.EffectID(planRunIDValue, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	operationID, err := l1.OperationID(planRunIDValue, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	receipt := l1.EffectIntentReceipt{
		RowID: "row-1", Sequence: 1, HeadHash: strings.Repeat("e", 64),
		RunID: planRunIDValue, EffectID: effectID, OperationID: string(operationID),
		IntentDigest: leaf.Digest(strings.Repeat("d", 64)),
	}
	parks := newTestParkWriter(t, f)
	handoff := newTestHandoff(t, f, &handoffScanner{}, slog.New(slog.NewJSONHandler(f.logs, nil)))
	runtime := newFakeRuntime()
	portals := newExecutorPortals()
	git := &executorGitResolver{git: &executorPortalGit{format: l0.GitObjectFormatSHA1}}
	executor := &schedulerExecutor{onCall: func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
		return daemon.StepOutcome{
			Base:      brokerFake.base,
			Candidate: candManifest,
			Workspace: &fakeWorkspace{identity: daemon.AttemptIdentity{AttemptID: schedulerAttemptA}},
		}, nil
	}}
	executor.onCommit = func(context.Context, schedulerCommitCall) (daemon.CommitStepOutcome, error) {
		setProgress(progress, l1.StepProgress{
			Committed: 1, Round: 1, Head: string(commitOID), Tree: string(treeOID),
			PendingStep: 2, PendingRound: 1,
		})
		return daemon.CommitStepOutcome{
			Action: l0.EffectActionExecute, Commit: commitOID, Tree: treeOID, Round: 1,
			EffectStatus: leaf.EffectStatusSucceeded, ObservedResult: string(commitOID),
			IntentReceipt: receipt,
			Progress: l1.StepProgress{
				Committed: 1, Round: 1, Head: string(commitOID),
				Tree: string(treeOID), PendingStep: 2, PendingRound: 1,
			},
		}, nil
	}
	trees := &pass1FakeTrees{}
	runner := &pass1FakeRunner{result: daemon.CommandRunResult{ExitCode: 0}}
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Parks:            parks, State: state, Progress: progress,
		Handoff: handoff, Executor: executor, Runtime: runtime,
		Portals: portals, ActivePortals: portals, Git: git,
		Config: f.config.Current, Broker: brokerFake, ValidatorTrees: trees, CommandRunner: runner,
		Receipts: pass1FakeReceipts{receipt: receipt, found: true},
	})
	if err != nil {
		t.Fatalf("NewStepScheduler: %v", err)
	}
	return &pass1Fixture{
		f: f, state: state, progress: progress, executor: executor, scheduler: scheduler,
		broker: brokerFake, trees: trees, runner: runner, commit: commitOID, treeOID: treeOID,
		receipt: receipt, baseManif: baseManifest, candManif: candManifest,
	}
}

type callCommitOptions struct {
	source string
}

func (p *pass1Fixture) run(t *testing.T) {
	t.Helper()
	p.scheduler.Start(t.Context())
	if err := p.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	synctest.Wait()
	if err := p.scheduler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

//nolint:gocognit,gocyclo // The test checks tamper park, events, tree cleanup and zero merges together.
func TestPass1TamperParksAndBlocksMerge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "package pkg\n// weakened\n", callCommitOptions{})
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		escalation, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "tamper_rule"), schemas.DefaultLimits(),
		)
		if err != nil || escalation.Context != "tamper_rule" ||
			escalation.Kind != leaf.EscalationKindTamperDetected {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		rows := p.f.journal.rowsOf(daemon.EventTamperParked)
		if len(rows) != 1 {
			t.Fatalf("tamper rows = %d, want 1", len(rows))
		}
		payload := decodeRowPayload(t, rows[0])
		paths, ok := payload["paths"].([]any)
		if !ok || len(paths) != 1 || paths[0] != "pkg/a_test.go" {
			t.Fatalf("tamper paths = %v, want pkg/a_test.go", payload["paths"])
		}
		if len(p.broker.mergeCalls) != 0 {
			t.Fatalf("merge calls = %d, want none on tamper", len(p.broker.mergeCalls))
		}
		if p.runner.calls != 0 {
			t.Fatalf("validator calls = %d, want none on tamper", p.runner.calls)
		}
		if p.trees.calls != 0 || p.trees.tree != nil {
			t.Fatalf("tamper prepared validation trees = %d, want none", p.trees.calls)
		}
		records := p.f.records(daemon.RecordTamperParked)
		if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
			records[0]["reason"] != "tamper_rule" || records[0]["trace_id"] != planRunIDValue {
			t.Fatalf("tamper records = %v", records)
		}
	})
}

//nolint:gocognit // The test drives the validator against the assembled tree and checks the park.
func TestPass1RestoredBaseTestsCatchRegression(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { broken() }\n"})
		p.runner.onRun = func(spec daemon.CommandRunSpec) (daemon.CommandRunResult, error) {
			if !spec.WorkReadOnly || spec.WorkDir != "/validation/work" {
				t.Errorf("validator spec = %+v, want read-only validation work tree", spec)
			}
			if !slices.Equal(spec.Command, []string{"go", "test", "./..."}) {
				t.Errorf("validator command = %v, want go test ./...", spec.Command)
			}
			content := p.trees.tree.content("pkg/a_test.go")
			if content != pass1BaseTest {
				t.Errorf("validator tree base test = %q, want restored base test", content)
			}
			if p.trees.tree.content("src/main.go") != "package main\nfunc main() { broken() }\n" {
				t.Errorf("validator tree source = %q, want candidate source", p.trees.tree.content("src/main.go"))
			}
			return daemon.CommandRunResult{ExitCode: 1, Stderr: "test failed"}, nil
		}
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		escalation, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "validation_failed"), schemas.DefaultLimits(),
		)
		if err != nil || escalation.Context != "validation_failed" {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		if len(p.broker.mergeCalls) != 0 {
			t.Fatalf("merge calls = %d, want none on failed validation", len(p.broker.mergeCalls))
		}
		if !slices.Contains(p.trees.tree.baseRestored, "pkg/a_test.go") {
			t.Fatalf("base restores = %v, want pkg/a_test.go", p.trees.tree.baseRestored)
		}
		if !p.trees.tree.released || p.trees.tree.releaseCalls != 1 {
			t.Fatalf("validation tree released=%v calls=%d", p.trees.tree.released, p.trees.tree.releaseCalls)
		}
		records := p.f.records(daemon.RecordPass1Failed)
		if len(records) != 1 || records[0]["exit_code"] != float64(1) {
			t.Fatalf("pass1 failed records = %v", records)
		}
	})
}

//nolint:gocognit // The test checks clean validation, merge inputs, base ref and state together.
func TestPass1CleanEditPassesAndMergesViaCAS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateIntegrated {
			t.Fatalf("run state = %q, want integrated", state)
		}
		if p.runner.calls != 1 || p.trees.calls != 1 {
			t.Fatalf("validator calls = %d tree calls = %d, want 1 each", p.runner.calls, p.trees.calls)
		}
		if p.trees.tree.content("src/main.go") != "package main\nfunc main() { println(\"fixed\") }\n" {
			t.Fatalf("validation tree source = %q", p.trees.tree.content("src/main.go"))
		}
		if !p.trees.tree.released || p.trees.tree.releaseCalls != 1 {
			t.Fatalf("validation tree released=%v calls=%d", p.trees.tree.released, p.trees.tree.releaseCalls)
		}
		if len(p.broker.mergeCalls) != 1 {
			t.Fatalf("merge calls = %d, want 1", len(p.broker.mergeCalls))
		}
		merge := p.broker.mergeCalls[0]
		if merge.RunID != planRunIDValue || merge.BaseRef != "main" ||
			merge.ExpectedBase != l0.GitOID(pass1BaseSHA) || merge.Candidate != p.commit ||
			merge.IntentReceipt != p.receipt {
			t.Fatalf("merge request = %+v", merge)
		}
		if p.broker.mergedBaseRef != p.commit {
			t.Fatalf("base ref = %s, want %s", p.broker.mergedBaseRef, p.commit)
		}
		if len(p.f.journal.rowsOf(daemon.EventCASRejected)) != 0 {
			t.Fatal("clean merge wrote a CAS rejection row")
		}
	})
}

func TestPass1MovedBaseRejectedWithEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{})
		other := l0.GitOID(strings.Repeat("f", 40))
		p.broker.mergeErr = fmt.Errorf("%w: %w", broker.ErrEffectPreconditionsMismatch,
			&broker.BaseMovedError{
				TargetRef: "refs/heads/main", ExpectedOld: l0.GitOID(pass1BaseSHA), Observed: other,
			})
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		if _, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "base_moved"), schemas.DefaultLimits(),
		); err != nil {
			t.Fatalf("moved base escalation: %v", err)
		}
		rows := p.f.journal.rowsOf(daemon.EventCASRejected)
		if len(rows) != 1 {
			t.Fatalf("CAS rejected rows = %d, want 1", len(rows))
		}
		payload := decodeRowPayload(t, rows[0])
		moved, ok := errors.AsType[*broker.BaseMovedError](p.broker.mergeErr)
		if !ok {
			t.Fatal("test error is not BaseMovedError")
		}
		if payload["target_ref"] != "refs/heads/main" ||
			payload["expected_base_sha"] != string(moved.ExpectedOld) ||
			payload["observed_ref_sha"] != string(moved.Observed) ||
			payload["reason"] != "base_moved" {
			t.Fatalf("CAS rejected payload = %v", payload)
		}
		records := p.f.records(daemon.RecordCASRejected)
		if len(records) != 1 || records[0]["expected_base_sha"] != string(moved.ExpectedOld) ||
			records[0]["observed_ref_sha"] != string(moved.Observed) {
			t.Fatalf("CAS rejected records = %v", records)
		}
	})
}

func setProgress(p *schedulerProgress, progress l1.StepProgress) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.progress[planRunIDValue] = progress
}

func TestPass1RecoveryFinishMergesViaCAS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		p.state.runs = []leaf.RunID{planRunIDValue}
		// No pending step: recovery sees a complete plan and runs the same finalization.
		setProgress(p.progress, l1.StepProgress{
			Committed: 1, Round: 1, Head: string(p.commit), Tree: string(p.treeOID),
			PendingStep: 2, PendingRound: 1,
		})
		p.scheduler.Start(t.Context())
		if err := p.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		synctest.Wait()
		if err := p.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if calls, _ := p.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("recovery executed a step: %+v", calls)
		}
		if len(p.broker.mergeCalls) != 1 {
			t.Fatalf("merge calls = %d, want 1", len(p.broker.mergeCalls))
		}
		if state := lastParkRunState(p.f); state != leaf.RunStateIntegrated {
			t.Fatalf("run state = %q, want integrated", state)
		}
		if p.runner.calls != 1 {
			t.Fatalf("validator calls = %d, want 1", p.runner.calls)
		}
	})
}
