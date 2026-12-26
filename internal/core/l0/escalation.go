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

// EscalationRaiseResult carries the run transition and any security event. A blocked request has no run event.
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
	case leaf.EscalationKindBudgetExceeded, leaf.EscalationKindFixLimit, leaf.EscalationKindBlocked,
		leaf.EscalationKindInterviewRequired, leaf.EscalationKindCriticLimit:
	}
	return "", "", false
}

// parksFromPlanning reports whether a kind may park a run that is still planning.
func parksFromPlanning(kind leaf.EscalationKind) bool {
	switch kind {
	case leaf.EscalationKindAccessDenied, leaf.EscalationKindBudgetExceeded, leaf.EscalationKindBlocked:
		return true
	default:
		return false
	}
}

// raiseParkAllowed reports whether the current state may raise this park.
func raiseParkAllowed(current leaf.RunState, kind leaf.EscalationKind) bool {
	if kind.RequiresPlanning() {
		return current == leaf.RunStatePlanning
	}
	if parksFromPlanning(kind) {
		return true
	}
	return current != leaf.RunStatePlanning
}

// activeParkAllowed reports whether the recorded park origin fits the kind.
func activeParkAllowed(from leaf.RunState, kind leaf.EscalationKind) bool {
	if kind.RequiresPlanning() {
		return from == leaf.RunStatePlanning
	}
	if parksFromPlanning(kind) {
		return true
	}
	return from != leaf.RunStatePlanning
}

