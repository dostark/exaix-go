package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const cutoverVerifyEvent = "journal.integrity.verified"

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestStandaloneLogQueriesUseRealJournal(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	t.Run("pinned journal", func(t *testing.T) { testQueryCutoverPinned(t, binary) })
	t.Run("Go journal", func(t *testing.T) { testQueryCutoverGo(t, binary) })
}

func TestLogWaitCursorsAcrossUTCRange(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	got := runWaitBinary(t, binary, path,
		"--event=legacy.clock", "--since=9999-12-31T23:59:59-01:00", "--timeout=1")
	assertWaitResult(t, got, result{
		code: 124, stderr: "Timeout after 1s waiting for journal event: legacy.clock\n",
	})
	got = runWaitBinary(t, binary, path,
		"--event=legacy.clock", "--since=0000-01-01T00:00:00+01:00", "--timeout=1")
	assertWaitResult(t, got, result{stdout: "Journal event present: legacy.clock\n"})
}

func testQueryCutoverPinned(t *testing.T, binary string) {
	t.Helper()
	path := copyJournal(t)
	db := independentJournalReader(t, path)
	var id int64
	if err := db.QueryRowContext(t.Context(),
		"SELECT rowid FROM activity WHERE action_type = 'plan.approved' AND rowid > 4 ORDER BY rowid LIMIT 1",
	).Scan(&id); err != nil || id != 5 {
		t.Fatalf("independent approved rowid = %d: %v", id, err)
	}
	snapshot := captureQueryInterval(t, path, db)
	listed := listFile(t, binary, path, "-o", "json")
	assertListSuccess(t, listed)
	if !strings.Contains(listed.stdout, `"action_type": "plan.approved"`) {
		t.Fatalf("approved action missing: %s", listed.stdout)
	}
	assertWaitResult(t, runWaitBinary(t, binary, path, "--event=plan.approved", "--since-rowid=4", "--timeout=1"),
		result{stdout: "Journal event present: plan.approved\n"})
	assertQueryInterval(t, path, db, snapshot)

	verify := copyJournal(t)
	got := runExactl(t, binary, "log", "verify", "--db", verify)
	assertWaitResult(t, got, result{stdout: "OK: true\nRows checked: 8\nUnverifiable prefix: 2\nFirst broken row: -\n"})
	recordQuerySideFiles(t, verify)

	fixture := copyListFixture(t)
	fixtureDB := independentJournalReader(t, fixture)
	fixtureSnapshot := captureQueryInterval(t, fixture, fixtureDB)
	assertListTable(t, listFile(t, binary, fixture), loadListFixture(t)["list.default"].Go.Cells)
	replayCutoverWait(t, binary, fixture)
	assertQueryInterval(t, fixture, fixtureDB, fixtureSnapshot)
}

func replayCutoverWait(t *testing.T, binary, path string) {
	t.Helper()
	raw := queryFixtureBytes(t, filepath.Join(queryFixturePath, "query_cases.json"))
	var cases []waitFixtureCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		if tc.ID == "wait.both" {
			assertWaitResult(t, runWaitBinary(t, binary, path, tc.Argv[2:]...),
				result{code: tc.Go.Output.Code, stdout: tc.Go.Output.Stdout, stderr: tc.Go.Output.Stderr})
			return
		}
	}
	t.Fatal("frozen wait.both case is missing")
}

func testQueryCutoverGo(t *testing.T, binary string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal.db")
	writer := newStartupJournal(t, path)
	appendStartupRows(t.Context(), t, writer, startupInput("old-verify", cutoverVerifyEvent, 1))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	db := independentJournalReader(t, path)
	var baseline int64
	if err := db.QueryRowContext(t.Context(), "SELECT MAX(rowid) FROM activity").Scan(&baseline); err != nil {
		t.Fatal(err)
	}
	old := lastActivity(t, path)
	args := []string{
		"log", "wait", "--db", path, "--event", cutoverVerifyEvent,
		"--since-rowid", strconv.FormatInt(baseline, 10),
	}
	assertWaitResult(t, runExactl(t, binary, slices.Concat(args, []string{"--timeout=1"})...), result{
		code: 124, stderr: "Timeout after 1s waiting for journal event: " + cutoverVerifyEvent + "\n",
	})
	runCutoverWaitAndVerify(t, binary, path, args)
	actual := assertCutoverReceipt(t, path, db, baseline, old)
	assertCutoverQueryInterval(t, binary, path, db, args, actual)
}

