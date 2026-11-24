package schemas

import (
	"strings"
	"testing"
)

const securityEventDoc = `{"version":1,"decision_ref":"dec-1","effect_ref":"eff-1","policy_revision":"rev-3",` +
	`"outcome":"outcome_unknown","cause":"relay_crash"}`

func TestSecurityEventCarriesDecisionEffectPolicyOutcomeAndCause(t *testing.T) {
	t.Parallel()

	got, err := DecodeSecurityEvent([]byte(securityEventDoc), DefaultLimits())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Version != 1 || got.DecisionRef != "dec-1" || got.EffectRef.Value != "eff-1" ||
		got.PolicyRevision != "rev-3" ||
		got.Outcome != SecurityOutcomeUnknown || got.Cause != "relay_crash" {
		t.Errorf("event = %+v", got)
	}
}

func TestSecurityEventAcceptsEveryOutcome(t *testing.T) {
	t.Parallel()

	for _, outcome := range []string{"denied", "approval_required", "approved", "outcome_unknown"} {
		doc := strings.Replace(securityEventDoc, `"outcome_unknown"`, `"`+outcome+`"`, 1)
		event, err := DecodeSecurityEvent([]byte(doc), DefaultLimits())
		if err != nil || string(event.Outcome) != outcome || event.Cause != "relay_crash" {
			t.Errorf("outcome %q: got %+v, error %v", outcome, event, err)
		}
	}
	denial := `{"version":1,"decision_ref":"dec-1","policy_revision":"rev-3","outcome":"denied","cause":` +
		`"missing_grant"}`
	if got, err := DecodeSecurityEvent([]byte(denial), DefaultLimits()); err != nil || !got.EffectRef.IsAbsent() ||
		got.Outcome != SecurityOutcomeDenied || got.Cause != "missing_grant" {
		t.Errorf("a denial before any effect has no effect reference: %v %+v", err, got)
	}
}

func TestSecurityEventRejectsMalformedDocuments(t *testing.T) {
	t.Parallel()

	for name, doc := range map[string]string{
		"no decision": strings.Replace(securityEventDoc, `"decision_ref":"dec-1",`, ``, 1),
		"no policy":   strings.Replace(securityEventDoc, `"policy_revision":"rev-3",`, ``, 1),
		"no outcome":  strings.Replace(securityEventDoc, `"outcome":"outcome_unknown",`, ``, 1),
		"no cause":    strings.Replace(securityEventDoc, `,"cause":"relay_crash"`, ``, 1),
		"bad outcome": strings.Replace(securityEventDoc, `"outcome_unknown"`, `"shrug"`, 1),
		"new version": strings.Replace(securityEventDoc, `"version":1`, `"version":2`, 1),
		"new field":   strings.Replace(securityEventDoc, `"cause"`, `"actor":"x","cause"`, 1),
	} {
		if _, err := DecodeSecurityEvent([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}
