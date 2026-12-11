package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	// The test builds hostile and tampered journal files.
	_ "modernc.org/sqlite"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	referenceDir = "../../internal/core/l1/testdata/reference"
	inputName    = "exa.config.toml"
	wantOK       = 0
	wantInvalid  = 1
	wantUsage    = 2
	// Mode of a copied test binary.
	sharedBinaryMode = 0o755
	// Environment variable that carries the path of the shared test build.
	sharedBuildEnv = "EXAIX_TEST_SHARED_BUILD"
)

// TestMain builds the command once for this package and removes the build after the tests.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "exaix-test-build-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := runWithSharedBuild(m, dir)
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// runWithSharedBuild builds exaix into dir with CGO_ENABLED=0 and GOWORK=off, publishes its path in
// sharedBuildEnv and runs the tests.
func runWithSharedBuild(m *testing.M, dir string) int {
	binary := filepath.Join(dir, runtimeProgram)
	build := exec.CommandContext(context.Background(), "go", "build", "-o", binary, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build %s: %v\n%s", runtimeProgram, err, out)
		return 1
	}
	if err := os.Setenv(sharedBuildEnv, binary); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}

// buildBinary gives the test its own directory with the command as exaix and as exactl.
// It returns the exaix path, and controllerBinary names the exactl link beside it.
// TestMain builds the command once. Both names link to that one file, because the program
// selects its role from its name. Tests may add files to the directory, but must not change the binary.
func buildBinary(t *testing.T) string {
	t.Helper()
	shared := sharedBinary(t)
	dir := t.TempDir()
	for _, name := range []string{runtimeProgram, controllerProgram} {
		if err := linkOrCopy(shared, filepath.Join(dir, name)); err != nil {
			t.Fatalf("place %s: %v", name, err)
		}
	}
	return filepath.Join(dir, runtimeProgram)
}

// sharedBinary returns the path of the build that TestMain published.
func sharedBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv(sharedBuildEnv)
	if binary == "" {
		t.Fatalf("%s is empty: TestMain did not build the command", sharedBuildEnv)
	}
	return binary
}

// linkOrCopy hard-links src to dst, and copies it with mode 0755 when the two paths are on different file systems.
func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, sharedBinaryMode)
}

func TestBuildBinaryGivesEachTestItsOwnDirectory(t *testing.T) {
	t.Parallel()
	first, second := buildBinary(t), buildBinary(t)
	if filepath.Dir(first) == filepath.Dir(second) {
		t.Fatalf("two calls share the directory %s", filepath.Dir(first))
	}
	shared, err := os.Stat(sharedBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{first, controllerBinary(first), second, controllerBinary(second)} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o100 == 0 || info.Size() != shared.Size() {
			t.Fatalf("%s: info=%v err=%v, want an executable copy of the shared build", path, info, err)
		}
	}
}

// controllerBinary returns the exactl program that buildBinary writes beside binary.
func controllerBinary(binary string) string {
	return filepath.Join(filepath.Dir(binary), controllerProgram)
}

