package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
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

// durableRun derives the scanner and progress views from the journal and the run slots, as the journal
// store does. A restarted scheduler therefore reads what the stopped one left behind.
type durableRun struct {
	f           *planFixture
	mu          sync.Mutex
	hidden      bool
	stateErr    error
	progressErr func() error
	heldID      string
}

func (d *durableRun) ExecutingRuns(context.Context) ([]leaf.RunID, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hidden || lastParkRunState(d.f) != leaf.RunStateExecuting {
		return nil, nil
	}
	return []leaf.RunID{planRunIDValue}, nil
}

func (d *durableRun) NonTerminalRuns(context.Context) ([]leaf.RunID, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hidden || terminalDurableState(lastParkRunState(d.f)) {
		return nil, nil
	}
	return []leaf.RunID{planRunIDValue}, nil
}

func terminalDurableState(state leaf.RunState) bool {
	switch state {
	case leaf.RunStateIntegrated, leaf.RunStateCompleted, leaf.RunStateCancelled,
		leaf.RunStateEscalated, leaf.RunStateFailed:
		return true
	default:
		return false
	}
}

func (d *durableRun) RunEvents(ctx context.Context, runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stateErr != nil {
		return nil, d.stateErr
	}
	return d.f.journal.RunEvents(ctx, runID)
}

func (d *durableRun) RunStepProgress(ctx context.Context, runID leaf.RunID) (l1.StepProgress, error) {
	if err := ctx.Err(); err != nil {
		return l1.StepProgress{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.progressErr != nil {
		if err := d.progressErr(); err != nil {
			return l1.StepProgress{}, err
		}
	}
	progress := l1.StepProgress{PendingStep: 1, PendingRound: 1, HeldAttemptID: d.heldID}
	for _, row := range d.f.journal.rowsOf(daemon.EventGitCommitCreated) {
		var commit struct {
			Step   int    `json:"step"`
			Round  int    `json:"round"`
			Commit string `json:"commit"`
			Tree   string `json:"tree"`
		}
		if err := json.Unmarshal(row.Payload, &commit); err != nil {
			return l1.StepProgress{}, err
		}
		progress.Committed, progress.Round = commit.Step, commit.Round
		progress.Head, progress.Tree = commit.Commit, commit.Tree
		progress.PendingStep = commit.Step + 1
	}
	for _, row := range d.f.journal.rowsOf(daemon.EventExecutionBaseExported) {
		var base struct {
			Commit string `json:"commit"`
		}
		if err := json.Unmarshal(row.Payload, &base); err != nil {
			return l1.StepProgress{}, err
		}
		if progress.RunBase == "" {
			progress.RunBase = base.Commit
		}
		progress.ExportedBase = base.Commit
	}
	d.extendRounds(&progress)
	return d.withEffect(ctx, runID, progress)
}

// extendRounds selects a pending repair effect of the committed step, as the journal store does.
func (d *durableRun) extendRounds(progress *l1.StepProgress) {
	events := d.f.journal.effectEvents()
	for _, event := range events {
		_, step, round, err := l1.ParseEffectID(leaf.EffectID(event.RecordID))
		if err != nil || progress.Committed == 0 || step != progress.Committed {
			continue
		}
		progress.Round = max(progress.Round, round)
		state, err := l0.FoldEffectState(leaf.EffectID(event.RecordID), events)
		if err == nil && (state.Status == leaf.EffectStatusIntended ||
			state.Status == leaf.EffectStatusOutcomeUnknown) {
			progress.PendingStep, progress.PendingRound = step, round
		}
	}
}

func (d *durableRun) withEffect(
	ctx context.Context, runID leaf.RunID, progress l1.StepProgress,
) (l1.StepProgress, error) {
	effectID, err := l1.EffectID(runID, progress.PendingStep, progress.PendingRound)
	if err != nil {
		return l1.StepProgress{}, err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotEffect, string(effectID))
	if err != nil {
		return l1.StepProgress{}, err
	}
	raw, err := d.f.directory().ReadRunContent(ctx, slot)
	if err != nil {
		//nolint:nilerr // A missing slot means that the step has no effect.
		return progress, nil
	}
	intent, err := schemas.DecodeEffectIntent(raw, schemas.DefaultLimits())
	if err != nil {
		return l1.StepProgress{}, err
	}
	progress.EffectIntent = &intent
	if state, foldErr := l0.FoldEffectState(effectID, d.f.journal.effectEvents()); foldErr == nil {
		progress.EffectStatus = state.Status
	}
	return progress, nil
}

func (j *planJournal) effectEvents() []schemas.FactoryEvent {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]schemas.FactoryEvent(nil), j.events...)
}

