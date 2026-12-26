//go:build linux

package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

func createForeignSQLiteDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), "CREATE TABLE other (x INTEGER)"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertTableNames(t *testing.T, dbPath, wantTable, forbidTable string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var count int
	if err := db.QueryRowContext(
		context.Background(), "SELECT count(*) FROM sqlite_schema WHERE name = ?", wantTable,
	).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected table %q in %s: count=%d err=%v", wantTable, dbPath, count, err)
	}
	if err := db.QueryRowContext(
		context.Background(), "SELECT count(*) FROM sqlite_schema WHERE name = ?", forbidTable,
	).Scan(&count); err != nil || count != 0 {
		t.Fatalf("forbidden table %q found in %s: count=%d err=%v", forbidTable, dbPath, count, err)
	}
}

func assertNoSocket(t *testing.T, root string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".exa", "daemon.sock")); !os.IsNotExist(err) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func checkForeignJournalFailure(t *testing.T, binary string) {
	t.Helper()
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	mkdirChmod(t, filepath.Join(root, ".exa"), 0o700)
	dbPath := filepath.Join(root, ".exa", "journal.db")
	createForeignSQLiteDB(t, dbPath)

	got := runExaix(t, binary, "daemon", "--config", cfgPath)
	if got.code != wantInvalid || !strings.Contains(got.stderr, "daemon error: journal_not_journal") {
		t.Fatalf("foreign journal: code=%d stderr=%q", got.code, got.stderr)
	}
	assertTableNames(t, dbPath, "other", "activity")
	assertNoSocket(t, root)
}

func checkReadOnlyJournalFailure(t *testing.T, binary string) {
	t.Helper()
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(
		t, root, "[system]\nroot = \".\"\n[database.sqlite]\njournal_mode = \"truncate\"\n",
	)
	runDaemonLifecycleOnce(t, binary, cfgPath)
	dbPath := filepath.Join(root, ".exa", "journal.db")
	if err := os.Chmod(dbPath, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dbPath, 0o600) })

	beforeCount := len(readDaemonActivityRows(t, dbPath))
	got := runExaix(t, binary, "daemon", "--config", cfgPath)
	if got.code != wantInvalid || !strings.Contains(got.stderr, "daemon error: journal_") {
		t.Fatalf("read-only journal: code=%d stderr=%q", got.code, got.stderr)
	}
	if afterCount := len(readDaemonActivityRows(t, dbPath)); afterCount != beforeCount {
		t.Fatalf("read-only journal mutated: before=%d after=%d", beforeCount, afterCount)
	}
	assertNoSocket(t, root)
}