func runCutoverWaitAndVerify(t *testing.T, binary, path string, args []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testWaitRun)
	wait := slices.Concat(args, []string{"--timeout=5", "-o=jsonl"})
	cmd := exec.CommandContext(ctx, controllerBinary(binary), wait...)
	defer func() {
		cancel()
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	got := runExactl(t, binary, "log", "verify", "--db", path)
	assertWaitResult(t, got, result{stdout: "OK: true\nRows checked: 1\nUnverifiable prefix: 0\nFirst broken row: -\n"})
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait child: %v, stdout %q, stderr %q", err, stdout.String(), stderr.String())
	}
	assertWaitResult(t, result{stdout: stdout.String(), stderr: stderr.String()},
		result{stdout: "{\"type\":\"journal.event\",\"action_type\":\"" + cutoverVerifyEvent + "\"}\n"})
}

func assertCutoverReceipt(t *testing.T, path string, db *sql.DB, baseline int64, old outcomeRow) outcomeRow {
	t.Helper()
	var count, maxRow int64
	if err := db.QueryRowContext(t.Context(), "SELECT count(*), MAX(rowid) FROM activity WHERE rowid > ?", baseline).
		Scan(&count, &maxRow); err != nil || count != 1 || maxRow != baseline+1 {
		t.Fatalf("receipt rows=%d, head=%d, baseline=%d: %v", count, maxRow, baseline, err)
	}
	actual := lastActivity(t, path)
	want := outcomeRow{
		Actor: "system", ActionType: cutoverVerifyEvent, Target: new("exactl-journal-verify"),
		Payload: `{"rows_checked":1,"unhashed_prefix":0,"first_broken_id":null,` +
			`"expected_hash":null,"actual_hash":null}`,
		CostUSD: new(0.0), PrevHash: old.RowHash,
	}
	assertOutcomeValues(t, actual, want)
	assertOutcomeShape(t, actual, want)
	return actual
}

func assertCutoverQueryInterval(t *testing.T, binary, path string, db *sql.DB, args []string, receipt outcomeRow) {
	t.Helper()
	snapshot := captureQueryInterval(t, path, db)
	got := listFile(t, binary, path, "--output=json", "--filter="+cutoverVerifyEvent)
	assertListSuccess(t, got)
	var listed []journalstore.ActivityRow
	if err := json.Unmarshal([]byte(got.stdout), &listed); err != nil ||
		len(listed) != 2 || listed[0].ID != receipt.ID || listed[0].Payload != receipt.Payload {
		t.Fatalf("list did not report the independent receipt: %v: %s", err, got.stdout)
	}
	assertWaitResult(t, runExactl(t, binary, slices.Concat(args, []string{"--timeout=1"})...),
		result{stdout: "Journal event present: " + cutoverVerifyEvent + "\n"})
	assertQueryInterval(t, path, db, snapshot)
}

func independentJournalReader(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type queryInterval struct {
	digest [sha256.Size]byte
	rows   [][]any
}

func captureQueryInterval(t *testing.T, path string, db *sql.DB) queryInterval {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT rowid, * FROM activity ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	snapshot := queryInterval{digest: sha256.Sum256(queryFixtureBytes(t, path))}
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err = rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		snapshot.rows = append(snapshot.rows, values)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func assertQueryInterval(t *testing.T, path string, db *sql.DB, want queryInterval) {
	t.Helper()
	if got := captureQueryInterval(t, path, db); !reflect.DeepEqual(got, want) {
		t.Fatal("queries changed the main-file digest or independent rows")
	}
	recordQuerySideFiles(t, path)
}

func recordQuerySideFiles(t *testing.T, path string) {
	t.Helper()
	var present []string
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); err == nil {
			present = append(present, suffix)
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	t.Logf("%s side files after commands: %v", filepath.Base(path), present)
}
