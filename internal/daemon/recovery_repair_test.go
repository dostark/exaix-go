package daemon_test

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type recoveryUsage struct {
	decisionRows     int
	decisionConsumed int
	grantConsumed    int
	commits          int
}

func recoveryUsageOf(f *planFixture) recoveryUsage {
	usage := recoveryUsage{
		decisionRows: len(f.journal.rowsOf(daemon.EventPlanApproved)) +
			len(f.journal.rowsOf(daemon.EventPlanRejected)) +
			len(f.journal.rowsOf(daemon.EventPlanRevised)),
		decisionConsumed: len(f.journal.eventsOf(schemas.FactoryEventDecisionConsumed)),
		commits:          len(f.journal.rowsOf(daemon.EventGitCommitCreated)),
	}
	for _, event := range f.journal.eventsOf(schemas.FactoryEventGrantStateChanged) {
		if event.GrantState.IsSet() && event.GrantState.Value == leaf.ApprovalGrantConsumed {
			usage.grantConsumed++
		}
	}
	return usage
}

func appendRecoveryTailStates(t *testing.T, f *planFixture, state leaf.RunState) {
	t.Helper()
	var tail []leaf.RunState
	switch state {
	case leaf.RunStateExecuting:
		tail = []leaf.RunState{leaf.RunStateExecuting}
	case leaf.RunStateVerifying:
		tail = []leaf.RunState{leaf.RunStateExecuting, leaf.RunStateVerifying}
	case leaf.RunStateAwaitingIntegrationApproval:
		tail = []leaf.RunState{
			leaf.RunStateExecuting, leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
		}
	case leaf.RunStateIntegrating:
		tail = []leaf.RunState{
			leaf.RunStateExecuting, leaf.RunStateVerifying,
			leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating,
		}
	case leaf.RunStateHandover:
		tail = []leaf.RunState{leaf.RunStateExecuting, leaf.RunStateHandover}
	default:
		return
	}
	f.approved()
	for _, next := range tail {
		appendRecoveryState(t, f, next)
	}
}

func newRecoveryStateFixture(t *testing.T, state leaf.RunState) *planFixture {
	t.Helper()
	states := []leaf.RunState{leaf.RunStatePlanning}
	if state != leaf.RunStatePlanning {
		states = append(states, leaf.RunStateAwaitingPlanApproval)
	}
	f := newPlanFixture(t, func(s *planFixtureSpec) { s.states = states })
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	appendRecoveryTailStates(t, f, state)
	return f
}

func TestRecoveryMissingOrCorruptRunDefinitionParksInEveryState(t *testing.T) {
	states := []leaf.RunState{
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
		leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating,
		leaf.RunStateHandover,
	}
	corruptions := map[string]func(*planFixture){
		"missing": func(f *planFixture) { f.dropSlot(l1.RunSlotRun, "definition") },
		"corrupt": func(f *planFixture) {
			f.replaceSlot(l1.RunSlotRun, "definition", []byte("not a run"))
		},
	}
	for _, state := range states {
		for name, corrupt := range corruptions {
			t.Run(string(state)+"/"+name, func(t *testing.T) {
				f := newRecoveryStateFixture(t, state)
				corrupt(f)
				r := newRecoverySchedulerFixture(t, f)
				r.reconcile(t)
				if got := lastParkRunState(f); got != leaf.RunStateParked {
					t.Fatalf("state = %q, want parked", got)
				}
				if _, err := schemas.DecodeEscalation(
					mustEscalation(t, f, daemon.PlanReasonRunContentUnrecoverable), schemas.DefaultLimits(),
				); err != nil {
					t.Fatalf("escalation: %v", err)
				}
				assertRunRecovered(t, r.recoveredRecords(), leaf.RunStateParked,
					daemon.PlanReasonRunContentUnrecoverable)
			})
		}
	}
}

func TestRecoveryParkFailureReportsNoSuccess(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	f.dropSlot(l1.RunSlotRequest, "source")
	f.journal.failAppend = string(schemas.FactoryEventRunStateChanged)
	r := newRecoverySchedulerFixture(t, f)
	if err := r.scheduler.Reconcile(t.Context()); err == nil {
		t.Fatal("Reconcile succeeded while the damaged run could not park")
	}
	if records := r.recoveredRecords(); len(records) != 0 {
		t.Fatalf("run.recovered records = %v, want none on park failure", records)
	}
}

