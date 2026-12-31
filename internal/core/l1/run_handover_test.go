package l1_test

import (
	"errors"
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

func makeTestHandoverRaw(t *testing.T, runID string, seq int) []byte {
	t.Helper()
	raw, err := schemas.EncodeHandoverPacket(schemas.HandoverPacket{
		SchemaVersion:    schemas.HandoverPacketSchemaVersion,
		RunID:            runID,
		HandoverSeq:      seq,
		FailoverCount:    1,
		TriedHarnesses:   []string{"harness-a"},
		Trigger:          schemas.HandoverTriggerQuotaExceeded,
		FromHarness:      "harness-a",
		ToHarness:        "harness-b",
		Tier:             "coder",
		SensitivityTaint: schemas.HandoverTaintNone,
		Goal:             "cross-check test",
	})
	if err != nil {
		t.Fatalf("EncodeHandoverPacket: %v", err)
	}
	return raw
}

func assertRunDirCorrupt(t *testing.T, label string, err error) {
	t.Helper()
	if dirErr, ok := errors.AsType[*l1.RunDirectoryError](err); !ok || dirErr.Category != l1.RunErrorCorrupt {
		t.Fatalf("%s err = %v, want RunErrorCorrupt", label, err)
	}
}

func assertNextHandoverSeq(t *testing.T, dir *l1.RunDirectory, want int) {
	t.Helper()
	got, err := dir.NextHandoverSeq(t.Context())
	if err != nil || got != want {
		t.Fatalf("NextHandoverSeq() = (%d, %v), want (%d, nil)", got, err, want)
	}
}

func TestFixRunDirectoryHandoverPacketCrossChecksAndNextSeq(t *testing.T) {
	t.Parallel()

	runsDir := t.TempDir()
	store, err := platform.OpenRunRoot(runsDir, l1.MapRunStoreName)
	if err != nil {
		t.Fatalf("OpenRunRoot: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	dir, err := l1.NewRunDirectory("run-handover-check", store)
	if err != nil {
		t.Fatalf("NewRunDirectory: %v", err)
	}

	assertNextHandoverSeq(t, dir, 1)

	_, err = dir.WriteHandoverPacket(t.Context(), 1, makeTestHandoverRaw(t, "other-run-id", 1))
	assertRunDirCorrupt(t, "WriteHandoverPacket(wrong RunID)", err)

	if _, writeErr := dir.WriteHandoverPacket(
		t.Context(), 1, makeTestHandoverRaw(t, "run-handover-check", 1),
	); writeErr != nil {
		t.Fatalf("WriteHandoverPacket(v1): %v", writeErr)
	}
	assertNextHandoverSeq(t, dir, 2)

	v2Path := "runs/run-handover-check/handover-v2.json"
	if writeErr := store.WriteRunFile(t.Context(), v2Path, makeTestHandoverRaw(t, "other-run-id", 2)); writeErr != nil {
		t.Fatalf("seed tampered v2: %v", writeErr)
	}
	_, err = dir.ReadHandoverPacket(t.Context(), 2)
	assertRunDirCorrupt(t, "ReadHandoverPacket(wrong RunID)", err)

	v3Path := "runs/run-handover-check/handover-v3.json"
	if writeErr := store.WriteRunFile(
		t.Context(), v3Path, makeTestHandoverRaw(t, "run-handover-check", 1),
	); writeErr != nil {
		t.Fatalf("seed tampered v3: %v", writeErr)
	}
	_, err = dir.ReadHandoverPacket(t.Context(), 3)
	assertRunDirCorrupt(t, "ReadHandoverPacket(wrong HandoverSeq)", err)

	assertNextHandoverSeq(t, dir, 4)
}
