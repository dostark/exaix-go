package journalstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const testEffectDigestHexLen = 64

func effectTestDigest() leaf.Digest {
	return leaf.Digest(strings.Repeat("a", testEffectDigestHexLen))
}

func appendFactoryEvent(
	t *testing.T, store *Store, rowID string, runID leaf.RunID, event schemas.FactoryEvent,
) l1.JournalAck {
	t.Helper()
	ack, err := store.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		return tx.AppendFactoryEvents(runID, []l1.FactoryJournalEntry{{
			Envelope: factoryEnvelope(rowID),
			Event:    event,
		}})
	})
	if err != nil {
		t.Fatal(err)
	}
	return ack
}

func intentEvent(effectID leaf.EffectID, digest leaf.Digest) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectIntended,
		RecordID: string(effectID), ContentDigest: digest,
	}
}

func TestEffectIntentReceiptReadsCommittedIntent(t *testing.T) {
	const runID = leaf.RunID("run-read-intent")
	effectID, err := l1.EffectID(runID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	operationID, err := l1.OperationID(runID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	digest := effectTestDigest()
	event := intentEvent(effectID, digest)
	store := createdJournal(t)
	ack := appendFactoryEvent(t, store, "envelope-read-1", runID, event)
	want, err := l1.NewEffectIntentReceipt(runID, effectID, string(operationID), event, digest, ack)
	if err != nil {
		t.Fatal(err)
	}
	got, found, err := store.EffectIntentReceipt(t.Context(), runID, effectID)
	if err != nil || !found || got != want {
		t.Fatalf("EffectIntentReceipt = %+v, %v, %v; want %+v", got, found, err, want)
	}
	if verifyErr := store.VerifyEffectIntent(t.Context(), got); verifyErr != nil {
		t.Fatalf("VerifyEffectIntent(read receipt) = %v", verifyErr)
	}
	missingID, err := l1.EffectID(runID, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err = store.EffectIntentReceipt(t.Context(), runID, missingID); err != nil || found {
		t.Fatalf("missing receipt found=%v err=%v, want absent", found, err)
	}
}

//nolint:gocognit,gocyclo // Bounded receipt branch cases cover ordering, effects, malformed rows and IDs.
func TestEffectIntentReceiptBranches(t *testing.T) {
	t.Run("latest matching row wins and other effects are skipped", func(t *testing.T) {
		const runID = leaf.RunID("run-receipt-order")
		effect1, err := l1.EffectID(runID, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		effect2, err := l1.EffectID(runID, 2, 1)
		if err != nil {
			t.Fatal(err)
		}
		firstDigest := leaf.Digest(strings.Repeat("1", testEffectDigestHexLen))
		secondDigest := leaf.Digest(strings.Repeat("2", testEffectDigestHexLen))
		store := createdJournal(t)
		appendFactoryEvent(t, store, "intent-1", runID, intentEvent(effect1, firstDigest))
		appendFactoryEvent(t, store, "intent-other", runID, intentEvent(effect2, firstDigest))
		secondAck := appendFactoryEvent(t, store, "intent-2", runID, intentEvent(effect1, secondDigest))
		got, found, err := store.EffectIntentReceipt(t.Context(), runID, effect1)
		if err != nil || !found {
			t.Fatalf("EffectIntentReceipt = %+v, %v, %v; want latest row", got, found, err)
		}
		if got.RowID != "intent-2" || got.IntentDigest != secondDigest ||
			got.Sequence != secondAck.LastSequence || got.HeadHash != secondAck.HeadHash {
			t.Fatalf("receipt = %+v, want second row %+v", got, secondAck)
		}
		other, found, err := store.EffectIntentReceipt(t.Context(), runID, effect2)
		if err != nil || !found || other.RowID != "intent-other" || other.IntentDigest != firstDigest {
			t.Fatalf("other effect receipt = %+v, %v, %v", other, found, err)
		}
	})
	t.Run("malformed effect row fails closed", func(t *testing.T) {
		const runID = leaf.RunID("run-receipt-malformed")
		effectID, err := l1.EffectID(runID, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		store := createdJournal(t)
		insertRawJournalRow(t, store, "malformed-intent", string(runID),
			string(schemas.FactoryEventEffectIntended), "{")
		if _, found, err := store.EffectIntentReceipt(t.Context(), runID, effectID); err == nil || found {
			t.Fatalf("malformed row found=%v err=%v, want error", found, err)
		}
	})
	t.Run("invalid identities fail closed", func(t *testing.T) {
		const runID = leaf.RunID("run-receipt-invalid")
		otherRun := leaf.RunID("run-receipt-other")
		effectID, err := l1.EffectID(runID, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		otherEffect, err := l1.EffectID(otherRun, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		store := createdJournal(t)
		for name, call := range map[string]struct {
			runID    leaf.RunID
			effectID leaf.EffectID
		}{
			"invalid run id":       {runID: "bad run", effectID: effectID},
			"invalid effect id":    {runID: runID, effectID: "bad-effect"},
			"foreign effect run":   {runID: runID, effectID: otherEffect},
			"empty run and effect": {runID: "", effectID: ""},
		} {
			t.Run(name, func(t *testing.T) {
				if _, found, callErr := store.EffectIntentReceipt(
					t.Context(), call.runID, call.effectID,
				); callErr == nil || found {
					t.Fatalf("EffectIntentReceipt(%q, %q) found=%v err=%v, want error",
						call.runID, call.effectID, found, callErr)
				}
			})
		}
	})
}

//nolint:gocognit // The verifier test checks valid, tampered and missing rows together.
func TestVerifyEffectIntent(t *testing.T) {
	const runID = leaf.RunID("run-verify-intent")
	effectID, err := l1.EffectID(runID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	operationID, err := l1.OperationID(runID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	digest := effectTestDigest()
	event := intentEvent(effectID, digest)
	store := createdJournal(t)
	ack := appendFactoryEvent(t, store, "envelope-1", runID, event)
	receipt, err := l1.NewEffectIntentReceipt(runID, effectID, string(operationID), event, digest, ack)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.VerifyEffectIntent(t.Context(), receipt); err != nil {
		t.Fatalf("VerifyEffectIntent valid = %v", err)
	}

	cases := map[string]func(*l1.EffectIntentReceipt){
		"run mismatch":   func(r *l1.EffectIntentReceipt) { r.RunID = "other-run" },
		"invalid run id": func(r *l1.EffectIntentReceipt) { r.RunID = "" },
		"missing row":    func(r *l1.EffectIntentReceipt) { r.RowID = "missing-row" },
		"wrong sequence": func(r *l1.EffectIntentReceipt) { r.Sequence++ },
		"wrong head hash": func(r *l1.EffectIntentReceipt) {
			r.HeadHash = strings.Repeat("f", 64)
		},
		"wrong digest": func(r *l1.EffectIntentReceipt) {
			r.IntentDigest = leaf.Digest(strings.Repeat("b", 64))
		},
		"wrong effect id": func(r *l1.EffectIntentReceipt) {
			other, idErr := l1.EffectID(runID, 1, 2)
			if idErr != nil {
				t.Fatal(idErr)
			}
			r.EffectID = other
		},
		"wrong operation id": func(r *l1.EffectIntentReceipt) { r.OperationID = "other-operation" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			bad := receipt
			mutate(&bad)
			if err := store.VerifyEffectIntent(t.Context(), bad); err == nil {
				t.Fatalf("%s accepted", name)
			}
		})
	}

	t.Run("trace derives run id", func(t *testing.T) {
		otherStore := createdJournal(t)
		otherAck := appendFactoryEvent(t, otherStore, "envelope-1", "other-run", event)
		otherReceipt, receiptErr := l1.NewEffectIntentReceipt(
			runID, effectID, string(operationID), event, digest, otherAck,
		)
		if receiptErr != nil {
			t.Fatal(receiptErr)
		}
		if err := otherStore.VerifyEffectIntent(t.Context(), otherReceipt); err == nil {
			t.Fatal("row on another trace accepted")
		}
	})

	for name, payload := range map[string]string{
		"malformed payload": "{",
		"tampered payload": `{"version":1,"type":"factory.effect.finished","record_id":"` +
			string(effectID) + `","content_digest":"` + string(digest) +
			`","status":"succeeded","observed_result":"x"}`,
		"wrong action": `{"version":1,"type":"factory.effect.intended","record_id":"` +
			string(effectID) + `","content_digest":"` + string(digest) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			tampered := createdJournal(t)
			tamperedAck := appendFactoryEvent(t, tampered, "envelope-1", runID, event)
			tamperedReceipt, receiptErr := l1.NewEffectIntentReceipt(
				runID, effectID, string(operationID), event, digest, tamperedAck,
			)
			if receiptErr != nil {
				t.Fatal(receiptErr)
			}
			action := "factory.effect.intended"
			if name == "wrong action" {
				action = "factory.effect.finished"
			}
			if _, err := tampered.db.ExecContext(t.Context(),
				"UPDATE activity SET payload = ?, action_type = ? WHERE id = ?",
				payload, action, "envelope-1"); err != nil {
				t.Fatal(err)
			}
			if err := tampered.VerifyEffectIntent(t.Context(), tamperedReceipt); err == nil {
				t.Fatalf("%s accepted", name)
			}
		})
	}
}

// testEffectSlotReader serves selected effect slots and records each requested key.
type testEffectSlotReader struct {
	slots map[string][]byte
	calls []slotReadCall
	err   error
}

type slotReadCall struct {
	runID leaf.RunID
	step  int
	round int
}

func slotKey(runID leaf.RunID, step, round int) string {
	return fmt.Sprintf("%s/%d/%d", runID, step, round)
}

//nolint:gocritic // Test slot reader returns bytes, presence and error.
func (r *testEffectSlotReader) EffectSlot(
	_ context.Context, runID leaf.RunID, step, round int,
) ([]byte, bool, error) {
	r.calls = append(r.calls, slotReadCall{runID: runID, step: step, round: round})
	if r.err != nil {
		return nil, false, r.err
	}
	raw, ok := r.slots[slotKey(runID, step, round)]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), raw...), true, nil
}

func testEffectIntentBytes(
	t *testing.T, runID leaf.RunID, step, round int, effectID leaf.EffectID,
) []byte {
	t.Helper()
	operationID, err := l1.OperationID(runID, step, round)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := schemas.EncodeEffectIntent(schemas.EffectIntent{
		EffectID: effectID, RunID: runID, OperationID: operationID,
		IdempotencyKey: "idem-" + string(effectID), Kind: leaf.EffectKindRefUpdate,
		Preconditions: []schemas.EffectPrecondition{{Name: "base_commit", Value: string(leaf.RunID("base"))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func appendEffectEvent(
	t *testing.T, store *Store, rowID string, runID leaf.RunID, event schemas.FactoryEvent,
) {
	t.Helper()
	appendFactoryEvent(t, store, rowID, runID, event)
}

func decodedIntentForTest(
	t *testing.T, runID leaf.RunID, step, round int, effectID leaf.EffectID,
) schemas.EffectIntent {
	t.Helper()
	raw := testEffectIntentBytes(t, runID, step, round, effectID)
	intent, err := schemas.DecodeEffectIntent(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return intent
}

func effectFinishedEvent(
	effectID leaf.EffectID, digest leaf.Digest, status leaf.EffectStatus, observed string,
) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectFinished,
		RecordID: string(effectID), ContentDigest: digest,
		EffectStatus: schemas.Set(status), ObservedResult: schemas.Set(observed),
	}
}

func effectUnknownEvent(effectID leaf.EffectID, digest leaf.Digest) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectOutcomeUnknown,
		RecordID: string(effectID), ContentDigest: digest,
	}
}

func testEffectIntentDigest(
	t *testing.T, runID leaf.RunID, step, round int, effectID leaf.EffectID,
) leaf.Digest {
	t.Helper()
	raw := testEffectIntentBytes(t, runID, step, round, effectID)
	sum := sha256.Sum256(raw)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

//nolint:unparam // Test helper keeps explicit identity inputs.
func appendEffectIntentForTest(
	t *testing.T, store *Store, runID leaf.RunID, step, round int,
) (leaf.EffectID, leaf.Digest) {
	t.Helper()
	effectID, err := l1.EffectID(runID, step, round)
	if err != nil {
		t.Fatal(err)
	}
	digest := testEffectIntentDigest(t, runID, step, round, effectID)
	appendEffectEvent(t, store, fmt.Sprintf("intent-%d-%d", step, round), runID, intentEvent(effectID, digest))
	return effectID, digest
}

//nolint:gocognit,gocyclo // The progress test checks slot selection, statuses and malformed rows together.
func TestRunStepProgressIncludesEffectIntentAndStatus(t *testing.T) {
	const runID = leaf.RunID("11111111-2222-4333-8444-555555555555")
	t.Run("slot read selects only selected step and round", func(t *testing.T) {
		store := createdJournal(t)
		effectID, _ := l1.EffectID(runID, 1, 1)
		reader := &testEffectSlotReader{slots: map[string][]byte{
			slotKey(runID, 1, 1): testEffectIntentBytes(t, runID, 1, 1, effectID),
		}}
		store.SetRunSlotReader(reader)
		progress, err := store.RunStepProgress(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		want := decodedIntentForTest(t, runID, 1, 1, effectID)
		if progress.EffectIntent == nil || !reflect.DeepEqual(*progress.EffectIntent, want) ||
			progress.EffectStatus != "" {
			t.Fatalf("progress = %+v", progress)
		}
		if len(reader.calls) != 1 || reader.calls[0] != (slotReadCall{runID: runID, step: 1, round: 1}) {
			t.Fatalf("slot reads = %+v", reader.calls)
		}
	})

	t.Run("missing reader fails closed", func(t *testing.T) {
		store := createdJournal(t)
		store.SetRunSlotReader(nil)
		if _, err := store.RunStepProgress(t.Context(), runID); !errors.Is(err, ErrRunSlotReaderMissing) {
			t.Fatalf("RunStepProgress error = %v, want ErrRunSlotReaderMissing", err)
		}
	})

	statusCases := []struct {
		name string
		want leaf.EffectStatus
	}{
		{"intended", leaf.EffectStatusIntended},
		{"outcome_unknown", leaf.EffectStatusOutcomeUnknown},
		{"succeeded", leaf.EffectStatusSucceeded},
		{"failed", leaf.EffectStatusFailed},
	}
	for _, tc := range statusCases {
		t.Run(tc.name, func(t *testing.T) {
			store := createdJournal(t)
			effectID, digest := appendEffectIntentForTest(t, store, runID, 1, 1)
			reader := &testEffectSlotReader{slots: map[string][]byte{
				slotKey(runID, 1, 1): testEffectIntentBytes(t, runID, 1, 1, effectID),
			}}
			store.SetRunSlotReader(reader)
			switch tc.name {
			case "outcome_unknown":
				appendEffectEvent(t, store, "effect-2", runID, effectUnknownEvent(effectID, digest))
			case "succeeded":
				appendEffectEvent(t, store, "effect-2", runID,
					effectFinishedEvent(effectID, digest, leaf.EffectStatusSucceeded, "commit-1"))
			case "failed":
				appendEffectEvent(t, store, "effect-2", runID,
					effectFinishedEvent(effectID, digest, leaf.EffectStatusFailed, "failed"))
			}
			progress, err := store.RunStepProgress(t.Context(), runID)
			if err != nil {
				t.Fatal(err)
			}
			if progress.EffectIntent == nil || progress.EffectStatus != tc.want {
				t.Fatalf("progress = %+v, want status %q", progress, tc.want)
			}
		})
	}

	t.Run("illegal matching events fail closed", func(t *testing.T) {
		store := createdJournal(t)
		effectID := mustEffectID(t, runID, 1, 1)
		appendEffectEvent(t, store, "bad-finished", runID, effectFinishedEvent(
			effectID, effectTestDigest(), leaf.EffectStatusSucceeded, "commit-1",
		))
		if _, err := store.RunStepProgress(t.Context(), runID); !errors.Is(err, l0.ErrIllegalEffectTransition) {
			t.Fatalf("out-of-order error = %v, want ErrIllegalEffectTransition", err)
		}
		malformed := createdJournal(t)
		insertRawJournalRow(t, malformed, "bad-effect", string(runID),
			string(schemas.FactoryEventEffectIntended), "{")
		if _, err := malformed.RunStepProgress(t.Context(), runID); !errors.Is(err, l0.ErrIllegalEffectTransition) {
			t.Fatalf("malformed error = %v, want ErrIllegalEffectTransition", err)
		}
	})
}

func TestRunStepProgressRejectsInvalidEffectSlot(t *testing.T) {
	const runID = leaf.RunID("11111111-2222-4333-8444-555555555555")
	t.Run("missing slot with matching intent event fails closed", func(t *testing.T) {
		store := createdJournal(t)
		appendEffectIntentForTest(t, store, runID, 1, 1)
		store.SetRunSlotReader(&testEffectSlotReader{})
		if _, err := store.RunStepProgress(t.Context(), runID); !errors.Is(err, l0.ErrEffectSlotInvalid) {
			t.Fatalf("RunStepProgress error = %v, want ErrEffectSlotInvalid", err)
		}
	})

	t.Run("tampered slot digest fails closed", func(t *testing.T) {
		store := createdJournal(t)
		effectID, _ := appendEffectIntentForTest(t, store, runID, 1, 1)
		operationID, err := l1.OperationID(runID, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		tampered, err := schemas.EncodeEffectIntent(schemas.EffectIntent{
			EffectID: effectID, RunID: runID, OperationID: operationID,
			IdempotencyKey: "tampered", Kind: leaf.EffectKindRefUpdate,
			Preconditions: []schemas.EffectPrecondition{{
				Name: "base_commit", Value: string(leaf.RunID("base")),
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		store.SetRunSlotReader(&testEffectSlotReader{slots: map[string][]byte{
			slotKey(runID, 1, 1): tampered,
		}})
		if _, err := store.RunStepProgress(t.Context(), runID); !errors.Is(err, l0.ErrEffectSlotInvalid) {
			t.Fatalf("RunStepProgress error = %v, want ErrEffectSlotInvalid", err)
		}
	})
}

// A slot whose content cannot be used is damage of one run. It is not a contradiction of the journal.
func TestRunStepProgressRejectsForeignEffectSlot(t *testing.T) {
	const runID = leaf.RunID("11111111-2222-4333-8444-555555555555")
	otherRun := leaf.RunID("22222222-2222-4333-8444-555555555555")
	for name, raw := range map[string][]byte{
		"undecodable content": []byte("{"),
		"another run":         testEffectIntentBytes(t, otherRun, 1, 1, mustEffectID(t, otherRun, 1, 1)),
		"another effect":      testEffectIntentBytes(t, runID, 2, 1, mustEffectID(t, runID, 2, 1)),
	} {
		for _, journaled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, intent row %t", name, journaled), func(t *testing.T) {
				store := createdJournal(t)
				if journaled {
					appendEffectIntentForTest(t, store, runID, 1, 1)
				}
				store.SetRunSlotReader(&testEffectSlotReader{slots: map[string][]byte{slotKey(runID, 1, 1): raw}})
				_, err := store.RunStepProgress(t.Context(), runID)
				if !errors.Is(err, l0.ErrEffectSlotInvalid) || errors.Is(err, l0.ErrIllegalEffectTransition) {
					t.Fatalf("RunStepProgress error = %v, want only ErrEffectSlotInvalid", err)
				}
			})
		}
	}
}

//nolint:gocognit,gocyclo // The progress test checks round tracking and pending attempts together.
func TestRunStepProgressTracksCommittedRounds(t *testing.T) {
	const runID = leaf.RunID("11111111-2222-4333-8444-555555555555")
	t.Run("failed round raises next round while commit stays", func(t *testing.T) {
		store := createdJournal(t)
		appendRawPayloadRow(t, store, "commit-1", "git.commit.created", map[string]any{
			"run_id": runID, "step": 1, "round": 1, "commit": execTestCommitA, "tree": execTestTreeA,
		})
		effectID, digest := appendEffectIntentForTest(t, store, runID, 1, 2)
		appendEffectEvent(t, store, "effect-failed", runID,
			effectFinishedEvent(effectID, digest, leaf.EffectStatusFailed, "failed"))
		progress, err := store.RunStepProgress(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if progress.Committed != 1 || progress.CommittedRound != 1 || progress.Round != 2 ||
			progress.Head != execTestCommitA ||
			progress.PendingStep != 2 || progress.PendingRound != 1 {
			t.Fatalf("progress = %+v", progress)
		}
		if next, nextErr := l1.NextRound(progress, 1); nextErr != nil || next != 3 {
			t.Fatalf("NextRound(1) = %d, %v; want 3", next, nextErr)
		}
		if next, nextErr := l1.NextRound(progress, 2); nextErr != nil || next != 1 {
			t.Fatalf("NextRound(2) = %d, %v; want 1", next, nextErr)
		}
		if _, nextErr := l1.NextRound(progress, 3); nextErr == nil {
			t.Fatal("NextRound(3) succeeded")
		}
	})

	t.Run("pending attempt step and round select slot", func(t *testing.T) {
		store := createdJournal(t)
		appendRawPayloadRow(t, store, "commit-1", "git.commit.created", map[string]any{
			"run_id": runID, "step": 1, "round": 1, "commit": execTestCommitA, "tree": execTestTreeA,
		})
		appendRawPayloadRow(t, store, "started-repair", "execution.step.started", map[string]any{
			"run_id": runID, "step": 1, "round": 2, "attempt_id": execTestAttemptA,
			"base_commit": execTestCommitA,
		})
		effectID, _ := l1.EffectID(runID, 1, 2)
		reader := &testEffectSlotReader{slots: map[string][]byte{
			slotKey(runID, 1, 1): testEffectIntentBytes(t, runID, 1, 1, mustEffectID(t, runID, 1, 1)),
			slotKey(runID, 1, 2): testEffectIntentBytes(t, runID, 1, 2, effectID),
		}}
		store.SetRunSlotReader(reader)
		progress, err := store.RunStepProgress(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if progress.PendingStep != 1 || progress.PendingRound != 2 || progress.AttemptID != execTestAttemptA {
			t.Fatalf("progress = %+v", progress)
		}
		if len(reader.calls) != 1 || reader.calls[0] != (slotReadCall{runID: runID, step: 1, round: 2}) {
			t.Fatalf("slot reads = %+v", reader.calls)
		}
	})
}

func mustEffectID(t *testing.T, runID leaf.RunID, step, round int) leaf.EffectID {
	t.Helper()
	id, err := l1.EffectID(runID, step, round)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

//nolint:gocognit,gocyclo // The selection test checks every pending and malformed branch together.
func TestRunStepProgressSelectsPendingCommittedRound(t *testing.T) {
	const runID = leaf.RunID("11111111-2222-4333-8444-555555555555")
	t.Run("greatest non-terminal committed round before next step", func(t *testing.T) {
		store := createdJournal(t)
		appendRawPayloadRow(t, store, "commit-1", "git.commit.created", map[string]any{
			"run_id": runID, "step": 1, "round": 1, "commit": execTestCommitA, "tree": execTestTreeA,
		})
		effectID2, _ := appendEffectIntentForTest(t, store, runID, 1, 2)
		reader := &testEffectSlotReader{slots: map[string][]byte{
			slotKey(runID, 1, 2): testEffectIntentBytes(t, runID, 1, 2, effectID2),
		}}
		store.SetRunSlotReader(reader)
		progress, err := store.RunStepProgress(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if progress.PendingStep != 1 || progress.PendingRound != 2 ||
			progress.EffectIntent == nil || progress.EffectStatus != leaf.EffectStatusIntended {
			t.Fatalf("round 2 progress = %+v", progress)
		}
		if len(reader.calls) != 1 || reader.calls[0] != (slotReadCall{runID: runID, step: 1, round: 2}) {
			t.Fatalf("slot reads = %+v", reader.calls)
		}
		effectID3, digest3 := appendEffectIntentForTest(t, store, runID, 1, 3)
		appendEffectEvent(t, store, "round-3-unknown", runID, effectUnknownEvent(effectID3, digest3))
		reader.slots[slotKey(runID, 1, 3)] = testEffectIntentBytes(t, runID, 1, 3, effectID3)
		reader.calls = nil
		progress, err = store.RunStepProgress(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if progress.PendingStep != 1 || progress.PendingRound != 3 ||
			progress.EffectStatus != leaf.EffectStatusOutcomeUnknown {
			t.Fatalf("round 3 progress = %+v", progress)
		}
		if len(reader.calls) != 1 || reader.calls[0].round != 3 {
			t.Fatalf("slot reads = %+v", reader.calls)
		}
	})

	t.Run("started repair row selects committed step and next round", func(t *testing.T) {
		store := createdJournal(t)
		appendRawPayloadRow(t, store, "commit-1", "git.commit.created", map[string]any{
			"run_id": runID, "step": 1, "round": 1, "commit": execTestCommitA, "tree": execTestTreeA,
		})
		appendRawPayloadRow(t, store, "started-repair", "execution.step.started", map[string]any{
			"run_id": runID, "step": 1, "round": 2, "attempt_id": execTestAttemptA,
			"base_commit": execTestCommitA,
		})
		appendAttemptTerminal(t, store, "finished-repair", "attempt.finished", execTestAttemptA, "")
		reader := &testEffectSlotReader{}
		store.SetRunSlotReader(reader)
		progress, err := store.RunStepProgress(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if progress.PendingStep != 1 || progress.PendingRound != 2 ||
			progress.AttemptID != "" || progress.EffectIntent != nil {
			t.Fatalf("started repair progress = %+v", progress)
		}
		if len(reader.calls) != 1 || reader.calls[0] != (slotReadCall{runID: runID, step: 1, round: 2}) {
			t.Fatalf("slot reads = %+v", reader.calls)
		}
	})

	t.Run("terminal failed round falls to next step", func(t *testing.T) {
		store := createdJournal(t)
		appendRawPayloadRow(t, store, "commit-1", "git.commit.created", map[string]any{
			"run_id": runID, "step": 1, "round": 1, "commit": execTestCommitA, "tree": execTestTreeA,
		})
		effectID, digest := appendEffectIntentForTest(t, store, runID, 1, 2)
		appendEffectEvent(t, store, "failed-2", runID,
			effectFinishedEvent(effectID, digest, leaf.EffectStatusFailed, "failed"))
		reader := &testEffectSlotReader{}
		store.SetRunSlotReader(reader)
		progress, err := store.RunStepProgress(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if progress.PendingStep != 2 || progress.PendingRound != 1 ||
			progress.Committed != 1 || progress.Round != 2 {
			t.Fatalf("terminal failed progress = %+v", progress)
		}
		if len(reader.calls) != 1 || reader.calls[0] != (slotReadCall{runID: runID, step: 2, round: 1}) {
			t.Fatalf("slot reads = %+v", reader.calls)
		}
	})

	t.Run("malformed or out-of-order committed effect rows fail closed", func(t *testing.T) {
		for name, appendFn := range map[string]func(*Store){
			"out-of-order": func(s *Store) {
				effectID, digest := mustEffectID(t, runID, 1, 2), effectTestDigest()
				appendEffectEvent(t, s, "bad", runID,
					effectFinishedEvent(effectID, digest, leaf.EffectStatusSucceeded, "commit"))
			},
			"malformed": func(s *Store) {
				insertRawJournalRow(t, s, "bad", string(runID),
					string(schemas.FactoryEventEffectIntended), `{"version":1}`)
			},
		} {
			t.Run(name, func(t *testing.T) {
				store := createdJournal(t)
				appendRawPayloadRow(t, store, "commit-1", "git.commit.created", map[string]any{
					"run_id": runID, "step": 1, "round": 1, "commit": execTestCommitA, "tree": execTestTreeA,
				})
				appendFn(store)
				if _, err := store.RunStepProgress(t.Context(), runID); !errors.Is(err, l0.ErrIllegalEffectTransition) {
					t.Fatalf("error = %v, want ErrIllegalEffectTransition", err)
				}
			})
		}
	})

	t.Run("older started attempt never becomes pending", func(t *testing.T) {
		store := createdJournal(t)
		appendExecutionStarted(t, store, "started-older", execTestAttemptA, 1)
		appendExecutionStarted(t, store, "started-newer", execTestAttemptB, 2)
		appendAttemptTerminal(t, store, "finished-newer", "attempt.finished", execTestAttemptB, "")
		store.SetRunSlotReader(&testEffectSlotReader{})
		progress, err := store.RunStepProgress(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if progress.AttemptID != "" || progress.TerminalAttemptID != execTestAttemptB ||
			progress.PendingStep != 1 || progress.PendingRound != 1 {
			t.Fatalf("progress = %+v", progress)
		}
	})
}
