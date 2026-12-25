package journalstore

import (
	"errors"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func createdJournal(t *testing.T) *Store {
	t.Helper()
	store := openCreated(t)
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	store.SetRunSlotReader(&testEffectSlotReader{})
	return store
}

func inTx(t *testing.T, store *Store, fn func(l1.JournalTx) error) error {
	t.Helper()
	_, err := store.WithWriteTx(t.Context(), fn)
	return err
}

func TestAppendInputsRefusesFactoryActions(t *testing.T) {
	store := createdJournal(t)
	for _, eventType := range schemas.FactoryEventTypes() {
		input := appendInput("row-1", "trace-1")
		input.ActionType = string(eventType)
		record, err := l1.EncodeJournalRecord(input, "")
		if err != nil {
			t.Fatal(err)
		}
		_, inputsErr := store.AppendInputs(t.Context(), []l1.JournalInput{input})
		_, auditErr := store.Append(t.Context(), record, "operation-1")
		txErr := inTx(t, store, func(tx l1.JournalTx) error { return tx.AppendInputs([]l1.JournalInput{input}) })
		for name, got := range map[string]error{"store": inputsErr, "audit": auditErr, "tx": txErr} {
			if !errors.Is(got, l1.ErrInvalidJournalInput) {
				t.Fatalf("%s, %s returned %v", eventType, name, got)
			}
		}
	}
	if count := activityCount(t, store); count != 0 {
		t.Fatalf("%d rows were written", count)
	}
}

func decisionEntry(rowID, decisionID string) l1.FactoryJournalEntry {
	return l1.FactoryJournalEntry{Envelope: factoryEnvelope(rowID), Event: decisionEvent(decisionID)}
}

func TestWriteTxBindsOneRun(t *testing.T) {
	store := createdJournal(t)
	appendUnder := func(tx l1.JournalTx, run leaf.RunID) error {
		return tx.AppendFactoryEvents(run, []l1.FactoryJournalEntry{decisionEntry("row-1", "dec-1")})
	}
	tests := map[string]struct {
		call func(l1.JournalTx) error
		want error
	}{
		"read then append another run": {
			call: func(tx l1.JournalTx) error {
				if _, err := tx.RunEvents("run-1"); err != nil {
					return err
				}
				return appendUnder(tx, "run-2")
			},
			want: l1.ErrRunTraceMismatch,
		},
		"append then read another run": {
			call: func(tx l1.JournalTx) error {
				if err := appendUnder(tx, "run-1"); err != nil {
					return err
				}
				_, err := tx.RunEvents("run-2")
				return err
			},
			want: l1.ErrRunTraceMismatch,
		},
		"empty run": {
			call: func(tx l1.JournalTx) error { return appendUnder(tx, "") }, want: l1.ErrInvalidJournalInput,
		},
		"control character run": {
			call: func(tx l1.JournalTx) error { return appendUnder(tx, "../x\ny") }, want: l1.ErrInvalidJournalInput,
		},
		"invalid run read": {
			call: func(tx l1.JournalTx) error {
				_, err := tx.RunEvents(" ")
				return err
			},
			want: l1.ErrInvalidJournalInput,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if err := inTx(t, store, test.call); !errors.Is(err, test.want) {
				t.Fatalf("returned %v, want %v", err, test.want)
			}
			if count := activityCount(t, store); count != 0 {
				t.Fatalf("%d rows were written", count)
			}
		})
	}
}

