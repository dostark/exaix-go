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
	causePolicyInvalidUTF8  = "policy input contains invalid UTF-8"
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

func policyAuthorityComplete(in PolicyEvalInput) bool {
	return in.Authority.ImmediatePrincipal != "" &&
		in.Authority.TenantID != "" &&
		in.ResourceID != "" &&
		in.Action != "" &&
		in.RegisteredActions[in.Action]
}

func policyRevisionMatches(in PolicyEvalInput) bool {
	return in.Policy.PolicyID != "" &&
		in.Authority.ExpectedPolicyRevision != "" &&
		in.Authority.ExpectedPolicyRevision == string(in.Policy.Digest)
}

func policyDelegationSatisfied(in PolicyEvalInput) bool {
	if !in.Authority.OriginatingPrincipal.IsSet() {
		return true
	}
	return slices.Contains(in.Authority.DelegatedActions, in.Action) &&
		slices.Contains(in.Authority.DelegatedResources, in.ResourceID)
}

func policyAuthorityCause(in PolicyEvalInput) string {
	matched, err := in.Authority.BindingRecord.MatchesEnvelope(in.Authority.RawAuthorityEnvelope)
	switch {
	case err != nil || !matched:
		return causeBindingMismatch
	case !policyAuthorityComplete(in):
		return causeIncomplete
	case in.Authority.TenantID != in.ResourceTenantID:
		return causeCrossTenant
	case in.Authority.ObservedResourceGeneration != in.Authority.ExpectedResourceGeneration:
		return causeStaleGeneration
	case !policyRevisionMatches(in):
		return causePolicyRevision
	case !policyDelegationSatisfied(in):
		return causeOutsideDelegation
	}
	return ""
}

func scanPolicyRules(in PolicyEvalInput) (denyCause string, baseAsk bool) {
	var matchedAsk, matchedAllow bool
	for _, rule := range in.Policy.Rules {
		if rule.Action != in.Action {
			continue
		}
		matched, err := MatchResourcePattern(rule.Resource, string(in.ResourceID))
		if err != nil {
			return causePatternInvalid, false
		}
		if !matched {
			continue
		}
		switch rule.Outcome {
		case leaf.PolicyOutcomeDeny:
			return causePolicyDeny, false
		case leaf.PolicyOutcomeAsk:
			matchedAsk = true
		case leaf.PolicyOutcomeAllow:
			matchedAllow = true
		default:
			return causePolicyInvalid, false
		}
	}
	if matchedAsk {
		return "", true
	}
	if matchedAllow {
		return "", false
	}
	switch in.Policy.DefaultOutcome {
	case leaf.PolicyOutcomeAsk:
		return "", true
	case leaf.PolicyOutcomeDeny:
		return causePolicyDefaultDeny, false
	case leaf.PolicyOutcomeAllow:
		return causePolicyDefaultAllow, false
	default:
		return causePolicyInvalid, false
	}
}

func hasHumanApprover(in PolicyEvalInput) bool {
	return in.Approver.IsSet() &&
		in.Approver.Value.Kind == schemas.ApproverKindPerson &&
		in.Approver.Value.SubjectID != ""
}

func policyGateAndProfileValid(in PolicyEvalInput) string {
	switch in.Gate {
	case leaf.DecisionGatePlan, leaf.DecisionGateAction, leaf.DecisionGateIntegration:
	default:
		return causeUnknownGate
	}
	switch in.Profile {
	case DeploymentProfileSolo, DeploymentProfileShared, DeploymentProfileRegulated:
	default:
		return causeUnknownProfile
	}
	return ""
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

// EvaluatePolicy decides whether an action may run. Stage 1 is the terminal authority denial.
// Stage 2 applies the policy rules of every namespace. Stage 3 applies the gate and deployment
// profile rules. Every path returns a security event, and a failed check never falls through to a permit.
func EvaluatePolicy(in PolicyEvalInput) PolicyEvalResult {
	if err := checkUTF8("run requester", string(in.RunRequester)); err != nil {
		return evalResult(in, EvalOutcomeDenied, causePolicyInvalidUTF8)
	}
	if in.Approver.IsSet() {
		if err := checkUTF8("approver subject", string(in.Approver.Value.SubjectID)); err != nil {
			return evalResult(in, EvalOutcomeDenied, causePolicyInvalidUTF8)
		}
	}
	if cause := policyAuthorityCause(in); cause != "" {
		return evalResult(in, EvalOutcomeDenied, cause)
	}
	denyCause, baseAsk := scanPolicyRules(in)
	if denyCause != "" {
		return evalResult(in, EvalOutcomeDenied, denyCause)
	}
	if cause := policyGateAndProfileValid(in); cause != "" {
		return evalResult(in, EvalOutcomeDenied, cause)
	}
	return evaluatePolicyGate(in, baseAsk)
}

func requireHumanApproval(in PolicyEvalInput, human bool, cause string) PolicyEvalResult {
	if human {
		return evalResult(in, EvalOutcomeApproved, causeApproved)
	}
	return evalResult(in, EvalOutcomeApprovalRequired, cause)
}

func evaluatePolicyGate(in PolicyEvalInput, baseAsk bool) PolicyEvalResult {
	privileged := isPrivilegedAction(in.Action)
	human := hasHumanApprover(in)
	if in.Gate == leaf.DecisionGateIntegration {
		distinctHuman := human && in.RunRequester != "" && in.Approver.Value.SubjectID != in.RunRequester
		return requireHumanApproval(in, distinctHuman, causeIntegrationHuman)
	}
	if in.Gate == leaf.DecisionGatePlan &&
		(privileged || !in.PlanAutoApproveOptIn || !in.CriticReviewPassed) {
		return requireHumanApproval(in, human, causePlanNeedsHuman)
	}
	if baseAsk {
		return requireHumanApproval(in, human, causeAskNeedsHuman)
	}
	if privileged && in.Profile != DeploymentProfileSolo {
		return requireHumanApproval(in, human, causePrivilegedHuman)
	}
	return evalResult(in, EvalOutcomeApproved, causeApproved)
}
