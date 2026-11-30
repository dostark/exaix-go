package journalstore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// restrict changes a mode for the test and restores it, so the temporary directory can be removed.
func restrict(t *testing.T, path string, mode, restore fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, restore) })
}

// writeAheadCopy copies a journal and its write-ahead log, without the shared-memory file.
func writeAheadCopy(t *testing.T) string {
	t.Helper()
	source := copyReferenceJournal(t)
	writer, err := Open(source, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	if _, err = writer.db.ExecContext(t.Context(), "CREATE TABLE later (x)"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "journal.db")
	for _, suffix := range []string{"", walSuffix} {
		data, readErr := os.ReadFile(source + suffix)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err = os.WriteFile(target+suffix, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return target
}

func TestOpenNamesAJournalItCannotRecover(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Geteuid() == 0 {
		t.Skip("file modes bind a linux/amd64 user that is not root")
	}
	hot := func(t *testing.T) string {
		t.Helper()
		path := copyReferenceJournal(t)
		if got := journalRowsOf(t, path); len(got) == 0 {
			t.Fatal("no rows")
		}
		leaveHotJournal(t, path)
		return path
	}
	cases := map[string]func(t *testing.T) string{
		"hot journal, read-only file": func(t *testing.T) string {
			t.Helper()
			path := hot(t)
			restrict(t, path, 0o400, 0o600)
			return path
		},
		"hot journal, read-only directory": func(t *testing.T) string {
			t.Helper()
			path := hot(t)
			restrict(t, filepath.Dir(path), 0o500, 0o700)
			return path
		},
		"hot journal, unreadable journal": func(t *testing.T) string {
			t.Helper()
			path := hot(t)
			restrict(t, path+rollbackSuffix, 0, 0o600)
			return path
		},
		"write-ahead log, read-only directory": func(t *testing.T) string {
			t.Helper()
			path := writeAheadCopy(t)
			restrict(t, filepath.Dir(path), 0o500, 0o700)
			return path
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			store, err := Open(prepare(t), Options{})
			if err == nil {
				_ = store.Close()
				t.Fatal("the journal opened")
			}
			storeErr, ok := errors.AsType[*StoreError](err)
			if !ok || storeErr.Kind != StoreOpenFailed {
				t.Fatalf("returned %v (store error: %t), want %s", err, ok, StoreOpenFailed)
			}
		})
	}
}
