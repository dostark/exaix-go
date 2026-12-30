package daemon_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type recoveryScanner struct {
	f    *planFixture
	runs []leaf.RunID
}

func (s *recoveryScanner) RunEvents(ctx context.Context, runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	return s.f.journal.RunEvents(ctx, runID)
}

func (s *recoveryScanner) NonTerminalRuns(ctx context.Context) ([]leaf.RunID, error) {
	runs := make([]leaf.RunID, 0, len(s.runs))
	for _, runID := range s.runs {
		events, err := s.RunEvents(ctx, runID)
		if err != nil {
			return nil, err
		}
		state, err := l0.FoldRunState(runID, events)
		if err != nil {
			return nil, err
		}
		if !terminalRecoveryState(state) {
			runs = append(runs, runID)
		}
	}
	return runs, nil
}

func terminalRecoveryState(state leaf.RunState) bool {
	switch state {
	case leaf.RunStateIntegrated, leaf.RunStateCompleted, leaf.RunStateCancelled,
		leaf.RunStateEscalated, leaf.RunStateFailed:
		return true
	default:
		return false
	}
}

type recoverySchedulerFixture struct {
	f            *planFixture
	scanner      *recoveryScanner
	progress     *schedulerProgress
	executor     *schedulerExecutor
	runtime      *fakeRuntime
	views        *recordingPlanViews
	attempts     *queuedPlanAttempts
	portals      *executorPortals
	scheduler    *daemon.StepScheduler
	continuation *daemon.PlanContinuation
}

func newRecoverySchedulerFixture(t *testing.T, f *planFixture) *recoverySchedulerFixture {
	t.Helper()
	views := &recordingPlanViews{}
	attempts := &queuedPlanAttempts{}
	continuation := newRecoveryContinuation(t, f, views, attempts)
	scanner := &recoveryScanner{f: f, runs: []leaf.RunID{f.run.RunID}}
	progress := &schedulerProgress{progress: map[leaf.RunID]l1.StepProgress{}}
	executor := &schedulerExecutor{}
	runtime := newFakeRuntime()
	parks := newTestParkWriter(t, f)
	handoff := newTestHandoff(t, f, &handoffScanner{},
		slog.New(slog.NewJSONHandler(f.logs, nil)))
	portals := newExecutorPortals()
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Parks:            parks, State: scanner, Progress: progress,
		Revisions: f.journal,
		Handoff:   handoff, Executor: executor, Runtime: runtime,
		Portals: portals, ActivePortals: portals,
		Git: &executorGitResolver{}, Recovery: continuation,
	})
	if err != nil {
		t.Fatalf("NewStepScheduler: %v", err)
	}
	return &recoverySchedulerFixture{
		f: f, scanner: scanner, progress: progress, executor: executor,
		runtime: runtime, views: views, attempts: attempts, portals: portals,
		scheduler: scheduler, continuation: continuation,
	}
}

func (r *recoverySchedulerFixture) reconcile(t *testing.T) {
	t.Helper()
	if err := r.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
}

func (r *recoverySchedulerFixture) recoveredRecords() []map[string]any {
	return r.f.records(daemon.EventRunRecovered)
}

func assertRunRecovered(t *testing.T, records []map[string]any, state leaf.RunState, reason string) {
	t.Helper()
	for _, record := range records {
		if record["run_id"] == planRunIDValue && record["state"] == string(state) &&
			record["reason"] == reason {
			return
		}
	}
	t.Fatalf("run recovered records = %v, want run %s state %s reason %s",
		records, planRunIDValue, state, reason)
}

func appendRecoveryState(t *testing.T, f *planFixture, state leaf.RunState) {
	t.Helper()
	f.journal.events = append(f.journal.events, f.stateEvent(state, f.planDigest))
}

