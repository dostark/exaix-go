//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	wiringBlueprint = "---\nagent_role: \"coder\"\nname: \"Coder\"\n" +
		"capabilities: [read_file, write_file]\n---\n\nBe concise.\n"
	wiringWorkerImage = "registry.example/worker@sha256:" +
		"1111111111111111111111111111111111111111111111111111111111111111"
)

var (
	_ daemonExecutionJournal = (*journalstore.Store)(nil)
	_ daemonExecutionJournal = (*checkpointedJournal)(nil)
)

type wiringBlueprintSource struct{}

func (wiringBlueprintSource) ScopeKey() string { return "wiring" }
func (wiringBlueprintSource) ReadBlueprint(_ context.Context, role string) ([]byte, error) {
	if role != "coder" {
		return nil, io.EOF
	}
	return []byte(wiringBlueprint), nil
}

func (wiringBlueprintSource) ListBlueprints(context.Context) ([]string, error) {
	return []string{"coder"}, nil
}

type wiringBroker struct{}

func (wiringBroker) ExportBase(
	context.Context, broker.PortalRef, l0.GitOID, broker.BaseTreeSink,
) (l0.BaseExport, error) {
	return l0.BaseExport{}, errors.New("unexpected export")
}

func (wiringBroker) ReadRef(
	context.Context, broker.PortalRef, string,
) (l0.GitOID, bool, error) {
	return "", false, errors.New("unexpected ref read")
}

func (wiringBroker) TreeOIDOfCommit(
	context.Context, broker.PortalRef, l0.GitOID,
) (l0.GitOID, error) {
	return "", errors.New("unexpected tree read")
}

func (wiringBroker) CommitStep(
	context.Context, broker.CommitRequest,
) (broker.CommitResult, error) {
	return broker.CommitResult{}, errors.New("unexpected commit")
}

func (wiringBroker) MergeLocal(
	context.Context, broker.LocalMergeRequest,
) (broker.LocalMergeResult, error) {
	return broker.LocalMergeResult{}, errors.New("unexpected merge")
}

type wiringLease struct{}

