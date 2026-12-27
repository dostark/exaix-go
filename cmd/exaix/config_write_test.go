package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/configstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

type configJournalRow struct {
	ActionType string
	Target     string
	Payload    string
}

func configJournalRows(t *testing.T, root, action string) []configJournalRow {
	t.Helper()
	path := filepath.Join(root, ".exa", "journal.db")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(),
		"SELECT action_type, COALESCE(target, ''), payload FROM activity "+
			"WHERE action_type = ? ORDER BY rowid", action)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	result := make([]configJournalRow, 0)
	for rows.Next() {
		var row configJournalRow
		if err = rows.Scan(&row.ActionType, &row.Target, &row.Payload); err != nil {
			t.Fatal(err)
		}
		result = append(result, row)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestConfigSecretNotJournaled(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	root := t.TempDir()
	explicit := filepath.Join(dir, "exa.toml")
	writeConfigText(t, explicit, "[system]\nroot = "+strconv.Quote(root)+
		"\n[ai]\nprovider = \"mock\"\n[ai.mock]\nstrategy = \"pattern\"\n"+
		"[quality_gate]\nenabled = false\n[planning]\ntools_enabled = false\n")
	const key = "system.active_profile"
	if _, found := l1.NewAdminConfigRegistry().Definition(key); !found {
		t.Fatalf("secret test key %s is not registered", key)
	}
	const secret = "super-secret-token-value"
	daemonStarted, stop := startSecretTestDaemon(t, binary, explicit)
	got := runConfigAt(t, binary, dir, explicit, "set", key, secret)
	expectConfigResult(t, got, result{})
	if strings.Contains(got.stdout+got.stderr, secret) {
		t.Fatalf("command output leaked the secret: %+v", got)
	}
	rows := configJournalRows(t, root, configUpdatedAction)
	if len(rows) != 1 {
		t.Fatalf("config.updated rows = %+v, want one", rows)
	}
	if rows[0].Target != key {
		t.Fatalf("journal target = %q", rows[0].Target)
	}
	if strings.Contains(rows[0].Payload, secret) {
		t.Fatalf("journal payload leaked the secret: %s", rows[0].Payload)
	}
	var payload struct {
		Key       string `json:"key"`
		Source    string `json:"source"`
		SwapClass string `json:"swap_class"`
		HistoryID int64  `json:"history_id"`
	}
	if err := json.Unmarshal([]byte(rows[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Key != key || payload.Source != "cli" ||
		payload.SwapClass != "hot" || payload.HistoryID != 1 {
		t.Fatalf("journal payload = %+v", payload)
	}
	// JSON output carries the mutation row.
	got = runConfigAt(t, binary, dir, explicit, "set", key, "other", "-o", "json")
	expectConfigResult(t, got, result{
		stdout: "{\n  \"id\": \"system.active_profile\",\n  \"action\": \"set\",\n  \"status\": \"set\"\n}\n",
	})
	// An invalid value is refused with the registry category.
	got = runConfigAt(t, binary, dir, explicit, "set", "guardrail.screen_timeout_ms", "5")
	expectConfigResult(t, got, result{code: wantInvalid, stderr: "config value error: out_of_range\n"})
	// A stale expected head is refused.
	got = runConfigAt(t, binary, dir, explicit, "set", key, "stale", "--expected-head", "0")
	expectConfigResult(t, got, result{code: wantInvalid, stderr: "config store error: config_head_moved\n"})
	// A dry run writes no row and no journal row.
	before := len(configJournalRows(t, root, configUpdatedAction))
	got = runConfigAt(t, binary, dir, explicit, "set", "guardrail.screen_timeout_ms", "2500", "--dry-run")
	expectConfigResult(t, got, result{})
	if after := len(configJournalRows(t, root, configUpdatedAction)); after != before {
		t.Fatalf("dry run journal rows = %d, want %d", after, before)
	}
	got = runConfigAt(t, binary, dir, explicit, "get", "guardrail.screen_timeout_ms")
	expectConfigResult(t, got, result{stdout: "10000\n"})
	stop()
	assertSecretAbsentFromJournalAndLog(t, root, secret, daemonStarted)
}

func startSecretTestDaemon(t *testing.T, binary, explicit string) (started bool, stop func()) {
	t.Helper()
	if runtime.GOOS != "linux" {
		return false, func() {}
	}
	res := runExactl(t, binary, "daemon", "start", "--config", explicit, "-o", "json")
	if res.code != wantOK {
		t.Fatalf("daemon start = %+v", res)
	}
	stopped := false
	stop = func() {
		if !stopped {
			stopAdminDaemon(binary, explicit)
			stopped = true
		}
	}
	t.Cleanup(stop)
	return true, stop
}

func assertSecretAbsentFromJournalAndLog(t *testing.T, root, secret string, requireLog bool) {
	t.Helper()
	paths := []string{
		filepath.Join(root, ".exa", "journal.db"),
		filepath.Join(root, ".exa", "journal.db-wal"),
		filepath.Join(root, ".exa", "daemon.log"),
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			if requireLog && filepath.Base(path) == "daemon.log" {
				t.Fatalf("%s is missing", path)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("%s leaked the secret", path)
		}
	}
}

func TestUnsetWritesNullRow(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	root := t.TempDir()
	explicit := filepath.Join(dir, "exa.toml")
	writeStartup(t, explicit, root)
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "set", "guardrail.screen_timeout_ms", "2500"), result{})
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "unset", "guardrail.screen_timeout_ms"), result{})
	history := runConfigAt(t, binary, dir, explicit, "history", "guardrail.screen_timeout_ms", "-o", "json")
	if history.code != wantOK {
		t.Fatalf("history = %+v", history)
	}
	var rows []struct {
		ID        int64   `json:"id"`
		Value     *string `json:"value"`
		Source    string  `json:"source"`
		SwapClass string  `json:"swap_class"`
	}
	if err := json.Unmarshal([]byte(history.stdout), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Value != nil || rows[0].Source != "cli" || rows[0].SwapClass != "hot" {
		t.Fatalf("history rows = %+v", rows)
	}
	if rows[1].Value == nil || *rows[1].Value != "2500" || rows[1].SwapClass != "hot" {
		t.Fatalf("history first row = %+v", rows[1])
	}
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "get", "guardrail.screen_timeout_ms"),
		result{stdout: "10000\n"})
	journal := configJournalRows(t, root, configUpdatedAction)
	if len(journal) != 2 || !strings.Contains(journal[1].Payload, `"history_id":2`) {
		t.Fatalf("config.updated rows = %+v", journal)
	}
	// A dry-run unset writes nothing.
	expectConfigResult(t,
		runConfigAt(t, binary, dir, explicit, "unset", "guardrail.screen_timeout_ms", "--dry-run"), result{})
	got := runConfigAt(t, binary, dir, explicit, "history", "guardrail.screen_timeout_ms", "-o", "json")
	if got.stdout != history.stdout {
		t.Fatalf("dry-run unset changed history: %s", got.stdout)
	}
}

