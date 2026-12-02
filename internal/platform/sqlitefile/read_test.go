package sqlitefile

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modernc.org/sqlite"
)

const countSchema = "SELECT count(*) FROM sqlite_schema"

func createDB(t *testing.T) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "read.db")
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE data (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	return path, db
}

func TestReadHandlePinsAdmittedConnection(t *testing.T) {
	path, _ := createDB(t)
	ctx := t.Context()
	var admitted *sql.Conn
	attempts := 0
	opts := ReadOptions{CheckSchema: func(ctx context.Context, conn *sql.Conn) error {
		attempts++
		admitted = conn
		var count int
		return conn.QueryRowContext(ctx, countSchema).Scan(&count)
	}}
	first, err := OpenReadOnly(ctx, path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	first.db.SetMaxOpenConns(1)
	if first.Conn() != admitted || first.db.Stats().InUse != 1 || attempts != 1 {
		t.Fatal("the read handle did not retain the admitted connection")
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	checkConnectionClosed(t, admitted)
	second, err := OpenReadOnly(ctx, path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if second.Conn() != admitted || second.Conn() == first.Conn() || attempts != 2 {
		t.Fatal("reopen did not admit its own connection")
	}
}

func checkConnectionClosed(t *testing.T, conn *sql.Conn) {
	t.Helper()
	if err := conn.PingContext(t.Context()); !errors.Is(err, sql.ErrConnDone) {
		t.Fatalf("reserved connection returned %v after close", err)
	}
}

func TestReadHandleErrorCauses(t *testing.T) {
	path, db := createDB(t)
	t.Run("entry context", func(t *testing.T) {
		checkEntryContext(t, path)
	})
	t.Run("callback outcome", func(t *testing.T) {
		checkCallbackOutcome(t, path)
	})
	t.Run("locked", func(t *testing.T) {
		checkLocked(t, path, db)
	})
}

func checkEntryContext(t *testing.T, path string) {
	t.Helper()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, finish := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer finish()
	for _, ctx := range []context.Context{canceled, expired} {
		handle, err := OpenReadOnly(ctx, path, ReadOptions{})
		if handle != nil || !errors.Is(err, ctx.Err()) {
			t.Fatalf("context cause returned %v, %v", handle, err)
		}
	}
}

func checkCallbackOutcome(t *testing.T, path string) {
	t.Helper()
	sentinel := errors.New("schema refusal")
	var admitted *sql.Conn
	opts := ReadOptions{CheckSchema: func(_ context.Context, conn *sql.Conn) error {
		admitted = conn
		return sentinel
	}}
	handle, err := OpenReadOnly(t.Context(), path, opts)
	if handle != nil || !errors.Is(err, sentinel) || errors.Unwrap(err) != nil {
		t.Fatalf("callback outcome returned %v, %v", handle, err)
	}
	checkConnectionClosed(t, admitted)
}

func checkLocked(t *testing.T, path string, db *sql.DB) {
	t.Helper()
	writer, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if _, err = writer.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = writer.ExecContext(t.Context(), "ROLLBACK") }()
	var reader *sql.Conn
	handle, err := OpenReadOnly(t.Context(), path, ReadOptions{
		BusyTimeoutMs: 1,
		CheckSchema: func(ctx context.Context, conn *sql.Conn) error {
			reader = conn
			var count int
			return conn.QueryRowContext(ctx, countSchema).Scan(&count)
		},
	})
	driverErr, ok := errors.AsType[*sqlite.Error](err)
	const sqliteBusy = 5
	if handle != nil || !ok || driverErr.Code() != sqliteBusy {
		t.Fatalf("exclusive lock returned %v, %v", handle, err)
	}
	checkConnectionClosed(t, reader)
}

func TestCheckPathAndDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "plain")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	const absent = "absent"
	cases := map[string]struct {
		got  error
		want Kind
	}{
		"file":        {CheckPath(file, false), ""},
		"missing":     {CheckPath(filepath.Join(dir, absent), false), PathNotFound},
		"create":      {CheckPath(filepath.Join(dir, absent), true), ""},
		"dir as file": {CheckPath(dir, false), PathNotRegular},
		"directory":   {CheckDir(dir), ""},
		"file as dir": {CheckDir(file), PathNotRegular},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) { checkPathKind(t, tc.got, tc.want) })
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, absent), link); err == nil {
		checkPathKind(t, CheckDir(link), PathSymlink)
		checkPathKind(t, CheckPath(link, true), PathSymlink)
	}
}

func checkPathKind(t *testing.T, err error, want Kind) {
	t.Helper()
	got, _ := errors.AsType[*Error](err)
	if want == "" && err == nil {
		return
	}
	if got == nil || got.Kind != want {
		t.Fatalf("path check returned %v, want %q", err, want)
	}
}

func TestReadHandleCloseZeroAndNil(t *testing.T) {
	var nilHandle *ReadHandle
	if err := nilHandle.Close(); err != nil {
		t.Fatalf("nil ReadHandle.Close returned %v", err)
	}
	var zeroHandle ReadHandle
	if err := zeroHandle.Close(); err != nil {
		t.Fatalf("zero ReadHandle.Close returned %v", err)
	}
}
