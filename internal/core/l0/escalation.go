package l0

import (
	"errors"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Errors of the escalation functions.
var (
	ErrEscalationMismatch    = errors.New("escalation does not match the run or the decision")
	ErrEscalationResolved    = errors.New("escalation is already resolved")
	ErrDecisionNotResolvable = errors.New("decision outcome cannot resolve an escalation")
)

// EscalationRaiseResult is the run state event that parks the run, and a security event for the kinds that need one.
type EscalationRaiseResult struct {
	RunEvent schemas.FactoryEvent
	Security *schemas.SecurityEvent
}

func escalationSecurity(kind leaf.EscalationKind) (outcome schemas.SecurityOutcome, cause string, emits bool) {
	switch kind {
	case leaf.EscalationKindAccessDenied:
		return schemas.SecurityOutcomeDenied, "run parked after an access denial", true
	case leaf.EscalationKindTamperDetected:
		return schemas.SecurityOutcomeDenied, "run parked after tamper detection", true
	case leaf.EscalationKindApprovalRequired:
		return schemas.SecurityOutcomeApprovalRequired, "run parked for an approval", true
	case leaf.EscalationKindOutcomeUnknown:
		return schemas.SecurityOutcomeUnknown, "run parked for an unknown effect outcome", true
	case leaf.EscalationKindBudgetExceeded, leaf.EscalationKindFixLimit, leaf.EscalationKindBlocked:
	}
	return "", "", false
}

// RaiseEscalation parks a run for an escalation. The escalation is a write-once file, so the run state event is the
// only journal event. An escalation of a security kind also returns a security event.
func RaiseEscalation(
	runID leaf.RunID, runContentDigest leaf.Digest, runEvents []schemas.FactoryEvent, request schemas.Escalation,
	decisionRef leaf.DecisionID, policyRevision string,
) (EscalationRaiseResult, error) {
	if _, err := leaf.ParseEscalationID(string(request.EscalationID)); err != nil {
		return EscalationRaiseResult{}, invalidInput("%v", err)
	}
	if _, err := leaf.ParseEscalationKind(string(request.Kind)); err != nil {
		return EscalationRaiseResult{}, invalidInput("%v", err)
	}
	if request.RunID != runID {
		return EscalationRaiseResult{}, ErrEscalationMismatch
	}
	if _, err := leaf.ParseDecisionGate(string(request.RequiredDecision.Gate)); err != nil {
		return EscalationRaiseResult{}, ErrEscalationMismatch
	}
	if err := validateEventArguments(runID, runContentDigest); err != nil {
		return EscalationRaiseResult{}, err
	}
	current, err := FoldRunState(runID, runEvents)
	if err != nil {
		return EscalationRaiseResult{}, err
	}
	if current == leaf.RunStatePlanning {
		return EscalationRaiseResult{}, &RunTransitionError{From: current, To: leaf.RunStateParked}
	}
	event, err := transitionFrom(runID, runContentDigest, current, leaf.RunStateParked)
	if err != nil {
		return EscalationRaiseResult{}, err
	}
	result := EscalationRaiseResult{RunEvent: event}
	outcome, cause, emits := escalationSecurity(request.Kind)
	if !emits {
		return result, nil
	}
	security, err := buildSecurityEvent(outcome, cause, schemas.Absent[leaf.EffectID](), decisionRef, policyRevision)
	if err != nil {
		return EscalationRaiseResult{}, err
	}
	result.Security = &security
	return result, nil
}

// GrantBinding is an approval grant and the scope that the caller needs it to bind.
type GrantBinding struct {
	Grant    schemas.ApprovalGrant
	Expected ExpectedGrantScope
}

// ResumeInput is everything that ResolveEscalationAndResume needs. Policy holds the current authority and policy.
// The function sets its gate, decision reference and approver from the decision, so the evaluation judges the decision
// that resolves the escalation.
type ResumeInput struct {
	RunID                   leaf.RunID
	RunContentDigest        leaf.Digest
	EscalationContentDigest leaf.Digest
	DecisionContentDigest   leaf.Digest
	Escalation              schemas.Escalation
	Decision                schemas.Decision
	ExpectedScope           ExpectedDecisionScope
	Grant                   *GrantBinding
	Policy                  PolicyEvalInput
	Events                  []schemas.FactoryEvent
	Now                     time.Time
}

// ResumeResult is the events of a resolution, or the security event of a blocked resume. A blocked resume is a
// normal result and has no events, so the run stays parked and the decision stays unconsumed.
type ResumeResult struct {
	Events   []schemas.FactoryEvent
	Security *schemas.SecurityEvent
	Blocked  bool
}

func escalationResolved(id leaf.EscalationID, events []schemas.FactoryEvent) bool {
	return slices.ContainsFunc(events, func(event schemas.FactoryEvent) bool {
		return event.Type == schemas.FactoryEventEscalationResolved && event.RecordID == string(id)
	})
}

func validateResume(in ResumeInput) error {
	if in.Decision.DecisionID == "" {
		return ErrMissingDecision
	}
	if _, err := leaf.ParseEscalationID(string(in.Escalation.EscalationID)); err != nil {
		return invalidInput("%v", err)
	}
	if in.Decision.Approver.SubjectID == "" {
		return invalidInput("decision approver subject id must not be empty")
	}
	required := in.Escalation.RequiredDecision
	if in.Escalation.RunID != in.RunID || in.Decision.RunID != in.RunID || required.Gate != in.Decision.Gate ||
		(required.DecisionID.IsSet() && required.DecisionID.Value != in.Decision.DecisionID) {
		return ErrEscalationMismatch
	}
	if escalationResolved(in.Escalation.EscalationID, in.Events) {
		return ErrEscalationResolved
	}
	for _, digest := range []leaf.Digest{in.RunContentDigest, in.EscalationContentDigest, in.DecisionContentDigest} {
		if _, err := leaf.ParseDigest(string(digest)); err != nil {
			return invalidInput("content digest: %v", err)
		}
	}
	return nil
}

// revalidateAuthority checks the current authority, the policy and the grant. It returns a security event when
// the resume must stay blocked.
func revalidateAuthority(in ResumeInput) (security schemas.SecurityEvent, blocked bool, err error) {
	policy := in.Policy
	policy.Gate = in.Decision.Gate
	policy.DecisionRef = in.Decision.DecisionID
	policy.Approver = schemas.Set(in.Decision.Approver)
	if result := EvaluatePolicy(policy); result.Outcome != EvalOutcomeApproved {
		return result.Event, true, nil
	}
	if in.Grant == nil {
		return schemas.SecurityEvent{}, false, nil
	}
	err = checkGrantUsable(in.Grant.Grant, in.Grant.Expected, in.Events, in.Now)
	switch {
	case err == nil:
		return schemas.SecurityEvent{}, false, nil
	case errors.Is(err, ErrGrantNotApproved):
		return evalResult(policy, EvalOutcomeApprovalRequired, err.Error()).Event, true, nil
	case errors.Is(err, ErrGrantConsumed), errors.Is(err, ErrGrantRevoked), errors.Is(err, ErrGrantExpired),
		errors.Is(err, ErrGrantScopeMismatch):
		return evalResult(policy, EvalOutcomeDenied, err.Error()).Event, true, nil
	}
	return schemas.SecurityEvent{}, false, err
}

// ResolveEscalationAndResume resolves an escalation with the decision that it waits for. An approved decision
// resumes the run after the current authority, the policy and the grant are revalidated. A rejected decision cancels
// the run. The result holds the decision consumed, escalation resolved and run state changed events, in that order.
func ResolveEscalationAndResume(in ResumeInput) (ResumeResult, error) {
	if err := validateResume(in); err != nil {
		return ResumeResult{}, err
	}
	var target leaf.RunState
	switch in.Decision.Outcome {
	case leaf.DecisionOutcomeApproved:
		target = leaf.RunStateExecuting
	case leaf.DecisionOutcomeRejected:
		target = leaf.RunStateCancelled
	case leaf.DecisionOutcomeAmendmentRequested:
		return ResumeResult{}, ErrDecisionNotResolvable
	default:
		return ResumeResult{}, ErrDecisionNotResolvable
	}
	consumed, err := consumeDecision(in.Decision, in.DecisionContentDigest, in.ExpectedScope, in.Events)
	if err != nil {
		return ResumeResult{}, err
	}
	runEvent, err := TransitionRunState(in.RunID, in.RunContentDigest, in.Events, target)
	if err != nil {
		return ResumeResult{}, err
	}
	if target == leaf.RunStateExecuting {
		security, blocked, err := revalidateAuthority(in)
		if err != nil {
			return ResumeResult{}, err
		}
		if blocked {
			return ResumeResult{Blocked: true, Security: &security}, nil
		}
	}
	resolved := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEscalationResolved, RecordID: string(in.Escalation.EscalationID),
		ContentDigest: in.EscalationContentDigest, Outcome: schemas.Set(in.Decision.Outcome),
		ResolvedBy: schemas.Set(in.Decision.Approver.SubjectID),
	}
	return ResumeResult{Events: []schemas.FactoryEvent{consumed, resolved, runEvent}}, nil
}
