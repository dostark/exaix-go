package daemon_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	portalRunB leaf.RunID = "22222222-3333-4444-8555-666666666666"
	portalRunC leaf.RunID = "33333333-4444-4555-8666-777777777777"
	portalRunD leaf.RunID = "44444444-5555-4666-8777-888888888888"

	reasonInactive   = "portal_inactive"
	reasonTarget     = "portal_target_mismatch"
	reasonRepository = "portal_repository_mismatch"
	reasonGit        = "portal_git_unavailable"
	reasonUnbound    = "approval_binding_missing"
	otherAlias       = "docs"
)

func twoStepPlan(o *executorOptions) {
	o.plan = executorPlan()
	second := o.plan.Steps.Value[0]
	second.Step = 2
	o.plan.Steps.Value = append(o.plan.Steps.Value, second)
}

//nolint:gocognit,gocyclo // The cases share one restarted run and differ in the time of the activation.
func TestStepSchedulerWaitsForPortalActivation(t *testing.T) {
	// The first process gave the generation planGeneration. An equal number is still another activation.
	for name, generation := range map[string]uint64{"different generation": 1, "equal generation": planGeneration} {
		t.Run("activation after the start with "+name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRestartedFixture(t)
				f.world.next[planAlias] = generation - 1
				f.start(t.Context(), t)
				f.assertWaits(t, reasonInactive)
				payload := decodeRowPayload(t, f.f.journal.rowsOf(daemon.EventExecutionPortalWaiting)[0])
				if len(payload) != 6 || payload["run_id"] != planRunIDValue || payload["step"] != float64(1) ||
					payload["round"] != float64(1) || payload["portal"] != planAlias ||
					payload["portal_generation"] != float64(planGeneration) {
					t.Fatalf("waiting payload = %v", payload)
				}
				if len(f.world.checks) != 0 {
					t.Fatalf("Git checks of an inactive portal = %v", f.world.checks)
				}
				f.scheduler.Notify(planRunIDValue) // only an activation may end the wait
				synctest.Wait()
				f.assertWaits(t, reasonInactive)

				f.activateAndSettle()
				f.assertCommittedOnce(t)
				f.assertResumedOnce(t, generation)
				if got := f.waitReasons(t); len(got) != 1 {
					t.Fatalf("waiting reasons = %v, want one", got)
				}
				f.assertRestartIdle(t)
			})
		})
	}

	t.Run("activation resumes the remaining step", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t, twoStepPlan)
			first := testHexOID(f.opts.format, 'c')
			appendCommitRowForTest(t, f.f, first, f.tree)
			f.world.heads["refs/heads/factory/"+planRunIDValue] = first
			f.start(t.Context(), t)
			f.assertWaits(t, reasonInactive)
			f.activateAndSettle()
			f.assertParkedOnce(t, "verification_unported")
			f.assertResumedOnce(t, 1)
			if len(f.broker.commitReqs) != 1 || len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 2 ||
				len(f.f.journal.rowsOf(daemon.EventExecutionStepStarted)) != 1 {
				t.Fatalf("dispatches = %d, want only the second step", len(f.broker.commitReqs))
			}
		})
	})

	// Each case activates at one exact moment of the check. A lost wakeup leaves the run waiting.
	for name, at := range map[string]struct {
		read int
		done bool
	}{
		"before the check":             {1, false},
		"before the run waits":         {1, true},
		"between the wait and a read":  {2, false},
		"after the last read of state": {2, true},
	} {
		t.Run("activation "+name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRestartedFixture(t)
				f.world.onState = func(read int, done bool) {
					if read == at.read && done == at.done {
						f.activate()
					}
				}
				f.start(t.Context(), t)
				f.assertCommittedOnce(t)
				f.assertResumedOnce(t, 1)
				if got := f.waitReasons(t); len(got) > 1 {
					t.Fatalf("waiting reasons = %v, want at most one", got)
				}
			})
		})
	}

	t.Run("activation before Reconcile", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			f.activate()
			f.start(t.Context(), t)
			f.assertCommittedOnce(t)
			f.assertResumedOnce(t, 1)
			if got := f.waitReasons(t); len(got) != 0 {
				t.Fatalf("waiting reasons = %v, want none", got)
			}
		})
	})

	t.Run("a complete plan parks without a wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			appendCommitRowForTest(t, f.f, f.commit, f.tree)
			f.start(t.Context(), t)
			f.assertParkedOnce(t, "verification_unported")
			if len(f.waitReasons(t)) != 0 || f.world.stateReads != 0 {
				t.Fatal("a run without work waited for its portal")
			}
		})
	})
}

