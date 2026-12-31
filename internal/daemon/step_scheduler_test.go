package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	schedulerAttemptA = "aaaaaaaa-0000-4000-8000-000000000001"
	schedulerAttemptB = "bbbbbbbb-0000-4000-8000-000000000002"
)

func executingStateEvents(
	t *testing.T, f *planFixture, runID leaf.RunID, digest leaf.Digest,
) []schemas.FactoryEvent {
	t.Helper()
	directory, err := l1.NewRunDirectory(string(runID), f.store)
	if err != nil {
		t.Fatal(err)
	}
	runRaw, err := directory.ReadRunContent(
		t.Context(), l1.RunSlot{Kind: l1.RunSlotRun, Item: "definition"},
	)
	if err != nil {
		t.Fatal(err)
	}
	runDigest := daemon.PlanReplyDigest(runRaw)
	events := make([]schemas.FactoryEvent, 0, 3)
	for _, state := range []leaf.RunState{
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
	} {
		eventDigest := digest
		if state == leaf.RunStatePlanning {
			eventDigest = runDigest
		}
		event, transitionErr := l0.TransitionRunState(runID, eventDigest, events, state)
		if transitionErr != nil {
			t.Fatal(transitionErr)
		}
		events = append(events, event)
	}
	return events
}

type schedulerState struct {
	mu      sync.Mutex
	runs    []leaf.RunID
	err     error
	events  map[leaf.RunID][]schemas.FactoryEvent
	block   chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (s *schedulerState) NonTerminalRuns(ctx context.Context) ([]leaf.RunID, error) {
	if s.entered != nil {
		s.once.Do(func() { close(s.entered) })
	}
	if s.block != nil {
		select {
		case <-s.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]leaf.RunID(nil), s.runs...), s.err
}

func (s *schedulerState) RunEvents(_ context.Context, runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return append([]schemas.FactoryEvent(nil), s.events[runID]...), nil
}

type schedulerProgress struct {
	mu       sync.Mutex
	progress map[leaf.RunID]l1.StepProgress
	fixCount func(leaf.RunID) int
	err      error
}

func (p *schedulerProgress) RunStepProgress(_ context.Context, runID leaf.RunID) (l1.StepProgress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return l1.StepProgress{}, p.err
	}
	progress, ok := p.progress[runID]
	if !ok {
		progress = l1.StepProgress{PendingStep: 1, PendingRound: 1}
	}
	if p.fixCount != nil {
		progress.FixIterations = p.fixCount(runID)
	}
	return progress, nil
}

type schedulerCall struct {
	runID leaf.RunID
	step  int
	grant schemas.ApprovalGrant
}

type schedulerExecutor struct {
	mu             sync.Mutex
	calls          []schedulerCall
	active         int
	maxActive      int
	onCall         func(ctx context.Context, call schedulerCall) (daemon.StepOutcome, error)
	commitCalls    []schedulerCommitCall
	onCommit       func(ctx context.Context, call schedulerCommitCall) (daemon.CommitStepOutcome, error)
	reconcileCalls []leaf.RunID
	onReconcile    func(ctx context.Context, runID leaf.RunID) (daemon.ReconcileOutcome, error)
}

type schedulerCommitCall struct {
	runID   leaf.RunID
	step    int
	grant   schemas.ApprovalGrant
	outcome daemon.StepOutcome
}

type commitDelegateExecutor struct {
	delegate       daemon.StepExecutor
	executeOutcome func() (daemon.StepOutcome, error)
	mu             sync.Mutex
	executeCalls   int
	commitResults  []daemon.CommitStepOutcome
}

func (e *commitDelegateExecutor) ExecuteStep(
	context.Context, leaf.RunID, int, schemas.ApprovalGrant,
) (daemon.StepOutcome, error) {
	e.mu.Lock()
	e.executeCalls++
	e.mu.Unlock()
	return e.executeOutcome()
}

func (e *commitDelegateExecutor) CommitAcceptedStep(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	outcome daemon.StepOutcome,
) (daemon.CommitStepOutcome, error) {
	result, err := e.delegate.CommitAcceptedStep(ctx, runID, step, grant, outcome)
	e.mu.Lock()
	e.commitResults = append(e.commitResults, result)
	e.mu.Unlock()
	return result, err
}

func (e *commitDelegateExecutor) IssueEffectIntent(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	outcome daemon.StepOutcome,
) (daemon.EffectIntentState, error) {
	return e.delegate.IssueEffectIntent(ctx, runID, step, grant, outcome)
}

func (e *commitDelegateExecutor) ReconcilePendingEffect(
	ctx context.Context, runID leaf.RunID,
) (daemon.ReconcileOutcome, error) {
	return e.delegate.ReconcilePendingEffect(ctx, runID)
}

func (e *commitDelegateExecutor) calls() (int, []daemon.CommitStepOutcome) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.executeCalls, append([]daemon.CommitStepOutcome(nil), e.commitResults...)
}

func newCommitDelegateScheduler(
	t *testing.T, rf *executorFixture, executor daemon.StepExecutor,
) *daemon.StepScheduler {
	t.Helper()
	events := append([]schemas.FactoryEvent(nil), rf.f.journal.events...)
	state := &schedulerState{
		runs: []leaf.RunID{planRunIDValue},
		events: map[leaf.RunID][]schemas.FactoryEvent{
			planRunIDValue: events,
		},
	}
	handoff, err := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
		ExecutionRuntime: testExecutionRuntime(rf.f, nil),
		Approvals:        rf.f.journal,
		Scanner:          &handoffScanner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(rf.f, nil),
		Parks:            rf.parks, State: state, Progress: rf.prog,
		Revisions: rf.f.journal,
		Handoff:   handoff, Executor: executor, Runtime: rf.h.runtime,
		Portals: newExecutorPortals(), ActivePortals: newExecutorPortals(), Git: &executorGitResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return scheduler
}

func (e *schedulerExecutor) CommitAcceptedStep(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant, outcome daemon.StepOutcome,
) (daemon.CommitStepOutcome, error) {
	call := schedulerCommitCall{runID: runID, step: step, grant: grant, outcome: outcome}
	e.mu.Lock()
	e.commitCalls = append(e.commitCalls, call)
	fn := e.onCommit
	e.mu.Unlock()
	if fn != nil {
		return fn(ctx, call)
	}
	return daemon.CommitStepOutcome{}, nil
}

func (e *schedulerExecutor) IssueEffectIntent(
	context.Context, leaf.RunID, int, schemas.ApprovalGrant, daemon.StepOutcome,
) (daemon.EffectIntentState, error) {
	return daemon.EffectIntentState{}, nil
}

func (e *schedulerExecutor) ReconcilePendingEffect(
	ctx context.Context, runID leaf.RunID,
) (daemon.ReconcileOutcome, error) {
	e.mu.Lock()
	e.reconcileCalls = append(e.reconcileCalls, runID)
	fn := e.onReconcile
	e.mu.Unlock()
	if fn != nil {
		return fn(ctx, runID)
	}
	return daemon.ReconcileOutcome{}, nil
}

func (e *schedulerExecutor) ExecuteStep(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
) (daemon.StepOutcome, error) {
	call := schedulerCall{runID: runID, step: step, grant: grant}
	e.mu.Lock()
	e.calls = append(e.calls, call)
	e.active++
	if e.active > e.maxActive {
		e.maxActive = e.active
	}
	fn := e.onCall
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.active--
		e.mu.Unlock()
	}()
	if fn != nil {
		return fn(ctx, call)
	}
	return daemon.StepOutcome{}, nil
}

func (e *schedulerExecutor) snapshot() (calls []schedulerCall, maxActive int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]schedulerCall(nil), e.calls...), e.maxActive
}

type schedulerFixture struct {
	f         *planFixture
	state     *schedulerState
	progress  *schedulerProgress
	executor  *schedulerExecutor
	runtime   *fakeRuntime
	handoff   *daemon.ExecutionHandoff
	parks     *daemon.ParkWriter
	scheduler *daemon.StepScheduler
}

func newSchedulerFixture(t *testing.T, handoffErr error) *schedulerFixture {
	t.Helper()
	return newSchedulerFixtureWith(t, handoffErr, nil)
}

func newSchedulerFixtureWith(
	t *testing.T, handoffErr error, configure func(*daemon.StepSchedulerConfig, *planFixture),
) *schedulerFixture {
	t.Helper()
	f := corePlanFixture(t)
	f.approved()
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
	executor := &schedulerExecutor{}
	runtime := newFakeRuntime()
	scanner := &handoffScanner{err: handoffErr}
	handoff := newTestHandoff(t, f, scanner, slog.New(slog.NewJSONHandler(f.logs, nil)))
	parks := newTestParkWriter(t, f)
	cfg := daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Parks:            parks, State: state, Progress: progress,
		Revisions: f.journal,
		Handoff:   handoff, Executor: executor, Runtime: runtime,
		Portals: newExecutorPortals(), ActivePortals: newExecutorPortals(), Git: &executorGitResolver{},
	}
	if configure != nil {
		configure(&cfg, f)
	}
	scheduler, err := daemon.NewStepScheduler(cfg)
	if err != nil {
		t.Fatalf("NewStepScheduler: %v", err)
	}
	return &schedulerFixture{
		f: f, state: state, progress: progress, executor: executor,
		runtime: runtime, handoff: handoff, parks: parks, scheduler: scheduler,
	}
}

//nolint:gocognit // The test checks serial execution and deduplication.
func TestStepSchedulerIsSerialAndDeduplicates(t *testing.T) {
	t.Run("serial two runs", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		secondRun := leaf.RunID("22222222-3333-4444-8555-666666666666")
		addSchedulerRun(t, f, secondRun)
		f.state.runs = []leaf.RunID{planRunIDValue, secondRun}
		started := make(chan schedulerCall, 2)
		release := make(chan struct{})
		first := true
		f.executor.onCall = func(_ context.Context, call schedulerCall) (daemon.StepOutcome, error) {
			started <- call
			if first {
				first = false
				<-release
			}
			return daemon.StepOutcome{}, nil
		}
		f.scheduler.Start(t.Context())
		if err := f.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		firstCall := <-started
		close(release)
		secondCall := <-started
		if firstCall.runID != planRunIDValue || secondCall.runID != secondRun {
			t.Fatalf("calls = %+v %+v", firstCall, secondCall)
		}
		calls, maxActive := f.executor.snapshot()
		if len(calls) != 2 || maxActive != 1 {
			t.Fatalf("calls = %d maxActive = %d, want 2 and 1", len(calls), maxActive)
		}
		if err := f.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
	})

	t.Run("dedup same run notify twice", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		f.state.runs = nil
		called := make(chan schedulerCall, 1)
		f.executor.onCall = func(_ context.Context, call schedulerCall) (daemon.StepOutcome, error) {
			called <- call
			return daemon.StepOutcome{}, nil
		}
		f.scheduler.Start(t.Context())
		f.scheduler.Notify(planRunIDValue)
		f.scheduler.Notify(planRunIDValue)
		if err := f.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		select {
		case <-called:
		case <-ctx.Done():
			t.Fatal("notified run did not execute")
		}
		if err := f.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		calls, maxActive := f.executor.snapshot()
		if len(calls) != 1 || calls[0].runID != planRunIDValue || maxActive != 1 {
			t.Fatalf("calls = %+v maxActive=%d, want one call", calls, maxActive)
		}
	})
}