func TestDecisionIsConsumedOncePerJournal(t *testing.T) {
	store := createdJournal(t)
	appendEntries(t, store, "run-1", []l1.FactoryJournalEntry{decisionEntry("row-1", "dec-1")})
	repeats := map[string]struct {
		run     leaf.RunID
		entries []l1.FactoryJournalEntry
	}{
		"same run":    {run: "run-1", entries: []l1.FactoryJournalEntry{decisionEntry("row-2", "dec-1")}},
		"another run": {run: "run-2", entries: []l1.FactoryJournalEntry{decisionEntry("row-3", "dec-1")}},
		"twice in one batch": {
			run:     "run-3",
			entries: []l1.FactoryJournalEntry{decisionEntry("row-4", "dec-9"), decisionEntry("row-5", "dec-9")},
		},
	}
	for name, test := range repeats {
		t.Run(name, func(t *testing.T) {
			err := inTx(t, store, func(tx l1.JournalTx) error { return tx.AppendFactoryEvents(test.run, test.entries) })
			if !errors.Is(err, l0.ErrDecisionAlreadyConsumed) {
				t.Fatalf("returned %v", err)
			}
			if count := activityCount(t, store); count != 1 {
				t.Fatalf("%d rows, want 1", count)
			}
		})
	}
	appendEntries(t, store, "run-1", []l1.FactoryJournalEntry{decisionEntry("row-6", "dec-2")})
	// An identity that encoding would rewrite never matches the stored one, so it is not accepted at all.
	before := activityCount(t, store)
	for _, rowID := range []string{"row-7", "row-8"} {
		if err := consumeThroughRule(t, store, rowID, "dec-\xff"); !errors.Is(err, l0.ErrInvalidFactoryEventInput) {
			t.Fatalf("an invalid UTF-8 identity returned %v", err)
		}
	}
	if count := activityCount(t, store); count != before {
		t.Fatalf("%d rows, want %d", count, before)
	}
	plan := consumedPlan(t, store)
	t.Logf("consumed lookup plan: %s", plan)
}

// consumeThroughRule runs the pure rule and the append in one transaction, as a run controller does.
func consumeThroughRule(t *testing.T, store *Store, rowID string, id leaf.DecisionID) error {
	t.Helper()
	scope := schemas.ActionScope{
		Action: "git_write", ResourceID: "res-1", OperationID: "op-1", ArgumentsDigest: factoryDigest(),
	}
	decision := schemas.Decision{
		DecisionID: id, RunID: "run-1", Gate: leaf.DecisionGateAction,
		Scope: schemas.DecisionScope{Action: schemas.Set(scope)}, Outcome: leaf.DecisionOutcomeApproved,
		Approver:  schemas.DecisionApprover{Kind: schemas.ApproverKindPerson, SubjectID: "user-1"},
		DecidedAt: "2026-11-29T00:00:00Z",
	}
	expected := l0.ExpectedDecisionScope{RunID: "run-1", Gate: leaf.DecisionGateAction, Action: &scope}
	return inTx(t, store, func(tx l1.JournalTx) error {
		events, err := tx.RunEvents("run-1")
		if err != nil {
			return err
		}
		event, err := l0.ConsumeDecision(decision, factoryDigest(), expected, events)
		if err != nil {
			return err
		}
		entry := l1.FactoryJournalEntry{Envelope: factoryEnvelope(rowID), Event: event}
		return tx.AppendFactoryEvents("run-1", []l1.FactoryJournalEntry{entry})
	})
}

// FuzzDecisionIsConsumedAtMostOnce holds that no identity bytes commit two consumptions.
func FuzzDecisionIsConsumedAtMostOnce(f *testing.F) {
	for _, seed := range []string{"dec-1", "dec-\xff", "dec-\xed\xa0\x80", "dec- ", "dec-<&>", `decA`, "dec-\x00"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, id string) {
		store := createdJournal(t)
		first := consumeThroughRule(t, store, "row-1", leaf.DecisionID(id))
		second := consumeThroughRule(t, store, "row-2", leaf.DecisionID(id))
		if count := activityCount(t, store); count > 1 || (first == nil && second == nil) {
			t.Fatalf("%q committed %d rows, errors %v and %v", id, count, first, second)
		}
	})
}

func TestDamagedConsumedRowIsRecorded(t *testing.T) {
	store, buffer := loggedStore(t, true)
	if _, err := store.db.ExecContext(t.Context(),
		"INSERT INTO activity (id, trace_id, actor, action_type, payload) VALUES ('p', 'z', 'a', ?, 'not json')",
		string(schemas.FactoryEventDecisionConsumed),
	); err != nil {
		t.Fatal(err)
	}
	err := inTx(t, store, func(tx l1.JournalTx) error {
		return tx.AppendFactoryEvents("run-1", []l1.FactoryJournalEntry{decisionEntry("row-1", "dec-1")})
	})
	if !errors.Is(err, l1.ErrJournalRowMismatch) || activityCount(t, store) != 1 {
		t.Fatalf("returned %v with %d rows", err, activityCount(t, store))
	}
	if !strings.Contains(buffer.String(), `"cause":"row_mismatch"`) {
		t.Fatalf("logs %s", buffer.String())
	}
}
