package l0

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testEnvelope                    = `{"schema_version":1,"binding_id":"binding-1","operator_policy_revision":"rev-1"}`
	testTenant      leaf.TenantID   = "tenant-1"
	testResource    leaf.ResourceID = "repo/main"
	testPrincipal   leaf.SubjectID  = "agent-1"
	testRequester   leaf.SubjectID  = "user-1"
	testApproverID  leaf.SubjectID  = "user-2"
	testDecisionRef leaf.DecisionID = "dec-1"
)

// securityEventJSON writes the journal form of a security event.
func securityEventJSON(tb testing.TB, event schemas.SecurityEvent) []byte {
	tb.Helper()
	fields := map[string]any{
		"version": event.Version, "decision_ref": event.DecisionRef, "policy_revision": event.PolicyRevision,
		"outcome": event.Outcome, "cause": event.Cause,
	}
	if event.EffectRef.IsSet() {
		fields["effect_ref"] = event.EffectRef.Value
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		tb.Fatalf("encode security event: %v", err)
	}
	return encoded
}

func requireValidSecurityEvent(tb testing.TB, event schemas.SecurityEvent) {
	tb.Helper()
	if _, err := schemas.DecodeSecurityEvent(securityEventJSON(tb, event), schemas.DefaultLimits()); err != nil {
		tb.Fatalf("security event %+v does not validate: %v", event, err)
	}
}

func testAuthority(tb testing.TB) VerifiedAuthority {
	tb.Helper()
	digest, err := schemas.EnvelopeDigest([]byte(testEnvelope), schemas.AuthorityBindingsDigestSpec())
	if err != nil {
		tb.Fatalf("digest: %v", err)
	}
	return VerifiedAuthority{
		ImmediatePrincipal: testPrincipal, TenantID: testTenant,
		BindingRecord: schemas.AuthorityBindingRecord{
			AuthorityBindingID: "binding-1", AuthorityBindingDigest: digest,
		},
		RawAuthorityEnvelope: []byte(testEnvelope), ExpectedResourceGeneration: 3, ObservedResourceGeneration: 3,
		ExpectedPolicyRevision: string(testOtherDigest),
	}
}

func testPolicy(rules ...schemas.PolicyRule) schemas.Policy {
	return schemas.Policy{
		Rules: rules, DefaultOutcome: leaf.PolicyOutcomeAsk, PolicyID: "policy-1", Digest: testOtherDigest,
	}
}

func allowRule(action leaf.ActionKind, resource string) schemas.PolicyRule {
	return schemas.PolicyRule{
		Namespace: leaf.PolicyNamespaceRepository, Outcome: leaf.PolicyOutcomeAllow, Action: action, Resource: resource,
	}
}

func testInput(tb testing.TB, rules ...schemas.PolicyRule) PolicyEvalInput {
	tb.Helper()
	return PolicyEvalInput{
		Authority: testAuthority(tb), Action: leaf.ActionKindWrite, ResourceID: testResource,
		ResourceTenantID: testTenant,
		RegisteredActions: map[leaf.ActionKind]bool{
			leaf.ActionKindRead: true, leaf.ActionKindWrite: true, leaf.ActionKindGitWrite: true,
			leaf.ActionKindIntegrate: true, leaf.ActionKindEgress: true, leaf.ActionKindDelegate: true,
		},
		Policy: testPolicy(rules...), DecisionRef: testDecisionRef, Profile: DeploymentProfileSolo,
		Gate: leaf.DecisionGateAction, RunRequester: testRequester,
	}
}

func policyApprover() schemas.Field[schemas.DecisionApprover] {
	return schemas.Set(schemas.DecisionApprover{Kind: schemas.ApproverKindPolicy, SubjectID: "policy-bot"})
}

func person(subject leaf.SubjectID) schemas.Field[schemas.DecisionApprover] {
	return schemas.Set(schemas.DecisionApprover{Kind: schemas.ApproverKindPerson, SubjectID: subject})
}