type configRollbackMutation struct {
	ID            string  `json:"id"`
	Action        string  `json:"action"`
	Status        string  `json:"status"`
	ToID          int64   `json:"toId"`
	RestoredValue *string `json:"restoredValue"`
}

type configCompactMutation struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	Status  string `json:"status"`
	Removed int    `json:"removed"`
}

func assertRollbackMutation(t *testing.T, stdout, key string) {
	t.Helper()
	var mutation configRollbackMutation
	if err := json.Unmarshal([]byte(stdout), &mutation); err != nil {
		t.Fatal(err)
	}
	if mutation.ID != key || mutation.Action != "rollback" || mutation.Status != "rolled_back" ||
		mutation.ToID != 1 || mutation.RestoredValue == nil || *mutation.RestoredValue != "2500" {
		t.Fatalf("rollback mutation = %+v", mutation)
	}
}

func assertRolledBackJournal(t *testing.T, root, key string) {
	t.Helper()
	rows := configJournalRows(t, root, "config.rolled_back")
	if len(rows) != 1 || rows[0].Target != key || strings.Contains(rows[0].Payload, "2500") {
		t.Fatalf("rolled_back rows = %+v", rows)
	}
	var payload struct {
		Key       string `json:"key"`
		ToID      int64  `json:"to_id"`
		Source    string `json:"source"`
		SwapClass string `json:"swap_class"`
	}
	if err := json.Unmarshal([]byte(rows[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Key != key || payload.ToID != 1 || payload.Source != "rollback" || payload.SwapClass != "hot" {
		t.Fatalf("rolled_back payload = %+v", payload)
	}
}

func assertCompactOutput(t *testing.T, stdout string, wantRemoved int) {
	t.Helper()
	var out configCompactMutation
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out.ID != "config" || out.Action != "compact" || out.Status != "compacted" || out.Removed != wantRemoved {
		t.Fatalf("compact output = %+v, want removed %d", out, wantRemoved)
	}
}

func assertHistoryAfterCompact(t *testing.T, stdout string) {
	t.Helper()
	var rows []struct {
		ID    int64   `json:"id"`
		Value *string `json:"value"`
	}
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != 3 || rows[0].Value == nil || *rows[0].Value != "2500" {
		t.Fatalf("history after compact = %+v", rows)
	}
}

func TestConfigRollbackAndCompact(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	root := t.TempDir()
	explicit := filepath.Join(dir, "exa.toml")
	writeStartup(t, explicit, root)
	const key = "guardrail.screen_timeout_ms"
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "set", key, "2500"), result{})
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "set", key, "3000"), result{})
	rolled := runConfigAt(t, binary, dir, explicit, "rollback", key, "1", "-o", "json")
	if rolled.code != wantOK {
		t.Fatalf("rollback = %+v", rolled)
	}
	assertRollbackMutation(t, rolled.stdout, key)
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "get", key), result{stdout: "2500\n"})
	assertRolledBackJournal(t, root, key)
	compacted := runConfigAt(t, binary, dir, explicit, "compact", "-o", "json")
	if compacted.code != wantOK {
		t.Fatalf("compact = %+v", compacted)
	}
	assertCompactOutput(t, compacted.stdout, 2)
	history := runConfigAt(t, binary, dir, explicit, "history", key, "-o", "json")
	if history.code != wantOK {
		t.Fatalf("history = %+v", history)
	}
	assertHistoryAfterCompact(t, history.stdout)
	missing := runConfigAt(t, binary, dir, explicit, "rollback", key, "999")
	expectConfigResult(t, missing, result{code: exitConfigKeyNotFound, stderr: configKeyNotFound + "\n"})
	recovered := runConfigAt(t, binary, dir, explicit, "compact", "--recover", "-o", "json")
	if recovered.code != wantOK {
		t.Fatalf("recover = %+v", recovered)
	}
}

