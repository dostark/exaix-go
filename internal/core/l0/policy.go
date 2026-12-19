package l0

import (
	"errors"
	"slices"
	"strings"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
	"github.com/dostark/exaix-go/internal/verified/policy/PolicyImpl"
	"github.com/dostark/exaix-go/internal/verified/policy/PolicyModel"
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

type policyFacts struct {
	authorityCause   string
	ruleCause        string
	matchedAsk       bool
	matchedAllow     bool
	defaultDenyCause string
	baseAsk          bool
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

// dafnyPolicyAuthority computes the authority facts in the existing check order and returns the first denial cause.
func dafnyPolicyAuthority(in PolicyEvalInput) (authority PolicyModel.Authority, cause string) {
	matched, err := in.Authority.BindingRecord.MatchesEnvelope(in.Authority.RawAuthorityEnvelope)
	bindingMatches := err == nil && matched
	complete := policyAuthorityComplete(in)
	sameTenant := in.Authority.TenantID == in.ResourceTenantID
	freshGeneration := in.Authority.ObservedResourceGeneration == in.Authority.ExpectedResourceGeneration
	revisionMatches := policyRevisionMatches(in)
	delegated := policyDelegationSatisfied(in)
	switch {
	case !bindingMatches:
		cause = causeBindingMismatch
	case !complete:
		cause = causeIncomplete
	case !sameTenant:
		cause = causeCrossTenant
	case !freshGeneration:
		cause = causeStaleGeneration
	case !revisionMatches:
		cause = causePolicyRevision
	case !delegated:
		cause = causeOutsideDelegation
	}
	authority = PolicyModel.Companion_Authority_.Create_Authority_(
		bindingMatches, complete, sameTenant, freshGeneration, revisionMatches, delegated,
	)
	return authority, cause
}

type policyRuleEffect struct {
	cause        string
	matchedAsk   bool
	matchedAllow bool
}

func dafnyPolicyRuleFacts(in PolicyEvalInput, rule schemas.PolicyRule) (PolicyModel.Rule, policyRuleEffect) {
	denyOutcome := PolicyModel.Companion_Outcome_.Create_DenyRule_()
	if rule.Action != in.Action {
		return PolicyModel.Companion_Rule_.Create_Rule_(false, false, false, denyOutcome), policyRuleEffect{}
	}
	matched, err := MatchResourcePattern(rule.Resource, string(in.ResourceID))
	if err != nil {
		return PolicyModel.Companion_Rule_.Create_Rule_(true, true, false, denyOutcome),
			policyRuleEffect{cause: causePatternInvalid}
	}
	if !matched {
		return PolicyModel.Companion_Rule_.Create_Rule_(true, false, false, denyOutcome), policyRuleEffect{}
	}
	switch rule.Outcome {
	case leaf.PolicyOutcomeDeny:
		return PolicyModel.Companion_Rule_.Create_Rule_(true, false, true, denyOutcome),
			policyRuleEffect{cause: causePolicyDeny}
	case leaf.PolicyOutcomeAsk:
		return PolicyModel.Companion_Rule_.Create_Rule_(
			true, false, true, PolicyModel.Companion_Outcome_.Create_AskRule_(),
		), policyRuleEffect{matchedAsk: true}
	case leaf.PolicyOutcomeAllow:
		return PolicyModel.Companion_Rule_.Create_Rule_(
			true, false, true, PolicyModel.Companion_Outcome_.Create_AllowRule_(),
		), policyRuleEffect{matchedAllow: true}
	default:
		return PolicyModel.Companion_Rule_.Create_Rule_(true, true, true, denyOutcome),
			policyRuleEffect{cause: causePolicyInvalid}
	}
}

// dafnyPolicyRules maps ordered rule facts to the closed model outcome type and records the first immediate cause.
func dafnyPolicyRules(in PolicyEvalInput) ([]any, policyFacts) {
	rules := make([]any, 0, len(in.Policy.Rules))
	var facts policyFacts
	for _, rule := range in.Policy.Rules {
		modelRule, effect := dafnyPolicyRuleFacts(in, rule)
		rules = append(rules, modelRule)
		if facts.ruleCause == "" && effect.cause != "" {
			facts.ruleCause = effect.cause
		}
		facts.matchedAsk = facts.matchedAsk || effect.matchedAsk
		facts.matchedAllow = facts.matchedAllow || effect.matchedAllow
	}
	return rules, facts
}

func dafnyPolicyDefault(outcome leaf.PolicyOutcome) PolicyModel.Outcome {
	switch outcome {
	case leaf.PolicyOutcomeDeny:
		return PolicyModel.Companion_Outcome_.Create_DenyRule_()
	case leaf.PolicyOutcomeAsk:
		return PolicyModel.Companion_Outcome_.Create_AskRule_()
	case leaf.PolicyOutcomeAllow:
		return PolicyModel.Companion_Outcome_.Create_AllowRule_()
	default:
		return PolicyModel.Companion_Outcome_.Create_DenyRule_()
	}
}

func dafnyPolicyGate(gate leaf.DecisionGate) PolicyModel.Gate {
	switch gate {
	case leaf.DecisionGatePlan:
		return PolicyModel.Companion_Gate_.Create_PlanGate_()
	case leaf.DecisionGateAction:
		return PolicyModel.Companion_Gate_.Create_ActionGate_()
	case leaf.DecisionGateIntegration:
		return PolicyModel.Companion_Gate_.Create_IntegrationGate_()
	default:
		return PolicyModel.Companion_Gate_.Create_UnknownGate_()
	}
}

func dafnyPolicyProfile(profile DeploymentProfile) PolicyModel.Profile {
	switch profile {
	case DeploymentProfileSolo:
		return PolicyModel.Companion_Profile_.Create_Solo_()
	case DeploymentProfileShared:
		return PolicyModel.Companion_Profile_.Create_Shared_()
	case DeploymentProfileRegulated:
		return PolicyModel.Companion_Profile_.Create_Regulated_()
	default:
		return PolicyModel.Companion_Profile_.Create_UnknownProfile_()
	}
}

func dafnyPolicyApprover(in PolicyEvalInput) (PolicyModel.Approver, error) {
	if !in.Approver.IsSet() {
		return PolicyModel.Companion_Approver_.Create_Approver_(
			PolicyModel.Companion_ApproverKind_.Create_NoApprover_(), _dafny.UnicodeSeqOfUtf8Bytes(""),
		), nil
	}
	subject, err := dafnyText("approver subject", string(in.Approver.Value.SubjectID))
	if err != nil {
		return PolicyModel.Approver{}, err
	}
	kind := PolicyModel.Companion_ApproverKind_.Create_PolicyApprover_()
	if in.Approver.Value.Kind == schemas.ApproverKindPerson {
		kind = PolicyModel.Companion_ApproverKind_.Create_Person_()
	}
	return PolicyModel.Companion_Approver_.Create_Approver_(kind, subject), nil
}

// policyModelInput builds the model input and the concrete facts used to select the existing cause strings.
func policyModelInput(in PolicyEvalInput) (PolicyModel.Input, policyFacts, error) {
	requester, err := dafnyText("run requester", string(in.RunRequester))
	if err != nil {
		return PolicyModel.Input{}, policyFacts{}, err
	}
	approver, err := dafnyPolicyApprover(in)
	if err != nil {
		return PolicyModel.Input{}, policyFacts{}, err
	}
	authority, authorityCause := dafnyPolicyAuthority(in)
	rules, facts := dafnyPolicyRules(in)
	facts.authorityCause = authorityCause
	defaultOutcome := dafnyPolicyDefault(in.Policy.DefaultOutcome)
	if facts.ruleCause == "" && !facts.matchedAsk && !facts.matchedAllow {
		switch in.Policy.DefaultOutcome {
		case leaf.PolicyOutcomeDeny:
			facts.defaultDenyCause = causePolicyDefaultDeny
		case leaf.PolicyOutcomeAllow:
			facts.defaultDenyCause = causePolicyDefaultAllow
		case leaf.PolicyOutcomeAsk:
		default:
			facts.defaultDenyCause = causePolicyInvalid
		}
	}
	if facts.ruleCause == "" {
		if facts.matchedAsk || (!facts.matchedAllow && in.Policy.DefaultOutcome == leaf.PolicyOutcomeAsk) {
			facts.baseAsk = true
		}
	}
	input := PolicyModel.Companion_Input_.Create_Input_(
		authority,
		PolicyModel.Companion_Policy_.Create_Policy_(_dafny.SeqOf(rules...), defaultOutcome),
		dafnyPolicyGate(in.Gate),
		dafnyPolicyProfile(in.Profile),
		isPrivilegedAction(in.Action),
		in.PlanAutoApproveOptIn,
		in.CriticReviewPassed,
		requester,
		approver,
	)
	return input, facts, nil
}

func policyDeniedCause(in PolicyEvalInput, facts policyFacts) string {
	if facts.authorityCause != "" {
		return facts.authorityCause
	}
	if facts.ruleCause != "" {
		return facts.ruleCause
	}
	if facts.defaultDenyCause != "" {
		return facts.defaultDenyCause
	}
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
	return causePolicyInvalid
}

func policyApprovalRequiredCause(in PolicyEvalInput, facts policyFacts) string {
	privileged := isPrivilegedAction(in.Action)
	if in.Gate == leaf.DecisionGateIntegration {
		return causeIntegrationHuman
	}
	if in.Gate == leaf.DecisionGatePlan &&
		(privileged || !in.PlanAutoApproveOptIn || !in.CriticReviewPassed) {
		return causePlanNeedsHuman
	}
	if facts.baseAsk {
		return causeAskNeedsHuman
	}
	if privileged && in.Profile != DeploymentProfileSolo {
		return causePrivilegedHuman
	}
	return causePolicyInvalid
}

func policyResultCause(in PolicyEvalInput, facts policyFacts, outcome EvalOutcome) string {
	switch outcome {
	case EvalOutcomeDenied:
		return policyDeniedCause(in, facts)
	case EvalOutcomeApprovalRequired:
		return policyApprovalRequiredCause(in, facts)
	case EvalOutcomeApproved:
		return causeApproved
	}
	return causePolicyInvalid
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

// EvaluatePolicy decides whether an action may run through the verified policy core. Stage 1 is the terminal
// authority denial. Stage 2 applies the policy rules of every namespace. Stage 3 applies the gate and deployment
// profile rules. Every path returns a security event, and a failed check never falls through to a permit.
func EvaluatePolicy(in PolicyEvalInput) PolicyEvalResult {
	input, facts, err := policyModelInput(in)
	if err != nil {
		return evalResult(in, EvalOutcomeDenied, causePolicyInvalidUTF8)
	}
	result := PolicyImpl.Companion_Default___.Decide(input)
	outcome := EvalOutcomeDenied
	switch {
	case result.Is_Approved():
		outcome = EvalOutcomeApproved
	case result.Is_ApprovalRequired():
		outcome = EvalOutcomeApprovalRequired
	case result.Is_Denied():
	default:
		return evalResult(in, EvalOutcomeDenied, causePolicyInvalid)
	}
	return evalResult(in, outcome, policyResultCause(in, facts, outcome))
}