func publishRecoveryRunDefinition(
	t *testing.T, f *planFixture, runID leaf.RunID, requestID leaf.RequestID,
) schemas.FactoryEvent {
	t.Helper()
	raw, err := schemas.EncodeRun(schemas.Run{
		RunID: runID, RequestID: requestID, Deliverable: leaf.DeliverablePlan,
		Requester: schemas.RunRequesterClaim{Subject: "local-operator"},
		Agent:     schemas.RunAgent{Blueprint: "coder", Model: "mock", Version: "1.0.0"},
		Repository: schemas.RunRepository{
			ID: "workspace", BaseRef: "none", BaseSHA: "0000000000000000000000000000000000000000",
		},
		WorkingBranch: "factory/" + string(runID), WorkflowVersion: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	directory, err := l1.NewRunDirectory(string(runID), f.store)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotRun, "definition")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = directory.PublishRunContent(t.Context(), slot, raw); err != nil {
		t.Fatal(err)
	}
	digest := daemon.PlanReplyDigest(raw)
	event, err := l0.TransitionRunState(runID, digest, nil, leaf.RunStatePlanning)
	if err != nil {
		t.Fatal(err)
	}
	f.journal.events = append(f.journal.events, event)
	return event
}

func appendPass1RecoveryVerifying(t *testing.T, p *pass1Fixture) {
	t.Helper()
	event := p.f.stateEvent(leaf.RunStateVerifying, p.f.planDigest)
	p.f.journal.events = append(p.f.journal.events, event)
	p.state.events[planRunIDValue] = append(p.state.events[planRunIDValue], event)
}

type orderedRecovery struct {
	calls []leaf.RunID
}

func (o *orderedRecovery) RecoverPlanning(_ context.Context, runID leaf.RunID) error {
	o.calls = append(o.calls, runID)
	return nil
}

func (o *orderedRecovery) RenderPlanView(context.Context, leaf.RunID) error { return nil }

func TestRecoveryProcessesNonTerminalRunsInOrderOnce(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) { s.states = nil })
	runA := leaf.RunID("aaaaaaaa-0000-4000-8000-000000000001")
	runB := leaf.RunID("bbbbbbbb-0000-4000-8000-000000000002")
	eventA := publishRecoveryRunDefinition(t, f, runA, "request-aaaaaaaa")
	eventB := publishRecoveryRunDefinition(t, f, runB, "request-bbbbbbbb")
	state := &schedulerState{
		runs: []leaf.RunID{runB, runA, runB},
		events: map[leaf.RunID][]schemas.FactoryEvent{
			runA: {eventA},
			runB: {eventB},
		},
	}
	recovery := &orderedRecovery{}
	logger := slog.New(slog.NewJSONHandler(f.logs, nil))
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Parks:            newTestParkWriter(t, f), State: state,
		Progress:  &schedulerProgress{progress: map[leaf.RunID]l1.StepProgress{}},
		Revisions: f.journal, Recovery: recovery,
		Handoff:  newTestHandoff(t, f, &handoffScanner{}, logger),
		Executor: &schedulerExecutor{}, Runtime: newFakeRuntime(),
		Portals: newExecutorPortals(), ActivePortals: newExecutorPortals(), Git: &executorGitResolver{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if !slices.Equal(recovery.calls, []leaf.RunID{runA, runB}) {
		t.Fatalf("recovery order = %v, want [%s %s]", recovery.calls, runA, runB)
	}
	records := f.records(daemon.EventRunRecovered)
	if len(records) != 2 || records[0]["run_id"] != string(runA) ||
		records[1]["run_id"] != string(runB) {
		t.Fatalf("recovered records = %v, want one per run in order", records)
	}
}

func TestRecoveryAwaitingPlanApprovalAfterDecisionBeforeViewMove(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	f.approved()
	r := newRecoverySchedulerFixture(t, f)
	r.scanner.runs = []leaf.RunID{f.run.RunID, f.run.RunID}
	beforeEvents := recoveryStateEventsCount(f)
	beforeUsage := recoveryUsageOf(f)
	if beforeUsage.decisionRows != 1 || beforeUsage.grantConsumed != 1 {
		t.Fatalf("seeded approval usage = %+v, want one decision row and one consumed grant", beforeUsage)
	}

	r.reconcile(t)

	if got := recoveryStateEventsCount(f); got != beforeEvents {
		t.Fatalf("state events = %d, want %d", got, beforeEvents)
	}
	if got := lastParkRunState(f); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q, want awaiting_plan_approval", got)
	}
	if writes := r.views.snapshot(); len(writes) != 1 {
		t.Fatalf("view writes = %d, want 1 for one processed run", len(writes))
	}
	if after := recoveryUsageOf(f); after != beforeUsage {
		t.Fatalf("recovery changed decisions, consumptions or commits: before=%+v after=%+v",
			beforeUsage, after)
	}
	assertRunRecovered(t, r.recoveredRecords(), leaf.RunStateAwaitingPlanApproval,
		daemon.RecoveryReasonPlanValidated)
}