//nolint:gocognit // The table holds one changed fact for each refusal.
func TestPortalRebindRefusals(t *testing.T) {
	base := string(testHexOID(l0.GitObjectFormatSHA1, 'e'))
	const head = "refs/heads/factory/" + planRunIDValue
	seedBase := func(t *testing.T, f *failureFixture) {
		t.Helper()
		appendRowForTest(t, f.f, daemon.EventExecutionBaseExported, map[string]any{"commit": base})
		f.world.commits[base] = true
	}
	seedCommit := func(t *testing.T, f *failureFixture) {
		t.Helper()
		seedBase(t, f)
		appendCommitRowForTest(t, f.f, testHexOID(f.opts.format, 'c'), f.tree)
		f.world.heads[head] = testHexOID(f.opts.format, 'c')
	}
	seedOrphanSlot := func(t *testing.T, f *failureFixture) {
		t.Helper()
		seedCommit(t, f)
		first := testHexOID(f.opts.format, 'c')
		intent := makeEffectIntent(t, planRunIDValue, 2, 1, f.grant, f.opts.format, first, f.tree,
			first, "2026-03-04T05:06:07Z")
		publishEffectSlotForTest(t, f.f, intent.effectID, intent.raw)
		f.world.commits[string(first)] = true
	}
	for name, tc := range map[string]struct {
		seed   func(*testing.T, *failureFixture)
		breaks func(*portalWorld)
		repair func(*portalWorld)
		reason string
	}{
		"other target": {
			breaks: func(w *portalWorld) { w.target = leaf.Digest(strings.Repeat("b", 64)) },
			repair: func(w *portalWorld) { w.target = leaf.Digest(strings.Repeat("a", 64)) },
			reason: reasonTarget,
		},
		"missing base": {
			seed:   seedBase,
			breaks: func(w *portalWorld) { delete(w.commits, base) },
			repair: func(w *portalWorld) { w.commits[base] = true },
			reason: reasonRepository,
		},
		"missing head": {
			seed:   seedCommit,
			breaks: func(w *portalWorld) { delete(w.heads, head) },
			repair: func(w *portalWorld) { w.heads[head] = testHexOID(l0.GitObjectFormatSHA1, 'c') },
			reason: reasonRepository,
		},
		"other head": {
			seed:   seedCommit,
			breaks: func(w *portalWorld) { w.heads[head] = testHexOID(l0.GitObjectFormatSHA1, 'f') },
			repair: func(w *portalWorld) { w.heads[head] = testHexOID(l0.GitObjectFormatSHA1, 'c') },
			reason: reasonRepository,
		},
		// Without an intent row the slot is not a pending effect, so the recorded head must still match.
		"other head with an orphan effect slot": {
			seed:   seedOrphanSlot,
			breaks: func(w *portalWorld) { w.heads[head] = testHexOID(l0.GitObjectFormatSHA1, 'f') },
			repair: func(w *portalWorld) { w.heads[head] = testHexOID(l0.GitObjectFormatSHA1, 'c') },
			reason: reasonRepository,
		},
		"Git timeout": {
			seed:   seedBase,
			breaks: func(w *portalWorld) { w.baseErr = fmt.Errorf("git: %w", context.DeadlineExceeded) },
			repair: func(w *portalWorld) { w.baseErr = nil },
			reason: reasonGit,
		},
		"Git cancellation": {
			seed:   seedBase,
			breaks: func(w *portalWorld) { w.baseErr = fmt.Errorf("git: %w", context.Canceled) },
			repair: func(w *portalWorld) { w.baseErr = nil },
			reason: reasonGit,
		},
		"Git failure": {
			seed:   seedBase,
			breaks: func(w *portalWorld) { w.readErr = errors.New("git down") },
			repair: func(w *portalWorld) { w.readErr = nil },
			reason: reasonGit,
		},
	} {
		t.Run("waits for "+name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRestartedFixture(t, twoStepPlan)
				if tc.seed != nil {
					tc.seed(t, f)
				}
				f.world.edit(tc.breaks)
				f.start(t.Context(), t)
				f.activateAndSettle()
				f.assertWaits(t, reasonInactive, tc.reason)
				f.activateAndSettle() // each activation that does not resume the run writes one record
				f.assertWaits(t, reasonInactive, tc.reason, tc.reason)
				if len(f.world.rebounds()) != 0 {
					t.Fatal("a refused activation wrote a rebound row")
				}
				for _, call := range f.world.checks {
					if call != "ResolveBase" && call != "ReadRef" && call != "ObjectFormat" {
						t.Fatalf("the check made the Git call %s", call)
					}
				}
				f.world.edit(tc.repair)
				f.activateAndSettle()
				f.assertResumedOnce(t, 3)
				if len(f.broker.commitReqs) == 0 || len(f.waitReasons(t)) != 3 {
					t.Fatal("a correct activation did not resume the run")
				}
			})
		})
	}

	edit := func(change func(*l1.RunPortalBinding)) func(*portalWorld) {
		return func(w *portalWorld) {
			binding := w.bindings[planRunIDValue]
			change(&binding)
			w.bindings[planRunIDValue] = binding
		}
	}
	for name, damage := range map[string]func(*portalWorld){
		"no binding":           func(w *portalWorld) { delete(w.bindings, planRunIDValue) },
		"other alias":          edit(func(b *l1.RunPortalBinding) { b.Alias = otherAlias }),
		"other repository":     edit(func(b *l1.RunPortalBinding) { b.RepositoryID = "portal/docs" }),
		"no generation":        edit(func(b *l1.RunPortalBinding) { b.Generation = 0 }),
		"retired binding":      edit(func(b *l1.RunPortalBinding) { b.Retired = true }),
		"other policy":         func(w *portalWorld) { w.policy = leaf.Digest(strings.Repeat("b", 64)) },
		"unidentified process": edit(func(b *l1.RunPortalBinding) { b.InstanceID = "one" }),
	} {
		t.Run("parks for "+name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRestartedFixture(t)
				f.world.edit(damage)
				f.activate()
				f.start(t.Context(), t)
				f.assertParkedOnce(t, reasonUnbound)
				f.activateAndSettle()
				f.assertParkedOnce(t, reasonUnbound)
				f.assertNoWork(t)
				if len(f.waitReasons(t)) != 0 || len(f.world.rebounds()) != 0 {
					t.Fatal("a refused binding waited or was replaced")
				}
			})
		})
	}
}

