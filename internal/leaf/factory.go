package leaf

// RunState names the authoritative lifecycle state of a Factory run.
type RunState string

// RunState values define the closed set of Factory run states.
const (
	RunStateQueued                      RunState = "queued"
	RunStatePlanning                    RunState = "planning"
	RunStateAwaitingPlanApproval        RunState = "awaiting_plan_approval"
	RunStateExecuting                   RunState = "executing"
	RunStateVerifying                   RunState = "verifying"
	RunStateAwaitingIntegrationApproval RunState = "awaiting_integration_approval"
	RunStateIntegrating                 RunState = "integrating"
	RunStateIntegrated                  RunState = "integrated"
	RunStateParked                      RunState = "parked"
	RunStateEscalated                   RunState = "escalated"
	RunStateFailed                      RunState = "failed"
	RunStateCancelled                   RunState = "cancelled"
	RunStateCompleted                   RunState = "completed"
)

// RunStates returns the closed vocabulary of Factory run states.
func RunStates() []RunState {
	return []RunState{
		RunStateQueued, RunStatePlanning, RunStateAwaitingPlanApproval, RunStateExecuting,
		RunStateVerifying, RunStateAwaitingIntegrationApproval, RunStateIntegrating,
		RunStateIntegrated, RunStateParked, RunStateEscalated, RunStateFailed, RunStateCancelled,
		RunStateCompleted,
	}
}

// ParseRunState validates a Factory run state string.
func ParseRunState(raw string) (RunState, error) {
	return parseEnum("run state", raw, RunStates()...)
}

// ContentTrust classifies how far a consumer may rely on retrieved text. Retrieved text is data and never an
// instruction, whatever its level. A person's review records provenance and does not promote the text.
type ContentTrust string

// ContentTrust values define the closed set of trust levels. The schemas decoders return only the first two.
// The consuming boundary assigns ContentTrustOperatorAuthored from an authenticated operator source, and a
// document never claims it for itself.
const (
	ContentTrustUntrusted         ContentTrust = "untrusted"
	ContentTrustReviewedUntrusted ContentTrust = "reviewed_untrusted"
	ContentTrustOperatorAuthored  ContentTrust = "operator_authored"
)

// ParseContentTrust validates a content trust string.
func ParseContentTrust(raw string) (ContentTrust, error) {
	return parseEnum("content trust", raw,
		ContentTrustUntrusted, ContentTrustReviewedUntrusted, ContentTrustOperatorAuthored,
	)
}

// DecisionGate identifies which Factory gate a decision governs.
type DecisionGate string

// DecisionGate values define the closed set of Factory gates.
const (
	DecisionGatePlan        DecisionGate = "plan"
	DecisionGateAction      DecisionGate = "action"
	DecisionGateIntegration DecisionGate = "integration"
)

// ParseDecisionGate validates a Factory decision gate string.
func ParseDecisionGate(raw string) (DecisionGate, error) {
	return parseEnum("decision gate", raw, DecisionGatePlan, DecisionGateAction, DecisionGateIntegration)
}

// DecisionOutcome names the result of an authoritative gate decision.
type DecisionOutcome string

// DecisionOutcome values define the closed set of gate outcomes.
const (
	DecisionOutcomeApproved           DecisionOutcome = "approved"
	DecisionOutcomeRejected           DecisionOutcome = "rejected"
	DecisionOutcomeAmendmentRequested DecisionOutcome = "amendment_requested"
)

// ParseDecisionOutcome validates a Factory decision outcome string.
func ParseDecisionOutcome(raw string) (DecisionOutcome, error) {
	return parseEnum("decision outcome", raw,
		DecisionOutcomeApproved, DecisionOutcomeRejected, DecisionOutcomeAmendmentRequested,
	)
}

// ApprovalGrantState names the lifecycle state of a persisted approval grant.
type ApprovalGrantState string

// ApprovalGrantState values define the closed set of approval grant states.
const (
	ApprovalGrantPending  ApprovalGrantState = "pending"
	ApprovalGrantApproved ApprovalGrantState = "approved"
	ApprovalGrantConsumed ApprovalGrantState = "consumed"
	ApprovalGrantRevoked  ApprovalGrantState = "revoked"
	ApprovalGrantExpired  ApprovalGrantState = "expired"
)