func addSchedulerRun(t *testing.T, f *schedulerFixture, runID leaf.RunID) {
	t.Helper()
	directory, err := l1.NewRunDirectory(string(runID), f.f.store)
	if err != nil {
		t.Fatal(err)
	}
	run := f.f.run
	run.RunID = runID
	runBytes, err := schemas.EncodeRun(run)
	if err != nil {
		t.Fatal(err)
	}
	runSlot, _ := l1.NewRunSlot(l1.RunSlotRun, "definition")
	if _, err = directory.PublishRunContent(t.Context(), runSlot, runBytes); err != nil {
		t.Fatal(err)
	}
	planSlot, _ := l1.NewRunSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
	if _, err = directory.PublishRunContent(t.Context(), planSlot, f.f.planBytes); err != nil {
		t.Fatal(err)
	}
	f.f.appendPlanRevisionForRun(runID, daemon.EventPlanParsed, 1, f.f.planDigest)
	grantSlot, err := l1.NewRunSlot(l1.RunSlotGrant, f.f.grantSlots()[0])
	if err != nil {
		t.Fatal(err)
	}
	grantRaw, err := f.f.directory().ReadRunContent(t.Context(), grantSlot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = directory.PublishRunContent(t.Context(), grantSlot, grantRaw); err != nil {
		t.Fatal(err)
	}
	f.state.events[runID] = executingStateEvents(t, f.f, runID, f.f.planDigest)
	f.progress.progress[runID] = l1.StepProgress{PendingStep: 1, PendingRound: 1}
}

func TestStepSchedulerReadyBarrier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		f.state.runs = nil
		f.scheduler.Start(t.Context())
		f.scheduler.Notify(planRunIDValue)
		synctest.Wait()
		if calls, _ := f.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("worker ran before Reconcile: %+v", calls)
		}
		if err := f.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		synctest.Wait()
		calls, _ := f.executor.snapshot()
		if len(calls) != 1 || calls[0].runID != planRunIDValue {
			t.Fatalf("calls = %+v, want one run after Reconcile", calls)
		}
		if err := f.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
	})
}

func TestStepSchedulerReconcileErrorClosesReadyAndStopsWorker(t *testing.T) {
	cases := map[string]func(t *testing.T) *schedulerFixture{
		"executing runs": func(t *testing.T) *schedulerFixture {
			t.Helper()
			f := newSchedulerFixture(t, nil)
			f.state.err = errors.New("state failed")
			return f
		},
		"progress": func(t *testing.T) *schedulerFixture {
			t.Helper()
			f := newSchedulerFixture(t, nil)
			f.progress.err = errors.New("progress failed")
			return f
		},
		"reclaim attempt": func(t *testing.T) *schedulerFixture {
			t.Helper()
			f := newSchedulerFixture(t, nil)
			f.progress.progress[planRunIDValue] = l1.StepProgress{
				AttemptID: schedulerAttemptA, AttemptStep: 1, AttemptRound: 1,
				PendingStep: 1, PendingRound: 1,
			}
			f.runtime.reclaimAttemptErr = errors.New("reclaim failed")
			return f
		},
		"recovery": func(t *testing.T) *schedulerFixture {
			t.Helper()
			return newSchedulerFixture(t, errors.New("scanner failed"))
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			f := build(t)
			f.scheduler.Start(t.Context())
			if err := f.scheduler.Reconcile(t.Context()); err == nil {
				t.Fatal("Reconcile succeeded, want error")
			}
			timeoutCtx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if err := f.scheduler.Wait(timeoutCtx); err != nil {
				t.Fatalf("Wait after reconcile error = %v", err)
			}
			if name == "reclaim attempt" {
				assertReclaimFailureParked(t, f)
			}
		})
	}
}

func assertReclaimFailureParked(t *testing.T, f *schedulerFixture) {
	t.Helper()
	assertParkedWithEscalation(t, f, "effect_reconciliation_required", leaf.EscalationKindOutcomeUnknown)
	securityRows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
	if len(securityRows) != 1 {
		t.Fatalf("security rows = %d, want 1", len(securityRows))
	}
	event, err := schemas.DecodeSecurityEvent(securityRows[0].Payload, schemas.DefaultLimits())
	if err != nil || event.Outcome != schemas.SecurityOutcomeUnknown {
		t.Fatalf("security event = %+v, %v, want outcome_unknown", event, err)
	}
	records := f.f.records(daemon.RecordExecutionSchedulerResume)
	if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
		records[0]["step"] != float64(1) || records[0]["reason"] != "reclaim_failed" {
		t.Fatalf("reclaim failure log records = %v", records)
	}
}

func TestFixStepSchedulerReconcileFailureBlocksQueuedRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newSchedulerFixture(t, errors.New("scanner failed"))
		f.scheduler.Start(t.Context())
		f.scheduler.Notify(planRunIDValue)
		synctest.Wait()
		if err := f.scheduler.Reconcile(t.Context()); err == nil {
			t.Fatal("Reconcile succeeded, want error")
		}
		synctest.Wait()
		if calls, _ := f.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("executor ran %d times after failed Reconcile: %+v", len(calls), calls)
		}
		f.scheduler.Notify(planRunIDValue)
		synctest.Wait()
		if calls, _ := f.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("executor ran %d times after post-failure Notify: %+v", len(calls), calls)
		}
		if err := f.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait after reconcile error = %v", err)
		}
	})
}

func TestStepSchedulerQuarantinedPaths(t *testing.T) {
	t.Run("reconcile executing quarantined run parks with reason", func(t *testing.T) {
		for name, tc := range map[string]struct {
			inputReason string
			wantReason  string
		}{
			"explicit reason": {daemon.AttemptReasonStagingViolation, daemon.AttemptReasonStagingViolation},
			"empty fallback":  {"", daemon.AttemptReasonAttemptFailed},
		} {
			t.Run(name, func(t *testing.T) {
				testReconcileExecutingQuarantinedRun(t, tc.inputReason, tc.wantReason)
			})
		}
	})
	t.Run("reconcile already parked quarantined run is no-op", testReconcileAlreadyParkedQuarantinedRun)
	t.Run("runStep quarantined guard parks without executing", testRunStepQuarantinedGuard)
}

func testReconcileExecutingQuarantinedRun(t *testing.T, inputReason, wantReason string) {
	t.Helper()
	f := newSchedulerFixture(t, nil)
	f.progress.progress[planRunIDValue] = l1.StepProgress{
		PendingStep: 1, PendingRound: 1,
		TerminalAttemptAction: daemon.EventAttemptQuarantined,
		TerminalAttemptReason: inputReason,
	}
	f.scheduler.Start(t.Context())
	if err := f.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if err := f.scheduler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if calls, _ := f.executor.snapshot(); len(calls) != 0 {
		t.Fatalf("quarantined run executed: %+v", calls)
	}
	assertParkedWithEscalation(t, f, wantReason, leaf.EscalationKindBlocked)
}

func testReconcileAlreadyParkedQuarantinedRun(t *testing.T) {
	t.Helper()
	f := newSchedulerFixture(t, nil)
	if err := f.parks.ParkStepRun(
		t.Context(), planRunIDValue, daemon.AttemptReasonStagingViolation, f.f.grant(f.f.grantSlots()[0]), nil,
	); err != nil {
		t.Fatalf("ParkStepRun: %v", err)
	}
	parkedEvents := f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	f.state.events[planRunIDValue] = parkedEvents
	beforeCount := len(parkedEvents)
	f.progress.progress[planRunIDValue] = l1.StepProgress{
		PendingStep: 1, PendingRound: 1,
		TerminalAttemptAction: daemon.EventAttemptQuarantined,
		TerminalAttemptReason: daemon.AttemptReasonStagingViolation,
	}
	f.scheduler.Start(t.Context())
	if err := f.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if err := f.scheduler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if calls, _ := f.executor.snapshot(); len(calls) != 0 {
		t.Fatalf("already-parked quarantined run executed: %+v", calls)
	}
	if got := len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)); got != beforeCount {
		t.Fatalf("state events = %d, want unchanged %d", got, beforeCount)
	}
}

func testRunStepQuarantinedGuard(t *testing.T) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		f.state.runs = nil
		f.scheduler.Start(t.Context())
		if err := f.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		f.progress.mu.Lock()
		f.progress.progress[planRunIDValue] = l1.StepProgress{
			PendingStep: 1, PendingRound: 1,
			TerminalAttemptAction: daemon.EventAttemptQuarantined,
			TerminalAttemptReason: daemon.AttemptReasonStagingViolation,
		}
		f.progress.mu.Unlock()
		f.scheduler.Notify(planRunIDValue)
		synctest.Wait()
		if err := f.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if calls, _ := f.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("runStep executed quarantined run: %+v", calls)
		}
		assertParkedWithEscalation(t, f, daemon.AttemptReasonStagingViolation, leaf.EscalationKindBlocked)
	})
}

type schedulerServiceJournal struct {
	*planJournal
}

func (j *schedulerServiceJournal) EnsureSchema(context.Context) error { return nil }

type schedulerRunResult struct {
	reason daemon.StopReason
	err    error
}

func runSchedulerDaemon(
	ctx context.Context, startup daemon.Startup,
) <-chan schedulerRunResult {
	done := make(chan schedulerRunResult, 1)
	go func() {
		reason, err := daemon.Run(ctx, startup)
		done <- schedulerRunResult{reason: reason, err: err}
	}()
	return done
}