//nolint:gocognit // The test follows several runs through one activation for each alias.
func TestWaitingRunDoesNotBlockOtherWork(t *testing.T) {
	t.Run("other runs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := newWaitingSchedulerFixture(t)
			for _, runID := range []leaf.RunID{portalRunB, portalRunC, portalRunD} {
				addSchedulerRun(t, f, runID)
			}
			w.bind(portalRunB, planAlias)
			// The grants of the fixture name one repository, so the other alias is only the waiting key.
			w.bind(portalRunC, planAlias)
			w.bind(portalRunD, planAlias)
			f.state.runs = []leaf.RunID{planRunIDValue, portalRunB}
			f.start(t)
			w.activate(otherAlias)
			f.scheduler.PortalActivated(otherAlias)
			synctest.Wait()
			if runs := f.executedRuns(); len(runs) != 0 {
				t.Fatalf("an activation of another alias started %v", runs)
			}
			for _, runID := range f.state.runs {
				if got := waitReasonsOf(t, f.f, runID); len(got) != 1 {
					t.Fatalf("run %s waits with %v, want one row", runID, got)
				}
			}
			// A run approved in this process has a binding of this process.
			w.edit(func(w *portalWorld) {
				binding := w.bindings[portalRunD]
				binding.InstanceID, binding.Generation = w.instance, 1
				w.bindings[portalRunD] = binding
			})
			f.scheduler.Notify(portalRunD)
			synctest.Wait()
			if runs := f.executedRuns(); !slices.Equal(runs, []leaf.RunID{portalRunD}) {
				t.Fatalf("executed runs = %v, want only the run of this process", runs)
			}
			w.activate(planAlias)
			f.scheduler.PortalActivated(planAlias)
			synctest.Wait()
			if runs := f.executedRuns(); !slices.Equal(
				runs, []leaf.RunID{portalRunD, planRunIDValue, portalRunB}) {
				t.Fatalf("executed runs = %v, want both waiting runs once", runs)
			}
			if len(w.rebounds()) != 2 || len(f.resumeReasons(t)) != 2 {
				t.Fatalf("rebound rows %d, resume rows %d, want 2 each", len(w.rebounds()), len(f.resumeReasons(t)))
			}
			f.stop(t)
		})
	})

	t.Run("a run of another alias keeps waiting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := newWaitingSchedulerFixture(t)
			addSchedulerRun(t, f, portalRunC)
			grant := f.f.grant(f.f.grantSlots()[0])
			grant.RepositoryID = "portal/" + otherAlias
			replaceGrantForTest(t, f.f, portalRunC, f.f.grantSlots()[0], grant)
			w.bind(portalRunC, otherAlias)
			f.state.runs = []leaf.RunID{planRunIDValue, portalRunC}
			f.start(t)
			w.activate(planAlias)
			f.scheduler.PortalActivated(planAlias)
			synctest.Wait()
			if runs := f.executedRuns(); !slices.Equal(runs, []leaf.RunID{planRunIDValue}) {
				t.Fatalf("executed runs = %v, want only the run of the alias", runs)
			}
			if got := waitReasonsOf(t, f.f, portalRunC); len(got) != 1 {
				t.Fatalf("the other alias wrote %v, want its first row only", got)
			}
			w.activate(otherAlias)
			f.scheduler.PortalActivated(otherAlias)
			synctest.Wait()
			if runs := f.executedRuns(); !slices.Equal(runs, []leaf.RunID{planRunIDValue, portalRunC}) {
				t.Fatalf("executed runs = %v, want the second alias too", runs)
			}
			f.stop(t)
		})
	})

	t.Run("planning takes the attempt slot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			f.start(t.Context(), t)
			f.assertWaits(t, reasonInactive)
			held := f.holdSlot(t) // fails when the waiting run holds the slot
			if err := held.Release(); err != nil {
				t.Fatal(err)
			}
			f.activateAndSettle()
			f.assertCommittedOnce(t)
		})
	})
}

