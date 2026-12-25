package l1_test

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func validIntentDigest() leaf.Digest {
	return leaf.Digest(strings.Repeat("b", 64))
}

func validIntentEvent(effectID leaf.EffectID, digest leaf.Digest) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectIntended,
		RecordID: string(effectID), ContentDigest: digest,
	}
}

func validIntentAck(rowID string) l1.JournalAck {
	return l1.JournalAck{
		Rows: 1, FirstSequence: 9, LastSequence: 9, LastRowID: rowID,
		HeadHash: strings.Repeat("c", 64),
	}
}

func TestNewEffectIntentReceiptRequiresSingleRowAck(t *testing.T) {
	const (
		runID       = leaf.RunID("11111111-2222-4333-8444-555555555555")
		effectID    = leaf.EffectID("effect-11111111-2222-4333-8444-555555555555-step-1-round-1")
		operationID = "git-commit-11111111-2222-4333-8444-555555555555-1-round-1"
		envelopeID  = "row-envelope-1"
	)
	digest := validIntentDigest()
	event := validIntentEvent(effectID, digest)
	ack := validIntentAck(envelopeID)
	receipt, err := l1.NewEffectIntentReceipt(runID, effectID, operationID, event, digest, ack)
	if err != nil {
		t.Fatalf("valid receipt refused: %v", err)
	}
	if receipt.RowID != envelopeID || receipt.Sequence != 9 || receipt.HeadHash != ack.HeadHash ||
		receipt.RunID != runID || receipt.EffectID != effectID ||
		receipt.OperationID != operationID || receipt.IntentDigest != digest {
		t.Fatalf("receipt = %+v", receipt)
	}

	type receiptFields struct {
		run       leaf.RunID
		effect    leaf.EffectID
		operation string
		event     schemas.FactoryEvent
		digest    leaf.Digest
		ack       l1.JournalAck
	}
	cases := map[string]func(*receiptFields){
		"empty run id":          func(f *receiptFields) { f.run = "" },
		"invalid run id":        func(f *receiptFields) { f.run = "run\nid" },
		"empty effect id":       func(f *receiptFields) { f.effect = "" },
		"empty operation id":    func(f *receiptFields) { f.operation = "" },
		"invalid intent digest": func(f *receiptFields) { f.digest = "short" },
		"short head hash":       func(f *receiptFields) { f.ack.HeadHash = "abc" },
		"uppercase head hash":   func(f *receiptFields) { f.ack.HeadHash = strings.Repeat("C", 64) },
		"multi row ack":         func(f *receiptFields) { f.ack.Rows = 2 },
		"zero rows":             func(f *receiptFields) { f.ack.Rows = 0 },
		"sequence mismatch":     func(f *receiptFields) { f.ack.LastSequence = f.ack.FirstSequence + 1 },
		"zero first sequence":   func(f *receiptFields) { f.ack.FirstSequence, f.ack.LastSequence = 0, 0 },
		"empty row id":          func(f *receiptFields) { f.ack.LastRowID = "" },
		"blank row id":          func(f *receiptFields) { f.ack.LastRowID = " " },
		"wrong event digest": func(f *receiptFields) {
			f.event.ContentDigest = leaf.Digest(strings.Repeat("d", 64))
		},
		"wrong event version": func(f *receiptFields) { f.event.Version = 2 },
		"wrong event type":    func(f *receiptFields) { f.event.Type = schemas.FactoryEventEffectFinished },
		"wrong event record id": func(f *receiptFields) {
			f.event.RecordID = "effect-11111111-2222-4333-8444-555555555555-step-1-round-2"
		},
		"invalid event record id": func(f *receiptFields) { f.event.RecordID = "bad" },
		"event run id mismatch":   func(f *receiptFields) { f.event.RunID = schemas.Set(leaf.RunID("other-run")) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			fields := receiptFields{
				run: runID, effect: effectID, operation: operationID,
				event: event, digest: digest, ack: ack,
			}
			mutate(&fields)
			if _, err := l1.NewEffectIntentReceipt(
				fields.run, fields.effect, fields.operation, fields.event, fields.digest, fields.ack,
			); err == nil {
				t.Fatalf("%s accepted", name)
			}
		})
	}

	t.Run("matching event run id accepted", func(t *testing.T) {
		withRun := event
		withRun.RunID = schemas.Set(runID)
		if _, err := l1.NewEffectIntentReceipt(runID, effectID, operationID, withRun, digest, ack); err != nil {
			t.Fatalf("matching event run ID refused: %v", err)
		}
	})
}

//nolint:gocognit // The test checks every effect and operation ID refusal together.
func TestEffectIDRoundTrip(t *testing.T) {
	const runID = leaf.RunID("11111111-2222-4333-8444-555555555555")
	for _, tc := range []struct{ step, round int }{{1, 1}, {2, 1}, {1, 2}} {
		effectID, err := l1.EffectID(runID, tc.step, tc.round)
		if err != nil {
			t.Fatal(err)
		}
		gotRun, gotStep, gotRound, parseErr := l1.ParseEffectID(effectID)
		if parseErr != nil || gotRun != runID || gotStep != tc.step || gotRound != tc.round {
			t.Fatalf("ParseEffectID(%q) = %q, %d, %d, %v", effectID, gotRun, gotStep, gotRound, parseErr)
		}
		operationID, opErr := l1.OperationID(runID, tc.step, tc.round)
		if opErr != nil || operationID == "" {
			t.Fatalf("OperationID(%d,%d) = %q, %v", tc.step, tc.round, operationID, opErr)
		}
	}
	for _, tc := range []struct {
		name        string
		runID       leaf.RunID
		step, round int
	}{
		{"zero step", runID, 0, 1},
		{"negative step", runID, -1, 1},
		{"zero round", runID, 1, 0},
		{"empty run", "", 1, 1},
	} {
		if _, err := l1.EffectID(tc.runID, tc.step, tc.round); err == nil {
			t.Errorf("%s accepted effect ID", tc.name)
		}
		if _, err := l1.OperationID(tc.runID, tc.step, tc.round); err == nil {
			t.Errorf("%s accepted operation ID", tc.name)
		}
	}
	for _, bad := range []leaf.EffectID{
		"effect-run-step-1-round-0", "effect-run-step-1", "effect--step-1-round-1",
		"effect-run-step-01-round-1", "effect-run-step-1-round-1-extra", "",
	} {
		if _, _, _, err := l1.ParseEffectID(bad); err == nil {
			t.Errorf("ParseEffectID(%q) accepted", bad)
		}
	}
}
