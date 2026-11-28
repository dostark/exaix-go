package l0

import (
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func planTransition(t *testing.T) PlanTransitionInput {
	t.Helper()
	decision, scope := planDecision()
	return PlanTransitionInput{
		Run: schemas.Run{
			RunID: testRunID, Deliverable: leaf.DeliverableSpecification,
			Repository: schemas.RunRepository{ID: testResource},
		},
		RunContentDigest: testOtherDigest, DecisionContentDigest: testDecisionFileDigest,
		Decision: decision, ExpectedScope: scope, VerifiedApprover: testApprover(),
		Events: eventsFor(testRunID, leaf.RunStatePlanning),
		Policy: testInput(t, allowRule(leaf.ActionKindWrite, "*")),
	}
}

func assertApprovedTransition(
	t *testing.T, input PlanTransitionInput, got PlanTransitionResult, err error, want leaf.RunState,
) {
	t.Helper()
	if err != nil || got.Security != nil || len(got.Events) != 2 {
		t.Fatalf("transition: %+v, %v", got, err)
	}
	spent, run := got.Events[0], got.Events[1]
	if spent.Type != schemas.FactoryEventDecisionConsumed || spent.RecordID != string(input.Decision.DecisionID) ||
		spent.ContentDigest != input.DecisionContentDigest {
		t.Errorf("consumption: %+v", spent)
	}
	if run.Type != schemas.FactoryEventRunStateChanged || run.RecordID != string(input.Run.RunID) ||
		run.ContentDigest != input.RunContentDigest || run.RunState != schemas.Set(want) {
		t.Errorf("state event: %+v", run)
	}
	requireValidFactoryEvent(t, spent)
	requireValidFactoryEvent(t, run)
	folded, foldErr := FoldRunState(input.Run.RunID, append(slices.Clone(input.Events), got.Events...))
	if foldErr != nil || folded != want {
		t.Errorf("replay got %q, %v, want %q", folded, foldErr, want)
	}
}

func assertRefusedTransition(t *testing.T, got PlanTransitionResult, err error) {
	t.Helper()
	if err != nil || len(got.Events) != 0 || got.Security == nil ||
		got.Security.Outcome == schemas.SecurityOutcomeApproved {
		t.Fatalf("wanted a security refusal with zero transition events, got %+v, %v", got, err)
	}
	requireValidSecurityEvent(t, *got.Security)
}

func TestCompleteNonCodeRunConsumesBoundDecision(t *testing.T) {
	for _, source := range []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval} {
		t.Run(string(source), func(t *testing.T) {
			in := planTransition(t)
			if source == leaf.RunStateAwaitingPlanApproval {
				in.Events = append(in.Events, runStateEvent(testRunID, source))
			}
			got, err := CompleteNonCodeRun(in)
			assertApprovedTransition(t, in, got, err, leaf.RunStateCompleted)
			in.Events = append(in.Events, got.Events[0])
			repeated, repeatErr := CompleteNonCodeRun(in)
			assertRefusedTransition(t, repeated, repeatErr)
		})
	}
}

func TestCompleteNonCodeRunRejects(t *testing.T) {
	for name, change := range map[string]func(*PlanTransitionInput){
		"code":    func(in *PlanTransitionInput) { in.Run.Deliverable = leaf.DeliverableCodeChange },
		"empty":   func(in *PlanTransitionInput) { in.Run.Deliverable = "" },
		"unknown": func(in *PlanTransitionInput) { in.Run.Deliverable = "patch" },
		"foreign decision": func(in *PlanTransitionInput) {
			in.Decision.RunID = "run-2"
		},
		"foreign expected scope": func(in *PlanTransitionInput) { in.ExpectedScope.RunID = "run-2" },
		"unauthorized":           func(in *PlanTransitionInput) { in.VerifiedApprover.SubjectID = "user-2" },
		"missing identity":       func(in *PlanTransitionInput) { in.VerifiedApprover = schemas.DecisionApprover{} },
		"other tenant": func(in *PlanTransitionInput) {
			in.VerifiedApprover.TenantID = schemas.Set(leaf.TenantID("tenant-2"))
		},
		"automation": func(in *PlanTransitionInput) {
			in.Decision.Approver.Kind = schemas.ApproverKindPolicy
			in.VerifiedApprover = in.Decision.Approver
		},
		"changed content": func(in *PlanTransitionInput) { in.ExpectedScope.Plan.PlanDigest = testOtherDigest },
		"changed criteria": func(in *PlanTransitionInput) {
			in.ExpectedScope.Plan.CriteriaDigests = []leaf.Digest{testDigest}
		},
		"invalid frozen digest": func(in *PlanTransitionInput) {
			in.ExpectedScope.Plan.PlanDigest = ""
			in.Decision.Scope.Plan.Value.PlanDigest = ""
		},
		"wrong gate": func(in *PlanTransitionInput) { in.Decision, in.ExpectedScope = actionDecision() },
		"rejected":   func(in *PlanTransitionInput) { in.Decision.Outcome = leaf.DecisionOutcomeRejected },
		"queued":     func(in *PlanTransitionInput) { in.Events = nil },
	} {
		t.Run(name, func(t *testing.T) {
			in := planTransition(t)
			change(&in)
			got, err := CompleteNonCodeRun(in)
			assertRefusedTransition(t, got, err)
		})
	}
}

