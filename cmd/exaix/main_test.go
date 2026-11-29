package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	// The test builds hostile and tampered journal files.
	_ "modernc.org/sqlite"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	referenceDir = "../../internal/core/l1/testdata/reference"
	inputName    = "exa.config.toml"
	wantOK       = 0
	wantInvalid  = 1
	wantUsage    = 2
)

// buildBinary compiles the command into a temporary directory of the test.
func buildBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "exaix")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return binary
}

type result struct {
	code   int
	stdout string
	stderr string
}

func runExaix(t *testing.T, binary string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(t.Context(), binary, args...)
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	code := wantOK
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// treeDigest lists every entry of a tree with its kind and content digest.
func treeDigest(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			tree[relative] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		tree[relative] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func sameTree(before, after map[string]string) bool {
	if len(before) != len(after) {
		return false
	}
	for path, digest := range before {
		if after[path] != digest {
			return false
		}
	}
	return true
}

type checkOutput struct {
	Valid    bool   `json:"valid"`
	LogLevel string `json:"logLevel"`
	Issues   []struct {
		Path string `json:"path"`
		Code string `json:"code"`
	} `json:"issues"`
}

func decodeOutput(t *testing.T, text string) checkOutput {
	t.Helper()
	var out checkOutput
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("output %q is not the documented JSON: %v", text, err)
	}
	return out
}

func TestConfigReadCommandUsesScopedLoader(t *testing.T) {
	binary := buildBinary(t)
	valid := []struct{ id, level string }{
		{"config-explicit-root", "debug"},
		{"config-explicit-root-alternate", "warn"},
	}
	for _, tt := range valid {
		t.Run(tt.id, func(t *testing.T) {
			before := treeDigest(t, referenceDir)
			got := runExaix(t, binary, "exactl", "config", "check-file", filepath.Join(referenceDir, tt.id, inputName))
			if got.code != wantOK || got.stderr != "" {
				t.Fatalf("exit %d, stderr %q, want exit 0 and no stderr", got.code, got.stderr)
			}
			out := decodeOutput(t, got.stdout)
			if !out.Valid || out.LogLevel != tt.level || len(out.Issues) != 0 {
				t.Errorf("output %+v, want valid with log level %q", out, tt.level)
			}
			if !sameTree(before, treeDigest(t, referenceDir)) {
				t.Error("the command changed the tree")
			}
		})
	}
}

// failureCase is one file that the check must reject with one issue.
type failureCase struct {
	name     string
	path     string
	wantPath string
	wantCode string
}

func checkFailure(t *testing.T, binary, dir string, tt failureCase) {
	t.Helper()
	before := treeDigest(t, dir)
	got := runExaix(t, binary, "exactl", "config", "check-file", tt.path)
	if got.code != wantInvalid || got.stdout != "" {
		t.Fatalf("exit %d, stdout %q, want exit 1 and no stdout", got.code, got.stdout)
	}
	out := decodeOutput(t, got.stderr)
	if out.Valid || len(out.Issues) != 1 {
		t.Fatalf("output %+v, want one issue", out)
	}
	if out.Issues[0].Path != tt.wantPath || out.Issues[0].Code != tt.wantCode {
		t.Errorf("issue %+v, want %q %q", out.Issues[0], tt.wantPath, tt.wantCode)
	}
	for _, secret := range []string{dir, "verbose", "workspace"} {
		if strings.Contains(got.stderr, secret) {
			t.Errorf("diagnostic %q carries %q", got.stderr, secret)
		}
	}
	if !sameTree(before, treeDigest(t, dir)) {
		t.Error("the command changed the tree")
	}
}

// failureTree builds a temporary tree with an invalid file, a symlink and a directory.
func failureTree(t *testing.T) (string, []failureCase) {
	t.Helper()
	dir := t.TempDir()
	copyCase := func(id string) string {
		data, err := os.ReadFile(filepath.Join(referenceDir, id, inputName))
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, id+".toml")
		if err := os.WriteFile(target, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return target
	}
	invalid := copyCase("config-invalid-field")
	link := filepath.Join(dir, "link.toml")
	if err := os.Symlink(copyCase("config-explicit-root"), link); err != nil {
		t.Fatal(err)
	}
	subdir := filepath.Join(dir, "subdir.toml")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, []failureCase{
		{"invalid field", invalid, "system.log_level", "invalid_value"},
		{"missing file", filepath.Join(dir, "absent.toml"), "", "read_missing"},
		{"symlink", link, "", "read_symlink"},
		{"directory", subdir, "", "read_not_regular"},
		{"missing directory", filepath.Join(dir, "no", "such", inputName), "", "read_unreadable"},
	}
}

func TestConfigReadCommandReportsInvalidAndUnreadableFiles(t *testing.T) {
	binary := buildBinary(t)
	dir, tests := failureTree(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkFailure(t, binary, dir, tt) })
	}
}

