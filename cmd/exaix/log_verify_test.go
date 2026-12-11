package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogVerifyAcceptsRelativePath(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	for _, relative := range []string{"j.db", "./j.db", "sub/j.db", ".exa/journal.db"} {
		t.Run(relative, func(t *testing.T) {
			dir := t.TempDir()
			data, err := os.ReadFile(filepath.Join(journalFixtureDir, journalFixtureDB))
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, filepath.FromSlash(relative))
			if err = os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(target, data, 0o600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			command := exec.CommandContext(t.Context(), controllerBinary(binary), "log", "verify", "--db", relative)
			command.Dir = dir
			command.Stdout = &stdout
			command.Stderr = &stderr
			if err = command.Run(); err != nil || !strings.Contains(stdout.String(), "OK: true") {
				t.Fatalf("%s: %v, stdout %q, stderr %q", relative, err, stdout.String(), stderr.String())
			}
		})
	}
}

// writeDatabase creates one SQLite file with the statements and closes it.
func writeDatabase(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range statements {
		if _, err = db.ExecContext(context.Background(), statement); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
}

// refusedFile is one file that the command refuses with a store error.
type refusedFile struct {
	content    string
	statements []string
	kind       journalstore.StoreErrorKind
}

func assertRefusedUnchanged(t *testing.T, binary string, test refusedFile) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "refused.db")
	if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(test.statements) > 0 {
		writeDatabase(t, path, test.statements...)
	}
	before := treeDigest(t, dir)
	got := runExactl(t, binary, "log", "verify", "--db", path)
	if got.code != wantInvalid || !strings.Contains(got.stderr, storeErrorPrefix+string(test.kind)) {
		t.Fatalf("code %d, stderr %q, want %s", got.code, got.stderr, test.kind)
	}
	if after := treeDigest(t, dir); !sameTree(before, after) {
		t.Fatalf("a refused file changed: %v to %v", before, after)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogVerifyLeavesRefusedFileUnchanged(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	cases := map[string]refusedFile{
		"empty file":     {kind: journalstore.StoreNotJournal},
		"foreign tables": {statements: []string{"CREATE TABLE other (x)"}, kind: journalstore.StoreNotJournal},
		"foreign wal file": {
			statements: []string{"PRAGMA journal_mode=WAL", "CREATE TABLE other (x)"},
			kind:       journalstore.StoreNotJournal,
		},
		"view": {
			statements: []string{"CREATE TABLE base (id TEXT)", "CREATE VIEW activity AS SELECT * FROM base"},
			kind:       journalstore.StoreNotJournal,
		},
		"divergent table": {
			statements: []string{"CREATE TABLE activity (id TEXT PRIMARY KEY, payload TEXT)"},
			kind:       journalstore.StoreSchemaRefused,
		},
		"not a database": {
			content: strings.Repeat("this is not a database\n", 100),
			kind:    journalstore.StoreNotJournal,
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) { assertRefusedUnchanged(t, binary, test) })
	}
}