// failureFixture drives the real executor and scheduler over one durable run.
type failureFixture struct {
	*executorFixture
	run       *durableRun
	scheduler *daemon.StepScheduler
	commit    l0.GitOID
	tree      l0.GitOID
	refMoved  bool
	// wrap replaces the real executor of the scheduler when it is set.
	wrap func(daemon.StepExecutor) daemon.StepExecutor
	// world replaces the fixed portal binding when a test needs activations and restarts.
	world *portalWorld
}

func newFailureFixture(t *testing.T, edits ...func(*executorOptions)) *failureFixture {
	t.Helper()
	base := newExecutorFixture(t, edits...)
	format := base.opts.format
	candidate := candidateForAction(t, format, "hello")
	f := &failureFixture{
		executorFixture: base, run: &durableRun{f: base.f},
		commit: testHexOID(format, 'd'), tree: mustTreeOID(t, candidate),
	}
	if base.opts.maxIterations == 7 {
		configureScopeAttempt(t, base, emptyBase(format), candidate, []string{"src/a.txt"}, nil)
	}
	base.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
		f.refMoved = true
		return broker.CommitResult{Commit: f.commit, TreeOID: f.tree}, nil
	}
	base.broker.readRefFn = func(context.Context, broker.PortalRef, string) (l0.GitOID, bool, error) {
		if !f.refMoved {
			return "", false, nil
		}
		return f.commit, true, nil
	}
	base.broker.treeOIDFn = func(context.Context, broker.PortalRef, l0.GitOID) (l0.GitOID, error) {
		return f.tree, nil
	}
	f.restart(t)
	return f
}

// restart replaces the executor and the scheduler and keeps the journal, the slots and the Git ref.
func (f *failureFixture) restart(t *testing.T) {
	t.Helper()
	f.cfg.Progress = f.run
	if f.world != nil {
		f.cfg.Portals, f.cfg.Git = f.world, f.world.workGit()
	}
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.exec = exec
	var executor daemon.StepExecutor = exec
	if f.wrap != nil {
		executor = f.wrap(exec)
	}
	cfg := daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f.f, nil),
		Parks:            f.parks, State: f.run, Progress: f.run,
		Revisions: f.f.journal,
		Handoff:   newTestHandoff(t, f.f, nil, nil), Executor: executor, Runtime: f.h.runtime,
		Portals: f.portals, ActivePortals: f.portals, Git: &executorGitResolver{},
	}
	if f.world != nil {
		cfg.Portals, cfg.ActivePortals, cfg.Git = f.world, f.world, f.world.checkGit()
	}
	f.scheduler, err = daemon.NewStepScheduler(cfg)
	if err != nil {
		t.Fatal(err)
	}
}

func (f *failureFixture) start(ctx context.Context, t *testing.T) {
	t.Helper()
	f.scheduler.Start(ctx)
	if err := f.scheduler.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	synctest.Wait()
}

