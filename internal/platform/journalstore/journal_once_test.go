package journalstore

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const raceRuns = 50

func factoryDigest() leaf.Digest { return leaf.Digest(strings.Repeat("a", 64)) }

func factoryEnvelope(id string) l1.JournalEnvelope {
	return l1.JournalEnvelope{
		ID: id, Actor: "system", Timestamp: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
	}
}

func decisionEvent(recordID string) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventDecisionConsumed,
		RecordID: recordID, ContentDigest: factoryDigest(),
	}
}

func reachabilityEvent(run leaf.RunID, eventType schemas.FactoryEventType) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: eventType, RecordID: "internal/platform/journalstore/store.go:Open",
		ContentDigest: factoryDigest(), RunID: schemas.Set(run),
	}
}

func appendEntries(t *testing.T, store *Store, run leaf.RunID, entries []l1.FactoryJournalEntry) l1.JournalAck {
	t.Helper()
	ack, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		return tx.AppendFactoryEvents(run, entries)
	})
	if err != nil {
		t.Fatal(err)
	}
	return ack
}

func TestAppendFactoryEventsBindsRunTrace(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := leaf.RunID("run-1")
	entry := l1.FactoryJournalEntry{Envelope: factoryEnvelope("row-1"), Event: decisionEvent("dec-1")}
	entry.Envelope.TraceID = "other-trace"
	_, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		return tx.AppendFactoryEvents(run, []l1.FactoryJournalEntry{entry})
	})
	if !errors.Is(err, l1.ErrRunTraceMismatch) {
		t.Fatalf("a foreign trace returned %v", err)
	}
	if count := activityCount(t, store); count != 0 {
		t.Fatalf("a refused entry wrote %d rows", count)
	}
	entry.Envelope.TraceID = ""
	if _, err = store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		return tx.AppendFactoryEvents(run, []l1.FactoryJournalEntry{entry})
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].TraceID != string(run) {
		t.Fatalf("stored rows %+v", rows)
	}
}

func activityCount(t *testing.T, store *Store) int {
	t.Helper()
	var count int
	if err := store.db.QueryRowContext(
		context.Background(), "SELECT count(*) FROM activity",
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestWithWriteTxRollsBackOnError(t *testing.T) {
	store, buffer := loggedStore(t, true)
	before := activityCount(t, store)
	ack, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		if appendErr := tx.AppendInputs([]l1.JournalInput{appendInput("row-1", "trace-1")}); appendErr != nil {
			return appendErr
		}
		return errors.New("boom")
	})
	if err == nil || ack.Rows != 0 || activityCount(t, store) != before {
		t.Fatalf("callback error: ack %+v, err %v, count %d", ack, err, activityCount(t, store))
	}
	if !strings.Contains(buffer.String(), `"msg":"journal.tx.rolled_back"`) ||
		!strings.Contains(buffer.String(), `"cause":"callback_error"`) {
		t.Fatalf("logs %s", buffer.String())
	}
	buffer.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	ack, err = store.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		appendErr := tx.AppendInputs([]l1.JournalInput{appendInput("row-2", "trace-2")})
		cancel()
		return appendErr
	})
	if err == nil || ack.Rows != 0 || activityCount(t, store) != before {
		t.Fatalf("commit failure: ack %+v, err %v, count %d", ack, err, activityCount(t, store))
	}
	if !strings.Contains(buffer.String(), `"cause":"commit_failed"`) {
		t.Fatalf("logs %s", buffer.String())
	}
}

func TestWithWriteTxRefusesTriggeredTable(t *testing.T) {
	store := createdJournal(t)
	if _, err := store.db.ExecContext(t.Context(), blockingTrigger); err != nil {
		t.Fatal(err)
	}
	called := false
	err := inTx(t, store, func(l1.JournalTx) error {
		called = true
		return nil
	})
	if KindOf(err) != StoreSchemaRefused || called || activityCount(t, store) != 0 {
		t.Fatalf("returned %v, called %t", err, called)
	}
}

func TestRunEventsUsesIndex(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	runA := leaf.RunID("run-a")
	runB := leaf.RunID("run-b")
	entriesA := []l1.FactoryJournalEntry{
		{Envelope: factoryEnvelope("row-a1"), Event: schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventDecisionRecorded, RecordID: "dec-a", ContentDigest: factoryDigest(),
		}},
		{Envelope: factoryEnvelope("row-a2"), Event: reachabilityEvent(runA, schemas.FactoryEventReachabilityRecorded)},
		{Envelope: factoryEnvelope("row-a3"), Event: reachabilityEvent(runA, schemas.FactoryEventReachabilityWired)},
	}
	appendEntries(t, store, runA, entriesA)
	appendEntries(t, store, runB, []l1.FactoryJournalEntry{
		{Envelope: factoryEnvelope("row-b1"), Event: schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventDecisionRecorded, RecordID: "dec-b", ContentDigest: factoryDigest(),
		}},
	})
	security := appendInput("sec-1", string(runA))
	security.ActionType = "factory.security.evaluated"
	security.Payload = []byte("{}")
	integrity := appendInput("int-1", string(runA))
	integrity.ActionType = "journal.integrity.verified"
	integrity.Payload = []byte(`{"rows_checked":1}`)
	if _, err := store.AppendInputs(context.Background(), []l1.JournalInput{security, integrity}); err != nil {
		t.Fatal(err)
	}
	var events []schemas.FactoryEvent
	if _, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		var queryErr error
		events, queryErr = tx.RunEvents(runA)
		return queryErr
	}); err != nil {
		t.Fatal(err)
	}
	want := []schemas.FactoryEventType{
		schemas.FactoryEventDecisionRecorded,
		schemas.FactoryEventReachabilityRecorded,
		schemas.FactoryEventReachabilityWired,
	}
	if len(events) != len(want) {
		t.Fatalf("got %d events, want %d", len(events), len(want))
	}
	for index := range want {
		if events[index].Type != want[index] {
			t.Fatalf("event %d is %s, want %s", index, events[index].Type, want[index])
		}
	}
	plan := queryPlan(t, store, runA)
	if !strings.Contains(plan, "USING INDEX") || !strings.Contains(plan, "idx_activity_trace") {
		t.Fatalf("query plan %q does not use the trace index", plan)
	}
	t.Logf("RunEvents plan: %s", plan)
}