func assertActorRefused(t *testing.T, err error, label string) {
	t.Helper()
	if configstore.KindOf(err) != configstore.ActorRefused {
		t.Fatalf("%s error = %v, want actor_refused", label, err)
	}
}

func TestMcpPrincipalRefusedConfigWrite(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writer, err := configstore.OpenWrite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	const key = "guardrail.screen_timeout_ms"
	value := schemas.Value{Kind: schemas.KindInt, Number: "2500"}
	client := leaf.ActorTypeMcpClient
	_, err = writer.Set(t.Context(), key, value, client, configstore.WriteOptions{})
	assertActorRefused(t, err, "mcp set")
	_, err = writer.Unset(t.Context(), key, client, configstore.WriteOptions{})
	assertActorRefused(t, err, "mcp unset")
	_, err = writer.Rollback(t.Context(), key, 1, client, configstore.WriteOptions{})
	assertActorRefused(t, err, "mcp rollback")
	assertActorRefused(t, writer.Lock(t.Context(), key, "managed", client), "mcp lock")
	assertActorRefused(t, writer.Unlock(t.Context(), key, client), "mcp unlock")
	assertActorRefused(t, writer.Block(t.Context(), "guardrail.*", "fixed", client), "mcp block")
	assertActorRefused(t, writer.Unblock(t.Context(), "guardrail.*", client), "mcp unblock")
	_, err = writer.Compact(t.Context(), client)
	assertActorRefused(t, err, "mcp compact")
	_, err = writer.CompactRecover(t.Context(), client)
	assertActorRefused(t, err, "mcp recover")
	_, err = configstore.RecoverConfig(t.Context(), root, client)
	assertActorRefused(t, err, "mcp recover config")
}

func runConfigOK(t *testing.T, binary, dir, explicit string, args ...string) result {
	t.Helper()
	got := runConfigAt(t, binary, dir, explicit, args...)
	if got.code != wantOK {
		t.Fatalf("config %v = %+v", args, got)
	}
	return got
}

