package l0

import (
	"encoding/json"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const testDigest leaf.Digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const testOtherDigest leaf.Digest = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// factoryEventJSON writes the journal form of an event, so a test can decode it with the schema.
func factoryEventJSON(tb testing.TB, event schemas.FactoryEvent) []byte {
	tb.Helper()
	fields := map[string]any{
		"version": event.Version, "type": event.Type, "record_id": event.RecordID,
		"content_digest": event.ContentDigest,
	}
	if event.EscalationID.IsSet() {
		fields["escalation_id"] = event.EscalationID.Value
	}
	if event.EscalationDigest.IsSet() {
		fields["escalation_digest"] = event.EscalationDigest.Value
	}
	if event.RunState.IsSet() {
		fields["state"] = event.RunState.Value
	}
	if event.GrantState.IsSet() {
		fields["state"] = event.GrantState.Value
	}
	if event.EffectStatus.IsSet() {
		fields["status"] = event.EffectStatus.Value
	}
	if event.ObservedResult.IsSet() {
		fields["observed_result"] = event.ObservedResult.Value
	}
	if event.Outcome.IsSet() {
		fields["outcome"] = event.Outcome.Value
	}
	if event.ResolvedBy.IsSet() {
		fields["resolved_by"] = event.ResolvedBy.Value
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		tb.Fatalf("encode event: %v", err)
	}
	return encoded
}

// requireValidFactoryEvent checks that the schema decodes the event and returns the same content.
func requireValidFactoryEvent(tb testing.TB, event schemas.FactoryEvent) {
	tb.Helper()
	decoded, err := schemas.DecodeFactoryEvent(factoryEventJSON(tb, event), schemas.DefaultLimits())
	if err != nil {
		tb.Fatalf("event %+v does not validate: %v", event, err)
	}
	if string(factoryEventJSON(tb, decoded)) != string(factoryEventJSON(tb, event)) {
		tb.Fatalf("decoded event differs: got %+v, want %+v", decoded, event)
	}
}
