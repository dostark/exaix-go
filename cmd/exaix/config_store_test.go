package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/configstore"
)

type pinnedConfigCommand struct {
	Argv     []string
	Stdout   string
	ExitCode int `json:"exit_code"`
}

type pinnedConfigExpectation struct {
	Value    *int
	ExitCode int `json:"exit_code"`
	Stderr   string
	Table    string
}

type pinnedConfigCase struct {
	ID       string
	Key      string
	File     *string
	Commands []pinnedConfigCommand
	Go       struct {
		Get     *pinnedConfigExpectation
		History *pinnedConfigExpectation
	}
}

func pinnedConfigDir() string {
	return filepath.Join("..", "..", "internal", "platform", "configstore", "testdata", "reference")
}

func pinnedConfigCases(t *testing.T) []pinnedConfigCase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(pinnedConfigDir(), "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []pinnedConfigCase
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func configWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeStartup(t, filepath.Join(root, inputName), ".")
	return root
}

func copyPinnedConfig(t *testing.T, root, filename string) string {
	t.Helper()
	dir := filepath.Join(root, ".exa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(pinnedConfigDir(), filename))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.db")
	writeConfigText(t, path, string(data))
	return path
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigGetUsesLatestDurableValue(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	count := 0
	for _, fixture := range pinnedConfigCases(t) {
		if fixture.Go.Get == nil || fixture.Go.Get.Value == nil {
			continue
		}
		count++
		t.Run(fixture.ID, func(t *testing.T) {
			checkLatestPinned(t, binary, fixture)
		})
	}
	if count == 0 {
		t.Fatal("no pinned latest cases ran")
	}
	t.Run("authored runtime", func(t *testing.T) {
		startup := configWorkspace(t)
		root := t.TempDir()
		writeConfigText(t, filepath.Join(startup, inputName),
			"[system]\nroot = "+strconv.Quote(root)+"\n[paths]\nruntime = \"alternate-runtime\"\n")
		copyPinnedConfig(t, startup, "set-first.db")
		copyPinnedConfig(t, root, "set-second.db")
		altDir := filepath.Join(root, "alternate-runtime")
		if err := os.MkdirAll(altDir, 0o700); err != nil {
			t.Fatal(err)
		}
		altData, err := os.ReadFile(filepath.Join(pinnedConfigDir(), "set-first.db"))
		if err != nil {
			t.Fatal(err)
		}
		writeConfigText(t, filepath.Join(altDir, "config.db"), string(altData))
		expectConfigResult(t, runConfigAt(t, binary, startup, "", "get", queryTestKey), result{stdout: "2500\n"})
	})
}

func checkLatestPinned(t *testing.T, binary string, fixture pinnedConfigCase) {
	t.Helper()
	root := configWorkspace(t)
	if fixture.File != nil {
		copyPinnedConfig(t, root, *fixture.File)
	}
	want := *fixture.Go.Get.Value
	text := runConfigAt(t, binary, root, "", "get", fixture.Key)
	expectConfigResult(t, text, result{stdout: fixture.Commands[0].Stdout})
	if text.stdout != strconv.Itoa(want)+"\n" {
		t.Fatalf("recorded text differs from numeric oracle: %q, %d", text.stdout, want)
	}
	output := runConfigAt(t, binary, root, "", "get", fixture.Key, "-o", "json")
	expectConfigResult(t, output, result{stdout: fmt.Sprintf(
		"{\n  \"path\": %q,\n  \"value\": %d,\n  \"profile\": null\n}\n", fixture.Key, want,
	)})
	var actual, pinned map[string]json.RawMessage
	if err := json.Unmarshal([]byte(output.stdout), &actual); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(fixture.Commands[1].Stdout), &pinned); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"path", "value", "profile"} {
		if !bytes.Equal(actual[key], pinned[key]) {
			t.Fatalf("field %s = %s, pinned %s", key, actual[key], pinned[key])
		}
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigGetRefusesInvalidStoredValue(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	count := 0
	for _, fixture := range pinnedConfigCases(t) {
		if fixture.Go.Get == nil || !strings.HasPrefix(fixture.Go.Get.Stderr, "config value error: ") {
			continue
		}
		count++
		t.Run(fixture.ID, func(t *testing.T) {
			root := configWorkspace(t)
			copyPinnedConfig(t, root, *fixture.File)
			got := runConfigAt(t, binary, root, "", "get", fixture.Key, "-o=json")
			expectConfigResult(t, got, result{code: fixture.Go.Get.ExitCode, stderr: fixture.Go.Get.Stderr})
		})
	}
	if count == 0 {
		t.Fatal("no invalid stored value cases ran")
	}
}

func configSQL(t *testing.T, path, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(), statement); err != nil {
		t.Fatal(err)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigQueriesRefuseUntrustedStore(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	for _, verb := range []string{"get", "history"} {
		t.Run(verb, func(t *testing.T) {
			t.Run("path", func(t *testing.T) { checkStorePaths(t, binary, verb) })
			t.Run("sqlite", func(t *testing.T) { checkStoreSQLite(t, binary, verb) })
			t.Run("rollback and permissions", func(t *testing.T) {
				checkStoreRollback(t, binary, verb)
				checkStorePermissions(t, binary, verb)
			})
		})
	}
}

func expectConfigStoreRefusal(t *testing.T, binary, root, verb, kind string) {
	t.Helper()
	got := runConfigAt(t, binary, root, "", verb, queryTestKey)
	expectConfigResult(t, got, result{code: wantInvalid, stderr: "config store error: " + kind + "\n"})
}

func checkStorePaths(t *testing.T, binary, verb string) {
	t.Helper()
	for _, name := range []string{".exa", "config.db", "config.db-wal", "config.db-shm", "config.db-journal"} {
		t.Run(name+"_symlink", func(t *testing.T) {
			root := configWorkspace(t)
			createStoreSymlink(t, root, name)
			expectConfigStoreRefusal(t, binary, root, verb, "symlink")
		})
	}
	for _, mode := range []string{"file .exa", "directory config.db", "directory config.db-wal"} {
		t.Run(mode, func(t *testing.T) {
			root := configWorkspace(t)
			createWrongKind(t, root, mode)
			expectConfigStoreRefusal(t, binary, root, verb, "not_regular")
		})
	}
}

func createStoreSymlink(t *testing.T, root, name string) {
	t.Helper()
	path := filepath.Join(root, ".exa")
	if name != ".exa" {
		main := copyPinnedConfig(t, root, "set-second.db")
		path = filepath.Join(filepath.Dir(main), name)
		if name == "config.db" {
			if err := os.Remove(main); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Symlink(filepath.Join(root, "dangling"), path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func createWrongKind(t *testing.T, root, mode string) {
	t.Helper()
	dir := filepath.Join(root, ".exa")
	switch mode {
	case "file .exa":
		writeConfigText(t, dir, "")
	case "directory config.db":
		if err := os.MkdirAll(filepath.Join(dir, "config.db"), 0o700); err != nil {
			t.Fatal(err)
		}
	case "directory config.db-wal":
		path := copyPinnedConfig(t, root, "set-second.db")
		if err := os.Mkdir(path+"-wal", 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func checkStoreSQLite(t *testing.T, binary, verb string) {
	t.Helper()
	for _, name := range []string{"encoding-utf16le.db", "encoding-utf16be.db"} {
		t.Run(name, func(t *testing.T) {
			root := configWorkspace(t)
			copyPinnedConfig(t, root, name)
			expectConfigStoreRefusal(t, binary, root, verb, "schema_refused")
		})
	}
	for _, text := range []string{"", "a private value"} {
		t.Run("non-store bytes "+text, func(t *testing.T) {
			root := configWorkspace(t)
			path := copyPinnedConfig(t, root, "set-second.db")
			writeConfigText(t, path, text)
			expectConfigStoreRefusal(t, binary, root, verb, "not_config_store")
		})
	}
	t.Run("no config schema", func(t *testing.T) {
		root := configWorkspace(t)
		path := copyPinnedConfig(t, root, "set-second.db")
		configSQL(t, path, "DROP TABLE config_overrides")
		expectConfigStoreRefusal(t, binary, root, verb, "not_config_store")
	})
	for name, statement := range map[string]string{
		"view":          "DROP TABLE config_overrides; CREATE VIEW config_overrides AS SELECT 1 AS id",
		"virtual table": "DROP TABLE config_overrides; CREATE VIRTUAL TABLE config_overrides USING fts5(value)",
		"wrong layout":  "ALTER TABLE config_overrides ADD COLUMN secret TEXT",
		"trigger":       "CREATE TRIGGER secret AFTER INSERT ON config_overrides BEGIN SELECT 1; END",
		"unique index":  "CREATE UNIQUE INDEX secret ON config_overrides(key, id)",
	} {
		t.Run(name, func(t *testing.T) {
			root := configWorkspace(t)
			path := copyPinnedConfig(t, root, "set-second.db")
			configSQL(t, path, statement)
			expectConfigStoreRefusal(t, binary, root, verb, "schema_refused")
		})
	}
}

func checkStorePermissions(t *testing.T, binary, verb string) {
	t.Helper()
	t.Run("missing WAL sides without write permission", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("requires an unprivileged user with POSIX mode checks")
		}
		root := configWorkspace(t)
		path := copyPinnedConfig(t, root, "set-second.db")
		configSQL(t, path, "PRAGMA journal_mode=WAL")
		dir := filepath.Dir(path)
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		expectConfigStoreRefusal(t, binary, root, verb, "open_failed")
	})
}

const configHotWriterEnv = "EXA_TEST_CONFIG_HOT_DB"

func TestConfigHotWriterProcess(t *testing.T) {
	t.Parallel()
	path := os.Getenv(configHotWriterEnv)
	if path == "" {
		return
	}
	configSQL(t, path, "PRAGMA journal_mode=DELETE; PRAGMA synchronous=FULL; PRAGMA cache_size=1")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	const spill = `PRAGMA cache_size=1; BEGIN; UPDATE config_overrides SET value=zeroblob(524288)`
	if _, err = db.ExecContext(t.Context(), spill); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func checkStoreRollback(t *testing.T, binary, verb string) {
	t.Helper()
	t.Run("hot rollback", func(t *testing.T) {
		if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
			t.Skip("crash evidence is for Linux/amd64")
		}
		root := configWorkspace(t)
		path := copyPinnedConfig(t, root, "set-second.db")
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConfigHotWriterProcess$")
		child.Env = append(os.Environ(), configHotWriterEnv+"="+path)
		if output, err := child.CombinedOutput(); err != nil {
			t.Fatalf("rollback writer: %v\n%s", err, output)
		}
		checkRefusedFileBytes(t, binary, root, verb, path)
	})
}

func checkRefusedFileBytes(t *testing.T, binary, root, verb, path string) {
	t.Helper()
	before := []string{readConfigFile(t, path), readConfigFile(t, path+"-journal")}
	expectConfigStoreRefusal(t, binary, root, verb, "open_failed")
	if readConfigFile(t, path) != before[0] || readConfigFile(t, path+"-journal") != before[1] {
		t.Fatal("a refused hot rollback modified the database or journal")
	}
}

func readConfigFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigQueryContextFailures(t *testing.T) {
	t.Parallel()
	t.Run("startup", func(t *testing.T) {
		for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
			assertStartupConfigContext(t, cause)
		}
	})
	t.Run("expiry in store", func(t *testing.T) {
		root := configWorkspace(t)
		path := copyPinnedConfig(t, root, "set-second.db")
		checkInStoreExpiry(t, path, root)
	})
	t.Run("contention", func(t *testing.T) {
		binary := buildBinary(t)
		root := configWorkspace(t)
		path := copyPinnedConfig(t, root, "set-second.db")
		beginWaitLock(t.Context(), t, waitLocker(t, path))
		expectConfigStoreRefusal(t, binary, root, "get", "busy")
		expectConfigStoreRefusal(t, binary, root, "history", "busy")
	})
	t.Run("history context", checkHistoryContext)
}

func assertStartupConfigContext(t *testing.T, cause error) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	stop()
	want := "canceled"
	if errors.Is(cause, context.DeadlineExceeded) {
		ctx, stop = context.WithDeadline(t.Context(), time.Unix(0, 0))
		defer stop()
		want = "deadline_exceeded"
	}
	opts := configQueryOptions{key: queryTestKey, startup: filepath.Join(configWorkspace(t), inputName)}
	got := contextGetResult(ctx, t, opts, latestConfigSources)
	expectConfigResult(t, got, result{code: wantInvalid, stderr: "config error: " + want + "\n"})
}

func contextGetResult(ctx context.Context, t *testing.T, opts configQueryOptions, latest configLatest) result {
	t.Helper()
	registry := l1.NewConfigRegistry()
	if err := l1.RegisterGuardrailScreenTimeout(registry); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	return result{
		code:   executeConfigGet(ctx, opts, registry, latest, &stdout, &stderr),
		stdout: stdout.String(), stderr: stderr.String(),
	}
}

func checkInStoreExpiry(t *testing.T, path, root string) {
	t.Helper()
	writer := waitLocker(t, path)
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	latest := func(ctx context.Context, root, key string) (l1.ConfigSources, error) {
		store, err := configstore.OpenRead(ctx, root)
		if err != nil {
			t.Fatal("reader failed before querying", err)
		}
		defer func() { _ = store.Close() }()
		beginWaitLock(ctx, t, writer)
		_, _, err = store.Latest(ctx, key)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("read returned %v, want wrapped deadline", err)
		}
		return l1.ConfigSources{}, err
	}
	opts := configQueryOptions{key: queryTestKey, startup: filepath.Join(root, inputName)}
	got := contextGetResult(ctx, t, opts, latest)
	expectConfigResult(t, got, result{code: wantInvalid, stderr: "config store error: deadline_exceeded\n"})
}