func (wiringLease) Hold(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

type wiringReclaimer struct {
	err error
}

func (r wiringReclaimer) ReclaimAttempt(context.Context, string) error { return r.err }
func (r wiringReclaimer) HandOverWork(context.Context, string) error   { return r.err }
func (r wiringReclaimer) ReclaimWork(context.Context, string) error    { return r.err }

type wiringPortalGit struct {
	onResolve func(ctx context.Context, ref broker.PortalRef, baseRef string) (l0.GitObjectFormat, l0.GitOID, error)
}

func (g *wiringPortalGit) ObjectFormat(context.Context, broker.PortalRef) (l0.GitObjectFormat, error) {
	return l0.GitObjectFormatSHA1, nil
}
func (g *wiringPortalGit) CheckConfig(context.Context, broker.PortalRef) error { return nil }
func (g *wiringPortalGit) ResolveBase(
	ctx context.Context, ref broker.PortalRef, baseRef string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	if g.onResolve != nil {
		return g.onResolve(ctx, ref, baseRef)
	}
	return "", "", errors.New("git unavailable")
}

func (g *wiringPortalGit) ListTree(context.Context, broker.PortalRef, l0.GitOID) ([]l0.GitTreeEntry, error) {
	return nil, nil
}

func (g *wiringPortalGit) ReadBlobs(
	context.Context, broker.PortalRef, []l0.GitOID, broker.BlobVisitor,
) error {
	return nil
}

func (g *wiringPortalGit) ReadRef(context.Context, broker.PortalRef, string) (l0.GitOID, bool, error) {
	return "", false, nil
}

func (g *wiringPortalGit) TreeOIDOfCommit(context.Context, broker.PortalRef, l0.GitOID) (l0.GitOID, error) {
	return "", nil
}

func (g *wiringPortalGit) IsAncestor(
	context.Context, broker.PortalRef, l0.GitOID, l0.GitOID,
) (bool, error) {
	return true, nil
}

func (g *wiringPortalGit) HashBlob(
	context.Context, broker.PortalRef, int64, io.Reader,
) (l0.GitOID, error) {
	return "", errors.New("unused HashBlob")
}

func (g *wiringPortalGit) WriteTree(
	context.Context, broker.PortalRef, []l0.GitTreeEntry,
) (l0.GitOID, error) {
	return "", errors.New("unused WriteTree")
}

func (g *wiringPortalGit) CommitTree(
	context.Context, broker.PortalRef, broker.GitCommitInput,
) (l0.GitOID, error) {
	return "", errors.New("unused CommitTree")
}

func (g *wiringPortalGit) DiffSummary(
	context.Context, broker.PortalRef, l0.GitOID, l0.GitOID,
) ([]l0.DriftNoticeEntry, error) {
	return nil, errors.New("unused DiffSummary")
}

func (g *wiringPortalGit) UpdateRef(
	context.Context, broker.PortalRef, string, l0.GitOID, l0.GitOID,
) error {
	return errors.New("unused UpdateRef")
}

type wiringGitResolver struct {
	git broker.PortalGit
}

func (r *wiringGitResolver) Git(broker.PortalRef) (broker.PortalGit, error) { return r.git, nil }

// wiringActivePortals names the running daemon process. Its instance owns the binding of the seeded run.
type wiringActivePortals struct{ instance string }

func (p wiringActivePortals) ActivePortal(string) (broker.PortalActivation, bool) {
	return broker.PortalActivation{InstanceID: p.instance}, true
}

type executionWiringHarness struct {
	portals  daemon.ActivePortalReader
	setup    *planningSetup
	store    *journalstore.Store
	runs     daemon.RunDirectoryFactory
	config   func() daemon.PlanningConfigSnapshot
	coord    *daemon.AttemptCoordinator
	git      *wiringPortalGit
	reclaim  *wiringReclaimer
	depsRoot string
	closeFn  func()
}

func newExecutionWiringHarness(t *testing.T) *executionWiringHarness {
	t.Helper()
	s := newPlanningSetup(t)
	store := s.journal.Store
	runRoot, cleanupRuns, err := openPlanningRunRoot(s.root, s.startup)
	if err != nil {
		t.Fatal(err)
	}
	files, err := openPlanningFiles(s.root, s.startup)
	if err != nil {
		cleanupRuns()
		t.Fatal(err)
	}
	closeFn := func() {
		files.Close()
		cleanupRuns()
	}
	t.Cleanup(closeFn)
	cfg := fixedPlanningConfig(daemon.PlanningConfigSnapshot{
		Config: schemas.Config{
			Portals: []schemas.PortalPermissions{{Alias: "app"}},
			Agents:  schemas.AgentsConfig{DefaultModel: "mock", MaxIterations: 10, TimeoutSec: 60},
		},
		Generation: "gen-1",
	})
	coord, err := daemon.NewAttemptCoordinator(daemon.AttemptCoordinatorConfig{
		Journal: store, Clock: time.Now, NewID: newUUIDv4,
		Attempts: s.seams, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewAttemptCoordinator: %v", err)
	}
	runs := func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runRoot)
	}
	store.SetRunSlotReader(daemon.NewEffectSlotReader(runs))
	return &executionWiringHarness{
		portals: wiringActivePortals{instance: seedInstanceA},
		setup:   s, store: store, runs: runs, config: cfg, coord: coord,
		git: &wiringPortalGit{}, reclaim: &wiringReclaimer{}, depsRoot: t.TempDir(),
		closeFn: closeFn,
	}
}

func (h *executionWiringHarness) resources() executionResources {
	return executionResources{
		Journal: h.store, Runs: h.runs, Blueprints: wiringBlueprintSource{},
		Config: h.config, Git: &wiringGitResolver{git: h.git}, Broker: wiringBroker{},
		IgnoreCheck: func(context.Context, []l0.TreeEntry, []l0.IgnoreQuery) (map[string]struct{}, error) {
			return nil, nil
		},
		ActivePortals: h.portals,
		Lease:         wiringLease{}, Attempts: h.coord, Runtime: h.reclaim,
		TreeRuntime: h.reclaim, RunDepsRoot: h.depsRoot,
		ProviderSelection: l0.ProviderSelection{Provider: leaf.ProviderMock, Model: "mock", ID: "mock"},
		ContextWindow:     daemon.DefaultPlanningContextWindowTokens, Skills: daemonPlanSkills{},
		Image: wiringWorkerImage, Clock: time.Now, NewID: newUUIDv4,
		Logger: slog.New(slog.DiscardHandler),
	}
}

