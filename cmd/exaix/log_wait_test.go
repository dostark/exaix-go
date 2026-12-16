package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	testWaitSeconds = "1"
	testWaitRun     = 30 * time.Second
	waitChildReady  = 'R'
	waitChildDone   = 'C'
)

type waitFixtureCase struct {
	ID   string   `json:"id"`
	Argv []string `json:"argv"`
	Go   struct {
		Output struct {
			Stdout string `json:"stdout"`
			Stderr string `json:"stderr"`
			Code   int    `json:"exit_code"`
		} `json:"output"`
	} `json:"go"`
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogWaitMatchesPinnedCases(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	raw := queryFixtureBytes(t, filepath.Join(queryFixturePath, "query_cases.json"))
	var cases []waitFixtureCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		if !strings.HasPrefix(item.ID, "wait.") {
			continue
		}
		t.Run(item.ID, func(t *testing.T) {
			want := item.Go.Output
			got := runWaitBinary(t, binary, path, item.Argv[2:]...)
			assertWaitResult(t, got, result{code: want.Code, stdout: want.Stdout, stderr: want.Stderr})
		})
	}
}

func runWaitBinary(t *testing.T, binary, path string, args ...string) result {
	t.Helper()
	return runExactl(t, binary, append([]string{"log", "wait", "--db", path}, args...)...)
}

func assertWaitResult(t *testing.T, got, want result) {
	t.Helper()
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogWaitSinceNormalizes(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	for _, since := range []string{"2026-01-01T00:30:00Z", "2026-01-01T01:30:00+01:00"} {
		got := runWaitBinary(t, binary, path, "--event=legacy.clock", "--since="+since, "--timeout=1")
		assertWaitResult(t, got, result{stdout: "Journal event present: legacy.clock\n"})
	}
	got := runWaitBinary(t, binary, path, "--event=legacy.clock", "--since=2026-01-01T01:00:00Z", "--timeout=1")
	assertWaitResult(t, got, result{
		code: 124, stderr: "Timeout after 1s waiting for journal event: legacy.clock\n",
	})
	for _, value := range []string{"NULL", "'2026-02-30T00:00:00.000Z'", "'2026-01-01T05:00:00.000+01:00'", "1234"} {
		t.Run(value, func(t *testing.T) {
			mutateJournal(t, path, "UPDATE activity SET timestamp="+value+" WHERE id='q6'")
			got := runWaitBinary(t, binary, path, "--event=legacy.clock", "--since=2025-12-31T00:00:00Z", "--timeout=1")
			assertWaitResult(t, got, result{
				code: 124, stderr: "Timeout after 1s waiting for journal event: legacy.clock\n",
			})
			got = runWaitBinary(t, binary, path, "--event=legacy.clock", "--since-rowid=5", "--timeout=1")
			assertWaitResult(t, got, result{stdout: "Journal event present: legacy.clock\n"})
		})
	}
	checkWaitUsage(t, binary, path)
}

func checkWaitUsage(t *testing.T, binary, path string) {
	t.Helper()
	tests := [][]string{
		{"--event=e", "--since=9999", "--since-rowid=0"},
		{"--event=e", "--since=2026-01-01T00:00:00+24:00"},
		{"--event=e", "--since-rowid=-1"},
		{"--event=e", "--since-rowid=9223372036854775808"},
		{"--event= ", "--since-rowid=0"},
		{"--event=a\x1bb", "--since-rowid=0"},
		{"--event=" + strings.Repeat("x", 257), "--since-rowid=0"},
		{"--event=e", "--since-rowid=0", "--since-rowid=1"},
		{"--event=e", "--since-rowid=0", "--timeout=0"},
		{"--event=e", "--since-rowid=0", "--timeout=3601"},
		{"--event=e", "--since-rowid=0", "-o=json"},
		{"--event=e", "--since-rowid=0", "-o=text", "--output=jsonl"},
	}
	for _, args := range tests {
		got := runWaitBinary(t, binary, path, args...)
		if got.code != wantUsage || got.stdout != "" || !strings.HasPrefix(got.stderr, "usage: exactl log wait") {
			t.Fatalf("%v: got %+v, want usage before opening", args, got)
		}
	}
	got := runWaitBinary(t, binary, path, "--event=e", "--event=e", "--since-rowid=0", "--timeout=1")
	assertWaitResult(t, got, result{code: 124, stderr: "Timeout after 1s waiting for journal event: e\n"})
}

type testWaitReader struct {
	probe func(ctx context.Context, query journalstore.EventQuery) (string, bool, error)
}

func (s testWaitReader) FirstEvent(
	ctx context.Context, query journalstore.EventQuery,
) (action string, found bool, err error) {
	return s.probe(ctx, query)
}

func (testWaitReader) HeadSequence(context.Context) (int64, error) {
	return 0, errors.New("unexpected implicit cursor")
}

func (testWaitReader) Close() error { return nil }

func testWaitOptions(path string) logWaitOptions {
	return logWaitOptions{path: path, timeout: time.Second, query: journalstore.EventQuery{
		Actions: []string{"absent.event"}, SinceRowID: new(int64(0)),
	}}
}

func testWaitResult(signalCtx, ctx context.Context, opts logWaitOptions, hooks waitHooks) result {
	var stdout, stderr bytes.Buffer
	code := executeLogWait(signalCtx, ctx, opts, hooks, &stdout, &stderr)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogWaitDeadlineAndContention(t *testing.T) {
	t.Parallel()
	t.Run("expired before open", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
		defer cancel()
		hooks := waitHooks{open: func(context.Context, string) (waitReader, error) {
			t.Fatal("opened at an expired deadline")
			return nil, errors.New("unexpected open")
		}}
		got := testWaitResult(t.Context(), ctx, testWaitOptions("unused"), hooks)
		if got.code != 124 {
			t.Fatalf("got %+v, want timeout", got)
		}
	})
	t.Run("late success", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		hooks := waitHooks{open: func(context.Context, string) (waitReader, error) {
			return testWaitReader{probe: func(context.Context, journalstore.EventQuery) (string, bool, error) {
				cancel()
				return "late", true, nil
			}}, nil
		}}
		got := testWaitResult(t.Context(), ctx, testWaitOptions("unused"), hooks)
		if got.code != 124 || got.stdout != "" {
			t.Fatalf("got %+v, want timeout without late success", got)
		}
	})
	t.Run("busy retries", func(t *testing.T) {
		calls := 0
		hooks := waitHooks{
			open: func(context.Context, string) (waitReader, error) {
				return testWaitReader{probe: func(context.Context, journalstore.EventQuery) (string, bool, error) {
					calls++
					if calls == 1 {
						return "", false, &journalstore.StoreError{Kind: journalstore.StoreBusy}
					}
					return "ready", true, nil
				}}, nil
			},
			pause: func(context.Context) {},
		}
		got := testWaitResult(t.Context(), t.Context(), testWaitOptions("unused"), hooks)
		assertWaitResult(t, got, result{stdout: "Journal event present: ready\n"})
	})
	t.Run("signal wins", func(t *testing.T) {
		signalCtx, interrupt := context.WithCancel(t.Context())
		ctx, cancel := context.WithDeadline(signalCtx, time.Unix(0, 0))
		defer cancel()
		interrupt()
		assertWaitResult(t, testWaitResult(signalCtx, ctx, testWaitOptions("unused"), waitHooks{}), result{code: 130})
	})
	t.Run("real exclusive lock", testWaitRealLock)
}

