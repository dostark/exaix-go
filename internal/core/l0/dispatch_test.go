package l0

import (
	"math"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const testChildRunID leaf.RunID = "run-child"

func testRun(parent schemas.Field[leaf.RunID]) schemas.Run {
	return schemas.Run{
		RunID: testChildRunID, ParentRunID: parent, Deliverable: leaf.DeliverableCodeChange,
		Repository: schemas.RunRepository{ID: testResource},
	}
}

func openBudget() DispatchBudget {
	return DispatchBudget{EstimatedNextCallUSD: 1, RunningSlots: 0, MaxSlots: 2}
}

func dispatchRequest(t *testing.T) DispatchRequest {
	t.Helper()
	return DispatchRequest{
		Run: testRun(schemas.Absent[leaf.RunID]()), Policy: testInput(t, allowRule(leaf.ActionKindWrite, "*")),
		Budget: openBudget(), Purpose: DispatchPurposeOtherWork,
	}
}

func requireDispatch(t *testing.T, name string, got DispatchDecision, want DispatchStatus) {
	t.Helper()
	if got.Status != want {
		t.Fatalf("%s: got %q (%s), want %q", name, got.Status, got.Security.Cause, want)
	}
	requireValidSecurityEvent(t, got.Security)
}

func TestDispatchAllowsWithinPolicyAndBudget(t *testing.T) {
	request := dispatchRequest(t)
	got := EvaluateDispatch(request)
	requireDispatch(t, "free slot", got, DispatchAllowed)
	if got.Security.Outcome != schemas.SecurityOutcomeApproved || got.BlockedScope != "" {
		t.Fatalf("got %+v", got)
	}
	request.Budget.RunningSlots = 2
	requireDispatch(t, "no free slot", EvaluateDispatch(request), DispatchQueued)
	request.Budget = DispatchBudget{EstimatedNextCallUSD: 1, MaxSlots: 0}
	requireDispatch(t, "no slots at all", EvaluateDispatch(request), DispatchQueued)
	capped := dispatchRequest(t)
	capped.Budget.RunCapUSD = new(10.0)
	capped.Budget.RunSpendUSD = 9
	requireDispatch(t, "spend plus estimate at the cap", EvaluateDispatch(capped), DispatchAllowed)
}

func TestDispatchBlockedByPolicyOrBudget(t *testing.T) {
	denied := dispatchRequest(t)
	denied.Policy.Authority.ObservedResourceGeneration = 99
	requireDispatch(t, "stale authority", EvaluateDispatch(denied), DispatchBlockedPolicy)
	if got := EvaluateDispatch(denied); got.Security.Outcome != schemas.SecurityOutcomeDenied {
		t.Errorf("a policy denial: got %+v", got.Security)
	}
	asked := dispatchRequest(t)
	asked.Policy.Policy = testPolicy()
	got := EvaluateDispatch(asked)
	requireDispatch(t, "policy asks", got, DispatchBlockedPolicy)
	if got.Security.Outcome != schemas.SecurityOutcomeApprovalRequired {
		t.Errorf("a policy ask: got %+v", got.Security)
	}

	for scope, set := range map[string]func(*DispatchBudget){
		"run":   func(b *DispatchBudget) { b.RunCapUSD, b.RunSpendUSD = new(10.0), 9.5 },
		"repo":  func(b *DispatchBudget) { b.RepoCapUSD, b.RepoSpendUSD = new(10.0), 10 },
		"daily": func(b *DispatchBudget) { b.DailyCapUSD, b.DailySpendUSD = new(5.0), 4.5 },
	} {
		request := dispatchRequest(t)
		set(&request.Budget)
		got := EvaluateDispatch(request)
		requireDispatch(t, scope+" budget", got, DispatchBlockedBudget)
		if got.BlockedScope != scope {
			t.Errorf("the blocked scope: got %q, want %q", got.BlockedScope, scope)
		}
	}
	unpriced := dispatchRequest(t)
	unpriced.Budget.DailyCapUSD = new(5.0)
	unpriced.Budget.EstimatedNextCallUSD = math.NaN()
	requireDispatch(t, "an unpriced call under a cap", EvaluateDispatch(unpriced), DispatchBlockedBudget)
	uncapped := dispatchRequest(t)
	uncapped.Budget.EstimatedNextCallUSD = math.NaN()
	requireDispatch(t, "an unpriced call without caps", EvaluateDispatch(uncapped), DispatchAllowed)

	policyFirst := dispatchRequest(t)
	policyFirst.Policy.Authority.ObservedResourceGeneration = 99
	policyFirst.Budget.RunCapUSD, policyFirst.Budget.RunSpendUSD = new(1.0), 5
	requireDispatch(t, "policy before budget", EvaluateDispatch(policyFirst), DispatchBlockedPolicy)
}

func TestDispatchF9RejectsSiblingOrParentGrantForChildRun(t *testing.T) {
	parent := schemas.Set(testRunID)
	decision, _ := actionDecision()
	decision.RunID = testChildRunID
	grant, _ := testGrant()
	grant.ResourceID = testResource
	own := func() DispatchRequest {
		request := dispatchRequest(t)
		request.Run = testRun(parent)
		request.ChildClass = ChildDispatchRepositoryChild
		request.Decision = &decision
		request.Grant = &GrantClaim{Grant: grant, RunID: testChildRunID}
		return request
	}
	requireDispatch(t, "a child with its own decision and grant", EvaluateDispatch(own()), DispatchAllowed)

	cases := map[string]func(*DispatchRequest){
		"a decision of the parent run": func(r *DispatchRequest) {
			other := decision
			other.RunID = testRunID
			r.Decision = &other
		},
		"a decision of a sibling run": func(r *DispatchRequest) {
			other := decision
			other.RunID = "run-sibling"
			r.Decision = &other
		},
		"a grant of the parent run": func(r *DispatchRequest) {
			r.Grant = &GrantClaim{Grant: grant, RunID: testRunID}
		},
		"a grant of a sibling run": func(r *DispatchRequest) {
			r.Grant = &GrantClaim{Grant: grant, RunID: "run-sibling"}
		},
		"a grant for another repository": func(r *DispatchRequest) {
			other := grant
			other.ResourceID = "repo/other"
			r.Grant = &GrantClaim{Grant: other, RunID: testChildRunID}
		},
		"an integration decision for another repository": func(r *DispatchRequest) {
			scope := schemas.IntegrationScope{
				RepositoryID: "repo/other", TargetRef: "r", BaseRevision: "b", CandidateTree: "t",
			}
			other := decision
			other.Gate = leaf.DecisionGateIntegration
			other.Scope = schemas.DecisionScope{Integration: schemas.Set(scope)}
			r.Decision = &other
		},
	}
	for name, change := range cases {
		request := own()
		change(&request)
		got := EvaluateDispatch(request)
		requireDispatch(t, name, got, DispatchBlockedGrant)
		if got.Security.Outcome != schemas.SecurityOutcomeDenied {
			t.Errorf("%s: got %+v", name, got.Security)
		}
	}
	root := dispatchRequest(t)
	root.Decision = &decision
	root.Grant = &GrantClaim{Grant: grant, RunID: "run-other"}
	requireDispatch(t, "a run without a parent is not checked by F9", EvaluateDispatch(root), DispatchAllowed)
}

func TestDispatchRejectsNegativeOrNaNBudgetAndEmptyChildIDs(t *testing.T) {
	budgetCases := map[string]func(*DispatchBudget){
		"negative estimate": func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD, b.EstimatedNextCallUSD = new(1.0), 2.0, -1.5
		},
		"NaN spend": func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD = new(1.0), math.NaN()
		},
		"negative spend": func(b *DispatchBudget) {
			b.RepoCapUSD, b.RepoSpendUSD = new(1.0), -0.5
		},
		"NaN cap": func(b *DispatchBudget) {
			b.DailyCapUSD = new(math.NaN())
		},
		"negative cap": func(b *DispatchBudget) {
			b.DailyCapUSD = new(-1.0)
		},
		"infinite cap": func(b *DispatchBudget) {
			b.DailyCapUSD = new(math.Inf(1))
		},
	}
	for name, change := range budgetCases {
		request := dispatchRequest(t)
		change(&request.Budget)
		requireDispatch(t, name, EvaluateDispatch(request), DispatchBlockedBudget)
	}

	parent := schemas.Set(testRunID)
	emptyChild := dispatchRequest(t)
	emptyChild.Run = testRun(parent)
	emptyChild.ChildClass = ChildDispatchRepositoryChild
	emptyChild.Run.RunID = ""
	emptyChild.Decision = &schemas.Decision{}
	requireDispatch(t, "empty child run id", EvaluateDispatch(emptyChild), DispatchBlockedGrant)

	emptyRepo := dispatchRequest(t)
	emptyRepo.Run = testRun(parent)
	emptyRepo.ChildClass = ChildDispatchRepositoryChild
	emptyRepo.Run.Repository.ID = ""
	emptyRepo.Grant = &GrantClaim{RunID: testChildRunID}
	requireDispatch(t, "empty child repo id", EvaluateDispatch(emptyRepo), DispatchBlockedGrant)
}