func (h *executionWiringHarness) seedApprovedRun(t *testing.T) {
	t.Helper()
	digest := seedPlanRun(t, h.setup, h.runs)
	reqBytes, err := schemas.EncodeFactoryRequest(schemas.FactoryRequest{
		RequestID: planControllerRequest, Deliverable: leaf.DeliverableCodeChange, Objective: "edit a file",
		Scope: schemas.RequestScope{},
		Ingress: schemas.IngressProvenance{
			Source: leaf.IngressLocal, SourceRef: "request.md", ExternalEventID: "request.md",
			SenderClaim: "local-operator",
		},
		Requester: schemas.RunRequesterClaim{Subject: "local-operator"},
	})
	if err != nil {
		t.Fatal(err)
	}
	publishPlanSlot(t, h.runs, l1.RunSlotRequest, "ingress", reqBytes)
	publishPlanSlot(t, h.runs, l1.RunSlotSkills, daemon.SkillsSlotItem, emptySkillsSlot)
	files, err := openPlanningFiles(h.setup.root, h.setup.startup)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	ctrl, err := daemon.NewPlanController(daemon.PlanControllerConfig{
		Journal: h.store, Store: h.store, Runs: h.runs, PublishApproved: files.PublishApproved,
		Config: h.config, OwnerUID: h.setup.owner, Clock: time.Now, NewID: newUUIDv4,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewPlanController: %v", err)
	}
	approved := ctrl.Approve(t.Context(), daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanApprove,
		RunID: planControllerRunID, PlanDigest: digest, RequestID: "approve-wiring-1",
		Peer: daemon.PeerIdentity{UID: h.setup.owner},
	})
	if !approved.OK || approved.Plan == nil || approved.Plan.State != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("seed approve = %+v", approved)
	}
}

type notifyingExecutionJournal struct {
	*journalstore.Store
	committed chan struct{}
}

func (j *notifyingExecutionJournal) WithWriteTx(
	ctx context.Context, fn func(l1.JournalTx) error,
) (l1.JournalAck, error) {
	ack, err := j.Store.WithWriteTx(ctx, fn)
	if err == nil && j.committed != nil {
		select {
		case j.committed <- struct{}{}:
		default:
		}
	}
	return ack, err
}

func waitRunState(
	t *testing.T, store *journalstore.Store, committed <-chan struct{}, runID leaf.RunID, want leaf.RunState,
) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		events, err := store.RunEvents(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if state, foldErr := l0.FoldRunState(runID, events); foldErr == nil && state == want {
			return
		}
		select {
		case <-committed:
		case <-timer.C:
			events, _ = store.RunEvents(t.Context(), runID)
			state, _ := l0.FoldRunState(runID, events)
			t.Fatalf("run %s state = %q, want %q", runID, state, want)
		}
	}
}

func TestBuiltDaemonWiresExecutionScheduler(t *testing.T) {
	t.Run("openExecution returns zero for absent image, attempts or journal", func(t *testing.T) {
		execution, err := openExecution(executionResources{})
		if err != nil || execution.handoff != nil || execution.scheduler != nil {
			t.Fatalf("zero execution = %+v, err=%v", execution, err)
		}
	})

	t.Run("openExecution validates required dependencies", func(t *testing.T) {
		h := newExecutionWiringHarness(t)
		for name, mutate := range map[string]func(*executionResources){
			"missing config": func(r *executionResources) { r.Config = nil },
			"missing git":    func(r *executionResources) { r.Git = nil },
			"missing broker": func(r *executionResources) { r.Broker = nil },
			"missing portal": func(r *executionResources) { r.ActivePortals = nil },
			"missing window": func(r *executionResources) { r.ContextWindow = 0 },
		} {
			t.Run(name, func(t *testing.T) {
				res := h.resources()
				mutate(&res)
				if _, err := openExecution(res); !errors.Is(err, daemon.ErrInvalidStartup) {
					t.Fatalf("openExecution(%s) err = %v, want ErrInvalidStartup", name, err)
				}
			})
		}
	})

	t.Run("openExecution requires finalization broker and effect receipt reader", func(t *testing.T) {
		h := newExecutionWiringHarness(t)
		res := h.resources()
		res.Broker = struct{ daemon.BrokerPort }{wiringBroker{}}
		if _, err := openExecution(res); !errors.Is(err, daemon.ErrInvalidStartup) {
			t.Fatalf("openExecution without FinalizationBroker err = %v, want ErrInvalidStartup", err)
		}
		res = h.resources()
		res.Journal = struct{ daemonExecutionJournal }{h.store}
		if _, err := openExecution(res); !errors.Is(err, daemon.ErrInvalidStartup) {
			t.Fatalf("openExecution without EffectReceiptReader err = %v, want ErrInvalidStartup", err)
		}
	})

	t.Run("planning constructs execution and wires the approved hook", func(t *testing.T) {
		testPlanningExecutionApprovedHook(t)
	})

	t.Run("openExecution wires handoff notify into scheduler, executor and shared park writer", func(t *testing.T) {
		testOpenExecutionHandoffNotifyAndParks(t, 1)
	})

	t.Run("executor reads the rebound generation from the store", func(t *testing.T) {
		testOpenExecutionHandoffNotifyAndParks(t, 3)
	})

	t.Run("daemon.Run reconciles execution scheduler and drains before daemon.stopped", func(t *testing.T) {
		testDaemonRunDrainsBeforeStopped(t)
		testDaemonRunAbortsOnReconcileFailure(t)
	})
}