func TestRecoveryExecutingHeldOrQuarantinedReportsParked(t *testing.T) {
	cases := map[string]l1.StepProgress{
		"held change": {
			HeldAttemptID: schedulerAttemptA, HeldAttemptReason: "out_of_scope_change",
			HeldAttemptStep: 1, HeldAttemptRound: 1, PendingStep: 1, PendingRound: 1,
		},
		"quarantined attempt": {
			TerminalAttemptID: schedulerAttemptA, TerminalAttemptAction: daemon.EventAttemptQuarantined,
			PendingStep: 1, PendingRound: 1,
		},
	}
	for name, progress := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRecoveryStateFixture(t, leaf.RunStateExecuting)
			r := newRecoverySchedulerFixture(t, f)
			r.progress.progress[f.run.RunID] = progress
			r.reconcile(t)
			if got := lastParkRunState(f); got != leaf.RunStateParked {
				t.Fatalf("state = %q, want parked", got)
			}
			records := r.recoveredRecords()
			if len(records) != 1 || records[0]["state"] != string(leaf.RunStateParked) ||
				records[0]["reason"] == daemon.RecoveryReasonExecutingResumed ||
				records[0]["reason"] == "" {
				t.Fatalf("run.recovered records = %v, want one parked record with a park reason", records)
			}
		})
	}
}

func TestRecoveryIntegrationParksMissingOrInvalidBinding(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		mutate func(*testing.T, *planFixture, *recoverySchedulerFixture)
	}{
		{
			name: "missing grant", reason: daemon.PlanReasonApprovalBindingMissing,
			mutate: func(t *testing.T, f *planFixture, _ *recoverySchedulerFixture) {
				t.Helper()
				f.dropSlot(l1.RunSlotGrant, f.grantSlots()[0])
			},
		},
		{
			name: "invalid grant", reason: daemon.PlanReasonApprovalBindingMissing,
			mutate: func(t *testing.T, f *planFixture, _ *recoverySchedulerFixture) {
				t.Helper()
				f.replaceSlot(l1.RunSlotGrant, f.grantSlots()[0], []byte("{"))
			},
		},
		{
			name: "grant plan digest mismatch", reason: daemon.PlanReasonApprovalBindingMissing,
			mutate: func(t *testing.T, f *planFixture, _ *recoverySchedulerFixture) {
				t.Helper()
				editGrant(t, f, func(grant *schemas.ApprovalGrant) {
					digest := otherDigest()
					grant.PlanDigest, grant.ContentDigest = digest, digest
				})
			},
		},
		{
			name: "missing approval row", reason: daemon.PlanReasonApprovalBindingMissing,
			mutate: func(_ *testing.T, f *planFixture, _ *recoverySchedulerFixture) {
				f.journal.removeRows(daemon.EventPlanApproved)
			},
		},
		{
			name: "portal binding mismatch", reason: daemon.PlanReasonApprovalBindingMissing,
			mutate: func(_ *testing.T, _ *planFixture, r *recoverySchedulerFixture) {
				r.portals.mu.Lock()
				r.portals.binding.Alias = "other"
				r.portals.mu.Unlock()
			},
		},
		{
			name: "missing request source", reason: daemon.PlanReasonRunContentUnrecoverable,
			mutate: func(_ *testing.T, f *planFixture, _ *recoverySchedulerFixture) {
				f.dropSlot(l1.RunSlotRequest, "source")
			},
		},
		{
			name: "missing plan slot", reason: daemon.PlanReasonRunContentUnrecoverable,
			mutate: func(_ *testing.T, f *planFixture, _ *recoverySchedulerFixture) {
				f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
			},
		},
	}
	states := []leaf.RunState{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating}
	for _, state := range states {
		for _, tc := range cases {
			t.Run(string(state)+"/"+tc.name, func(t *testing.T) {
				f := newIntegrationRecoveryFixture(t, recoveryIntegrationPath(state)...)
				r := newRecoverySchedulerFixture(t, f)
				tc.mutate(t, f, r)
				r.reconcile(t)
				if got := lastParkRunState(f); got != leaf.RunStateParked {
					t.Fatalf("state = %q, want parked", got)
				}
				if _, err := schemas.DecodeEscalation(
					mustEscalation(t, f, tc.reason), schemas.DefaultLimits(),
				); err != nil {
					t.Fatalf("escalation: %v", err)
				}
				assertRunRecovered(t, r.recoveredRecords(), leaf.RunStateParked, tc.reason)
			})
		}
	}
}