func TestDaemonStopDrainsExecution(t *testing.T) {
	f := newSchedulerFixture(t, nil)
	var cleanupRecorded sync.Once
	attemptStarted := make(chan struct{})
	f.executor.onCall = func(ctx context.Context, _ schedulerCall) (daemon.StepOutcome, error) {
		close(attemptStarted)
		<-ctx.Done()
		cleanupRecorded.Do(func() {
			_, err := f.f.journal.AppendInputs(context.WithoutCancel(ctx), []l1.JournalInput{{
				ID: "attempt-terminal-row", TraceID: planRunIDValue, Actor: "system",
				ActionType: "attempt.finished", Payload: []byte(`{"attempt_id":"` + schedulerAttemptA + `"}`),
				Timestamp: handoffClock(),
			}})
			if err != nil {
				t.Errorf("append terminal row: %v", err)
			}
		})
		return daemon.StepOutcome{}, ctx.Err()
	}
	journal := &schedulerServiceJournal{planJournal: f.f.journal}
	ctx, cancel := context.WithCancel(t.Context())
	done := runSchedulerDaemon(ctx, daemon.Startup{
		InstanceID: "inst-drain", Journal: journal, ExecutionScheduler: f.scheduler,
		Clock: handoffClock, NewID: f.f.newID, DrainLimit: 2 * time.Second,
		Logger: slog.New(slog.DiscardHandler),
	})
	select {
	case <-attemptStarted:
	case result := <-done:
		t.Fatalf("daemon stopped before attempt: reason=%q err=%v", result.reason, result.err)
	}
	cancel()
	result := <-done
	if result.err != nil || result.reason != daemon.StopReasonSignal {
		t.Fatalf("daemon stop = %q %v, want signal nil", result.reason, result.err)
	}
	assertTerminalBeforeStopped(t, f.f, "attempt.finished")
	if rows := f.f.journal.rowsOf("git.commit.created"); len(rows) != 0 {
		t.Fatalf("partial commit rows = %+v", rows)
	}
	if state := lastParkRunState(f.f); state != leaf.RunStateExecuting {
		t.Fatalf("run state after stop = %q, want executing", state)
	}
}

func assertTerminalBeforeStopped(t *testing.T, f *planFixture, terminalAction string) {
	t.Helper()
	terminalIndex, stoppedIndex := -1, -1
	for index, row := range f.journal.rows {
		if row.ActionType == terminalAction {
			terminalIndex = index
		}
		if row.ActionType == daemon.EventDaemonStopped {
			stoppedIndex = index
		}
	}
	if terminalIndex < 0 || stoppedIndex < 0 || terminalIndex > stoppedIndex {
		t.Fatalf("terminal=%d stopped=%d, want terminal before daemon.stopped", terminalIndex, stoppedIndex)
	}
}

//nolint:gocognit // The test checks drain order, timeout and nil guards.
func TestStepSchedulerWaitBeforeJournalClose(t *testing.T) {
	t.Run("wait completes before daemon.stopped", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		started := make(chan struct{})
		f.executor.onCall = func(ctx context.Context, _ schedulerCall) (daemon.StepOutcome, error) {
			close(started)
			<-ctx.Done()
			_, _ = f.f.journal.AppendInputs(context.WithoutCancel(ctx), []l1.JournalInput{{
				ID: "attempt-terminal-row", TraceID: planRunIDValue, Actor: "system",
				ActionType: "attempt.finished", Payload: []byte(`{}`), Timestamp: handoffClock(),
			}})
			return daemon.StepOutcome{}, ctx.Err()
		}
		journal := &schedulerServiceJournal{planJournal: f.f.journal}
		ctx, cancel := context.WithCancel(t.Context())
		done := runSchedulerDaemon(ctx, daemon.Startup{
			InstanceID: "inst-wait", Journal: journal, ExecutionScheduler: f.scheduler,
			Clock: handoffClock, NewID: f.f.newID, DrainLimit: 2 * time.Second,
			Logger: slog.New(slog.DiscardHandler),
		})
		<-started
		cancel()
		if result := <-done; result.err != nil {
			t.Fatalf("daemon stop: %q %v", result.reason, result.err)
		}
		assertTerminalBeforeStopped(t, f.f, "attempt.finished")
	})

	t.Run("timeout returns ErrDrainTimeout", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		started := make(chan struct{})
		release := make(chan struct{})
		f.executor.onCall = func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
			close(started)
			<-release
			return daemon.StepOutcome{}, nil
		}
		defer close(release)
		logs := &logBuffer{}
		journal := &schedulerServiceJournal{planJournal: f.f.journal}
		ctx, cancel := context.WithCancel(t.Context())
		done := runSchedulerDaemon(ctx, daemon.Startup{
			InstanceID: "inst-timeout", Journal: journal, ExecutionScheduler: f.scheduler,
			Clock: handoffClock, NewID: f.f.newID, DrainLimit: 50 * time.Millisecond,
			Logger: slog.New(slog.NewJSONHandler(logs, nil)),
		})
		<-started
		cancel()
		deadlineCtx, cancelDeadline := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancelDeadline()
		select {
		case result := <-done:
			if !errors.Is(result.err, daemon.ErrDrainTimeout) {
				t.Fatalf("daemon stop error = %v, want ErrDrainTimeout", result.err)
			}
		case <-deadlineCtx.Done():
			t.Fatal("daemon stop hung past drain timeout")
		}
		records := f.f.records(daemon.RecordExecutionSchedulerDrainTimeout)
		if len(records) != 1 {
			// Daemon logs use the service logger, not the plan fixture logger.
			records = jsonRecords(logs.String(), daemon.RecordExecutionSchedulerDrainTimeout)
		}
		if len(records) != 1 || records[0]["operation"] != "finish_lifecycle" ||
			records[0]["timeout_ms"] != float64(50) {
			t.Fatalf("drain timeout records = %v", records)
		}
	})

	t.Run("nil scheduler guards", func(t *testing.T) {
		var scheduler *daemon.StepScheduler
		scheduler.Notify(planRunIDValue)
		if err := scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("nil scheduler Wait = %v", err)
		}
		journal := newLifecycleJournal()
		ctx, cancel := context.WithCancel(t.Context())
		done := runSchedulerDaemon(ctx, daemon.Startup{
			InstanceID: "inst-nil", Journal: journal, Clock: handoffClock, NewID: serviceIDs(),
		})
		select {
		case <-journal.ready:
		case result := <-done:
			t.Fatalf("daemon stopped before ready: %q %v", result.reason, result.err)
		}
		cancel()
		if result := <-done; result.err != nil {
			t.Fatalf("nil scheduler stop = %q %v", result.reason, result.err)
		}
	})
}

func jsonRecords(text, message string) []map[string]any {
	records := []map[string]any{}
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		if line == "" {
			continue
		}
		record := map[string]any{}
		if json.Unmarshal([]byte(line), &record) != nil {
			continue
		}
		if record["msg"] == message {
			records = append(records, record)
		}
	}
	return records
}

func TestExecutingRunResumesAtStartup(t *testing.T) {
	f := newSchedulerFixture(t, nil)
	f.state.entered = make(chan struct{})
	f.state.block = make(chan struct{})
	started := make(chan schedulerCall, 1)
	f.executor.onCall = func(_ context.Context, call schedulerCall) (daemon.StepOutcome, error) {
		started <- call
		return daemon.StepOutcome{}, nil
	}
	f.scheduler.Start(t.Context())
	reconcileDone := make(chan error, 1)
	go func() { reconcileDone <- f.scheduler.Reconcile(t.Context()) }()
	<-f.state.entered
	select {
	case call := <-started:
		t.Fatalf("worker consumed run during reconciliation: %+v", call)
	default:
	}
	close(f.state.block)
	if err := <-reconcileDone; err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	call := <-started
	if call.runID != planRunIDValue || call.step != 1 {
		t.Fatalf("resumed call = %+v", call)
	}
	rows := f.f.journal.rowsOf(daemon.EventExecutionSchedulerResume)
	if len(rows) != 1 {
		t.Fatalf("resume rows = %d, want 1", len(rows))
	}
	records := f.f.records(daemon.RecordExecutionSchedulerResume)
	if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
		records[0]["step"] != float64(1) || records[0]["reason"] == "" {
		t.Fatalf("resume records = %v", records)
	}
	if err := f.scheduler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

//nolint:gocognit,gocyclo // The test checks missing and invalid grant parks.
func TestStartupExecutingRunWithoutGrantParks(t *testing.T) {
	cases := map[string]func(*schedulerFixture){
		"missing grant": func(f *schedulerFixture) {
			f.f.dropSlot(l1.RunSlotGrant, f.f.grantSlots()[0])
		},
		"invalid grant": func(f *schedulerFixture) {
			f.f.replaceSlot(l1.RunSlotGrant, f.f.grantSlots()[0], []byte("{"))
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			f := newSchedulerFixture(t, nil)
			edit(f)
			f.scheduler.Start(t.Context())
			if err := f.scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			if err := f.scheduler.Wait(t.Context()); err != nil {
				t.Fatalf("Wait: %v", err)
			}
			if calls, _ := f.executor.snapshot(); len(calls) != 0 {
				t.Fatalf("run with missing grant executed: %+v", calls)
			}
			assertParkedWithEscalation(t, f, daemon.PlanReasonApprovalBindingMissing,
				leaf.EscalationKindApprovalRequired)
			securityRows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(securityRows) != 1 {
				t.Fatalf("security rows = %d, want 1", len(securityRows))
			}
			event, err := schemas.DecodeSecurityEvent(securityRows[0].Payload, schemas.DefaultLimits())
			if err != nil || event.Outcome != schemas.SecurityOutcomeApprovalRequired ||
				event.Cause != "run parked for an approval" || event.EffectRef.IsSet() {
				t.Fatalf("security event = %+v, %v", event, err)
			}
			if securityRows[0].Actor != "system" || securityRows[0].TraceID != planRunIDValue ||
				securityRows[0].ID == "" || !securityRows[0].Timestamp.Equal(handoffClock()) {
				t.Fatalf("security row envelope = %+v", securityRows[0])
			}
			if len(f.f.journal.rowsOf("git.commit.created")) != 0 ||
				len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 0 {
				t.Fatal("park wrote effect or commit rows")
			}
		})
	}
}

func assertParkedWithEscalation(
	t *testing.T, f *schedulerFixture, reason string, kind leaf.EscalationKind,
) {
	t.Helper()
	events := f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	if len(events) == 0 || events[len(events)-1].RunState.Value != leaf.RunStateParked {
		t.Fatalf("last state event = %+v, want Parked", events)
	}
	park := events[len(events)-1]
	slot, err := l1.NewRunSlot(l1.RunSlotEscalation, escalationSlotID(reason))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.f.directory().ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatalf("escalation slot: %v", err)
	}
	escalation, err := schemas.DecodeEscalation(raw, schemas.DefaultLimits())
	if err != nil || escalation.Kind != kind || escalation.Context != reason {
		t.Fatalf("escalation = %+v, %v; want kind %q", escalation, err, kind)
	}
	if string(park.EscalationDigest.Value) != string(daemon.PlanReplyDigest(raw)) ||
		string(park.EscalationID.Value) != escalationSlotID(reason) {
		t.Fatalf("park event escalation = %+v", park)
	}
	runDigest := daemon.PlanReplyDigest(f.f.encodeRun(f.f.run))
	if park.ContentDigest != runDigest {
		t.Fatalf("park digest = %q, want run digest %q", park.ContentDigest, runDigest)
	}
}

