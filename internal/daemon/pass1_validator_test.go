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
	pass1StepCommit   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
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

type pass1ExportEntry struct {
	export l0.BaseExport
	files  map[string]string
}

type pass1FakeBroker struct {
	exports       map[l0.GitOID]pass1ExportEntry
	mergeErr      error
	mergeCalls    []broker.LocalMergeRequest
	mergedBaseRef l0.GitOID
}

func newPass1FakeBroker() *pass1FakeBroker {
	return &pass1FakeBroker{exports: map[l0.GitOID]pass1ExportEntry{}}
}

func (b *pass1FakeBroker) addExport(t *testing.T, commit l0.GitOID, files map[string]string) l0.BaseExport {
	t.Helper()
	manifest := pass1Manifest(t, files)
	treeOID, err := l0.TreeObjectOID(manifest)
	if err != nil {
		t.Fatal(err)
	}
	export := l0.BaseExport{
		Commit: commit, TreeOID: treeOID,
		ObjectFormat: l0.GitObjectFormatSHA1, Manifest: manifest,
	}
	b.exports[commit] = pass1ExportEntry{export: export, files: files}
	return export
}

func (b *pass1FakeBroker) ExportBase(
	ctx context.Context, _ broker.PortalRef, commit l0.GitOID, sink broker.BaseTreeSink,
) (l0.BaseExport, error) {
	entry, ok := b.exports[commit]
	if !ok {
		return l0.BaseExport{}, broker.ErrExportFailed
	}
	for _, treeEntry := range entry.export.Manifest.Entries {
		body := entry.files[treeEntry.Path]
		if err := sink.WriteEntry(ctx, treeEntry, func(emit func([]byte) error) error {
			return emit([]byte(body))
		}); err != nil {
			return l0.BaseExport{}, err
		}
	}
	return entry.export, nil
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
	releaseErr    error
	candidateRuns int
	baseRuns      int
	handOverCalls int
	reclaimCalls  int
	handOverErr   error
	reclaimErr    error
	events        []string
	depsDir       string
	depsFiles     map[string]string
}

func (t *pass1FakeTree) WorkRoot() string { return "/validation/work" }
func (t *pass1FakeTree) WorkDir() string  { return "/validation/work" }
func (t *pass1FakeTree) DepsRoot() string {
	if t.depsDir != "" {
		return t.depsDir
	}
	return "/validation/deps"
}
func (t *pass1FakeTree) DepsDir() string { return t.DepsRoot() }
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

func (t *pass1FakeTree) HandOver(context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.handOverCalls++
	t.events = append(t.events, "handover")
	return t.handOverErr
}

func (t *pass1FakeTree) Reclaim(context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.reclaimCalls++
	t.events = append(t.events, "reclaim")
	return t.reclaimErr
}

func (t *pass1FakeTree) Release() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.released = true
	t.releaseCalls++
	t.events = append(t.events, "release")
	return t.releaseErr
}

func (t *pass1FakeTree) snapshot() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.events...)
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
	receipt   l1.EffectIntentReceipt
	found     bool
	err       error
	byEffect  map[leaf.EffectID]l1.EffectIntentReceipt
	requested []leaf.EffectID
}

func (r *pass1FakeReceipts) EffectIntentReceipt(
	_ context.Context, _ leaf.RunID, effectID leaf.EffectID,
) (l1.EffectIntentReceipt, bool, error) {
	r.requested = append(r.requested, effectID)
	if r.err != nil {
		return l1.EffectIntentReceipt{}, false, r.err
	}
	if r.byEffect != nil {
		receipt, ok := r.byEffect[effectID]
		return receipt, ok, nil
	}
	return r.receipt, r.found, nil
}

type pass1FakeTrees struct {
	tree  *pass1FakeTree
	calls int
	id    string
	runID leaf.RunID
}

func (f *pass1FakeTrees) PrepareValidationTree(
	_ context.Context, id string, runID leaf.RunID,
) (daemon.ValidationTree, error) {
	f.calls++
	f.id = id
	f.runID = runID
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
	portals   *executorPortals
	commit    l0.GitOID
	treeOID   l0.GitOID
	receipt   l1.EffectIntentReceipt
	receipts  *pass1FakeReceipts
	baseManif l0.TreeManifest
	candManif l0.TreeManifest
}

