package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	queryFixturePath = "../../internal/platform/journalstore/testdata/query"
	listFixtureDB    = "query_journal.db"
)

type listFixtureCase struct {
	ID     string   `json:"id"`
	Argv   []string `json:"argv"`
	Pinned struct {
		Stdout string `json:"stdout"`
	} `json:"pinned"`
	Go struct {
		Cells [][]string `json:"cells"`
	} `json:"go"`
}

func queryFixtureBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func loadListFixture(t *testing.T) map[string]listFixtureCase {
	t.Helper()
	var cases []listFixtureCase
	path := filepath.Join(queryFixturePath, "query_cases.json")
	if err := json.Unmarshal(queryFixtureBytes(t, path), &cases); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]listFixtureCase, len(cases))
	for _, item := range cases {
		byID[item.ID] = item
	}
	return byID
}

func copyListFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), listFixtureDB)
	source := filepath.Join(queryFixturePath, listFixtureDB)
	if err := os.WriteFile(path, queryFixtureBytes(t, source), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func listFile(t *testing.T, binary, path string, options ...string) result {
	t.Helper()
	before := queryFixtureBytes(t, path)
	args := append([]string{"log", "list", "--db", path}, options...)
	got := runExactl(t, binary, args...)
	if !bytes.Equal(before, queryFixtureBytes(t, path)) {
		t.Fatal("listing changed the main database")
	}
	return got
}

func assertListSuccess(t *testing.T, got result) {
	t.Helper()
	if got.code != 0 || got.stderr != "" || !strings.HasSuffix(got.stdout, "\n") {
		t.Fatalf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func assertListTable(t *testing.T, got result, cells [][]string) {
	t.Helper()
	assertListSuccess(t, got)
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	header := strings.Fields(lines[0])
	if len(lines) != len(cells)+1 || strings.Join(header, " ") != "Timestamp Action Agent Trace Target Cost" {
		t.Fatalf("unexpected table header or row count: %q", got.stdout)
	}
	for i, row := range cells {
		want := strings.Fields(strings.Join(row, " "))
		if actual := strings.Fields(lines[i+1]); !reflect.DeepEqual(actual, want) {
			t.Fatalf("row %d: got %q, want %q", i, actual, want)
		}
	}
}

func assertListJSON(t *testing.T, got result, pinned string, byteExact bool) {
	t.Helper()
	assertListSuccess(t, got)
	if byteExact {
		if got.stdout != pinned {
			t.Fatalf("stdout %q, want %q", got.stdout, pinned)
		}
		return
	}
	actual := normalizedListJSON(t, got.stdout)
	if !reflect.DeepEqual(actual, normalizedListJSON(t, pinned)) {
		t.Fatalf("stdout %q, want the values in %q", got.stdout, pinned)
	}
	assertListJSONFieldOrder(t, got.stdout)
}

func normalizedListJSON(t *testing.T, text string) []map[string]json.RawMessage {
	t.Helper()
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		t.Fatal(err)
	}
	// The encoder may escape line separators differently. Compare the decoded payload.
	for _, row := range rows {
		var payload string
		if err := json.Unmarshal(row["payload"], &payload); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		row["payload"] = encoded
	}
	return rows
}

func assertListJSONFieldOrder(t *testing.T, text string) {
	t.Helper()
	var fields []string
	for line := range strings.SplitSeq(text, "\n") {
		if key, _, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			fields = append(fields, strings.Trim(key, `"`))
		}
	}
	want := []string{
		"id", "trace_id", "actor", "actor_type", "agent_role", "runner_kind", "action_type",
		"target", "payload", "prompt_tokens", "completion_tokens", "cost_usd", "timestamp",
	}
	if !slices.Equal(fields, want) {
		t.Fatalf("field order %q, want %q", fields, want)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogListReadsPinnedJournal(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	fixtures := loadListFixture(t)
	t.Run("default table", func(t *testing.T) {
		assertListTable(t, listFile(t, binary, copyListFixture(t)), fixtures["list.default"].Go.Cells)
	})
	for _, item := range []struct {
		name      string
		id        string
		byteExact bool
	}{
		{"list.ascii-json", "q1", true},
		{"list.none-json", "none", true},
		{"list.unicode-json", "q4", false},
	} {
		t.Run(item.name, func(t *testing.T) {
			path := copyListFixture(t)
			mutateJournal(t, path, "DELETE FROM activity WHERE id <> ?", item.id)
			got := listFile(t, binary, path, "--output=json")
			assertListJSON(t, got, fixtures[item.name].Pinned.Stdout, item.byteExact)
			if item.id == "none" {
				assertListTable(t, listFile(t, binary, path), nil)
			}
		})
	}
	t.Run("older fixture", func(t *testing.T) {
		got := listFile(t, binary, copyJournal(t), "-o", listJSON)
		assertListSuccess(t, got)
		if !strings.Contains(got.stdout, `"action_type": "request.created"`) {
			t.Fatalf("legacy journal did not list its request event: %q", got.stdout)
		}
	})
	t.Run("default limit", func(t *testing.T) {
		path := copyListFixture(t)
		mutateJournal(t, path, `WITH RECURSIVE seq(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM seq WHERE x<51)
			INSERT INTO activity(id, trace_id, actor, action_type, payload, timestamp)
			SELECT 'extra-' || x, 'trace', 'actor', 'extra.event', '{}', '2027-01-01T00:00:00.000Z' FROM seq`)
		got := listFile(t, binary, path, "-o", listJSON)
		assertListSuccess(t, got)
		var rows []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(got.stdout), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 50 || rows[0].ID != "extra-51" || rows[49].ID != "extra-2" {
			t.Fatalf("default list boundary or order differs: %+v", rows)
		}
	})
}

func assertListRefusal(t *testing.T, got result, kind journalstore.StoreErrorKind) {
	t.Helper()
	want := "journal store error: " + string(kind) + "\n"
	if got.code != wantInvalid || got.stdout != "" || got.stderr != want {
		t.Fatalf("got %+v, want exit 1, empty stdout and %q", got, want)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogListRefusesUnsafeFiles(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	runList := func(t *testing.T, path string) result {
		t.Helper()
		return runExactl(t, binary, "log", "list", "--db="+path)
	}
	t.Run("paths", func(t *testing.T) {
		dir := t.TempDir()
		path := copyListFixture(t)
		assertListRefusal(t, runList(t, filepath.Join(dir, "absent.db")), journalstore.StoreNotFound)
		assertListRefusal(t, runList(t, dir), journalstore.StoreNotRegular)
		link := filepath.Join(dir, "link.db")
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		assertListRefusal(t, runList(t, link), journalstore.StoreSymlink)
		if err := os.Symlink(filepath.Dir(path), filepath.Join(dir, "ancestor")); err != nil {
			t.Fatal(err)
		}
		assertListSuccess(t, runList(t, filepath.Join(dir, "ancestor", listFixtureDB)))
	})
	for name, item := range map[string]refusedFile{
		"empty":      {kind: journalstore.StoreNotJournal},
		"non-sqlite": {content: strings.Repeat("plain data\n", 100), kind: journalstore.StoreNotJournal},
		"view":       {statements: []string{"CREATE VIEW activity AS SELECT 1"}, kind: journalstore.StoreNotJournal},
		"divergent":  {statements: []string{"CREATE TABLE activity (id TEXT)"}, kind: journalstore.StoreSchemaRefused},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), listFixtureDB)
			if err := os.WriteFile(path, []byte(item.content), 0o600); err != nil {
				t.Fatal(err)
			}
			writeDatabase(t, path, item.statements...)
			assertListRefusal(t, listFile(t, binary, path), item.kind)
		})
	}
	for name, statement := range map[string]string{
		"unique index": "CREATE UNIQUE INDEX extra_index ON activity(id, timestamp)",
		"trigger":      "CREATE TRIGGER extra_trigger BEFORE INSERT ON activity BEGIN SELECT 1; END",
	} {
		t.Run(name, func(t *testing.T) {
			path := copyListFixture(t)
			mutateJournal(t, path, statement)
			assertListRefusal(t, listFile(t, binary, path), journalstore.StoreSchemaRefused)
		})
	}
	t.Run("read-only WAL directory", func(t *testing.T) { testListReadOnlyDirectory(t, binary) })
	t.Run("usage before open", func(t *testing.T) { testListUsage(t, binary) })
}

func testListReadOnlyDirectory(t *testing.T, binary string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires an unprivileged user on a host that enforces directory permissions")
	}
	path := copyListFixture(t)
	dir := filepath.Dir(path)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	testFile, err := os.CreateTemp(dir, "permission-probe")
	if !errors.Is(err, os.ErrPermission) {
		if testFile != nil {
			_ = testFile.Close()
		}
		t.Fatalf("fixture directory did not deny writes: %v", err)
	}
	assertListRefusal(t, listFile(t, binary, path), journalstore.StoreOpenFailed)
}