func requireJournalState(t *testing.T, store *journalstore.Store, runID leaf.RunID, want leaf.RunState) {
	t.Helper()
	events, err := store.RunEvents(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := l0.FoldRunState(runID, events)
	if err != nil || state != want {
		t.Fatalf("journal state = %q, %v, want %q", state, err, want)
	}
}

func testPlanningExecutionApprovedHook(t *testing.T) {
	t.Helper()
	s := newPlanningSetup(t)
	s.config = fixedPlanningConfig(daemon.PlanningConfigSnapshot{
		Config: schemas.Config{
			Portals: []schemas.PortalPermissions{{Alias: "app"}},
			Agents:  schemas.AgentsConfig{DefaultModel: "mock", MaxIterations: 10, TimeoutSec: 60},
		},
		Generation: "gen-1",
	})
	planning, err := s.open()
	if err != nil {
		t.Fatalf("openDaemonPlanning: %v", err)
	}
	requirePlanningExecutionWired(t, planning)
	digest := seedPlanRun(t, s, planning.runs)
	shown := planning.planControl.Show(t.Context(), daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanShow,
		RunID: planControllerRunID, Peer: daemon.PeerIdentity{UID: s.owner},
	})
	if !shown.OK || shown.Plan == nil || shown.Plan.State != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("plan show = %+v", shown)
	}
	approved := planning.planControl.Approve(t.Context(), daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanApprove,
		RunID: planControllerRunID, PlanDigest: digest, RequestID: "approve-wire-1",
		Peer: daemon.PeerIdentity{UID: s.owner},
	})
	if !approved.OK || approved.Plan == nil || approved.Plan.State != leaf.RunStateExecuting {
		t.Fatalf("plan approve = %+v, want executing after OnApproved handoff", approved)
	}
	store := s.journal.Store
	requireJournalState(t, store, planControllerRunID, leaf.RunStateExecuting)
	planning.close()
	planning.close()
}

// Planning supports OpenRouter and step execution does not, so the daemon starts without the scheduler.
func TestOpenExecutionStaysOffForUnsupportedProvider(t *testing.T) {
	res := newExecutionWiringHarness(t).resources()
	var logs bytes.Buffer
	res.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	res.ProviderSelection = l0.ProviderSelection{Provider: leaf.ProviderOpenRouter, Model: "openai/gpt-4o-mini"}
	execution, err := openExecution(res)
	if err != nil || execution.handoff != nil || execution.scheduler != nil {
		t.Fatalf("openExecution = %+v, %v, want no execution and no error", execution, err)
	}
	if text := logs.String(); !strings.Contains(text, eventExecutionUnavailable) ||
		!strings.Contains(text, `"provider":"openrouter"`) {
		t.Fatalf("logs = %s, want one %s warning", text, eventExecutionUnavailable)
	}
}

func requirePlanningExecutionWired(t *testing.T, planning daemonPlanning) {
	t.Helper()
	if planning.planControl == nil || planning.controller == nil || planning.execution.handoff == nil ||
		planning.execution.scheduler == nil || planning.close == nil {
		t.Fatalf("planning wiring = %+v", planning)
	}
}

