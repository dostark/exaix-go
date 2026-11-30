package journalstore

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

func TestInsertRecordRequiresTheStoredHashes(t *testing.T) {
	// The row is stored, so the affected-row count passes and only the read-back can see the change.
	rewrite := "CREATE TRIGGER rewrite AFTER INSERT ON activity " +
		"BEGIN UPDATE activity SET row_hash = 'x' WHERE rowid = new.rowid; END"
	store := storeWithSchema(t, activityDDL(divergentColumns, ""), rewrite)
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	record, err := l1.EncodeJournalRecord(appendInput("row-1", "trace-1"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = insertRecord(t.Context(), tx, record); KindOf(err) != StoreWriteFailed {
		t.Fatalf("a changed stored hash returned %v", err)
	}
}

// An ignored copy of an identical record leaves the earlier rowid, whose links match. Only the
// affected-row count can see that nothing was written.
func TestInsertRecordRequiresAnAffectedRow(t *testing.T) {
	columns := replaceOnce(divergentColumns, "id TEXT PRIMARY KEY", "id TEXT PRIMARY KEY ON CONFLICT IGNORE")
	store := storeWithSchema(t, activityDDL(columns, ""))
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	record, err := l1.EncodeJournalRecord(appendInput("row-1", "trace-1"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = insertRecord(t.Context(), tx, record); err != nil {
		t.Fatal(err)
	}
	if _, err = insertRecord(t.Context(), tx, record); KindOf(err) != StoreWriteFailed {
		t.Fatalf("an ignored copy returned %v", err)
	}
}

func TestZeroOptionsKeepForeignKeysOn(t *testing.T) {
	tests := map[string]struct {
		opts Options
		want string
	}{
		"unset":    {opts: Options{Create: true}, want: "1"},
		"disabled": {opts: Options{Create: true, ForeignKeys: new(false)}, want: "0"},
		"enabled":  {opts: Options{Create: true, ForeignKeys: new(true)}, want: "1"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			store, err := Open(filepath.Join(t.TempDir(), "j.db"), test.opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if got, scalarErr := store.scalar("PRAGMA foreign_keys"); scalarErr != nil || got != test.want {
				t.Fatalf("foreign_keys is %q, %v, want %q", got, scalarErr, test.want)
			}
		})
	}
}

// holdReader keeps a shared lock, so the commit of a rollback-journal writer is refused.
func holdReader(t *testing.T, path string) func() {
	t.Helper()
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{"BEGIN", "SELECT count(*) FROM activity"} {
		var ignored any
		row := conn.QueryRowContext(context.Background(), statement)
		_ = row.Scan(&ignored)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_ = conn.Close()
		_ = db.Close()
	}
	t.Cleanup(release)
	return release
}

// assertFailedCommit commits against a held shared lock, then again after the reader is gone.
func assertFailedCommit(t *testing.T, call func(context.Context, *Store) error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal.db")
	buffer, opts := loggedOptions()
	opts.JournalMode, opts.BusyTimeoutMs, opts.Create = leaf.SqliteJournalDelete, lockWaitMs, true
	store, err := Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	release := holdReader(t, path)
	if kind := KindOf(call(t.Context(), store)); kind != StoreBusy {
		t.Fatalf("kind %q, want %q", kind, StoreBusy)
	}
	if !strings.Contains(buffer.String(), `"cause":"commit_failed"`) {
		t.Fatalf("logs %s", buffer.String())
	}
	release()
	if err = call(t.Context(), store); err != nil {
		t.Fatalf("the lock was not released: %v", err)
	}
	if count := activityCount(t, store); count != 1 {
		t.Fatalf("%d rows, want 1", count)
	}
}

func TestFailedCommitIsRecordedAndReleasesTheLock(t *testing.T) {
	inputs := []l1.JournalInput{appendInput("row-1", "trace-1")}
	record, err := l1.EncodeJournalRecord(appendInput("audit-1", "trace-1"), "")
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]func(context.Context, *Store) error{
		"append inputs": func(ctx context.Context, store *Store) error {
			_, appendErr := store.AppendInputs(ctx, inputs)
			return appendErr
		},
		"audit append": func(ctx context.Context, store *Store) error {
			_, appendErr := store.Append(ctx, record, "operation-1")
			return appendErr
		},
		"write tx": func(ctx context.Context, store *Store) error {
			_, txErr := store.WithWriteTx(ctx, func(tx l1.JournalTx) error { return tx.AppendInputs(inputs) })
			return txErr
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) { assertFailedCommit(t, call) })
	}
}