func checkRequestPathFileFailure(t *testing.T, binary string) {
	t.Helper()
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	if err := os.MkdirAll(filepath.Join(root, "Workspace"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Workspace", "Requests"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := runExaix(t, binary, "daemon", "--config", cfgPath)
	if got.code != wantInvalid || !strings.Contains(got.stderr, "daemon error: watch_failed") {
		t.Fatalf("request path file: code=%d stderr=%q", got.code, got.stderr)
	}
	assertNoSocket(t, root)
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestDaemonFailureWithholdsReadiness(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)

	t.Run("foreign journal", func(t *testing.T) { checkForeignJournalFailure(t, binary) })
	t.Run("read-only journal", func(t *testing.T) { checkReadOnlyJournalFailure(t, binary) })
	t.Run("unsafe endpoint", func(t *testing.T) {
		root := shortTempDir(t)
		cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
		mkdirChmod(t, filepath.Join(root, ".exa"), 0o700)
		if err := os.WriteFile(filepath.Join(root, ".exa", "daemon.sock"), []byte("not-a-sock"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := runExaix(t, binary, "daemon", "--config", cfgPath)
		if got.code != wantInvalid || !strings.Contains(got.stderr, "daemon error: endpoint_unsafe") {
			t.Fatalf("unsafe endpoint: code=%d stderr=%q", got.code, got.stderr)
		}
	})
	t.Run("request path is file", func(t *testing.T) { checkRequestPathFileFailure(t, binary) })
	t.Run("lock held by another process", func(t *testing.T) {
		root := shortTempDir(t)
		cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
		proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
		waitForDaemonReadyLog(t, scanner)

		got := runExaix(t, binary, "daemon", "--config", cfgPath)
		if got.code != wantAlreadyRunning || !strings.Contains(got.stderr, "daemon error: already_running") {
			t.Fatalf("locked workspace: code=%d stderr=%q", got.code, got.stderr)
		}
		stopDaemonProcess(t, proc, scanner)
	})
}

func TestDaemonRestartsAfterKill(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	journalPath := filepath.Join(root, ".exa", "journal.db")

	first, firstScanner := startDaemonProcess(t, binary, "--config", cfgPath)
	waitForDaemonReadyLog(t, firstScanner)
	if err := first.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL: %v", err)
	}
	for firstScanner.Scan() {
	}
	_ = first.Wait()

	second, secondScanner := startDaemonProcess(t, binary, "--config", cfgPath)
	waitForDaemonReadyLog(t, secondScanner)
	stopRes := runExactl(t, binary, "daemon", "stop", "--config", cfgPath)
	if stopRes.code != wantOK {
		t.Fatalf("stop after restart: code=%d stderr=%q", stopRes.code, stopRes.stderr)
	}
	for secondScanner.Scan() {
	}
	if err := second.Wait(); err != nil {
		t.Fatalf("second daemon exit: %v", err)
	}

	verify := runExactl(t, binary, "log", "verify", "--db", journalPath)
	if verify.code != wantOK || !strings.Contains(verify.stdout, "OK: true") {
		t.Fatalf("log verify after kill+restart: code=%d stdout=%q stderr=%q",
			verify.code, verify.stdout, verify.stderr)
	}
}

func drainProcessFailure(t *testing.T, proc *exec.Cmd, scanner *bufio.Scanner) string {
	t.Helper()
	var stderrLines strings.Builder
	for scanner.Scan() {
		stderrLines.WriteString(scanner.Text())
		stderrLines.WriteByte('\n')
	}
	if err := proc.Wait(); err == nil {
		t.Fatalf("expected non-zero exit; stderr=%q", stderrLines.String())
	}
	return stderrLines.String()
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestDaemonRunFailureStops(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)

	t.Run("removed request directory", func(t *testing.T) {
		root := shortTempDir(t)
		cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
		proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
		waitForDaemonReadyLog(t, scanner)

		if err := os.RemoveAll(filepath.Join(root, "Workspace", "Requests")); err != nil {
			t.Fatal(err)
		}
		raw := drainProcessFailure(t, proc, scanner)
		if !strings.Contains(raw, "daemon error: watch_failed") {
			t.Fatalf("expected watch_failed in stderr=%q", raw)
		}
		assertNoSocket(t, root)
	})

	t.Run("read-only journal during run emits audit degraded and cleans up", func(t *testing.T) {
		root := shortTempDir(t)
		cfgPath := writeDaemonConfig(
			t, root,
			"[system]\nroot = \".\"\n"+
				"[database.sqlite]\njournal_mode = \"delete\"\nbusy_timeout_ms = 200\n"+
				"[watcher]\ndebounce_ms = 50\nstability_check = false\n",
		)
		proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
		waitForDaemonReadyLog(t, scanner)

		rollbackPath := filepath.Join(root, ".exa", "journal.db-journal")
		if err := os.WriteFile(rollbackPath, []byte("ro"), 0o400); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(rollbackPath, 0o600) })

		failReq := filepath.Join(root, "Workspace", "Requests", "fail.md")
		if err := os.WriteFile(failReq, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		raw := drainProcessFailure(t, proc, scanner)
		if !strings.Contains(raw, `"stop_reason":"journal_failed"`) {
			t.Fatalf("expected stop_reason journal_failed in stderr=%q", raw)
		}
		if !strings.Contains(raw, "daemon.audit.degraded") || !strings.Contains(raw, "daemon error: journal_") {
			t.Fatalf("expected daemon.audit.degraded and journal_ error in stderr=%q", raw)
		}
		assertNoSocket(t, root)
	})
}

// observedJournal reports the readiness append and the result of each file.detected append.
type observedJournal struct {
	daemon.Journal
	ready   chan struct{}
	results chan error
}

func observeJournal(inner daemon.Journal) *observedJournal {
	return &observedJournal{Journal: inner, ready: make(chan struct{}), results: make(chan error, 8)}
}

func (j *observedJournal) AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	ack, err := j.Journal.AppendInputs(ctx, inputs)
	switch inputs[0].ActionType {
	case daemon.EventDaemonReady:
		close(j.ready)
	case daemon.EventFileDetected:
		j.results <- err
	}
	return ack, err
}

// busyOnceJournal answers the first file.detected append with the busy store error.
type busyOnceJournal struct {
	refused bool
}

func (j *busyOnceJournal) EnsureSchema(context.Context) error { return nil }

func (j *busyOnceJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	if inputs[0].ActionType == daemon.EventFileDetected && !j.refused {
		j.refused = true
		return l1.JournalAck{}, &journalstore.StoreError{Kind: journalstore.StoreBusy}
	}
	return l1.JournalAck{Rows: len(inputs)}, nil
}

type tickedDaemon struct {
	requestDir string
	ticks      chan time.Time
	done       chan error
}

// startTickedDaemon runs the daemon with the real directory watcher and a scan for each tick that the test sends.
func startTickedDaemon(ctx context.Context, t *testing.T, journal daemon.Journal) tickedDaemon {
	t.Helper()
	run := tickedDaemon{requestDir: t.TempDir(), ticks: make(chan time.Time), done: make(chan error, 1)}
	root, err := os.OpenRoot(run.requestDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	watcher, err := platform.OpenDirWatcherAt(root, platform.DirWatchOptions{Ticks: run.ticks})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watcher.Close() })
	go func() {
		_, runErr := daemon.Run(ctx, daemon.Startup{
			InstanceID:       startWindowInstance,
			ConfigGeneration: "gen-10",
			ConfigSource:     l1.ConfigSourceExplicitFile,
			Journal:          journal,
			Watcher:          &daemonWatcherAdapter{inner: watcher},
			IsBusy:           func(err error) bool { return journalstore.KindOf(err) == journalstore.StoreBusy },
			Clock:            time.Now,
			NewID:            newUUIDv4,
			PID:              os.Getpid(),
		})
		run.done <- runErr
	}()
	return run
}

