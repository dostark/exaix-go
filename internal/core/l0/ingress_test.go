package l0

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func ingressIdentity() IngressIdentity {
	return IngressIdentity{
		TenantID: "tenant-1", Source: leaf.IngressTracker, AdapterID: "adapter-1", EventID: "evt-1",
	}
}

func ingressKey(t *testing.T, identity IngressIdentity) string {
	t.Helper()
	key, err := DeriveIngressKey(identity)
	if err != nil {
		t.Fatalf("derive ingress key: %v", err)
	}
	return key
}

func TestDeriveIngressKeyIsStableAndSeparated(t *testing.T) {
	t.Parallel()

	base := ingressIdentity()
	key := ingressKey(t, base)
	if len(key) != 64 {
		t.Fatalf("key = %q, want 64 hex characters", key)
	}
	if again := ingressKey(t, base); again != key {
		t.Errorf("redelivery key = %q, want %q", again, key)
	}

	for name, changed := range map[string]IngressIdentity{
		"tenant": {TenantID: "tenant-2", Source: base.Source, AdapterID: base.AdapterID, EventID: base.EventID},
		"source": {
			TenantID: base.TenantID, Source: leaf.IngressLocal, AdapterID: base.AdapterID, EventID: base.EventID,
		},
		"adapter":  {TenantID: base.TenantID, Source: base.Source, AdapterID: "adapter-2", EventID: base.EventID},
		"event":    {TenantID: base.TenantID, Source: base.Source, AdapterID: base.AdapterID, EventID: "evt-2"},
		"framing":  {TenantID: base.TenantID, Source: base.Source, AdapterID: "ab", EventID: "c"},
		"framing2": {TenantID: base.TenantID, Source: base.Source, AdapterID: "a", EventID: "bc"},
	} {
		if other := ingressKey(t, changed); other == key {
			t.Errorf("%s change kept the key", name)
		}
	}
	if ingressKey(t, IngressIdentity{
		TenantID: base.TenantID, Source: base.Source, AdapterID: "ab", EventID: "c",
	}) == ingressKey(t, IngressIdentity{
		TenantID: base.TenantID, Source: base.Source, AdapterID: "a", EventID: "bc",
	}) {
		t.Error("a shifted field boundary kept the key")
	}

	effectKey, err := DeriveIdempotencyKey("run-1", "op-1", leaf.EffectKindMerge, leaf.Digest(strings.Repeat("a", 64)))
	if err != nil || effectKey == key {
		t.Errorf("ingress key %q shares the effect key %q: %v", key, effectKey, err)
	}

	for name, invalid := range map[string]IngressIdentity{
		"empty tenant":   {Source: base.Source, AdapterID: base.AdapterID, EventID: base.EventID},
		"blank tenant":   {TenantID: " ", Source: base.Source, AdapterID: base.AdapterID, EventID: base.EventID},
		"invalid source": {TenantID: base.TenantID, Source: "email", AdapterID: base.AdapterID, EventID: base.EventID},
		"empty adapter": {
			TenantID: base.TenantID, Source: base.Source, EventID: base.EventID,
		},
		"spaced adapter": {
			TenantID: base.TenantID, Source: base.Source, AdapterID: " adapter-1", EventID: base.EventID,
		},
		"control adapter": {
			TenantID: base.TenantID, Source: base.Source, AdapterID: "adapter\n1", EventID: base.EventID,
		},
		"empty event": {
			TenantID: base.TenantID, Source: base.Source, AdapterID: base.AdapterID,
		},
		"control event": {
			TenantID: base.TenantID, Source: base.Source, AdapterID: base.AdapterID, EventID: "evt\x7f1",
		},
		"C1 adapter": {
			TenantID: base.TenantID, Source: base.Source, AdapterID: "adapter\u00801", EventID: base.EventID,
		},
	} {
		if got, err := DeriveIngressKey(invalid); err == nil {
			t.Errorf("%s: got %q, want an error", name, got)
		}
	}
}