func requireOutcome(t *testing.T, name string, got PolicyEvalResult, want EvalOutcome) {
	t.Helper()
	if got.Outcome != want {
		t.Fatalf("%s: got %q (%s), want %q", name, got.Outcome, got.Event.Cause, want)
	}
	wantEvent := map[EvalOutcome]schemas.SecurityOutcome{
		EvalOutcomeDenied:           schemas.SecurityOutcomeDenied,
		EvalOutcomeApprovalRequired: schemas.SecurityOutcomeApprovalRequired,
		EvalOutcomeApproved:         schemas.SecurityOutcomeApproved,
	}[want]
	if got.Event.Outcome != wantEvent || got.Event.Version != 1 || got.Event.Cause == "" {
		t.Fatalf("%s: unexpected security event %+v", name, got.Event)
	}
	requireValidSecurityEvent(t, got.Event)
}

func TestPolicyPermitsRoutineActionWithinAuthority(t *testing.T) {
	input := testInput(t, allowRule(leaf.ActionKindWrite, "repo/*"))
	got := EvaluatePolicy(input)
	requireOutcome(t, "routine action", got, EvalOutcomeApproved)
	if got.Event.DecisionRef != testDecisionRef || got.Event.PolicyRevision != string(testOtherDigest) {
		t.Fatalf("event does not carry the decision and the policy revision: %+v", got.Event)
	}
	input.EffectRef = schemas.Set(leaf.EffectID("eff-1"))
	if event := EvaluatePolicy(input).Event; !event.EffectRef.IsSet() || event.EffectRef.Value != "eff-1" {
		t.Fatalf("the effect reference is lost: %+v", event)
	}
}

func TestPolicyTerminalDenialSurvivesHumanApprovalAndCrossTenant(t *testing.T) {
	base := func() PolicyEvalInput {
		input := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
		input.Gate = leaf.DecisionGateIntegration
		input.Approver = person(testApproverID)
		input.PlanAutoApproveOptIn, input.CriticReviewPassed = true, true
		return input
	}
	cases := map[string]func(*PolicyEvalInput){
		"other tenant":        func(in *PolicyEvalInput) { in.ResourceTenantID = "tenant-2" },
		"empty principal":     func(in *PolicyEvalInput) { in.Authority.ImmediatePrincipal = "" },
		"empty tenant":        func(in *PolicyEvalInput) { in.Authority.TenantID = "" },
		"empty resource":      func(in *PolicyEvalInput) { in.ResourceID = "" },
		"empty action":        func(in *PolicyEvalInput) { in.Action = "" },
		"unregistered action": func(in *PolicyEvalInput) { in.RegisteredActions = map[leaf.ActionKind]bool{} },
	}
	for name, change := range cases {
		input := base()
		if first := EvaluatePolicy(input); first.Outcome != EvalOutcomeApproved {
			t.Fatalf("%s: the base case is not approved: %+v", name, first)
		}
		change(&input)
		requireOutcome(t, name, EvaluatePolicy(input), EvalOutcomeDenied)
	}
}

func TestPolicyRejectsTamperedAuthorityEnvelopeViaEnvelopeDigest(t *testing.T) {
	for name, change := range map[string]func(*VerifiedAuthority){
		"changed member": func(a *VerifiedAuthority) {
			a.RawAuthorityEnvelope = []byte(strings.Replace(testEnvelope, "rev-1", "rev-2", 1))
		},
		"empty envelope": func(a *VerifiedAuthority) { a.RawAuthorityEnvelope = nil },
		"malformed":      func(a *VerifiedAuthority) { a.RawAuthorityEnvelope = []byte(`{"schema_version":1`) },
		"unknown member": func(a *VerifiedAuthority) {
			a.RawAuthorityEnvelope = []byte(`{"schema_version":1,"extra":1}`)
		},
		"changed digest": func(a *VerifiedAuthority) {
			a.BindingRecord.AuthorityBindingDigest = testDigest
		},
	} {
		input := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
		change(&input.Authority)
		got := EvaluatePolicy(input)
		requireOutcome(t, name, got, EvalOutcomeDenied)
		if !strings.Contains(got.Event.Cause, "authority") {
			t.Errorf("%s: the cause does not name the authority binding: %q", name, got.Event.Cause)
		}
	}
	input := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
	reordered := `{"binding_id":"binding-9","schema_version":1,"operator_policy_revision":"rev-1"}`
	input.Authority.RawAuthorityEnvelope = []byte(reordered)
	requireOutcome(t, "a reordered envelope with another binding id", EvaluatePolicy(input), EvalOutcomeApproved)
}