func testOpenExecutionHandoffNotifyAndParks(t *testing.T, generation uint64) {
	t.Helper()
	h := newExecutionWiringHarness(t)
	h.seedApprovedRun(t)
	if generation != 1 {
		if _, err := h.store.AppendInputs(t.Context(), []l1.JournalInput{
			portalActivatedInput(t, seedInstanceB, "/app", int(generation)),
			portalReboundInput(t, planControllerRunID, "app", "/app", generation),
		}); err != nil {
			t.Fatal(err)
		}
		h.portals = wiringActivePortals{instance: seedInstanceB}
	}
	resolveCalled := make(chan broker.PortalRef, 1)
	h.git.onResolve = func(
		_ context.Context, ref broker.PortalRef, _ string,
	) (l0.GitObjectFormat, l0.GitOID, error) {
		resolveCalled <- ref
		return "", "", errors.New("git resolve blocked")
	}
	committed := make(chan struct{}, 8)
	res := h.resources()
	res.Journal = &notifyingExecutionJournal{Store: h.store, committed: committed}
	execution, err := openExecution(res)
	if err != nil {
		t.Fatalf("openExecution: %v", err)
	}
	execution.scheduler.Start(t.Context())
	defer func() { _ = execution.scheduler.Wait(t.Context()) }()
	if reconcileErr := execution.scheduler.Reconcile(t.Context()); reconcileErr != nil {
		t.Fatalf("Reconcile: %v", reconcileErr)
	}
	// ReconcileApproved transitions the approved run to executing and notifies the scheduler.
	select {
	case ref := <-resolveCalled:
		if ref.Alias != "app" || ref.RepositoryID != "portal/app" || ref.Generation != generation {
			t.Fatalf("resolved ref = %+v, want portal/app under %d", ref, generation)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handoff Notify did not wake scheduler and invoke executor")
	}
	waitRunState(t, h.store, committed, planControllerRunID, leaf.RunStateParked)
	rows, err := h.store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	securityCount := 0
	for _, row := range rows {
		if row.ActionType == l1.JournalActionSecurityEvaluated {
			securityCount++
		}
	}
	if securityCount != 1 {
		t.Fatalf("security rows = %d, want 1 from wired ParkWriter", securityCount)
	}
}

type daemonRunOutcome struct {
	reason daemon.StopReason
	err    error
}

func assertActionBeforeStopped(t *testing.T, store *journalstore.Store, action string) {
	t.Helper()
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	actionSeq, stoppedSeq := int64(-1), int64(-1)
	for _, row := range rows {
		if row.ActionType == action {
			actionSeq = row.Sequence
		}
		if row.ActionType == daemon.EventDaemonStopped {
			stoppedSeq = row.Sequence
		}
	}
	if actionSeq < 0 || stoppedSeq < 0 || actionSeq >= stoppedSeq {
		t.Fatalf("actionSeq=%d stoppedSeq=%d, want %s before daemon.stopped", actionSeq, stoppedSeq, action)
	}
}

func testDaemonRunDrainsBeforeStopped(t *testing.T) {
	t.Helper()
	h := newExecutionWiringHarness(t)
	h.seedApprovedRun(t)
	entered := make(chan struct{})
	var recordOnce sync.Once
	h.git.onResolve = func(
		ctx context.Context, _ broker.PortalRef, _ string,
	) (l0.GitObjectFormat, l0.GitOID, error) {
		recordOnce.Do(func() { close(entered) })
		<-ctx.Done()
		payload, _ := json.Marshal(map[string]any{"stage": "drained"})
		_, _ = h.store.AppendInputs(context.WithoutCancel(ctx), []l1.JournalInput{{
			ID: "drain-marker-row", TraceID: string(planControllerRunID), Actor: "system",
			ActionType: "test.scheduler.drained", Payload: payload, Timestamp: time.Now().UTC(),
		}})
		return "", "", ctx.Err()
	}
	execution, err := openExecution(h.resources())
	if err != nil {
		t.Fatalf("openExecution: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan daemonRunOutcome, 1)
	go func() {
		reason, runErr := daemon.Run(ctx, daemon.Startup{
			InstanceID: "inst-wiring", Journal: h.store, ExecutionScheduler: execution.scheduler,
			Clock: time.Now, NewID: newUUIDv4, DrainLimit: 2 * time.Second,
			Logger: slog.New(slog.DiscardHandler),
		})
		done <- daemonRunOutcome{reason: reason, err: runErr}
	}()
	select {
	case <-entered:
	case res := <-done:
		t.Fatalf("daemon exited before scheduler reconciled: reason=%q err=%v", res.reason, res.err)
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timed out waiting for daemon.Run to reconcile scheduler")
	}
	cancel()
	res := <-done
	if res.err != nil || res.reason != daemon.StopReasonSignal {
		t.Fatalf("daemon.Run stop = %q %v, want signal nil", res.reason, res.err)
	}
	assertActionBeforeStopped(t, h.store, "test.scheduler.drained")
}

func testDaemonRunAbortsOnReconcileFailure(t *testing.T) {
	t.Helper()
	h := newExecutionWiringHarness(t)
	h.seedApprovedRun(t)
	h.reclaim.err = errors.New("stale container stuck")
	exec, err := openExecution(h.resources())
	if err != nil {
		t.Fatalf("openExecution: %v", err)
	}
	if err = exec.handoff.StartApprovedRun(t.Context(), planControllerRunID); err != nil {
		t.Fatalf("StartApprovedRun: %v", err)
	}
	startedPayload, _ := json.Marshal(map[string]any{
		"run_id": string(planControllerRunID), "step": 1, "round": 1,
		"attempt_id": "aaaaaaaa-0000-4000-8000-000000000001", "base_commit": strings.Repeat("0", 40),
	})
	if _, err = h.store.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "stale-attempt-start", TraceID: string(planControllerRunID), Actor: "system",
		ActionType: daemon.EventExecutionStepStarted, Payload: startedPayload, Timestamp: time.Now().UTC(),
	}}); err != nil {
		t.Fatal(err)
	}
	reason, runErr := daemon.Run(t.Context(), daemon.Startup{
		InstanceID: "inst-reconcile-fail", Journal: h.store, ExecutionScheduler: exec.scheduler,
		Clock: time.Now, NewID: newUUIDv4, DrainLimit: time.Second,
		Logger: slog.New(slog.DiscardHandler),
	})
	if runErr == nil || reason != daemon.StopReasonJournalFailed {
		t.Fatalf("daemon.Run on reconcile failure = %q %v, want journal_failed error", reason, runErr)
	}
}