func (f *failureFixture) stop(t *testing.T) {
	t.Helper()
	if err := f.scheduler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

// startAfterFault lets the startup pass see no run, injects the fault and then queues the run.
func (f *failureFixture) startAfterFault(t *testing.T, fault func()) {
	t.Helper()
	f.run.hidden = true
	f.start(t.Context(), t)
	f.run.hidden = false
	fault()
	f.scheduler.Notify(planRunIDValue)
	synctest.Wait()
}

func (f *failureFixture) assertExecuting(t *testing.T) {
	t.Helper()
	if state := lastParkRunState(f.f); state != leaf.RunStateExecuting {
		t.Fatalf("run state = %q, want executing", state)
	}
	if records := f.f.records(daemon.RecordRunParked); len(records) != 0 {
		t.Fatalf("park records = %v, want none", records)
	}
}

func (f *failureFixture) assertParkedOnce(t *testing.T, reason string) {
	t.Helper()
	// The fixture starts with three state events. One park adds the fourth.
	events := f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	if len(events) != 4 || events[3].RunState.Value != leaf.RunStateParked {
		t.Fatalf("state = %q after %d events, want one park with %s", lastParkRunState(f.f), len(events), reason)
	}
	records := f.f.records(daemon.RecordRunParked)
	if len(records) != 1 || records[0]["reason"] != reason {
		t.Fatalf("park records = %v, want one %s", records, reason)
	}
	if records := f.f.records(daemon.RecordExecutionParkFailed); len(records) != 0 {
		t.Fatalf("park failure records = %v, want none", records)
	}
	escalation, err := schemas.DecodeEscalation(mustEscalation(t, f.f, reason), schemas.DefaultLimits())
	if err != nil || escalation.Context != reason {
		t.Fatalf("escalation = %+v, %v, want %s", escalation, err, reason)
	}
}

// assertRestartIdle restarts the scheduler and requires that it starts no attempt and makes no commit.
func (f *failureFixture) assertRestartIdle(t *testing.T) {
	t.Helper()
	f.stop(t)
	runs, _ := f.h.runtime.counts()
	prepared, commits := len(f.h.workspaces.prepared), len(f.broker.commitReqs)
	f.restart(t)
	f.start(t.Context(), t)
	f.stop(t)
	if after, _ := f.h.runtime.counts(); after != runs || len(f.h.workspaces.prepared) != prepared ||
		len(f.broker.commitReqs) != commits {
		t.Fatalf("restart ran %d attempts, prepared %d and dispatched %d commits, want none",
			after-runs, len(f.h.workspaces.prepared)-prepared, len(f.broker.commitReqs)-commits)
	}
}

func (f *failureFixture) assertCommittedOnce(t *testing.T) {
	t.Helper()
	f.assertParkedOnce(t, "verification_unported")
	if len(f.broker.commitReqs) != 1 ||
		len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 1 ||
		len(f.f.journal.rowsOf(daemon.EventExecutionStepFinished)) != 1 ||
		len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 1 {
		t.Fatalf("dispatches = %d, commit rows = %d, finished rows = %d, want one each",
			len(f.broker.commitReqs), len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)),
			len(f.f.journal.rowsOf(daemon.EventExecutionStepFinished)))
	}
	payload := decodeRowPayload(t, f.f.journal.rowsOf(daemon.EventExecutionStepFinished)[0])
	if payload["commit"] != string(f.commit) || payload["tree"] != string(f.tree) ||
		payload["step"] != float64(1) || payload["round"] != float64(1) {
		t.Fatalf("finished payload = %v", payload)
	}
}

func (f *failureFixture) setFailAppend(action string) {
	f.f.journal.mu.Lock()
	defer f.f.journal.mu.Unlock()
	f.f.journal.failAppend = action
}

// holdSlot takes the single attempt slot, as a planning attempt does.
func (f *failureFixture) holdSlot(t *testing.T) *daemon.PreparedAttempt {
	t.Helper()
	held, err := f.h.coord.PrepareExecution(t.Context(), daemon.AttemptRunRequest{
		Image: executorImage, Task: daemon.AttemptTaskExecuteStep, RunID: planRunIDValue, Step: 1,
		ExecuteStep: &daemon.ExecuteStepSpec{
			RunID: planRunIDValue, Step: 1, Prompt: "other", Task: expectedExecutorTask(t, f.opts),
		},
	})
	if err != nil {
		t.Fatalf("hold the slot: %v", err)
	}
	return held
}