func assertConfigMutation(t *testing.T, stdout, id, action, status string) {
	t.Helper()
	var mutation struct {
		ID     string `json:"id"`
		Action string `json:"action"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(stdout), &mutation); err != nil {
		t.Fatal(err)
	}
	if mutation.ID != id || mutation.Action != action || mutation.Status != status {
		t.Fatalf("mutation = %+v, want %s %s %s", mutation, id, action, status)
	}
}

func assertKeyLockedJournal(t *testing.T, root, key string) {
	t.Helper()
	rows := configJournalRows(t, root, "config.key_locked")
	if len(rows) != 1 || rows[0].Target != key {
		t.Fatalf("key_locked rows = %+v", rows)
	}
	var payload struct {
		Key      string  `json:"key"`
		LockedBy string  `json:"locked_by"`
		Reason   *string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(rows[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Key != key || payload.LockedBy != "cli" || payload.Reason == nil ||
		*payload.Reason != "managed" {
		t.Fatalf("key_locked payload = %+v", payload)
	}
}

func assertLockList(t *testing.T, stdout, key string) {
	t.Helper()
	var list []struct {
		Key      string  `json:"key"`
		LockedBy string  `json:"locked_by"`
		Reason   *string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(stdout), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Key != key || list[0].LockedBy != "cli" ||
		list[0].Reason == nil || *list[0].Reason != "managed" {
		t.Fatalf("lock list = %+v", list)
	}
}

func assertBlockList(t *testing.T, stdout, pattern string) {
	t.Helper()
	var list []struct {
		Pattern string  `json:"pattern"`
		Reason  *string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(stdout), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Pattern != pattern || list[0].Reason == nil ||
		*list[0].Reason != "fixed" {
		t.Fatalf("block list = %+v", list)
	}
}

func assertBlockChangedJournal(t *testing.T, root string) {
	t.Helper()
	rows := configJournalRows(t, root, "config.block.changed")
	if len(rows) != 2 || !strings.Contains(rows[1].Payload, `"action":"remove"`) {
		t.Fatalf("block changed rows = %+v", rows)
	}
}

func TestConfigLockAndBlockCommands(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	root := t.TempDir()
	explicit := filepath.Join(dir, "exa.toml")
	writeStartup(t, explicit, root)
	const key = "guardrail.screen_timeout_ms"
	locked := runConfigOK(t, binary, dir, explicit, "lock", "add", key, "--reason", "managed", "-o", "json")
	assertConfigMutation(t, locked.stdout, key, "add", "locked")
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "set", key, "2500"),
		result{code: wantInvalid, stderr: "config store error: key_locked\n"})
	assertKeyLockedJournal(t, root, key)
	locks := runConfigOK(t, binary, dir, explicit, "lock", "list", "-o", "json")
	assertLockList(t, locks.stdout, key)
	unlocked := runConfigOK(t, binary, dir, explicit, "lock", "remove", key, "-o", "json")
	assertConfigMutation(t, unlocked.stdout, key, "remove", "unlocked")
	unlockRows := configJournalRows(t, root, "config.key_unlocked")
	if len(unlockRows) != 1 || !strings.Contains(unlockRows[0].Payload, `"locked_by":"cli"`) {
		t.Fatalf("key_unlocked rows = %+v", unlockRows)
	}
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "set", key, "2500"), result{})
	blocked := runConfigOK(t, binary, dir, explicit, "block", "add", "guardrail.*", "--reason", "fixed",
		"-o", "json")
	assertConfigMutation(t, blocked.stdout, "guardrail.*", "add", "blocked")
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "set", key, "3000"),
		result{code: wantInvalid, stderr: "config store error: path_blocked\n"})
	blocks := runConfigOK(t, binary, dir, explicit, "block", "list", "-o", "json")
	assertBlockList(t, blocks.stdout, "guardrail.*")
	removed := runConfigOK(t, binary, dir, explicit, "block", "remove", "guardrail.*", "-o", "json")
	assertConfigMutation(t, removed.stdout, "guardrail.*", "remove", "removed")
	assertBlockChangedJournal(t, root)
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "set", key, "3000"), result{})
}

func adminFileDigest(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func adminStatusGeneration(t *testing.T, binary, configPath string) string {
	t.Helper()
	got := runExactl(t, binary, "daemon", "status", "--config", configPath, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("daemon status = %+v", got)
	}
	var status struct {
		ConfigGeneration *string `json:"config_generation"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &status); err != nil {
		t.Fatal(err)
	}
	if status.ConfigGeneration == nil {
		t.Fatalf("daemon status has no generation: %s", got.stdout)
	}
	return *status.ConfigGeneration
}

