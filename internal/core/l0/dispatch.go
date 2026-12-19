package l0

import (
	"math"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
	"github.com/dostark/exaix-go/internal/verified/dispatch/DispatchImpl"
	"github.com/dostark/exaix-go/internal/verified/dispatch/DispatchModel"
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
	dispatchPlanStepRunID    = "plan-step-run"
	dispatchPlanStepRepoID   = "plan-step-repo"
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

func dispatchScopeBudget(
	spend float64, limit *float64, estimate float64, estimateInvalid bool,
) (DispatchModel.Amount, DispatchModel.OptionalCap) {
	zero := DispatchModel.Companion_Amount_.Create_Valid_(_dafny.IntOfInt64(0))
	noCap := DispatchModel.Companion_OptionalCap_.Create_NoCap_()
	if limit == nil {
		return zero, noCap
	}
	if invalidAmount(*limit) {
		return zero, DispatchModel.Companion_OptionalCap_.Create_Cap_(_dafny.IntOfInt64(-1))
	}
	capZero := DispatchModel.Companion_OptionalCap_.Create_Cap_(_dafny.IntOfInt64(0))
	if invalidAmount(spend) {
		return DispatchModel.Companion_Amount_.Create_Invalid_(), capZero
	}
	if estimateInvalid || spend+estimate > *limit {
		return DispatchModel.Companion_Amount_.Create_Valid_(_dafny.IntOfInt64(1)), capZero
	}
	return zero, capZero
}

func dispatchBudgetModel(budget DispatchBudget) DispatchModel.Budget {
	estimateInvalid := invalidAmount(budget.EstimatedNextCallUSD)
	estimate := DispatchModel.Companion_Amount_.Create_Valid_(_dafny.IntOfInt64(0))
	if estimateInvalid {
		estimate = DispatchModel.Companion_Amount_.Create_Invalid_()
	}
	runSpend, runCap := dispatchScopeBudget(budget.RunSpendUSD, budget.RunCapUSD,
		budget.EstimatedNextCallUSD, estimateInvalid)
	repoSpend, repoCap := dispatchScopeBudget(budget.RepoSpendUSD, budget.RepoCapUSD,
		budget.EstimatedNextCallUSD, estimateInvalid)
	dailySpend, dailyCap := dispatchScopeBudget(budget.DailySpendUSD, budget.DailyCapUSD,
		budget.EstimatedNextCallUSD, estimateInvalid)
	return DispatchModel.Companion_Budget_.Create_Budget_(
		runSpend, runCap, repoSpend, repoCap, dailySpend, dailyCap, estimate,
		_dafny.IntOfInt64(int64(budget.RunningSlots)), _dafny.IntOfInt64(int64(budget.MaxSlots)),
	)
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

// EvaluateDispatch decides whether a trigger may start a run through the verified dispatch core. The policy and
// authority come first, so a denial blocks at once. Then a child run needs its own approvals (F9). Then the budget.
// A free slot allows the dispatch and a full queue defers it. A budget block is a typed state and never only a log
// line.
//
// F9 checks only the Decision and the Grant that the request supplies for a child run. It does not compare them with
// Policy.Approver or Policy.DecisionRef. The host broker derives both from the decision of the child run itself.
func EvaluateDispatch(request DispatchRequest) DispatchDecision {
	policy := EvaluatePolicy(request.Policy)
	policyEval := dispatchPolicyEval(policy.Outcome)
	if policy.Outcome != EvalOutcomeApproved {
		_ = DispatchImpl.Companion_Default___.Evaluate(dispatchPolicyOnlyRequest(policyEval))
		return DispatchDecision{Status: DispatchBlockedPolicy, Security: policy.Event}
	}
	parentSet := request.Run.ParentRunID.IsSet()
	childCause := ""
	if parentSet {
		childCause = childDispatchDenial(request)
	}
	strings, err := dispatchModelStringsFor(request, childCause)
	if err != nil {
		return DispatchDecision{
			Status:   DispatchBlockedPolicy,
			Security: evalResult(request.Policy, EvalOutcomeDenied, causeDispatchInvalidUTF8).Event,
		}
	}
	purpose, deliverable := dispatchModelPurpose(request)
	decisionRef, grantRef := dispatchModelRefs(request, childCause, strings)
	modelRequest := DispatchModel.Companion_Request_.Create_Request_(
		DispatchModel.Companion_Run_.Create_Run_(
			strings.runID, strings.repoID, deliverable, parentSet,
			request.ChildClass != "" || request.ChildStep != nil,
		),
		purpose,
		policyEval,
		decisionRef,
		grantRef,
		dispatchBudgetModel(request.Budget),
	)
	result := DispatchImpl.Companion_Default___.Evaluate(modelRequest)
	return decodeDispatchResult(result, request, policy, childCause)
}

func dispatchPolicyEval(outcome EvalOutcome) DispatchModel.PolicyEval {
	switch outcome {
	case EvalOutcomeApproved:
		return DispatchModel.Companion_PolicyEval_.Create_PApproved_()
	case EvalOutcomeApprovalRequired:
		return DispatchModel.Companion_PolicyEval_.Create_PApprovalRequired_()
	default:
		return DispatchModel.Companion_PolicyEval_.Create_PDenied_()
	}
}

func dispatchPolicyOnlyRequest(policyEval DispatchModel.PolicyEval) DispatchModel.Request {
	return DispatchModel.Companion_Request_.Create_Request_(
		DispatchModel.Run{}, DispatchModel.Purpose{}, policyEval,
		DispatchModel.DecisionRef{}, DispatchModel.GrantRef{}, DispatchModel.Budget{},
	)
}

type dispatchModelText struct {
	runID          _dafny.Sequence
	repoID         _dafny.Sequence
	decisionRun    _dafny.Sequence
	decisionRepo   _dafny.Sequence
	grantRun       _dafny.Sequence
	grantResource  _dafny.Sequence
	empty          _dafny.Sequence
	mismatch       _dafny.Sequence
	integrationSet bool
}

func dispatchModelStringsFor(request DispatchRequest, childCause string) (dispatchModelText, error) {
	var out dispatchModelText
	var err error
	out.empty, err = dafnyText("empty dispatch identifier", "")
	if err != nil {
		return out, err
	}
	out.runID, out.repoID, err = dispatchRunStrings(request, childCause)
	if err != nil {
		return out, err
	}
	decisionText, err := dispatchDecisionStrings(request.Decision, out.empty)
	if err != nil {
		return out, err
	}
	out.decisionRun, out.decisionRepo, out.integrationSet =
		decisionText.runID, decisionText.repoID, decisionText.integrationSet
	out.grantRun, out.grantResource, err = dispatchGrantStrings(request.Grant, out.empty)
	if err != nil {
		return out, err
	}
	out.mismatch, err = dafnyText("forced child mismatch", string(request.Run.RunID)+"!")
	if err != nil {
		return out, err
	}
	return out, nil
}

func dispatchRunStrings(
	request DispatchRequest, childCause string,
) (runID, repoID _dafny.Sequence, err error) {
	runID, err = dafnyText("dispatch run ID", string(request.Run.RunID))
	if err != nil {
		return nil, nil, err
	}
	repoID, err = dafnyText("dispatch repository ID", string(request.Run.Repository.ID))
	if err != nil {
		return nil, nil, err
	}
	if childCause != "" || !request.Run.ParentRunID.IsSet() || request.ChildClass != ChildDispatchPlanStep {
		return runID, repoID, nil
	}
	if request.Run.RunID == "" {
		runID, err = dafnyText("plan-step run ID", dispatchPlanStepRunID)
		if err != nil {
			return nil, nil, err
		}
	}
	if request.Run.Repository.ID == "" {
		repoID, err = dafnyText("plan-step repository ID", dispatchPlanStepRepoID)
		if err != nil {
			return nil, nil, err
		}
	}
	return runID, repoID, nil
}

type dispatchDecisionText struct {
	runID          _dafny.Sequence
	repoID         _dafny.Sequence
	integrationSet bool
}

func dispatchDecisionStrings(
	decision *schemas.Decision, empty _dafny.Sequence,
) (result dispatchDecisionText, err error) {
	result = dispatchDecisionText{runID: empty, repoID: empty}
	if decision == nil {
		return result, nil
	}
	result.runID, err = dafnyText("decision run ID", string(decision.RunID))
	if err != nil {
		return dispatchDecisionText{}, err
	}
	if scope := decision.Scope.Integration; scope.IsSet() {
		result.integrationSet = true
		result.repoID, err = dafnyText("decision repository ID", string(scope.Value.RepositoryID))
		if err != nil {
			return dispatchDecisionText{}, err
		}
	}
	return result, nil
}

func dispatchGrantStrings(
	grant *GrantClaim, empty _dafny.Sequence,
) (runID, resourceID _dafny.Sequence, err error) {
	if grant == nil {
		return empty, empty, nil
	}
	runID, err = dafnyText("grant run ID", string(grant.RunID))
	if err != nil {
		return nil, nil, err
	}
	resourceID, err = dafnyText("grant resource ID", string(grant.Grant.ResourceID))
	if err != nil {
		return nil, nil, err
	}
	return runID, resourceID, nil
}

func dispatchModelPurpose(request DispatchRequest) (DispatchModel.Purpose, DispatchModel.Deliverable) {
	deliverable := DispatchModel.Companion_Deliverable_.Create_InvalidDeliverable_()
	if kind, err := leaf.ParseDeliverableKind(string(request.Run.Deliverable)); err == nil {
		if kind == leaf.DeliverableCodeChange {
			deliverable = DispatchModel.Companion_Deliverable_.Create_CodeChange_()
		} else {
			deliverable = DispatchModel.Companion_Deliverable_.Create_OtherDeliverable_()
		}
	}
	switch request.Purpose {
	case DispatchPurposeImplementer:
		return DispatchModel.Companion_Purpose_.Create_Implementer_(), deliverable
	case DispatchPurposeOtherWork:
		return DispatchModel.Companion_Purpose_.Create_OtherWork_(), deliverable
	default:
		return DispatchModel.Companion_Purpose_.Create_OtherWork_(),
			DispatchModel.Companion_Deliverable_.Create_InvalidDeliverable_()
	}
}

func dispatchModelDecisionRef(decision *schemas.Decision, strings dispatchModelText) DispatchModel.DecisionRef {
	if decision == nil {
		return DispatchModel.Companion_DecisionRef_.Create_NoDecision_()
	}
	return DispatchModel.Companion_DecisionRef_.Create_Decision_(
		strings.decisionRun, strings.decisionRepo, strings.integrationSet,
	)
}

func dispatchModelGrantRef(grant *GrantClaim, strings dispatchModelText) DispatchModel.GrantRef {
	if grant == nil {
		return DispatchModel.Companion_GrantRef_.Create_NoGrant_()
	}
	return DispatchModel.Companion_GrantRef_.Create_Grant_(strings.grantRun, strings.grantResource)
}

func dispatchModelRefs(
	request DispatchRequest, childCause string, strings dispatchModelText,
) (DispatchModel.DecisionRef, DispatchModel.GrantRef) {
	parentSet := request.Run.ParentRunID.IsSet()
	if parentSet && childCause != "" {
		return DispatchModel.Companion_DecisionRef_.Create_Decision_(
			strings.mismatch, strings.empty, false,
		), DispatchModel.Companion_GrantRef_.Create_NoGrant_()
	}
	if parentSet && request.ChildClass == ChildDispatchPlanStep {
		return DispatchModel.Companion_DecisionRef_.Create_NoDecision_(),
			DispatchModel.Companion_GrantRef_.Create_NoGrant_()
	}
	return dispatchModelDecisionRef(request.Decision, strings), dispatchModelGrantRef(request.Grant, strings)
}

func dispatchScopeName(scope DispatchModel.BudgetScope) string {
	switch {
	case scope.Is_RunScope():
		return BudgetScopeRun
	case scope.Is_RepoScope():
		return BudgetScopeRepo
	case scope.Is_DailyScope():
		return BudgetScopeDaily
	}
	return ""
}

func decodeDispatchResult(
	result DispatchModel.DispatchStatus, request DispatchRequest, policy PolicyEvalResult, childCause string,
) DispatchDecision {
	switch {
	case result.Is_Allowed():
		return DispatchDecision{Status: DispatchAllowed, Security: policy.Event}
	case result.Is_Queued():
		return DispatchDecision{Status: DispatchQueued, Security: policy.Event}
	case result.Is_BlockedPolicy():
		if policy.Outcome != EvalOutcomeApproved {
			return DispatchDecision{Status: DispatchBlockedPolicy, Security: policy.Event}
		}
		cause := dispatchWorkDenial(request)
		if cause == "" {
			cause = causePolicyInvalid
		}
		return DispatchDecision{
			Status:   DispatchBlockedPolicy,
			Security: evalResult(request.Policy, EvalOutcomeDenied, cause).Event,
		}
	case result.Is_BlockedGrant():
		cause := childCause
		if !request.Run.ParentRunID.IsSet() {
			cause = "root run carries a child classification"
		}
		if cause == "" {
			cause = causePolicyInvalid
		}
		return DispatchDecision{
			Status:   DispatchBlockedGrant,
			Security: evalResult(request.Policy, EvalOutcomeDenied, cause).Event,
		}
	case result.Is_BlockedBudget():
		scope := dispatchScopeName(result.Dtor_scope())
		if scope == "" {
			return DispatchDecision{
				Status:   DispatchBlockedPolicy,
				Security: evalResult(request.Policy, EvalOutcomeDenied, causePolicyInvalid).Event,
			}
		}
		cause := "dispatch would exceed the " + scope + " budget"
		return DispatchDecision{
			Status: DispatchBlockedBudget, BlockedScope: scope,
			Security: evalResult(request.Policy, EvalOutcomeApprovalRequired, cause).Event,
		}
	}
	return DispatchDecision{
		Status:   DispatchBlockedPolicy,
		Security: evalResult(request.Policy, EvalOutcomeDenied, causePolicyInvalid).Event,
	}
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
