package journalstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func appendInput(id, trace string) l1.JournalInput {
	return l1.JournalInput{
		ID: id, TraceID: trace, Actor: "system", ActionType: "test.action",
		Payload: []byte(`{"a":1}`), Timestamp: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
	}
}

func TestAppendInputsAcknowledgesCommittedRows(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	ack, err := store.AppendInputs(context.Background(), []l1.JournalInput{
		appendInput("row-1", "trace-1"), appendInput("row-2", "trace-2"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ack.Rows != 2 || ack.FirstSequence == 0 || ack.LastSequence == 0 || ack.HeadHash == "" {
		t.Fatalf("ack %+v", ack)
	}
	rows, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[1].RowHash == nil || *rows[1].RowHash != ack.HeadHash {
		t.Fatalf("rows %+v, ack %+v", rows, ack)
	}
	if result := l1.VerifyJournalChain(rows); !result.OK {
		t.Fatalf("the appended chain did not verify: %+v", result)
	}
	if ack.FirstSequence != rowID(t, store, "ASC") || ack.LastSequence != rowID(t, store, "DESC") {
		t.Fatalf("ack sequences %d-%d do not match the rowids", ack.FirstSequence, ack.LastSequence)
	}
}

func rowID(t *testing.T, store *Store, direction string) int64 {
	t.Helper()
	var id int64
	query := "SELECT rowid FROM activity ORDER BY rowid " + direction + " LIMIT 1"
	if err := store.db.QueryRowContext(context.Background(), query).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAppendLinksAcrossWriters(t *testing.T) {
	path := t.TempDir() + "/journal.db"
	first, err := Open(path, Options{JournalMode: "WAL", ForeignKeys: true, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	if err = first.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	second, err := Open(path, Options{JournalMode: "WAL", ForeignKeys: true, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	firstInput := []l1.JournalInput{appendInput("row-1", "trace-1")}
	if _, err = first.AppendInputs(context.Background(), firstInput); err != nil {
		t.Fatal(err)
	}
	secondInput := []l1.JournalInput{appendInput("row-2", "trace-2")}
	if _, err = second.AppendInputs(context.Background(), secondInput); err != nil {
		t.Fatal(err)
	}
	rows, err := first.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].RowHash == nil || rows[1].PrevHash == nil ||
		*rows[1].PrevHash != *rows[0].RowHash {
		t.Fatalf("rows %+v", rows)
	}
	if result := l1.VerifyJournalChain(rows); !result.OK {
		t.Fatalf("the cross-writer chain did not verify: %+v", result)
	}
}

func TestAuditSinkLinksToHead(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	inputs := []l1.JournalInput{appendInput("row-1", "trace-1")}
	if _, err := store.AppendInputs(context.Background(), inputs); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	oldHead := *rows[0].RowHash
	record, err := l1.EncodeJournalRecord(appendInput("audit-1", "trace-audit"), "")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := store.Append(context.Background(), record, "operation-1")
	if err != nil {
		t.Fatal(err)
	}
	if receipt.PrevHash != oldHead || receipt.RecordID != record.ID || receipt.OperationRef != "operation-1" ||
		receipt.Sequence <= 0 {
		t.Fatalf("receipt %+v", receipt)
	}
	stored := assertReceiptStored(t, store, oldHead, receipt)
	assertInvalidRecordNotStored(t, store, record, len(stored))
}

func assertReceiptStored(
	t *testing.T, store *Store, oldHead string, receipt l1.AuditReceipt,
) []l1.JournalChainRow {
	t.Helper()
	stored, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	last := stored[len(stored)-1]
	if last.PrevHash == nil || *last.PrevHash != oldHead || last.RowHash == nil || *last.RowHash != receipt.Digest {
		t.Fatalf("stored row %+v, receipt %+v", last, receipt)
	}
	return stored
}

func assertInvalidRecordNotStored(t *testing.T, store *Store, record l1.JournalActivity, before int) {
	t.Helper()
	invalid := record
	invalid.ID = ""
	_, err := store.Append(context.Background(), invalid, "operation-2")
	if !errors.Is(err, l1.ErrInvalidJournalInput) {
		t.Fatalf("invalid record returned %v", err)
	}
	after, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != before {
		t.Fatalf("an invalid record wrote %d rows", len(after)-before)
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	buffer := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer
}

func TestAppendRefusesTriggeredTable(t *testing.T) {
	buffer := captureLogs(t)
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	trigger := "CREATE TRIGGER activity_after AFTER INSERT ON activity BEGIN SELECT 1; END"
	if _, err := store.db.ExecContext(context.Background(), trigger); err != nil {
		t.Fatal(err)
	}
	if kind := KindOf(func() error {
		_, err := store.AppendInputs(context.Background(), []l1.JournalInput{appendInput("row-1", "trace-1")})
		return err
	}()); kind != StoreSchemaRefused {
		t.Fatalf("AppendInputs returned %q", kind)
	}
	record, err := l1.EncodeJournalRecord(appendInput("audit-1", "trace-audit"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Append(context.Background(), record, "operation-1"); KindOf(err) != StoreSchemaRefused {
		t.Fatalf("Append returned %q", KindOf(err))
	}
	var count int64
	if err = store.db.QueryRowContext(
		context.Background(), "SELECT count(*) FROM activity",
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("a refused append wrote %d rows", count)
	}
	if !strings.Contains(buffer.String(), `"msg":"journal.append.refused"`) ||
		!strings.Contains(buffer.String(), `"cause":"schema_refused"`) {
		t.Fatalf("logs %s", buffer.String())
	}
}

func TestAppendRecordIsJournaled(t *testing.T) {
	buffer := captureLogs(t)
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	ack, err := store.AppendInputs(context.Background(), []l1.JournalInput{appendInput("row-1", "trace-1")})
	if err != nil {
		t.Fatal(err)
	}
	records := parseLogRecords(t, buffer.String())
	appended := findRecord(records, "journal.append")
	if appended == nil {
		t.Fatalf("no journal.append record in %s", buffer.String())
	}
	if number(appended["sequence"]) != float64(ack.LastSequence) || number(appended["rows"]) != 1 ||
		appended["head_hash"] != ack.HeadHash || appended["trace_id"] != "trace-1" {
		t.Fatalf("append record %+v", appended)
	}
	buffer.Reset()
	invalid := []l1.JournalInput{{ID: "", TraceID: "trace-bad"}}
	if _, err = store.AppendInputs(context.Background(), invalid); err == nil {
		t.Fatal("an invalid input was appended")
	}
	records = parseLogRecords(t, buffer.String())
	refused := findRecord(records, "journal.append.refused")
	if refused == nil || refused["cause"] != "invalid_record" {
		t.Fatalf("refused record %+v", refused)
	}
}

func parseLogRecords(t *testing.T, text string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func findRecord(records []map[string]any, message string) map[string]any {
	for _, record := range records {
		if record["msg"] == message {
			return record
		}
	}
	return nil
}

func number(value any) float64 {
	typed, _ := value.(float64)
	return typed
}