// RaiseEscalation builds a park event bound to the digest of the immutable escalation bytes.
// The caller must publish those bytes before it releases the event.
func RaiseEscalation(
	runID leaf.RunID, runContentDigest leaf.Digest, runEvents []schemas.FactoryEvent, request schemas.Escalation,
	escalationDigest leaf.Digest, decisionRef leaf.DecisionID, policyRevision string,
) (EscalationRaiseResult, error) {
	if err := validateEscalation(runID, request); err != nil {
		return EscalationRaiseResult{}, err
	}
	if _, err := leaf.ParseDigest(string(escalationDigest)); err != nil {
		return EscalationRaiseResult{}, invalidInput("invalid escalation content digest")
	}
	if err := validateEventArguments(runID, runContentDigest); err != nil {
		return EscalationRaiseResult{}, err
	}
	if escalationResolved(request.EscalationID, runEvents) {
		return EscalationRaiseResult{}, ErrEscalationResolved
	}
	requiredID := request.RequiredDecision.DecisionID
	if requiredID.IsSet() && wasDecisionConsumed(requiredID.Value, runEvents) {
		return EscalationRaiseResult{}, ErrDecisionAlreadyConsumed
	}
	current, err := FoldRunState(runID, runEvents)
	if err != nil {
		return EscalationRaiseResult{}, err
	}
	if !raiseParkAllowed(current, request.Kind) {
		return EscalationRaiseResult{}, &RunTransitionError{From: current, To: leaf.RunStateParked}
	}
	event, err := transitionFrom(runID, runContentDigest, current, leaf.RunStateParked)
	if err != nil {
		return EscalationRaiseResult{}, err
	}
	event.EscalationID = schemas.Set(request.EscalationID)
	event.EscalationDigest = schemas.Set(escalationDigest)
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

func validateEscalation(runID leaf.RunID, request schemas.Escalation) error {
	if _, err := leaf.ParseEscalationID(string(request.EscalationID)); err != nil {
		return invalidInput("%v", err)
	}
	if _, err := leaf.ParseEscalationKind(string(request.Kind)); err != nil {
		return invalidInput("%v", err)
	}
	if request.RunID != runID {
		return ErrEscalationMismatch
	}
	if _, err := leaf.ParseDecisionGate(string(request.RequiredDecision.Gate)); err != nil {
		return ErrEscalationMismatch
	}
	if request.Kind.RequiresPlanning() {
		if !request.RequiredDecision.DecisionID.IsSet() {
			return ErrEscalationMismatch
		}
		if _, err := leaf.ParseDecisionID(string(request.RequiredDecision.DecisionID.Value)); err != nil {
			return ErrEscalationMismatch
		}
	}
	return nil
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
	// VerifiedPlanningApprover is the human the caller authenticated and authorized for this reply.
	VerifiedPlanningApprover schemas.DecisionApprover
	Grant                    *GrantBinding
	Policy                   PolicyEvalInput
	Events                   []schemas.FactoryEvent
	Now                      time.Time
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
	if err := validateEscalation(in.RunID, in.Escalation); err != nil {
		return err
	}
	if in.Decision.Approver.SubjectID == "" {
		return invalidInput("decision approver subject id must not be empty")
	}
	required := in.Escalation.RequiredDecision
	if in.Decision.RunID != in.RunID || required.Gate != in.Decision.Gate ||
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

// ResolveEscalationAndResume checks the decision against the active park. The caller supplies verified
// immutable content and its digest. A verified human can resume Planning. Resumption of execution also
// requires current effect authority. The caller appends the three returned events in order in one transaction.
func ResolveEscalationAndResume(in ResumeInput) (ResumeResult, error) {
	if err := validateResume(in); err != nil {
		return ResumeResult{}, err
	}
	tip, err := validateResumePark(in)
	if err != nil {
		return ResumeResult{}, err
	}
	if tip.from == leaf.RunStatePlanning &&
		!matchesVerifiedHuman(in.Decision.Approver, in.VerifiedPlanningApprover) {
		policy := in.Policy
		policy.DecisionRef = in.Decision.DecisionID
		security := evalResult(policy, EvalOutcomeDenied, "planning reply requires an authorized human").Event
		return ResumeResult{Blocked: true, Security: &security}, nil
	}
	target, err := resumeTarget(in, tip.from)
	if err != nil {
		return ResumeResult{}, err
	}
	consumed, err := consumeDecision(in.Decision, in.DecisionContentDigest, in.ExpectedScope, in.Events)
	if err != nil {
		return ResumeResult{}, err
	}
	runEvent, err := transitionFrom(in.RunID, in.RunContentDigest, leaf.RunStateParked, target)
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

func activePark(runID leaf.RunID, request schemas.Escalation, events []schemas.FactoryEvent) (runTip, error) {
	tip, err := foldRunTip(runID, events)
	if err != nil {
		return runTip{}, err
	}
	if tip.state != leaf.RunStateParked {
		return runTip{}, ErrIllegalRunTransition
	}
	if !activeParkAllowed(tip.from, request.Kind) {
		return runTip{}, ErrEscalationMismatch
	}
	return tip, nil
}

func validateResumePark(in ResumeInput) (runTip, error) {
	tip, err := activePark(in.RunID, in.Escalation, in.Events)
	if err != nil {
		return runTip{}, err
	}
	event := tip.event
	if !in.Escalation.Kind.RequiresPlanning() && event.EscalationID.IsAbsent() && event.EscalationDigest.IsAbsent() {
		return tip, nil
	}
	if event.EscalationID != schemas.Set(in.Escalation.EscalationID) ||
		event.EscalationDigest != schemas.Set(in.EscalationContentDigest) {
		return runTip{}, ErrEscalationMismatch
	}
	return tip, nil
}

func resumeTarget(in ResumeInput, from leaf.RunState) (leaf.RunState, error) {
	switch in.Decision.Outcome {
	case leaf.DecisionOutcomeApproved:
		if from == leaf.RunStatePlanning {
			return leaf.RunStatePlanning, nil
		}
		return leaf.RunStateExecuting, nil
	case leaf.DecisionOutcomeRejected:
		return leaf.RunStateCancelled, nil
	default:
		return "", ErrDecisionNotResolvable
	}
}

// VerifiedUnresolvableCause identifies the immutable record that the orchestrator judged unresolvable.
type VerifiedUnresolvableCause struct {
	Kind          leaf.EscalationKind
	ContentDigest leaf.Digest
}

// EscalateUnresolvable ends a referenced park after the caller verifies its immutable cause.
// A missing or mismatched finding returns only a redacted security event.
func EscalateUnresolvable(runID leaf.RunID, runDigest leaf.Digest, events []schemas.FactoryEvent,
	request schemas.Escalation, cause VerifiedUnresolvableCause, decisionRef leaf.DecisionID, policyRevision string,
) (EscalationRaiseResult, error) {
	if err := validateEventArguments(runID, runDigest); err != nil {
		return EscalationRaiseResult{}, err
	}
	if err := validateEscalation(runID, request); err != nil {
		return EscalationRaiseResult{}, err
	}
	if escalationResolved(request.EscalationID, events) {
		return EscalationRaiseResult{}, ErrEscalationResolved
	}
	tip, err := activePark(runID, request, events)
	if err != nil {
		return EscalationRaiseResult{}, err
	}
	if tip.event.EscalationID != schemas.Set(request.EscalationID) || !tip.event.EscalationDigest.IsSet() {
		return EscalationRaiseResult{}, ErrEscalationMismatch
	}
	if _, err = leaf.ParseDigest(string(tip.event.EscalationDigest.Value)); err != nil {
		return EscalationRaiseResult{}, ErrEscalationMismatch
	}
	if cause.Kind != request.Kind || cause.ContentDigest != tip.event.EscalationDigest.Value {
		event, auditErr := buildSecurityEvent(schemas.SecurityOutcomeDenied, "unresolvable cause is unverified",
			schemas.Absent[leaf.EffectID](), decisionRef, policyRevision)
		if auditErr != nil {
			return EscalationRaiseResult{}, auditErr
		}
		return EscalationRaiseResult{Security: &event}, nil
	}
	event, err := transitionFrom(runID, runDigest, tip.state, leaf.RunStateEscalated)
	if err != nil {
		return EscalationRaiseResult{}, err
	}
	event.EscalationID, event.EscalationDigest = tip.event.EscalationID, tip.event.EscalationDigest
	return EscalationRaiseResult{RunEvent: event}, nil
}

func buildSecurityEvent(
	outcome schemas.SecurityOutcome, cause string, effectRef schemas.Field[leaf.EffectID],
	decisionRef leaf.DecisionID, policyRevision string,
) (schemas.SecurityEvent, error) {
	if _, err := leaf.ParseDecisionID(string(decisionRef)); err != nil {
		return schemas.SecurityEvent{}, invalidInput("%v", err)
	}
	if policyRevision == "" {
		return schemas.SecurityEvent{}, invalidInput("policy revision is empty")
	}
	return schemas.SecurityEvent{
		Version: 1, DecisionRef: decisionRef, EffectRef: effectRef, PolicyRevision: policyRevision,
		Outcome: outcome, Cause: cause,
	}, nil
}
