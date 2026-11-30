package journalstore

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

// leaveHotJournal kills a child inside a spilled rollback-mode transaction.
func leaveHotJournal(t *testing.T, path string) {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "hot_child")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./testdata/hot_child")
	build.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	command := exec.CommandContext(t.Context(), binary, "-db", path)
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stderr = os.Stderr
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err = stdout.Read(make([]byte, 1)); err != nil {
		_ = command.Process.Kill()
		t.Fatalf("the writer did not signal: %v", err)
	}
	if err = command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
	if info, statErr := os.Stat(path + "-journal"); statErr != nil || info.Size() == 0 {
		t.Fatalf("no hot journal was left: %v, %v", info, statErr)
	}
}

func journalRowsOf(t *testing.T, path string) []l1.JournalChainRow {
	t.Helper()
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalDelete, ForeignKeys: true})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestOpenRecoversHotRollbackJournal(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the crash evidence covers linux/amd64")
	}
	path := copyReferenceJournal(t)
	before := journalRowsOf(t, path)
	leaveHotJournal(t, path)
	after := journalRowsOf(t, path)
	if len(after) != len(before) || *after[len(after)-1].RowHash != *before[len(before)-1].RowHash {
		t.Fatalf("recovered %d rows, want %d with the old head", len(after), len(before))
	}
	if result := l1.VerifyJournalChain(after); !result.OK {
		t.Fatalf("the recovered chain did not verify: %+v", result)
	}
}

func TestOpenKeepsTheJournalModeOfARefusedHotFile(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the crash evidence covers linux/amd64")
	}
	path := copyReferenceJournal(t)
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalDelete, ForeignKeys: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(t.Context(), blockingTrigger); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	leaveHotJournal(t, path)
	if _, err = Open(path, Options{ForeignKeys: true}); KindOf(err) != StoreSchemaRefused {
		t.Fatalf("returned %v, want a schema refusal", err)
	}
	header, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Bytes 18 and 19 of the SQLite header are 1 for a rollback journal and 2 for write-ahead logging.
	if header[18] != 1 || header[19] != 1 {
		t.Fatalf("the refused file was converted: format %d/%d", header[18], header[19])
	}
}