func TestPolicyRejectsStaleGenerationOrDelegationExpansion(t *testing.T) {
	stale := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
	stale.Authority.ObservedResourceGeneration = 4
	requireOutcome(t, "stale generation", EvaluatePolicy(stale), EvalOutcomeDenied)

	revision := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
	revision.Authority.ExpectedPolicyRevision = string(testDigest)
	requireOutcome(t, "policy revision", EvaluatePolicy(revision), EvalOutcomeDenied)
	noRevision := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
	noRevision.Authority.ExpectedPolicyRevision = ""
	requireOutcome(t, "no expected revision", EvaluatePolicy(noRevision), EvalOutcomeDenied)
	noPolicy := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
	noPolicy.Policy.PolicyID = ""
	requireOutcome(t, "no policy id", EvaluatePolicy(noPolicy), EvalOutcomeDenied)

	delegated := func() PolicyEvalInput {
		input := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
		input.Authority.OriginatingPrincipal = schemas.Set(testRequester)
		input.Authority.DelegatedActions = []leaf.ActionKind{leaf.ActionKindWrite}
		input.Authority.DelegatedResources = []leaf.ResourceID{testResource}
		return input
	}
	requireOutcome(t, "inside the delegation", EvaluatePolicy(delegated()), EvalOutcomeApproved)
	action := delegated()
	action.Action = leaf.ActionKindRead
	requireOutcome(t, "action outside the delegation", EvaluatePolicy(action), EvalOutcomeDenied)
	resource := delegated()
	resource.ResourceID = "repo/other"
	requireOutcome(t, "resource outside the delegation", EvaluatePolicy(resource), EvalOutcomeDenied)
	empty := delegated()
	empty.Authority.DelegatedActions = nil
	requireOutcome(t, "an empty delegation", EvaluatePolicy(empty), EvalOutcomeDenied)
}

func TestPolicyEmptyWorkflowParksEligibleAction(t *testing.T) {
	requireOutcome(t, "empty policy", EvaluatePolicy(testInput(t)), EvalOutcomeApprovalRequired)
	for outcome, want := range map[leaf.PolicyOutcome]EvalOutcome{
		leaf.PolicyOutcomeDeny: EvalOutcomeDenied, leaf.PolicyOutcomeAsk: EvalOutcomeApprovalRequired,
		leaf.PolicyOutcomeAllow: EvalOutcomeDenied, "": EvalOutcomeDenied,
	} {
		input := testInput(t)
		input.Policy.DefaultOutcome = outcome
		requireOutcome(t, "default "+string(outcome), EvaluatePolicy(input), want)
	}
}

func rule(namespace leaf.PolicyNamespace, outcome leaf.PolicyOutcome, resource string) schemas.PolicyRule {
	return schemas.PolicyRule{Namespace: namespace, Outcome: outcome, Action: leaf.ActionKindWrite, Resource: resource}
}