func testListUsage(t *testing.T, binary string) {
	t.Helper()
	for _, args := range [][]string{
		{},
		{"--db"},
		{"--db="},
		{"--db", "--output=json"},
		{"--db", "missing", "-o", "xml"},
		{"--db", "missing", "-o", "json", "--output=table"},
		{"--db", "missing", "--db=again"},
	} {
		got := runExactl(t, binary, append([]string{"log", "list"}, args...)...)
		if got.code != wantUsage || got.stdout != "" || !strings.Contains(got.stderr, "usage: exactl log list") {
			t.Fatalf("%v: got %+v, want a list usage error", args, got)
		}
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogListStoredRowDomains(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	t.Run("nullable values", func(t *testing.T) {
		path := copyListFixture(t)
		mutateJournal(t, path, "UPDATE activity SET prompt_tokens=NULL, completion_tokens=NULL WHERE id='q6'")
		got := listFile(t, binary, path, "-o", listJSON)
		assertListSuccess(t, got)
		checkNullableListRows(t, got.stdout)
	})
	for name, assignment := range map[string]string{
		"null id": "id=NULL", "null timestamp": "timestamp=NULL", "integer timestamp": "timestamp=42",
		"negative token": "prompt_tokens=-1", "fractional token": "completion_tokens=1.5",
		"unsafe token": "completion_tokens=9007199254740992", "negative cost": "cost_usd=-1",
		"infinite cost": "cost_usd=1e999", "blob payload": "payload=x'7B7D'", "blob role": "agent_role=x'61'",
	} {
		t.Run(name, func(t *testing.T) {
			path := copyListFixture(t)
			mutateJournal(t, path, "UPDATE activity SET "+assignment+" WHERE id='q6'")
			assertListRefusal(t, listFile(t, binary, path, "-o", listJSON), journalstore.StoreNotJournal)
		})
	}
	for name, assignment := range map[string]string{
		"blob payload": "payload=x'7B7D'", "blob id": "id=x'61'", "blob actor type": "actor_type=x'61'",
		"blob runner kind": "runner_kind=x'61'", "text prompt tokens": "prompt_tokens='abc'",
		"negative completion": "completion_tokens=-1",
	} {
		t.Run("table "+name, func(t *testing.T) {
			path := copyListFixture(t)
			mutateJournal(t, path, "UPDATE activity SET "+assignment+" WHERE id='q6'")
			assertListRefusal(t, listFile(t, binary, path), journalstore.StoreNotJournal)
		})
	}
}

func TestLogListOrdersStoredTimestamps(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	mutateJournal(t, path,
		"UPDATE activity SET timestamp=x'323032362D30312D30312030313A30303A3030' WHERE id='q5'")
	assertListRefusal(t, listFile(t, binary, path, "-n", "1"), journalstore.StoreNotJournal)
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogQueryOptionSpellings(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	mutateJournal(t, path, "UPDATE activity SET target='-archive' WHERE id='q1'")
	mutateJournal(t, path, "UPDATE activity SET action_type='-local' WHERE id='q6'")
	list := func(t *testing.T, args ...string) result {
		t.Helper()
		return runExactl(t, binary, append([]string{"log", "list", "--db", path}, args...)...)
	}
	assertUsage := func(t *testing.T, got result) {
		t.Helper()
		if got.code != wantUsage || got.stdout != "" || !strings.Contains(got.stderr, "usage:") {
			t.Fatalf("got %+v, want a usage error", got)
		}
	}

	t.Run("separate target value", func(t *testing.T) {
		got := list(t, "--target", "-archive", "-o", listJSON)
		assertListSuccess(t, got)
		if !strings.Contains(got.stdout, `"id": "q1"`) {
			t.Fatalf("separate target did not select q1: %q", got.stdout)
		}
	})
	t.Run("attached target value", func(t *testing.T) {
		got := list(t, "--target=-archive", "-o", listJSON)
		assertListSuccess(t, got)
		if !strings.Contains(got.stdout, `"id": "q1"`) {
			t.Fatalf("attached target did not select q1: %q", got.stdout)
		}
	})
	t.Run("recognized option as a target value", func(t *testing.T) {
		assertUsage(t, list(t, "--target", "-o", listJSON))
	})
	t.Run("unrecognized hyphen target", func(t *testing.T) {
		assertListJSON(t, list(t, "--target", "--weird", "-o", listJSON), "[]\n", true)
	})
	t.Run("separate event value", func(t *testing.T) {
		got := runWaitBinary(t, binary, path, "--event", "-local", "--since-rowid=5", "--timeout=1")
		assertWaitResult(t, got, result{stdout: "Journal event present: -local\n"})
	})
	t.Run("attached event value", func(t *testing.T) {
		got := runWaitBinary(t, binary, path, "--event=-local", "--since-rowid=5", "--timeout=1")
		assertWaitResult(t, got, result{stdout: "Journal event present: -local\n"})
	})
	t.Run("recognized option as an event value", func(t *testing.T) {
		assertUsage(t, runWaitBinary(t, binary, path, "--event", "-o", "jsonl", "--since-rowid=5", "--timeout=1"))
	})
	t.Run("repeated event with a recognized option", func(t *testing.T) {
		assertUsage(t, runWaitBinary(t, binary, path, "--event", "--event=-local", "--since-rowid=5", "--timeout=1"))
	})
	t.Run("hyphen path separate", func(t *testing.T) {
		assertListRefusal(t, runExactl(t, binary, "log", "list", "--db", "-archive"),
			journalstore.StoreNotFound)
	})
	t.Run("hyphen path attached", func(t *testing.T) {
		assertListRefusal(t, runExactl(t, binary, "log", "list", "--db=-archive"),
			journalstore.StoreNotFound)
	})
	t.Run("negative limit", func(t *testing.T) {
		assertUsage(t, list(t, "--limit", "-2"))
	})
}

func checkNullableListRows(t *testing.T, text string) {
	t.Helper()
	var rows []journalstore.ActivityRow
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]journalstore.ActivityRow, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	legacy, ok := byID["q6"]
	if !ok || legacy.Timestamp != "2026-01-01 01:00:00" || legacy.PromptTokens != 0 || legacy.CompletionTokens != 0 {
		t.Fatalf("legacy timestamp or tokens changed: %+v", legacy)
	}
	emptyRole := byID["q2"].AgentRole
	if emptyRole == nil || *emptyRole != "" {
		t.Fatal("the empty agent role changed")
	}
	nulls, ok := byID["q3"]
	if !ok || nulls.Target != nil || nulls.CostUSD != nil {
		t.Fatalf("nullable fields changed: %+v", nulls)
	}
}

func TestLogListCostRounding(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	got := listFile(t, binary, copyListFixture(t))
	assertListSuccess(t, got)
	if !strings.Contains(got.stdout, "$0.007813") || strings.Contains(got.stdout, "$0.007812") {
		t.Fatalf("the binary did not round the tie away from zero: %q", got.stdout)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogListFiltersMatchPinnedCases(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	for id, item := range loadListFixture(t) {
		if !strings.HasPrefix(id, "list.") || len(item.Argv) <= 2 {
			continue
		}
		t.Run(id, func(t *testing.T) {
			got := listFile(t, binary, path, item.Argv[2:]...)
			if item.Go.Cells != nil {
				assertListTable(t, got, item.Go.Cells)
			} else {
				assertListJSON(t, got, item.Pinned.Stdout, id != "list.unicode-json")
			}
		})
	}
	t.Run("maximum limit", func(t *testing.T) {
		mutateJournal(t, path, `WITH RECURSIVE seq(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM seq WHERE x<1001)
			INSERT INTO activity(id, trace_id, actor, action_type, payload, timestamp)
			SELECT 'extra-' || x, 'trace', 'actor', 'extra.event', '{}', '2027-01-01T00:00:00.000Z' FROM seq`)
		got := listFile(t, binary, path, "-n=1000", "-o=json", "--filter=extra.event")
		assertListSuccess(t, got)
		var rows []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(got.stdout), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1000 || rows[0].ID != "extra-1001" || rows[999].ID != "extra-2" {
			t.Fatalf("maximum limit or ordering differs in %d rows", len(rows))
		}
	})
}

func TestLogListRefusesOptionsBeforeOpen(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	missing := filepath.Join(t.TempDir(), "missing.db")
	for _, args := range [][]string{
		{"--filter=bad=x"},
		{"--filter==x"},
		{"--filter=actor="},
		{"--filter="},
		{"--filter=action_type=req%"},
		{"--filter=req%"},
		{"--actor="},
		{"--target="},
		{"--limit=0"},
		{"--limit=-2"},
		{"--limit=1001"},
		{"--limit=1.5"},
		{"--limit=no"},
		{"-n=1", "--limit=2"},
		{"--actor=a", "--actor=b"},
		{"--target=a", "--target=b"},
		{"--output=xml"},
	} {
		got := runExactl(t, binary, append([]string{"log", "list", "--db", missing}, args...)...)
		if got.code != wantUsage || got.stdout != "" || strings.Contains(got.stderr, storeErrorPrefix) {
			t.Fatalf("%v: got %+v, want usage before opening", args, got)
		}
	}
}

func TestLogListBindsHostileValues(t *testing.T) {
	t.Parallel()
	got := listFile(t, buildBinary(t), copyListFixture(t), "--actor", "alpha' OR '1'='1", "-o", listJSON)
	assertListJSON(t, got, "[]\n", true)
}

func TestLogListCleansTerminalControls(t *testing.T) {
	t.Parallel()
	got := listFile(t, buildBinary(t), copyListFixture(t), "--filter", "request.completed")
	assertListTable(t, got, loadListFixture(t)["list.and"].Go.Cells)
	got = listFile(t, buildBinary(t), copyListFixture(t), "--limit", "2")
	assertListTable(t, got, loadListFixture(t)["list.limit-2"].Go.Cells)
	if strings.ContainsRune(got.stdout, '\x1b') {
		t.Fatalf("table retained an escape sequence: %q", got.stdout)
	}
}

func writeJournalAction(t *testing.T, path, action string) {
	t.Helper()
	data := queryFixtureBytes(t, filepath.Join(queryFixturePath, listFixtureDB))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	mutateJournal(t, path, "UPDATE activity SET action_type=? WHERE id='q6'", action)
}

func runLogListAt(t *testing.T, binary, path string, args ...string) result {
	t.Helper()
	return runExactl(t, binary, append([]string{"log", "list", "--db", path}, args...)...)
}

// TestLogQueryUsesTheAdmittedJournal covers the path the kernel resolves and the
// path filepath.Abs cleans. A final link reached through a symlinked ancestor
// must not bypass the final-component refusal.
//
//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogQueryUsesTheAdmittedJournal(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	base := filepath.Join(root, "base")
	deep := filepath.Join(base, "deep")
	if err := os.MkdirAll(filepath.Join(deep, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	lexical := filepath.Join(base, "journal.db")
	resolved := filepath.Join(deep, "journal.db")
	writeJournalAction(t, lexical, "lexical.event")
	writeJournalAction(t, resolved, "deep.event")
	if err := os.Symlink("deep/nested", filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	separator := string(os.PathSeparator)
	crossed := base + separator + "link" + separator + ".." + separator + "journal.db"

	t.Run("list reads the lexical journal", func(t *testing.T) {
		got := runLogListAt(t, binary, crossed, "--filter=lexical.event", "-o", listJSON)
		assertListSuccess(t, got)
		if !strings.Contains(got.stdout, `"action_type": "lexical.event"`) {
			t.Fatalf("list did not read the lexical journal: %q", got.stdout)
		}
		got = runLogListAt(t, binary, crossed, "--filter=deep.event", "-o", listJSON)
		assertListJSON(t, got, "[]\n", true)
	})
	t.Run("permits a stable ancestor link", func(t *testing.T) {
		alias := filepath.Join(root, "alias")
		if err := os.Symlink(deep, alias); err != nil {
			t.Fatal(err)
		}
		got := runLogListAt(t, binary, filepath.Join(alias, "journal.db"), "--filter=deep.event", "-o", listJSON)
		assertListSuccess(t, got)
		if !strings.Contains(got.stdout, `"action_type": "deep.event"`) {
			t.Fatalf("list did not read the linked journal: %q", got.stdout)
		}
	})
	t.Run("refuses a final component link", func(t *testing.T) {
		finalLink := filepath.Join(root, "final-link.db")
		if err := os.Symlink(resolved, finalLink); err != nil {
			t.Fatal(err)
		}
		assertListRefusal(t, runLogListAt(t, binary, finalLink, "-o", listJSON), journalstore.StoreSymlink)
	})

	if err := os.Remove(lexical); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(resolved, lexical); err != nil {
		t.Fatal(err)
	}
	t.Run("refuses a final link reached through a symlinked ancestor", func(t *testing.T) {
		assertListRefusal(
			t,
			runLogListAt(t, binary, crossed, "--filter=deep.event", "-o", listJSON),
			journalstore.StoreSymlink,
		)
	})
	t.Run("wait refuses the same link", func(t *testing.T) {
		got := runExactl(t, binary, "log", "wait", "--db", crossed,
			"--event=deep.event", "--since-rowid=0", "--timeout=1")
		assertWaitResult(t, got, result{code: wantInvalid, stderr: "journal store error: symlink\n"})
	})
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogListBoundsResultBytes(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	largePayload := `{"note":"` + strings.Repeat("x", journalstore.MaxListBytes) + `"}`
	mutateJournal(t, path, "UPDATE activity SET payload=? WHERE id='q1'", largePayload)
	refusal := func(t *testing.T, options ...string) {
		t.Helper()
		got := listFile(t, binary, path, append([]string{"--filter=action_type=request.created"}, options...)...)
		assertListRefusal(t, got, journalstore.StoreResultTooLarge)
	}
	t.Run("json refuses an oversized payload", func(t *testing.T) {
		refusal(t, "-o", listJSON)
	})
	t.Run("json refuses a multibyte payload above the byte budget", func(t *testing.T) {
		multibyte := `{"note":"` + strings.Repeat("é", journalstore.MaxListBytes/2) + `"}`
		mutateJournal(t, path, "UPDATE activity SET payload=?, target='a' WHERE id='q1'", multibyte)
		refusal(t, "-o", listJSON)
	})
	t.Run("json refuses a NUL-prefixed payload above the byte budget", func(t *testing.T) {
		nul := `{"note":"` + "\x00" + strings.Repeat("x", journalstore.MaxListBytes) + `"}`
		mutateJournal(t, path, "UPDATE activity SET payload=?, target='a' WHERE id='q1'", nul)
		refusal(t, "-o", listJSON)
	})
	t.Run("table keeps the payload out of the result", func(t *testing.T) {
		got := listFile(t, binary, path, "--filter=action_type=request.created")
		assertListSuccess(t, got)
		if !strings.Contains(got.stdout, "request.created") {
			t.Fatalf("table did not list the row: %q", got.stdout)
		}
	})
	largeTarget := strings.Repeat("t", journalstore.MaxListBytes+1)
	mutateJournal(t, path, "UPDATE activity SET payload='{}', target=? WHERE id='q1'", largeTarget)
	t.Run("table refuses oversized displayed text", func(t *testing.T) {
		refusal(t)
	})
	t.Run("json refuses oversized displayed text", func(t *testing.T) {
		refusal(t, "-o", listJSON)
	})
	smallPayload := `{"note":"` + strings.Repeat("x", journalstore.MaxListBytes/2) + `"}`
	mutateJournal(t, path, "UPDATE activity SET payload=?, target='a' WHERE id='q1'", smallPayload)
	t.Run("json accepts a payload within the budget", func(t *testing.T) {
		got := listFile(t, binary, path, "--filter=action_type=request.created", "-o", listJSON)
		assertListSuccess(t, got)
		var rows []journalstore.ActivityRow
		if err := json.Unmarshal([]byte(got.stdout), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].Payload != smallPayload {
			t.Fatalf("JSON did not emit the full payload: %d rows", len(rows))
		}
	})
}

func TestLogQueryReplacesBidiControls(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyListFixture(t)
	const target = "a\u202eb\u2066c"
	const payload = `{"tool":"read_file","resultSummary":"hidden\u202epayload","phase":"planning"}`
	mutateJournal(t, path,
		"UPDATE activity SET action_type='dynamic_tool_call', target=?, payload=? WHERE id='q1'",
		target, payload)
	table := listFile(t, binary, path, "--filter=action_type=dynamic_tool_call")
	assertListSuccess(t, table)
	if !strings.Contains(table.stdout, "a b c") ||
		strings.ContainsAny(table.stdout, "\u202e\u2066") {
		t.Fatalf("table did not replace format controls: %q", table.stdout)
	}
	if strings.Contains(table.stdout, "hidden") || strings.Contains(table.stdout, "resultSummary") {
		t.Fatalf("table included payload content: %q", table.stdout)
	}
	encoded := listFile(t, binary, path, "--filter=action_type=dynamic_tool_call", "-o", listJSON)
	assertListSuccess(t, encoded)
	var rows []journalstore.ActivityRow
	if err := json.Unmarshal([]byte(encoded.stdout), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Target == nil || *rows[0].Target != target ||
		rows[0].ActionType != "dynamic_tool_call" || rows[0].Payload != payload {
		t.Fatalf("JSON rows = %+v, want original target %q and payload %q", rows, target, payload)
	}
}
