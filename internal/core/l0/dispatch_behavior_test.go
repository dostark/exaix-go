package l0

import (
	"math"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func dispatchInvalidUTF8Text() string {
	return string([]byte{0xff, 0xfe})
}

func TestDispatchRefusesInvalidUTF8(t *testing.T) {
	invalid := dispatchInvalidUTF8Text()
	cases := []struct {
		name   string
		change func(*DispatchRequest)
		cause  string
	}{
		{"run id", func(r *DispatchRequest) { r.Run.RunID = leaf.RunID(invalid) }, causeDispatchInvalidUTF8},
		{"repository id", func(r *DispatchRequest) {
			r.Run.Repository.ID = leaf.ResourceID(invalid)
		}, causeDispatchInvalidUTF8},
		{"decision run id", func(r *DispatchRequest) {
			r.Decision = &schemas.Decision{RunID: leaf.RunID(invalid)}
		}, causeDispatchInvalidUTF8},
		{"decision integration repository id", func(r *DispatchRequest) {
			r.Decision = &schemas.Decision{
				RunID: testChildRunID,
				Scope: schemas.DecisionScope{Integration: schemas.Set(schemas.IntegrationScope{
					RepositoryID: leaf.ResourceID(invalid),
				})},
			}
		}, causeDispatchInvalidUTF8},
		{"grant run id", func(r *DispatchRequest) {
			r.Grant = &GrantClaim{RunID: leaf.RunID(invalid)}
		}, causeDispatchInvalidUTF8},
		{"grant resource id", func(r *DispatchRequest) {
			r.Grant = &GrantClaim{Grant: schemas.ApprovalGrant{ResourceID: leaf.ResourceID(invalid)}}
		}, causeDispatchInvalidUTF8},
		{"policy requester", func(r *DispatchRequest) {
			r.Policy.RunRequester = leaf.SubjectID(invalid)
		}, causePolicyInvalidUTF8},
	}
	for _, tc := range cases {
		request := dispatchRequest(t)
		request.Decision = &schemas.Decision{}
		request.Grant = &GrantClaim{}
		tc.change(&request)
		got := EvaluateDispatch(request)
		if got.Status != DispatchBlockedPolicy {
			t.Fatalf("%s: status = %q, want blocked_policy", tc.name, got.Status)
		}
		if got.Security.Outcome != schemas.SecurityOutcomeDenied || got.Security.Cause != tc.cause {
			t.Fatalf("%s: security = %+v, want denied cause %q", tc.name, got.Security, tc.cause)
		}
		if got.BlockedScope != "" || got.Security.Version != 1 {
			t.Fatalf("%s: decision = %+v", tc.name, got)
		}
		if got.Security.DecisionRef != testDecisionRef || got.Security.PolicyRevision != string(testOtherDigest) {
			t.Fatalf("%s: event lost references: %+v", tc.name, got.Security)
		}
		requireValidSecurityEvent(t, got.Security)
	}
}

func TestDispatchBudgetScopeRefusals(t *testing.T) {
	cases := []struct {
		name      string
		wantScope string
		change    func(*DispatchBudget)
	}{
		{"run over cap", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD, b.EstimatedNextCallUSD = new(10.0), 9.5, 1
		}},
		{"repo over cap", BudgetScopeRepo, func(b *DispatchBudget) {
			b.RepoCapUSD, b.RepoSpendUSD, b.EstimatedNextCallUSD = new(10.0), 10, 1
		}},
		{"daily over cap", BudgetScopeDaily, func(b *DispatchBudget) {
			b.DailyCapUSD, b.DailySpendUSD, b.EstimatedNextCallUSD = new(5.0), 4.5, 1
		}},
		{"fractional at cap allowed", "", func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD, b.EstimatedNextCallUSD = new(10.0), 8.5, 1.5
		}},
		{"fractional over cap", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD, b.EstimatedNextCallUSD = new(10.0), 8.6, 1.5
		}},
		{"float rounding over cap", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD, b.EstimatedNextCallUSD = new(0.3), 0.1, 0.2
		}},
		{"finite sum overflows cap", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD = new(math.MaxFloat64)
			b.RunSpendUSD, b.EstimatedNextCallUSD = math.MaxFloat64, math.MaxFloat64
		}},
		{"nil cap with invalid amounts allowed", "", func(b *DispatchBudget) {
			b.RunSpendUSD, b.EstimatedNextCallUSD = math.NaN(), math.Inf(1)
		}},
		{"negative estimate with cap", BudgetScopeDaily, func(b *DispatchBudget) {
			b.DailyCapUSD, b.EstimatedNextCallUSD = new(5.0), -1.5
		}},
		{"+Inf estimate under run cap", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD, b.EstimatedNextCallUSD = new(10.0), math.Inf(1)
		}},
		{"-Inf estimate under run cap", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD, b.EstimatedNextCallUSD = new(10.0), math.Inf(-1)
		}},
		{"NaN estimate under run cap", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD, b.EstimatedNextCallUSD = new(10.0), math.NaN()
		}},
		{"+Inf estimate under repo cap", BudgetScopeRepo, func(b *DispatchBudget) {
			b.RepoCapUSD, b.EstimatedNextCallUSD = new(10.0), math.Inf(1)
		}},
		{"-Inf estimate under repo cap", BudgetScopeRepo, func(b *DispatchBudget) {
			b.RepoCapUSD, b.EstimatedNextCallUSD = new(10.0), math.Inf(-1)
		}},
		{"NaN estimate under repo cap", BudgetScopeRepo, func(b *DispatchBudget) {
			b.RepoCapUSD, b.EstimatedNextCallUSD = new(10.0), math.NaN()
		}},
		{"+Inf estimate under daily cap", BudgetScopeDaily, func(b *DispatchBudget) {
			b.DailyCapUSD, b.EstimatedNextCallUSD = new(5.0), math.Inf(1)
		}},
		{"-Inf estimate under daily cap", BudgetScopeDaily, func(b *DispatchBudget) {
			b.DailyCapUSD, b.EstimatedNextCallUSD = new(5.0), math.Inf(-1)
		}},
		{"NaN estimate under daily cap", BudgetScopeDaily, func(b *DispatchBudget) {
			b.DailyCapUSD, b.EstimatedNextCallUSD = new(5.0), math.NaN()
		}},
		{"NaN spend", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD = new(1.0), math.NaN()
		}},
		{"infinite spend", BudgetScopeRepo, func(b *DispatchBudget) {
			b.RepoCapUSD, b.RepoSpendUSD = new(1.0), math.Inf(1)
		}},
		{"negative spend", BudgetScopeRepo, func(b *DispatchBudget) {
			b.RepoCapUSD, b.RepoSpendUSD = new(1.0), -0.5
		}},
		{"NaN cap", BudgetScopeDaily, func(b *DispatchBudget) { b.DailyCapUSD = new(math.NaN()) }},
		{"negative cap", BudgetScopeRepo, func(b *DispatchBudget) { b.RepoCapUSD = new(-1.0) }},
		{"infinite cap", BudgetScopeRun, func(b *DispatchBudget) { b.RunCapUSD = new(math.Inf(1)) }},
		{"run wins over repo and daily", BudgetScopeRun, func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD = new(1.0), 2
			b.RepoCapUSD, b.RepoSpendUSD = new(1.0), 2
			b.DailyCapUSD, b.DailySpendUSD = new(1.0), 2
		}},
		{"repo wins over daily with uncapped run", BudgetScopeRepo, func(b *DispatchBudget) {
			b.RepoCapUSD, b.RepoSpendUSD = new(1.0), 1
			b.DailyCapUSD, b.DailySpendUSD = new(1.0), 2
		}},
		{"daily blocks with uncapped run and repo", BudgetScopeDaily, func(b *DispatchBudget) {
			b.RunCapUSD, b.RunSpendUSD = nil, 2
			b.RepoCapUSD, b.RepoSpendUSD = nil, 2
			b.DailyCapUSD, b.DailySpendUSD = new(1.0), 1
		}},
	}
	for _, tc := range cases {
		request := dispatchRequest(t)
		tc.change(&request.Budget)
		got := EvaluateDispatch(request)
		if tc.wantScope == "" {
			requireDispatch(t, tc.name, got, DispatchAllowed)
			if got.BlockedScope != "" || got.Security.Outcome != schemas.SecurityOutcomeApproved {
				t.Fatalf("%s: decision = %+v", tc.name, got)
			}
			continue
		}
		requireDispatch(t, tc.name, got, DispatchBlockedBudget)
		if got.BlockedScope != tc.wantScope {
			t.Fatalf("%s: scope = %q, want %q", tc.name, got.BlockedScope, tc.wantScope)
		}
		wantCause := "dispatch would exceed the " + tc.wantScope + " budget"
		if got.Security.Outcome != schemas.SecurityOutcomeApprovalRequired || got.Security.Cause != wantCause {
			t.Fatalf("%s: security = %+v, want approval_required cause %q", tc.name, got.Security, wantCause)
		}
	}
}

