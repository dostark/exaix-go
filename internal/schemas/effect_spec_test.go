package schemas

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func effectJSON(status, extra string) string {
	return `{"schema_version":1,"effect_id":"eff-1","run_id":"run-1","operation_id":"op-1","idempotency_key":"k-123",` +
		`"kind":"ref_update","status":"` + status + `","preconditions":[{"name":"expected_old_ref","value":` +
		`"` + specSHA + `"}]` +
		extra + `}`
}

func TestEffectWithoutIdempotencyKeyIsRejected(t *testing.T) {
	t.Parallel()

	if _, err := DecodeEffectIntent([]byte(effectJSON("intended", "")), DefaultLimits()); err != nil {
		t.Fatalf("an effect with a key: %v", err)
	}
	for name, doc := range map[string]string{
		"missing key":  strings.Replace(effectJSON("intended", ""), `"idempotency_key":"k-123",`, ``, 1),
		"empty key":    strings.Replace(effectJSON("intended", ""), `"k-123"`, `""`, 1),
		"missing id":   strings.Replace(effectJSON("intended", ""), `"effect_id":"eff-1",`, ``, 1),
		"missing op":   strings.Replace(effectJSON("intended", ""), `"operation_id":"op-1",`, ``, 1),
		"bad kind":     strings.Replace(effectJSON("intended", ""), `"ref_update"`, `"teleport"`, 1),
		"bad status":   effectJSON("done", ""),
		"unknown key":  effectJSON("intended", `,"force":true`),
		"bad pin date": effectJSON("intended", `,"pinned_commit_date":"soon"`),
		"empty pre":    strings.Replace(effectJSON("intended", ""), `"name":"expected_old_ref"`, `"name":""`, 1),
	} {
		if _, err := DecodeEffectIntent([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestUnknownExternalOutcomeIsRepresented(t *testing.T) {
	t.Parallel()

	unknown, err := DecodeEffectIntent([]byte(effectJSON("outcome_unknown", "")), DefaultLimits())
	if err != nil || unknown.Status != leaf.EffectStatusOutcomeUnknown || unknown.ObservedResult.IsSet() {
		t.Fatalf("an unknown outcome must decode without a result: %v %+v", err, unknown)
	}
	if got := unknown.EffectID; got != "eff-1" {
		t.Errorf("the logical effect ID must stay the identity of the effect: %q", got)
	}
	done, err := DecodeEffectIntent(
		[]byte(effectJSON("succeeded", `,"observed_result":"ref moved","pinned_commit_date":"2026-01-01T00:00:00Z"`)),
		DefaultLimits(),
	)
	if err != nil || done.ObservedResult.Value != "ref moved" || !done.PinnedCommitDate.IsSet() {
		t.Errorf("succeeded effect: %v %+v", err, done)
	}
	for name, doc := range map[string]string{
		"unknown with result": effectJSON("outcome_unknown", `,"observed_result":"maybe"`),
		"succeeded no result": effectJSON("succeeded", ""),
		"failed no result":    effectJSON("failed", ""),
		"intended result":     effectJSON("intended", `,"observed_result":"x"`),
	} {
		if _, err := DecodeEffectIntent([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}
