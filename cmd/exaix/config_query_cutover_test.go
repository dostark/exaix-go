package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

const configCutoverTimeout = 12 * time.Second

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestStandaloneConfigQueriesUsePinnedStore(t *testing.T) {
	t.Parallel()
	executable := buildBinary(t)
	t.Run("clean", func(t *testing.T) {
		root := configWorkspace(t)
		checkNoConfigDatabase(t, root)
		observeConfigCommands(t, executable, root, "10000", 0)
		checkNoConfigDatabase(t, root)
	})
	t.Run("offline WAL", func(t *testing.T) {
		root := configWorkspace(t)
		path := copyPinnedConfig(t, root, "set-first.db")
		before := snapshotConfigFiles(t, path)
		const firstID = 268
		if len(before.wal) != 0 {
			t.Fatal("offline fixture has a WAL before the command")
		}
		beforeRows := configRowsFromCopy(t, before)
		observeConfigCommands(t, executable, root, "1500", firstID)
		after := snapshotConfigFiles(t, path)
		assertStableConfigFiles(t, before, after)
		if len(after.wal) != 0 || !reflect.DeepEqual(beforeRows, configRowsFromCopy(t, after)) {
			t.Fatal("offline reader changed committed rows or wrote WAL frames")
		}
	})
	t.Run("live WAL", func(t *testing.T) { checkLiveConfigWAL(t, executable) })
	t.Run("bounded refusals", func(t *testing.T) {
		for _, verb := range []string{"get", "history"} {
			t.Run(verb, func(t *testing.T) {
				checkStoreRollback(t, executable, verb)
				checkStorePermissions(t, executable, verb)
			})
		}
	})
}

func checkNoConfigDatabase(t *testing.T, root string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, ".exa")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("configuration reads created a database directory: %v", err)
	}
}

func observeConfigCommands(t *testing.T, executable, root, value string, id int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), configCutoverTimeout)
	defer cancel()
	got := runConfigAtContext(ctx, t, executable, root, "", "get", queryTestKey)
	expectConfigResult(t, got, result{stdout: value + "\n"})
	history := runConfigAtContext(ctx, t, executable, root, "", "history", queryTestKey, "-n", "1", "-o=json")
	if id == 0 {
		expectConfigResult(t, history, result{stdout: "[]\n"})
		return
	}
	if history.code != wantOK || history.stderr != "" {
		t.Fatalf("history failed: %+v", history)
	}
	rows := decodeConfigHistory(t, history.stdout)
	if len(rows) != 1 {
		t.Fatalf("history limit 1 returned %d rows", len(rows))
	}
	assertCommitRow(t, rows, id, value)
}

func assertCommitRow(t *testing.T, rows []pinnedHistoryRow, id int64, value string) {
	t.Helper()
	if len(rows) < 1 || rows[0].ID != id || rows[0].Value == nil || *rows[0].Value != value {
		t.Fatalf("first row did not record id=%d, value=%s: %+v", id, value, rows)
	}
}

func checkLiveConfigWAL(t *testing.T, executable string) {
	t.Helper()
	root := configWorkspace(t)
	path := copyPinnedConfig(t, root, "set-first.db")
	baseline := snapshotConfigFiles(t, path)
	assertCommitRow(t, configRowsFromCopy(t, baseline), 268, "1500")

	ctx, cancel := context.WithTimeout(t.Context(), configCutoverTimeout)
	defer cancel()
	writer := configWALWriter(ctx, t, path)
	id := commitConfigWAL(ctx, t, writer)
	before := snapshotConfigFiles(t, path)
	if sha256.Sum256(before.main) != sha256.Sum256(baseline.main) || !hasCommittedWALFrame(before.wal) {
		t.Fatal("the 2500 commit was not confined to the WAL")
	}
	t.Logf("live writer committed row %d with main SHA-256 %x and WAL SHA-256 %x",
		id, sha256.Sum256(before.main), sha256.Sum256(before.wal))
	beforeRows := configRowsFromCopy(t, before)
	assertCommitRow(t, beforeRows, id, "2500")
	observeConfigCommands(t, executable, root, "2500", id)
	after := snapshotConfigFiles(t, path)
	assertStableConfigFiles(t, before, after)
	if afterRows := configRowsFromCopy(t, after); !reflect.DeepEqual(beforeRows, afterRows) {
		t.Fatal("query-only interval changed committed rows")
	}
}

func configWALWriter(ctx context.Context, t *testing.T, path string) *sql.Conn {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err = conn.ExecContext(ctx, "PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	return conn
}

func commitConfigWAL(ctx context.Context, t *testing.T, conn *sql.Conn) int64 {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	const insert = "INSERT INTO config_overrides(key,value,source,swap_class) VALUES (?,?,'cli','hot')"
	if _, err = tx.ExecContext(ctx, insert, queryTestKey, "2500"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err = conn.QueryRowContext(ctx, "SELECT last_insert_rowid()").Scan(&id); err != nil || id <= 268 {
		t.Fatalf("live writer ID = %d: %v", id, err)
	}
	return id
}

type configFiles struct {
	rootEntries  []string
	otherEntries []string
	main         []byte
	wal          []byte
}

func snapshotConfigFiles(t *testing.T, path string) configFiles {
	t.Helper()
	dir := filepath.Dir(path)
	snapshot := configFiles{
		rootEntries:  configDirNames(t, filepath.Dir(dir), false),
		otherEntries: configDirNames(t, dir, true),
		main:         []byte(readConfigFile(t, path)),
	}
	wal, err := os.ReadFile(path + "-wal")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	snapshot.wal = wal
	return snapshot
}

func configDirNames(t *testing.T, dir string, allowSideFiles bool) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if allowSideFiles && (entry.Name() == "config.db-shm" || entry.Name() == "config.db-wal") {
			continue
		}
		names = append(names, entry.Name())
	}
	return names
}

func assertStableConfigFiles(t *testing.T, before, after configFiles) {
	t.Helper()
	if !reflect.DeepEqual(before.rootEntries, after.rootEntries) ||
		!reflect.DeepEqual(before.otherEntries, after.otherEntries) ||
		sha256.Sum256(before.main) != sha256.Sum256(after.main) ||
		!bytes.Equal(before.wal, after.wal) {
		t.Fatal("query-only interval changed directory entries, main bytes or WAL frames")
	}
}

func hasCommittedWALFrame(wal []byte) bool {
	const header, frameHeader, pageSizeField, commitField = 32, 24, 8, 4
	if len(wal) < header+frameHeader {
		return false
	}
	frameSize := int(binary.BigEndian.Uint32(wal[pageSizeField:])) + frameHeader
	for frame := header; frame+frameSize <= len(wal); frame += frameSize {
		if binary.BigEndian.Uint32(wal[frame+commitField:]) != 0 {
			return true
		}
	}
	return false
}

func configRowsFromCopy(t *testing.T, files configFiles) []pinnedHistoryRow {
	t.Helper()
	path := filepath.Join(t.TempDir(), "copy.db")
	writeConfigText(t, path, string(files.main))
	if len(files.wal) > 0 {
		writeConfigText(t, path+"-wal", string(files.wal))
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	const query = `SELECT id, value, source, swap_class, created_at
		FROM main.config_overrides WHERE key=? ORDER BY id DESC`
	rows, err := db.QueryContext(t.Context(), query, queryTestKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var result []pinnedHistoryRow
	for rows.Next() {
		var row pinnedHistoryRow
		if err = rows.Scan(&row.ID, &row.Value, &row.Source, &row.SwapClass, &row.CreatedAt); err != nil {
			t.Fatal(err)
		}
		result = append(result, row)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}