func (p *pass1Fixture) setFinalEffect(
	t *testing.T, step, round int, baseCommit, expectedOld l0.GitOID, candManifest l0.TreeManifest,
) {
	t.Helper()
	grant := p.f.grant(p.f.grantSlots()[0])
	treeOID, err := l0.TreeObjectOID(candManifest)
	if err != nil {
		t.Fatal(err)
	}
	effect := makeEffectIntent(
		t, planRunIDValue, step, round, grant, l0.GitObjectFormatSHA1,
		baseCommit, treeOID, expectedOld, "2026-03-04T05:06:07Z",
	)
	p.f.publish(l1.RunSlotEffect, string(effect.effectID), effect.raw)
	receipt := l1.EffectIntentReceipt{
		RowID: "row-1", Sequence: 1, HeadHash: strings.Repeat("e", 64),
		RunID: planRunIDValue, EffectID: effect.effectID,
		OperationID: string(effect.intent.OperationID), IntentDigest: effect.digest,
	}
	p.receipt = receipt
	p.receipts.receipt = receipt
	p.receipts.found = true
	p.receipts.err = nil
	p.receipts.byEffect = nil
	p.receipts.requested = nil
}

func newPass1Fixture(
	t *testing.T, candidateTests string, commit callCommitOptions,
	options ...func(*daemon.StepSchedulerConfig),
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
	return newPass1FixtureWithFiles(t, baseFiles, candidateFiles, options...)
}

func newPass1FixtureWithFiles(
	t *testing.T, baseFiles, candidateFiles map[string]string,
	options ...func(*daemon.StepSchedulerConfig),
) *pass1Fixture {
	t.Helper()
	return newPass1FixtureWithBase(t, baseFiles, candidateFiles, pass1BaseSHA, options...)
}