func TestPolicyPrecedenceAcrossNamespaces(t *testing.T) {
	allow := rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAllow, "repo/*")
	ask := rule(leaf.PolicyNamespaceSecurity, leaf.PolicyOutcomeAsk, "repo/main")
	deny := rule(leaf.PolicyNamespaceIntegration, leaf.PolicyOutcomeDeny, "*")
	other := schemas.PolicyRule{
		Namespace: leaf.PolicyNamespaceSecurity, Outcome: leaf.PolicyOutcomeDeny,
		Action: leaf.ActionKindRead, Resource: "*",
	}
	cases := []struct {
		name  string
		rules []schemas.PolicyRule
		want  EvalOutcome
	}{
		{"allow only", []schemas.PolicyRule{allow}, EvalOutcomeApproved},
		{"ask beats allow", []schemas.PolicyRule{allow, ask}, EvalOutcomeApprovalRequired},
		{"deny beats ask and allow", []schemas.PolicyRule{allow, ask, deny}, EvalOutcomeDenied},
		{"deny in any namespace", []schemas.PolicyRule{deny, allow}, EvalOutcomeDenied},
		{"a rule of another action is ignored", []schemas.PolicyRule{allow, other}, EvalOutcomeApproved},
		{"a rule of another resource is ignored", []schemas.PolicyRule{
			rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAllow, "repo/main"),
			rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeDeny, "repo2/*"),
		}, EvalOutcomeApproved},
		{"a malformed pattern fails closed", []schemas.PolicyRule{allow, rule(
			leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAllow, "a*b")}, EvalOutcomeDenied},
	}
	for _, tc := range cases {
		requireOutcome(t, tc.name, EvaluatePolicy(testInput(t, tc.rules...)), tc.want)
	}
}

func TestPolicyF3PlanAutoApprovalRequiresOptInAndCritic(t *testing.T) {
	plan := func(optIn, critic bool) PolicyEvalInput {
		input := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
		input.Gate = leaf.DecisionGatePlan
		input.PlanAutoApproveOptIn, input.CriticReviewPassed = optIn, critic
		return input
	}
	requireOutcome(t, "opt in and critic", EvaluatePolicy(plan(true, true)), EvalOutcomeApproved)
	requireOutcome(t, "opt in only", EvaluatePolicy(plan(true, false)), EvalOutcomeApprovalRequired)
	requireOutcome(t, "critic only", EvaluatePolicy(plan(false, true)), EvalOutcomeApprovalRequired)
	requireOutcome(t, "neither", EvaluatePolicy(plan(false, false)), EvalOutcomeApprovalRequired)
	human := plan(false, false)
	human.Approver = person(testApproverID)
	requireOutcome(t, "a human approves the plan", EvaluatePolicy(human), EvalOutcomeApproved)
	asked := plan(true, true)
	asked.Policy = testPolicy(rule(leaf.PolicyNamespaceSecurity, leaf.PolicyOutcomeAsk, "*"))
	requireOutcome(t, "policy asks", EvaluatePolicy(asked), EvalOutcomeApprovalRequired)
	denied := plan(true, true)
	denied.Policy = testPolicy(rule(leaf.PolicyNamespaceSecurity, leaf.PolicyOutcomeDeny, "*"))
	requireOutcome(t, "policy denies", EvaluatePolicy(denied), EvalOutcomeDenied)
}

func TestPolicyPlanAutomationCannotAuthorizePrivilegedEffect(t *testing.T) {
	for _, action := range []leaf.ActionKind{
		leaf.ActionKindGitWrite, leaf.ActionKindIntegrate, leaf.ActionKindEgress, leaf.ActionKindDelegate,
	} {
		input := testInput(t, allowRule(action, "*"))
		input.Action = action
		input.Gate = leaf.DecisionGatePlan
		input.PlanAutoApproveOptIn, input.CriticReviewPassed = true, true
		requireOutcome(t, "plan automation of "+string(action), EvaluatePolicy(input), EvalOutcomeApprovalRequired)
	}
}

