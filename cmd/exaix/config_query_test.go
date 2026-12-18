package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

const queryTestKey = "guardrail.screen_timeout_ms"

func runConfigAt(t *testing.T, binary, dir, env string, args ...string) result {
	t.Helper()
	return runConfigAtContext(t.Context(), t, binary, dir, env, args...)
}

func runConfigAtContext(ctx context.Context, t *testing.T, binary, dir, env string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, controllerBinary(binary), append([]string{"config"}, args...)...)
	command.Dir = dir
	command.Env = append(os.Environ(), "EXA_CONFIG_PATH="+env)
	command.Stdout = &stdout
	command.Stderr = &stderr
	code := wantOK
	if err := command.Run(); err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func writeStartup(t *testing.T, path, root string) {
	t.Helper()
	writeConfigText(t, path, "[system]\nroot = "+strconv.Quote(root)+"\n")
}

func writeConfigText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func expectConfigResult(t *testing.T, got, want result) {
	t.Helper()
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigGetResolvesTypedPrecedence(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	root := t.TempDir()
	explicit := filepath.Join(dir, "explicit.toml")
	environment := filepath.Join(dir, "environment.toml")
	fallback := filepath.Join(dir, inputName)
	writeStartup(t, explicit, root)
	writeStartup(t, environment, "absent-root")
	writeConfigText(t, fallback, "[system]\nlog_level = \"secret-level\"\n")

	get := func(env string, options ...string) result {
		t.Helper()
		return runConfigAt(t, binary, dir, env, append([]string{"get", queryTestKey}, options...)...)
	}
	plain := result{stdout: "10000\n"}
	missing := result{code: wantInvalid, stderr: "config error: root_not_found\n"}
	expectConfigResult(t, get(environment, "--config", explicit), plain)
	expectConfigResult(t, get(environment), missing)
	expectConfigResult(t, get(""), result{code: wantInvalid, stderr: "config error: invalid_value\n"})

	writeStartup(t, explicit, "absent-root")
	writeStartup(t, environment, ".")
	expectConfigResult(t, get(environment, "--config="+explicit), missing)
	expectConfigResult(t, get(environment, "--output=json"), result{
		stdout: "{\n  \"path\": \"guardrail.screen_timeout_ms\",\n  \"value\": 10000,\n  \"profile\": null\n}\n",
	})
	writeStartup(t, fallback, dir)
	expectConfigResult(t, get(""), plain)
	checkConfigRootCases(t, binary, dir, fallback, root)
}

func checkConfigRootCases(t *testing.T, binary, dir, config, root string) {
	t.Helper()
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	writeStartup(t, config, "alias")
	expectConfigResult(t, runConfigAt(t, binary, dir, "", "get", queryTestKey), result{stdout: "10000\n"})
	writeStartup(t, config, "")
	expectConfigResult(t, runConfigAt(t, binary, dir, "", "get", queryTestKey),
		result{code: wantInvalid, stderr: "config error: root_invalid\n"})
	ordinaryFile := filepath.Join(dir, "ordinary-file")
	writeConfigText(t, ordinaryFile, "")
	writeStartup(t, config, ordinaryFile)
	expectConfigResult(t, runConfigAt(t, binary, dir, "", "get", queryTestKey),
		result{code: wantInvalid, stderr: "config error: root_invalid\n"})
	t.Run("inaccessible root", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("requires an unprivileged user on a host that enforces directory permissions")
		}
		writeStartup(t, config, root)
		t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
		if err := os.Chmod(root, 0); err != nil {
			t.Fatal(err)
		}
		expectConfigResult(t, runConfigAt(t, binary, dir, "", "get", queryTestKey),
			result{code: wantInvalid, stderr: "config error: root_invalid\n"})
	})
	expectConfigResult(t, runConfigAt(t, binary, dir, "gone.toml", "get", queryTestKey),
		result{code: wantInvalid, stderr: "config error: read_missing\n"})
	expectConfigResult(t, runConfigAt(t, binary, dir, "gone/file.toml", "get", queryTestKey),
		result{code: wantInvalid, stderr: "config error: read_unreadable\n"})
}

