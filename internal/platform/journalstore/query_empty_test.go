package journalstore

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenQueryOnlyEmptyOnSuccessfulCount(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	opts := QueryOptions{AllowEmpty: true, BusyTimeoutMs: 1}
	store, err := OpenQuery(ctx, empty, opts)
	if store != nil || !errors.Is(err, ErrEmpty) {
		t.Fatalf("empty database returned %v, %v", store, err)
	}
	store, err = OpenQuery(ctx, empty, QueryOptions{})
	if store != nil || KindOf(err) != StoreNotJournal {
		t.Fatalf("list admission on empty database returned %v, %v", store, err)
	}

	t.Run("busy schema count", func(t *testing.T) { testQueryBusyEmpty(t, empty, opts) })
	t.Run("corrupt schema count", func(t *testing.T) { testQueryCorruptEmpty(t, opts) })
}

func testQueryBusyEmpty(t *testing.T, empty string, opts QueryOptions) {
	t.Helper()
	ctx := t.Context()
	db, err := sql.Open(driverName, empty)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		t.Fatalf("empty admission left a read lock: %v", err)
	}
	store, err := OpenQuery(ctx, empty, opts)
	if store != nil || errors.Is(err, ErrEmpty) || KindOf(err) != StoreBusy {
		t.Fatalf("busy schema count returned %v, %v", store, err)
	}
	if _, err = db.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
}

func testQueryCorruptEmpty(t *testing.T, opts QueryOptions) {
	t.Helper()
	corrupt := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(corrupt, []byte("this is not SQLite"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenQuery(t.Context(), corrupt, opts)
	if store != nil || errors.Is(err, ErrEmpty) || KindOf(err) != StoreNotJournal {
		t.Fatalf("corrupt schema count returned %v, %v", store, err)
	}
}