func newPass1FixtureWithBase(
	t *testing.T, baseFiles, candidateFiles map[string]string, baseSHA string,
	options ...func(*daemon.StepSchedulerConfig),
) *pass1Fixture {
	t.Helper()
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.repository = schemas.RunRepository{
			ID: "portal/" + planAlias, BaseRef: "main", BaseSHA: baseSHA,
		}
		s.plan = planWithTools("write_file")
	})
	f.config.set(func(snap *daemon.PlanningConfigSnapshot) {
		snap.Config.Tools.RunCommand = pass1RunConfig()
	})
	if isZeroBaseSHA(f.run.Repository.BaseSHA) {
		f.approvedPlaceholder()
	} else {
		f.approved()
	}
	f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateExecuting, f.planDigest))
	state := &schedulerState{
		runs: []leaf.RunID{planRunIDValue},
		events: map[leaf.RunID][]schemas.FactoryEvent{
			planRunIDValue: executingStateEvents(t, f, planRunIDValue, f.planDigest),
		},
	}
	progress := &schedulerProgress{progress: map[leaf.RunID]l1.StepProgress{
		planRunIDValue: {PendingStep: 1, PendingRound: 1},
	}}
	progress.fixCount = func(runID leaf.RunID) int {
		count := 0
		for _, row := range f.journal.rowsOf(daemon.EventExecutionStepFailed) {
			if row.TraceID == string(runID) {
				count++
			}
		}
		return count
	}
	commitOID := l0.GitOID(pass1CandidateSHA)
	candManifest := pass1Manifest(t, candidateFiles)
	treeOID, err := l0.TreeObjectOID(candManifest)
	if err != nil {
		t.Fatal(err)
	}
	baseManifest := pass1Manifest(t, baseFiles)
	baseCommit := baseSHA
	if baseSHA == strings.Repeat("0", 40) {
		baseCommit = pass1BaseSHA
	}
	brokerFake := newPass1FakeBroker()
	baseExport := brokerFake.addExport(t, l0.GitOID(baseCommit), baseFiles)
	brokerFake.addExport(t, commitOID, candidateFiles)
	if baseExport.Manifest.ObjectFormat == "" {
		t.Fatal("base export missing format")
	}
	parks := newTestParkWriter(t, f)
	handoff := newTestHandoff(t, f, &handoffScanner{}, slog.New(slog.NewJSONHandler(f.logs, nil)))
	runtime := newFakeRuntime()
	portals := newExecutorPortals()
	git := &executorGitResolver{git: &executorPortalGit{format: l0.GitObjectFormatSHA1}}
	receipts := &pass1FakeReceipts{}
	var fixture *pass1Fixture
	executor := &schedulerExecutor{onCall: func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
		return daemon.StepOutcome{
			Base:      baseExport,
			Candidate: candManifest,
			Workspace: &fakeWorkspace{identity: daemon.AttemptIdentity{AttemptID: schedulerAttemptA}},
		}, nil
	}}
	executor.onCommit = func(context.Context, schedulerCommitCall) (daemon.CommitStepOutcome, error) {
		setProgress(progress, l1.StepProgress{
			Committed: 1, CommittedRound: 1, Round: 1,
			Head: string(commitOID), Tree: string(treeOID),
			PendingStep: 2, PendingRound: 1,
		})
		return daemon.CommitStepOutcome{
			Action: l0.EffectActionExecute, Commit: commitOID, Tree: treeOID, Round: 1,
			EffectStatus: leaf.EffectStatusSucceeded, ObservedResult: string(commitOID),
			IntentReceipt: fixture.receipt,
			Progress: l1.StepProgress{
				Committed: 1, CommittedRound: 1, Round: 1,
				Head: string(commitOID),
				Tree: string(treeOID), PendingStep: 2, PendingRound: 1,
			},
		}, nil
	}
	trees := &pass1FakeTrees{}
	runner := &pass1FakeRunner{result: daemon.CommandRunResult{ExitCode: 0}}
	schedulerCfg := daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Parks:            parks, State: state, Progress: progress,
		Revisions: f.journal,
		Handoff:   handoff, Executor: executor, Runtime: runtime,
		Portals: portals, ActivePortals: portals, Git: git,
		Config: f.config.Current, Broker: brokerFake, ValidatorTrees: trees, CommandRunner: runner,
		Receipts: receipts,
	}
	for _, option := range options {
		option(&schedulerCfg)
	}
	scheduler, err := daemon.NewStepScheduler(schedulerCfg)
	if err != nil {
		t.Fatalf("NewStepScheduler: %v", err)
	}
	fixture = &pass1Fixture{
		f: f, state: state, progress: progress, executor: executor, scheduler: scheduler,
		broker: brokerFake, trees: trees, runner: runner, portals: portals,
		commit: commitOID, treeOID: treeOID,
		receipts: receipts, baseManif: baseManifest, candManif: candManifest,
	}
	fixture.setFinalEffect(t, 1, 1, l0.GitOID(baseCommit),
		l0.ZeroGitOID(l0.GitObjectFormatSHA1), candManifest)
	return fixture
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

func assertTamperSecurityRow(t *testing.T, journal *planJournal) {
	t.Helper()
	rows := journal.rowsOf(l1.JournalActionSecurityEvaluated)
	if len(rows) != 1 {
		t.Fatalf("security rows = %d, want 1", len(rows))
	}
	event, err := schemas.DecodeSecurityEvent(rows[0].Payload, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode security event: %v", err)
	}
	if event.Outcome != schemas.SecurityOutcomeDenied ||
		event.Cause != "run parked after tamper detection" || event.EffectRef.IsSet() {
		t.Fatalf("security event = %+v, want denied tamper park without effect_ref", event)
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
		assertTamperSecurityRow(t, p.f.journal)
		if len(p.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
			t.Fatal("tamper park wrote git.commit.created rows")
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

//nolint:gocognit,gocyclo // The test drives the validator against the assembled tree and checks the park.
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
			mustEscalation(t, p.f, "fix_limit"), schemas.DefaultLimits(),
		)
		if err != nil || escalation.Context != "fix_limit" ||
			escalation.Kind != leaf.EscalationKindFixLimit {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		if len(p.broker.mergeCalls) != 0 {
			t.Fatalf("merge calls = %d, want none on failed validation", len(p.broker.mergeCalls))
		}
		if !slices.Contains(p.trees.tree.baseRestored, "pkg/a_test.go") {
			t.Fatalf("base restores = %v, want pkg/a_test.go", p.trees.tree.baseRestored)
		}
		if !p.trees.tree.released || p.trees.tree.releaseCalls != int(l0.MaxFixIterations)+1 {
			t.Fatalf("validation tree released=%v calls=%d", p.trees.tree.released, p.trees.tree.releaseCalls)
		}
		records := p.f.records(daemon.RecordPass1Failed)
		if len(records) != int(l0.MaxFixIterations)+1 || records[0]["exit_code"] != float64(1) {
			t.Fatalf("pass1 failed records = %v", records)
		}
	})
}