// An intact chain whose outcome cannot be appended prints no report and one error line.
func TestLogVerifyStderrHoldsOneLine(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyJournal(t)
	holder, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Close() })
	conn, err := holder.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err = conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	got := runExactl(t, binary, "log", "verify", "--db", path)
	want := storeErrorPrefix + string(journalstore.StoreBusy) + "\n"
	if got.code != wantInvalid || got.stderr != want || got.stdout != "" {
		t.Fatalf("code %d, stdout %q, stderr %q, want only %q", got.code, got.stdout, got.stderr, want)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogVerifyEscapesRowID(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	cases := map[string]string{
		"escape and newline": "'a' || char(27) || '[2J' || char(10) || 'OK: true'",
		"invalid utf-8":      "CAST(x'41ff42' AS TEXT)",
		"line separator":     "'a' || char(8232) || 'b'",
	}
	for name, expression := range cases {
		t.Run(name, func(t *testing.T) {
			path := copyJournal(t)
			mutateJournal(t, path, "UPDATE activity SET id = "+expression+" WHERE id = ?", journalID(t, path, 2))
			got := runExactl(t, binary, "log", "verify", "--db", path)
			if got.code != exitInvalid {
				t.Fatalf("code %d, stderr %q", got.code, got.stderr)
			}
			assertPlainLines(t, got.stdout, 4)
			assertPlainLines(t, got.stderr, 1)
		})
	}
}

// assertPlainLines requires the line count and no byte that can drive a terminal or break a line.
func assertPlainLines(t *testing.T, text string, lines int) {
	t.Helper()
	if strings.Count(text, "\n") != lines || !utf8.ValidString(text) {
		t.Fatalf("output %q, want %d valid lines", text, lines)
	}
	for _, char := range text {
		if char != '\n' && !strconv.IsPrint(char) {
			t.Fatalf("output %q holds %U", text, char)
		}
	}
}

func TestLogVerifyRefusedWalFileKeepsItsBytes(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	source := filepath.Join(t.TempDir(), "source.db")
	writer, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	for _, statement := range []string{"PRAGMA journal_mode=WAL", "CREATE TABLE other (x)"} {
		if _, err = writer.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	// Copy the file and its write-ahead log while the writer holds them, without the shared-memory file.
	path := filepath.Join(t.TempDir(), "refused.db")
	copies := map[string][]byte{}
	for _, suffix := range []string{"", "-wal"} {
		data, readErr := os.ReadFile(source + suffix)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err = os.WriteFile(path+suffix, data, 0o600); err != nil {
			t.Fatal(err)
		}
		copies[suffix] = data
	}
	got := runExactl(t, binary, "log", "verify", "--db", path)
	if got.code != wantInvalid || !strings.Contains(got.stderr, storeErrorPrefix+string(journalstore.StoreNotJournal)) {
		t.Fatalf("code %d, stderr %q", got.code, got.stderr)
	}
	for suffix, want := range copies {
		data, readErr := os.ReadFile(path + suffix)
		if readErr != nil || !bytes.Equal(data, want) {
			t.Fatalf("%q changed: %v", suffix, readErr)
		}
	}
}

const lastRow = " WHERE rowid = (SELECT max(rowid) FROM activity)"

// assertPinnedResult compares the verification of a damaged journal with the payload that the pinned
// command recorded for the same damage.
func assertPinnedResult(t *testing.T, path, caseName string) {
	t.Helper()
	store, err := journalstore.Open(path, journalstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	input, err := verifyOutcomeInput(l1.VerifyJournalChain(rows), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := loadOutcomeFixture(t)[caseName].Payload; string(input.Payload) != want {
		t.Fatalf("payload %s, want %s", input.Payload, want)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogVerifyReportsDamagedHead(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	cases := map[string]string{
		"not hex":    "UPDATE activity SET row_hash = 'NOTHEX'" + lastRow,
		"upper case": "UPDATE activity SET row_hash = upper(row_hash)" + lastRow,
	}
	for name, statement := range cases {
		t.Run(name, func(t *testing.T) {
			path := copyJournal(t)
			brokenID := journalID(t, path, 7)
			mutateJournal(t, path, statement)
			before := lastActivity(t, path)
			got := runExactl(t, binary, "log", "verify", "--db", path)
			wantOut := "OK: false\nRows checked: 7\nUnverifiable prefix: 2\nFirst broken row: " + brokenID + "\n"
			wantErr := storeErrorPrefix + string(journalstore.StoreWriteFailed) + "\n" +
				integrityFailedPrefix + brokenID + "\n"
			if got.code != exitInvalid || got.stdout != wantOut || got.stderr != wantErr {
				t.Fatalf("code %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
			}
			if after := lastActivity(t, path); after.ID != before.ID {
				t.Fatalf("a row was appended to a damaged chain: %+v", after)
			}
			if name == "not hex" {
				assertPinnedResult(t, path, "damaged_head")
			}
		})
	}
}

func TestLogVerifyReportsNullRowID(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyJournal(t)
	mutateJournal(t, path, "UPDATE activity SET id = NULL, payload = '{}' WHERE id = ?", journalID(t, path, 2))
	got := runExactl(t, binary, "log", "verify", "--db", path)
	wantOut := "OK: false\nRows checked: 2\nUnverifiable prefix: 2\nFirst broken row: -\n"
	if got.code != exitInvalid || got.stdout != wantOut || got.stderr != integrityFailedPrefix+"null\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	if payload := lastActivity(t, path).Payload; !strings.Contains(payload, `"first_broken_id":null`) {
		t.Fatalf("payload %s", payload)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestValidTextReplacesAsThePinnedDecoderDoes(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ in, want string }{
		"valid":              {in: "a\u00e9b", want: "a\u00e9b"},
		"two bad bytes":      {in: "A\xff\xffB", want: "A\ufffd\ufffdB"},
		"truncated sequence": {in: "A\xe2\x80B", want: "A\ufffdB"},
		"truncated at end":   {in: "A\xf0\x9f\x98", want: "A\ufffd"},
		"surrogate":          {in: "\xed\xa0\x80", want: "\ufffd\ufffd\ufffd"},
		"stray continuation": {in: "\x80\x80", want: "\ufffd\ufffd"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := validText(&test.in); got == nil || *got != test.want {
				t.Fatalf("got %q, want %q", *got, test.want)
			}
		})
	}
}

func TestLogVerifyRecordsReplacedInvalidBytes(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := copyJournal(t)
	mutateJournal(t, path, "UPDATE activity SET id = CAST(x'41ffff42' AS TEXT) WHERE id = ?", journalID(t, path, 2))
	if got := runExactl(t, binary, "log", "verify", "--db", path); got.code != exitInvalid {
		t.Fatalf("code %d, stderr %q", got.code, got.stderr)
	}
	want := "\"first_broken_id\":\"A\ufffd\ufffdB\""
	if payload := lastActivity(t, path).Payload; !strings.Contains(payload, want) {
		t.Fatalf("payload %q lacks %q", payload, want)
	}
}

func writeJournalCopy(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(journalFixtureDir, journalFixtureDB))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func journalRowCount(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var count int
	if err = db.QueryRowContext(t.Context(), "SELECT count(*) FROM activity").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

type logVerifyPaths struct {
	deep     string
	lexical  string
	resolved string
	crossed  string
}

func logVerifyPathFixture(t *testing.T, root string) logVerifyPaths {
	t.Helper()
	base := filepath.Join(root, "base")
	deep := filepath.Join(base, "deep")
	if err := os.MkdirAll(filepath.Join(deep, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	paths := logVerifyPaths{
		deep:     deep,
		lexical:  filepath.Join(base, "journal.db"),
		resolved: filepath.Join(deep, "journal.db"),
	}
	writeJournalCopy(t, paths.lexical)
	writeJournalCopy(t, paths.resolved)
	if err := os.Symlink("deep/nested", filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	separator := string(os.PathSeparator)
	paths.crossed = base + separator + "link" + separator + ".." + separator + "journal.db"
	return paths
}

func assertLogVerifyStableLink(t *testing.T, binary, root, deep string) {
	t.Helper()
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(deep, alias); err != nil {
		t.Fatal(err)
	}
	got := runExactl(t, binary, "log", "verify", "--db", filepath.Join(alias, "journal.db"))
	if got.code != 0 || !strings.Contains(got.stdout, "OK: true") {
		t.Fatalf("stable ancestor link: %+v", got)
	}
}

func assertLogVerifyFinalLink(t *testing.T, binary, root, resolved string) {
	t.Helper()
	finalLink := filepath.Join(root, "final.db")
	if err := os.Symlink(resolved, finalLink); err != nil {
		t.Fatal(err)
	}
	got := runExactl(t, binary, "log", "verify", "--db", finalLink)
	if got.code != 1 || got.stdout != "" || got.stderr != "journal store error: symlink\n" {
		t.Fatalf("final component link: %+v", got)
	}
}

func assertLogVerifyCrossedLink(t *testing.T, binary string, paths logVerifyPaths) {
	t.Helper()
	if err := os.Remove(paths.lexical); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(paths.resolved, paths.lexical); err != nil {
		t.Fatal(err)
	}
	before := journalRowCount(t, paths.resolved)
	got := runExactl(t, binary, "log", "verify", "--db", paths.crossed)
	if got.code != 1 || got.stdout != "" || got.stderr != "journal store error: symlink\n" {
		t.Fatalf("crossed link: %+v", got)
	}
	if after := journalRowCount(t, paths.resolved); after != before {
		t.Fatalf("crossed verify appended %d rows", after-before)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogVerifyUsesTheAdmittedJournal(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	paths := logVerifyPathFixture(t, root)
	t.Run("permits a stable ancestor link", func(t *testing.T) {
		assertLogVerifyStableLink(t, binary, root, paths.deep)
	})
	t.Run("refuses a final component link", func(t *testing.T) {
		assertLogVerifyFinalLink(t, binary, root, paths.resolved)
	})
	t.Run("refuses a crossed ancestor link", func(t *testing.T) {
		assertLogVerifyCrossedLink(t, binary, paths)
	})
}