//nolint:gocognit // The test follows one run through three daemon processes.
func TestWaitingRunSurvivesSecondRestart(t *testing.T) {
	t.Run("the second process resumes it once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			f.start(t.Context(), t)
			stopped, cancel := context.WithCancel(t.Context())
			cancel() // the drain must not need any time
			synctest.Wait()
			if err := f.scheduler.Wait(stopped); err != nil && !errors.Is(err, context.Canceled) {
				t.Fatalf("Wait: %v", err)
			}
			synctest.Wait()
			f.stop(t)
			f.assertWaits(t, reasonInactive)
			f.activateAndSettle() // a stopped scheduler takes no work
			f.assertWaits(t, reasonInactive)
			f.world.deactivate(planAlias)

			f.world.reboot(portalInstanceThird)
			f.restart(t)
			f.start(t.Context(), t)
			f.assertWaits(t, reasonInactive, reasonInactive)
			f.activateAndSettle()
			f.assertCommittedOnce(t)
			f.assertResumedOnce(t, 1)
			f.assertRestartIdle(t)
		})
	})

	t.Run("a rebound run waits again after the next restart", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := newWaitingSchedulerFixture(t)
			f.start(t)
			w.activate(planAlias)
			f.scheduler.PortalActivated(planAlias)
			synctest.Wait()
			f.stop(t)
			w.reboot(portalInstanceThird)
			f.useWorld(t, w)
			f.start(t)
			if got := waitReasonsOf(t, f.f, planRunIDValue); len(got) != 2 {
				t.Fatalf("waiting reasons = %v, want one for each process", got)
			}
			w.activate(planAlias)
			f.scheduler.PortalActivated(planAlias)
			synctest.Wait()
			rebounds := w.rebounds()
			if len(rebounds) != 2 || rebounds[1].PreviousInstanceID != portalInstanceNow ||
				rebounds[1].PreviousGeneration != 1 || rebounds[1].InstanceID != portalInstanceThird {
				t.Fatalf("rebound rows = %+v, want one for each process", rebounds)
			}
			f.stop(t)
		})
	})

	t.Run("the stale container is removed at each start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := newWaitingSchedulerFixture(t)
			f.setProgress(planRunIDValue, l1.StepProgress{
				AttemptID: schedulerAttemptA, AttemptStep: 1, AttemptRound: 1, PendingStep: 1, PendingRound: 1,
			})
			f.start(t)
			f.stop(t)
			w.reboot(portalInstanceThird)
			f.useWorld(t, w)
			f.start(t)
			if f.runtime.attemptsReclaimed != 2 || len(f.resumeReasons(t)) != 0 {
				t.Fatalf("reclaims = %d, resumes = %v", f.runtime.attemptsReclaimed, f.resumeReasons(t))
			}
			w.activate(planAlias)
			f.scheduler.PortalActivated(planAlias)
			synctest.Wait()
			if got := f.resumeReasons(t); !slices.Equal(got, []string{"stale_attempt_reclaimed"}) {
				t.Fatalf("resume reasons = %v", got)
			}
			if runs := f.executedRuns(); len(runs) != 1 {
				t.Fatalf("executions = %v, want one", runs)
			}
			f.stop(t)
		})
	})
}

