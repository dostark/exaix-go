package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	startupEarly = "test.before-cursor"
	startupMatch = "test.startup"
)

type baselineReader struct {
	waitReader
	head func(context.Context) (int64, error)
}

func (r baselineReader) HeadSequence(ctx context.Context) (int64, error) { return r.head(ctx) }

func newStartupJournal(t *testing.T, path string) *journalstore.Store {
	t.Helper()
	store, err := journalstore.Open(path, journalstore.Options{Create: true, JournalMode: "WAL"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

func startupInput(id, action string, second int) l1.JournalInput {
	return l1.JournalInput{
		ID: id, TraceID: "startup-trace", Actor: "startup-writer", ActionType: action,
		Timestamp: time.Date(2026, 1, 1, 0, 0, second, 0, time.UTC),
	}
}

func appendStartupRows(ctx context.Context, t *testing.T, store *journalstore.Store, inputs ...l1.JournalInput) {
	t.Helper()
	if _, err := store.AppendInputs(ctx, inputs); err != nil {
		t.Fatal(err)
	}
}

func runStartupWait(t *testing.T, opts logWaitOptions, hooks waitHooks) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testWaitRun)
	defer cancel()
	return testWaitResult(t.Context(), ctx, opts, hooks)
}

func TestLogWaitDefaultBaseline(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.db")
	writer := newStartupJournal(t, path)
	appendStartupRows(t.Context(), t, writer, startupInput("old", startupEarly, 1))
	opts, ok := parseLogWait([]string{"--db", path, "--event", startupEarly, "--event", startupMatch, "--timeout", "8"})
	if !ok {
		t.Fatal("wait rejected the implicit cursor")
	}
	hooks := defaultWaitHooks()
	open := hooks.open
	headCalls := 0
	hooks.open = func(ctx context.Context, path string) (waitReader, error) {
		reader, err := open(ctx, path)
		if err != nil {
			return nil, err
		}
		return baselineReader{reader, func(ctx context.Context) (int64, error) {
			headCalls++
			if headCalls == 1 {
				return 0, &journalstore.StoreError{Kind: journalstore.StoreBusy}
			}
			return reader.HeadSequence(ctx)
		}}, nil
	}
	pauses := 0
	hooks.pause = func(ctx context.Context) {
		pauses++
		switch pauses {
		case 1:
			appendStartupRows(ctx, t, writer, startupInput("also-old", startupEarly, 2))
		case 2:
			appendStartupRows(ctx, t, writer, startupInput("new", startupMatch, 3))
		default:
			t.Fatal("wait did not freeze the successful head")
		}
	}
	assertWaitResult(t, runStartupWait(t, opts, hooks), result{stdout: "Journal event present: " + startupMatch + "\n"})
	if headCalls != 2 || pauses != 2 {
		t.Fatalf("head reads %d, pauses %d", headCalls, pauses)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogWaitStartsBeforeTheJournal(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		state     string
		cursor    *int64
		timestamp string
	}{
		{name: "implicit from missing"},
		{name: "implicit from zero bytes", state: "empty"},
		{name: "implicit from WAL header", state: "wal"},
		{name: "rowid from zero bytes", state: "empty", cursor: new(int64(2))},
		{name: "timestamp from WAL header", state: "wal", timestamp: "2026-01-01T00:00:02.000Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "journal.db")
			prepareStartupFile(t, path, tc.state)
			hooks := defaultWaitHooks()
			hooks.pause = startWaitJournalOnPause(t, path)
			opts := testWaitOptions(path)
			opts.query.Actions = []string{startupMatch}
			opts.query.SinceRowID, opts.query.Since = tc.cursor, tc.timestamp
			if tc.cursor != nil || tc.timestamp != "" {
				opts.query.Actions = append(opts.query.Actions, startupEarly)
			}
			got := runStartupWait(t, opts, hooks)
			assertWaitResult(t, got, result{stdout: "Journal event present: " + startupMatch + "\n"})
		})
	}
}

func startWaitJournalOnPause(t *testing.T, path string) func(context.Context) {
	t.Helper()
	writer, stop := waitChild(t, "TestLogWaitStartupChild", "wait-startup", path)
	t.Cleanup(stop)
	out, err := writer.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	writer.Stderr = &stderr
	return func(context.Context) {
		if writer.Process != nil {
			t.Fatal("startup wait did not see the committed action")
		}
		if err := writer.Start(); err != nil {
			t.Fatal(err)
		}
		readWaitMarker(t, out, waitChildDone)
		if err := writer.Wait(); err != nil {
			t.Fatalf("writer: %v: %s", err, stderr.String())
		}
	}
}

func prepareStartupFile(t *testing.T, path, state string) {
	t.Helper()
	switch state {
	case "empty":
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	case "wal":
		mutateJournal(t, path, "PRAGMA journal_mode=WAL")
	}
}

func TestLogWaitStartupChild(t *testing.T) {
	args := waitChildArgs()
	if len(args) != 2 || args[0] != "wait-startup" {
		return
	}
	writer := newStartupJournal(t, args[1])
	appendStartupRows(t.Context(), t, writer,
		startupInput("irrelevant", "test.irrelevant", 1),
		startupInput("below-or-equal", startupEarly, 2),
		startupInput("above", startupMatch, 3),
	)
	writeChildMarker(t, waitChildDone)
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogWaitRefusesForeignDatabase(t *testing.T) {
	t.Parallel()
	cases := []struct {
		ddl  string
		kind journalstore.StoreErrorKind
	}{
		{"CREATE TABLE foreign_log (col TEXT)", journalstore.StoreNotJournal},
		{"CREATE TABLE activity (id TEXT)", journalstore.StoreSchemaRefused},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "journal.db")
			prepareStartupFile(t, path, "empty")
			opts := testWaitOptions(path)
			opts.query.SinceRowID = nil
			hooks := defaultWaitHooks()
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			mutated := false
			hooks.pause = func(ctx context.Context) {
				if mutated {
					t.Fatal("wait retried a foreign schema")
				}
				mutated = true
				if _, err := db.ExecContext(ctx, tc.ddl); err != nil {
					t.Fatal(err)
				}
			}
			want := result{code: 1, stderr: fmt.Sprintf("journal store error: %s\n", tc.kind)}
			assertWaitResult(t, runStartupWait(t, opts, hooks), want)
		})
	}
}

func TestLogWaitSeesWriteAheadCommits(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.db")
	writer := newStartupJournal(t, path)
	mutateJournal(t, path, "PRAGMA wal_checkpoint(TRUNCATE)")
	opts := testWaitOptions(path)
	opts.query.Actions = []string{startupMatch}
	hooks := defaultWaitHooks()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	appendCalled := false
	hooks.pause = func(ctx context.Context) {
		if appendCalled {
			t.Fatal("the admitted connection missed the WAL commit")
		}
		appendCalled = true
		appendStartupRows(ctx, t, writer, startupInput("wal-event", startupMatch, 1))
		after, readErr := os.ReadFile(path)
		if readErr != nil || !bytes.Equal(before, after) {
			t.Fatalf("the main file changed with the writer still open: %v", readErr)
		}
		wal, statErr := os.Stat(path + "-wal")
		if statErr != nil || wal.Size() == 0 {
			t.Fatalf("expected live WAL frames: %v", statErr)
		}
	}
	got := runStartupWait(t, opts, hooks)
	assertWaitResult(t, got, result{stdout: "Journal event present: " + startupMatch + "\n"})
	if !appendCalled {
		t.Fatal("a match returned before the WAL commit")
	}
}