func TestCompleteNonCodeRunRejectsInvalidDecisionID(t *testing.T) {
	for _, id := range []leaf.DecisionID{"", "bad\nid"} {
		in := planTransition(t)
		in.Decision.DecisionID = id
		got, err := CompleteNonCodeRun(in)
		if err == nil || len(got.Events) != 0 || got.Security != nil {
			t.Errorf("decision id %q: got %+v, %v, want a typed error", id, got, err)
		}
	}
}

func TestStartCodeExecutionChecksPlanGate(t *testing.T) {
	for name, change := range map[string]func(*PlanTransitionInput){
		"non-code": func(in *PlanTransitionInput) { in.Run.Deliverable = leaf.DeliverablePlan },
		"planning": func(in *PlanTransitionInput) {
			in.Events = eventsFor(testRunID, leaf.RunStatePlanning)
		},
		"parked": func(in *PlanTransitionInput) {
			in.Events = parkedRun()
		},
		"unknown approver despite opt-in": func(in *PlanTransitionInput) {
			in.Policy.PlanAutoApproveOptIn, in.Policy.CriticReviewPassed = true, true
			in.Decision.Approver.Kind = "agent"
		},
		"unverified person": func(in *PlanTransitionInput) {
			in.VerifiedApprover.SubjectID = "someone-else"
		},
		"policy denial": func(in *PlanTransitionInput) { in.Policy.Authority.ObservedResourceGeneration = 99 },
		"wrong policy resource": func(in *PlanTransitionInput) {
			in.Policy.ResourceID = "another-repo"
		},
		"policy cannot borrow the approver": func(in *PlanTransitionInput) {
			in.Decision.Approver.Kind = schemas.ApproverKindPolicy
			in.Policy.Approver = schemas.Set(testApprover())
		},
		"unapproved": func(in *PlanTransitionInput) { in.Decision.Outcome = leaf.DecisionOutcomeRejected },
		"another plan": func(in *PlanTransitionInput) {
			in.ExpectedScope.Plan.PlanDigest = testOtherDigest
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := codeTransition(t)
			change(&in)
			got, err := StartCodeExecution(in)
			assertRefusedTransition(t, got, err)
		})
	}

	in := codeTransition(t)
	got, err := StartCodeExecution(in)
	assertApprovedTransition(t, in, got, err, leaf.RunStateExecuting)
}

func TestStartCodeExecutionHonorsPolicyAutoApproval(t *testing.T) {
	in := codeTransition(t)
	in.Decision.Approver = policyApprover().Value
	in.Policy.PlanAutoApproveOptIn = true
	refused, err := StartCodeExecution(in)
	assertRefusedTransition(t, refused, err)

	in.Policy.CriticReviewPassed = true
	got, err := StartCodeExecution(in)
	assertApprovedTransition(t, in, got, err, leaf.RunStateExecuting)
}

func codeTransition(t *testing.T) PlanTransitionInput {
	t.Helper()
	in := planTransition(t)
	in.Run.Deliverable = leaf.DeliverableCodeChange
	in.Events = append(in.Events, runStateEvent(testRunID, leaf.RunStateAwaitingPlanApproval))
	return in
}

func TestPlanTransitionProducersRequireTheirHoldoutScopes(t *testing.T) {
	holdouts := []leaf.Digest{testOtherDigest, testDigest}
	in := codeTransition(t)
	in.ExpectedScope.Plan.HoldoutDigests = holdouts
	refused, err := StartCodeExecution(in)
	assertRefusedTransition(t, refused, err)

	scope := in.Decision.Scope.Plan.Value
	scope.HoldoutDigests = []leaf.Digest{testDigest, testOtherDigest}
	in.Decision.Scope.Plan = schemas.Set(scope)
	allowed, err := StartCodeExecution(in)
	assertApprovedTransition(t, in, allowed, err, leaf.RunStateExecuting)

	in = planTransition(t)
	in.Decision.Scope.Plan = schemas.Set(scope)
	refused, err = CompleteNonCodeRun(in)
	assertRefusedTransition(t, refused, err)

	in.ExpectedScope.Plan.HoldoutDigests = holdouts
	refused, err = CompleteNonCodeRun(in)
	assertRefusedTransition(t, refused, err)

	in.ExpectedScope.Plan.HoldoutDigests = []leaf.Digest{}
	scope.HoldoutDigests = []leaf.Digest{}
	in.Decision.Scope.Plan = schemas.Set(scope)
	allowed, err = CompleteNonCodeRun(in)
	assertApprovedTransition(t, in, allowed, err, leaf.RunStateCompleted)
}