func TestStartupRemovesStaleAttemptAndResumes(t *testing.T) {
	f := newSchedulerFixture(t, nil)
	f.progress.progress[planRunIDValue] = l1.StepProgress{
		AttemptID: schedulerAttemptA, AttemptStep: 1, AttemptRound: 1,
		PendingStep: 1, PendingRound: 1,
	}
	started := make(chan schedulerCall, 1)
	f.executor.onCall = func(_ context.Context, call schedulerCall) (daemon.StepOutcome, error) {
		started <- call
		return daemon.StepOutcome{}, nil
	}
	f.scheduler.Start(t.Context())
	if err := f.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	call := <-started
	if call.runID != planRunIDValue || call.step != 1 {
		t.Fatalf("resumed call = %+v", call)
	}
	if err := f.scheduler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	f.runtime.mu.Lock()
	reclaimed := f.runtime.attemptsReclaimed
	lastAttempt := f.runtime.lastReclaimedAttempt
	f.runtime.mu.Unlock()
	if reclaimed != 1 || lastAttempt != schedulerAttemptA {
		t.Fatalf("reclaimed=%d attempt=%q, want 1 %q", reclaimed, lastAttempt, schedulerAttemptA)
	}
	if len(f.f.journal.rowsOf(daemon.EventExecutionSchedulerResume)) != 1 {
		t.Fatal("missing scheduler resume row")
	}
	if len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
		t.Fatal("resume wrote a security row")
	}
}

func TestExportFailureParksRun(t *testing.T) {
	f := newExecutorFixture(t)
	f.broker.exportFn = func(
		context.Context, broker.PortalRef, l0.GitOID, broker.BaseTreeSink,
	) (l0.BaseExport, error) {
		return l0.BaseExport{}, errors.New("export refused")
	}
	if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	runs, _ := f.h.runtime.counts()
	if runs != 0 {
		t.Fatalf("worker ran %d times after export refusal", runs)
	}
	if strings.Contains(strings.Join(f.h.journal.actions(), ","), daemon.EventAttemptStarted) {
		t.Fatalf("export refusal started an attempt: %v", f.h.journal.actions())
	}
	ws := f.h.workspaces.last(t)
	if !reflect.DeepEqual(ws.released, []bool{false}) {
		t.Fatalf("workspace releases = %v, want release after export failure", ws.released)
	}
	events := f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	if len(events) == 0 || events[len(events)-1].RunState.Value != leaf.RunStateParked {
		t.Fatal("run was not parked")
	}
	escalation, err := schemas.DecodeEscalation(mustEscalation(t, f.f, "export_failed"), schemas.DefaultLimits())
	if err != nil || escalation.Kind != leaf.EscalationKindBlocked {
		t.Fatalf("escalation = %+v, %v", escalation, err)
	}
	rows := f.f.journal.rowsOf(daemon.EventExecutionStepFailed)
	if len(rows) != 1 || !strings.Contains(string(rows[0].Payload), `"reason":"export_failed"`) {
		t.Fatalf("step failed rows = %+v", rows)
	}
	if len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 ||
		len(f.f.journal.rowsOf("git.commit.created")) != 0 {
		t.Fatal("export failure wrote security or commit rows")
	}
}

//nolint:gocognit // The test checks repair selection, refusal and second round together.
func TestStepSchedulerRepairRoundQueuesCommittedStep(t *testing.T) {
	commit1 := l0.GitOID(strings.Repeat("1", 40))
	tree1 := l0.GitOID(strings.Repeat("2", 40))

	t.Run("repair mark queues committed step and clears after started", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newSchedulerFixture(t, nil)
			f.progress.mu.Lock()
			f.progress.progress[planRunIDValue] = l1.StepProgress{
				Committed: 1, Round: 1, Head: string(commit1), Tree: string(tree1),
				PendingStep: 2, PendingRound: 1,
			}
			f.progress.mu.Unlock()
			calls := make(chan schedulerCall, 4)
			f.executor.onCall = func(_ context.Context, call schedulerCall) (daemon.StepOutcome, error) {
				calls <- call
				f.progress.mu.Lock()
				f.progress.progress[planRunIDValue] = l1.StepProgress{
					Committed: 1, Round: 1, Head: string(commit1), Tree: string(tree1),
					AttemptID: schedulerAttemptA, AttemptStep: 1, AttemptRound: 2,
					PendingStep: 1, PendingRound: 2,
				}
				f.progress.mu.Unlock()
				return daemon.StepOutcome{Round: 2}, nil
			}
			f.scheduler.RequestRepair(planRunIDValue)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			f.scheduler.Start(ctx)
			if err := f.scheduler.Reconcile(ctx); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			first := waitSchedulerCall(ctx, t, calls)
			if first.step != 1 {
				t.Fatalf("first repair step = %d, want 1 (not next step 2)", first.step)
			}
			// The first step must finish before the retry, because the daemon reconciles only before step work.
			synctest.Wait()
			// The started row cleared the mark; a retry uses durable started progress at round 2.
			f.progress.mu.Lock()
			f.progress.progress[planRunIDValue] = l1.StepProgress{
				Committed: 1, Round: 1, Head: string(commit1), Tree: string(tree1),
				TerminalAttemptID: schedulerAttemptA, TerminalAttemptAction: daemon.EventAttemptFinished,
				PendingStep: 1, PendingRound: 2,
			}
			f.progress.mu.Unlock()
			if err := f.scheduler.Reconcile(ctx); err != nil {
				t.Fatalf("retry Reconcile: %v", err)
			}
			second := waitSchedulerCall(ctx, t, calls)
			if second.step != 1 {
				t.Fatalf("retry step = %d, want 1", second.step)
			}
			cancel()
			_ = f.scheduler.Wait(t.Context())
		})
	})

	t.Run("mark with no commit is refused", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newSchedulerFixture(t, nil)
			f.progress.mu.Lock()
			f.progress.progress[planRunIDValue] = l1.StepProgress{}
			f.progress.mu.Unlock()
			called := make(chan struct{}, 1)
			f.executor.onCall = func(_ context.Context, _ schedulerCall) (daemon.StepOutcome, error) {
				called <- struct{}{}
				return daemon.StepOutcome{}, nil
			}
			f.scheduler.RequestRepair(planRunIDValue)
			f.scheduler.Start(t.Context())
			if err := f.scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			synctest.Wait()
			select {
			case <-called:
				t.Fatal("repair mark without a commit queued step work")
			default:
			}
			_ = f.scheduler.Wait(t.Context())
		})
	})

	t.Run("second round commits instead of returning round one result", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		setPlanStepsForScheduler(t, f, 2)
		f.progress.mu.Lock()
		f.progress.progress[planRunIDValue] = l1.StepProgress{
			Committed: 1, Round: 1, Head: string(commit1), Tree: string(tree1),
			PendingStep: 2, PendingRound: 1,
		}
		f.progress.mu.Unlock()
		ws := workspaceForEffectTest("aaaaaaaa-0000-4000-8000-000000000001")
		commit2 := l0.GitOID(strings.Repeat("9", 40))
		done := make(chan struct{}, 2)
		f.executor.onCall = func(_ context.Context, _ schedulerCall) (daemon.StepOutcome, error) {
			return daemon.StepOutcome{Round: 2, AttemptID: ws.identity.AttemptID, Workspace: ws}, nil
		}
		f.executor.onCommit = func(_ context.Context, _ schedulerCommitCall) (daemon.CommitStepOutcome, error) {
			done <- struct{}{}
			return daemon.CommitStepOutcome{
				Action: l0.EffectActionExecute, Commit: commit2, Tree: tree1, Round: 2,
				EffectStatus: leaf.EffectStatusSucceeded, ObservedResult: string(commit2),
				Progress: l1.StepProgress{Committed: 2, Round: 2, Head: string(commit2), Tree: string(tree1)},
			}, nil
		}
		f.scheduler.RequestRepair(planRunIDValue)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		f.scheduler.Start(ctx)
		if err := f.scheduler.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("timed out waiting for repair commit")
		}
		calls, _ := f.executor.snapshot()
		if len(calls) != 1 || calls[0].step != 1 {
			t.Fatalf("execute calls = %+v, want one step 1 repair", calls)
		}
		f.executor.mu.Lock()
		commitCalls := append([]schedulerCommitCall(nil), f.executor.commitCalls...)
		f.executor.mu.Unlock()
		if len(commitCalls) != 1 || commitCalls[0].outcome.Round != 2 {
			t.Fatalf("commit calls = %+v, want round 2", commitCalls)
		}
		cancel()
		_ = f.scheduler.Wait(t.Context())
	})
}

func waitSchedulerCall(
	ctx context.Context, t *testing.T, calls <-chan schedulerCall,
) schedulerCall {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-ctx.Done():
		t.Fatal("timed out waiting for scheduler call")
		return schedulerCall{}
	}
}

func setPlanStepsForScheduler(t *testing.T, f *schedulerFixture, steps int) {
	t.Helper()
	planSteps := make([]schemas.PlanStep, steps)
	for index := range steps {
		planSteps[index] = schemas.PlanStep{
			Step: index + 1, Title: "Step", Description: "Run step",
			Actions: schemas.Set([]schemas.PlanAction{}),
		}
	}
	plan := schemas.Plan{
		Title: schemas.Set("Scheduler plan"), Description: "Multi step plan",
		Steps: schemas.Set(planSteps),
	}
	swapApprovedPlan(t, f.f, plan)
	f.f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
}