func seedPendingEffect(t *testing.T, f *failureFixture, status leaf.EffectStatus) {
	t.Helper()
	seedStepEffect(t, f, 1, f.opts.resolved, l0.ZeroGitOID(f.opts.format), status)
}

func seedStepEffect(
	t *testing.T, f *failureFixture, step int, base, old l0.GitOID, status leaf.EffectStatus,
) {
	t.Helper()
	intent := makeEffectIntent(t, planRunIDValue, step, 1, f.grant, f.opts.format, base, f.tree,
		old, "2026-03-04T05:06:07Z")
	publishEffectSlotForTest(t, f.f, intent.effectID, intent.raw)
	appendEffectIntentAndStatusForTest(t, f.f, intent, status)
	f.world.commits[string(base)] = true
}

func TestPendingEffectSettlesAfterActivation(t *testing.T) {
	for _, status := range []leaf.EffectStatus{
		leaf.EffectStatusIntended, leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusSucceeded,
	} {
		t.Run(string(status)+" with a moved ref", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRestartedFixture(t)
				seedPendingEffect(t, f, status)
				f.refMoved = true
				f.world.heads["refs/heads/factory/"+planRunIDValue] = f.commit
				f.start(t.Context(), t)
				f.assertWaits(t, reasonInactive)
				f.activateAndSettle()
				f.assertParkedOnce(t, "verification_unported")
				runs, _ := f.h.runtime.counts()
				if len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 1 ||
					len(f.broker.commitReqs) != 0 || runs != 0 || len(f.world.rebounds()) != 1 {
					t.Fatalf("commit rows = %d, dispatches = %d, attempts = %d, want one row only",
						len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)), len(f.broker.commitReqs), runs)
				}
				f.assertRestartIdle(t)
			})
		})
	}

	t.Run("the second step moved the recorded head", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t, twoStepPlan)
			first := testHexOID(f.opts.format, 'c')
			appendCommitRowForTest(t, f.f, first, f.tree)
			seedStepEffect(t, f, 2, first, first, leaf.EffectStatusIntended)
			f.refMoved = true
			f.world.heads["refs/heads/factory/"+planRunIDValue] = f.commit
			f.start(t.Context(), t)
			f.activateAndSettle()
			f.assertParkedOnce(t, "verification_unported")
			if len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 2 || len(f.broker.commitReqs) != 0 {
				t.Fatal("the moved ref of the second step was not recorded once")
			}
		})
	})

	t.Run("a ref that did not move", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			seedPendingEffect(t, f, leaf.EffectStatusIntended)
			f.start(t.Context(), t)
			f.activateAndSettle()
			f.assertParkedOnce(t, "effect_failed")
			if len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 || len(f.broker.commitReqs) != 0 {
				t.Fatal("a failed effect wrote a commit")
			}
		})
	})

	t.Run("the base commit of the effect is missing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			seedPendingEffect(t, f, leaf.EffectStatusIntended)
			clear(f.world.commits)
			f.start(t.Context(), t)
			f.activateAndSettle()
			f.assertWaits(t, reasonInactive, reasonRepository)
		})
	})

	t.Run("unreadable run state does not open the portal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			seedPendingEffect(t, f, leaf.EffectStatusIntended)
			f.start(t.Context(), t)
			f.run.mu.Lock()
			f.run.stateErr = errors.New("state down")
			f.run.mu.Unlock()
			f.scheduler.Notify(planRunIDValue)
			synctest.Wait()
			f.assertWaits(t, reasonInactive)
		})
	})
}