func TestDispatchDeniesImplementerForNonCodeDeliverable(t *testing.T) {
	request := dispatchRequest(t)
	request.Run.Deliverable = leaf.DeliverableBrief
	request.Purpose = DispatchPurposeImplementer
	requireDispatch(t, "non-code implementer", EvaluateDispatch(request), DispatchBlockedPolicy)
	request.Purpose = DispatchPurposeOtherWork
	requireDispatch(t, "non-code review", EvaluateDispatch(request), DispatchAllowed)

	request.Run.Deliverable = leaf.DeliverableCodeChange
	request.Purpose = DispatchPurposeImplementer
	requireDispatch(t, "code implementer", EvaluateDispatch(request), DispatchAllowed)
	for _, purpose := range []DispatchPurpose{"", "unregistered"} {
		request.Purpose = purpose
		requireDispatch(t, "unclassified dispatch", EvaluateDispatch(request), DispatchBlockedPolicy)
	}
	request.Purpose = DispatchPurposeOtherWork
	for _, kind := range []leaf.DeliverableKind{"", "unknown"} {
		request.Run.Deliverable = kind
		requireDispatch(t, "invalid deliverable", EvaluateDispatch(request), DispatchBlockedPolicy)
	}
}

func childStepDispatch() *ChildStepDispatch {
	binding := schemas.ChildDecisionBinding{
		ParentRunID: testRunID, ParentPlanDigest: testDigest, ChildRequestID: "req-child",
		ChildSpecDigest: testEscalationDigest, WorkingBranchRef: "factory/run-1",
		AllowedPaths: []string{"src/a"}, PolicyRevision: testOtherDigest,
	}
	return &ChildStepDispatch{
		Binding: binding,
		Facts: ChildStepFacts{
			ParentRunID: binding.ParentRunID, ParentPlanDigest: binding.ParentPlanDigest,
			ChildRequestID: binding.ChildRequestID, ChildSpecDigest: binding.ChildSpecDigest,
			WorkingBranchRef: binding.WorkingBranchRef, PolicyRevision: binding.PolicyRevision,
			Operation: leaf.ActionKindWrite, RequestedPaths: []string{"src/a/b.go"},
		},
	}
}