// TestExecutionUsesPlanningBudgetInputs runs the built daemon with a system prompt over its budget. The kept
// length shows the cost target of the configuration, and the context window when there is no cost target.
// 90% of the smaller value is usable. The system prompt gets 20% of it and a fifth of the 20% that the request
// and the skills do not use.
func TestExecutionUsesPlanningBudgetInputs(t *testing.T) {
	for name, tt := range map[string]struct {
		config     string
		size, kept int
	}{
		"cost target":    {"[budget]\ncost_target_tokens_per_request = 26000\n", 30000, (4680 + 936) * 4},
		"context window": {"", 120000, (23040 + 4608) * 4},
	} {
		t.Run(name, func(t *testing.T) { assertSystemPromptBudget(t, tt.config, tt.size, tt.kept) })
	}
}

func assertSystemPromptBudget(t *testing.T, config string, size, kept int) {
	t.Helper()
	f := newExecScenarioFixture(t, execScenarioSingleWritePlan(), []string{
		scenarioChatReply(scenarioWriteTurn("src/a.txt", "covered")), scenarioChatReply(scenarioCompleteTurn()),
	}, "")
	blueprint := strings.ReplaceAll(execScenarioBlueprint, "Be concise.", strings.Repeat("=", size))
	path := filepath.Join(f.root, "Blueprints", "Agents", "coder.md")
	if err := os.WriteFile(path, []byte(blueprint), 0o600); err != nil {
		t.Fatal(err)
	}
	f.body += config
	d := f.start(t)
	f.activatePortal(t)
	f.approve(t)
	f.waitCommittedAndParked(t)
	d.stop()

	records := scenarioLogRecords(d.logs.String(), daemon.RecordExecutionPromptTruncated)
	if len(records) != 1 || records[0]["run_id"] != string(execScenarioRunID) || records[0]["step"] != float64(1) ||
		!reflect.DeepEqual(records[0]["sections"], []any{"system_prompt"}) {
		t.Fatalf("records = %v, want one cut of the system prompt", records)
	}
	bodies := f.server.recorded()
	if len(bodies) != 2 || !strings.Contains(bodies[0], strings.Repeat("=", kept)) ||
		strings.Contains(bodies[0], strings.Repeat("=", kept+1)) {
		t.Fatalf("provider calls = %d, want 2 with a system prompt of %d characters", len(bodies), kept)
	}
	if !strings.Contains(bodies[0], `Portal Root: .\n`) || strings.Contains(bodies[0], f.repo) {
		t.Fatalf("the portal block does not hide the host path: %s", bodies[0])
	}
}