func TestBuiltBinarySetIsAppliedByDaemon(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the daemon runtime is Linux only")
	}
	binary := buildBinary(t)
	root := t.TempDir()
	configPath := filepath.Join(root, "exa.toml")
	writeConfigText(t, configPath, "[system]\nroot = \".\"\n[ai]\nprovider = \"mock\"\n"+
		"[ai.mock]\nstrategy = \"pattern\"\n[quality_gate]\nenabled = false\n"+
		"[planning]\ntools_enabled = false\n")
	started := runExactl(t, binary, "daemon", "start", "--config", configPath, "-o", "json")
	if started.code != wantOK {
		t.Fatalf("daemon start = %+v", started)
	}
	t.Cleanup(func() { stopAdminDaemon(binary, configPath) })
	tomlGeneration := adminFileDigest(t, configPath)
	if got := adminStatusGeneration(t, binary, configPath); got != tomlGeneration {
		t.Fatalf("initial daemon generation = %s, want TOML digest %s", got, tomlGeneration)
	}
	expectConfigResult(t, runConfigAt(t, binary, root, configPath,
		"set", "planning.tools_enabled", "true"), result{})
	reloaded := runExactl(t, binary, "config", "reload", "--config", configPath, "-o", "json")
	if reloaded.code != wantOK {
		t.Fatalf("config reload = %+v", reloaded)
	}
	var output configReloadOutput
	if err := json.Unmarshal([]byte(reloaded.stdout), &output); err != nil {
		t.Fatal(err)
	}
	if output.Event != "config.reload.applied" || output.Status != "applied" ||
		output.Generation == "" || output.Generation == tomlGeneration {
		t.Fatalf("reload output = %+v, want a generation that includes the override", output)
	}
	if got := adminStatusGeneration(t, binary, configPath); got != output.Generation {
		t.Fatalf("daemon generation = %s, want %s", got, output.Generation)
	}
	assertReloadGenerationJournaled(t, root, output.Generation)
	expectConfigResult(t, runConfigAt(t, binary, root, configPath, "get", "planning.tools_enabled"),
		result{stdout: "true\n"})
}

func stopAdminDaemon(binary, configPath string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, controllerBinary(binary),
		"daemon", "stop", "--config", configPath).Run()
}

