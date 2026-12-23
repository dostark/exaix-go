package l0

import (
	"math"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// DispatchPurpose is the work classification supplied by the host for one operation.
type DispatchPurpose string

// DispatchPurpose values permit implementer work or other Factory work under policy.
const (
	DispatchPurposeImplementer DispatchPurpose = "implementer"
	DispatchPurposeOtherWork   DispatchPurpose = "other_work"
)

// DispatchStatus is the outcome of a dispatch evaluation.
type DispatchStatus string

// DispatchStatus values are the closed set of dispatch outcomes.
const (
	DispatchAllowed       DispatchStatus = "allowed"
	DispatchQueued        DispatchStatus = "queued"
	DispatchBlockedPolicy DispatchStatus = "blocked_policy"
	DispatchBlockedBudget DispatchStatus = "blocked_budget"
	DispatchBlockedGrant  DispatchStatus = "blocked_grant"
)

// Budget scopes that can block a dispatch.
const (
	BudgetScopeRun           = "run"
	BudgetScopeRepo          = "repo"
	BudgetScopeDaily         = "daily"
	causeDispatchInvalidUTF8 = "dispatch input contains invalid UTF-8"
)

// DispatchBudget is the spend, the caps and the slots that count against a dispatch. A nil cap is no cap.
type DispatchBudget struct {
	RunSpendUSD          float64
	RunCapUSD            *float64
	RepoSpendUSD         float64
	RepoCapUSD           *float64
	DailySpendUSD        float64
	DailyCapUSD          *float64
	EstimatedNextCallUSD float64
	RunningSlots         int
	MaxSlots             int
}

// GrantClaim is an approval grant and the run that the daemon issued it to.
type GrantClaim struct {
	Grant schemas.ApprovalGrant
	RunID leaf.RunID
}

// ChildDispatchClass classifies the host-supplied root of a child run dispatch.
type ChildDispatchClass string

// ChildDispatchClass values are the closed set of child dispatch roots.
const (
	ChildDispatchRepositoryChild ChildDispatchClass = "repository_child"
	ChildDispatchPlanStep        ChildDispatchClass = "plan_step"
)

// ChildStepFacts are the host-verified admitted facts for one plan-step child run.
type ChildStepFacts struct {
	ParentRunID      leaf.RunID
	ParentPlanDigest leaf.Digest
	ChildRequestID   leaf.RequestID
	ChildSpecDigest  leaf.Digest
	WorkingBranchRef string
	PolicyRevision   leaf.Digest
	Operation        leaf.ActionKind
	RequestedPaths   []string
	Privileged       bool
}

// ChildStepDispatch carries the broker-minted binding and the admitted facts as separate inputs.
type ChildStepDispatch struct {
	Binding schemas.ChildDecisionBinding
	Facts   ChildStepFacts
}

// DispatchRequest is a trigger that asks to start or continue a run. Policy holds the authority and the action.
// Decision and Grant are the approvals that the caller supplies for the run. ChildClass names the child root.
type DispatchRequest struct {
	Run        schemas.Run
	Purpose    DispatchPurpose
	Decision   *schemas.Decision
	Grant      *GrantClaim
	ChildClass ChildDispatchClass
	ChildStep  *ChildStepDispatch
	Policy     PolicyEvalInput
	Budget     DispatchBudget
}

// DispatchDecision is the typed result of a dispatch evaluation. Security records the decision. BlockedScope names the
// budget that blocked the dispatch.
type DispatchDecision struct {
	Status       DispatchStatus
	Security     schemas.SecurityEvent
	BlockedScope string
}

// childGrantDenial returns the cause when an approval of a child run binds another run or another repository.
// A grant or a decision of the parent run or of a sibling run never authorizes a child run (F9).
func childGrantDenial(request DispatchRequest) string {
	run := request.Run
	if run.RunID == "" || run.Repository.ID == "" {
		return "child run id or repository id is empty"
	}
	if request.Decision != nil {
		if request.Decision.RunID != run.RunID {
			return "decision binds another run"
		}
		scope := request.Decision.Scope.Integration
		if scope.IsSet() && scope.Value.RepositoryID != run.Repository.ID {
			return "decision binds another repository"
		}
	}
	if request.Grant != nil {
		if request.Grant.RunID != run.RunID {
			return "grant was issued to another run"
		}
		if request.Grant.Grant.ResourceID != run.Repository.ID {
			return "grant binds another repository"
		}
	}
	return ""
}

func invalidAmount(value float64) bool {
	return math.IsNaN(value) || math.IsInf(value, 0) || value < 0
}

func budgetOverCap(spend float64, limit *float64, estimate float64) bool {
	if limit == nil {
		return false
	}
	if invalidAmount(*limit) || invalidAmount(spend) || invalidAmount(estimate) {
		return true
	}
	return spend+estimate > *limit
}

func blockedBudgetScope(budget DispatchBudget) string {
	switch {
	case budgetOverCap(budget.RunSpendUSD, budget.RunCapUSD, budget.EstimatedNextCallUSD):
		return BudgetScopeRun
	case budgetOverCap(budget.RepoSpendUSD, budget.RepoCapUSD, budget.EstimatedNextCallUSD):
		return BudgetScopeRepo
	case budgetOverCap(budget.DailySpendUSD, budget.DailyCapUSD, budget.EstimatedNextCallUSD):
		return BudgetScopeDaily
	}
	return ""
}

func dispatchWorkDenial(request DispatchRequest) string {
	if _, err := leaf.ParseDeliverableKind(string(request.Run.Deliverable)); err != nil {
		return "run deliverable kind is invalid"
	}
	switch request.Purpose {
	case DispatchPurposeImplementer:
		if request.Run.Deliverable != leaf.DeliverableCodeChange {
			return "only code-change deliverables permit implementer work"
		}
	case DispatchPurposeOtherWork:
	default:
		return "dispatch work purpose is invalid"
	}
	return ""
}

func checkDispatchUTF8(request DispatchRequest) error {
	pairs := [][2]string{
		{"dispatch run ID", string(request.Run.RunID)},
		{"dispatch repository ID", string(request.Run.Repository.ID)},
	}
	if request.Decision != nil {
		pairs = append(pairs, [2]string{"decision run ID", string(request.Decision.RunID)})
		if request.Decision.Scope.Integration.IsSet() {
			pairs = append(pairs, [2]string{
				"decision repository ID",
				string(request.Decision.Scope.Integration.Value.RepositoryID),
			})
		}
	}
	if request.Grant != nil {
		pairs = append(pairs,
			[2]string{"grant run ID", string(request.Grant.RunID)},
			[2]string{"grant resource ID", string(request.Grant.Grant.ResourceID)},
		)
	}
	for _, pair := range pairs {
		if err := checkUTF8(pair[0], pair[1]); err != nil {
			return err
		}
	}
	return nil
}

// EvaluateDispatch decides whether a trigger may start a run. The policy and authority come first, so a denial
// blocks at once. Then a child run needs its own approvals (F9). Then the budget. A free slot allows the
// dispatch and a full queue defers it. A budget block is a typed state and never only a log line.
//
// F9 checks only the Decision and the Grant that the request supplies for a child run. It does not compare them with
// Policy.Approver or Policy.DecisionRef. The host broker derives both from the decision of the child run itself.
func EvaluateDispatch(request DispatchRequest) DispatchDecision {
	policy := EvaluatePolicy(request.Policy)
	if policy.Outcome != EvalOutcomeApproved {
		return DispatchDecision{Status: DispatchBlockedPolicy, Security: policy.Event}
	}
	if err := checkDispatchUTF8(request); err != nil {
		return DispatchDecision{
			Status:   DispatchBlockedPolicy,
			Security: evalResult(request.Policy, EvalOutcomeDenied, causeDispatchInvalidUTF8).Event,
		}
	}
	if cause := dispatchWorkDenial(request); cause != "" {
		return DispatchDecision{
			Status:   DispatchBlockedPolicy,
			Security: evalResult(request.Policy, EvalOutcomeDenied, cause).Event,
		}
	}
	if !request.Run.ParentRunID.IsSet() && (request.ChildClass != "" || request.ChildStep != nil) {
		return DispatchDecision{
			Status:   DispatchBlockedGrant,
			Security: evalResult(request.Policy, EvalOutcomeDenied, "root run carries a child classification").Event,
		}
	}
	if request.Run.ParentRunID.IsSet() {
		if cause := childDispatchDenial(request); cause != "" {
			return DispatchDecision{
				Status:   DispatchBlockedGrant,
				Security: evalResult(request.Policy, EvalOutcomeDenied, cause).Event,
			}
		}
	}
	if scope := blockedBudgetScope(request.Budget); scope != "" {
		cause := "dispatch would exceed the " + scope + " budget"
		return DispatchDecision{
			Status:       DispatchBlockedBudget,
			BlockedScope: scope,
			Security:     evalResult(request.Policy, EvalOutcomeApprovalRequired, cause).Event,
		}
	}
	if request.Budget.RunningSlots >= request.Budget.MaxSlots {
		return DispatchDecision{Status: DispatchQueued, Security: policy.Event}
	}
	return DispatchDecision{Status: DispatchAllowed, Security: policy.Event}
}

// childDispatchDenial classifies a child dispatch and checks its own approvals.
func childDispatchDenial(request DispatchRequest) string {
	switch request.ChildClass {
	case ChildDispatchRepositoryChild:
		if request.ChildStep != nil {
			return "child dispatch has an inconsistent classification"
		}
		return childGrantDenial(request)
	case ChildDispatchPlanStep:
		return childStepDenial(request)
	default:
		return "child dispatch has no classification"
	}
}

// childStepDenial checks the F11 binding against the separately admitted facts.
func childStepDenial(request DispatchRequest) string {
	step := request.ChildStep
	if step == nil {
		return "plan-step child has no broker binding"
	}
	if step.Facts.Privileged {
		return "a plan-step binding grants no privileged authority"
	}
	if request.Decision != nil || request.Grant != nil {
		return "a plan-step child accepts no separate approval"
	}
	if err := step.Binding.Validate(); err != nil {
		return "child binding is invalid"
	}
	if cause := childStepIdentityDenial(step); cause != "" {
		return cause
	}
	return childStepScopeDenial(request, step)
}

func childStepIdentityDenial(step *ChildStepDispatch) string {
	binding, facts := step.Binding, step.Facts
	if facts.ParentRunID != binding.ParentRunID {
		return "child binding binds another parent run"
	}
	if facts.ParentPlanDigest != binding.ParentPlanDigest {
		return "child binding binds another parent plan"
	}
	if facts.ChildRequestID != binding.ChildRequestID || facts.ChildSpecDigest != binding.ChildSpecDigest {
		return "child binding binds another request or specification"
	}
	if facts.WorkingBranchRef != binding.WorkingBranchRef {
		return "child binding binds another working branch"
	}
	return ""
}

func childStepScopeDenial(request DispatchRequest, step *ChildStepDispatch) string {
	binding, facts := step.Binding, step.Facts
	if request.Run.ParentRunID.Value != binding.ParentRunID {
		return "child binding binds another parent run"
	}
	if request.Run.RequestID != binding.ChildRequestID || request.Run.WorkingBranch != binding.WorkingBranchRef {
		return "child run identity differs from its binding"
	}
	if facts.PolicyRevision != binding.PolicyRevision ||
		request.Policy.Authority.ExpectedPolicyRevision != string(facts.PolicyRevision) {
		return "child binding binds a stale policy revision"
	}
	if facts.Operation != request.Policy.Action {
		return "child binding binds another operation"
	}
	for _, requested := range facts.RequestedPaths {
		if !binding.AllowsPath(requested) {
			return "child binding denies a requested write path"
		}
	}
	return ""
}