//nolint:gocognit // The test checks release, contention and cancellation of one wait.
func TestStepSchedulerWaitsForBusyAttemptSlot(t *testing.T) {
	t.Run("run commits after the release", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFailureFixture(t)
			held := f.holdSlot(t)
			f.start(t.Context(), t)
			f.assertExecuting(t)
			if len(f.broker.refs) != 0 {
				t.Fatal("the run exported a base while another attempt held the slot")
			}
			if err := held.Release(); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			f.assertCommittedOnce(t)
			f.assertRestartIdle(t)
		})
	})

	t.Run("run commits against a planner that keeps taking the slot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFailureFixture(t)
			held := f.holdSlot(t)
			f.start(t.Context(), t)
			var planners sync.WaitGroup
			for range 4 {
				planners.Go(func() {
					for range 8 {
						for f.h.coord.Run(t.Context(), probeRequest(attemptImage)).Reason == daemon.AttemptReasonBusy {
							f.h.coord.WaitForSlot(t.Context())
						}
					}
				})
			}
			_ = held.Release()
			planners.Wait()
			synctest.Wait()
			f.assertCommittedOnce(t)
			f.stop(t)
		})
	})

	t.Run("cancellation ends the wait with no park", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFailureFixture(t)
			held := f.holdSlot(t)
			f.start(t.Context(), t)
			f.stop(t)
			f.assertExecuting(t)
			if len(f.f.records(daemon.RecordExecutionParkFailed)) != 0 {
				t.Fatal("cancellation tried to park the run")
			}
			_ = held.Release()
			f.restart(t)
			f.start(t.Context(), t)
			f.assertCommittedOnce(t)
			f.stop(t)
		})
	})
}

// failSlotRead makes each read of a slot of the kind a store error.
func failSlotRead(kind string) func(*failureFixture) {
	return func(f *failureFixture) {
		f.f.store.failRead = func(name string) error {
			if strings.Contains(name, "/slots/"+kind+"/") {
				return kindedError{kind: "store_failed"}
			}
			return nil
		}
	}
}

// TestStepSchedulerParksExecutionErrors holds every execution error and its park reason.
func TestStepSchedulerParksExecutionErrors(t *testing.T) {
	cases := map[string]struct {
		edit   func(*executorOptions)
		fault  func(*failureFixture)
		reason string
	}{
		"fractional max_iterations": {
			edit:   func(o *executorOptions) { o.maxIterations = 2.5 },
			reason: "execution_config_invalid",
		},
		"attempt preparation refusal": {
			fault:  func(f *failureFixture) { f.h.runtime.unqualified[executorImage] = true },
			reason: "backend_unqualified",
		},
		"unknown executor error": {
			fault: func(f *failureFixture) {
				f.f.journal.failReads = map[string]error{"approval_by_run": errors.New("secret /home/x")}
			},
			reason: "attempt_failed",
		},
		"unreadable grant": {fault: failSlotRead(l1.RunSlotGrant), reason: "attempt_failed"},
		"unreadable plan":  {fault: failSlotRead(l1.RunSlotPlan), reason: "attempt_failed"},
		"unreadable run state": {
			fault:  func(f *failureFixture) { f.run.stateErr = errors.New("events down") },
			reason: "attempt_failed",
		},
		"unreadable progress": {
			fault: func(f *failureFixture) {
				f.run.progressErr = func() error { return errors.New("progress down") }
			},
			reason: "effect_reconciliation_required",
		},
		"held attempt with unreadable run state": {
			fault: func(f *failureFixture) {
				f.run.heldID, f.run.stateErr = schedulerAttemptA, errors.New("events down")
			},
			reason: "out_of_scope_change",
		},
		"step finished row refused": {
			fault: func(f *failureFixture) {
				f.setFailAppend(daemon.EventExecutionStepFinished)
			},
			reason: "attempt_failed",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				edits := []func(*executorOptions){}
				if tc.edit != nil {
					edits = append(edits, tc.edit)
				}
				f := newFailureFixture(t, edits...)
				f.startAfterFault(t, func() {
					if tc.fault != nil {
						tc.fault(f)
					}
				})
				f.f.store.failRead, f.f.journal.failReads = nil, nil
				f.run.stateErr, f.run.progressErr = nil, nil
				f.assertParkedOnce(t, tc.reason)
				if strings.Contains(f.f.logs.String(), "secret") {
					t.Fatal("the log carries raw error text")
				}
				f.assertRestartIdle(t)
			})
		})
	}
}