//nolint:gocognit,gocyclo // The test checks clean validation, merge inputs, base ref and state together.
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
		if p.trees.tree.handOverCalls != 1 || p.trees.tree.reclaimCalls != 1 {
			t.Fatalf("validation tree handover=%d reclaim=%d, want 1 each",
				p.trees.tree.handOverCalls, p.trees.tree.reclaimCalls)
		}
		if events := p.trees.tree.snapshot(); !slices.Equal(events,
			[]string{"handover", "reclaim", "release"}) {
			t.Fatalf("validation tree lifecycle = %v, want handover, reclaim, release", events)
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
		mergedRecords := p.f.records(daemon.RecordCASMerged)
		if len(mergedRecords) != 1 ||
			mergedRecords[0]["target_ref"] != "refs/heads/"+merge.BaseRef ||
			mergedRecords[0]["commit"] != string(p.commit) {
			t.Fatalf("CAS merged records = %v", mergedRecords)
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

//nolint:gocognit // The test checks both committed-step shapes and every tamper assertion together.
func TestFixPass1UsesTrustedRunBaseAcrossStepsAndRounds(t *testing.T) {
	cases := []struct {
		name           string
		step, round    int
		committed      int
		committedRound int
	}{
		{name: "two step run", step: 2, round: 1, committed: 2, committedRound: 1},
		{name: "repair round", step: 1, round: 2, committed: 1, committedRound: 2},
	}
	baseFiles := map[string]string{
		"src/main.go": pass1BaseSource, "pkg/a_test.go": pass1BaseTest,
	}
	stepOneFiles := map[string]string{
		"src/main.go": pass1BaseSource, "pkg/a_test.go": "package pkg\n// weakened\n",
	}
	candidateFiles := map[string]string{
		"src/main.go":   "package main\nfunc main() { println(\"fixed\") }\n",
		"pkg/a_test.go": "package pkg\n// weakened\n",
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newPass1FixtureWithFiles(t, baseFiles, candidateFiles)
				p.broker.addExport(t, l0.GitOID(pass1StepCommit), stepOneFiles)
				setProgress(p.progress, l1.StepProgress{
					Committed: tc.committed, CommittedRound: tc.committedRound, Round: tc.round,
					Head: string(p.commit), Tree: string(p.treeOID),
					ExportedBase: pass1StepCommit, PendingStep: tc.committed + 1, PendingRound: 1,
				})
				p.setFinalEffect(t, tc.step, tc.round, l0.GitOID(pass1StepCommit),
					l0.GitOID(pass1StepCommit), p.candManif)
				p.run(t)
				if state := lastParkRunState(p.f); state != leaf.RunStateParked {
					t.Fatalf("run state = %q, want parked for tamper", state)
				}
				escalation, err := schemas.DecodeEscalation(
					mustEscalation(t, p.f, "tamper_rule"), schemas.DefaultLimits())
				if err != nil || escalation.Kind != leaf.EscalationKindTamperDetected {
					t.Fatalf("escalation = %+v, %v", escalation, err)
				}
				rows := p.f.journal.rowsOf(daemon.EventTamperParked)
				if len(rows) != 1 {
					t.Fatalf("tamper rows = %d, want 1", len(rows))
				}
				payload := decodeRowPayload(t, rows[0])
				if paths, ok := payload["paths"].([]any); !ok || len(paths) != 1 ||
					paths[0] != "pkg/a_test.go" {
					t.Fatalf("tamper paths = %v, want pkg/a_test.go", payload["paths"])
				}
				if len(p.broker.mergeCalls) != 0 || p.runner.calls != 0 {
					t.Fatalf("merge=%d validator=%d, want none after tamper",
						len(p.broker.mergeCalls), p.runner.calls)
				}
			})
		})
	}
}