func TestConfigGetRefusesUnregisteredKey(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	got := runConfigAt(t, binary, t.TempDir(), "no-file.toml", "get", "unregistered")
	refusal := result{code: 3, stderr: "config key not found\n"}
	expectConfigResult(t, got, refusal)
	root := configWorkspace(t)
	copyPinnedConfig(t, root, "get-unregistered-existing.db")
	for _, fixture := range pinnedConfigCases(t) {
		if fixture.ID == "get-unregistered-existing" {
			expectConfigResult(t, runConfigAt(t, binary, root, "", "get", fixture.Key), refusal)
			return
		}
	}
	t.Fatal("pinned unregistered-key case missing")
}

func TestConfigGetRedactsInvalidConfig(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	writeConfigText(t, filepath.Join(dir, inputName), "[system]\nlog_level = \"authored-private-value\"\n")
	expectConfigResult(t, runConfigAt(t, binary, dir, "", "get", queryTestKey),
		result{code: wantInvalid, stderr: "config error: invalid_value\n"})
}

func TestConfigGetResolvesRegisteredSetting(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	root := t.TempDir()
	explicit := filepath.Join(dir, "explicit.toml")
	writeStartup(t, explicit, root)
	get := func(key string, options ...string) result {
		t.Helper()
		args := append([]string{"get", key, "--config", explicit}, options...)
		return runConfigAt(t, binary, dir, "no-file.toml", args...)
	}
	expectConfigResult(t, get("planning.max_tool_rounds"), result{stdout: "2\n"})
	expectConfigResult(t, get("watcher.stability_check"), result{stdout: "true\n"})
	expectConfigResult(t, get("skills.render_mode"), result{stdout: "full\n"})
	expectConfigResult(t, get("effort.floor_agent_role_ids"), result{stdout: "quality-judge,voting-judge\n"})
	expectConfigResult(t, get("planning.max_tool_rounds", "-o", "json"), result{
		stdout: "{\n  \"path\": \"planning.max_tool_rounds\",\n  \"value\": 2,\n  \"profile\": null\n}\n",
	})
	writeConfigOverride(t, root, "planning.max_tool_rounds", "5")
	expectConfigResult(t, get("planning.max_tool_rounds"), result{stdout: "5\n"})
	expectConfigResult(t, get("planning.max_tool_rounds", "-o", "json"), result{
		stdout: "{\n  \"path\": \"planning.max_tool_rounds\",\n  \"value\": 5,\n  \"profile\": null\n}\n",
	})
}

func writeConfigOverride(t *testing.T, root, key, value string) {
	t.Helper()
	dir := filepath.Join(root, ".exa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "config.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	const ddl = `CREATE TABLE config_overrides (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		key TEXT NOT NULL,
		value TEXT,
		source TEXT NOT NULL DEFAULT 'cli',
		swap_class TEXT NOT NULL DEFAULT 'hot',
		created_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`
	for _, statement := range []string{
		ddl,
		`CREATE TABLE config_mcp_blocklist (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			agent_role TEXT,
			key_pattern TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			reason TEXT,
			UNIQUE (agent_role, key_pattern)
		)`,
		`CREATE TABLE config_locked_keys (
			key TEXT PRIMARY KEY,
			locked_at TEXT NOT NULL DEFAULT (datetime('now')),
			locked_by TEXT NOT NULL,
			reason TEXT
		)`,
	} {
		if _, err = db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.ExecContext(t.Context(),
		"INSERT INTO config_overrides(key, value, source, swap_class) VALUES (?, ?, 'cli', 'hot')",
		key, value); err != nil {
		t.Fatal(err)
	}
}
