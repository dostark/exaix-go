package l0

import (
	"errors"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// PlanTransitionInput carries the admitted run, verified decision bytes and current journal.
// ExpectedScope comes from frozen plan or deliverable content. The caller derives it
// independently of the decision and supplies validator-owned holdout digests for code changes.
// VerifiedApprover comes from the current owner or approver check.
// Policy carries the current policy context. Code execution evaluates that policy for the run.
type PlanTransitionInput struct {
	Run                   schemas.Run
	RunContentDigest      leaf.Digest
	Decision              schemas.Decision
	DecisionContentDigest leaf.Digest
	ExpectedScope         ExpectedDecisionScope
	VerifiedApprover      schemas.DecisionApprover
	Events                []schemas.FactoryEvent
	Policy                PolicyEvalInput
}

// PlanTransitionResult carries the consumption and state events on success, or a security event on refusal.
type PlanTransitionResult struct {
	Events   []schemas.FactoryEvent
	Security *schemas.SecurityEvent
}

// CompleteNonCodeRun accepts a non-code deliverable from Planning or Awaiting Plan Approval.
// The expected plan digest is the digest of the deliverable bytes. The caller must append both
// events in order in one journal transaction before releasing the run.
func CompleteNonCodeRun(in PlanTransitionInput) (PlanTransitionResult, error) {
	if !isNonCodeDeliverable(in.Run.Deliverable) {
		return refusePlanTransition(in, "completion requires a non-code deliverable")
	}
	if in.ExpectedScope.Plan != nil && len(in.ExpectedScope.Plan.HoldoutDigests) > 0 {
		return refusePlanTransition(in, "non-code acceptance requires an empty holdout scope")
	}
	if !matchesVerifiedHuman(in.Decision.Approver, in.VerifiedApprover) {
		return refusePlanTransition(in, "completion requires an authorized human")
	}
	return planTransitionEvents(in, leaf.RunStateCompleted)
}

func isNonCodeDeliverable(value leaf.DeliverableKind) bool {
	kind, err := leaf.ParseDeliverableKind(string(value))
	return err == nil && kind != leaf.DeliverableCodeChange
}

// StartCodeExecution starts an approved code-change run from Awaiting Plan Approval.
// The caller must append both events in order in one journal transaction before dispatch.
func StartCodeExecution(in PlanTransitionInput) (PlanTransitionResult, error) {
	if in.Run.Deliverable != leaf.DeliverableCodeChange {
		return refusePlanTransition(in, "execution requires a code-change deliverable")
	}
	if in.Policy.ResourceID != in.Run.Repository.ID {
		return refusePlanTransition(in, "policy resource differs from the admitted repository")
	}
	if !validExecutionApprover(in.Decision.Approver, in.VerifiedApprover) {
		return refusePlanTransition(in, "execution requires a verified approver or a policy decision")
	}
	result, err := planTransitionEvents(in, leaf.RunStateExecuting)
	if err != nil || result.Security != nil {
		return result, err
	}
	policy := in.Policy
	policy.Gate = leaf.DecisionGatePlan
	policy.DecisionRef = in.Decision.DecisionID
	policy.Approver = schemas.Set(in.Decision.Approver)
	if evaluated := EvaluatePolicy(policy); evaluated.Outcome != EvalOutcomeApproved {
		return PlanTransitionResult{Security: &evaluated.Event}, nil
	}
	return result, nil
}

func validExecutionApprover(approver, verified schemas.DecisionApprover) bool {
	switch approver.Kind {
	case schemas.ApproverKindPerson:
		return matchesVerifiedHuman(approver, verified)
	case schemas.ApproverKindPolicy:
		_, err := leaf.ParseSubjectID(string(approver.SubjectID))
		return err == nil
	default:
		return false
	}
}

func planTransitionEvents(in PlanTransitionInput, target leaf.RunState) (PlanTransitionResult, error) {
	if !validPlanTransitionScope(in) {
		return refusePlanTransition(in, "decision scope must match the frozen run content")
	}
	state, err := approvedStateEvent(in, target)
	if errors.Is(err, ErrIllegalRunTransition) {
		return refusePlanTransition(in, "run state does not permit the approved move")
	}
	if err != nil {
		return PlanTransitionResult{}, err
	}

	spent, err := ConsumeDecision(in.Decision, in.DecisionContentDigest, in.ExpectedScope, in.Events)
	switch {
	case err == nil:
		return PlanTransitionResult{Events: []schemas.FactoryEvent{spent, state}}, nil
	case errors.Is(err, ErrDecisionNotApproved), errors.Is(err, ErrDecisionScopeMismatch),
		errors.Is(err, ErrDecisionAlreadyConsumed):
		return refusePlanTransition(in, "decision is not approved for this move or was already consumed")
	default:
		return PlanTransitionResult{}, err
	}
}

func approvedStateEvent(in PlanTransitionInput, target leaf.RunState) (schemas.FactoryEvent, error) {
	runID := in.Run.RunID
	if err := validateEventArguments(runID, in.RunContentDigest); err != nil {
		return schemas.FactoryEvent{}, err
	}
	current, err := FoldRunState(runID, in.Events)
	if err != nil {
		return schemas.FactoryEvent{}, err
	}
	if target == leaf.RunStateExecuting && current != leaf.RunStateAwaitingPlanApproval {
		return schemas.FactoryEvent{}, &RunTransitionError{From: current, To: target}
	}
	return transitionFrom(runID, in.RunContentDigest, current, target)
}

func validPlanTransitionScope(in PlanTransitionInput) bool {
	expected := in.ExpectedScope
	if expected.RunID != in.Run.RunID || expected.Gate != leaf.DecisionGatePlan || expected.Plan == nil {
		return false
	}
	if _, err := leaf.ParseDecisionID(string(in.Decision.DecisionID)); err != nil {
		return false
	}
	if _, err := leaf.ParseDigest(string(expected.Plan.PlanDigest)); err != nil {
		return false
	}
	for _, digest := range expected.Plan.CriteriaDigests {
		if _, err := leaf.ParseDigest(string(digest)); err != nil {
			return false
		}
	}
	return len(expected.Plan.CriteriaDigests) > 0
}

func refusePlanTransition(in PlanTransitionInput, reason string) (PlanTransitionResult, error) {
	decisionRef, err := leaf.ParseDecisionID(string(in.Decision.DecisionID))
	if err != nil {
		return PlanTransitionResult{}, invalidInput("%v", err)
	}
	policy := in.Policy
	policy.DecisionRef = decisionRef
	security := evalResult(policy, EvalOutcomeDenied, reason).Event
	return PlanTransitionResult{Security: &security}, nil
}