func recoveryIntegrationPath(state leaf.RunState) []leaf.RunState {
	if state == leaf.RunStateIntegrating {
		return []leaf.RunState{
			leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating,
		}
	}
	return []leaf.RunState{leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval}
}

func TestRecoveryVerifyingParksMissingContentAndInvalidGrant(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		mutate func(*testing.T, *pass1Fixture)
	}{
		{
			name: "missing plan slot", reason: daemon.PlanReasonRunContentUnrecoverable,
			mutate: func(_ *testing.T, p *pass1Fixture) {
				p.f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
			},
		},
		{
			name: "corrupt plan slot", reason: daemon.PlanReasonRunContentUnrecoverable,
			mutate: func(_ *testing.T, p *pass1Fixture) {
				p.f.replaceSlot(l1.RunSlotPlan, daemon.PlanSlotItem, []byte("not a plan"))
			},
		},
		{
			name: "missing grant", reason: daemon.PlanReasonApprovalBindingMissing,
			mutate: func(t *testing.T, p *pass1Fixture) {
				t.Helper()
				p.f.dropSlot(l1.RunSlotGrant, p.f.grantSlots()[0])
			},
		},
		{
			name: "invalid grant", reason: daemon.PlanReasonApprovalBindingMissing,
			mutate: func(t *testing.T, p *pass1Fixture) {
				t.Helper()
				p.f.replaceSlot(l1.RunSlotGrant, p.f.grantSlots()[0], []byte("{"))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPass1VerifyingFixture(t, 0)
			tc.mutate(t, p)
			if err := p.scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			if got := lastParkRunState(p.f); got != leaf.RunStateParked {
				t.Fatalf("state = %q, want parked", got)
			}
			if p.runner.calls != 0 || len(p.broker.mergeCalls) != 0 {
				t.Fatalf("runner calls=%d merge calls=%d, want 0 and 0",
					p.runner.calls, len(p.broker.mergeCalls))
			}
			if _, err := schemas.DecodeEscalation(
				mustEscalation(t, p.f, tc.reason), schemas.DefaultLimits(),
			); err != nil {
				t.Fatalf("escalation: %v", err)
			}
			assertRunRecovered(t, p.f.records(daemon.EventRunRecovered), leaf.RunStateParked, tc.reason)
		})
	}
}

func TestRecoveryVerifyingRequiresBoundCandidateTree(t *testing.T) {
	cases := map[string]string{
		"empty tree":      "",
		"mismatched tree": strings.Repeat("9", 40),
	}
	for name, tree := range cases {
		t.Run(name, func(t *testing.T) {
			p := newPass1VerifyingFixture(t, 0)
			setProgress(p.progress, l1.StepProgress{
				Committed: 1, Round: 1, Head: string(p.commit), Tree: tree,
				PendingStep: 2, PendingRound: 1,
			})
			if err := p.scheduler.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			if got := lastParkRunState(p.f); got != leaf.RunStateParked {
				t.Fatalf("state = %q, want parked", got)
			}
			if p.runner.calls != 0 || len(p.broker.mergeCalls) != 0 {
				t.Fatalf("runner calls=%d merge calls=%d, want 0 and 0",
					p.runner.calls, len(p.broker.mergeCalls))
			}
			if _, err := schemas.DecodeEscalation(
				mustEscalation(t, p.f, "validation_failed"), schemas.DefaultLimits(),
			); err != nil {
				t.Fatalf("escalation: %v", err)
			}
			assertRunRecovered(t, p.f.records(daemon.EventRunRecovered), leaf.RunStateParked,
				daemon.RecoveryReasonVerificationFailed)
		})
	}
}
