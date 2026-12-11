package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/platform/configstore"
)

type pinnedHistoryRow struct {
	ID        int64   `json:"id"`
	Value     *string `json:"value"`
	Source    string  `json:"source"`
	SwapClass string  `json:"swap_class"`
	CreatedAt string  `json:"created_at"`
}

func namedConfigCase(t *testing.T, id string) pinnedConfigCase {
	t.Helper()
	for _, fixture := range pinnedConfigCases(t) {
		if fixture.ID == id {
			return fixture
		}
	}
	t.Fatalf("pinned case %q absent", id)
	return pinnedConfigCase{}
}

func pinnedHistoryJSON(t *testing.T, fixture pinnedConfigCase) string {
	t.Helper()
	for _, command := range fixture.Commands {
		if len(command.Argv) >= 5 && command.Argv[1] == "history" && command.Argv[4] == "json" {
			return command.Stdout
		}
	}
	t.Fatalf("pinned history JSON for %s absent", fixture.ID)
	return ""
}

func decodeConfigHistory(t *testing.T, output string) []pinnedHistoryRow {
	t.Helper()
	var rows []pinnedHistoryRow
	decoder := json.NewDecoder(strings.NewReader(output))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestConfigHistoryKeepsUnsetRows(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := configWorkspace(t)
	verifyEmptyConfigHistory(t, binary, root)
	fixture := namedConfigCase(t, "history-cells")
	copyPinnedConfig(t, root, *fixture.File)
	got := runConfigAt(t, binary, root, "", "history", queryTestKey, "-o", "json")
	expectConfigResult(t, got, result{stdout: pinnedHistoryJSON(t, fixture)})
	rows := decodeConfigHistory(t, got.stdout)
	if len(rows) != 4 || rows[3].Value != nil || rows[2].Value == nil || *rows[2].Value != "" ||
		rows[1].Value == nil || *rows[1].Value != "-" {
		t.Fatalf("history changed its tombstone, empty or hyphen values: %+v", rows)
	}
	table := runConfigAt(t, binary, root, "", "history", queryTestKey)
	expectConfigResult(t, table, result{stdout: fixture.Go.History.Table})
	if strings.Count(table.stdout, "\n") != len(rows)+1 {
		t.Fatalf("table line count differs from 1 + %d", len(rows))
	}
	expectConfigHistoryCells(t, rows, table.stdout)
}

func verifyEmptyConfigHistory(t *testing.T, binary, root string) {
	t.Helper()
	expectConfigResult(t, runConfigAt(t, binary, root, "", "history", queryTestKey, "-o=json"),
		result{stdout: "[]\n"})
	expectConfigResult(t, runConfigAt(t, binary, root, "", "history", queryTestKey),
		result{stdout: "ID  Value  Source  Created\n"})
}

func expectConfigHistoryCells(t *testing.T, rows []pinnedHistoryRow, table string) {
	t.Helper()
	lines := strings.Split(table, "\n")
	if !reflect.DeepEqual(strings.Fields(lines[0]), []string{"ID", "Value", "Source", "Created"}) {
		t.Fatalf("history table header %q", lines[0])
	}
	for i, row := range rows {
		if !strings.HasPrefix(lines[i+1], fmt.Sprintf("%d ", row.ID)) ||
			!strings.HasSuffix(lines[i+1], row.CreatedAt) || !strings.Contains(lines[i+1], "  "+row.Source+"  ") {
			t.Fatalf("history table row %d differs from stored cells", row.ID)
		}
	}
}

func TestConfigHistoryShowsInvalidRows(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := configWorkspace(t)
	fixture := namedConfigCase(t, "malformed-history")
	copyPinnedConfig(t, root, *fixture.File)
	got := runConfigAt(t, binary, root, "", "history", queryTestKey, "--output=json")
	expectConfigResult(t, got, result{stdout: pinnedHistoryJSON(t, fixture)})
	rows := decodeConfigHistory(t, got.stdout)
	want := []string{"bad", "1000.5", "0x9C4p0", "2_500", "0x9C4", "", "60001", "99"}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d", len(rows), len(want))
	}
	for i, value := range want {
		if rows[i].Value == nil || *rows[i].Value != value {
			t.Fatalf("row %d does not preserve %q", rows[i].ID, value)
		}
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigHistoryIsBounded(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	t.Run("limit flags", func(t *testing.T) { checkHistoryRowLimit(t, binary) })
	t.Run("byte preflight", func(t *testing.T) { checkHistoryByteLimit(t, binary) })
	t.Run("late invalid row", func(t *testing.T) { checkLateInvalidHistory(t, binary) })
	for _, file := range []string{"encoding-utf16le.db", "encoding-utf16be.db"} {
		t.Run(file, func(t *testing.T) {
			root := configWorkspace(t)
			copyPinnedConfig(t, root, file)
			expectConfigStoreRefusal(t, binary, root, "history", "schema_refused")
		})
	}
}

func checkHistoryRowLimit(t *testing.T, binary string) {
	t.Helper()
	root := configWorkspace(t)
	fixture := namedConfigCase(t, "history-limit")
	copyPinnedConfig(t, root, *fixture.File)
	pinned := decodeConfigHistory(t, pinnedHistoryJSON(t, fixture))
	for _, tc := range []struct {
		limit int
		flags []string
	}{
		{50, nil},
		{1, []string{"--limit=1"}},
		{1000, []string{"-n", "1000"}},
	} {
		args := append([]string{"history", queryTestKey, "-o=json"}, tc.flags...)
		got := runConfigAt(t, binary, root, "", args...)
		if got.code != 0 || got.stderr != "" {
			t.Fatalf("limit %d returned %+v", tc.limit, got)
		}
		want := pinned[:tc.limit]
		if rows := decodeConfigHistory(t, got.stdout); !reflect.DeepEqual(rows, want) {
			t.Fatalf("limit %d did not return the pinned row prefix", tc.limit)
		}
		expected, err := json.MarshalIndent(want, "", "  ")
		if err != nil || got.stdout != string(expected)+"\n" {
			t.Fatalf("limit %d has a different JSON rendering: %v", tc.limit, err)
		}
	}
}

func appendHistoryRow(t *testing.T, path, value string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	const query = "INSERT INTO config_overrides(key,value,source,swap_class,created_at) VALUES (?,?,'S','K','C')"
	if _, err := db.ExecContext(t.Context(), query, queryTestKey, value); err != nil {
		t.Fatal(err)
	}
}

func checkHistoryByteLimit(t *testing.T, binary string) {
	t.Helper()
	root := configWorkspace(t)
	path := copyPinnedConfig(t, root, "no-row.db")
	configSQL(t, path, "PRAGMA journal_mode=DELETE")
	const prefix = "資料\x00"
	const metadataBytes = 2 * len("SKC")
	const capBytes = 16 << 20
	half := (capBytes - metadataBytes) / 2
	value := prefix + strings.Repeat("x", half-len(prefix))
	appendHistoryRow(t, path, value)
	appendHistoryRow(t, path, value)
	got := runConfigAt(t, binary, root, "", "history", queryTestKey, "-o=json")
	if got.code != 0 || got.stderr != "" {
		t.Fatalf("inclusive limit returned exit %d: %s", got.code, got.stderr)
	}
	rows := decodeConfigHistory(t, got.stdout)
	if len(rows) != 2 || rows[0].Value == nil || rows[1].Value == nil ||
		*rows[0].Value != value || *rows[1].Value != value {
		t.Fatal("inclusive limit did not retain the two complete text values")
	}
	configSQL(t, path, "UPDATE config_overrides SET created_at='CX' WHERE id = 2")
	expectConfigStoreRefusal(t, binary, root, "history", "result_too_large")
}

func checkLateInvalidHistory(t *testing.T, binary string) {
	t.Helper()
	root := configWorkspace(t)
	path := copyPinnedConfig(t, root, "history-cells.db")
	configSQL(t, path, "UPDATE config_overrides SET value=X'00' WHERE id = 1")
	expectConfigStoreRefusal(t, binary, root, "history", "invalid_row")
	configSQL(t, path, "UPDATE config_overrides SET value=CAST(X'FF' AS TEXT) WHERE id = 1")
	expectConfigStoreRefusal(t, binary, root, "history", "invalid_row")
}

func TestConfigHistoryRefusesUnregisteredKey(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	refusal := result{code: 3, stderr: "config key not found\n"}
	for _, key := range []string{"_checksum", "unknown"} {
		expectConfigResult(t, runConfigAt(t, binary, root, "", "history", key), refusal)
	}
	fixture := namedConfigCase(t, "history-unregistered-absent")
	copyPinnedConfig(t, root, *fixture.File)
	writeStartup(t, filepath.Join(root, inputName), ".")
	expectConfigResult(t, runConfigAt(t, binary, root, "", "history", fixture.Key), refusal)
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigQueryArguments(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	for _, tc := range []struct {
		verb   string
		syntax string
		flags  [][]string
	}{
		{"get", configGetSyntax, [][]string{{"-n", "1"}, {"--limit=1"}, {"-o=table"}}},
		{"history", configHistorySyntax, [][]string{
			{"-o=text"},
			{"--limit=0"},
			{"--limit=1001"},
			{"-n"},
			{"-n", "-1"},
			{"--limit=x"},
			{"-n=1", "--limit=2"},
		}},
	} {
		t.Run(tc.verb, func(t *testing.T) { checkConfigUsage(t, binary, dir, tc.verb, tc.syntax, tc.flags) })
	}
	root := configWorkspace(t)
	path := filepath.Join(root, inputName)
	for _, flags := range [][]string{
		{"--config", path, "--output", "json", "--limit", "1"},
		{"--config=" + path, "-o=json", "-n=1"},
	} {
		got := runConfigAt(t, binary, root, "absent.toml", append([]string{"history", queryTestKey}, flags...)...)
		expectConfigResult(t, got, result{stdout: "[]\n"})
	}
}

func checkConfigUsage(t *testing.T, binary, dir, verb, syntax string, extra [][]string) {
	t.Helper()
	shared := [][]string{
		{"--unknown=x"},
		{"--config"},
		{"-o"},
		{"--output="},
		{"--config="},
		{"second"},
		{"--config", "first", "--config=second"},
		{"-o", "json", "--output=json"},
	}
	want := result{code: wantUsage, stderr: "usage: " + syntax + "\n"}
	for _, flags := range append(shared, extra...) {
		got := runConfigAt(t, binary, dir, "", append([]string{verb, queryTestKey}, flags...)...)
		expectConfigResult(t, got, want)
	}
	expectConfigResult(t, runConfigAt(t, binary, dir, "", verb), want)
}

func contextHistoryResult(ctx context.Context, opts configQueryOptions, read configHistoryRead) result {
	var stdout, stderr bytes.Buffer
	return result{
		code:   executeConfigHistory(ctx, opts, read, &stdout, &stderr),
		stdout: stdout.String(), stderr: stderr.String(),
	}
}

func checkHistoryContext(t *testing.T) {
	t.Helper()
	root := configWorkspace(t)
	path := copyPinnedConfig(t, root, "set-second.db")
	opts := configQueryOptions{key: queryTestKey, startup: filepath.Join(root, inputName), limit: 1}
	ctx, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	expectConfigResult(t, contextHistoryResult(ctx, opts, readConfigHistory), result{
		code: wantInvalid, stderr: "config error: deadline_exceeded\n",
	})
	writer := waitLocker(t, path)
	ctx, finish := context.WithTimeout(t.Context(), time.Second)
	defer finish()
	read := func(ctx context.Context, root, key string, limit int) ([]configstore.OverrideRow, error) {
		store, err := configstore.OpenRead(ctx, root)
		if err != nil {
			t.Fatal("reader failed before querying", err)
		}
		defer func() { _ = store.Close() }()
		beginWaitLock(ctx, t, writer)
		rows, err := store.History(ctx, key, limit)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("read returned %v, want wrapped deadline", err)
		}
		return rows, err
	}
	expectConfigResult(t, contextHistoryResult(ctx, opts, read), result{
		code: wantInvalid, stderr: "config store error: deadline_exceeded\n",
	})
}
