package schemas

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const decisionHead = `{"schema_version":1,"decision_id":"dec-1","run_id":"run-1",`

const decisionTail = `"outcome":"approved","approver":{"kind":"person","subject_id":"user-2","tenant_id":"tenant-a"},` +
	`"reason":"looks right","decided_at":"2026-01-01T00:00:00Z"}`

func grantJSON(extra string) string {
	return `{"schema_version":1,"grant_id":"g-1","operation_id":"op-1",` +
		`"approval_receipt_id":"123e4567-e89b-42d3-a456-426614174000",` +
		`"requirement_id":"123e4567-e89b-42d3-a456-426614174001",` +
		`"approver_subject_id":"user-2","tenant_id":"tenant-a","resource_id":"repo-1","policy_revision":"rev-3",` +
		`"content_digest":"` + specDigest + `","expires_at":"2026-02-01T00:00:00Z"` + extra + `}`
}

func planDecisionJSON() string {
	return decisionHead + `"gate":"plan","scope":{"plan_digest":` +
		`"` + specDigest + `","criteria_digests":["` + specDigest + `"]},` +
		decisionTail
}

func actionDecisionJSON() string {
	return decisionHead + `"gate":"action","scope":{"action":"git_write","resource_id":"repo-1","operation_id":` +
		`"op-1",` +
		`"arguments_digest":"` + specDigest + `"},` + decisionTail
}

func integrationDecisionJSON() string {
	return decisionHead + `"gate":"integration","scope":{"repository_id":"repo-1","target_ref":"main",` +
		`"base_revision":"` + specSHA + `","candidate_tree":"` + otherSpecSHA + `"},` + decisionTail
}

func mustDecodeDecision(t *testing.T, doc string) Decision {
	t.Helper()
	decision, err := DecodeDecision([]byte(doc), DefaultLimits())
	if err != nil {
		t.Fatalf("decode decision: %v", err)
	}
	return decision
}