func TestFixPass1PlaceholderMultiStepMergesAgainstOriginalRunBase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		baseFiles := map[string]string{
			"src/main.go": pass1BaseSource, "pkg/a_test.go": pass1BaseTest,
		}
		stepOneFiles := map[string]string{
			"src/main.go":   "package main\nfunc main() { println(\"step one\") }\n",
			"pkg/a_test.go": pass1BaseTest,
		}
		candidateFiles := map[string]string{
			"src/main.go":   "package main\nfunc main() { println(\"fixed\") }\n",
			"pkg/a_test.go": pass1BaseTest,
		}
		placeholder := strings.Repeat("0", 40)
		p := newPass1FixtureWithBase(t, baseFiles, candidateFiles, placeholder)
		p.broker.addExport(t, l0.GitOID(pass1StepCommit), stepOneFiles)
		setProgress(p.progress, l1.StepProgress{
			Committed: 2, CommittedRound: 1, Round: 1,
			Head: string(p.commit), Tree: string(p.treeOID),
			RunBase: pass1BaseSHA, ExportedBase: pass1StepCommit,
			PendingStep: 3, PendingRound: 1,
		})
		p.setFinalEffect(t, 2, 1, l0.GitOID(pass1StepCommit),
			l0.GitOID(pass1StepCommit), p.candManif)
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateIntegrated {
			t.Fatalf("run state = %q, want integrated", state)
		}
		if len(p.broker.mergeCalls) != 1 {
			t.Fatalf("merge calls = %d, want 1", len(p.broker.mergeCalls))
		}
		if got := p.broker.mergeCalls[0].ExpectedBase; got != l0.GitOID(pass1BaseSHA) {
			t.Fatalf("merge expected base = %s, want original run base %s", got, pass1BaseSHA)
		}
		if p.runner.calls != 1 || p.trees.calls != 1 {
			t.Fatalf("validator calls = %d tree calls = %d, want 1 each", p.runner.calls, p.trees.calls)
		}
	})
}

func TestFixPass1PlaceholderMultiStepCatchesEarlierStepTamper(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		baseFiles := map[string]string{
			"src/main.go": pass1BaseSource, "pkg/a_test.go": pass1BaseTest,
		}
		stepOneFiles := map[string]string{
			"src/main.go": pass1BaseSource, "pkg/a_test.go": "package pkg\n// weakened\n",
		}
		candidateFiles := map[string]string{
			"src/main.go":   "package main\nfunc main() { println(\"fixed\") }\n",
			"pkg/a_test.go": "package pkg\n// weakened\n",
		}
		placeholder := strings.Repeat("0", 40)
		p := newPass1FixtureWithBase(t, baseFiles, candidateFiles, placeholder)
		p.broker.addExport(t, l0.GitOID(pass1StepCommit), stepOneFiles)
		setProgress(p.progress, l1.StepProgress{
			Committed: 2, CommittedRound: 1, Round: 1,
			Head: string(p.commit), Tree: string(p.treeOID),
			RunBase: pass1BaseSHA, ExportedBase: pass1StepCommit,
			PendingStep: 3, PendingRound: 1,
		})
		p.setFinalEffect(t, 2, 1, l0.GitOID(pass1StepCommit),
			l0.GitOID(pass1StepCommit), p.candManif)
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked for tamper", state)
		}
		if _, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "tamper_rule"), schemas.DefaultLimits()); err != nil {
			t.Fatalf("tamper escalation: %v", err)
		}
		rows := p.f.journal.rowsOf(daemon.EventTamperParked)
		if len(rows) != 1 {
			t.Fatalf("tamper rows = %d, want 1", len(rows))
		}
		payload := decodeRowPayload(t, rows[0])
		if paths, ok := payload["paths"].([]any); !ok || len(paths) != 1 ||
			paths[0] != "pkg/a_test.go" {
			t.Fatalf("tamper paths = %v, want pkg/a_test.go", payload["paths"])
		}
		if len(p.broker.mergeCalls) != 0 || p.runner.calls != 0 {
			t.Fatalf("merge=%d validator=%d, want none after tamper",
				len(p.broker.mergeCalls), p.runner.calls)
		}
	})
}