func waitLocker(t *testing.T, path string) *sql.Conn {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		_ = conn.Close()
	})
	if _, err = conn.ExecContext(t.Context(), "PRAGMA journal_mode=DELETE"); err != nil {
		t.Fatal(err)
	}
	return conn
}

func beginWaitLock(ctx context.Context, t *testing.T, conn *sql.Conn) {
	t.Helper()
	if _, err := conn.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
}

func testWaitRealLock(t *testing.T) {
	t.Helper()
	t.Run("before open", func(t *testing.T) {
		binary := buildBinary(t)
		path := copyListFixture(t)
		beginWaitLock(t.Context(), t, waitLocker(t, path))
		start := time.Now()
		got := runWaitBinary(t, binary, path, "--event=absent.event", "--since-rowid=0", "--timeout="+testWaitSeconds)
		if got.code != 124 || time.Since(start) >= 2*time.Second {
			t.Fatalf("exclusive open took %v and returned %+v", time.Since(start), got)
		}
	})
	t.Run("after admission", func(t *testing.T) {
		path := copyListFixture(t)
		lock := waitLocker(t, path)
		hooks := defaultWaitHooks()
		open := hooks.open
		hooks.open = func(ctx context.Context, path string) (waitReader, error) {
			reader, err := open(ctx, path)
			if err == nil {
				beginWaitLock(ctx, t, lock)
			}
			return reader, err
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		got := testWaitResult(t.Context(), ctx, testWaitOptions(path), hooks)
		if got.code != 124 || time.Since(start) >= 2*time.Second {
			t.Fatalf("exclusive probe took %v and returned %+v", time.Since(start), got)
		}
	})
}

func waitChildArgs() []string {
	i := slices.Index(os.Args, "--")
	if i == -1 {
		return nil
	}
	return os.Args[i+1:]
}

func waitChild(t *testing.T, test, marker, path string) (*exec.Cmd, context.CancelFunc) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), testWaitRun)
	return exec.CommandContext(ctx, executable, "-test.run=^"+test+"$", "--", marker, path), cancel
}

func readWaitMarker(t *testing.T, in io.Reader, want byte) {
	t.Helper()
	var frame [1]byte
	if _, err := io.ReadFull(in, frame[:]); err != nil || frame[0] != want {
		t.Fatalf("child marker %q, want %q: %v", frame[0], want, err)
	}
}

const testWaitInsert = "INSERT INTO activity(id, trace_id, actor, action_type, payload)" +
	" VALUES (?, 'trace', 'child', ?, '{}')"