func TestConfigReadCommandRejectsMalformedArguments(t *testing.T) {
	binary := buildBinary(t)
	path := filepath.Join(referenceDir, "config-explicit-root", inputName)
	tests := map[string][]string{
		"no path":             {"exactl", "config", "check-file"},
		"extra argument":      {"exactl", "config", "check-file", path, path},
		"unknown subcommand":  {"exactl", "config", "show", path},
		"missing subcommand":  {"exactl", "config"},
		"unknown command":     {"exactl", "status"},
		"daemon with command": {"daemon", "config", "check-file", path},
		"empty path":          {"exactl", "config", "check-file", ""},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			got := runExaix(t, binary, args...)
			if got.code != wantUsage || got.stdout != "" || !strings.Contains(got.stderr, "usage:") {
				t.Errorf("got %+v, want exit 2, no stdout and a usage message", got)
			}
		})
	}
}

// assertStandaloneBuild confirms the built command carries no cgo dependency.
func assertStandaloneBuild(t *testing.T, binary string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "go", "version", "-m", binary).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect binary: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "\tbuild\tCGO_ENABLED=0") {
		t.Errorf("build info lacks CGO_ENABLED=0:\n%s", out)
	}
}

// checkValidCheckpointCase runs one pinned valid case and returns the observed log level.
func checkValidCheckpointCase(t *testing.T, binary, id, level string) string {
	t.Helper()
	before := treeDigest(t, referenceDir)
	got := runExaix(t, binary, "exactl", "config", "check-file", filepath.Join(referenceDir, id, inputName))
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("case %s: exit %d, stderr %q, want exit 0 and no stderr", id, got.code, got.stderr)
	}
	wantLine := `{"valid":true,"logLevel":"` + level + `"}`
	if strings.TrimSpace(got.stdout) != wantLine {
		t.Errorf("case %s: stdout %q, want %q", id, got.stdout, wantLine)
	}
	out := decodeOutput(t, got.stdout)
	if !out.Valid || out.LogLevel != level || len(out.Issues) != 0 {
		t.Errorf("case %s: output %+v, want valid with log level %q", id, out, level)
	}
	if !sameTree(before, treeDigest(t, referenceDir)) {
		t.Errorf("case %s: the command changed the tree", id)
	}
	return out.LogLevel
}

// checkSilentRoles confirms the role-only commands still succeed without output.
func checkSilentRoles(t *testing.T, binary string) {
	t.Helper()
	for _, role := range []string{"daemon", "exactl"} {
		if got := runExaix(t, binary, role); got.code != wantOK || got.stdout != "" || got.stderr != "" {
			t.Errorf("role %q: got %+v, want a silent success", role, got)
		}
	}
}

// TestLayerOneReadOnlyCheckpoint ties the pinned configuration cases to the standalone binary.
// It proves the command reaches the loader and decoder and leaves each input tree unchanged.
func TestLayerOneReadOnlyCheckpoint(t *testing.T) {
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	levels := map[string]string{
		"config-explicit-root":           "debug",
		"config-explicit-root-alternate": "warn",
	}
	observed := map[string]struct{}{}
	for id, level := range levels {
		observed[checkValidCheckpointCase(t, binary, id, level)] = struct{}{}
	}
	if len(observed) != len(levels) {
		t.Fatalf("observed log levels %v, want the two distinct authored values", observed)
	}
	dir, tests := failureTree(t)
	for _, tt := range tests {
		t.Run("reject "+tt.name, func(t *testing.T) { checkFailure(t, binary, dir, tt) })
	}
	checkSilentRoles(t, binary)
}

func TestRoleDispatchIsUnchanged(t *testing.T) {
	binary := buildBinary(t)
	for _, role := range []string{"daemon", "exactl"} {
		got := runExaix(t, binary, role)
		if got.code != wantOK || got.stdout != "" || got.stderr != "" {
			t.Errorf("role %q: got %+v, want a silent success", role, got)
		}
	}
	if got := runExaix(t, binary, "unknown"); got.code != wantInvalid || !strings.Contains(got.stderr, "unknown role") {
		t.Errorf("unknown role: exit %d, stderr %q, want exit 1 and the role error", got.code, got.stderr)
	}
	if got := runExaix(t, binary); got.code != wantUsage || !strings.Contains(got.stderr, "usage:") {
		t.Errorf("no arguments: exit %d, stderr %q, want exit 2 and usage", got.code, got.stderr)
	}
}

const (
	journalFixtureDir = "../../internal/platform/journalstore/testdata/reference"
	journalFixtureDB  = "ts_journal.db"
	journalManifest   = "ts_journal.json"
	journalRowQuery   = "SELECT id FROM activity WHERE row_hash IS NOT NULL ORDER BY rowid LIMIT 1 OFFSET ?"
)

type journalManifestFile struct {
	Expected struct {
		OK             bool  `json:"ok"`
		RowsChecked    int64 `json:"rows_checked"`
		UnhashedPrefix int64 `json:"unhashed_prefix"`
	} `json:"expected"`
}