func TestFixPass1RejectsTamperedPlanSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "package pkg\n// weakened\n", callCommitOptions{})
		tampered := schemas.Plan{
			Description: "Change the test.",
			Steps: schemas.Set([]schemas.PlanStep{{
				Step: 1, Title: "Edit", Description: "Edit test.",
				Actions: schemas.Set([]schemas.PlanAction{{
					Tool: "write_file",
					Params: map[string]schemas.Value{
						"path":    {Kind: schemas.KindString, Text: "pkg/a_test.go"},
						"content": {Kind: schemas.KindString, Text: "package pkg\n// weakened\n"},
					},
				}}),
			}}),
		}
		p.f.replaceSlot(l1.RunSlotPlan, daemon.PlanSlotItem, p.f.encodePlan(tampered))
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		escalation, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "approval_binding_missing"), schemas.DefaultLimits())
		if err != nil || escalation.Context != "approval_binding_missing" {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		if len(p.broker.mergeCalls) != 0 || p.runner.calls != 0 || p.trees.calls != 0 {
			t.Fatalf("merge=%d validator=%d trees=%d, want none",
				len(p.broker.mergeCalls), p.runner.calls, p.trees.calls)
		}
	})
}

func TestFixPass1FinalMergeReceiptUsesCommittedRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		setProgress(p.progress, l1.StepProgress{
			Committed: 1, CommittedRound: 1, Round: 2,
			Head: string(p.commit), Tree: string(p.treeOID),
			PendingStep: 2, PendingRound: 1,
		})
		effectID, err := l1.EffectID(planRunIDValue, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		p.receipts.byEffect = map[leaf.EffectID]l1.EffectIntentReceipt{effectID: p.receipt}
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateIntegrated {
			t.Fatalf("run state = %q, want integrated", state)
		}
		if !slices.Equal(p.receipts.requested, []leaf.EffectID{effectID}) {
			t.Fatalf("receipt requests = %v, want %s", p.receipts.requested, effectID)
		}
		if len(p.broker.mergeCalls) != 1 || p.runner.calls != 1 {
			t.Fatalf("merge=%d validator=%d, want 1 each",
				len(p.broker.mergeCalls), p.runner.calls)
		}
	})
}

func TestFixPass1MissingReceiptParksReconciliation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		setProgress(p.progress, l1.StepProgress{
			Committed: 1, CommittedRound: 1, Round: 1,
			Head: string(p.commit), Tree: string(p.treeOID),
			PendingStep: 2, PendingRound: 1,
		})
		p.receipts.found = false
		p.receipts.receipt = l1.EffectIntentReceipt{}
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		escalation, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "effect_reconciliation_required"), schemas.DefaultLimits())
		if err != nil || escalation.Kind != leaf.EscalationKindOutcomeUnknown {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		security := p.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(security) != 1 {
			t.Fatalf("security rows = %d, want 1", len(security))
		}
		assertSecurityRow(t, security[0], schemas.SecurityOutcomeUnknown,
			"run parked for an unknown effect outcome", "")
		if len(p.broker.mergeCalls) != 0 {
			t.Fatalf("merge calls = %d, want none without a receipt", len(p.broker.mergeCalls))
		}
	})
}

func TestFixPass1RunErrorLogsErrorAndBoundedOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		longStderr := "stderr-observed" + strings.Repeat("e", 20000)
		p.runner.onRun = func(daemon.CommandRunSpec) (daemon.CommandRunResult, error) {
			return daemon.CommandRunResult{
				ExitCode: 1, Stdout: "stdout-observed", Stderr: longStderr,
			}, errors.New("runner exploded")
		}
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		records := p.f.records(daemon.RecordPass1Failed)
		if len(records) != int(l0.MaxFixIterations)+1 {
			t.Fatalf("pass1 failed records = %d, want %d", len(records), int(l0.MaxFixIterations)+1)
		}
		record := records[0]
		if record["exit_code"] != float64(1) {
			t.Fatalf("exit_code = %v, want 1", record["exit_code"])
		}
		errValue, _ := record["error"].(string)
		if !strings.Contains(errValue, "runner exploded") {
			t.Fatalf("error attribute = %q, want runner error", errValue)
		}
		stdout, _ := record["stdout"].(string)
		if !strings.Contains(stdout, "stdout-observed") {
			t.Fatalf("stdout = %q, want observed stdout", stdout)
		}
		stderr, _ := record["stderr"].(string)
		if !strings.Contains(stderr, "stderr-observed") || len(stderr) >= len(longStderr) {
			t.Fatalf("stderr = %q, want bounded observed stderr", stderr)
		}
	})
}

