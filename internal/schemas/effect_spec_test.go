package schemas

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func effectJSON(extra string) string {
	return `{"schema_version":1,"effect_id":"eff-1","run_id":"run-1","operation_id":"op-1","idempotency_key":"k-123",` +
		`"kind":"ref_update","preconditions":[{"name":"expected_old_ref","value":` +
		`"` + specSHA + `"}]` +
		extra + `}`
}

func TestEffectWithoutIdempotencyKeyIsRejected(t *testing.T) {
	t.Parallel()

	got, err := DecodeEffectIntent([]byte(effectJSON("")), DefaultLimits())
	wantPreconditions := []EffectPrecondition{{Name: "expected_old_ref", Value: specSHA}}
	if err != nil || got.IdempotencyKey != "k-123" || !slices.Equal(got.Preconditions, wantPreconditions) ||
		got.PinnedCommitDate != Absent[string]() {
		t.Fatalf("effect = %+v, want the authored key and precondition without a pinned date: %v", got, err)
	}
	noKey := strings.Replace(effectJSON(""), `"idempotency_key":"k-123",`, "", 1)
	_, err = DecodeEffectIntent([]byte(noKey), DefaultLimits())
	assertIssueAt(t, err, "idempotency_key", IssueInvalidType)
	emptyKey := strings.Replace(effectJSON(""), `"k-123"`, `""`, 1)
	_, err = DecodeEffectIntent([]byte(emptyKey), DefaultLimits())
	assertIssueAt(t, err, "idempotency_key", IssueTooSmall)
	for name, doc := range map[string]string{
		"missing id":   strings.Replace(effectJSON(""), `"effect_id":"eff-1",`, ``, 1),
		"missing op":   strings.Replace(effectJSON(""), `"operation_id":"op-1",`, ``, 1),
		"bad kind":     strings.Replace(effectJSON(""), `"ref_update"`, `"teleport"`, 1),
		"unknown key":  effectJSON(`,"force":true`),
		"bad pin date": effectJSON(`,"pinned_commit_date":"soon"`),
		"empty pre":    strings.Replace(effectJSON(""), `"name":"expected_old_ref"`, `"name":""`, 1),
	} {
		if _, rejectErr := DecodeEffectIntent([]byte(doc), DefaultLimits()); rejectErr == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
	pinned, err := DecodeEffectIntent(
		[]byte(effectJSON(`,"pinned_commit_date":"2026-01-01T00:00:00Z"`)), DefaultLimits(),
	)
	if err != nil || pinned.PinnedCommitDate != Set("2026-01-01T00:00:00Z") || pinned.EffectID != "eff-1" {
		t.Errorf("a pinned commit date is content: %v %+v", err, pinned)
	}
}

func TestUnknownExternalOutcomeIsRepresented(t *testing.T) {
	t.Parallel()

	unknown, err := DecodeFactoryEvent(
		[]byte(eventJSON("factory.effect.outcome_unknown", "eff-1", "")), DefaultLimits(),
	)
	if err != nil || unknown.Type != FactoryEventEffectOutcomeUnknown || unknown.ObservedResult.IsSet() ||
		unknown.EffectStatus.IsSet() {
		t.Fatalf("an unknown outcome must decode without a result: %v %+v", err, unknown)
	}
	if got := unknown.RecordID; got != "eff-1" {
		t.Errorf("the logical effect ID must stay the identity of the effect: %q", got)
	}
	done, err := DecodeFactoryEvent(
		[]byte(eventJSON("factory.effect.finished", "eff-1", `,"status":"succeeded","observed_result":"ref moved"`)),
		DefaultLimits(),
	)
	if err != nil || done.ObservedResult.Value != "ref moved" || done.EffectStatus.Value != leaf.EffectStatusSucceeded {
		t.Errorf("succeeded effect: %v %+v", err, done)
	}
	for name, doc := range map[string]string{
		"unknown with result": eventJSON("factory.effect.outcome_unknown", "eff-1", `,"observed_result":"maybe"`),
		"unknown with status": eventJSON("factory.effect.outcome_unknown", "eff-1", `,"status":"failed"`),
		"intended result":     eventJSON("factory.effect.intended", "eff-1", `,"observed_result":"x"`),
	} {
		if _, err := DecodeFactoryEvent([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}