func TestDecisionWithoutScopeIsRejected(t *testing.T) {
	t.Parallel()

	for name, doc := range map[string]string{
		"no scope": strings.Replace(
			planDecisionJSON(),
			`"scope":{"plan_digest":"`+specDigest+`","criteria_digests":["`+specDigest+`"]},`,
			``,
			1,
		),
		"no gate":  strings.Replace(planDecisionJSON(), `"gate":"plan",`, ``, 1),
		"bad gate": strings.Replace(planDecisionJSON(), `"gate":"plan"`, `"gate":"merge"`, 1),
		"empty scope": strings.Replace(
			planDecisionJSON(), `{"plan_digest":"`+specDigest+`","criteria_digests":["`+specDigest+`"]}`, `{}`, 1,
		),
		"plan with tree": strings.Replace(
			planDecisionJSON(), `"criteria_digests"`, `"candidate_tree":"`+specSHA+`","criteria_digests"`, 1,
		),
		"scope of other": strings.Replace(planDecisionJSON(), `"gate":"plan"`, `"gate":"action"`, 1),
		"no criteria":    strings.Replace(planDecisionJSON(), `["`+specDigest+`"]`, `[]`, 1),
		"action no res":  strings.Replace(actionDecisionJSON(), `"resource_id":"repo-1",`, ``, 1),
		"action no args": strings.Replace(
			actionDecisionJSON(), `"arguments_digest":"`+specDigest+`"`, `"arguments_digest":"zz"`, 1,
		),
		"unknown key":    strings.Replace(planDecisionJSON(), `"decided_at"`, `"admin":true,"decided_at"`, 1),
		"bad outcome":    strings.Replace(planDecisionJSON(), `"approved"`, `"yes"`, 1),
		"bad approver":   strings.Replace(planDecisionJSON(), `"kind":"person"`, `"kind":"robot"`, 1),
		"no approver id": strings.Replace(planDecisionJSON(), `"subject_id":"user-2",`, ``, 1),
	} {
		if _, err := DecodeDecision([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestPlanCanBeApprovedBeforeACandidateExists(t *testing.T) {
	t.Parallel()

	plan := mustDecodeDecision(t, planDecisionJSON())
	if plan.Gate != leaf.DecisionGatePlan || !plan.Scope.Plan.IsSet() || plan.Scope.Integration.IsSet() ||
		plan.Scope.Action.IsSet() {
		t.Errorf("a plan decision holds only the plan scope: %+v", plan)
	}
	if plan.Scope.Plan.Value.PlanDigest != specDigest ||
		!slices.Equal(plan.Scope.Plan.Value.CriteriaDigests, []leaf.Digest{specDigest}) {
		t.Errorf("plan scope = %+v", plan.Scope.Plan.Value)
	}
	if plan.Outcome != leaf.DecisionOutcomeApproved || plan.Approver.Kind != ApproverKindPerson {
		t.Errorf("decision = %+v", plan)
	}
	action := mustDecodeDecision(t, actionDecisionJSON())
	if action.Scope.Action.Value.Action != leaf.ActionKindGitWrite || action.Scope.Action.Value.ResourceID != "repo-1" {
		t.Errorf("action scope = %+v", action.Scope.Action.Value)
	}
}

func TestIntegrationDecisionMissingItsBaseFailsValidation(t *testing.T) {
	t.Parallel()

	ok := mustDecodeDecision(t, integrationDecisionJSON())
	scope := ok.Scope.Integration.Value
	if scope.RepositoryID != "repo-1" || scope.TargetRef != "main" ||
		scope.BaseRevision != specSHA || scope.CandidateTree != otherSpecSHA {
		t.Errorf("integration scope = %+v", scope)
	}
	for _, field := range []string{"repository_id", "target_ref", "base_revision", "candidate_tree"} {
		start := strings.Index(integrationDecisionJSON(), `"`+field+`"`)
		end := strings.Index(integrationDecisionJSON()[start:], `,`) + start + 1
		doc := integrationDecisionJSON()[:start] + integrationDecisionJSON()[end:]
		if field == "candidate_tree" {
			doc = strings.Replace(integrationDecisionJSON(), `,"candidate_tree":"`+otherSpecSHA+`"`, ``, 1)
		}
		_, err := DecodeDecision([]byte(doc), DefaultLimits())
		assertIssueAt(t, err, "scope."+field, IssueInvalidType)
	}
	bad := strings.Replace(integrationDecisionJSON(), `"base_revision":"`+specSHA+`"`, `"base_revision":"main"`, 1)
	if _, err := DecodeDecision([]byte(bad), DefaultLimits()); err == nil {
		t.Error("a branch name is not a base revision")
	}
}

// dropStringField removes a string-valued key and one adjoining comma from a compact JSON document.
func dropStringField(doc, field string) string {
	start := strings.Index(doc, `"`+field+`":"`)
	end := start + len(field) + len(`"":"`)
	end += strings.Index(doc[end:], `"`) + 1
	if end < len(doc) && doc[end] == ',' {
		return doc[:start] + doc[end+1:]
	}
	return strings.TrimSuffix(doc[:start], ",") + doc[end:]
}

func TestApprovalGrantStateOutsideTheSetIsRejected(t *testing.T) {
	t.Parallel()

	if _, err := DecodeApprovalGrant([]byte(grantJSON("")), DefaultLimits()); err != nil {
		t.Fatalf("a grant without a state: %v", err)
	}
	event := func(state string) string {
		return eventJSON("factory.grant.state_changed", "g-1", `,"state":"`+state+`"`)
	}
	for _, state := range []string{"pending", "approved", "consumed", "revoked", "expired"} {
		got, err := DecodeFactoryEvent([]byte(event(state)), DefaultLimits())
		if err != nil || got.GrantState.Value != leaf.ApprovalGrantState(state) {
			t.Errorf("state %q: %v %+v", state, err, got)
		}
	}
	for _, state := range []string{"granted", "Approved", "", "used"} {
		if _, err := DecodeFactoryEvent([]byte(event(state)), DefaultLimits()); err == nil {
			t.Errorf("state %q must be rejected", state)
		}
	}
	for _, field := range []string{"approval_receipt_id", "requirement_id"} {
		doc := grantJSON("")
		start := strings.Index(doc, `"`+field+`":"`) + len(field) + 4
		bad := doc[:start] + "not-a-uuid" + doc[start+36:]
		if _, err := DecodeApprovalGrant([]byte(bad), DefaultLimits()); err == nil {
			t.Errorf("%s must be a UUID", field)
		}
	}
	for _, field := range []string{
		"grant_id", "operation_id", "approval_receipt_id", "requirement_id", "approver_subject_id",
		"tenant_id", "resource_id", "policy_revision", "content_digest", "expires_at",
	} {
		if _, err := DecodeApprovalGrant([]byte(dropStringField(grantJSON(""), field)), DefaultLimits()); err == nil {
			t.Errorf("a grant without %s must be rejected", field)
		}
	}
}

func TestAuthorityBindingDigestMatchesTheEnvelopeDigest(t *testing.T) {
	t.Parallel()

	envelope := []byte(
		`{"schema_version":1,"binding_id":"b-1","skills":["b","a"],"portal_roots":["/x"],"digest":"ignored"}`,
	)
	digest, err := EnvelopeDigest(envelope, AuthorityBindingsDigestSpec())
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	record, err := DecodeAuthorityBindingRecord(
		[]byte(`{"authority_binding_id":"b-1","authority_binding_digest":"`+string(digest)+`"}`), DefaultLimits())
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	matches, err := record.MatchesEnvelope(envelope)
	if err != nil || !matches {
		t.Errorf("the recorded digest must match the envelope: %v %v", matches, err)
	}
	other := []byte(`{"schema_version":1,"binding_id":"b-1","skills":["a"],"portal_roots":["/x"]}`)
	if matches, err := record.MatchesEnvelope(other); err != nil || matches {
		t.Errorf("a changed envelope must not match: %v %v", matches, err)
	}
	if _, err := DecodeAuthorityBindingRecord([]byte(`{"authority_binding_id":"b-1"}`), DefaultLimits()); err == nil {
		t.Error("a record without its digest must be rejected")
	}
}

func decisionWithHoldouts(items string) string {
	return strings.Replace(planDecisionJSON(), `]},`, `],"holdout_digests":`+items+`},`, 1)
}

func TestPlanScopeHoldoutDigestsStrict(t *testing.T) {
	first := strings.Repeat("a", 64)
	last := strings.Repeat("b", 64)
	legacy := mustDecodeDecision(t, planDecisionJSON()).Scope.Plan.Value
	empty := mustDecodeDecision(t, decisionWithHoldouts("[]")).Scope.Plan.Value
	if legacy.HoldoutDigests != nil || empty.HoldoutDigests == nil || len(empty.HoldoutDigests) != 0 {
		t.Fatalf("empty scope forms: legacy=%#v explicit=%#v", legacy.HoldoutDigests, empty.HoldoutDigests)
	}
	out := mustDecodeDecision(t, decisionWithHoldouts(`["`+last+`","`+first+`"]`)).Scope.Plan.Value
	if !slices.Equal(out.HoldoutDigests, []leaf.Digest{leaf.Digest(first), leaf.Digest(last)}) {
		t.Errorf("holdouts are not normalized: %v", out.HoldoutDigests)
	}
	for _, bad := range []string{`null`, `{}`, `["short"]`, `[null]`, `["` + first + `","` + first + `"]`} {
		if _, err := DecodeDecision([]byte(decisionWithHoldouts(bad)), DefaultLimits()); err == nil ||
			!strings.Contains(err.Error(), "scope.holdout_digests") {
			t.Errorf("invalid holdout list %s: %v", bad, err)
		}
	}
}

func TestPlanScopeMarshalsCanonicalHoldouts(t *testing.T) {
	first, last := leaf.Digest(strings.Repeat("a", 64)), leaf.Digest(strings.Repeat("b", 64))
	for _, test := range []struct {
		input []leaf.Digest
		wire  string
	}{
		{nil, "[]"},
		{[]leaf.Digest{last, first}, `["` + string(first) + `","` + string(last) + `"]`},
	} {
		scope := mustDecodeDecision(t, planDecisionJSON()).Scope.Plan.Value
		scope.HoldoutDigests = test.input
		before := slices.Clone(test.input)
		raw, err := json.Marshal(scope)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 3 ||
			string(fields["holdout_digests"]) != test.wire || !slices.Equal(before, scope.HoldoutDigests) {
			t.Fatalf("invalid plan scope JSON %s: %v", raw, err)
		}
		decision := decisionHead + `"gate":"plan","scope":` + string(raw) + "," + decisionTail
		mustDecodeDecision(t, decision)
	}
	for _, invalid := range [][]leaf.Digest{{"short"}, {first, first}} {
		if _, err := json.Marshal(PlanScope{HoldoutDigests: invalid}); err == nil {
			t.Errorf("marshaled invalid holdouts: %v", invalid)
		}
	}
}