func TestFixPass1NonBaseMovedMergeFailureParksEffectFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		p.broker.mergeErr = errors.New("git io failure")
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		if _, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "effect_failed"), schemas.DefaultLimits()); err != nil {
			t.Fatalf("escalation: %v", err)
		}
		if len(p.f.journal.rowsOf(daemon.EventCASOutcomeUnknown)) != 0 {
			t.Fatal("non-unknown failure wrote an outcome-unknown record")
		}
		if len(p.broker.mergeCalls) != 1 {
			t.Fatalf("merge calls = %d, want 1", len(p.broker.mergeCalls))
		}
	})
}

func TestFixPass1MergeOutcomeUnknownParksReconciliation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		p.broker.mergeErr = fmt.Errorf("%w: %w", broker.ErrCommitOutcomeUnknown, errors.New("ref read failed"))
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		escalation, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "effect_reconciliation_required"), schemas.DefaultLimits())
		if err != nil || escalation.Kind != leaf.EscalationKindOutcomeUnknown {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		rows := p.f.journal.rowsOf(daemon.EventCASOutcomeUnknown)
		if len(rows) != 1 {
			t.Fatalf("CAS outcome-unknown rows = %d, want 1", len(rows))
		}
		payload := decodeRowPayload(t, rows[0])
		if payload["reason"] != "commit_outcome_unknown" ||
			payload["expected_base_sha"] != pass1BaseSHA {
			t.Fatalf("CAS outcome-unknown payload = %v", payload)
		}
		records := p.f.records(daemon.RecordCASOutcomeUnknown)
		if len(records) != 1 || records[0]["reason"] != "commit_outcome_unknown" {
			t.Fatalf("CAS outcome-unknown records = %v", records)
		}
		security := p.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(security) != 1 {
			t.Fatalf("security rows = %d, want 1", len(security))
		}
		assertSecurityRow(t, security[0], schemas.SecurityOutcomeUnknown,
			"run parked for an unknown effect outcome", "")
	})
}

func TestFixPass1RunCommandDisabledParksLegacyVerification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		p.f.config.set(func(snap *daemon.PlanningConfigSnapshot) {
			snap.Config.Tools.RunCommand.Enabled = false
		})
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		if _, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "verification_unported"), schemas.DefaultLimits()); err != nil {
			t.Fatalf("escalation: %v", err)
		}
		if p.trees.calls != 0 || p.runner.calls != 0 || len(p.broker.mergeCalls) != 0 {
			t.Fatalf("trees=%d validator=%d merge=%d, want none",
				p.trees.calls, p.runner.calls, len(p.broker.mergeCalls))
		}
	})
}

func TestFixPass1TamperPathCountUsesTotalBeforeTruncation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const tamperFiles = 25
		baseFiles := map[string]string{"src/main.go": pass1BaseSource}
		candidateFiles := map[string]string{"src/main.go": pass1BaseSource}
		for index := range tamperFiles {
			name := fmt.Sprintf("pkg/t%02d_test.go", index)
			baseFiles[name] = pass1BaseTest
			candidateFiles[name] = "package pkg\n// weakened\n"
		}
		p := newPass1FixtureWithFiles(t, baseFiles, candidateFiles)
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", state)
		}
		rows := p.f.journal.rowsOf(daemon.EventTamperParked)
		if len(rows) != 1 {
			t.Fatalf("tamper rows = %d, want 1", len(rows))
		}
		payload := decodeRowPayload(t, rows[0])
		paths, ok := payload["paths"].([]any)
		if !ok || len(paths) != 20 {
			t.Fatalf("reported paths = %v, want 20 capped paths", payload["paths"])
		}
		if payload["path_count"] != float64(tamperFiles) {
			t.Fatalf("path_count = %v, want %d", payload["path_count"], tamperFiles)
		}
		records := p.f.records(daemon.RecordTamperParked)
		if len(records) != 1 || records[0]["path_count"] != float64(tamperFiles) {
			t.Fatalf("tamper records = %v", records)
		}
	})
}

