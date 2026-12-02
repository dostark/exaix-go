package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/sqlitefile"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const lockWaitMs = 50

func TestConnectionDSNHasEmptyAuthority(t *testing.T) {
	tests := map[string]struct{ path, wantPath string }{
		"absolute":      {path: "/var/lib/exa/journal.db", wantPath: "/var/lib/exa/journal.db"},
		"drive letter":  {path: "C:/Users/x/journal.db", wantPath: "/C:/Users/x/journal.db"},
		"special chars": {path: "/tmp/a%20#?b.db", wantPath: "/tmp/a%20#?b.db"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			dsn := sqlitefile.FileURI(test.path, url.Values{"mode": {"rw"}})
			if !strings.HasPrefix(dsn, "file:///") {
				t.Fatalf("dsn %q has an authority", dsn)
			}
			parsed, err := url.Parse(dsn)
			if err != nil || parsed.Host != "" || parsed.Path != test.wantPath || parsed.Query().Get("mode") != "rw" {
				t.Fatalf("dsn %q parses to %+v, %v", dsn, parsed, err)
			}
		})
	}
}

func TestOpenAcceptsRelativePaths(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, path := range []string{"j.db", "./k.db"} {
		created, err := Open(path, Options{Create: true})
		if err != nil {
			t.Fatalf("%s create: %v", path, err)
		}
		if err = created.EnsureSchema(t.Context()); err != nil {
			t.Fatalf("%s schema: %v", path, err)
		}
		_ = created.Close()
		reopened, err := Open(path, Options{})
		if err != nil {
			t.Fatalf("%s reopen: %v", path, err)
		}
		_ = reopened.Close()
	}
}

// holdLock keeps an exclusive transaction open on a second connection until the test ends.
func holdLock(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(context.Background(), "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		_ = db.Close()
	})
}

func lockedJournal(t *testing.T) (string, Options) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "locked.db")
	opts := Options{JournalMode: leaf.SqliteJournalDelete, BusyTimeoutMs: lockWaitMs, Create: true}
	store, err := Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	return path, opts
}

func TestStoreReportsBusy(t *testing.T) {
	path, opts := lockedJournal(t)
	store, err := Open(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record, err := l1.EncodeJournalRecord(appendInput("audit-1", "trace-audit"), "")
	if err != nil {
		t.Fatal(err)
	}
	holdLock(t, path)
	ctx := t.Context()
	inputs := []l1.JournalInput{appendInput("row-1", "trace-1")}
	calls := map[string]func() error{
		"open": func() error {
			_, openErr := Open(path, opts)
			return openErr
		},
		"read": func() error {
			_, readErr := store.ChainRows(ctx)
			return readErr
		},
		"check schema": func() error { return store.CheckSchema(ctx) },
		"append inputs": func() error {
			_, appendErr := store.AppendInputs(ctx, inputs)
			return appendErr
		},
		"audit append": func() error {
			_, appendErr := store.Append(ctx, record, "operation-1")
			return appendErr
		},
		"write tx": func() error {
			_, txErr := store.WithWriteTx(ctx, func(l1.JournalTx) error { return nil })
			return txErr
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if got := KindOf(call()); got != StoreBusy {
				t.Fatalf("kind %q, want %q", got, StoreBusy)
			}
		})
	}
}

func TestCanceledReadReturnsTheContextError(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.ChainRows(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read returned %v", err)
	}
	if err := store.CheckSchema(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled check returned %v", err)
	}
}
