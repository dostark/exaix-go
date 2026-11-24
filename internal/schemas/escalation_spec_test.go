package schemas

import (
	"slices"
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
		got.RequiredDecision.DecisionID.Value != "dec-9" || got.EscalationID != "esc-1" || got.RunID != "run-1" ||
		got.Context != "the base moved" || !slices.Equal(got.Options, []string{"approve", "reject"}) ||
		!slices.Equal(got.NotDone, []string{"merge"}) {
		t.Errorf("escalation = %+v", got)
	}
	resolved, err := DecodeFactoryEvent(
		[]byte(eventJSON("factory.escalation.resolved", "esc-1", `,"outcome":"approved","resolved_by":"user-2"`)),
		DefaultLimits(),
	)
	if err != nil || resolved.Outcome.Value != leaf.DecisionOutcomeApproved || resolved.ResolvedBy.Value != "user-2" {
		t.Errorf("resolved escalation: %v %+v", err, resolved)
	}
}

func TestEscalationRejectsMalformedDocuments(t *testing.T) {
	t.Parallel()

	noDecision := strings.Replace(
		escalationJSON(""), `"required_decision":{"gate":"integration","decision_id":"dec-9"},`, "", 1,
	)
	_, err := DecodeEscalation([]byte(noDecision), DefaultLimits())
	assertIssueAt(t, err, "required_decision", IssueInvalidType)
	for name, doc := range map[string]string{
		"empty decision": strings.Replace(
			escalationJSON(""), `{"gate":"integration","decision_id":"dec-9"}`, `{}`, 1,
		),
		"bad gate":      strings.Replace(escalationJSON(""), `"integration"`, `"merge"`, 1),
		"bad kind":      strings.Replace(escalationJSON(""), `"approval_required"`, `"panic"`, 1),
		"empty context": strings.Replace(escalationJSON(""), `"the base moved"`, `""`, 1),
		"unknown key":   escalationJSON(`,"snooze":true`),
	} {
		if _, err := DecodeEscalation([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
	for name, doc := range map[string]string{
		"bad outcome": eventJSON("factory.escalation.resolved", "esc-1", `,"outcome":"maybe","resolved_by":"u"`),
		"no actor":    eventJSON("factory.escalation.resolved", "esc-1", `,"outcome":"approved"`),
		"no outcome":  eventJSON("factory.escalation.resolved", "esc-1", `,"resolved_by":"user-2"`),
	} {
		if _, err := DecodeFactoryEvent([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}