//nolint:gocognit // The cases end the authority of a run at each moment of one process.
func TestDeactivationInProcessKeepsRevocation(t *testing.T) {
	ends := map[string]func(*portalWorld){
		"deactivation":      func(w *portalWorld) { w.deactivate(planAlias) },
		"second activation": func(w *portalWorld) { w.activate(planAlias) },
	}
	for name, end := range ends {
		t.Run(name+" in one process", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRestartedFixture(t)
				f.world.activate(planAlias)
				f.world.edit(func(w *portalWorld) {
					binding := w.bindings[planRunIDValue]
					binding.InstanceID, binding.Generation = w.instance, 1
					w.bindings[planRunIDValue] = binding
				})
				f.startAfterFault(t, func() { end(f.world); f.scheduler.PortalActivated(planAlias) })
				f.assertParkedOnce(t, reasonUnbound)
				f.activateAndSettle()
				if len(f.world.rebounds()) != 0 || len(f.waitReasons(t)) != 0 || len(f.broker.commitReqs) != 0 {
					t.Fatal("the run took another activation of its own process")
				}
			})
		})

		t.Run(name+" before the restart", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newRestartedFixture(t)
				f.world.edit(func(w *portalWorld) {
					w.instance = portalInstanceOld
					w.active[planAlias], w.next[planAlias] = planGeneration, planGeneration
				})
				end(f.world)
				f.world.reboot(portalInstanceNow)
				f.activate()
				f.start(t.Context(), t)
				f.assertParkedOnce(t, reasonUnbound)
				f.activateAndSettle()
				f.assertNoWork(t)
			})
		})

		// The authority ends between the last state read and the rebound row, or right after the row.
		for moment, before := range map[string]bool{
			"before the rebound row": true, "after the rebound row": false,
		} {
			t.Run(name+" "+moment, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newRestartedFixture(t)
					f.start(t.Context(), t)
					ended := false
					finish := func() {
						if !ended {
							ended = true
							end(f.world)
							f.scheduler.PortalActivated(planAlias)
						}
					}
					if before {
						// The first read finds the binding of the old process. The second read is the last one.
						f.world.stateReads = 0
						f.world.onState = func(read int, done bool) {
							if read == 2 && done {
								finish()
							}
						}
					} else {
						f.world.onUse = finish // the first Git call of the executor follows the row
					}
					f.activateAndSettle()
					if !ended {
						t.Fatal("the test did not end the activation")
					}
					if len(f.broker.commitReqs) != 0 || len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
						t.Fatal("the run worked with a generation that is not active")
					}
					f.assertParkedOnce(t, reasonUnbound)
					if len(f.world.rebounds()) != 1 {
						t.Fatalf("rebound rows = %d, want one", len(f.world.rebounds()))
					}
				})
			})
		}
	}
}