// emptyCommitExecutor reports neither a commit, a park nor an error for an accepted step.
type emptyCommitExecutor struct{ daemon.StepExecutor }

func (emptyCommitExecutor) CommitAcceptedStep(
	context.Context, leaf.RunID, int, schemas.ApprovalGrant, daemon.StepOutcome,
) (daemon.CommitStepOutcome, error) {
	return daemon.CommitStepOutcome{}, nil
}

func TestStepSchedulerParksEmptyCommitOutcome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFailureFixture(t)
		f.wrap = func(exec daemon.StepExecutor) daemon.StepExecutor { return emptyCommitExecutor{exec} }
		f.restart(t)
		f.start(t.Context(), t)
		f.assertParkedOnce(t, "attempt_failed")
		if rows := f.f.journal.rowsOf(daemon.EventExecutionStepFinished); len(rows) != 0 {
			t.Fatalf("step finished rows = %+v, want none", rows)
		}
		f.assertRestartIdle(t)
	})
}

func TestStepSchedulerParkFailureKeepsRunRecoverable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFailureFixture(t)
		export := f.broker.exportFn
		f.broker.exportFn = func(
			context.Context, broker.PortalRef, l0.GitOID, broker.BaseTreeSink,
		) (l0.BaseExport, error) {
			return l0.BaseExport{}, errors.New("export failed")
		}
		// Only the first park write fails. A second park would succeed with the wrong reason.
		failed := false
		f.f.store.failWrite = func(name string) error {
			if !failed && strings.Contains(name, "/slots/"+l1.RunSlotEscalation+"/") {
				failed = true
				return kindedError{kind: "store_failed"}
			}
			return nil
		}
		f.start(t.Context(), t)
		f.assertExecuting(t)
		if records := f.f.records(daemon.RecordExecutionParkFailed); len(records) != 1 {
			t.Fatalf("park failure records = %v, want one", records)
		}
		if len(f.broker.refs) != 1 {
			t.Fatalf("exports = %d, want one with no retry loop", len(f.broker.refs))
		}
		f.stop(t)
		f.f.logs.Reset()
		f.broker.exportFn = export
		f.restart(t)
		f.start(t.Context(), t)
		f.assertCommittedOnce(t)
		f.stop(t)
	})
}

