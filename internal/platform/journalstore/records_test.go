package journalstore

import (
	"bytes"
	"errors"
	"log/slog"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const secretMarker = "SECRET-MARKER"

// loggedOptions returns options whose records go to the returned buffer.
func loggedOptions() (*bytes.Buffer, Options) {
	buffer := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return buffer, Options{Logger: logger}
}

// loggedStore opens a new journal whose records go to the returned buffer.
func loggedStore(t *testing.T, create bool) (*Store, *bytes.Buffer) {
	t.Helper()
	buffer, opts := loggedOptions()
	opts.JournalMode, opts.Create = leaf.SqliteJournalWAL, true
	store, err := Open(filepath.Join(t.TempDir(), "journal.db"), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if create {
		if err = store.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return store, buffer
}

func secretInput(trace string) l1.JournalInput {
	input := appendInput("row-1", trace)
	input.Payload = []byte(`{"note":"` + secretMarker + `"}`)
	return input
}

type recordCase struct {
	prepare []string
	run     storeCall
	message string
	level   string
	cause   string
	trace   string
}

const blockingTrigger = "CREATE TRIGGER t1 AFTER INSERT ON activity BEGIN SELECT 1; END"

// storeCall drives one store entry point for a record case.
type storeCall func(t *testing.T, store *Store)

func inputsCall(input l1.JournalInput) storeCall {
	return func(t *testing.T, store *Store) {
		t.Helper()
		_, _ = store.AppendInputs(t.Context(), []l1.JournalInput{input})
	}
}

func auditCall(input l1.JournalInput) storeCall {
	return func(t *testing.T, store *Store) {
		t.Helper()
		record, err := l1.EncodeJournalRecord(input, "")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = store.Append(t.Context(), record, "operation-1")
	}
}

func txCall(fn func(l1.JournalTx) error) storeCall {
	return func(t *testing.T, store *Store) {
		t.Helper()
		_, _ = store.WithWriteTx(t.Context(), fn)
	}
}

func appendTxInput(input l1.JournalInput) func(l1.JournalTx) error {
	return func(tx l1.JournalTx) error { return tx.AppendInputs([]l1.JournalInput{input}) }
}

func readRunTx(runs ...leaf.RunID) func(l1.JournalTx) error {
	return func(tx l1.JournalTx) error {
		for _, run := range runs {
			if _, err := tx.RunEvents(run); err != nil {
				return err
			}
		}
		return nil
	}
}

func eventsTx(entries ...l1.FactoryJournalEntry) func(l1.JournalTx) error {
	return func(tx l1.JournalTx) error { return tx.AppendFactoryEvents("run-1", entries) }
}

func refusedCase(cause, trace string, run storeCall, prepare ...string) recordCase {
	return recordCase{
		prepare: prepare, run: run, message: recordAppendRefused, level: "WARN", cause: cause, trace: trace,
	}
}

func rolledCase(cause, trace string, run storeCall) recordCase {
	return recordCase{run: run, message: recordTxRolledBack, level: "INFO", cause: cause, trace: trace}
}

func committedCase(run storeCall) recordCase {
	return recordCase{run: run, message: recordAppend, level: "DEBUG", trace: "trace-1"}
}

func commitCases() map[string]recordCase {
	input := secretInput("trace-1")
	return map[string]recordCase{
		"commit inputs": committedCase(inputsCall(input)),
		"commit audit":  committedCase(auditCall(input)),
		"commit tx":     committedCase(txCall(appendTxInput(input))),
	}
}

func invalidAndSchemaCases() map[string]recordCase {
	factory := secretInput("trace-f")
	factory.ActionType = string(schemas.FactoryEventDecisionConsumed)
	plain := secretInput("trace-1")
	noop := txCall(func(l1.JournalTx) error { return nil })
	return map[string]recordCase{
		"invalid inputs":   refusedCase(causeInvalidRecord, "trace-f", inputsCall(factory)),
		"invalid audit":    refusedCase(causeInvalidRecord, "trace-f", auditCall(factory)),
		"invalid tx input": refusedCase(causeInvalidRecord, "trace-f", txCall(appendTxInput(factory))),
		"invalid run":      refusedCase(causeInvalidRecord, "", txCall(readRunTx(""))),
		"schema inputs":    refusedCase(causeSchemaRefused, "trace-1", inputsCall(plain), blockingTrigger),
		"schema audit":     refusedCase(causeSchemaRefused, "trace-1", auditCall(plain), blockingTrigger),
		"schema tx":        refusedCase(causeSchemaRefused, "", noop, blockingTrigger),
	}
}

func runBindingCases() map[string]recordCase {
	foreign := decisionEntry("row-1", "dec-1")
	foreign.Envelope.TraceID = "other"
	insert := "INSERT INTO activity (id, trace_id, actor, action_type, payload) VALUES ('x', 'run-1', 'a', '" +
		string(schemas.FactoryEventRunStateChanged) + "', "
	otherType := insert + `'{"version":1,"type":"factory.decision.consumed","record_id":"d","content_digest":"` +
		strings.Repeat("a", 64) + `"}')`
	undecodable := insert + `'{"note":"` + secretMarker + `"}')`
	twice := eventsTx(decisionEntry("row-1", "dec-1"), decisionEntry("row-2", "dec-1"))
	boom := func(tx l1.JournalTx) error {
		if err := appendTxInput(secretInput("trace-1"))(tx); err != nil {
			return err
		}
		return errors.New("boom")
	}
	return map[string]recordCase{
		"foreign envelope trace": refusedCase(causeRunTraceMismatch, "run-1", txCall(eventsTx(foreign))),
		"second run":             refusedCase(causeRunTraceMismatch, "run-1", txCall(readRunTx("run-1", "run-2"))),
		"mismatched row":         refusedCase(causeRowMismatch, "run-1", txCall(readRunTx("run-1")), otherType),
		"undecodable row":        refusedCase(causeRowMismatch, "run-1", txCall(readRunTx("run-1")), undecodable),
		"already consumed":       rolledCase(causeAlreadyConsumed, "run-1", txCall(twice)),
		"callback error":         rolledCase(causeCallbackError, "trace-1", txCall(boom)),
	}
}

func recordCases() map[string]recordCase {
	cases := commitCases()
	maps.Copy(cases, invalidAndSchemaCases())
	maps.Copy(cases, runBindingCases())
	return cases
}

func assertOneRecord(t *testing.T, test recordCase, text string) {
	t.Helper()
	var matched []map[string]any
	for _, record := range parseLogRecords(t, text) {
		if record["msg"] == test.message {
			matched = append(matched, record)
		}
	}
	if len(matched) != 1 {
		t.Fatalf("%d %s records in %q", len(matched), test.message, text)
	}
	record := matched[0]
	if record["level"] != test.level || record[fieldTraceID] != test.trace {
		t.Fatalf("record %+v, want level %s and trace %q", record, test.level, test.trace)
	}
	if test.cause != "" && record["cause"] != test.cause {
		t.Fatalf("record %+v, want cause %s", record, test.cause)
	}
	if strings.Contains(text, secretMarker) {
		t.Fatalf("a record holds payload content: %q", text)
	}
}

func TestRecordsNameLevelCauseAndTrace(t *testing.T) {
	global := captureGlobalLog(t)
	for name, test := range recordCases() {
		t.Run(name, func(t *testing.T) {
			store, buffer := loggedStore(t, true)
			for _, statement := range test.prepare {
				if _, err := store.db.ExecContext(t.Context(), statement); err != nil {
					t.Fatal(err)
				}
			}
			buffer.Reset()
			test.run(t, store)
			assertOneRecord(t, test, buffer.String())
		})
	}
	if global.Len() != 0 {
		t.Fatalf("the global logger received %q", global.String())
	}
}

func TestWithWriteTxRecordsSchemaRefusal(t *testing.T) {
	store, buffer := loggedStore(t, true)
	if _, err := store.db.ExecContext(t.Context(), blockingTrigger); err != nil {
		t.Fatal(err)
	}
	if kind := KindOf(inTx(t, store, func(l1.JournalTx) error { return nil })); kind != StoreSchemaRefused {
		t.Fatalf("returned %q", kind)
	}
	if !strings.Contains(buffer.String(), `"msg":"journal.append.refused"`) ||
		!strings.Contains(buffer.String(), `"cause":"schema_refused"`) {
		t.Fatalf("logs %s", buffer.String())
	}
}

func TestSchemaRefusalIsNotRecordedForAnotherKind(t *testing.T) {
	store, buffer := loggedStore(t, false)
	inputsCall(appendInput("row-1", "trace-1"))(t, store)
	if strings.Contains(buffer.String(), causeSchemaRefused) {
		t.Fatalf("a file without activity was recorded as a schema refusal: %s", buffer.String())
	}
}

func captureGlobalLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buffer := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer
}

func TestFailedInsertIsRecorded(t *testing.T) {
	record, err := l1.EncodeJournalRecord(appendInput("row-1", "trace-1"), "")
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]storeCall{
		"append inputs": inputsCall(appendInput("row-1", "trace-1")),
		"audit append":  auditCall(appendInput("row-1", "trace-1")),
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			store, buffer := loggedStore(t, true)
			if _, appendErr := store.Append(t.Context(), record, "operation-1"); appendErr != nil {
				t.Fatal(appendErr)
			}
			buffer.Reset()
			// The row ID exists, so the insert fails and nothing is committed.
			call(t, store)
			assertOneRecord(t, recordCase{
				message: recordTxRolledBack, level: "INFO", cause: causeWriteFailed, trace: "trace-1",
			}, buffer.String())
			if count := activityCount(t, store); count != 1 {
				t.Fatalf("%d rows", count)
			}
		})
	}
}