func dispatchChildBindingBase(t *testing.T) DispatchRequest {
	t.Helper()
	parent := schemas.Set(testRunID)
	decision, _ := actionDecision()
	decision.RunID = testChildRunID
	grant, _ := testGrant()
	grant.ResourceID = testResource
	request := dispatchRequest(t)
	request.Run = testRun(parent)
	request.ChildClass = ChildDispatchRepositoryChild
	request.Decision = &decision
	request.Grant = &GrantClaim{Grant: grant, RunID: testChildRunID}
	return request
}

func TestDispatchChildBindingRefusals(t *testing.T) {
	integrationDecision := func(request *DispatchRequest, repository string) {
		scope := schemas.IntegrationScope{
			RepositoryID: leaf.ResourceID(repository), TargetRef: "r", BaseRevision: "b", CandidateTree: "t",
		}
		decision := *request.Decision
		decision.Scope = schemas.DecisionScope{Integration: schemas.Set(scope)}
		request.Decision = &decision
	}
	cases := []struct {
		name      string
		base      func(*testing.T) DispatchRequest
		change    func(*DispatchRequest)
		want      DispatchStatus
		wantCause string
	}{
		{"repository child allows own approvals", dispatchChildBindingBase, nil, DispatchAllowed, ""},
		{"repository child nil decision with grant", dispatchChildBindingBase, func(r *DispatchRequest) {
			r.Decision = nil
		}, DispatchAllowed, ""},
		{"repository child empty decision with grant", dispatchChildBindingBase, func(r *DispatchRequest) {
			r.Decision = &schemas.Decision{}
		}, DispatchBlockedGrant, "decision binds another run"},
		{"repository child nil grant with decision", dispatchChildBindingBase, func(r *DispatchRequest) {
			r.Grant = nil
		}, DispatchAllowed, ""},
		{"repository child empty grant with decision", dispatchChildBindingBase, func(r *DispatchRequest) {
			r.Grant = &GrantClaim{}
		}, DispatchBlockedGrant, "grant was issued to another run"},
		{"repository class with child step", dispatchChildBindingBase, func(r *DispatchRequest) {
			r.ChildStep = childStepDispatch()
		}, DispatchBlockedGrant, "child dispatch has an inconsistent classification"},
		{"decision another run", dispatchChildBindingBase, func(r *DispatchRequest) {
			decision := *r.Decision
			decision.RunID = testRunID
			r.Decision = &decision
		}, DispatchBlockedGrant, "decision binds another run"},
		{"decision integration another repository", dispatchChildBindingBase, func(r *DispatchRequest) {
			integrationDecision(r, "repo/other")
		}, DispatchBlockedGrant, "decision binds another repository"},
		{"decision integration matching repository", dispatchChildBindingBase, func(r *DispatchRequest) {
			integrationDecision(r, string(testResource))
		}, DispatchAllowed, ""},
		{"grant another run", dispatchChildBindingBase, func(r *DispatchRequest) {
			grant := *r.Grant
			grant.RunID = testRunID
			r.Grant = &grant
		}, DispatchBlockedGrant, "grant was issued to another run"},
		{"grant another repository", dispatchChildBindingBase, func(r *DispatchRequest) {
			value := r.Grant.Grant
			value.ResourceID = "repo/other"
			r.Grant = &GrantClaim{Grant: value, RunID: r.Grant.RunID}
		}, DispatchBlockedGrant, "grant binds another repository"},
		{"empty child run id", dispatchChildBindingBase, func(r *DispatchRequest) {
			r.Run.RunID = ""
		}, DispatchBlockedGrant, "child run id or repository id is empty"},
		{"empty child repository id", dispatchChildBindingBase, func(r *DispatchRequest) {
			r.Run.Repository.ID = ""
		}, DispatchBlockedGrant, "child run id or repository id is empty"},
		{"unknown child class", dispatchChildBindingBase, func(r *DispatchRequest) {
			r.ChildClass = "future"
		}, DispatchBlockedGrant, "child dispatch has no classification"},
		{"root child class only", dispatchRequest, func(r *DispatchRequest) {
			r.ChildClass = ChildDispatchPlanStep
		}, DispatchBlockedGrant, "root run carries a child classification"},
		{"root child step only", dispatchRequest, func(r *DispatchRequest) {
			r.ChildStep = childStepDispatch()
		}, DispatchBlockedGrant, "root run carries a child classification"},
		{"plan-step allows own binding", childStepRequest, nil, DispatchAllowed, ""},
		{"plan-step empty identifiers preserve allowance", childStepRequest, func(r *DispatchRequest) {
			r.Run.RunID = ""
			r.Run.Repository.ID = ""
		}, DispatchAllowed, ""},
		{"plan-step without binding", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep = nil
		}, DispatchBlockedGrant, "plan-step child has no broker binding"},
		{"plan-step invalid binding", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Binding.AllowedPaths = []string{"src/b", "src/a"}
		}, DispatchBlockedGrant, "child binding is invalid"},
		{"plan-step run parent run mismatch", childStepRequest, func(r *DispatchRequest) {
			r.Run.ParentRunID = schemas.Set(leaf.RunID("run-other"))
		}, DispatchBlockedGrant, "child binding binds another parent run"},
		{"plan-step rejects separate decision", childStepRequest, func(r *DispatchRequest) {
			decision, _ := actionDecision()
			r.Decision = &decision
		}, DispatchBlockedGrant, "a plan-step child accepts no separate approval"},
		{"plan-step rejects separate grant", childStepRequest, func(r *DispatchRequest) {
			grant, _ := testGrant()
			r.Grant = &GrantClaim{Grant: grant, RunID: testChildRunID}
		}, DispatchBlockedGrant, "a plan-step child accepts no separate approval"},
		{"plan-step rejects privileged facts", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Facts.Privileged = true
		}, DispatchBlockedGrant, "a plan-step binding grants no privileged authority"},
		{"plan-step wrong parent run", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Facts.ParentRunID = "run-other"
		}, DispatchBlockedGrant, "child binding binds another parent run"},
		{"plan-step wrong parent plan", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Facts.ParentPlanDigest = testOtherDigest
		}, DispatchBlockedGrant, "child binding binds another parent plan"},
		{"plan-step wrong request", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Facts.ChildRequestID = "req-other"
		}, DispatchBlockedGrant, "child binding binds another request or specification"},
		{"plan-step wrong branch", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Facts.WorkingBranchRef = "factory/run-other"
		}, DispatchBlockedGrant, "child binding binds another working branch"},
		{"plan-step wrong policy revision", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Facts.PolicyRevision = testDigest
		}, DispatchBlockedGrant, "child binding binds a stale policy revision"},
		{"plan-step wrong operation", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Facts.Operation = leaf.ActionKindIntegrate
		}, DispatchBlockedGrant, "child binding binds another operation"},
		{"plan-step denied path", childStepRequest, func(r *DispatchRequest) {
			r.ChildStep.Facts.RequestedPaths = []string{"src/b"}
		}, DispatchBlockedGrant, "child binding denies a requested write path"},
	}
	for _, tc := range cases {
		request := tc.base(t)
		if tc.change != nil {
			tc.change(&request)
		}
		got := EvaluateDispatch(request)
		requireDispatch(t, tc.name, got, tc.want)
		if tc.wantCause != "" && got.Security.Cause != tc.wantCause {
			t.Fatalf("%s: cause = %q, want %q", tc.name, got.Security.Cause, tc.wantCause)
		}
		if tc.want == DispatchAllowed && got.Security.Outcome != schemas.SecurityOutcomeApproved {
			t.Fatalf("%s: outcome = %q, want approved", tc.name, got.Security.Outcome)
		}
	}
}