func TestRecoveryPlanningAfterReviseBeforeNextPlanSlot(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStatePlanning,
		}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	appendRecoveryRevisedRow(t, f)
	beforeUsage := recoveryUsageOf(f)
	r := newRecoverySchedulerFixture(t, f)
	r.attempts.replies = []daemon.PlanAttemptResult{completedReply(validPlanReply)}

	r.reconcile(t)

	if r.attempts.count() != 1 {
		t.Fatalf("planning attempts = %d, want 1", r.attempts.count())
	}
	if got := lastParkRunState(f); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q, want awaiting_plan_approval", got)
	}
	if writes := r.views.snapshot(); len(writes) != 1 {
		t.Fatalf("view writes = %d, want 1", len(writes))
	}
	if after := recoveryUsageOf(f); after != beforeUsage || after.decisionRows != 1 || after.commits != 0 {
		t.Fatalf("recovery changed decisions, consumptions or commits: before=%+v after=%+v",
			beforeUsage, after)
	}
	assertRunRecovered(t, r.recoveredRecords(), leaf.RunStatePlanning,
		daemon.RecoveryReasonPlanningResumed)
}

func newExecutingRecoveryFixture(t *testing.T) *planFixture {
	t.Helper()
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	f.approved()
	appendRecoveryState(t, f, leaf.RunStateExecuting)
	return f
}

func TestRecoveryExecutingAfterIntentBeforeCommitReconcilesOnce(t *testing.T) {
	f := newExecutingRecoveryFixture(t)
	r := newRecoverySchedulerFixture(t, f)
	effectID, err := l1.EffectID(f.run.RunID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	progress := l1.StepProgress{
		PendingStep: 1, PendingRound: 1, EffectStatus: leaf.EffectStatusIntended,
		EffectIntent: &schemas.EffectIntent{EffectID: effectID, RunID: f.run.RunID},
	}
	r.progress.progress[f.run.RunID] = progress
	r.executor.onReconcile = func(context.Context, leaf.RunID) (daemon.ReconcileOutcome, error) {
		return daemon.ReconcileOutcome{Status: leaf.EffectStatusSucceeded, Progress: progress}, nil
	}
	r.executor.onCall = func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
		return daemon.StepOutcome{}, nil
	}
	beforeUsage := recoveryUsageOf(f)

	r.reconcile(t)

	if !slices.Equal(r.executor.reconcileCalls, []leaf.RunID{f.run.RunID}) {
		t.Fatalf("reconcile calls = %v, want one run", r.executor.reconcileCalls)
	}
	if len(r.executor.commitCalls) != 0 {
		t.Fatalf("commit calls = %d, want none", len(r.executor.commitCalls))
	}
	if got := lastParkRunState(f); got != leaf.RunStateExecuting {
		t.Fatalf("state = %q, want executing", got)
	}
	if after := recoveryUsageOf(f); after != beforeUsage || after.commits != 0 {
		t.Fatalf("recovery changed decisions, consumptions or commits: before=%+v after=%+v",
			beforeUsage, after)
	}
	assertRunRecovered(t, r.recoveredRecords(), leaf.RunStateExecuting,
		daemon.RecoveryReasonExecutingResumed)
}

func TestRecoveryExecutingMidAttemptReclaimsAndResumes(t *testing.T) {
	f := newExecutingRecoveryFixture(t)
	r := newRecoverySchedulerFixture(t, f)
	r.progress.progress[f.run.RunID] = l1.StepProgress{
		AttemptID: schedulerAttemptA, AttemptStep: 1, AttemptRound: 1,
		PendingStep: 1, PendingRound: 1,
	}
	beforeUsage := recoveryUsageOf(f)

	r.reconcile(t)

	if r.runtime.attemptsReclaimed != 1 || r.runtime.lastReclaimedAttempt != schedulerAttemptA {
		t.Fatalf("reclaimed=%d attempt=%q, want 1 %q",
			r.runtime.attemptsReclaimed, r.runtime.lastReclaimedAttempt, schedulerAttemptA)
	}
	rows := f.journal.rowsOf(daemon.EventExecutionSchedulerResume)
	if len(rows) != 1 {
		t.Fatalf("resume rows = %d, want 1", len(rows))
	}
	if payload := decodeRowPayload(t, rows[0]); payload["reason"] != "stale_attempt_reclaimed" {
		t.Fatalf("resume payload = %v, want stale_attempt_reclaimed", payload)
	}
	if got := lastParkRunState(f); got != leaf.RunStateExecuting {
		t.Fatalf("state = %q, want executing", got)
	}
	if after := recoveryUsageOf(f); after != beforeUsage || after.commits != 0 {
		t.Fatalf("recovery changed decisions, consumptions or commits: before=%+v after=%+v",
			beforeUsage, after)
	}
	assertRunRecovered(t, r.recoveredRecords(), leaf.RunStateExecuting,
		daemon.RecoveryReasonExecutingResumed)
}