//nolint:gocognit // The fixture test proves the validator mounts the approved cache and performs one run.
func TestFixPass1UsesApprovedPrefetchCacheWithoutNewPrefetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		cacheDir := "/run/deps/" + string(planRunIDValue)
		depMarker := "go/modcache/dep@v1/go.mod"
		p.trees.tree = &pass1FakeTree{
			depsDir: cacheDir,
			depsFiles: map[string]string{
				depMarker: "module dep.example/v1\n",
			},
		}
		observedDeps := ""
		p.runner.onRun = func(spec daemon.CommandRunSpec) (daemon.CommandRunResult, error) {
			observedDeps = spec.DepsDir
			if spec.DepsDir != cacheDir || spec.DepsRoot != cacheDir {
				t.Errorf("validator deps = %q/%q, want approved cache %q",
					spec.DepsRoot, spec.DepsDir, cacheDir)
			}
			if raw := p.trees.tree.depsFiles[depMarker]; !strings.Contains(raw, "dep.example/v1") {
				t.Errorf("validator cache content = %q, want prefetched dependency", raw)
			}
			return daemon.CommandRunResult{ExitCode: 0}, nil
		}
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateIntegrated {
			t.Fatalf("run state = %q, want integrated", state)
		}
		if p.trees.runID != planRunIDValue || observedDeps != cacheDir {
			t.Fatalf("tree run=%q deps=%q, want %q/%q",
				p.trees.runID, observedDeps, planRunIDValue, cacheDir)
		}
		if p.runner.calls != 1 || len(p.broker.mergeCalls) != 1 {
			t.Fatalf("validator=%d merge=%d, want 1 each",
				p.runner.calls, len(p.broker.mergeCalls))
		}
		if raw := p.trees.tree.depsFiles[depMarker]; !strings.Contains(raw, "dep.example/v1") {
			t.Fatalf("approved cache changed during validation: %q", raw)
		}
	})
}

func TestFixPass1HandOverFailureReclaimsBeforeRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		p.trees.tree = &pass1FakeTree{handOverErr: errors.New("handover failed")}
		p.run(t)
		events := p.trees.tree.snapshot()
		if !slices.Equal(events, []string{"handover", "reclaim", "release"}) {
			t.Fatalf("validation tree lifecycle = %v, want handover, reclaim, release", events)
		}
		if !p.trees.tree.released || p.trees.tree.releaseCalls != 1 {
			t.Fatalf("validation tree released=%v calls=%d", p.trees.tree.released, p.trees.tree.releaseCalls)
		}
		if len(p.broker.mergeCalls) != 0 {
			t.Fatalf("merge calls = %d, want none after handover failure", len(p.broker.mergeCalls))
		}
	})
}

func TestFixPass1PortalWaitDoesNotParkVerificationUnported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		onCommit := p.executor.onCommit
		p.executor.onCommit = func(ctx context.Context, call schedulerCommitCall) (daemon.CommitStepOutcome, error) {
			outcome, err := onCommit(ctx, call)
			p.portals.mu.Lock()
			p.portals.binding.InstanceID = portalInstanceOld
			p.portals.mu.Unlock()
			return outcome, err
		}
		p.run(t)
		if state := lastParkRunState(p.f); state != leaf.RunStateExecuting {
			t.Fatalf("run state = %q, want executing", state)
		}
		if rows := p.f.journal.rowsOf(daemon.EventExecutionPortalWaiting); len(rows) != 1 {
			t.Fatalf("portal waiting rows = %d, want 1", len(rows))
		}
		if records := p.f.records(daemon.RecordRunParked); len(records) != 0 {
			t.Fatalf("park records = %v, want none", records)
		}
		if p.runner.calls != 0 || p.trees.calls != 0 || len(p.broker.mergeCalls) != 0 {
			t.Fatalf("trees=%d validator=%d merge=%d, want none",
				p.trees.calls, p.runner.calls, len(p.broker.mergeCalls))
		}
	})
}

func TestFixPass1CleanupErrorIsRecordedAndBlocksMerge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { println(\"fixed\") }\n"})
		p.trees.tree = &pass1FakeTree{releaseErr: errors.New("release exploded")}
		p.run(t)
		records := p.f.records(daemon.RecordValidationCleanupFailed)
		if len(records) != 1 || records[0]["run_id"] != planRunIDValue {
			t.Fatalf("cleanup failure records = %v", records)
		}
		if len(p.broker.mergeCalls) != 0 {
			t.Fatalf("merge calls = %d, want none after cleanup failure", len(p.broker.mergeCalls))
		}
		if state := lastParkRunState(p.f); state == leaf.RunStateIntegrated {
			t.Fatal("run integrated despite validation cleanup failure")
		}
	})
}