func TestReboundRowFailureStartsNoWork(t *testing.T) {
	t.Run("without an effect", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			f.start(t.Context(), t)
			f.setFailAppend(daemon.EventExecutionPortalRebound)
			f.activateAndSettle()
			f.assertParkedOnce(t, "attempt_failed")
			f.assertNoWork(t)
		})
	})
	t.Run("with a pending effect", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			seedPendingEffect(t, f, leaf.EffectStatusIntended)
			f.start(t.Context(), t)
			f.setFailAppend(daemon.EventExecutionPortalRebound)
			f.activateAndSettle()
			f.assertParkedOnce(t, "effect_reconciliation_required")
			f.assertNoWork(t)
		})
	})
	t.Run("during the start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			f.activate()
			f.setFailAppend(daemon.EventExecutionPortalRebound)
			f.scheduler.Start(t.Context())
			if err := f.scheduler.Reconcile(t.Context()); err == nil {
				t.Fatal("Reconcile accepted a failed journal write")
			}
			synctest.Wait()
			f.assertExecuting(t)
			f.assertNoWork(t)
			f.stop(t)
		})
	})
	t.Run("a failed waiting row keeps the wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			f.start(t.Context(), t)
			f.setFailAppend(daemon.EventExecutionPortalWaiting)
			f.world.edit(func(w *portalWorld) { w.target = leaf.Digest(strings.Repeat("b", 64)) })
			f.activateAndSettle()
			f.assertExecuting(t)
			f.assertNoWork(t)
			f.world.edit(func(w *portalWorld) { w.target = leaf.Digest(strings.Repeat("a", 64)) })
			f.activateAndSettle()
			f.assertCommittedOnce(t)
		})
	})
	t.Run("a failed waiting row stops the start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newRestartedFixture(t)
			f.setFailAppend(daemon.EventExecutionPortalWaiting)
			if err := f.scheduler.Reconcile(t.Context()); err == nil {
				t.Fatal("Reconcile accepted a failed journal write")
			}
		})
	})
}

// TestDamagedRunWithPendingEffect loses the plan of a run whose ref moved. The commit is recorded before the
// run parks.
func TestDamagedRunWithPendingEffect(t *testing.T) {
	for name, damage := range planDamages() {
		for _, moved := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, ref moved %t", name, moved), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newRestartedFixture(t)
					seedPendingEffect(t, f, leaf.EffectStatusIntended)
					commits, reason := 0, "effect_failed"
					if moved {
						commits, reason = 1, "attempt_failed"
						f.refMoved = true
						f.world.heads["refs/heads/factory/"+planRunIDValue] = f.commit
					}
					damage(f.f)
					f.start(t.Context(), t)
					f.assertWaits(t, reasonInactive)
					f.activateAndSettle()
					f.assertParkedOnce(t, reason)
					rows := f.f.journal.rowsOf(daemon.EventGitCommitCreated)
					runs, _ := f.h.runtime.counts()
					if len(rows) != commits || len(f.broker.commitReqs) != 0 || runs != 0 {
						t.Fatalf("commit rows = %d, dispatches = %d, attempts = %d, want %d commit rows only",
							len(rows), len(f.broker.commitReqs), runs, commits)
					}
					f.assertRestartIdle(t)
				})
			})
		}
	}
}

func planDamages() map[string]func(*planFixture) {
	return map[string]func(*planFixture){
		"missing plan":     func(f *planFixture) { f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem) },
		"corrupt plan":     func(f *planFixture) { f.rawSlot(l1.RunSlotPlan, daemon.PlanSlotItem, []byte("{")) },
		"undecodable plan": func(f *planFixture) { f.replaceSlot(l1.RunSlotPlan, daemon.PlanSlotItem, []byte("{")) },
	}
}