func TestPolicyPrivilegedEffectsNeedAHumanGrantInSharedProfiles(t *testing.T) {
	profiles := []DeploymentProfile{DeploymentProfileSolo, DeploymentProfileShared, DeploymentProfileRegulated}
	for _, profile := range profiles {
		input := testInput(t, allowRule(leaf.ActionKindGitWrite, "*"))
		input.Action = leaf.ActionKindGitWrite
		input.Profile = profile
		want := EvalOutcomeApprovalRequired
		if profile == DeploymentProfileSolo {
			want = EvalOutcomeApproved
		}
		requireOutcome(t, string(profile), EvaluatePolicy(input), want)
		input.Approver = person(testApproverID)
		requireOutcome(t, string(profile)+" with a person", EvaluatePolicy(input), EvalOutcomeApproved)
		input.Approver = policyApprover()
		if profile != DeploymentProfileSolo {
			result := EvaluatePolicy(input)
			requireOutcome(t, string(profile)+" with a policy approver", result, EvalOutcomeApprovalRequired)
		}
	}
	input := testInput(t, allowRule(leaf.ActionKindWrite, "*"))
	input.Profile = "other"
	requireOutcome(t, "unknown profile", EvaluatePolicy(input), EvalOutcomeDenied)
	input.Gate = "other"
	input.Profile = DeploymentProfileSolo
	requireOutcome(t, "unknown gate", EvaluatePolicy(input), EvalOutcomeDenied)
}

func TestPolicyIntegrationRequiresIndependentHumanApprover(t *testing.T) {
	integration := func(approver schemas.Field[schemas.DecisionApprover]) PolicyEvalInput {
		input := testInput(t, allowRule(leaf.ActionKindIntegrate, "*"))
		input.Action = leaf.ActionKindIntegrate
		input.Gate = leaf.DecisionGateIntegration
		input.Approver = approver
		return input
	}
	none := schemas.Absent[schemas.DecisionApprover]()
	requireOutcome(t, "no approver", EvaluatePolicy(integration(none)), EvalOutcomeApprovalRequired)
	requireOutcome(t, "an independent person", EvaluatePolicy(integration(person(testApproverID))), EvalOutcomeApproved)
	requireOutcome(t, "self approval", EvaluatePolicy(integration(person(testRequester))), EvalOutcomeApprovalRequired)
	policyOnly := EvaluatePolicy(integration(policyApprover()))
	requireOutcome(t, "policy only approval", policyOnly, EvalOutcomeApprovalRequired)
	noSubject := schemas.Set(schemas.DecisionApprover{Kind: schemas.ApproverKindPerson})
	requireOutcome(t, "person without a subject", EvaluatePolicy(integration(noSubject)), EvalOutcomeApprovalRequired)
	solo := integration(person(testRequester))
	solo.Profile = DeploymentProfileSolo
	requireOutcome(t, "self approval in a solo profile", EvaluatePolicy(solo), EvalOutcomeApprovalRequired)
	denied := integration(person(testApproverID))
	denied.Policy = testPolicy(rule(leaf.PolicyNamespaceIntegration, leaf.PolicyOutcomeDeny, "*"))
	denied.Policy.Rules[0].Action = leaf.ActionKindIntegrate
	requireOutcome(t, "an approver cannot override a deny rule", EvaluatePolicy(denied), EvalOutcomeDenied)
}

func TestPolicyRejectsEmptyRequesterAndUnknownRuleOutcome(t *testing.T) {
	in := testInput(t, schemas.PolicyRule{
		Namespace: leaf.PolicyNamespaceIntegration, Outcome: leaf.PolicyOutcomeAllow,
		Action: leaf.ActionKindIntegrate, Resource: "*",
	})
	in.Action = leaf.ActionKindIntegrate
	in.Gate = leaf.DecisionGateIntegration
	in.RunRequester = ""
	in.Approver = person(testApproverID)
	requireOutcome(t, "empty requester at integration gate", EvaluatePolicy(in), EvalOutcomeApprovalRequired)

	badRule := testInput(t,
		rule(leaf.PolicyNamespaceRepository, leaf.PolicyOutcomeAllow, "*"),
		rule(leaf.PolicyNamespaceSecurity, leaf.PolicyOutcome("bogus"), "*"),
	)
	requireOutcome(t, "unknown rule outcome fails closed", EvaluatePolicy(badRule), EvalOutcomeDenied)
}