func TestStartedRepairRoundResumesAfterRestart(t *testing.T) {
	commit1 := l0.GitOID(strings.Repeat("1", 40))
	tree1 := l0.GitOID(strings.Repeat("2", 40))
	t.Run("pending started repair attempt resumes step one round two", func(t *testing.T) {
		f := newExecutorFixture(t)
		restarted := newRestartSchedulerFixture(t, f.f, l1.StepProgress{
			Committed: 1, Round: 1, Head: string(commit1), Tree: string(tree1),
			AttemptID: schedulerAttemptA, AttemptStep: 1, AttemptRound: 2,
			PendingStep: 1, PendingRound: 2,
		})
		calls := make(chan schedulerCall, 2)
		restarted.executor.onCall = func(_ context.Context, call schedulerCall) (daemon.StepOutcome, error) {
			calls <- call
			return daemon.StepOutcome{Round: 2}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		restarted.scheduler.Start(ctx)
		if err := restarted.scheduler.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		call := waitSchedulerCall(ctx, t, calls)
		if call.step != 1 {
			t.Fatalf("resumed step = %d, want 1 (repair round 2)", call.step)
		}
		if restarted.runtime.lastReclaimedAttempt != schedulerAttemptA {
			t.Fatalf("reclaimed attempt = %q, want %q",
				restarted.runtime.lastReclaimedAttempt, schedulerAttemptA)
		}
		cancel()
		_ = restarted.scheduler.Wait(t.Context())
	})

	t.Run("terminal started repair row selects step one round two", func(t *testing.T) {
		f := newExecutorFixture(t)
		restarted := newRestartSchedulerFixture(t, f.f, l1.StepProgress{
			Committed: 1, Round: 1, Head: string(commit1), Tree: string(tree1),
			TerminalAttemptID: schedulerAttemptA, TerminalAttemptAction: daemon.EventAttemptFinished,
			PendingStep: 1, PendingRound: 2,
		})
		calls := make(chan schedulerCall, 2)
		restarted.executor.onCall = func(_ context.Context, call schedulerCall) (daemon.StepOutcome, error) {
			calls <- call
			return daemon.StepOutcome{Round: 2}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		restarted.scheduler.Start(ctx)
		if err := restarted.scheduler.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		call := waitSchedulerCall(ctx, t, calls)
		if call.step != 1 {
			t.Fatalf("resumed step = %d, want 1", call.step)
		}
		if restarted.runtime.lastReclaimedAttempt != "" {
			t.Fatalf("reclaimed terminal attempt %q", restarted.runtime.lastReclaimedAttempt)
		}
		cancel()
		_ = restarted.scheduler.Wait(t.Context())
	})
}

//nolint:gocognit,gocyclo // The test checks every accepted, returned, parked and failing branch together.
func TestStepExecutorCommitAcceptedStepOnlyForAccepted(t *testing.T) {
	t.Run("non-quarantined accepted outcome commits once", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		ws := workspaceForEffectTest("aaaaaaaa-0000-4000-8000-000000000001")
		done := make(chan struct{}, 2)
		f.executor.onCall = func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
			return daemon.StepOutcome{
				Round: 1, AttemptID: ws.identity.AttemptID, Workspace: ws,
				Base: l0.BaseExport{ObjectFormat: l0.GitObjectFormatSHA1},
			}, nil
		}
		f.executor.onCommit = func(context.Context, schedulerCommitCall) (daemon.CommitStepOutcome, error) {
			done <- struct{}{}
			return daemon.CommitStepOutcome{
				Action: l0.EffectActionExecute, Commit: l0.GitOID(strings.Repeat("3", 40)),
				Tree: l0.GitOID(strings.Repeat("4", 40)), Round: 1,
				EffectStatus: leaf.EffectStatusSucceeded,
				Progress:     l1.StepProgress{Committed: 1, Round: 1},
			}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		f.scheduler.Start(ctx)
		if err := f.scheduler.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("timed out waiting for CommitAcceptedStep")
		}
		f.executor.mu.Lock()
		commits := append([]schedulerCommitCall(nil), f.executor.commitCalls...)
		f.executor.mu.Unlock()
		if len(commits) != 1 || commits[0].step != 1 ||
			commits[0].outcome.Workspace != ws {
			t.Fatalf("commit calls = %+v", commits)
		}
		cancel()
		_ = f.scheduler.Wait(t.Context())
	})

	t.Run("quarantined outcome never commits", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		ws := workspaceForEffectTest("aaaaaaaa-0000-4000-8000-000000000001")
		done := make(chan struct{}, 2)
		f.executor.onCall = func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
			done <- struct{}{}
			return daemon.StepOutcome{
				Round: 1, AttemptID: ws.identity.AttemptID, Workspace: ws,
				Quarantined: true, Held: true,
			}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		f.scheduler.Start(ctx)
		if err := f.scheduler.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("timed out waiting for quarantined ExecuteStep")
		}
		f.executor.mu.Lock()
		commits := len(f.executor.commitCalls)
		f.executor.mu.Unlock()
		if commits != 0 {
			t.Fatalf("quarantined outcome called CommitAcceptedStep %d times", commits)
		}
		cancel()
		_ = f.scheduler.Wait(t.Context())
	})

	t.Run("return_recorded skips broker and does not append finished or notify", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rf := newExecutorFixture(t)
			format := rf.opts.format
			candidate := candidateForAction(t, format, "hello")
			candidateTree, _ := l0.TreeObjectOID(candidate)
			intent := makeEffectIntent(
				t, planRunIDValue, 1, 1, rf.grant, format, rf.opts.resolved,
				candidateTree, l0.ZeroGitOID(format), "2026-03-04T05:06:07Z",
			)
			publishEffectSlotForTest(t, rf.f, intent.effectID, intent.raw)
			appendEffectIntentAndStatusForTest(t, rf.f, intent, leaf.EffectStatusSucceeded)
			head := l0.GitOID(strings.Repeat("e", hexLengthForFormat(format)))
			rf.prog.set(l1.StepProgress{
				Head: string(head), PendingStep: 1, PendingRound: 1,
			})
			ws := workspaceForEffectTest("aaaaaaaa-0000-4000-8000-000000000001")
			outcome := outcomeForEffectTest(
				t, rf, emptyBase(format), candidate, ws, 1, rf.opts.resolved,
			)
			rf.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
				t.Error("broker called for return_recorded")
				return broker.CommitResult{}, errors.New("unexpected broker call")
			}
			calls := 0
			executor := &commitDelegateExecutor{
				delegate: rf.exec,
				executeOutcome: func() (daemon.StepOutcome, error) {
					calls++
					if calls == 1 {
						return outcome, nil
					}
					return daemon.StepOutcome{}, errors.New("duplicate execution")
				},
			}
			scheduler := newCommitDelegateScheduler(t, rf, executor)
			scheduler.Start(t.Context())
			if err := scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			synctest.Wait()
			executeCalls, commits := executor.calls()
			if executeCalls != 1 {
				t.Fatalf("ExecuteStep calls = %d, want 1 (no Notify re-dispatch)", executeCalls)
			}
			if len(commits) != 1 || commits[0].Action != l0.EffectActionReturnRecorded ||
				commits[0].Commit != "" || commits[0].Tree != "" ||
				commits[0].ObservedResult != "commit-recorded" {
				t.Fatalf("return_recorded outcome = %+v", commits)
			}
			if len(rf.broker.commitReqs) != 0 {
				t.Fatalf("broker commits = %d, want 0", len(rf.broker.commitReqs))
			}
			if len(rf.f.journal.rowsOf(daemon.EventExecutionStepFinished)) != 0 ||
				len(rf.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 ||
				len(rf.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
				t.Fatal("return_recorded fabricated commit, finished or security rows")
			}
			if len(rf.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 1 ||
				len(rf.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 1 {
				t.Fatal("return_recorded appended duplicate effect events")
			}
			if !reflect.DeepEqual(ws.released, []bool{false}) {
				t.Fatalf("workspace releases = %v, want [false]", ws.released)
			}
			_ = scheduler.Wait(t.Context())
		})
	})

	t.Run("park_reconciliation skips broker and parks once with one caller row", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rf := newExecutorFixture(t)
			format := rf.opts.format
			candidate := candidateForAction(t, format, "hello")
			candidateTree, _ := l0.TreeObjectOID(candidate)
			intent := makeEffectIntent(
				t, planRunIDValue, 1, 1, rf.grant, format, rf.opts.resolved,
				candidateTree, l0.ZeroGitOID(format), "2026-03-04T05:06:07Z",
			)
			publishEffectSlotForTest(t, rf.f, intent.effectID, intent.raw)
			appendEffectIntentAndStatusForTest(t, rf.f, intent, leaf.EffectStatusIntended)
			rf.prog.set(l1.StepProgress{PendingStep: 1, PendingRound: 1})
			ws := workspaceForEffectTest("aaaaaaaa-0000-4000-8000-000000000001")
			outcome := outcomeForEffectTest(
				t, rf, emptyBase(format), candidate, ws, 1, rf.opts.resolved,
			)
			rf.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
				t.Error("broker called for park_reconciliation")
				return broker.CommitResult{}, errors.New("unexpected broker call")
			}
			executor := &commitDelegateExecutor{
				delegate: rf.exec,
				executeOutcome: func() (daemon.StepOutcome, error) {
					return outcome, nil
				},
			}
			scheduler := newCommitDelegateScheduler(t, rf, executor)
			stateBefore := len(rf.f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			scheduler.Start(t.Context())
			if err := scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			synctest.Wait()
			executeCalls, commits := executor.calls()
			if executeCalls != 1 {
				t.Fatalf("ExecuteStep calls = %d, want 1", executeCalls)
			}
			if len(commits) != 1 || commits[0].Action != l0.EffectActionParkReconciliation ||
				!commits[0].Parked || commits[0].Reason != "effect_reconciliation_required" {
				t.Fatalf("park outcome = %+v", commits)
			}
			if len(rf.broker.commitReqs) != 0 {
				t.Fatalf("broker commits = %d, want 0", len(rf.broker.commitReqs))
			}
			stateEvents := rf.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
			if len(stateEvents) != stateBefore+1 ||
				stateEvents[len(stateEvents)-1].RunState.Value != leaf.RunStateParked {
				t.Fatalf("state events = %d -> %d, want one Parked transition",
					stateBefore, len(stateEvents))
			}
			securityRows := rf.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(securityRows) != 1 {
				t.Fatalf("security rows = %d, want 1 caller row", len(securityRows))
			}
			assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
				"effect outcome is unknown and needs reconciliation", string(intent.effectID))
			if len(rf.f.journal.rowsOf(daemon.EventExecutionStepFinished)) != 0 ||
				len(rf.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
				t.Fatal("park_reconciliation fabricated finished or commit rows")
			}
			if len(rf.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 1 ||
				len(rf.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 0 {
				t.Fatal("park_reconciliation appended effect rows")
			}
			if !reflect.DeepEqual(ws.released, []bool{false}) {
				t.Fatalf("workspace releases = %v, want [false]", ws.released)
			}
			_ = scheduler.Wait(t.Context())
		})
	})

	t.Run("commit error logs failure and parks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newSchedulerFixture(t, nil)
			ws := workspaceForEffectTest("aaaaaaaa-0000-4000-8000-000000000001")
			f.executor.onCall = func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
				return daemon.StepOutcome{
					Round: 1, AttemptID: ws.identity.AttemptID, Workspace: ws,
				}, nil
			}
			f.executor.onCommit = func(context.Context, schedulerCommitCall) (daemon.CommitStepOutcome, error) {
				return daemon.CommitStepOutcome{}, errors.New("commit failed")
			}
			f.scheduler.Start(t.Context())
			if err := f.scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			synctest.Wait()
			records := f.f.records(daemon.RecordExecutionStepCommitFailed)
			if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
				records[0]["step"] != float64(1) || records[0]["reason"] != "commit_failed" {
				t.Fatalf("commit failure records = %+v", records)
			}
			if calls, _ := f.executor.snapshot(); len(calls) != 1 {
				t.Fatalf("ExecuteStep calls = %d, want 1", len(calls))
			}
			assertParkedWithEscalation(t, f, "attempt_failed", leaf.EscalationKindBlocked)
			_ = f.scheduler.Wait(t.Context())
		})
	})
}