func TestDispatchWorkDenialAndRootChildClass(t *testing.T) {
	cases := []struct {
		name      string
		change    func(*DispatchRequest)
		want      DispatchStatus
		wantCause string
	}{
		{"implementer on non-code", func(r *DispatchRequest) {
			r.Run.Deliverable = leaf.DeliverableBrief
			r.Purpose = DispatchPurposeImplementer
		}, DispatchBlockedPolicy, "only code-change deliverables permit implementer work"},
		{"other work on non-code", func(r *DispatchRequest) {
			r.Run.Deliverable = leaf.DeliverableBrief
			r.Purpose = DispatchPurposeOtherWork
		}, DispatchAllowed, ""},
		{"implementer on code change", func(r *DispatchRequest) {
			r.Purpose = DispatchPurposeImplementer
		}, DispatchAllowed, ""},
		{"invalid purpose on code change empty", func(r *DispatchRequest) {
			r.Purpose = ""
		}, DispatchBlockedPolicy, "dispatch work purpose is invalid"},
		{"invalid purpose on code change unknown", func(r *DispatchRequest) {
			r.Purpose = "unregistered"
		}, DispatchBlockedPolicy, "dispatch work purpose is invalid"},
		{"empty deliverable", func(r *DispatchRequest) {
			r.Run.Deliverable = ""
			r.Purpose = DispatchPurposeOtherWork
		}, DispatchBlockedPolicy, "run deliverable kind is invalid"},
		{"unknown deliverable", func(r *DispatchRequest) {
			r.Run.Deliverable = "unknown"
			r.Purpose = DispatchPurposeOtherWork
		}, DispatchBlockedPolicy, "run deliverable kind is invalid"},
		{"root child class only", func(r *DispatchRequest) {
			r.ChildClass = ChildDispatchPlanStep
		}, DispatchBlockedGrant, "root run carries a child classification"},
		{"root child step only", func(r *DispatchRequest) {
			r.ChildStep = childStepDispatch()
		}, DispatchBlockedGrant, "root run carries a child classification"},
	}
	for _, tc := range cases {
		request := dispatchRequest(t)
		tc.change(&request)
		got := EvaluateDispatch(request)
		requireDispatch(t, tc.name, got, tc.want)
		if tc.wantCause != "" && got.Security.Cause != tc.wantCause {
			t.Fatalf("%s: cause = %q, want %q", tc.name, got.Security.Cause, tc.wantCause)
		}
	}
}