//nolint:gocognit // The table holds every commit error and its settled result.
func TestStepSchedulerCommitErrorSettlesPendingEffect(t *testing.T) {
	commitRowError := func(f *failureFixture) { f.setFailAppend(daemon.EventGitCommitCreated) }
	// recoverOnReconcile ends the journal fault when reconciliation reads the ref.
	recoverOnReconcile := func(f *failureFixture) {
		read := f.broker.readRefFn
		f.broker.readRefFn = func(
			ctx context.Context, ref broker.PortalRef, name string,
		) (l0.GitOID, bool, error) {
			f.setFailAppend("")
			return read(ctx, ref, name)
		}
	}
	cases := map[string]struct {
		fault      func(*failureFixture)
		reason     string
		dispatches int
		committed  bool
	}{
		"journal error after the ref update": {
			fault: func(f *failureFixture) {
				commitRowError(f)
				recoverOnReconcile(f)
			},
			dispatches: 1, committed: true,
		},
		"progress error after the recorded commit": {
			fault: func(f *failureFixture) {
				failed := false
				f.run.progressErr = func() error {
					if failed || len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) == 0 {
						return nil
					}
					failed = true
					return errors.New("progress down")
				}
			},
			dispatches: 1, committed: true,
		},
		"journal error and an unchanged ref": {
			fault: func(f *failureFixture) {
				commitRowError(f)
				recoverOnReconcile(f)
				commit := f.broker.commitFn
				f.broker.commitFn = func(
					ctx context.Context, req broker.CommitRequest,
				) (broker.CommitResult, error) {
					result, err := commit(ctx, req)
					f.refMoved = false
					return result, err
				}
			},
			reason: "effect_failed", dispatches: 1,
		},
		"reconciliation also fails": {
			fault: commitRowError, reason: "effect_reconciliation_required", dispatches: 1,
		},
		"progress stays unreadable": {
			fault: func(f *failureFixture) {
				f.run.progressErr = func() error {
					if !f.refMoved {
						return nil
					}
					return errors.New("progress down")
				}
			},
			reason: "effect_reconciliation_required", dispatches: 1,
		},
		"error before the intent": {
			fault: func(f *failureFixture) {
				f.setFailAppend(string(schemas.FactoryEventEffectIntended))
			},
			reason: "attempt_failed",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFailureFixture(t)
				tc.fault(f)
				f.start(t.Context(), t)
				f.setFailAppend("")
				f.run.progressErr = nil
				if tc.committed {
					f.assertCommittedOnce(t)
				} else {
					f.assertParkedOnce(t, tc.reason)
				}
				if len(f.broker.commitReqs) != tc.dispatches {
					t.Fatalf("dispatches = %d, want %d", len(f.broker.commitReqs), tc.dispatches)
				}
				if records := f.f.records(daemon.RecordExecutionStepCommitFailed); len(records) != 1 {
					t.Fatalf("commit failure records = %v, want one", records)
				}
				f.assertRestartIdle(t)
			})
		})
	}

	t.Run("cancellation during the commit stays unparked", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFailureFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			commit := f.broker.commitFn
			f.broker.commitFn = func(
				ctx context.Context, req broker.CommitRequest,
			) (broker.CommitResult, error) {
				_, _ = commit(ctx, req)
				cancel()
				return broker.CommitResult{}, context.Canceled
			}
			f.start(ctx, t)
			f.stop(t)
			f.assertExecuting(t)
			if len(f.f.records(daemon.RecordExecutionParkFailed)) != 0 {
				t.Fatal("cancellation tried to park the run")
			}
			runs, _ := f.h.runtime.counts()
			f.restart(t)
			f.start(t.Context(), t)
			f.stop(t)
			f.assertParkedOnce(t, "verification_unported")
			if after, _ := f.h.runtime.counts(); after != runs || len(f.broker.commitReqs) != 1 ||
				len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 1 {
				t.Fatalf("restart ran %d attempts with %d dispatches, want the first commit reconciled",
					after-runs, len(f.broker.commitReqs))
			}
		})
	})
}

// TestStepSchedulerSettlesUnchangedTreeByCommit repairs a committed step with no net change, so the
// candidate tree equals the tree of the expected old commit.
//
//nolint:gocognit // The table holds every commit error and its settled result.
func TestStepSchedulerSettlesUnchangedTreeByCommit(t *testing.T) {
	cases := map[string]struct {
		moved bool
		fault func(*failureFixture)
	}{
		"journal error before the ref update": {
			fault: func(f *failureFixture) { f.setFailAppend(string(schemas.FactoryEventEffectFinished)) },
		},
		"progress error after the recorded failure": {
			fault: func(f *failureFixture) {
				failed := false
				f.run.progressErr = func() error {
					if failed || len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) == 0 {
						return nil
					}
					failed = true
					return errors.New("progress down")
				}
			},
		},
		"journal error after the ref update": {
			moved: true,
			fault: func(f *failureFixture) { f.setFailAppend(daemon.EventGitCommitCreated) },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFailureFixture(t)
				format := f.opts.format
				unchanged := candidateForAction(t, format, "hello")
				configureScopeAttempt(t, f.executorFixture, unchanged, unchanged, nil, nil)
				first := testHexOID(format, 'c')
				appendCommitRowForTest(t, f.f, first, f.tree)
				f.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
					if !tc.moved {
						return broker.CommitResult{}, broker.ErrCommitFailed
					}
					f.refMoved = true
					return broker.CommitResult{Commit: f.commit, TreeOID: f.tree}, nil
				}
				f.broker.readRefFn = func(context.Context, broker.PortalRef, string) (l0.GitOID, bool, error) {
					f.setFailAppend("")
					if !f.refMoved {
						return first, true, nil
					}
					return f.commit, true, nil
				}
				tc.fault(f)
				f.scheduler.RequestRepair(planRunIDValue)
				f.start(t.Context(), t)
				if len(f.broker.commitReqs) != 1 {
					t.Fatalf("dispatches = %d, want 1", len(f.broker.commitReqs))
				}
				commits := f.f.journal.rowsOf(daemon.EventGitCommitCreated)
				finished := f.f.journal.rowsOf(daemon.EventExecutionStepFinished)
				if !tc.moved {
					f.assertParkedOnce(t, "effect_failed")
					if len(commits) != 1 || len(finished) != 0 {
						t.Fatalf("commit rows = %d and finished rows = %d, want only the first commit",
							len(commits), len(finished))
					}
					f.assertRestartIdle(t)
					return
				}
				f.assertParkedOnce(t, "verification_unported")
				if len(commits) != 2 || len(finished) != 1 {
					t.Fatalf("commit rows = %d and finished rows = %d, want 2 and 1", len(commits), len(finished))
				}
				for _, row := range []l1.JournalInput{commits[1], finished[0]} {
					payload := decodeRowPayload(t, row)
					if payload["commit"] != string(f.commit) || payload["round"] != float64(2) {
						t.Fatalf("payload = %v, want the repair commit %s", payload, f.commit)
					}
				}
				f.assertRestartIdle(t)
			})
		})
	}
}

