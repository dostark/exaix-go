package configstore

import (
	"bytes"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testGuardrailKey = "guardrail.screen_timeout_ms"
	testTextKey      = "system.active_profile"
)

func insertRawRow(t *testing.T, root, key string, value *string) {
	t.Helper()
	db, err := sql.Open(driverName, filepath.Join(root, runtimeDirectory, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(),
		"INSERT INTO config_overrides (key, value, source, swap_class) VALUES (?, ?, 'cli', 'hot')",
		key, nullableArg(value)); err != nil {
		t.Fatal(err)
	}
}

func numberValue(text string) schemas.Value {
	return schemas.Value{Kind: schemas.KindInt, Number: text}
}

func openWriter(t *testing.T, root string) *Writer {
	t.Helper()
	writer, err := OpenWrite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	return writer
}

func setNumber(t *testing.T, writer *Writer, number string, opts WriteOptions) (OverrideRow, error) {
	t.Helper()
	return writer.Set(t.Context(), testGuardrailKey, numberValue(number), leaf.ActorTypeUser, opts)
}

func mustSetNumber(t *testing.T, writer *Writer, number string, opts WriteOptions) OverrideRow {
	t.Helper()
	row, err := setNumber(t, writer, number, opts)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func historyRows(t *testing.T, root, key string) []OverrideRow {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	history, err := store.History(t.Context(), key, DefaultHistoryLimit)
	if err != nil {
		t.Fatal(err)
	}
	return history
}

func TestSetWritesOverrideAndHistory(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	row := mustSetNumber(t, writer, "2500", WriteOptions{})
	if row.Value == nil || *row.Value != "2500" || row.Source != "cli" || row.SwapClass != "restart" {
		t.Fatalf("row = %+v", row)
	}
	if row.ID != 1 || row.CreatedAt == "" {
		t.Fatalf("row id or created_at = %+v", row)
	}
	history := historyRows(t, root, testGuardrailKey)
	if len(history) != 1 || history[0].Value == nil || *history[0].Value != "2500" {
		t.Fatalf("history = %+v", history)
	}
}

func TestSetRefusesInvalidInputs(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	_, err := writer.Set(t.Context(), testGuardrailKey, numberValue("3000"),
		leaf.ActorTypeMcpClient, WriteOptions{})
	if KindOf(err) != ActorRefused {
		t.Fatalf("mcp client error = %v, want actor_refused", err)
	}
	_, err = writer.Set(t.Context(), "unregistered.key", numberValue("1"), leaf.ActorTypeUser, WriteOptions{})
	if KindOf(err) != UnknownKey {
		t.Fatalf("unknown key error = %v, want unknown_key", err)
	}
	_, err = setNumber(t, writer, "5", WriteOptions{})
	if KindOf(err) != InvalidValue {
		t.Fatalf("out of range error = %v, want invalid_value", err)
	}
}

func TestExpectedHeadMismatchRefused(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	stale := int64(0)
	_, err := setNumber(t, writer, "2600", WriteOptions{ExpectedHead: &stale})
	if KindOf(err) != HeadMoved {
		t.Fatalf("stale expected head error = %v, want config_head_moved", err)
	}
	current := int64(1)
	mustSetNumber(t, writer, "2600", WriteOptions{ExpectedHead: &current})
	_, err = writer.Unset(t.Context(), testGuardrailKey, leaf.ActorTypeUser,
		WriteOptions{ExpectedHead: &current})
	if KindOf(err) != HeadMoved {
		t.Fatalf("stale unset error = %v, want config_head_moved", err)
	}
	history := historyRows(t, root, testGuardrailKey)
	if len(history) != 2 || history[0].Value == nil || *history[0].Value != "2600" {
		t.Fatalf("history after refused writes = %+v", history)
	}
}

func TestSetRateLimitAndHardLimit(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	var logs bytes.Buffer
	writer.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	writer.SetLimits(WriterLimits{HardLimit: 4, WarnThreshold: 2, DebounceMax: 2})
	for index := range 2 {
		if _, err := setNumber(t, writer, "2500", WriteOptions{}); err != nil {
			t.Fatalf("write %d: %v", index, err)
		}
	}
	_, err := setNumber(t, writer, "2500", WriteOptions{})
	if KindOf(err) != RateLimited {
		t.Fatalf("debounce error = %v, want rate_limited", err)
	}
	if !strings.Contains(logs.String(), "config.override.threshold") {
		t.Fatalf("warn threshold log missing: %s", logs.String())
	}
	writer.SetLimits(WriterLimits{HardLimit: 3, WarnThreshold: 100, DebounceMax: 100})
	mustSetNumber(t, writer, "2500", WriteOptions{})
	_, err = setNumber(t, writer, "2500", WriteOptions{})
	if KindOf(err) != RateLimited {
		t.Fatalf("hard limit error = %v, want rate_limited", err)
	}
	if _, err = writer.Unset(t.Context(), testGuardrailKey, leaf.ActorTypeUser, WriteOptions{}); err != nil {
		t.Fatalf("recovery unset at hard limit: %v", err)
	}
}

func TestDryRunLeavesStoreUnchanged(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	dryRun := WriteOptions{DryRun: true}
	row, err := setNumber(t, writer, "2500", dryRun)
	if err != nil || row.Value == nil || *row.Value != "2500" {
		t.Fatalf("dry run row = %+v, %v", row, err)
	}
	_, err = setNumber(t, writer, "5", dryRun)
	if KindOf(err) != InvalidValue {
		t.Fatalf("invalid dry run error = %v, want invalid_value", err)
	}
	stale := int64(9)
	dryRunStale := WriteOptions{DryRun: true, ExpectedHead: &stale}
	_, err = setNumber(t, writer, "2500", dryRunStale)
	if KindOf(err) != HeadMoved {
		t.Fatalf("dry run expected head error = %v, want config_head_moved", err)
	}
	if _, err = writer.Unset(t.Context(), testGuardrailKey, leaf.ActorTypeUser, dryRun); err != nil {
		t.Fatalf("dry run unset: %v", err)
	}
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.Overrides(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("dry run wrote rows: %+v", rows)
	}
}

func TestOverridesListsLatestPerKey(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	_, err := writer.Set(t.Context(), testTextKey, schemas.Value{Kind: schemas.KindString, Text: "dev"},
		leaf.ActorTypeUser, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mustSetNumber(t, writer, "3000", WriteOptions{})
	if _, err = writer.Unset(t.Context(), testTextKey, leaf.ActorTypeUser, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	checksum := "abc"
	insertRawRow(t, root, configChecksumKey, &checksum)
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.Overrides(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("overrides = %+v, want two rows", rows)
	}
	if rows[0].Key != testGuardrailKey || rows[0].Value == nil || *rows[0].Value != "3000" {
		t.Fatalf("first override = %+v", rows[0])
	}
	if rows[1].Key != testTextKey || rows[1].Value != nil {
		t.Fatalf("second override = %+v", rows[1])
	}
}