func TestDispatchPolicyPrecedenceOverLaterChecks(t *testing.T) {
	policyCases := []struct {
		name  string
		want  EvalOutcome
		apply func(*DispatchRequest)
	}{
		{"denied", EvalOutcomeDenied, func(r *DispatchRequest) {
			r.Policy.Authority.ObservedResourceGeneration = 99
		}},
		{"approval required", EvalOutcomeApprovalRequired, func(r *DispatchRequest) {
			r.Policy.Policy = testPolicy()
		}},
	}
	laterChecks := []struct {
		name  string
		base  func(*testing.T) DispatchRequest
		apply func(*DispatchRequest)
	}{
		{"implementer on non-code", dispatchRequest, func(r *DispatchRequest) {
			r.Run.Deliverable = leaf.DeliverableBrief
			r.Purpose = DispatchPurposeImplementer
		}},
		{"invalid purpose on code change", dispatchRequest, func(r *DispatchRequest) {
			r.Purpose = ""
		}},
		{"root child class", dispatchRequest, func(r *DispatchRequest) {
			r.ChildClass = ChildDispatchPlanStep
		}},
		{"child decision another run", dispatchChildBindingBase, func(r *DispatchRequest) {
			decision := *r.Decision
			decision.RunID = testRunID
			r.Decision = &decision
		}},
		{"child grant another run", dispatchChildBindingBase, func(r *DispatchRequest) {
			grant := *r.Grant
			grant.RunID = testRunID
			r.Grant = &grant
		}},
		{"full queue", dispatchRequest, func(r *DispatchRequest) {
			r.Budget.RunningSlots = r.Budget.MaxSlots
		}},
		{"over-cap budget", dispatchRequest, func(r *DispatchRequest) {
			r.Budget.RunCapUSD, r.Budget.RunSpendUSD = new(1.0), 2
		}},
	}
	for _, policy := range policyCases {
		for _, later := range laterChecks {
			name := policy.name + "/" + later.name
			t.Run(name, func(t *testing.T) {
				request := later.base(t)
				policy.apply(&request)
				later.apply(&request)
				wantPolicy := EvaluatePolicy(request.Policy)
				if wantPolicy.Outcome != policy.want {
					t.Fatalf("%s: policy outcome = %q, want %q", name, wantPolicy.Outcome, policy.want)
				}
				got := EvaluateDispatch(request)
				requireDispatch(t, name, got, DispatchBlockedPolicy)
				if got.BlockedScope != "" {
					t.Fatalf("%s: blocked scope = %q, want empty", name, got.BlockedScope)
				}
				if got.Security != wantPolicy.Event {
					t.Fatalf("%s: security = %+v, want policy event %+v", name, got.Security, wantPolicy.Event)
				}
			})
		}
	}
}