func TestRecoveryMissingOrCorruptRunContentParksUnrecoverable(t *testing.T) {
	cases := map[string]func(t *testing.T) (*planFixture, *recoverySchedulerFixture){
		"planning missing request source": func(t *testing.T) (*planFixture, *recoverySchedulerFixture) {
			t.Helper()
			f := newPlanFixture(t, func(s *planFixtureSpec) {
				s.states = []leaf.RunState{leaf.RunStatePlanning}
			})
			removePlanRevisionRowsForRecovery(t, f)
			publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
			f.dropSlot(l1.RunSlotRequest, "source")
			return f, newRecoverySchedulerFixture(t, f)
		},
		"awaiting plan approval missing plan": func(t *testing.T) (*planFixture, *recoverySchedulerFixture) {
			t.Helper()
			f := newPlanFixture(t, func(s *planFixtureSpec) {
				s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
			})
			publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
			f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
			return f, newRecoverySchedulerFixture(t, f)
		},
		"handover corrupt plan slot": func(t *testing.T) (*planFixture, *recoverySchedulerFixture) {
			t.Helper()
			f := newPlanFixture(t, func(s *planFixtureSpec) {
				s.states = []leaf.RunState{
					leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
					leaf.RunStateExecuting, leaf.RunStateHandover,
				}
			})
			publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
			f.replaceSlot(l1.RunSlotPlan, daemon.PlanSlotItem, []byte("not a plan"))
			return f, newRecoverySchedulerFixture(t, f)
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			f, r := build(t)
			r.reconcile(t)
			if got := lastParkRunState(f); got != leaf.RunStateParked {
				t.Fatalf("state = %q, want parked", got)
			}
			if _, err := schemas.DecodeEscalation(
				mustEscalation(t, f, daemon.PlanReasonRunContentUnrecoverable),
				schemas.DefaultLimits(),
			); err != nil {
				t.Fatalf("escalation: %v", err)
			}
		})
	}
}

func newIntegrationRecoveryFixture(t *testing.T, finalStates ...leaf.RunState) *planFixture {
	t.Helper()
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	f.approved()
	appendRecoveryState(t, f, leaf.RunStateExecuting)
	for _, state := range finalStates {
		appendRecoveryState(t, f, state)
	}
	return f
}

func TestRecoveryIntegrationStatesValidateAndRenderWithoutEffects(t *testing.T) {
	cases := map[string][]leaf.RunState{
		"awaiting integration approval": {
			leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
		},
		"integrating": {
			leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
			leaf.RunStateIntegrating,
		},
	}
	for name, states := range cases {
		t.Run(name, func(t *testing.T) {
			f := newIntegrationRecoveryFixture(t, states...)
			r := newRecoverySchedulerFixture(t, f)
			beforeEvents := recoveryStateEventsCount(f)
			wantState := states[len(states)-1]

			r.reconcile(t)

			if got := recoveryStateEventsCount(f); got != beforeEvents {
				t.Fatalf("state events = %d, want %d", got, beforeEvents)
			}
			if got := lastParkRunState(f); got != wantState {
				t.Fatalf("state = %q, want %q", got, wantState)
			}
			if writes := r.views.snapshot(); len(writes) != 1 {
				t.Fatalf("view writes = %d, want 1", len(writes))
			}
			calls, _ := r.executor.snapshot()
			if len(calls) != 0 || len(r.executor.reconcileCalls) != 0 ||
				len(r.executor.commitCalls) != 0 {
				t.Fatalf("recovery dispatched effects: calls=%v reconcile=%v commit=%v",
					calls, r.executor.reconcileCalls, r.executor.commitCalls)
			}
			assertRunRecovered(t, r.recoveredRecords(), wantState,
				daemon.RecoveryReasonIntegrationValidated)
		})
	}
}

func TestRecoveryHandoverValidatesAndLeavesPhase270Path(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
			leaf.RunStateExecuting, leaf.RunStateHandover,
		}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	r := newRecoverySchedulerFixture(t, f)
	beforeEvents := recoveryStateEventsCount(f)

	r.reconcile(t)

	if got := recoveryStateEventsCount(f); got != beforeEvents {
		t.Fatalf("state events = %d, want %d", got, beforeEvents)
	}
	if got := lastParkRunState(f); got != leaf.RunStateHandover {
		t.Fatalf("state = %q, want handover", got)
	}
	calls, _ := r.executor.snapshot()
	if len(calls) != 0 || len(r.executor.reconcileCalls) != 0 {
		t.Fatalf("handover recovery dispatched work: calls=%v reconcile=%v",
			calls, r.executor.reconcileCalls)
	}
	assertRunRecovered(t, r.recoveredRecords(), leaf.RunStateHandover,
		daemon.RecoveryReasonHandoverDeferred)
}