// ParseApprovalGrantState validates an approval grant state string.
func ParseApprovalGrantState(raw string) (ApprovalGrantState, error) {
	return parseEnum("approval grant state", raw,
		ApprovalGrantPending, ApprovalGrantApproved, ApprovalGrantConsumed,
		ApprovalGrantRevoked, ApprovalGrantExpired,
	)
}

// ActionKind classifies a governed action evaluated by security and workflow policy.
type ActionKind string

// ActionKind values define the closed set of Factory action kinds.
const (
	ActionKindRead      ActionKind = "read"
	ActionKindWrite     ActionKind = "write"
	ActionKindExecute   ActionKind = "execute"
	ActionKindGitWrite  ActionKind = "git_write"
	ActionKindDelegate  ActionKind = "delegate"
	ActionKindEgress    ActionKind = "egress"
	ActionKindIntegrate ActionKind = "integrate"
)

// ParseActionKind validates a Factory action kind string.
func ParseActionKind(raw string) (ActionKind, error) {
	return parseEnum("action kind", raw,
		ActionKindRead, ActionKindWrite, ActionKindExecute, ActionKindGitWrite,
		ActionKindDelegate, ActionKindEgress, ActionKindIntegrate,
	)
}

// PolicyNamespace identifies which policy layer owns a rule.
type PolicyNamespace string

// PolicyNamespace values define the closed set of policy namespaces.
const (
	PolicyNamespaceSecurity    PolicyNamespace = "security"
	PolicyNamespaceRepository  PolicyNamespace = "repository"
	PolicyNamespaceIntegration PolicyNamespace = "integration"
)

// ParsePolicyNamespace validates a Factory policy namespace string.
func ParsePolicyNamespace(raw string) (PolicyNamespace, error) {
	return parseEnum("policy namespace", raw,
		PolicyNamespaceSecurity, PolicyNamespaceRepository, PolicyNamespaceIntegration,
	)
}

// PolicyOutcome names the result of evaluating a policy rule.
type PolicyOutcome string

// PolicyOutcome values define the closed set of policy outcomes.
const (
	PolicyOutcomeDeny  PolicyOutcome = "deny"
	PolicyOutcomeAsk   PolicyOutcome = "ask"
	PolicyOutcomeAllow PolicyOutcome = "allow"
)

// ParsePolicyOutcome validates a Factory policy outcome string.
func ParsePolicyOutcome(raw string) (PolicyOutcome, error) {
	return parseEnum("policy outcome", raw, PolicyOutcomeDeny, PolicyOutcomeAsk, PolicyOutcomeAllow)
}

// EffectKind classifies an external or persistent side effect.
type EffectKind string

// EffectKind values define the closed set of Factory effect kinds.
const (
	EffectKindMerge            EffectKind = "merge"
	EffectKindBranchDelete     EffectKind = "branch_delete"
	EffectKindArtifactWrite    EffectKind = "artifact_write"
	EffectKindRefUpdate        EffectKind = "ref_update"
	EffectKindExternalDispatch EffectKind = "external_dispatch"
)

// ParseEffectKind validates a Factory effect kind string.
func ParseEffectKind(raw string) (EffectKind, error) {
	return parseEnum("effect kind", raw,
		EffectKindMerge, EffectKindBranchDelete, EffectKindArtifactWrite,
		EffectKindRefUpdate, EffectKindExternalDispatch,
	)
}

// EffectStatus names the observed execution state of a recorded effect.
type EffectStatus string

// EffectStatus values define the closed set of effect statuses.
const (
	EffectStatusIntended       EffectStatus = "intended"
	EffectStatusSucceeded      EffectStatus = "succeeded"
	EffectStatusFailed         EffectStatus = "failed"
	EffectStatusOutcomeUnknown EffectStatus = "outcome_unknown"
)

// ParseEffectStatus validates a Factory effect status string.
func ParseEffectStatus(raw string) (EffectStatus, error) {
	return parseEnum("effect status", raw,
		EffectStatusIntended, EffectStatusSucceeded, EffectStatusFailed, EffectStatusOutcomeUnknown,
	)
}

// EvidenceCheckKind classifies how an acceptance criterion was verified.
type EvidenceCheckKind string