// appendCommitRowForTest records the first round of the first step as committed.
func appendCommitRowForTest(
	t *testing.T, f *planFixture, commit, tree l0.GitOID,
) {
	t.Helper()
	appendRowForTest(t, f, daemon.EventGitCommitCreated, map[string]any{
		"run_id": planRunIDValue, "step": 1, "round": 1,
		"commit": string(commit), "tree": string(tree),
	})
}

func appendRowForTest(t *testing.T, f *planFixture, action string, payload map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	id, err := f.newID()
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.journal.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		return tx.AppendInputs([]l1.JournalInput{{
			ID: id, TraceID: planRunIDValue, Actor: "system", ActionType: action,
			Payload: raw, Timestamp: planClockValue(),
		}})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStepExecutorRefusesInvalidTreeWithoutIgnoredPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFailureFixture(t, func(o *executorOptions) {
			o.plan = planWithActions(writePlanAction("src/l"))
		})
		format := f.opts.format
		rules := scopeTreeFileEntry(t, format, ".gitignore", 0o100644, "build/\n")
		// The kept link stays inside the tree only through the ignored link.
		candidate := scopeManifest(t, rules,
			scopeTreeSymlinkEntry(t, format, "build/d", "a/b/c"),
			scopeTreeSymlinkEntry(t, format, "src/l", "../build/d/../../../x"))
		if _, err := l0.TreeObjectOID(candidate); err != nil {
			t.Fatalf("the full tree must be valid: %v", err)
		}
		configureScopeAttempt(t, f.executorFixture, scopeManifest(t, rules), candidate, nil, nil)
		f.start(t.Context(), t)
		f.assertParkedOnce(t, "unsupported_tree_entry")
		if len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 0 ||
			len(f.broker.commitReqs) != 0 ||
			len(f.f.store.names(slotName(l1.RunSlotEffect, ""))) != 0 {
			t.Fatal("an invalid tree reached the effect path")
		}
		rows := f.f.journal.rowsOf(daemon.EventExecutionStepFailed)
		if len(rows) != 1 || decodeRowPayload(t, rows[0])["reason"] != "unsupported_tree_entry" {
			t.Fatalf("step failed rows = %+v", rows)
		}
		f.assertRestartIdle(t)
	})
}

// TestFailedReleaseKeepsParkReason refuses a hostile tree whose directory cannot be removed. The run keeps the
// one park with the reason of the refusal.
func TestFailedReleaseKeepsParkReason(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFailureFixture(t)
		base := scopeManifest(t)
		configureScopeAttempt(t, f.executorFixture, base, base, nil, func(ws *fakeWorkspace) {
			ws.walkErr = errors.New("unsupported_tree_entry")
			ws.releaseErr = errReleaseDown
		})
		f.start(t.Context(), t)
		if got := f.h.workspaces.last(t).released; !slices.Equal(got, []bool{false}) {
			t.Fatalf("releases = %v, want one removal", got)
		}
		f.assertParkedOnce(t, "unsupported_tree_entry")
		f.assertRestartIdle(t)
	})
}