func childStepRequest(t *testing.T) DispatchRequest {
	t.Helper()
	request := dispatchRequest(t)
	request.Run = testRun(schemas.Set(testRunID))
	request.Run.RequestID = "req-child"
	request.Run.WorkingBranch = "factory/run-1"
	request.ChildClass = ChildDispatchPlanStep
	request.ChildStep = childStepDispatch()
	return request
}

func TestChildRunRequiresBrokerBinding(t *testing.T) {
	requireDispatch(t, "a verified plan-step binding", EvaluateDispatch(childStepRequest(t)), DispatchAllowed)

	actionDecisionValue, _ := actionDecision()
	grantValue, _ := testGrant()
	for name, change := range map[string]func(*DispatchRequest){
		"no classification": func(r *DispatchRequest) { r.ChildClass = "" },
		"unknown classification": func(r *DispatchRequest) {
			r.ChildClass = "future"
		},
		"no binding": func(r *DispatchRequest) { r.ChildStep = nil },
		"wrong parent run": func(r *DispatchRequest) {
			r.ChildStep.Facts.ParentRunID = "run-other"
		},
		"wrong parent plan": func(r *DispatchRequest) {
			r.ChildStep.Facts.ParentPlanDigest = testOtherDigest
		},
		"wrong request": func(r *DispatchRequest) {
			r.ChildStep.Facts.ChildRequestID = "req-other"
		},
		"wrong specification": func(r *DispatchRequest) {
			r.ChildStep.Facts.ChildSpecDigest = testDigest
		},
		"wrong branch": func(r *DispatchRequest) {
			r.ChildStep.Facts.WorkingBranchRef = "factory/run-other"
		},
		"wrong policy revision": func(r *DispatchRequest) {
			r.ChildStep.Facts.PolicyRevision = testDigest
		},
		"wrong run request": func(r *DispatchRequest) { r.Run.RequestID = "req-other" },
		"wrong run branch":  func(r *DispatchRequest) { r.Run.WorkingBranch = "factory/run-other" },
		"repository class with plan binding": func(r *DispatchRequest) {
			r.ChildClass = ChildDispatchRepositoryChild
			r.ChildStep = childStepDispatch()
			r.Decision = nil
			r.Grant = nil
		},
		"changed operation": func(r *DispatchRequest) {
			r.ChildStep.Facts.Operation = leaf.ActionKindIntegrate
		},
		"denied path": func(r *DispatchRequest) {
			r.ChildStep.Facts.RequestedPaths = []string{"src/b"}
		},
		"path sibling": func(r *DispatchRequest) {
			r.ChildStep.Facts.RequestedPaths = []string{"src/ab"}
		},
		"escaped path": func(r *DispatchRequest) {
			r.ChildStep.Facts.RequestedPaths = []string{"src/a/../b"}
		},
		"privileged facts":  func(r *DispatchRequest) { r.ChildStep.Facts.Privileged = true },
		"separate decision": func(r *DispatchRequest) { r.Decision = &actionDecisionValue },
		"separate grant": func(r *DispatchRequest) {
			r.Grant = &GrantClaim{Grant: grantValue, RunID: testChildRunID}
		},
		"invalid binding": func(r *DispatchRequest) {
			r.ChildStep.Binding.AllowedPaths = []string{"src/b", "src/a"}
		},
	} {
		request := childStepRequest(t)
		change(&request)
		got := EvaluateDispatch(request)
		requireDispatch(t, name, got, DispatchBlockedGrant)
		if got.Security.Outcome != schemas.SecurityOutcomeDenied {
			t.Errorf("%s: got %+v", name, got.Security)
		}
	}
}

func TestDispatchRejectsRootChildClass(t *testing.T) {
	withClass := dispatchRequest(t)
	withClass.ChildClass = ChildDispatchPlanStep
	withClass.ChildStep = childStepDispatch()
	got := EvaluateDispatch(withClass)
	requireDispatch(t, "root with a child class", got, DispatchBlockedGrant)
	if got.Security.Outcome != schemas.SecurityOutcomeDenied {
		t.Errorf("root child class: got %+v", got.Security)
	}
	withStep := dispatchRequest(t)
	withStep.ChildStep = childStepDispatch()
	requireDispatch(t, "root with a child step", EvaluateDispatch(withStep), DispatchBlockedGrant)
}