func TestLogWaitWriterChild(t *testing.T) {
	args := waitChildArgs()
	if len(args) != 2 || args[0] != "wait-writer" {
		return
	}
	db, err := sql.Open("sqlite", args[1])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(t.Context(), testWaitInsert, "rolled-back", "test.rolled-back"); err != nil {
		t.Fatal(err)
	}
	writeChildMarker(t, waitChildReady)
	readWaitMarker(t, os.Stdin, waitChildDone)
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), testWaitInsert, "committed", "test.committed"); err != nil {
		t.Fatal(err)
	}
	writeChildMarker(t, waitChildDone)
}

func writeChildMarker(t *testing.T, marker byte) {
	t.Helper()
	if _, err := os.Stdout.Write([]byte{marker}); err != nil {
		t.Fatal(err)
	}
}

func TestLogWaitSeesOnlyCommittedEvents(t *testing.T) {
	t.Parallel()
	path := copyListFixture(t)
	writer, cancel := waitChild(t, "TestLogWaitWriterChild", "wait-writer", path)
	defer cancel()
	out, err := writer.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := writer.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Start(); err != nil {
		t.Fatal(err)
	}
	readWaitMarker(t, out, waitChildReady)
	hooks := defaultWaitHooks()
	hooks.pause = func(context.Context) {
		if _, writeErr := in.Write([]byte{waitChildDone}); writeErr != nil {
			t.Fatal(writeErr)
		}
		readWaitMarker(t, out, waitChildDone)
	}
	opts := testWaitOptions(path)
	opts.query.Actions = []string{"test.rolled-back", "test.committed"}
	ctx, stop := context.WithTimeout(t.Context(), testWaitRun)
	defer stop()
	assertWaitResult(t, testWaitResult(t.Context(), ctx, opts, hooks), result{
		stdout: "Journal event present: test.committed\n",
	})
	if err = writer.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestLogWaitSignalChild(t *testing.T) {
	args := waitChildArgs()
	if len(args) != 2 || args[0] != "wait-signal" {
		return
	}
	signals, stop := signal.NotifyContext(t.Context(), logWaitSignals()...)
	ctx, cancel := context.WithTimeout(signals, testWaitRun)
	hooks := defaultWaitHooks()
	hooks.open = func(ctx context.Context, path string) (waitReader, error) {
		return openWaitJournal(ctx, path, journalstore.QueryOptions{BusyTimeoutMs: 1})
	}
	hooks.pause = func(ctx context.Context) {
		writeChildMarker(t, waitChildReady)
		pauseLogWait(ctx)
	}
	code := executeLogWait(signals, ctx, testWaitOptions(args[1]), hooks, os.Stdout, os.Stderr)
	cancel()
	stop()
	os.Exit(code)
}

func assertWaitSignalChild(t *testing.T, configure func(*exec.Cmd), send func(*os.Process) error) {
	t.Helper()
	path := copyListFixture(t)
	lock := waitLocker(t, path)
	beginWaitLock(t.Context(), t, lock)
	cmd, cancel := waitChild(t, "TestLogWaitSignalChild", "wait-signal", path)
	defer cancel()
	if configure != nil {
		configure(cmd)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	readWaitMarker(t, out, waitChildReady)
	if err = send(cmd.Process); err != nil {
		t.Fatal(err)
	}
	stdout, err := io.ReadAll(out)
	if err != nil {
		t.Fatal(err)
	}
	exitErr, ok := errors.AsType[*exec.ExitError](cmd.Wait())
	if !ok || exitErr.ExitCode() != 130 || len(stdout) != 0 || stderr.Len() != 0 {
		t.Fatalf("interrupted child returned %v, stdout %q, stderr %q", exitErr, stdout, stderr.String())
	}
	if _, err = lock.ExecContext(t.Context(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	reader, err := journalstore.OpenQuery(t.Context(), path, journalstore.QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLogWaitRejectsMalformedStoredTimestamp(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	mutateJournal(t, path, "UPDATE activity SET timestamp=? WHERE id='q6'", "2026-01-01 01:00:00\x00junk")
	got := runWaitBinary(t, binary, path, "--event=legacy.clock", "--since=2026-01-01T00:30:00Z", "--timeout=1")
	assertWaitResult(t, got, result{
		code: 124, stderr: "Timeout after 1s waiting for journal event: legacy.clock\n",
	})
	got = runWaitBinary(t, binary, path, "--event=legacy.clock", "--since-rowid=5", "--timeout=1")
	assertWaitResult(t, got, result{stdout: "Journal event present: legacy.clock\n"})
	mutateJournal(t, path, "UPDATE activity SET timestamp='2026-01-01 01:00:00' WHERE id='q6'")
	got = runWaitBinary(t, binary, path, "--event=legacy.clock", "--since=2026-01-01T00:30:00Z", "--timeout=1")
	assertWaitResult(t, got, result{stdout: "Journal event present: legacy.clock\n"})
}