//nolint:gocognit // The table holds each damage and each error that still stops the daemon.
func TestDamagedRunDoesNotStopStartup(t *testing.T) {
	plan := slotName(l1.RunSlotPlan, daemon.PlanSlotItem)
	for name, damage := range planDamages() {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newSchedulerFixture(t, nil)
				addSchedulerRun(t, f, portalRunB)
				f.state.runs = []leaf.RunID{planRunIDValue, portalRunB}
				damage(f.f)
				f.start(t)
				assertParkedWithEscalation(t, f, reasonUnbound, leaf.EscalationKindApprovalRequired)
				if runs := f.executedRuns(); !slices.Equal(runs, []leaf.RunID{portalRunB}) {
					t.Fatalf("executed runs = %v, want the healthy run", runs)
				}
				f.stop(t)
				parked := len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
				f.state.runs = []leaf.RunID{portalRunB}
				f.useWorld(t, sameProcessWorld(t, f.f.journal))
				f.start(t)
				if again := len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)); again != parked {
					t.Fatalf("state events = %d, want %d after the second start", again, parked)
				}
				f.stop(t)
			})
		})

		t.Run(name+" of an approved run", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newSchedulerFixture(t, nil)
				addSchedulerRun(t, f, portalRunB)
				popLastFactoryEvent(t, f.f) // the run is approved and not executing
				f.state.runs = []leaf.RunID{portalRunB}
				f.handoff = newTestHandoff(t, f.f, &handoffScanner{runs: []leaf.RunID{planRunIDValue}}, nil)
				damage(f.f)
				f.useWorld(t, sameProcessWorld(t, f.f.journal))
				f.start(t)
				logs := f.f.records(daemon.RecordExecutionHandoffFailed)
				if len(logs) != 1 || logs[0]["run_id"] != planRunIDValue {
					t.Fatalf("handoff records = %v, want one", logs)
				}
				if runs := f.executedRuns(); !slices.Equal(runs, []leaf.RunID{portalRunB}) {
					t.Fatalf("executed runs = %v, want the healthy run", runs)
				}
				f.stop(t)
			})
		})
	}

	t.Run("a run that cannot park stops the start", func(t *testing.T) {
		f := newSchedulerFixture(t, nil)
		f.f.dropSlot(l1.RunSlotRun, "definition")
		f.f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
		f.f.store.failWrite = func(name string) error {
			if strings.Contains(name, "/slots/"+l1.RunSlotEscalation+"/") {
				return kindedError{kind: "store_failed"}
			}
			return nil
		}
		if err := f.scheduler.Reconcile(t.Context()); err == nil {
			t.Fatal("Reconcile accepted a park failure")
		}
		if logs := f.f.records(daemon.RecordExecutionParkFailed); len(logs) != 1 {
			t.Fatalf("park failure records = %v, want one", logs)
		}
	})

	for name, fault := range map[string]func(*schedulerFixture){
		"failed journal read": func(f *schedulerFixture) { f.progress.err = errors.New("journal down") },
		"failed slot read": func(f *schedulerFixture) {
			f.f.store.failRead = func(slot string) error {
				if slot == plan {
					return kindedError{kind: "store_failed"}
				}
				return nil
			}
		},
		"failed container removal of a damaged run": func(f *schedulerFixture) {
			f.setProgress(planRunIDValue, l1.StepProgress{
				AttemptID: schedulerAttemptA, AttemptStep: 1, AttemptRound: 1, PendingStep: 1, PendingRound: 1,
			})
			f.runtime.reclaimAttemptErr = errors.New("podman down")
			f.f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
		},
	} {
		t.Run(name+" stops the start", func(t *testing.T) {
			f := newSchedulerFixture(t, nil)
			fault(f)
			if err := f.scheduler.Reconcile(t.Context()); err == nil {
				t.Fatal("Reconcile accepted the failure")
			}
		})
	}
}

// sameProcessWorld binds the test runs to the running process.
func sameProcessWorld(t *testing.T, journal *planJournal) *portalWorld {
	t.Helper()
	w := newPortalWorld(t, journal)
	w.bind(portalRunB, planAlias)
	for runID, binding := range w.bindings {
		binding.InstanceID, binding.Generation = w.instance, 1
		w.bindings[runID] = binding
	}
	return w
}

func replaceGrantForTest(
	t *testing.T, f *planFixture, runID leaf.RunID, item string, grant schemas.ApprovalGrant,
) {
	t.Helper()
	raw, err := schemas.EncodeApprovalGrant(grant)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := l1.NewRunDirectory(string(runID), f.store)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotGrant, item)
	if err != nil {
		t.Fatal(err)
	}
	if err = directory.RemoveRunContent(t.Context(), slot); err != nil {
		t.Fatal(err)
	}
	if _, err = directory.PublishRunContent(t.Context(), slot, raw); err != nil {
		t.Fatal(err)
	}
}