func TestEffectSlotCleanupFailureParks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFailureFixture(t)
		f.setFailAppend(string(schemas.FactoryEventEffectIntended))
		// Only the first removal fails, so the reason must come from the reported failure.
		failed := false
		f.f.store.failRemove = func(string) error {
			if failed {
				return nil
			}
			failed = true
			return kindedError{kind: "store_failed"}
		}
		f.start(t.Context(), t)
		if logs := f.f.records(daemon.RecordExecutionEffectSlotCleanupFailed); len(logs) != 1 {
			t.Fatalf("cleanup failure logs = %v, want one", logs)
		}
		f.assertParkedOnce(t, "effect_reconciliation_required")
		if len(f.broker.commitReqs) != 0 {
			t.Fatal("the broker ran without an intent")
		}
		f.setFailAppend("")
		f.assertRestartIdle(t)
	})
}

func TestDaemonSignalDuringReconcileStopsAsSignal(t *testing.T) {
	run := func(t *testing.T, cancelled bool) schedulerRunResult {
		t.Helper()
		f := newSchedulerFixture(t, nil)
		f.state.entered, f.state.block = make(chan struct{}), make(chan struct{})
		if !cancelled {
			f.state.err = errors.New("scan failed")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := runSchedulerDaemon(ctx, daemon.Startup{
			InstanceID: "inst-reconcile", Journal: &schedulerServiceJournal{planJournal: f.f.journal},
			ExecutionScheduler: f.scheduler, Clock: handoffClock, NewID: f.f.newID,
		})
		<-f.state.entered
		if cancelled {
			cancel()
		} else {
			close(f.state.block)
		}
		result := <-done
		stopped := f.f.journal.rowsOf(daemon.EventDaemonStopped)
		if len(stopped) != 1 || decodeRowPayload(t, stopped[0])["reason"] != string(result.reason) {
			t.Fatalf("daemon.stopped rows = %+v, want reason %q", stopped, result.reason)
		}
		return result
	}
	if got := run(t, true); got.reason != daemon.StopReasonSignal || got.err != nil {
		t.Fatalf("stop on a signal = %q %v, want signal nil", got.reason, got.err)
	}
	if got := run(t, false); got.reason != daemon.StopReasonJournalFailed || got.err == nil {
		t.Fatalf("stop on a scan failure = %q %v, want journal_failed", got.reason, got.err)
	}
}

func assertFinishedRowCountsDroppedPaths(t *testing.T, dropped int) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		f := newFailureFixture(t)
		format := f.opts.format
		entries := make([]l0.TreeEntry, 0, 2+dropped)
		entries = append(entries,
			scopeTreeFileEntry(t, format, ".gitignore", 0o100644, "build/\n"),
			scopeTreeFileEntry(t, format, "src/a.txt", 0o100644, "hello"))
		f.tree = mustTreeOID(t, scopeManifest(t, entries...))
		for _, path := range []string{"build/a.o", "build/b.o"}[:dropped] {
			entries = append(entries, scopeTreeFileEntry(t, format, path, 0o100644, "bin"))
		}
		configureScopeAttempt(t, f.executorFixture, scopeManifest(t, entries[0]),
			scopeManifest(t, entries...), nil, nil)
		f.start(t.Context(), t)
		f.assertCommittedOnce(t)
		rows := f.f.journal.rowsOf(daemon.EventExecutionStepFinished)
		assertExactPayloadKeys(t, rows,
			[]string{"run_id", "step", "round", "commit", "tree", "ignored_dropped"})
		if got := decodeRowPayload(t, rows[0])["ignored_dropped"]; got != float64(dropped) {
			t.Fatalf("ignored_dropped = %v, want %d", got, dropped)
		}
		if strings.Contains(string(rows[0].Payload), "build/") {
			t.Fatalf("finished row carries a dropped path: %s", rows[0].Payload)
		}
		f.stop(t)
	})
}
