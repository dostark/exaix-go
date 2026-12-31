package l1_test

import (
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestRunDirectoryHandoverPacketAtomicRoundTrip(t *testing.T) {
	t.Parallel()

	runsDir := t.TempDir()
	store, err := platform.OpenRunRoot(runsDir, l1.MapRunStoreName)
	if err != nil {
		t.Fatalf("OpenRunRoot: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	dir, err := l1.NewRunDirectory("run-handover-1", store)
	if err != nil {
		t.Fatalf("NewRunDirectory: %v", err)
	}

	pkt := schemas.HandoverPacket{
		SchemaVersion:    schemas.HandoverPacketSchemaVersion,
		RunID:            "run-handover-1",
		HandoverSeq:      1,
		FailoverCount:    1,
		TriedHarnesses:   []string{"harness-a"},
		Trigger:          schemas.HandoverTriggerQuotaExceeded,
		FromHarness:      "harness-a",
		ToHarness:        "harness-b",
		Tier:             "coder",
		SensitivityTaint: schemas.HandoverTaintNone,
		Goal:             "Complete handover step",
	}
	raw, err := schemas.EncodeHandoverPacket(pkt)
	if err != nil {
		t.Fatalf("EncodeHandoverPacket: %v", err)
	}

	digest, err := dir.WriteHandoverPacket(t.Context(), 1, raw)
	if err != nil {
		t.Fatalf("WriteHandoverPacket: %v", err)
	}
	if digest == "" {
		t.Fatalf("expected non-empty digest")
	}

	// Idempotent rewrite with identical bytes succeeds.
	digest2, err := dir.WriteHandoverPacket(t.Context(), 1, raw)
	if err != nil || digest2 != digest {
		t.Fatalf("idempotent WriteHandoverPacket = (%q, %v), want (%q, nil)", digest2, err, digest)
	}

	// Conflicting rewrite for the same sequence fails.
	pktConflict := pkt
	pktConflict.Goal = "Different goal"
	conflictRaw, err := schemas.EncodeHandoverPacket(pktConflict)
	if err != nil {
		t.Fatalf("EncodeHandoverPacket conflict: %v", err)
	}
	if _, conflictErr := dir.WriteHandoverPacket(t.Context(), 1, conflictRaw); conflictErr == nil {
		t.Fatalf("expected conflict error on different bytes for handover-v1.json")
	}

	// ReadHandoverPacket verifies and decodes the persisted packet.
	loaded, err := dir.ReadHandoverPacket(t.Context(), 1)
	if err != nil {
		t.Fatalf("ReadHandoverPacket: %v", err)
	}
	if loaded.FromHarness != "harness-a" || loaded.ToHarness != "harness-b" || loaded.FailoverCount != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}

	// Invalid sequence fails closed.
	if _, seqErr := dir.WriteHandoverPacket(t.Context(), 0, raw); seqErr == nil {
		t.Fatalf("expected error for seq=0")
	}
}