func newPass1VerifyingFixture(
	t *testing.T, runnerExit int, options ...func(*daemon.StepSchedulerConfig),
) *pass1Fixture {
	t.Helper()
	p := newPass1Fixture(t, "", callCommitOptions{
		source: "package main\nfunc main() { println(\"fixed\") }\n",
	}, options...)
	publishRecoveryAdmission(t, p.f, recoveryRequestSource(p.f.run.RunID))
	runRaw, err := p.f.directory().ReadRunContent(
		t.Context(), l1.RunSlot{Kind: l1.RunSlotRun, Item: "definition"},
	)
	if err != nil {
		t.Fatal(err)
	}
	runDigest := daemon.PlanReplyDigest(runRaw)
	for index := range p.state.events[planRunIDValue] {
		event := &p.state.events[planRunIDValue][index]
		if event.Type == schemas.FactoryEventRunStateChanged &&
			event.RecordID == string(p.f.run.RunID) && event.RunState.IsSet() &&
			event.RunState.Value == leaf.RunStatePlanning {
			event.ContentDigest = runDigest
			break
		}
	}
	appendPass1RecoveryVerifying(t, p)
	setProgress(p.progress, l1.StepProgress{
		Committed: 1, Round: 1, Head: string(p.commit), Tree: string(p.treeOID),
		PendingStep: 2, PendingRound: 1,
	})
	p.runner.result = daemon.CommandRunResult{ExitCode: runnerExit}
	return p
}

func TestRecoveryVerifyingRerunsPass1AndReturnsToAwaitingIntegrationApproval(t *testing.T) {
	p := newPass1VerifyingFixture(t, 0)
	if err := p.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if got := lastParkRunState(p.f); got != leaf.RunStateAwaitingIntegrationApproval {
		t.Fatalf("state = %q, want awaiting_integration_approval", got)
	}
	if p.runner.calls != 1 {
		t.Fatalf("validator calls = %d, want 1", p.runner.calls)
	}
	if len(p.broker.mergeCalls) != 0 {
		t.Fatalf("merge calls = %d, want none", len(p.broker.mergeCalls))
	}
	if len(p.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != 5 {
		t.Fatalf("state events = %d, want the added AwaitingIntegrationApproval event",
			len(p.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)))
	}
	assertRunRecovered(t, p.f.records(daemon.EventRunRecovered), leaf.RunStateVerifying,
		daemon.RecoveryReasonVerificationPassed)
}

func TestRecoveryVerifyingFailureParksWithoutMerge(t *testing.T) {
	p := newPass1VerifyingFixture(t, 1)
	if err := p.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if got := lastParkRunState(p.f); got != leaf.RunStateParked {
		t.Fatalf("state = %q, want parked", got)
	}
	if p.runner.calls != 1 {
		t.Fatalf("validator calls = %d, want 1", p.runner.calls)
	}
	if len(p.broker.mergeCalls) != 0 {
		t.Fatalf("merge calls = %d, want none", len(p.broker.mergeCalls))
	}
	if _, err := schemas.DecodeEscalation(
		mustEscalation(t, p.f, "validation_failed"), schemas.DefaultLimits(),
	); err != nil {
		t.Fatalf("escalation: %v", err)
	}
	assertRunRecovered(t, p.f.records(daemon.EventRunRecovered), leaf.RunStateParked,
		daemon.RecoveryReasonVerificationFailed)
}

func TestRecoveryViewWriteFailureKeepsAwaitingState(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	r := newRecoverySchedulerFixture(t, f)
	r.views.setError(errors.New("disk full at /home/secret/path"))
	beforeEvents := recoveryStateEventsCount(f)

	r.reconcile(t)

	if got := recoveryStateEventsCount(f); got != beforeEvents {
		t.Fatalf("state events = %d, want %d", got, beforeEvents)
	}
	if got := lastParkRunState(f); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q, want awaiting_plan_approval", got)
	}
	records := f.records(daemon.RecordPlanViewWriteFailed)
	if len(records) != 1 || records[0]["reason"] != daemon.PlanViewReasonWriteFailed {
		t.Fatalf("view failure records = %v", records)
	}
}
