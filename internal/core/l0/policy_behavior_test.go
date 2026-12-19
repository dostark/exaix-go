package l0

import (
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func invalidUTF8Text() string {
	return string([]byte{0xff, 0xfe})
}

func TestPolicyRefusesInvalidUTF8(t *testing.T) {
	cases := map[string]func(*PolicyEvalInput){
		"requester": func(in *PolicyEvalInput) {
			in.RunRequester = leaf.SubjectID(invalidUTF8Text())
		},
		"approver subject": func(in *PolicyEvalInput) {
			in.Approver = schemas.Set(schemas.DecisionApprover{
				Kind: schemas.ApproverKindPerson, SubjectID: leaf.SubjectID(invalidUTF8Text()),
			})
		},
	}
	for name, change := range cases {
		input := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
		input.RunRequester = testRequester
		input.Approver = person(testApproverID)
		input.EffectRef = schemas.Set(leaf.EffectID("eff-1"))
		change(&input)
		got := EvaluatePolicy(input)
		if got.Outcome != EvalOutcomeDenied {
			t.Fatalf("%s: outcome = %q, want denied", name, got.Outcome)
		}
		if got.Event.Cause != causePolicyInvalidUTF8 {
			t.Fatalf("%s: cause = %q, want %q", name, got.Event.Cause, causePolicyInvalidUTF8)
		}
		if got.Event.Outcome != schemas.SecurityOutcomeDenied || got.Event.Version != 1 {
			t.Fatalf("%s: security event = %+v", name, got.Event)
		}
		if got.Event.DecisionRef != testDecisionRef || got.Event.PolicyRevision != string(testOtherDigest) {
			t.Fatalf("%s: event lost references: %+v", name, got.Event)
		}
		if !got.Event.EffectRef.IsSet() || got.Event.EffectRef.Value != "eff-1" {
			t.Fatalf("%s: event lost effect reference: %+v", name, got.Event)
		}
		requireValidSecurityEvent(t, got.Event)
	}
}

func TestPolicyRefusalOrderBlocksApprovalOnAuthorityDenial(t *testing.T) {
	base := func() PolicyEvalInput {
		input := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
		input.Gate = leaf.DecisionGateIntegration
		input.Approver = person(testApproverID)
		input.PlanAutoApproveOptIn, input.CriticReviewPassed = true, true
		return input
	}
	if got := EvaluatePolicy(base()); got.Outcome != EvalOutcomeApproved {
		t.Fatalf("authority base case = %+v, want approved", got)
	}
	cases := []struct {
		name  string
		cause string
		apply func(*PolicyEvalInput)
	}{
		{"binding mismatch", causeBindingMismatch, func(in *PolicyEvalInput) {
			in.Authority.RawAuthorityEnvelope = []byte(`{"schema_version":1`)
		}},
		{"empty principal", causeIncomplete, func(in *PolicyEvalInput) {
			in.Authority.ImmediatePrincipal = ""
		}},
		{"empty tenant", causeIncomplete, func(in *PolicyEvalInput) {
			in.Authority.TenantID = ""
		}},
		{"empty resource", causeIncomplete, func(in *PolicyEvalInput) { in.ResourceID = "" }},
		{"empty action", causeIncomplete, func(in *PolicyEvalInput) { in.Action = "" }},
		{"unregistered action", causeIncomplete, func(in *PolicyEvalInput) {
			in.RegisteredActions = map[leaf.ActionKind]bool{}
		}},
		{"cross tenant", causeCrossTenant, func(in *PolicyEvalInput) {
			in.ResourceTenantID = "tenant-2"
		}},
		{"stale generation", causeStaleGeneration, func(in *PolicyEvalInput) {
			in.Authority.ObservedResourceGeneration = 4
		}},
		{"policy revision mismatch", causePolicyRevision, func(in *PolicyEvalInput) {
			in.Authority.ExpectedPolicyRevision = string(testDigest)
		}},
		{"empty expected policy revision", causePolicyRevision, func(in *PolicyEvalInput) {
			in.Authority.ExpectedPolicyRevision = ""
		}},
		{"empty policy id", causePolicyRevision, func(in *PolicyEvalInput) {
			in.Policy.PolicyID = ""
		}},
		{"outside delegation", causeOutsideDelegation, func(in *PolicyEvalInput) {
			in.Authority.OriginatingPrincipal = schemas.Set(testRequester)
			in.Authority.DelegatedActions = nil
			in.Authority.DelegatedResources = nil
		}},
		{"delegated action only", causeOutsideDelegation, func(in *PolicyEvalInput) {
			in.Authority.OriginatingPrincipal = schemas.Set(testRequester)
			in.Authority.DelegatedActions = []leaf.ActionKind{leaf.ActionKindWrite}
		}},
		{"delegated resource only", causeOutsideDelegation, func(in *PolicyEvalInput) {
			in.Authority.OriginatingPrincipal = schemas.Set(testRequester)
			in.Authority.DelegatedResources = []leaf.ResourceID{testResource}
		}},
		{"unknown gate", causeUnknownGate, func(in *PolicyEvalInput) {
			in.Gate = "unregistered"
			in.Profile = "unregistered"
		}},
		{"unknown profile", causeUnknownProfile, func(in *PolicyEvalInput) {
			in.Profile = "unregistered"
			in.Gate = leaf.DecisionGateAction
		}},
	}
	for _, tc := range cases {
		input := base()
		tc.apply(&input)
		got := EvaluatePolicy(input)
		if got.Outcome != EvalOutcomeDenied || got.Event.Cause != tc.cause {
			t.Errorf("%s: got %q with cause %q, want denied with cause %q",
				tc.name, got.Outcome, got.Event.Cause, tc.cause)
		}
		if got.Event.Outcome != schemas.SecurityOutcomeDenied {
			t.Errorf("%s: security outcome = %q, want denied", tc.name, got.Event.Outcome)
		}
		requireValidSecurityEvent(t, got.Event)
	}
	delegated := base()
	delegated.Gate = leaf.DecisionGateAction
	delegated.Authority.OriginatingPrincipal = schemas.Set(testRequester)
	delegated.Authority.DelegatedActions = []leaf.ActionKind{leaf.ActionKindWrite}
	delegated.Authority.DelegatedResources = []leaf.ResourceID{testResource}
	requireOutcome(t, "inside both delegations", EvaluatePolicy(delegated), EvalOutcomeApproved)
	testPolicyApprovalRequiredCauses(t)
}

func testPolicyApprovalRequiredCauses(t *testing.T) {
	t.Helper()
	integration := func(approver schemas.Field[schemas.DecisionApprover]) PolicyEvalInput {
		input := testInput(t, allowRule(leaf.ActionKindIntegrate, "*"))
		input.Action = leaf.ActionKindIntegrate
		input.Gate = leaf.DecisionGateIntegration
		input.Approver = approver
		return input
	}
	plan := func(action leaf.ActionKind, optIn, critic bool) PolicyEvalInput {
		input := testInput(t, allowRule(action, "*"))
		input.Action = action
		input.Gate = leaf.DecisionGatePlan
		input.PlanAutoApproveOptIn, input.CriticReviewPassed = optIn, critic
		return input
	}
	privileged := func(profile DeploymentProfile) PolicyEvalInput {
		input := testInput(t, allowRule(leaf.ActionKindGitWrite, "*"))
		input.Action = leaf.ActionKindGitWrite
		input.Profile = profile
		return input
	}
	cases := []struct {
		name  string
		cause string
		input func() PolicyEvalInput
	}{
		{"integration absent approver", causeIntegrationHuman, func() PolicyEvalInput {
			return integration(schemas.Absent[schemas.DecisionApprover]())
		}},
		{"integration policy-only approver", causeIntegrationHuman, func() PolicyEvalInput {
			return integration(policyApprover())
		}},
		{"integration self approver", causeIntegrationHuman, func() PolicyEvalInput {
			return integration(person(testRequester))
		}},
		{"integration empty-subject person approver", causeIntegrationHuman, func() PolicyEvalInput {
			return integration(schemas.Set(schemas.DecisionApprover{Kind: schemas.ApproverKindPerson}))
		}},
		{"plan privileged action", causePlanNeedsHuman, func() PolicyEvalInput {
			return plan(leaf.ActionKindGitWrite, true, true)
		}},
		{"plan missing opt-in", causePlanNeedsHuman, func() PolicyEvalInput {
			return plan(leaf.ActionKindWrite, false, true)
		}},
		{"plan missing critic", causePlanNeedsHuman, func() PolicyEvalInput {
			return plan(leaf.ActionKindWrite, true, false)
		}},
		{"privileged shared profile", causePrivilegedHuman, func() PolicyEvalInput {
			return privileged(DeploymentProfileShared)
		}},
		{"privileged regulated profile", causePrivilegedHuman, func() PolicyEvalInput {
			return privileged(DeploymentProfileRegulated)
		}},
		{"ask needs human", causeAskNeedsHuman, func() PolicyEvalInput {
			return testInput(t, rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAsk, "*"))
		}},
	}
	for _, tc := range cases {
		got := EvaluatePolicy(tc.input())
		if got.Outcome != EvalOutcomeApprovalRequired || got.Event.Cause != tc.cause {
			t.Errorf("%s: got %q with cause %q, want approval_required with cause %q",
				tc.name, got.Outcome, got.Event.Cause, tc.cause)
		}
		if got.Event.Outcome != schemas.SecurityOutcomeApprovalRequired {
			t.Errorf("%s: security outcome = %q, want approval_required", tc.name, got.Event.Outcome)
		}
		requireValidSecurityEvent(t, got.Event)
	}
}