func TestMatchResourcePattern(t *testing.T) {
	cases := []struct {
		pattern, resource string
		want, fails       bool
	}{
		{"repo/main", "repo/main", true, false},
		{"repo/main", "repo/other", false, false},
		{"repo/main", "Repo/main", false, false},
		{"*", "anything/at/all", true, false},
		{"repo/*", "repo/main", true, false},
		{"repo/*", "repo/main/deep", true, false},
		{"repo/*", "repo", false, false},
		{"repo/*", "repository/main", false, false},
		{"repo/sub/*", "repo/sub/x", true, false},
		{"repo/sub/*", "repo/x", false, false},
		{"", "x", false, true},
		{"x", "", false, true},
		{"a*b", "axb", false, true},
		{"*/x", "a/x", false, true},
		{"repo/**", "repo/x", false, true},
		{"repo/*/x", "repo/a/x", false, true},
		{"repo*", "repo/x", false, true},
		{"repo/", "repo/", false, true},
		{"a//b", "a//b", false, true},
		{"../x", "../x", false, true},
		{"repo/*", "repo/../x", false, true},
		{"repo/x", "repo/..", false, true},
		{"a\x00b", "a\x00b", false, true},
		{"repo/*", "repo/a\x00", false, true},
	}
	for _, tc := range cases {
		got, err := MatchResourcePattern(tc.pattern, tc.resource)
		if (err != nil) != tc.fails || got != tc.want {
			t.Errorf("Match(%q, %q): got %v %v, want %v %v", tc.pattern, tc.resource, got, err, tc.want, tc.fails)
		}
	}
}

func FuzzMatchResourcePatternAndEvaluatePolicy(f *testing.F) {
	for _, seed := range [][2]string{{"repo/*", "repo/main"}, {"*", "x"}, {"", ""}, {"a*b", "a"}, {"../x", "y"}} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, pattern, resource string) {
		matched, err := MatchResourcePattern(pattern, resource)
		if err != nil && matched {
			t.Fatalf("an error with a match: %q %q", pattern, resource)
		}
		if matched && !strings.HasSuffix(pattern, "*") && pattern != resource {
			t.Fatalf("a match of a non wildcard pattern that is not equal: %q %q", pattern, resource)
		}
		input := testInput(t, schemas.PolicyRule{
			Namespace: leaf.PolicyNamespaceRepository, Outcome: leaf.PolicyOutcomeAllow,
			Action: leaf.ActionKindWrite, Resource: pattern,
		})
		input.ResourceID = leaf.ResourceID(resource)
		got := EvaluatePolicy(input)
		if got.Outcome == EvalOutcomeApproved && !matched {
			t.Fatalf("approved without a rule match: %q %q", pattern, resource)
		}
		known := []EvalOutcome{EvalOutcomeDenied, EvalOutcomeApprovalRequired, EvalOutcomeApproved}
		if !slices.Contains(known, got.Outcome) {
			t.Fatalf("unknown outcome %q", got.Outcome)
		}
		requireValidSecurityEvent(t, got.Event)
	})
}

func TestPolicyAllowDefaultHasItsOwnCause(t *testing.T) {
	cases := map[leaf.PolicyOutcome]string{
		leaf.PolicyOutcomeAllow: causePolicyDefaultAllow, "": causePolicyInvalid,
	}
	for outcome, wantCause := range cases {
		input := testInput(t)
		input.Policy.DefaultOutcome = outcome
		got := EvaluatePolicy(input)
		if got.Outcome != EvalOutcomeDenied || got.Event.Cause != wantCause {
			t.Errorf("default %q: got %q with cause %q, want denied with %q",
				outcome, got.Outcome, got.Event.Cause, wantCause)
		}
	}
}