// runExactl runs the exactl program that buildBinary writes beside binary.
func runExactl(t *testing.T, binary string, args ...string) result {
	t.Helper()
	return runExaix(t, controllerBinary(binary), args...)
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

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigReadCommandUsesScopedLoader(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	valid := []struct{ id, level string }{
		{"config-explicit-root", "debug"},
		{"config-explicit-root-alternate", "warn"},
	}
	for _, tt := range valid {
		t.Run(tt.id, func(t *testing.T) {
			before := treeDigest(t, referenceDir)
			got := runExactl(t, binary, "config", "check-file", filepath.Join(referenceDir, tt.id, inputName))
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
	got := runExactl(t, binary, "config", "check-file", tt.path)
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

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigReadCommandReportsInvalidAndUnreadableFiles(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir, tests := failureTree(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkFailure(t, binary, dir, tt) })
	}
}

func TestConfigReadCommandRejectsMalformedArguments(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := filepath.Join(referenceDir, "config-explicit-root", inputName)
	tests := map[string]result{
		"no path":             runExactl(t, binary, "config", "check-file"),
		"extra argument":      runExactl(t, binary, "config", "check-file", path, path),
		"unknown subcommand":  runExactl(t, binary, "config", "show", path),
		"missing subcommand":  runExactl(t, binary, "config"),
		"unknown command":     runExactl(t, binary, "status"),
		"daemon with command": runExaix(t, binary, "daemon", "config", "check-file", path),
		"empty path":          runExactl(t, binary, "config", "check-file", ""),
	}
	for name, got := range tests {
		if got.code != wantUsage || got.stdout != "" || !strings.Contains(got.stderr, "usage:") {
			t.Errorf("%s: got %+v, want exit 2, no stdout and a usage message", name, got)
		}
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
	got := runExactl(t, binary, "config", "check-file", filepath.Join(referenceDir, id, inputName))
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

// checkSilentRoles confirms the remaining role-only command still succeeds without output.
func checkSilentRoles(t *testing.T, binary string) {
	t.Helper()
	if got := runExactl(t, binary); got.code != wantOK || got.stdout != "" || got.stderr != "" {
		t.Errorf("program %q: got %+v, want a silent success", controllerProgram, got)
	}
}

// TestLayerOneReadOnlyCheckpoint ties the pinned configuration cases to the standalone binary.
// It proves the command reaches the loader and decoder and leaves each input tree unchanged.
//
//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLayerOneReadOnlyCheckpoint(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	binary := buildBinary(t)
	checkSilentRoles(t, binary)
	if got := runExaix(t, binary, "daemon", "--unknown"); got.code != wantUsage ||
		!strings.Contains(got.stderr, "usage:") {
		t.Errorf("daemon invalid flag: exit %d, stderr %q, want exit 2 and usage", got.code, got.stderr)
	}
	if got := runExaix(t, binary, "unknown"); got.code != wantInvalid || !strings.Contains(got.stderr, "unknown role") {
		t.Errorf("unknown role: exit %d, stderr %q, want exit 1 and the role error", got.code, got.stderr)
	}
	if got := runExaix(t, binary); got.code != wantUsage || !strings.Contains(got.stderr, "usage:") {
		t.Errorf("no arguments: exit %d, stderr %q, want exit 2 and usage", got.code, got.stderr)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestBuiltBinaryHelpAndVersion(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		program string
		path    string
		usage   string
	}{
		{runtimeProgram, binary, daemonSyntax},
		{controllerProgram, controllerBinary(binary), requestCreateSyntax},
	} {
		t.Run(tt.program, func(t *testing.T) {
			help := runExaix(t, tt.path, "--help")
			if help.code != wantOK || help.stderr != "" || !strings.Contains(help.stdout, tt.usage) {
				t.Errorf("--help should print %q to stdout and exit zero: %+v", tt.usage, help)
			}
			checkVersionOutput(t, tt.program, info, runExaix(t, tt.path, "--version"))
		})
	}
}

func checkVersionOutput(t *testing.T, program string, info *buildinfo.BuildInfo, version result) {
	t.Helper()
	if version.code != wantOK || version.stderr != "" {
		t.Fatalf("--version should print build information and exit zero: %+v", version)
	}
	for _, field := range []string{
		program + " " + info.Main.Version, "edition=solo", "target=" + runtime.GOOS + "/" + runtime.GOARCH,
	} {
		if !strings.Contains(version.stdout, field) {
			t.Errorf("--version misses %q: %q", field, version.stdout)
		}
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && !strings.Contains(version.stdout, "revision="+setting.Value) {
			t.Errorf("--version misses the embedded revision: %q", version.stdout)
		}
	}
}

// TestProgramNameSelectsCommands proves that each program accepts only its own commands.
// The exaix program runs the daemon and refuses the exactl word. The exactl program runs the controller commands.
func TestProgramNameSelectsCommands(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	missing := filepath.Join(t.TempDir(), "absent.db")
	for name, args := range map[string][]string{
		"role word":       {controllerProgram},
		"control command": {controllerProgram, "log", "verify", "--db", missing},
	} {
		got := runExaix(t, binary, args...)
		if got.code != wantUsage || got.stdout != "" || !strings.HasPrefix(got.stderr, "usage: "+daemonSyntax) {
			t.Errorf("exaix %s: got %+v, want exit 2 and the exaix usage", name, got)
		}
	}
	got := runExactl(t, binary, "daemon")
	if got.code != wantUsage || got.stdout != "" || !strings.HasPrefix(got.stderr, "usage: "+daemonStatusSyntax) {
		t.Errorf("exactl daemon: got %+v, want exit 2 and the exactl usage", got)
	}
	got = runExactl(t, binary, "log", "verify", "--db", missing)
	if got.code == wantUsage || strings.Contains(got.stderr, "usage:") {
		t.Errorf("exactl log verify: got %+v, want the command to run", got)
	}
}

func TestControllerProgramMatchesTheProgramName(t *testing.T) {
	t.Parallel()
	for program, want := range map[string]bool{
		"exactl":            true,
		"/usr/bin/exactl":   true,
		"exactl.exe":        true,
		"exaix":             false,
		"/usr/bin/exaix":    false,
		"exactl-old":        false,
		"/opt/exactl/exaix": false,
	} {
		if got := isControllerProgram(program); got != want {
			t.Errorf("isControllerProgram(%q) = %v, want %v", program, got, want)
		}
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
	code := runController(append([]string{"log", "verify"}, args...), &stdout, &stderr)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestLogVerifyReadsTypeScriptJournal(t *testing.T) {
	t.Parallel()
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
	got := runExactl(t, binary, "log", "verify", "--db", intact)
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
	got = runExactl(t, binary, "log", "verify", "--db", changed)
	if got.code != exitInvalid || !strings.Contains(got.stdout, "OK: false") ||
		!strings.Contains(got.stdout, "First broken row: "+changedID) ||
		!strings.Contains(got.stderr, integrityFailedPrefix+changedID) {
		t.Fatalf("changed payload: code %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}

	broken := copyJournal(t)
	brokenID := journalID(t, broken, 7)
	mutateJournal(t, broken, "UPDATE activity SET row_hash = NULL WHERE id = ?", brokenID)
	got = runExactl(t, binary, "log", "verify", "--db", broken)
	if got.code != exitInvalid || !strings.Contains(got.stdout, "First broken row: "+brokenID) ||
		!strings.Contains(got.stderr, integrityFailedPrefix+brokenID) {
		t.Fatalf("NULL hash: code %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogVerifyRejectsMalformedArguments(t *testing.T) {
	t.Parallel()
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

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogVerifyRejectsUnusableFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	valid := copyJournal(t)
	link := filepath.Join(dir, "link.db")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, "foreign.db")
	writeDatabase(t, foreign, "CREATE TABLE other (x)")
	missing := filepath.Join(dir, "missing.db")
	cases := map[string]struct {
		path string
		kind string
	}{
		"missing":     {path: missing, kind: string(journalstore.StoreNotFound)},
		"directory":   {path: dir, kind: string(journalstore.StoreNotRegular)},
		"symlink":     {path: link, kind: string(journalstore.StoreSymlink)},
		"not_journal": {path: foreign, kind: string(journalstore.StoreNotJournal)},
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
	t.Parallel()
	// The view serves a chain that verifies, so only the table type can refuse it.
	path := copyJournal(t)
	writeDatabase(t, path,
		"ALTER TABLE activity RENAME TO base",
		"CREATE VIEW activity AS SELECT * FROM base",
		"PRAGMA wal_checkpoint(TRUNCATE)",
	)
	got := runVerify(t, "--db", path)
	if got.code != wantInvalid || !strings.Contains(got.stderr, storeErrorPrefix+string(journalstore.StoreNotJournal)) {
		t.Fatalf("code %d, stderr %q", got.code, got.stderr)
	}
}

const outcomeFixture = "verify_outcome_rows.json"

// escapedRowID is the row id of the recorded escaped case.
const escapedRowID = "a&b<c>\u2028d"

type outcomeRow struct {
	ID                  string   `json:"id"`
	TraceID             string   `json:"trace_id"`
	Actor               string   `json:"actor"`
	ActorType           *string  `json:"actor_type"`
	AgentRole           *string  `json:"agent_role"`
	RunnerKind          *string  `json:"runner_kind"`
	ActionType          string   `json:"action_type"`
	Target              *string  `json:"target"`
	Payload             string   `json:"payload"`
	PromptTokens        int64    `json:"prompt_tokens"`
	CompletionTokens    int64    `json:"completion_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
	CacheReadTokens     *int64   `json:"cache_read_tokens"`
	CacheCreationTokens *int64   `json:"cache_creation_tokens"`
	Timestamp           string   `json:"timestamp"`
	PrevHash            *string  `json:"prev_hash"`
	RowHash             *string  `json:"row_hash"`
}

type outcomeFixtureFile struct {
	Cases []struct {
		Name string     `json:"name"`
		Row  outcomeRow `json:"row"`
	} `json:"cases"`
}

func loadOutcomeFixture(t *testing.T) map[string]outcomeRow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(journalFixtureDir, outcomeFixture))
	if err != nil {
		t.Fatal(err)
	}
	var fixture outcomeFixtureFile
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	cases := map[string]outcomeRow{}
	for _, item := range fixture.Cases {
		cases[item.Name] = item.Row
	}
	return cases
}

func lastActivity(t *testing.T, path string) outcomeRow {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var row outcomeRow
	var actorType, agentRole, runnerKind, target, prevHash, rowHash sql.NullString
	var cost sql.NullFloat64
	var cacheRead, cacheCreate sql.NullInt64
	query := `SELECT id, trace_id, actor, actor_type, agent_role, runner_kind, action_type, target,
		payload, prompt_tokens, completion_tokens, cost_usd, cache_read_tokens, cache_creation_tokens,
		CAST(timestamp AS TEXT), prev_hash, row_hash FROM activity ORDER BY rowid DESC LIMIT 1`
	if err = db.QueryRowContext(context.Background(), query).Scan(
		&row.ID, &row.TraceID, &row.Actor, &actorType, &agentRole, &runnerKind, &row.ActionType, &target,
		&row.Payload, &row.PromptTokens, &row.CompletionTokens, &cost, &cacheRead, &cacheCreate,
		&row.Timestamp, &prevHash, &rowHash,
	); err != nil {
		t.Fatal(err)
	}
	row.ActorType = optionalString(actorType)
	row.AgentRole = optionalString(agentRole)
	row.RunnerKind = optionalString(runnerKind)
	row.Target = optionalString(target)
	row.PrevHash = optionalString(prevHash)
	row.RowHash = optionalString(rowHash)
	row.CostUSD = optionalFloat(cost)
	row.CacheReadTokens = optionalInt(cacheRead)
	row.CacheCreationTokens = optionalInt(cacheCreate)
	return row
}

func optionalString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

func optionalFloat(value sql.NullFloat64) *float64 {
	if !value.Valid {
		return nil
	}
	return &value.Float64
}

func optionalInt(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	return &value.Int64
}

func sameOptionalString(got, want *string) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return *got == *want
}

func sameOptionalNumber(got, want *int64) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return *got == *want
}

func assertOutcomeValues(t *testing.T, got, want outcomeRow) {
	t.Helper()
	if got.Actor != want.Actor || !sameOptionalString(got.ActorType, want.ActorType) ||
		!sameOptionalString(got.AgentRole, want.AgentRole) || !sameOptionalString(got.RunnerKind, want.RunnerKind) ||
		got.ActionType != want.ActionType || !sameOptionalString(got.Target, want.Target) ||
		got.Payload != want.Payload || got.PromptTokens != want.PromptTokens ||
		got.CompletionTokens != want.CompletionTokens || (got.CostUSD == nil) != (want.CostUSD == nil) ||
		(got.CostUSD != nil && *got.CostUSD != *want.CostUSD) ||
		!sameOptionalNumber(got.CacheReadTokens, want.CacheReadTokens) ||
		!sameOptionalNumber(got.CacheCreationTokens, want.CacheCreationTokens) {
		t.Fatalf("outcome row %+v, want %+v", got, want)
	}
}

func assertOutcomeShape(t *testing.T, got, want outcomeRow) {
	t.Helper()
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !uuid.MatchString(got.ID) || !uuid.MatchString(got.TraceID) {
		t.Fatalf("identity %q/%q is not a version 4 UUID", got.ID, got.TraceID)
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", got.Timestamp); err != nil {
		t.Fatalf("timestamp %q: %v", got.Timestamp, err)
	}
	if !sameOptionalString(got.PrevHash, want.PrevHash) || got.RowHash == nil || len(*got.RowHash) != 64 {
		t.Fatalf("link %v/%v, want previous %v", got.PrevHash, got.RowHash, want.PrevHash)
	}
	activity := l1.JournalActivity{
		ID: got.ID, TraceID: got.TraceID, Actor: got.Actor, ActionType: got.ActionType,
		Timestamp: got.Timestamp, Payload: got.Payload,
	}
	if l1.HashJournalRecord(*got.PrevHash, activity) != *got.RowHash {
		t.Fatalf("row hash %q does not bind the row", *got.RowHash)
	}
}

func TestLogVerifyAppendsPinnedOutcome(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	expected := loadOutcomeFixture(t)
	intact := copyJournal(t)
	got := runExactl(t, binary, "log", "verify", "--db", intact)
	if got.code != wantOK {
		t.Fatalf("intact run: code %d, stderr %q", got.code, got.stderr)
	}
	verified := lastActivity(t, intact)
	assertOutcomeValues(t, verified, expected["verified"])
	assertOutcomeShape(t, verified, expected["verified"])

	broken := copyJournal(t)
	brokenID := journalID(t, broken, 2)
	mutateJournal(t, broken, "UPDATE activity SET payload = ? WHERE id = ?", `{"a":2}`, brokenID)
	got = runExactl(t, binary, "log", "verify", "--db", broken)
	if got.code != exitInvalid {
		t.Fatalf("broken run: code %d, stderr %q", got.code, got.stderr)
	}
	failed := lastActivity(t, broken)
	assertOutcomeValues(t, failed, expected["failed"])
	assertOutcomeShape(t, failed, expected["failed"])

	escaped := copyJournal(t)
	mutateJournal(t, escaped, "UPDATE activity SET id = ? WHERE id = ?", escapedRowID, journalID(t, escaped, 2))
	got = runExactl(t, binary, "log", "verify", "--db", escaped)
	if got.code != exitInvalid {
		t.Fatalf("escaped run: code %d, stderr %q", got.code, got.stderr)
	}
	recorded := lastActivity(t, escaped)
	assertOutcomeValues(t, recorded, expected["escaped"])
	assertOutcomeShape(t, recorded, expected["escaped"])

	second := runExactl(t, binary, "log", "verify", "--db", intact)
	if second.code != wantOK || !strings.Contains(second.stdout, "OK: true") {
		t.Fatalf("second run: code %d, stdout %q, stderr %q", second.code, second.stdout, second.stderr)
	}
}

func TestAgentCommandDispatchesProbe(t *testing.T) {
	t.Setenv(attempt.EnvAttemptToken, "")
	for _, args := range [][]string{{"agent"}, {"agent", "unknown"}, {"agent", "probe", "extra"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != exitUsage || !strings.Contains(stderr.String(), agentSyntax) {
			t.Fatalf("run(%q) = %d, stderr %q, want usage", args, code, stderr.String())
		}
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"agent", "probe"}, &stdout, &stderr)
	if code != exitFailure || !strings.Contains(stderr.String(), agentProbeErrPrefix+agentProbeTokenMissing) {
		t.Fatalf("exaix agent probe without a token = %d, stderr %q, want the token refusal",
			code, stderr.String())
	}
}