func assertReloadGenerationJournaled(t *testing.T, root, generation string) {
	t.Helper()
	rows := configJournalRows(t, root, "config.reload.applied")
	if len(rows) == 0 {
		t.Fatal("no config.reload.applied rows")
	}
	for _, row := range rows {
		var payload struct {
			Generation string `json:"generation"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Generation == generation {
			return
		}
	}
	t.Fatalf("config.reload.applied rows = %+v, want generation %s", rows, generation)
}

func runConfigProcess(
	ctx context.Context, binary, dir, env string, args ...string,
) (result, error) {
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, controllerBinary(binary), append([]string{"config"}, args...)...)
	command.Dir = dir
	command.Env = append(os.Environ(), "EXA_CONFIG_PATH="+env)
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	code := wantOK
	if err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			return result{}, err
		}
		code = exit.ExitCode()
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}, nil
}

type concurrentConfigAttempt struct {
	value string
	got   result
	err   error
}

func runConcurrentConfigWrites(
	t *testing.T, binary, dir, explicit, key string, values []string,
) []concurrentConfigAttempt {
	t.Helper()
	ctx := t.Context()
	results := make(chan concurrentConfigAttempt, len(values))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, value := range values {
		wg.Add(1)
		go func(value string) {
			defer wg.Done()
			<-start
			got, err := runConfigProcess(ctx, binary, dir, explicit,
				"set", key, value, "--expected-head", "0", "-o", "json")
			results <- concurrentConfigAttempt{value: value, got: got, err: err}
		}(value)
	}
	close(start)
	wg.Wait()
	close(results)
	attempts := make([]concurrentConfigAttempt, 0, len(values))
	for item := range results {
		attempts = append(attempts, item)
	}
	return attempts
}

func TestConcurrentConfigWritesCheckExpectedHead(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	root := t.TempDir()
	explicit := filepath.Join(dir, "exa.toml")
	writeStartup(t, explicit, root)
	const key = "guardrail.screen_timeout_ms"
	attempts := runConcurrentConfigWrites(t, binary, dir, explicit, key, []string{"2500", "3000"})
	winner := checkConcurrentAttempts(t, attempts)
	assertConcurrentHistory(t, binary, dir, explicit, key, winner)
	assertConcurrentOverrides(t, root, key, winner)
	assertConcurrentGeneration(t, explicit, root, key, winner)
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "get", key),
		result{stdout: winner + "\n"})
}

func checkConcurrentAttempts(t *testing.T, attempts []concurrentConfigAttempt) string {
	t.Helper()
	winner := ""
	failures := 0
	for _, item := range attempts {
		if item.err != nil {
			t.Fatal(item.err)
		}
		if item.got.code == wantOK {
			winner = acceptConcurrentWinner(t, winner, item)
			continue
		}
		failures++
		assertConcurrentLoser(t, item.got)
	}
	if winner == "" || failures != 1 {
		t.Fatalf("winner = %q, failures = %d", winner, failures)
	}
	return winner
}

func acceptConcurrentWinner(t *testing.T, winner string, item concurrentConfigAttempt) string {
	t.Helper()
	if winner != "" {
		t.Fatalf("more than one expected-head writer succeeded: %+v", item.got)
	}
	if !strings.Contains(item.got.stdout, `"status": "set"`) {
		t.Fatalf("winner output = %+v", item.got)
	}
	return item.value
}

func assertConcurrentLoser(t *testing.T, got result) {
	t.Helper()
	if got.code != exitFailure || got.stderr != "config store error: config_head_moved\n" {
		t.Fatalf("loser output = %+v", got)
	}
}

func assertConcurrentHistory(t *testing.T, binary, dir, explicit, key, winner string) {
	t.Helper()
	history := runConfigAt(t, binary, dir, explicit, "history", key, "-o", "json")
	if history.code != wantOK {
		t.Fatalf("history = %+v", history)
	}
	rows := decodeConfigHistory(t, history.stdout)
	if len(rows) != 1 || rows[0].ID != 1 || rows[0].Value == nil || *rows[0].Value != winner ||
		rows[0].Source != "cli" || rows[0].SwapClass != "hot" {
		t.Fatalf("history rows = %+v, want one winner row", rows)
	}
}

func assertConcurrentOverrides(t *testing.T, root, key, winner string) {
	t.Helper()
	store, err := configstore.OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	overrides, err := store.Overrides(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(overrides) != 1 || overrides[0].Key != key || overrides[0].Value == nil ||
		*overrides[0].Value != winner {
		t.Fatalf("effective overrides = %+v, want %s=%s", overrides, key, winner)
	}
}

func assertConcurrentGeneration(t *testing.T, explicit, root, key, winner string) {
	t.Helper()
	startup, err := loadDaemonStartupConfigWithOverrides(
		t.Context(), explicit, l1.ConfigSourceExplicitFile, "trace", root, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(explicit)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	_, _ = digest.Write(raw)
	_, _ = digest.Write([]byte("\n"))
	_, _ = digest.Write([]byte(key + "=" + winner + "\n"))
	wantGeneration := hex.EncodeToString(digest.Sum(nil))
	if startup.Generation != wantGeneration {
		t.Fatalf("effective generation = %s, want %s", startup.Generation, wantGeneration)
	}
}

func TestBuiltBinaryUnsetIsAppliedByDaemon(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the daemon runtime is Linux only")
	}
	binary := buildBinary(t)
	root := t.TempDir()
	configPath := filepath.Join(root, "exa.toml")
	writeConfigText(t, configPath, "[system]\nroot = \".\"\n[ai]\nprovider = \"mock\"\n"+
		"[ai.mock]\nstrategy = \"pattern\"\n[quality_gate]\nenabled = false\n"+
		"[planning]\ntools_enabled = false\n")
	started := runExactl(t, binary, "daemon", "start", "--config", configPath, "-o", "json")
	if started.code != wantOK {
		t.Fatalf("daemon start = %+v", started)
	}
	t.Cleanup(func() { stopAdminDaemon(binary, configPath) })
	tomlGeneration := adminFileDigest(t, configPath)
	expectConfigResult(t, runConfigAt(t, binary, root, configPath,
		"set", "planning.tools_enabled", "true"), result{})
	expectConfigResult(t, runConfigAt(t, binary, root, configPath, "get", "planning.tools_enabled"),
		result{stdout: "true\n"})
	expectConfigResult(t, runConfigAt(t, binary, root, configPath,
		"unset", "planning.tools_enabled"), result{})
	expectConfigResult(t, runConfigAt(t, binary, root, configPath, "get", "planning.tools_enabled"),
		result{stdout: "false\n"})
	reloaded := runExactl(t, binary, "config", "reload", "--config", configPath, "-o", "json")
	if reloaded.code != wantOK {
		t.Fatalf("config reload = %+v", reloaded)
	}
	var output configReloadOutput
	if err := json.Unmarshal([]byte(reloaded.stdout), &output); err != nil {
		t.Fatal(err)
	}
	if output.Generation != tomlGeneration {
		t.Fatalf("reload generation = %s, want TOML-only generation %s", output.Generation, tomlGeneration)
	}
	if got := adminStatusGeneration(t, binary, configPath); got != tomlGeneration {
		t.Fatalf("daemon generation = %s, want %s", got, tomlGeneration)
	}
	if stopped := runExactl(t, binary, "daemon", "stop", "--config", configPath); stopped.code != wantOK {
		t.Fatalf("daemon stop = %+v", stopped)
	}
	restarted := runExactl(t, binary, "daemon", "start", "--config", configPath, "-o", "json")
	if restarted.code != wantOK {
		t.Fatalf("daemon restart = %+v", restarted)
	}
	if got := adminStatusGeneration(t, binary, configPath); got != tomlGeneration {
		t.Fatalf("restarted daemon generation = %s, want %s", got, tomlGeneration)
	}
	if stopped := runExactl(t, binary, "daemon", "stop", "--config", configPath); stopped.code != wantOK {
		t.Fatalf("restarted daemon stop = %+v", stopped)
	}
}

// TestDaemonStartNamesRefusedOverrides starts the daemon with values that an older version stored. The error
// names each key and no value, and `config unset` repairs the start.
func TestDaemonStartNamesRefusedOverrides(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the daemon runtime is Linux only")
	}
	binary, root := buildBinary(t), t.TempDir()
	configPath := filepath.Join(root, "exa.toml")
	writeConfigText(t, configPath, "[system]\nroot = \".\"\n[ai]\nprovider = \"mock\"\n"+
		"[ai.mock]\nstrategy = \"pattern\"\n[quality_gate]\nenabled = false\n"+
		"[planning]\ntools_enabled = false\n")
	keys := []string{"react.max_tokens", "react.tool_result_history_max_chars"}
	const want = "daemon error: not_a_number\ninvalid config value for react.max_tokens: not_a_number\n" +
		"invalid config value for react.tool_result_history_max_chars: not_a_number\n"
	for _, key := range keys {
		expectConfigResult(t, runConfigAt(t, binary, root, configPath, "set", key, "8192"), result{})
		configSQL(t, filepath.Join(root, ".exa", "config.db"),
			"UPDATE config_overrides SET value='8192.5' WHERE key='"+key+"'")
	}
	got := runExaix(t, binary, "daemon", "--config", configPath)
	if got.code != wantInvalid || !strings.HasSuffix(got.stderr, want) || strings.Contains(got.stderr, "8192.5") {
		t.Fatalf("daemon = %+v, want the end %q and no value", got, want)
	}
	for _, key := range keys {
		expectConfigResult(t, runConfigAt(t, binary, root, configPath, "unset", key), result{})
	}
	t.Cleanup(func() { stopAdminDaemon(binary, configPath) })
	if started := runExactl(t, binary, "daemon", "start", "--config", configPath); started.code != wantOK {
		t.Fatalf("daemon start after unset = %+v", started)
	}
}

type configParseCase struct {
	name   string
	input  string
	kind   schemas.ValueKind
	number string
	text   string
	truth  bool
	items  []string
}

func TestConfigSetMatchesKeptValueParsing(t *testing.T) {
	t.Parallel()
	cases := []configParseCase{
		{name: "json string", input: `"hello"`, kind: schemas.KindString, text: "hello"},
		{name: "json bool", input: "true", kind: schemas.KindBool, truth: true},
		{name: "json number", input: "2500", kind: schemas.KindInt, number: "2500"},
		{name: "decimal sign", input: "+2500", kind: schemas.KindInt, number: "2500"},
		{name: "exponent", input: "25.00e+2", kind: schemas.KindInt, number: "2500"},
		{name: "hex", input: "0x9C4", kind: schemas.KindInt, number: "2500"},
		{name: "binary", input: "0b101", kind: schemas.KindInt, number: "5"},
		{name: "octal", input: "0o10", kind: schemas.KindInt, number: "8"},
		{name: "infinity", input: "Infinity", kind: schemas.KindFloat, number: "Infinity"},
		{name: "empty", input: "", kind: schemas.KindInt, number: "0"},
		{name: "underscore", input: "2_500", kind: schemas.KindString, text: "2_500"},
		{name: "hex float", input: "0x9C4p0", kind: schemas.KindString, text: "0x9C4p0"},
		{name: "text", input: "bad", kind: schemas.KindString, text: "bad"},
		{name: "json array", input: `["a,b","c"]`, kind: schemas.KindList, items: []string{"a,b", "c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertConfigParseCase(t, tc)
		})
	}
}

func assertConfigParseCase(t *testing.T, tc configParseCase) {
	t.Helper()
	got := parseConfigValue(configSetWord, tc.input)
	if got.Kind != tc.kind || got.Number != tc.number || got.Text != tc.text || got.Bool != tc.truth {
		t.Fatalf("parseConfigValue(%q) = %+v, want kind %s number %q text %q bool %v",
			tc.input, got, tc.kind, tc.number, tc.text, tc.truth)
	}
	assertConfigParseItems(t, tc.input, got.Items, tc.items)
}

func assertConfigParseItems(t *testing.T, input string, got []schemas.Value, want []string) {
	t.Helper()
	if want == nil {
		return
	}
	if len(got) != len(want) {
		t.Fatalf("parseConfigValue(%q) items = %+v, want %v", input, got, want)
	}
	for index, item := range want {
		if got[index].Text != item {
			t.Fatalf("parseConfigValue(%q) item %d = %+v, want %q", input, index, got[index], item)
		}
	}
}

func TestConfigPatternKeysResolveAndWrite(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	configPath := filepath.Join(root, "exa.toml")
	writeConfigText(t, configPath, "[system]\nroot = \".\"\n[models.default]\nprovider = \"mock\"\n"+
		"model = \"old-model\"\n")
	expectConfigResult(t, runConfigAt(t, binary, root, configPath, "get", "paths.runtime", "-o", "json"),
		result{stdout: "{\n  \"path\": \"paths.runtime\",\n  \"value\": \"\",\n  \"profile\": null\n}\n"})
	expectConfigResult(t, runConfigAt(t, binary, root, configPath,
		"set", "paths.runtime", "alt-runtime"), result{})
	expectConfigResult(t, runConfigAt(t, binary, root, configPath,
		"set", "models.default.model", "new-model"), result{})
	expectConfigResult(t, runConfigAt(t, binary, root, configPath, "get", "paths.runtime"),
		result{stdout: "alt-runtime\n"})
	expectConfigResult(t, runConfigAt(t, binary, root, configPath, "get", "models.default.model"),
		result{stdout: "new-model\n"})
	startup, err := loadDaemonStartupConfigWithOverrides(
		t.Context(), configPath, l1.ConfigSourceExplicitFile, "trace", root, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if startup.Config.Paths.Runtime != "alt-runtime" {
		t.Fatalf("paths.runtime = %q, want alt-runtime", startup.Config.Paths.Runtime)
	}
	if startup.Config.Models["default"].Model != "new-model" {
		t.Fatalf("models.default.model = %q, want new-model", startup.Config.Models["default"].Model)
	}
	if startup.Generation == adminFileDigest(t, configPath) {
		t.Fatal("generation did not include concrete pattern overrides")
	}
}