func queryPlan(t *testing.T, store *Store, run leaf.RunID) string {
	t.Helper()
	query, args := runEventsQuery(run)
	rows, err := store.db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var details []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err = rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	return strings.Join(details, " | ")
}

func TestRunEventsRefusesMismatchedRow(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := leaf.RunID("run-1")
	envelope := factoryEnvelope("row-1")
	envelope.TraceID = string(run)
	record, err := l1.EncodeFactoryJournalEvent(decisionEvent("dec-1"), envelope, "")
	if err != nil {
		t.Fatal(err)
	}
	// A hostile or damaged journal, written outside the store, may carry the mismatch.
	if _, err = store.db.ExecContext(context.Background(),
		"INSERT INTO activity (id, trace_id, actor, action_type, payload, timestamp) VALUES (?, ?, ?, ?, ?, ?)",
		record.ID, record.TraceID, record.Actor, string(schemas.FactoryEventRunStateChanged), record.Payload,
		record.Timestamp,
	); err != nil {
		t.Fatal(err)
	}
	_, err = store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		_, queryErr := tx.RunEvents(run)
		return queryErr
	})
	if !errors.Is(err, l1.ErrJournalRowMismatch) {
		t.Fatalf("a mismatched row returned %v", err)
	}
}

// consumedPlan returns the query plan of the consumed-decision lookup.
func consumedPlan(t *testing.T, store *Store) string {
	t.Helper()
	rows, err := store.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+consumedQuery,
		"dec-1", string(schemas.FactoryEventDecisionConsumed))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var details []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err = rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	return strings.Join(details, " | ")
}

func buildConsumeChild(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "consume_child")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./testdata/consume_child")
	build.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	return binary
}

type consumeChild struct {
	command *exec.Cmd
	stdin   *os.File
	output  *bufio.Reader
	stdout  string
	stderr  bytes.Buffer
}

func startConsumeChild(t *testing.T, binary, path, run string) *consumeChild {
	t.Helper()
	command := exec.CommandContext(t.Context(), binary,
		"-db", path, "-run", run, "-digest", strings.Repeat("a", 64),
	)
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	child := &consumeChild{command: command, stdin: write}
	command.Stdin = read
	pipe, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	child.output = bufio.NewReader(pipe)
	command.Stderr = &child.stderr
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	_ = read.Close()
	t.Cleanup(func() { _ = write.Close() })
	return child
}

func (c *consumeChild) signal(t *testing.T) {
	t.Helper()
	if _, err := c.stdin.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
}

// ready blocks until the child has opened the journal, or until it exits.
func (c *consumeChild) ready(t *testing.T) {
	t.Helper()
	line, err := c.output.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("the child is not ready: %q, %v, %s", line, err, c.stderr.String())
	}
}

func (c *consumeChild) wait(t *testing.T) int {
	t.Helper()
	rest, readErr := io.ReadAll(c.output)
	if readErr != nil {
		t.Fatal(readErr)
	}
	c.stdout = string(rest)
	err := c.command.Wait()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0
}

func TestTwoProcessesConsumeOneDecisionOnce(t *testing.T) {
	binary := buildConsumeChild(t)
	path := filepath.Join(t.TempDir(), "once.db")
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err = store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	for index := range raceRuns {
		run := fmt.Sprintf("run-%02d", index)
		raceOnce(t, binary, path, run)
		assertOneConsumption(t, store, run)
	}
	rows, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if verified := l1.VerifyJournalChain(rows); !verified.OK {
		t.Fatalf("the journal did not verify: %+v", verified)
	}
}

func raceOnce(t *testing.T, binary, path, run string) {
	t.Helper()
	first := startConsumeChild(t, binary, path, run)
	second := startConsumeChild(t, binary, path, run)
	first.ready(t)
	second.ready(t)
	first.signal(t)
	second.signal(t)
	codes := []int{first.wait(t), second.wait(t)}
	if !isOneWinner(codes) {
		t.Fatalf("%s: exit codes %v, outputs %q/%q", run, codes, first.stdout, second.stdout)
	}
	loser := first
	if !strings.Contains(first.stdout, causeAlreadyConsumed) {
		loser = second
	}
	if !strings.Contains(loser.stderr.String(), "journal.tx.rolled_back") ||
		!strings.Contains(loser.stderr.String(), "cause=already_consumed") {
		t.Fatalf("%s: loser logs %q", run, loser.stderr.String())
	}
}

func isOneWinner(codes []int) bool {
	winners, losers := 0, 0
	for _, code := range codes {
		if code == 0 {
			winners++
		}
		if code == 2 {
			losers++
		}
	}
	return winners == 1 && losers == 1
}

func assertOneConsumption(t *testing.T, store *Store, run string) {
	t.Helper()
	var count int
	if err := store.db.QueryRowContext(context.Background(),
		"SELECT count(*) FROM activity WHERE action_type = ? AND trace_id = ?",
		string(schemas.FactoryEventDecisionConsumed), run,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("%s: %d consumption rows", run, count)
	}
}