func TestStepExecutorRunsStepsInOrder(t *testing.T) {
	f := newSchedulerFixture(t, nil)
	setPlanStepsForScheduler(t, f, 2)
	commit1 := l0.GitOID(strings.Repeat("5", 40))
	tree1 := l0.GitOID(strings.Repeat("6", 40))
	commit2 := l0.GitOID(strings.Repeat("7", 40))
	tree2 := l0.GitOID(strings.Repeat("8", 40))
	ws1 := workspaceForEffectTest("aaaaaaaa-0000-4000-8000-000000000001")
	ws2 := workspaceForEffectTest("bbbbbbbb-0000-4000-8000-000000000002")
	commitDone := make(chan int, 4)
	commitAction := l0.EffectActionExecute
	f.executor.onCall = func(_ context.Context, call schedulerCall) (daemon.StepOutcome, error) {
		ws := ws1
		if call.step == 2 {
			ws = ws2
		}
		return daemon.StepOutcome{
			Round: 1, AttemptID: ws.identity.AttemptID, Workspace: ws,
			Base: l0.BaseExport{ObjectFormat: l0.GitObjectFormatSHA1},
		}, nil
	}
	f.executor.onCommit = func(_ context.Context, call schedulerCommitCall) (daemon.CommitStepOutcome, error) {
		commitDone <- call.step
		if call.step == 1 {
			f.progress.mu.Lock()
			f.progress.progress[planRunIDValue] = l1.StepProgress{
				Committed: 1, Round: 1, Head: string(commit1), Tree: string(tree1),
				PendingStep: 2, PendingRound: 1,
			}
			f.progress.mu.Unlock()
			return daemon.CommitStepOutcome{
				Action: commitAction, Commit: commit1, Tree: tree1, Round: 1,
				EffectStatus: leaf.EffectStatusSucceeded, Progress: f.progressSnapshot(),
			}, nil
		}
		f.progress.mu.Lock()
		f.progress.progress[planRunIDValue] = l1.StepProgress{
			Committed: 2, Round: 1, Head: string(commit2), Tree: string(tree2),
			PendingStep: 3, PendingRound: 1,
		}
		f.progress.mu.Unlock()
		return daemon.CommitStepOutcome{
			Action: commitAction, Commit: commit2, Tree: tree2, Round: 1,
			EffectStatus: leaf.EffectStatusSucceeded, Progress: f.progressSnapshot(),
		}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	f.scheduler.Start(ctx)
	if err := f.scheduler.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	for range 2 {
		select {
		case <-commitDone:
		case <-ctx.Done():
			t.Fatal("timed out waiting for two step commits")
		}
	}
	calls, maxActive := f.executor.snapshot()
	if len(calls) != 2 || calls[0].step != 1 || calls[1].step != 2 || maxActive != 1 {
		t.Fatalf("calls = %+v maxActive=%d, want steps 1 then 2 serial", calls, maxActive)
	}
	f.executor.mu.Lock()
	commits := append([]schedulerCommitCall(nil), f.executor.commitCalls...)
	f.executor.mu.Unlock()
	if len(commits) != 2 || commits[0].outcome.Workspace != ws1 ||
		commits[1].outcome.Workspace != ws2 {
		t.Fatalf("commit workspaces not separate: %+v", commits)
	}
	cancel()
	_ = f.scheduler.Wait(t.Context())
}

func (p *schedulerProgress) snapshotForTest() l1.StepProgress {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.progress[planRunIDValue]
}

func (f *schedulerFixture) progressSnapshot() l1.StepProgress {
	return f.progress.snapshotForTest()
}

type realExecutorSchedulerFixture struct {
	f         *executorFixture
	state     *schedulerState
	scheduler *daemon.StepScheduler
	commit    l0.GitOID
	tree      l0.GitOID
}

func newRealExecutorSchedulerFixture(t *testing.T) *realExecutorSchedulerFixture {
	t.Helper()
	f := newExecutorFixture(t)
	format := l0.GitObjectFormatSHA1
	base := emptyBase(format)
	candidate := candidateForAction(t, format, "hello")
	configureScopeAttempt(t, f, base, candidate, []string{"src/a.txt"}, nil)
	tree, err := l0.TreeObjectOID(candidate)
	if err != nil {
		t.Fatal(err)
	}
	commit := l0.GitOID(strings.Repeat("d", 40))
	f.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
		f.prog.set(l1.StepProgress{
			Committed: 1, Round: 1, Head: string(commit), Tree: string(tree),
			PendingStep: 2, PendingRound: 1,
		})
		return broker.CommitResult{Commit: commit, TreeOID: tree}, nil
	}
	events := append([]schemas.FactoryEvent(nil), f.f.journal.events...)
	state := &schedulerState{
		runs:   []leaf.RunID{planRunIDValue},
		events: map[leaf.RunID][]schemas.FactoryEvent{planRunIDValue: events},
	}
	handoff, err := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
		ExecutionRuntime: testExecutionRuntime(f.f, nil),
		Approvals:        f.f.journal, Scanner: &handoffScanner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f.f, nil),
		Parks:            f.parks, State: state, Progress: f.prog,
		Revisions: f.f.journal,
		Handoff:   handoff, Executor: f.exec, Runtime: f.h.runtime,
		Portals: newExecutorPortals(), ActivePortals: newExecutorPortals(), Git: &executorGitResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &realExecutorSchedulerFixture{
		f: f, state: state, scheduler: scheduler, commit: commit, tree: tree,
	}
}

//nolint:gocognit // The test checks scheduler commit, park and journal evidence together.
func TestRunParksAfterLastStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := newRealExecutorSchedulerFixture(t)
		state.scheduler.Start(t.Context())
		if err := state.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		synctest.Wait()
		if lastParkRunState(state.f.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(state.f.f))
		}
		if err := state.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if state.f.prog.snapshot().Head != string(state.commit) ||
			state.f.prog.snapshot().Tree != string(state.tree) {
			t.Fatalf("final progress = %+v", state.f.prog.snapshot())
		}
		rows := state.f.f.journal.rowsOf(daemon.EventGitCommitCreated)
		if len(rows) != 1 {
			t.Fatalf("commit rows = %d, want 1", len(rows))
		}
		escalation := mustEscalation(t, state.f.f, "verification_unported")
		decoded, err := schemas.DecodeEscalation(escalation, schemas.DefaultLimits())
		if err != nil || decoded.Kind != leaf.EscalationKindBlocked ||
			decoded.Context != "verification_unported" {
			t.Fatalf("escalation = %+v, %v", decoded, err)
		}
		if len(state.f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != 4 {
			t.Fatal("final park did not append one run state transition")
		}
		if len(state.f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
			t.Fatal("verification_unported park wrote a security row")
		}
		if len(state.f.f.journal.rowsOf(daemon.EventExecutionStepFinished)) != 1 {
			t.Fatal("final step did not append execution.step.finished")
		}
	})
}

//nolint:gocognit // The test checks journal payload reconstruction across commit rows.
func TestFinalHeadReconstructableFromJournal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := newRealExecutorSchedulerFixture(t)
		state.scheduler.Start(t.Context())
		if err := state.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		synctest.Wait()
		if lastParkRunState(state.f.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(state.f.f))
		}
		if err := state.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		rows := state.f.f.journal.rowsOf(daemon.EventGitCommitCreated)
		if len(rows) != 1 {
			t.Fatalf("commit rows = %d, want 1", len(rows))
		}
		payload := decodeRowPayload(t, rows[0])
		if payload["run_id"] != planRunIDValue || payload["step"] != float64(1) ||
			payload["round"] != float64(1) || payload["commit"] != string(state.commit) ||
			payload["tree"] != string(state.tree) {
			t.Fatalf("final commit payload = %v", payload)
		}
		finished := state.f.f.journal.rowsOf(daemon.EventExecutionStepFinished)
		if len(finished) != 1 {
			t.Fatalf("finished rows = %d, want 1", len(finished))
		}
		finishedPayload := decodeRowPayload(t, finished[0])
		if finishedPayload["commit"] != string(state.commit) ||
			finishedPayload["tree"] != string(state.tree) {
			t.Fatalf("finished payload = %v", finishedPayload)
		}
	})
}

func TestSchedulerStopsAfterFinalPark(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := newRealExecutorSchedulerFixture(t)
		state.scheduler.Start(t.Context())
		if err := state.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		synctest.Wait()
		if lastParkRunState(state.f.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(state.f.f))
		}
		state.state.mu.Lock()
		state.state.events[planRunIDValue] = append(
			[]schemas.FactoryEvent(nil), state.f.f.journal.events...)
		state.state.runs = nil
		state.state.mu.Unlock()
		state.f.h.workspaces.mu.Lock()
		preparedBefore := len(state.f.h.workspaces.prepared)
		state.f.h.workspaces.mu.Unlock()
		state.scheduler.Notify(planRunIDValue)
		synctest.Wait()
		state.f.h.workspaces.mu.Lock()
		preparedAfter := len(state.f.h.workspaces.prepared)
		state.f.h.workspaces.mu.Unlock()
		if preparedAfter != preparedBefore {
			t.Fatal("scheduler prepared another attempt after final park")
		}
		if err := state.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
	})
}

func TestStepSchedulerRejectsInconsistentPendingRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		setPlanStepsForScheduler(t, f, 2)
		f.progress.mu.Lock()
		f.progress.progress[planRunIDValue] = l1.StepProgress{
			Committed: 1, Round: 2, Head: strings.Repeat("a", 40),
			Tree: strings.Repeat("b", 40), PendingStep: 1, PendingRound: 2,
		}
		f.progress.mu.Unlock()
		f.scheduler.Start(t.Context())
		if err := f.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		synctest.Wait()
		if calls, _ := f.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("inconsistent pending round executed: %+v", calls)
		}
		assertParkedWithEscalation(t, f, "attempt_failed", leaf.EscalationKindBlocked)
		if err := f.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
	})
}

func TestStepSchedulerMissingEffectSlotParks(t *testing.T) {
	f := newSchedulerFixture(t, nil)
	f.progress.err = l0.ErrEffectSlotInvalid
	if err := f.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if calls, _ := f.executor.snapshot(); len(calls) != 0 {
		t.Fatalf("missing effect slot executed step: %+v", calls)
	}
	assertParkedWithEscalation(t, f, "effect_reconciliation_required",
		leaf.EscalationKindOutcomeUnknown)
	securityRows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
	if len(securityRows) != 1 {
		t.Fatalf("security rows = %d, want 1", len(securityRows))
	}
	assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
		"run parked for an unknown effect outcome", "")
}

