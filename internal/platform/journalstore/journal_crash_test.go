package journalstore

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

func buildAppendChild(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "append_child")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./testdata/append_child")
	build.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	return binary
}

// seedCrashJournal writes one row and returns its hash.
func seedCrashJournal(t *testing.T, path string) string {
	t.Helper()
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	ack, err := store.AppendInputs(context.Background(), []l1.JournalInput{appendInput("row-1", "trace-1")})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	return ack.HeadHash
}

// killWriter starts the child, waits for its post-INSERT signal and kills it.
func killWriter(t *testing.T, binary, path string) {
	t.Helper()
	command := exec.CommandContext(t.Context(), binary, "-db", path, "-id", "row-2")
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stderr = os.Stderr
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 1)
	if _, err = stdout.Read(buffer); err != nil {
		_ = command.Process.Kill()
		t.Fatalf("the writer did not signal: %v", err)
	}
	if err = command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
}

// assertCrashRecovered checks the reopened journal and the next append.
func assertCrashRecovered(t *testing.T, path, oldHead string) {
	t.Helper()
	reopened, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	integrity, err := reopened.scalar("PRAGMA integrity_check")
	if err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q, %v", integrity, err)
	}
	rows, err := reopened.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].RowHash == nil || *rows[0].RowHash != oldHead {
		t.Fatalf("reopened rows %+v, old head %q", rows, oldHead)
	}
	if verified := l1.VerifyJournalChain(rows); !verified.OK {
		t.Fatalf("the chain did not verify: %+v", verified)
	}
	next := []l1.JournalInput{appendInput("row-3", "trace-3")}
	if _, err = reopened.AppendInputs(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	extended, err := reopened.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(extended) != 2 || extended[1].PrevHash == nil || *extended[1].PrevHash != oldHead {
		t.Fatalf("the next append did not link to the old head: %+v", extended)
	}
	if verified := l1.VerifyJournalChain(extended); !verified.OK {
		t.Fatalf("the extended chain did not verify: %+v", verified)
	}
}

func TestKilledWriterLeavesNoPartialRow(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("SEC-11 crash evidence covers linux/amd64 in this phase")
	}
	binary := buildAppendChild(t)
	path := filepath.Join(t.TempDir(), "crash.db")
	oldHead := seedCrashJournal(t, path)
	killWriter(t, binary, path)
	assertCrashRecovered(t, path, oldHead)
}
