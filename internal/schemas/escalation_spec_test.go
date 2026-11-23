package schemas

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func escalationJSON(extra string) string {
	return `{"schema_version":1,"escalation_id":"esc-1","run_id":"run-1","kind":"approval_required",` +
		`"required_decision":{"gate":"integration","decision_id":"dec-9"},"context":"the base moved",` +
		`"options":["approve","reject"],"not_done":["merge"]` + extra + `}`
}

func TestEscalationNamesItsRequiredDecision(t *testing.T) {
	t.Parallel()

	got, err := DecodeEscalation([]byte(escalationJSON("")), DefaultLimits())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Kind != leaf.EscalationKindApprovalRequired || got.RequiredDecision.Gate != leaf.DecisionGateIntegration ||
		got.RequiredDecision.DecisionID.Value != "dec-9" || got.Resolution.IsSet() {
		t.Errorf("escalation = %+v", got)
	}
	resolved, err := DecodeEscalation([]byte(escalationJSON(
		`,"resolution":{"outcome":"approved","resolved_by":"user-2","resolved_at":"2026-01-01T00:00:`+
			`00Z"}`)), DefaultLimits())
	if err != nil || resolved.Resolution.Value.Outcome != leaf.DecisionOutcomeApproved {
		t.Errorf("resolved escalation: %v %+v", err, resolved)
	}
	for name, doc := range map[string]string{
		"no required decision": strings.Replace(
			escalationJSON(""), `"required_decision":{"gate":"integration","decision_id":"dec-9"},`, ``, 1,
		),
		"empty decision": strings.Replace(
			escalationJSON(""), `{"gate":"integration","decision_id":"dec-9"}`, `{}`, 1,
		),
		"bad gate":      strings.Replace(escalationJSON(""), `"integration"`, `"merge"`, 1),
		"bad kind":      strings.Replace(escalationJSON(""), `"approval_required"`, `"panic"`, 1),
		"empty context": strings.Replace(escalationJSON(""), `"the base moved"`, `""`, 1),
		"bad resolution": escalationJSON(
			`,"resolution":{"outcome":"maybe","resolved_by":"u","resolved_at":"2026-01-01T00:00:00Z"}`,
		),
		"resolution no actor": escalationJSON(
			`,"resolution":{"outcome":"approved","resolved_at":"2026-01-01T00:00:00Z"}`,
		),
		"unknown key": escalationJSON(`,"snooze":true`),
	} {
		if _, err := DecodeEscalation([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}