func TestFixStepSchedulerLogsParkFailureOnProgressError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		f.state.runs = nil
		f.scheduler.Start(t.Context())
		if err := f.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		f.progress.err = l0.ErrEffectSlotInvalid
		f.f.journal.failCommit = errors.New("park unavailable")
		f.scheduler.Notify(planRunIDValue)
		synctest.Wait()
		logs := f.f.records(daemon.RecordExecutionParkFailed)
		if len(logs) != 1 {
			t.Fatalf("park failure logs = %+v, want 1", logs)
		}
		if logs[0]["run_id"] != planRunIDValue || logs[0]["reason"] != "park_failed" {
			t.Fatalf("park failure log = %+v", logs[0])
		}
		if calls, _ := f.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("progress failure executed step: %+v", calls)
		}
		if err := f.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
	})
}

//nolint:gocognit,gocyclo // The test checks restart and reconciled-final-effect park paths together.
func TestFinalVerificationParkRecoversAfterRestart(t *testing.T) {
	commit := l0.GitOID(strings.Repeat("a", 40))
	tree := l0.GitOID(strings.Repeat("b", 40))
	t.Run("restart after final commit before park", func(t *testing.T) {
		f := newExecutorFixture(t)
		restarted := newRestartSchedulerFixture(t, f.f, l1.StepProgress{
			Committed: 1, Round: 1, Head: string(commit), Tree: string(tree),
			PendingStep: 2, PendingRound: 1,
		})
		if err := restarted.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if calls, _ := restarted.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("restart after final commit executed next step: %+v", calls)
		}
		if lastParkRunState(f.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(f.f))
		}
		escalation, err := schemas.DecodeEscalation(
			mustEscalation(t, f.f, "verification_unported"), schemas.DefaultLimits(),
		)
		if err != nil || escalation.Kind != leaf.EscalationKindBlocked ||
			escalation.Context != "verification_unported" {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		if len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
			t.Fatal("verification_unported recovery park wrote a security row")
		}
	})

	t.Run("final effect reconcile parks verification unported", func(t *testing.T) {
		f := newExecutorFixture(t)
		intent := &schemas.EffectIntent{
			EffectID: mustEffectIDForTest(t, planRunIDValue, 1, 1),
			RunID:    planRunIDValue,
		}
		restarted := newRestartSchedulerFixture(t, f.f, l1.StepProgress{
			PendingStep: 1, PendingRound: 1, EffectIntent: intent,
			EffectStatus: leaf.EffectStatusIntended,
		})
		restarted.executor.onReconcile = func(
			context.Context, leaf.RunID,
		) (daemon.ReconcileOutcome, error) {
			progress := l1.StepProgress{
				Committed: 1, Round: 1, Head: string(commit), Tree: string(tree),
				PendingStep: 2, PendingRound: 1,
			}
			return daemon.ReconcileOutcome{
				Status: leaf.EffectStatusSucceeded, Progress: progress,
			}, nil
		}
		if err := restarted.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if len(restarted.executor.reconcileCalls) != 1 {
			t.Fatalf("reconcile calls = %d, want 1", len(restarted.executor.reconcileCalls))
		}
		if calls, _ := restarted.executor.snapshot(); len(calls) != 0 {
			t.Fatalf("final reconcile executed next step: %+v", calls)
		}
		if lastParkRunState(f.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(f.f))
		}
		escalation, err := schemas.DecodeEscalation(
			mustEscalation(t, f.f, "verification_unported"), schemas.DefaultLimits(),
		)
		if err != nil || escalation.Kind != leaf.EscalationKindBlocked ||
			escalation.Context != "verification_unported" {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		if len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
			t.Fatal("verification_unported reconcile park wrote a security row")
		}
	})
}

//nolint:gocognit // The test checks orphan removal and cleanup failure together.
func TestStartupRemovesOrphanEffectSlotWithoutIntent(t *testing.T) {
	t.Run("orphan slot removed before execution", func(t *testing.T) {
		f := newExecutorFixture(t)
		format := l0.GitObjectFormatSHA1
		candidate := candidateForAction(t, format, "hello")
		candidateTree, _ := l0.TreeObjectOID(candidate)
		intent := makeEffectIntent(
			t, planRunIDValue, 1, 1, f.grant, format, f.opts.resolved,
			candidateTree, l0.ZeroGitOID(format), "2026-03-04T05:06:07Z",
		)
		publishEffectSlotForTest(t, f.f, intent.effectID, intent.raw)
		f.prog.progress = l1.StepProgress{
			PendingStep: 1, PendingRound: 1, EffectIntent: &intent.intent,
			EffectStatus: leaf.EffectStatusIntended,
		}
		events := append([]schemas.FactoryEvent(nil), f.f.journal.events...)
		state := &schedulerState{
			runs:   []leaf.RunID{planRunIDValue},
			events: map[leaf.RunID][]schemas.FactoryEvent{planRunIDValue: events},
		}
		handoff, _ := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
			ExecutionRuntime: testExecutionRuntime(f.f, nil),
			Approvals:        f.f.journal, Scanner: &handoffScanner{},
		})
		scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
			ExecutionRuntime: testExecutionRuntime(f.f, nil),
			Parks:            f.parks, State: state, Progress: f.prog,
			Revisions: f.f.journal,
			Handoff:   handoff, Executor: f.exec, Runtime: f.h.runtime,
			Portals: newExecutorPortals(), ActivePortals: newExecutorPortals(), Git: &executorGitResolver{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		slot, _ := l1.NewRunSlot(l1.RunSlotEffect, string(intent.effectID))
		if _, err := f.f.directory().ReadRunContent(t.Context(), slot); err == nil {
			t.Fatal("orphan slot was not removed at startup")
		}
		if len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 ||
			len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
			t.Fatal("orphan sweep wrote commit or security rows")
		}
	})

	t.Run("removal failure parks durably and logs", func(t *testing.T) {
		f := newExecutorFixture(t)
		format := l0.GitObjectFormatSHA1
		candidate := candidateForAction(t, format, "hello")
		candidateTree, _ := l0.TreeObjectOID(candidate)
		intent := makeEffectIntent(
			t, planRunIDValue, 1, 1, f.grant, format, f.opts.resolved,
			candidateTree, l0.ZeroGitOID(format), "2026-03-04T05:06:07Z",
		)
		publishEffectSlotForTest(t, f.f, intent.effectID, intent.raw)
		f.prog.progress = l1.StepProgress{
			PendingStep: 1, PendingRound: 1, EffectIntent: &intent.intent,
			EffectStatus: leaf.EffectStatusIntended,
		}
		f.f.store.failRemove = func(string) error { return kindedError{kind: "store_failed"} }
		events := append([]schemas.FactoryEvent(nil), f.f.journal.events...)
		state := &schedulerState{
			runs:   []leaf.RunID{planRunIDValue},
			events: map[leaf.RunID][]schemas.FactoryEvent{planRunIDValue: events},
		}
		handoff, _ := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
			ExecutionRuntime: testExecutionRuntime(f.f, nil),
			Approvals:        f.f.journal, Scanner: &handoffScanner{},
		})
		scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
			ExecutionRuntime: testExecutionRuntime(f.f, nil),
			Parks:            f.parks, State: state, Progress: f.prog,
			Revisions: f.f.journal,
			Handoff:   handoff, Executor: f.exec, Runtime: f.h.runtime,
			Portals: newExecutorPortals(), ActivePortals: newExecutorPortals(), Git: &executorGitResolver{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if lastParkRunState(f.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(f.f))
		}
		logs := f.f.records(daemon.RecordExecutionEffectSlotCleanupFailed)
		if len(logs) != 1 {
			t.Fatalf("cleanup failure logs = %+v", logs)
		}
		securityRows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(securityRows) != 1 {
			t.Fatalf("security rows = %d, want 1", len(securityRows))
		}
		assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
			"run parked for an unknown effect outcome", "")
	})
}

//nolint:gocognit,gocyclo // The test checks held, pending and park recovery branches together.
func TestStartupExecutingRunReconcilesEffect(t *testing.T) {
	t.Run("held run never reconciles or executes", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		f.progress.progress[planRunIDValue] = l1.StepProgress{
			HeldAttemptID: schedulerAttemptA, HeldAttemptReason: "out_of_scope_change",
			HeldAttemptStep: 1, HeldAttemptRound: 1, PendingStep: 1, PendingRound: 1,
			EffectIntent: &schemas.EffectIntent{EffectID: "effect-run"}, EffectStatus: assumedIntendedStatus(),
		}
		if err := f.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if len(f.executor.reconcileCalls) != 0 {
			t.Fatalf("held run reconciled effect: %v", f.executor.reconcileCalls)
		}
		calls, _ := f.executor.snapshot()
		if len(calls) != 0 {
			t.Fatalf("held run executed step: %+v", calls)
		}
		logs := f.f.records(daemon.RecordExecutionHeldChangeFailed)
		foundMissing := false
		for _, log := range logs {
			if log["reason"] == "held_change_missing" {
				foundMissing = true
			}
		}
		if !foundMissing {
			t.Fatalf("marker without descriptor did not log held_change_missing: %+v", logs)
		}
		if lastParkRunState(f.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(f.f))
		}
	})

	t.Run("pending effect delegates before step work", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		f.progress.progress[planRunIDValue] = l1.StepProgress{
			PendingStep: 1, PendingRound: 1,
			EffectIntent: &schemas.EffectIntent{EffectID: "effect-run"}, EffectStatus: assumedIntendedStatus(),
		}
		order := make(chan string, 4)
		f.executor.onReconcile = func(_ context.Context, _ leaf.RunID) (daemon.ReconcileOutcome, error) {
			order <- "reconcile"
			progress := l1.StepProgress{PendingStep: 1, PendingRound: 1}
			f.progress.mu.Lock()
			f.progress.progress[planRunIDValue] = progress
			f.progress.mu.Unlock()
			return daemon.ReconcileOutcome{
				Status: leaf.EffectStatusSucceeded, Progress: progress,
			}, nil
		}
		f.executor.onCall = func(_ context.Context, _ schedulerCall) (daemon.StepOutcome, error) {
			order <- "execute"
			return daemon.StepOutcome{}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		f.scheduler.Start(ctx)
		if err := f.scheduler.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		first := <-order
		second := <-order
		if first != "reconcile" || second != "execute" {
			t.Fatalf("order = %q, %q, want reconcile then execute", first, second)
		}
		cancel()
		_ = f.scheduler.Wait(t.Context())
	})

	t.Run("startup park rows are exact", func(t *testing.T) {
		t.Run("approval binding missing", func(t *testing.T) {
			f := newSchedulerFixture(t, nil)
			f.f.dropSlot(l1.RunSlotGrant, f.f.grantSlots()[0])
			if err := f.scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			rows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(rows) != 1 {
				t.Fatalf("security rows = %d, want 1", len(rows))
			}
			assertSecurityRow(t, rows[0], schemas.SecurityOutcomeApprovalRequired,
				"run parked for an approval", "")
		})
		t.Run("malformed effect reconciliation required", func(t *testing.T) {
			f := newExecutorFixture(t)
			f.prog.progress = l1.StepProgress{
				PendingStep: 1, PendingRound: 1,
				EffectIntent: &schemas.EffectIntent{
					EffectID: mustEffectIDForTest(t, planRunIDValue, 1, 1),
					RunID:    planRunIDValue,
				},
				EffectStatus: assumedIntendedStatus(),
			}
			events := append([]schemas.FactoryEvent(nil), f.f.journal.events...)
			state := &schedulerState{
				runs:   []leaf.RunID{planRunIDValue},
				events: map[leaf.RunID][]schemas.FactoryEvent{planRunIDValue: events},
			}
			handoff, _ := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
				ExecutionRuntime: testExecutionRuntime(f.f, nil),
				Approvals:        f.f.journal, Scanner: &handoffScanner{},
			})
			scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
				ExecutionRuntime: testExecutionRuntime(f.f, nil),
				Parks:            f.parks, State: state, Progress: f.prog,
				Revisions: f.f.journal,
				Handoff:   handoff, Executor: f.exec, Runtime: f.h.runtime,
				Portals: newExecutorPortals(), ActivePortals: newExecutorPortals(), Git: &executorGitResolver{},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			rows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(rows) != 1 {
				t.Fatalf("security rows = %d, want 1", len(rows))
			}
			assertSecurityRow(t, rows[0], schemas.SecurityOutcomeUnknown,
				"run parked for an unknown effect outcome", "")
			if len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
				t.Fatal("effect reconciliation refusal wrote commit rows")
			}
		})
	})
}