// tick starts one scan. It returns only after the scan before it ended.
func (r tickedDaemon) tick(t *testing.T) {
	t.Helper()
	select {
	case r.ticks <- time.Now():
	case err := <-r.done:
		t.Fatalf("daemon ended before the scan: %v", err)
	}
}

// assertBusyDetectionRetried drives one busy scan and then proves that the next scan writes exactly one row.
func assertBusyDetectionRetried(t *testing.T, inner daemon.Journal, hold func() (release func())) {
	t.Helper()
	journal := observeJournal(inner)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	run := startTickedDaemon(ctx, t, journal)
	<-journal.ready
	release := hold()
	if err := os.WriteFile(filepath.Join(run.requestDir, "busy-retry.md"), []byte("retry-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	run.tick(t)
	if err := <-journal.results; journalstore.KindOf(err) != journalstore.StoreBusy {
		t.Fatalf("first append: err=%v, want the busy store error", err)
	}
	release()
	run.tick(t)
	run.tick(t)
	select {
	case err := <-journal.results:
		if err != nil {
			t.Fatalf("retried append: %v", err)
		}
	default:
		t.Fatal("the busy detection was not retried on the next scan")
	}
	run.tick(t)
	if extra := len(journal.results); extra != 0 {
		t.Fatalf("extra file.detected appends after the acknowledged row: %d", extra)
	}
	cancel()
	if err := <-run.done; err != nil {
		t.Fatalf("daemon.Run: %v", err)
	}
}

func TestDaemonRetriesBusyDetectionDeterministic(t *testing.T) {
	t.Parallel()
	assertBusyDetectionRetried(t, &busyOnceJournal{}, func() func() { return func() {} })
}

func TestDaemonRetriesBusyDetection(t *testing.T) {
	t.Parallel()
	journalPath := filepath.Join(t.TempDir(), "journal.db")
	store, err := journalstore.Open(journalPath, journalstore.Options{Create: true, BusyTimeoutMs: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	db, err := sql.Open("sqlite", journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	execute := func(statement string) {
		if _, execErr := conn.ExecContext(t.Context(), statement); execErr != nil {
			t.Fatal(execErr)
		}
	}
	assertBusyDetectionRetried(t, store, func() func() {
		execute("BEGIN EXCLUSIVE")
		return func() { execute("ROLLBACK") }
	})
}

// refusingFileJournal refuses each file.detected append with a non-busy error and records the other rows.
type refusingFileJournal struct {
	mu   sync.Mutex
	rows []l1.JournalInput
}

func (j *refusingFileJournal) EnsureSchema(context.Context) error { return nil }

func (j *refusingFileJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	if inputs[0].ActionType == daemon.EventFileDetected {
		return l1.JournalAck{}, errors.New("write refused")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.rows = append(j.rows, inputs...)
	return l1.JournalAck{Rows: len(inputs)}, nil
}

// oneShotWatcher reports one file, or returns scanErr, as soon as it runs.
type oneShotWatcher struct {
	scanErr error
}

func (w oneShotWatcher) Baseline(context.Context) error { return nil }

func (w oneShotWatcher) Run(ctx context.Context, report func(daemon.WatchChange) error) error {
	if w.scanErr != nil {
		return w.scanErr
	}
	if err := report(daemon.WatchChange{Name: "a.md", Size: 1}); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

func assertStopRowReasons(t *testing.T, rows []l1.JournalInput, want daemon.StopReason) {
	t.Helper()
	found := 0
	for _, row := range rows {
		if row.ActionType != daemon.EventDaemonStopping && row.ActionType != daemon.EventDaemonStopped {
			continue
		}
		found++
		if !strings.Contains(string(row.Payload), `"reason":"`+string(want)+`"`) {
			t.Errorf("%s payload=%s, want reason %s", row.ActionType, row.Payload, want)
		}
	}
	if found != 2 {
		t.Fatalf("stop rows=%d, want daemon.stopping and daemon.stopped", found)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestDaemonRunFailureReasons(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		watcher oneShotWatcher
		want    daemon.StopReason
	}{
		{name: "refused detection append", want: daemon.StopReasonJournalFailed},
		{name: "scan error", watcher: oneShotWatcher{scanErr: errors.New("scan")}, want: daemon.StopReasonWatchFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			journal := &refusingFileJournal{}
			reason, err := daemon.Run(t.Context(), daemon.Startup{
				InstanceID:       startWindowInstance,
				ConfigGeneration: "gen-9",
				ConfigSource:     l1.ConfigSourceExplicitFile,
				Journal:          journal,
				Watcher:          tc.watcher,
				Clock:            time.Now,
				NewID:            newUUIDv4,
				PID:              os.Getpid(),
			})
			if err == nil || reason != tc.want {
				t.Fatalf("daemon.Run: reason=%q err=%v, want %s", reason, err, tc.want)
			}
			assertStopRowReasons(t, journal.rows, tc.want)
		})
	}
}