// EvidenceCheckKind values define the closed set of evidence check kinds.
const (
	EvidenceCheckExecutable      EvidenceCheckKind = "executable"
	EvidenceCheckHoldoutScenario EvidenceCheckKind = "holdout_scenario"
	EvidenceCheckJudged          EvidenceCheckKind = "judged"
)

// ParseEvidenceCheckKind validates an evidence check kind string.
func ParseEvidenceCheckKind(raw string) (EvidenceCheckKind, error) {
	return parseEnum("evidence check kind", raw,
		EvidenceCheckExecutable, EvidenceCheckHoldoutScenario, EvidenceCheckJudged,
	)
}

// CriterionVisibility states whether the implementing agent may read a criterion.
type CriterionVisibility string

// CriterionVisibility values define the closed set of visibility levels.
const (
	CriterionVisibilityVisible CriterionVisibility = "visible"
	CriterionVisibilityHidden  CriterionVisibility = "hidden"
)

// ParseCriterionVisibility validates a criterion visibility string.
func ParseCriterionVisibility(raw string) (CriterionVisibility, error) {
	return parseEnum("criterion visibility", raw, CriterionVisibilityVisible, CriterionVisibilityHidden)
}

// EscalationKind classifies why a run paused for human intervention.
type EscalationKind string

// EscalationKind values define the closed set of escalation kinds.
const (
	EscalationKindAccessDenied      EscalationKind = "access_denied"
	EscalationKindBudgetExceeded    EscalationKind = "budget_exceeded"
	EscalationKindFixLimit          EscalationKind = "fix_limit"
	EscalationKindTamperDetected    EscalationKind = "tamper_detected"
	EscalationKindApprovalRequired  EscalationKind = "approval_required"
	EscalationKindOutcomeUnknown    EscalationKind = "outcome_unknown"
	EscalationKindBlocked           EscalationKind = "blocked"
	EscalationKindInterviewRequired EscalationKind = "interview_required"
	EscalationKindCriticLimit       EscalationKind = "critic_limit"
)

// ParseEscalationKind validates a Factory escalation kind string.
func ParseEscalationKind(raw string) (EscalationKind, error) {
	return parseEnum("escalation kind", raw,
		EscalationKindAccessDenied, EscalationKindBudgetExceeded, EscalationKindFixLimit,
		EscalationKindTamperDetected, EscalationKindApprovalRequired,
		EscalationKindOutcomeUnknown, EscalationKindBlocked, EscalationKindInterviewRequired, EscalationKindCriticLimit,
	)
}

// RequiresPlanning reports whether the cause can park only a run in Planning.
func (kind EscalationKind) RequiresPlanning() bool {
	return kind == EscalationKindInterviewRequired || kind == EscalationKindCriticLimit
}

// DeliverableKind classifies the result requested for a Factory run.
type DeliverableKind string

// DeliverableKind values define the closed set of run deliverables.
const (
	DeliverableCodeChange    DeliverableKind = "code_change"
	DeliverableSpecification DeliverableKind = "specification"
	DeliverableBrief         DeliverableKind = "brief"
	DeliverablePlan          DeliverableKind = "plan"
	DeliverableInvestigation DeliverableKind = "investigation"
)

// ParseDeliverableKind validates a Factory deliverable kind.
func ParseDeliverableKind(raw string) (DeliverableKind, error) {
	return parseEnum("deliverable kind", raw,
		DeliverableCodeChange, DeliverableSpecification, DeliverableBrief, DeliverablePlan, DeliverableInvestigation,
	)
}

// IngressSourceKind classifies the category of the source that produced a Factory request.
type IngressSourceKind string

// IngressSourceKind values define the closed set of ingress source categories.
const (
	IngressLocal         IngressSourceKind = "local"
	IngressCommunication IngressSourceKind = "communication"
	IngressTracker       IngressSourceKind = "tracker"
	IngressAgentProtocol IngressSourceKind = "agent_protocol"
)

// ParseIngressSourceKind validates an ingress source kind.
func ParseIngressSourceKind(raw string) (IngressSourceKind, error) {
	return parseEnum("ingress source kind", raw,
		IngressLocal, IngressCommunication, IngressTracker, IngressAgentProtocol,
	)
}