func assumedIntendedStatus() leaf.EffectStatus { return leaf.EffectStatusIntended }

func TestWorkspaceTreeContentUsesOpenTreeFile(t *testing.T) {
	const attemptID = "aaaaaaaa-0000-4000-8000-000000000001"
	ws := workspaceForEffectTest(attemptID)
	ws.treeFiles = map[string]string{"a.txt": "hello"}
	proof := removalProofForTest(t, attemptID)
	content := daemon.WorkspaceTreeContent{Workspace: ws, Proof: proof}
	entry := l0.TreeEntry{
		Path: "a.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, Size: 5,
	}
	reader, err := content.Open(t.Context(), entry)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	raw, err := io.ReadAll(reader)
	closeErr := reader.Close()
	if err != nil || closeErr != nil || string(raw) != "hello" {
		t.Fatalf("read = %q, %v, %v", raw, err, closeErr)
	}
	clampedEntry := entry
	clampedEntry.Size = 3
	reader, err = content.Open(t.Context(), clampedEntry)
	if err != nil {
		t.Fatalf("Open clamped: %v", err)
	}
	raw, err = io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || string(raw) != "hel" {
		t.Fatalf("clamped read = %q, %v, want hel", raw, err)
	}
	for name, edit := range map[string]func(*daemon.WorkspaceTreeContent, *l0.TreeEntry){
		"missing proof": func(c *daemon.WorkspaceTreeContent, _ *l0.TreeEntry) {
			c.Proof = attempt.RemovalProof{}
		},
		"escape path":   func(_ *daemon.WorkspaceTreeContent, e *l0.TreeEntry) { e.Path = "../escape" },
		"absolute path": func(_ *daemon.WorkspaceTreeContent, e *l0.TreeEntry) { e.Path = "/abs" },
		"git path":      func(_ *daemon.WorkspaceTreeContent, e *l0.TreeEntry) { e.Path = ".git/config" },
		"directory kind": func(_ *daemon.WorkspaceTreeContent, e *l0.TreeEntry) {
			e.Kind = l0.TreeEntryKindDir
		},
		"negative size": func(_ *daemon.WorkspaceTreeContent, e *l0.TreeEntry) { e.Size = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			testContent := content
			testEntry := entry
			edit(&testContent, &testEntry)
			if _, err := testContent.Open(t.Context(), testEntry); err == nil {
				t.Fatalf("%s accepted", name)
			}
		})
	}
}

func mustEscalation(t *testing.T, f *planFixture, reason string) []byte {
	t.Helper()
	slot, err := l1.NewRunSlot(l1.RunSlotEscalation, escalationSlotID(reason))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.directory().ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatalf("escalation slot: %v", err)
	}
	return raw
}

//nolint:gocognit // The test checks failed, timed-out and cancelled attempts.
func TestStepFailurePreservesOrdinalAndHead(t *testing.T) {
	cases := map[string]struct {
		outcome attempt.AttemptOutcome
		reason  string
	}{
		"failed": {
			attempt.AttemptOutcome{Category: attempt.OutcomeOK, ExitCode: 1, CleanedUp: true},
			daemon.AttemptReasonAttemptFailed,
		},
		"timed out": {
			attempt.AttemptOutcome{Category: attempt.OutcomeTimedOut, CleanedUp: true},
			daemon.AttemptReasonAttemptTimeout,
		},
		"cancelled": {
			attempt.AttemptOutcome{Category: attempt.OutcomeCanceled, CleanedUp: true},
			daemon.AttemptReasonAttemptCancelled,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newExecutorFixture(t)
			outcome := tc.outcome
			f.h.runtime.run = func(context.Context, attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
				return outcome, nil
			}
			beforeProgress := f.prog.progress
			if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
				t.Fatalf("ExecuteStep: %v", err)
			}
			if f.prog.progress != beforeProgress {
				t.Fatal("failed attempt changed progress")
			}
			if len(f.f.journal.rowsOf("git.commit.created")) != 0 ||
				len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 0 {
				t.Fatal("failed attempt wrote commit or effect rows")
			}
			events := f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
			if len(events) == 0 || events[len(events)-1].RunState.Value != leaf.RunStateParked {
				t.Fatal("failed attempt did not park the run")
			}
			escalation, err := schemas.DecodeEscalation(mustEscalation(t, f.f, tc.reason), schemas.DefaultLimits())
			if err != nil || escalation.Kind != leaf.EscalationKindBlocked || escalation.Context != tc.reason {
				t.Fatalf("escalation = %+v, %v, want %q", escalation, err, tc.reason)
			}
			if len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
				t.Fatal("failed attempt park wrote a security row")
			}
			rows := f.f.journal.rowsOf(daemon.EventExecutionStepFailed)
			if len(rows) != 1 || !strings.Contains(string(rows[0].Payload), `"reason":"`+tc.reason+`"`) {
				t.Fatalf("step failed rows = %+v", rows)
			}
			ws := f.h.workspaces.last(t)
			if !reflect.DeepEqual(ws.released, []bool{false}) {
				t.Fatalf("failed attempt releases = %v, want [false]", ws.released)
			}
		})
	}
}

//nolint:gocognit // The test checks each event payload and log record.
func TestExecutionJournalPayloadsExact(t *testing.T) {
	for _, dropped := range []int{0, 2} {
		assertFinishedRowCountsDroppedPaths(t, dropped)
	}
	exec := newExecutorFixture(t)
	if _, err := exec.exec.ExecuteStep(t.Context(), planRunIDValue, 1, exec.grant); err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	assertExactPayloadKeys(t, exec.f.journal.rowsOf(daemon.EventExecutionBaseExported),
		[]string{"run_id", "step", "round", "commit", "object_format", "entries", "bytes"})
	assertExactPayloadKeys(t, exec.f.journal.rowsOf(daemon.EventExecutionStepStarted),
		[]string{"run_id", "step", "round", "attempt_id", "base_commit"})
	failed := exec.f.journal.rowsOf(daemon.EventExecutionStepFailed)
	assertExactPayloadKeys(t, failed, []string{"run_id", "step", "round", "reason"})

	f := newSchedulerFixture(t, nil)
	f.progress.progress[planRunIDValue] = l1.StepProgress{
		AttemptID: schedulerAttemptA, AttemptStep: 1, AttemptRound: 1,
		PendingStep: 1, PendingRound: 1,
	}
	f.scheduler.Start(t.Context())
	if err := f.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if err := f.scheduler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	resumeRows := f.f.journal.rowsOf(daemon.EventExecutionSchedulerResume)
	assertExactPayloadKeys(t, resumeRows, []string{"run_id", "step", "round", "reason"})
	record := f.f.records(daemon.RecordExecutionSchedulerResume)
	if len(record) != 1 {
		t.Fatalf("resume records = %v", record)
	}
	delete(record[0], "time")
	if !reflect.DeepEqual(record[0], map[string]any{
		"level": "INFO", "msg": daemon.RecordExecutionSchedulerResume,
		"run_id": planRunIDValue, "step": float64(1), "reason": "stale_attempt_reclaimed",
	}) {
		t.Fatalf("resume record = %v", record[0])
	}
	for _, text := range []string{exec.f.logs.String(), f.f.logs.String()} {
		if strings.Contains(text, "/home/") || strings.Contains(text, "/tmp/") {
			t.Fatalf("logs carry a host path: %s", text)
		}
	}
	for _, rows := range [][]l1.JournalInput{
		exec.f.journal.rowsOf(daemon.EventExecutionBaseExported),
		exec.f.journal.rowsOf(daemon.EventExecutionStepStarted),
		failed, resumeRows,
	} {
		for _, row := range rows {
			var payload map[string]any
			if err := json.Unmarshal(row.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if reason, ok := payload["reason"].(string); ok {
				assertBoundedReason(t, reason)
			}
		}
	}
}

func assertBoundedReason(t *testing.T, reason string) {
	t.Helper()
	if reason == "" || len(reason) > 128 || !utf8.ValidString(reason) {
		t.Fatalf("reason = %q is not bounded", reason)
	}
	for _, r := range reason {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			t.Fatalf("reason = %q has a forbidden character", reason)
		}
	}
}

func assertExactPayloadKeys(t *testing.T, rows []l1.JournalInput, keys []string) {
	t.Helper()
	if len(rows) == 0 {
		t.Fatalf("no rows for keys %v", keys)
	}
	for _, row := range rows {
		var payload map[string]any
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(payload))
		for key := range payload {
			got = append(got, key)
		}
		slicesSort(got)
		want := append([]string(nil), keys...)
		slicesSort(want)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("payload keys = %v, want %v (payload %s)", got, want, row.Payload)
		}
	}
}

func slicesSort(values []string) {
	for index := 1; index < len(values); index++ {
		for inner := index; inner > 0 && values[inner] < values[inner-1]; inner-- {
			values[inner], values[inner-1] = values[inner-1], values[inner]
		}
	}
}
