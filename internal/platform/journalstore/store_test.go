package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	contractJournalMode = "wal"
	heldConnections     = 2
	storedTimestamp     = "2026-11-27T10:00:00.000Z"
)

func TestOpenAppliesConnectionContract(t *testing.T) {
	path := filepath.Join(t.TempDir(), "contract.db")
	first, err := Open(path, Options{
		JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, BusyTimeoutMs: 5000, Create: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	second, err := Open(path, Options{
		JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, BusyTimeoutMs: 1234.6, Create: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	assertPragmasOnTwoHeldConnections(t, first)
	if value, err := second.scalar("PRAGMA busy_timeout"); err != nil || value != "1235" {
		t.Fatalf("second busy_timeout is %q, %v", value, err)
	}
}

// assertPragmasOnTwoHeldConnections holds two pooled connections of one store at once, so a setting that
// reached only one of them fails.
func assertPragmasOnTwoHeldConnections(t *testing.T, store *Store) {
	t.Helper()
	want := map[string]string{
		"journal_mode":   contractJournalMode,
		"foreign_keys":   "1",
		"synchronous":    "2",
		"trusted_schema": "0",
		"busy_timeout":   "5000",
	}
	connections := make([]*sql.Conn, 0, heldConnections)
	for range heldConnections {
		conn, err := store.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		connections = append(connections, conn)
	}
	for index, conn := range connections {
		for pragma, expected := range want {
			var value string
			if err := conn.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&value); err != nil {
				t.Fatalf("connection %d %s: %v", index, pragma, err)
			}
			if value != expected {
				t.Fatalf("connection %d %s is %q, want %q", index, pragma, value, expected)
			}
		}
	}
}

func TestOpenRefusesUnsafeModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unsafe.db")
	for _, mode := range []leaf.SqliteJournalMode{leaf.SqliteJournalOff, leaf.SqliteJournalMemory} {
		_, err := Open(path, Options{JournalMode: mode, ForeignKeys: true, BusyTimeoutMs: 5000})
		if err == nil {
			t.Fatalf("%s was accepted", mode)
		}
		if kind := KindOf(err); kind != StoreUnsafeMode {
			t.Fatalf("%s returned %q, want %q", mode, kind, StoreUnsafeMode)
		}
	}
}

func TestOpenRefusesUnusablePaths(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.db")
	if _, err := Open(missing, Options{ForeignKeys: true}); KindOf(err) != StoreNotFound {
		t.Fatalf("missing path returned %v", err)
	}
	if _, err := Open(dir, Options{ForeignKeys: true}); KindOf(err) != StoreNotRegular {
		t.Fatalf("directory returned %v", err)
	}
	target := filepath.Join(dir, "target.db")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.db")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(link, Options{ForeignKeys: true}); KindOf(err) != StoreSymlink {
		t.Fatalf("symlink returned %v", err)
	}
}

func TestChainRowsKeepsStoredTimestampText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.db")
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err = store.db.ExecContext(context.Background(), `
		CREATE TABLE activity (
			id TEXT PRIMARY KEY, trace_id TEXT NOT NULL, actor TEXT NOT NULL,
			action_type TEXT NOT NULL, timestamp DATETIME NOT NULL, payload TEXT NOT NULL,
			prev_hash TEXT, row_hash TEXT
		)`); err != nil {
		t.Fatal(err)
	}
	stamp, err := time.Parse("2006-01-02T15:04:05.000Z", storedTimestamp)
	if err != nil {
		t.Fatal(err)
	}
	record, err := l1.EncodeJournalRecord(l1.JournalInput{
		ID: "row-1", TraceID: "trace-1", Actor: "system", ActionType: "test.action",
		Payload: []byte("{}"), Timestamp: stamp,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(context.Background(),
		`INSERT INTO activity (id, trace_id, actor, action_type, timestamp, payload, prev_hash, row_hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ID, record.TraceID, record.Actor, record.ActionType, record.Timestamp,
		record.Payload, record.PrevHash, record.RowHash,
	); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Timestamp != storedTimestamp {
		t.Fatalf("rows %+v", rows)
	}
	if result := l1.VerifyJournalChain(rows); !result.OK {
		t.Fatalf("the stored row did not verify: %+v", result)
	}
}

func TestChainRowsRefusesANonJournalTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "view.db")
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	statements := "CREATE TABLE base (id TEXT); CREATE VIEW activity AS SELECT * FROM base"
	if _, err = store.db.ExecContext(context.Background(), statements); err != nil {
		t.Fatal(err)
	}
	_, err = store.ChainRows(context.Background())
	if KindOf(err) != StoreNotJournal {
		t.Fatalf("view returned %v", err)
	}
}

func TestKindOfIgnoresOtherErrors(t *testing.T) {
	if kind := KindOf(errors.New("plain")); kind != StoreOpenFailed {
		t.Fatalf("plain error returned %q", kind)
	}
}
