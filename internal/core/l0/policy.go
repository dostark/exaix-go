package l0

import (
	"errors"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// DeploymentProfile names how much a deployment shares between people.
type DeploymentProfile string

// DeploymentProfile values are the closed set of deployment profiles.
const (
	DeploymentProfileSolo      DeploymentProfile = "solo"
	DeploymentProfileShared    DeploymentProfile = "shared"
	DeploymentProfileRegulated DeploymentProfile = "regulated"
)

// EvalOutcome is the result of a policy evaluation.
type EvalOutcome string

// EvalOutcome values are the closed set of evaluation outcomes.
const (
	EvalOutcomeDenied           EvalOutcome = "denied"
	EvalOutcomeApprovalRequired EvalOutcome = "approval_required"
	EvalOutcomeApproved         EvalOutcome = "approved"
)

// Causes that a security event carries. They name the first check that decided the outcome.
const (
	causeBindingMismatch    = "authority binding does not match its envelope"
	causeIncomplete         = "authority, resource or action is empty or not registered"
	causeCrossTenant        = "resource belongs to another tenant"
	causeStaleGeneration    = "resource generation is stale"
	causePolicyRevision     = "policy revision does not match the authority"
	causeOutsideDelegation  = "request is outside the delegated authority"
	causePatternInvalid     = "policy rule resource pattern is invalid"
	causePolicyDeny         = "policy denies the action"
	causePolicyDefaultDeny  = "policy default denies the action"
	causePolicyInvalid      = "policy default outcome is not valid"
	causePolicyDefaultAllow = "policy default outcome allow is not permitted"
	causeUnknownGate        = "decision gate is not known"
	causeUnknownProfile     = "deployment profile is not known"
	causeAskNeedsHuman      = "policy asks for a human approval"
	causePrivilegedHuman    = "a privileged effect needs an explicit human grant"
	causePlanNeedsHuman     = "plan approval needs a human, an opt in and a critic review"
	causeIntegrationHuman   = "integration needs an independent human approver"
	causeApproved           = "policy and approvals permit the action"
	unboundReference        = "unbound"
)

// VerifiedAuthority is the authority of a caller after the daemon verified it. The raw envelope is the signed
// text. The binding record holds the digest that the raw envelope must match.
type VerifiedAuthority struct {
	ImmediatePrincipal         leaf.SubjectID
	OriginatingPrincipal       schemas.Field[leaf.SubjectID]
	TenantID                   leaf.TenantID
	DelegatedActions           []leaf.ActionKind
	DelegatedResources         []leaf.ResourceID
	BindingRecord              schemas.AuthorityBindingRecord
	RawAuthorityEnvelope       []byte
	ExpectedResourceGeneration uint64
	ObservedResourceGeneration uint64
	ExpectedPolicyRevision     string
}

// PolicyEvalInput is everything that EvaluatePolicy needs. It reads no clock and no file.
type PolicyEvalInput struct {
	Authority            VerifiedAuthority
	Action               leaf.ActionKind
	ResourceID           leaf.ResourceID
	ResourceTenantID     leaf.TenantID
	RegisteredActions    map[leaf.ActionKind]bool
	Policy               schemas.Policy
	DecisionRef          leaf.DecisionID
	EffectRef            schemas.Field[leaf.EffectID]
	Profile              DeploymentProfile
	PlanAutoApproveOptIn bool
	CriticReviewPassed   bool
	Gate                 leaf.DecisionGate
	RunRequester         leaf.SubjectID
	Approver             schemas.Field[schemas.DecisionApprover]
}

// PolicyEvalResult is the outcome of an evaluation and the security event that records it.
type PolicyEvalResult struct {
	Outcome EvalOutcome
	Event   schemas.SecurityEvent
}

// MatchResourcePattern matches a resource against a policy rule pattern. A pattern is an exact resource,
// the text "*", or a prefix of whole segments and "/*". Matching is case sensitive. An empty text, an empty
// or ".." segment, a NUL byte or a misplaced wildcard is an error.
func MatchResourcePattern(pattern, resource string) (bool, error) {
	if err := checkResourceText(resource, false); err != nil {
		return false, err
	}
	if err := checkResourceText(pattern, true); err != nil {
		return false, err
	}
	switch {
	case pattern == "*":
		return true, nil
	case strings.HasSuffix(pattern, "/*"):
		return strings.HasPrefix(resource, strings.TrimSuffix(pattern, "*")), nil
	}
	return pattern == resource, nil
}

var errInvalidResourceText = errors.New("invalid resource text")

func checkResourceText(text string, isPattern bool) error {
	if text == "" || strings.ContainsRune(text, 0) {
		return errInvalidResourceText
	}
	body := text
	if isPattern {
		if text == "*" {
			return nil
		}
		if prefix, found := strings.CutSuffix(text, "/*"); found {
			body = prefix
		}
		if strings.Contains(body, "*") {
			return errInvalidResourceText
		}
	}
	for segment := range strings.SplitSeq(body, "/") {
		if segment == "" || segment == ".." {
			return errInvalidResourceText
		}
	}
	return nil
}

func isPrivilegedAction(action leaf.ActionKind) bool {
	switch action {
	case leaf.ActionKindGitWrite, leaf.ActionKindIntegrate, leaf.ActionKindEgress, leaf.ActionKindDelegate:
		return true
	case leaf.ActionKindRead, leaf.ActionKindWrite, leaf.ActionKindExecute:
	}
	return false
}

// authorityDenial returns the cause of the terminal denial, or an empty text when every authority check passes.
// No approval, critic review or retry can override it.
func authorityDenial(in PolicyEvalInput) string {
	matched, err := in.Authority.BindingRecord.MatchesEnvelope(in.Authority.RawAuthorityEnvelope)
	if err != nil || !matched {
		return causeBindingMismatch
	}
	if in.Authority.ImmediatePrincipal == "" || in.Authority.TenantID == "" || in.ResourceID == "" ||
		in.Action == "" || !in.RegisteredActions[in.Action] {
		return causeIncomplete
	}
	if in.Authority.TenantID != in.ResourceTenantID {
		return causeCrossTenant
	}
	return bindingStateDenial(in)
}

// bindingStateDenial checks the generation, the policy revision and the delegation of the authority.
func bindingStateDenial(in PolicyEvalInput) string {
	if in.Authority.ObservedResourceGeneration != in.Authority.ExpectedResourceGeneration {
		return causeStaleGeneration
	}
	if in.Policy.PolicyID == "" || in.Authority.ExpectedPolicyRevision == "" ||
		in.Authority.ExpectedPolicyRevision != string(in.Policy.Digest) {
		return causePolicyRevision
	}
	if in.Authority.OriginatingPrincipal.IsSet() &&
		(!slices.Contains(in.Authority.DelegatedActions, in.Action) ||
			!slices.Contains(in.Authority.DelegatedResources, in.ResourceID)) {
		return causeOutsideDelegation
	}
	return ""
}

// policyDecision applies the rules of every namespace. A deny rule beats an ask rule, an ask rule beats an allow
// rule, and the default outcome covers a request that no rule matches. The second result is a cause for a denial.
func policyDecision(in PolicyEvalInput) (outcome leaf.PolicyOutcome, cause string) {
	var matchedAsk, matchedAllow bool
	for _, rule := range in.Policy.Rules {
		if rule.Action != in.Action {
			continue
		}
		matched, err := MatchResourcePattern(rule.Resource, string(in.ResourceID))
		if err != nil {
			return leaf.PolicyOutcomeDeny, causePatternInvalid
		}
		if !matched {
			continue
		}
		switch rule.Outcome {
		case leaf.PolicyOutcomeDeny:
			return leaf.PolicyOutcomeDeny, causePolicyDeny
		case leaf.PolicyOutcomeAsk:
			matchedAsk = true
		case leaf.PolicyOutcomeAllow:
			matchedAllow = true
		default:
			return leaf.PolicyOutcomeDeny, causePolicyInvalid
		}
	}
	switch {
	case matchedAsk:
		return leaf.PolicyOutcomeAsk, causeAskNeedsHuman
	case matchedAllow:
		return leaf.PolicyOutcomeAllow, causeApproved
	}
	switch in.Policy.DefaultOutcome {
	case leaf.PolicyOutcomeDeny:
		return leaf.PolicyOutcomeDeny, causePolicyDefaultDeny
	case leaf.PolicyOutcomeAsk:
		return leaf.PolicyOutcomeAsk, causeAskNeedsHuman
	case leaf.PolicyOutcomeAllow:
		return leaf.PolicyOutcomeDeny, causePolicyDefaultAllow
	}
	return leaf.PolicyOutcomeDeny, causePolicyInvalid
}

func hasPersonApprover(in PolicyEvalInput) bool {
	return in.Approver.IsSet() && in.Approver.Value.Kind == schemas.ApproverKindPerson &&
		in.Approver.Value.SubjectID != ""
}

func hasIndependentApprover(in PolicyEvalInput) bool {
	return hasPersonApprover(in) && in.RunRequester != "" && in.Approver.Value.SubjectID != in.RunRequester
}

// gateDecision applies the F3, SEC-05 and SEC-07 rules to an action that the policy did not deny.
func gateDecision(in PolicyEvalInput, base leaf.PolicyOutcome) (outcome EvalOutcome, cause string) {
	switch in.Gate {
	case leaf.DecisionGatePlan, leaf.DecisionGateAction, leaf.DecisionGateIntegration:
	default:
		return EvalOutcomeDenied, causeUnknownGate
	}
	switch in.Profile {
	case DeploymentProfileSolo, DeploymentProfileShared, DeploymentProfileRegulated:
	default:
		return EvalOutcomeDenied, causeUnknownProfile
	}
	privileged := isPrivilegedAction(in.Action)
	switch {
	case in.Gate == leaf.DecisionGateIntegration:
		return requireApprover(hasIndependentApprover(in), causeIntegrationHuman)
	case in.Gate == leaf.DecisionGatePlan && (privileged || !in.PlanAutoApproveOptIn || !in.CriticReviewPassed):
		return requireApprover(hasPersonApprover(in), causePlanNeedsHuman)
	case base == leaf.PolicyOutcomeAsk:
		return requireApprover(hasPersonApprover(in), causeAskNeedsHuman)
	case privileged && in.Profile != DeploymentProfileSolo:
		return requireApprover(hasPersonApprover(in), causePrivilegedHuman)
	}
	return EvalOutcomeApproved, causeApproved
}

func requireApprover(satisfied bool, cause string) (outcome EvalOutcome, reason string) {
	if satisfied {
		return EvalOutcomeApproved, causeApproved
	}
	return EvalOutcomeApprovalRequired, cause
}

func securityOutcomeOf(outcome EvalOutcome) schemas.SecurityOutcome {
	switch outcome {
	case EvalOutcomeApproved:
		return schemas.SecurityOutcomeApproved
	case EvalOutcomeApprovalRequired:
		return schemas.SecurityOutcomeApprovalRequired
	case EvalOutcomeDenied:
	}
	return schemas.SecurityOutcomeDenied
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return unboundReference
}

// evalResult builds the result and its security event. A missing reference becomes the text "unbound", so
// every event validates under the schema.
func evalResult(in PolicyEvalInput, outcome EvalOutcome, cause string) PolicyEvalResult {
	return PolicyEvalResult{
		Outcome: outcome,
		Event: schemas.SecurityEvent{
			Version:        1,
			DecisionRef:    leaf.DecisionID(firstNonEmpty(string(in.DecisionRef))),
			EffectRef:      in.EffectRef,
			PolicyRevision: firstNonEmpty(in.Authority.ExpectedPolicyRevision, string(in.Policy.Digest)),
			Outcome:        securityOutcomeOf(outcome),
			Cause:          cause,
		},
	}
}

// EvaluatePolicy decides whether an action may run. Stage 1 is the terminal authority denial. Stage 2 applies the
// policy rules of every namespace. Stage 3 applies the gate and deployment profile rules. Every path returns a
// security event, and a failed check never falls through to a permit.
func EvaluatePolicy(in PolicyEvalInput) PolicyEvalResult {
	if cause := authorityDenial(in); cause != "" {
		return evalResult(in, EvalOutcomeDenied, cause)
	}
	base, cause := policyDecision(in)
	if base == leaf.PolicyOutcomeDeny {
		return evalResult(in, EvalOutcomeDenied, cause)
	}
	outcome, cause := gateDecision(in, base)
	return evalResult(in, outcome, cause)
}