func TestPolicyPatternInvalidDenialOrder(t *testing.T) {
	allow := rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAllow, "repo/*")
	exactAllow := rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAllow, "repo/main")
	starAllow := rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAllow, "*")
	ask := rule(leaf.PolicyNamespaceSecurity, leaf.PolicyOutcomeAsk, "repo/main")
	deny := rule(leaf.PolicyNamespaceIntegration, leaf.PolicyOutcomeDeny, "*")
	invalid := rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAllow, "a*b")
	unknown := rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcome("unknown"), "*")
	unknownNoMatch := schemas.PolicyRule{
		Namespace: leaf.PolicyNamespaceRepository, Outcome: leaf.PolicyOutcome("unknown"),
		Action: leaf.ActionKindWrite, Resource: "repo/other",
	}
	unknownOtherAction := schemas.PolicyRule{
		Namespace: leaf.PolicyNamespaceRepository, Outcome: leaf.PolicyOutcome("unknown"),
		Action: leaf.ActionKindRead, Resource: "repo/main",
	}
	otherActionInvalid := schemas.PolicyRule{
		Namespace: leaf.PolicyNamespaceRepository, Outcome: leaf.PolicyOutcomeDeny,
		Action: leaf.ActionKindRead, Resource: "a*b",
	}
	cases := []struct {
		name   string
		rules  []schemas.PolicyRule
		change func(*PolicyEvalInput)
		want   EvalOutcome
		cause  string
	}{
		{
			name: "exact pattern", rules: []schemas.PolicyRule{exactAllow}, want: EvalOutcomeApproved,
			cause: causeApproved,
		},
		{
			name: "prefix wildcard", rules: []schemas.PolicyRule{allow}, want: EvalOutcomeApproved,
			cause: causeApproved,
		},
		{
			name: "star wildcard", rules: []schemas.PolicyRule{starAllow}, want: EvalOutcomeApproved,
			cause: causeApproved,
		},
		{
			name: "invalid pattern after allow", rules: []schemas.PolicyRule{allow, invalid},
			want: EvalOutcomeDenied, cause: causePatternInvalid,
		},
		{
			name: "invalid pattern after ask", rules: []schemas.PolicyRule{ask, invalid},
			want: EvalOutcomeDenied, cause: causePatternInvalid,
		},
		{
			name: "deny after allow and ask", rules: []schemas.PolicyRule{allow, ask, deny},
			want: EvalOutcomeDenied, cause: causePolicyDeny,
		},
		{
			name: "deny before allow", rules: []schemas.PolicyRule{deny, allow},
			want: EvalOutcomeDenied, cause: causePolicyDeny,
		},
		{
			name: "other action invalid pattern ignored", rules: []schemas.PolicyRule{allow, otherActionInvalid},
			want: EvalOutcomeApproved, cause: causeApproved,
		},
		{
			name: "unknown outcome matched", rules: []schemas.PolicyRule{allow, unknown},
			want: EvalOutcomeDenied, cause: causePolicyInvalid,
		},
		{
			name: "unknown outcome unmatched pattern", rules: []schemas.PolicyRule{allow, unknownNoMatch},
			want: EvalOutcomeApproved, cause: causeApproved,
		},
		{
			name: "unknown outcome other action", rules: []schemas.PolicyRule{allow, unknownOtherAction},
			want: EvalOutcomeApproved, cause: causeApproved,
		},
		{
			name: "ask beats allow", rules: []schemas.PolicyRule{allow, ask},
			want: EvalOutcomeApprovalRequired, cause: causeAskNeedsHuman,
		},
		{
			name: "ask with human approver", rules: []schemas.PolicyRule{allow, ask},
			change: func(in *PolicyEvalInput) { in.Approver = person(testApproverID) },
			want:   EvalOutcomeApproved, cause: causeApproved,
		},
		{
			name: "default allow with no match", rules: []schemas.PolicyRule{allow},
			change: func(in *PolicyEvalInput) {
				in.ResourceID = "other/main"
				in.Policy.DefaultOutcome = leaf.PolicyOutcomeAllow
			},
			want: EvalOutcomeDenied, cause: causePolicyDefaultAllow,
		},
		{
			name:   "default invalid",
			change: func(in *PolicyEvalInput) { in.Policy.DefaultOutcome = leaf.PolicyOutcome("") },
			want:   EvalOutcomeDenied, cause: causePolicyInvalid,
		},
		{
			name:   "default deny",
			change: func(in *PolicyEvalInput) { in.Policy.DefaultOutcome = leaf.PolicyOutcomeDeny },
			want:   EvalOutcomeDenied, cause: causePolicyDefaultDeny,
		},
		{
			name:   "default ask",
			change: func(in *PolicyEvalInput) { in.Policy.DefaultOutcome = leaf.PolicyOutcomeAsk },
			want:   EvalOutcomeApprovalRequired, cause: causeAskNeedsHuman,
		},
	}
	for _, tc := range cases {
		input := testInput(t, tc.rules...)
		if tc.change != nil {
			tc.change(&input)
		}
		got := EvaluatePolicy(input)
		if got.Outcome != tc.want || got.Event.Cause != tc.cause {
			t.Errorf("%s: got %q with cause %q, want %q with cause %q",
				tc.name, got.Outcome, got.Event.Cause, tc.want, tc.cause)
		}
		requireValidSecurityEvent(t, got.Event)
	}
}