// copyJournal copies the recorded TS journal into a temporary directory.
func copyJournal(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(journalFixtureDir, journalFixtureDB))
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), journalFixtureDB)
	if err = os.WriteFile(target, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return target
}

// journalID returns the id of the nth hashed row, counted from zero.
func journalID(t *testing.T, path string, index int) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var id string
	if err = db.QueryRowContext(context.Background(), journalRowQuery, index).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// mutateJournal changes one row, checkpoints the WAL and closes the file.
func mutateJournal(t *testing.T, path, statement string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(context.Background(), statement, args...); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err = db.ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
}

func runVerify(t *testing.T, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"exactl", "log", "verify"}, args...), &stdout, &stderr)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestLogVerifyReadsTypeScriptJournal(t *testing.T) {
	binary := buildBinary(t)
	manifestBytes, err := os.ReadFile(filepath.Join(journalFixtureDir, journalManifest))
	if err != nil {
		t.Fatal(err)
	}
	var manifest journalManifestFile
	if err = json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	intact := copyJournal(t)
	got := runExaix(t, binary, "exactl", "log", "verify", "--db", intact)
	wantStdout := fmt.Sprintf(
		"OK: %t\nRows checked: %d\nUnverifiable prefix: %d\nFirst broken row: -\n",
		manifest.Expected.OK, manifest.Expected.RowsChecked, manifest.Expected.UnhashedPrefix,
	)
	if got.code != wantOK || got.stdout != wantStdout || got.stderr != "" {
		t.Fatalf("intact journal: code %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}

	changed := copyJournal(t)
	changedID := journalID(t, changed, 2)
	mutateJournal(t, changed, "UPDATE activity SET payload = ? WHERE id = ?", `{"a":2}`, changedID)
	got = runExaix(t, binary, "exactl", "log", "verify", "--db", changed)
	if got.code != exitInvalid || !strings.Contains(got.stdout, "OK: false") ||
		!strings.Contains(got.stdout, "First broken row: "+changedID) ||
		!strings.Contains(got.stderr, integrityFailedPrefix+changedID) {
		t.Fatalf("changed payload: code %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}

	broken := copyJournal(t)
	brokenID := journalID(t, broken, 7)
	mutateJournal(t, broken, "UPDATE activity SET row_hash = NULL WHERE id = ?", brokenID)
	got = runExaix(t, binary, "exactl", "log", "verify", "--db", broken)
	if got.code != exitInvalid || !strings.Contains(got.stdout, "First broken row: "+brokenID) ||
		!strings.Contains(got.stderr, integrityFailedPrefix+brokenID) {
		t.Fatalf("NULL hash: code %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestLogVerifyRejectsMalformedArguments(t *testing.T) {
	cases := map[string][]string{
		"missing":  {},
		"empty":    {"--db", ""},
		"repeated": {"--db", "one.db", "--db", "two.db"},
		"extra":    {"--db", "one.db", "extra"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			got := runVerify(t, args...)
			if got.code != wantUsage || !strings.Contains(got.stderr, logVerifyUsageText) {
				t.Fatalf("code %d, stderr %q", got.code, got.stderr)
			}
		})
	}
}

func TestLogVerifyRejectsUnusableFiles(t *testing.T) {
	dir := t.TempDir()
	valid := copyJournal(t)
	link := filepath.Join(dir, "link.db")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.db")
	cases := map[string]struct {
		path string
		kind string
	}{
		"missing":     {path: missing, kind: string(journalstore.StoreNotFound)},
		"directory":   {path: dir, kind: string(journalstore.StoreNotRegular)},
		"symlink":     {path: link, kind: string(journalstore.StoreSymlink)},
		"not_journal": {path: empty, kind: string(journalstore.StoreNotJournal)},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			got := runVerify(t, "--db", test.path)
			if got.code != wantInvalid || got.stdout != "" {
				t.Fatalf("code %d, stdout %q", got.code, got.stdout)
			}
			if !strings.Contains(got.stderr, storeErrorPrefix+test.kind) {
				t.Fatalf("stderr %q, want kind %q", got.stderr, test.kind)
			}
			if strings.Contains(got.stderr, dir) {
				t.Fatalf("stderr leaks the host path: %q", got.stderr)
			}
		})
	}
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the missing file was created")
	}
}

func TestLogVerifyRefusesActivityView(t *testing.T) {
	path := filepath.Join(t.TempDir(), "view.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	statements := []string{
		"CREATE TABLE base (id TEXT, trace_id TEXT, actor TEXT, action_type TEXT, timestamp DATETIME, " +
			"payload TEXT, prev_hash TEXT, row_hash TEXT)",
		"CREATE VIEW activity AS SELECT * FROM base",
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
	got := runVerify(t, "--db", path)
	if got.code != wantInvalid || !strings.Contains(got.stderr, storeErrorPrefix+string(journalstore.StoreNotJournal)) {
		t.Fatalf("code %d, stderr %q", got.code, got.stderr)
	}
}
