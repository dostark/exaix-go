package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	writeStartup(t, explicit, root)
	const secret = "super-secret-token-value"
	got := runConfigAt(t, binary, dir, explicit, "set", "system.active_profile", secret)
	expectConfigResult(t, got, result{})
	if strings.Contains(got.stdout+got.stderr, secret) {
		t.Fatalf("command output leaked the secret: %+v", got)
	}
	rows := configJournalRows(t, root, configUpdatedAction)
	if len(rows) != 1 {
		t.Fatalf("config.updated rows = %+v, want one", rows)
	}
	if rows[0].Target != "system.active_profile" {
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
	if payload.Key != "system.active_profile" || payload.Source != "cli" ||
		payload.SwapClass != "restart" || payload.HistoryID != 1 {
		t.Fatalf("journal payload = %+v", payload)
	}
	// JSON output carries the mutation row.
	got = runConfigAt(t, binary, dir, explicit, "set", "system.active_profile", "other", "-o", "json")
	expectConfigResult(t, got, result{
		stdout: "{\n  \"id\": \"system.active_profile\",\n  \"action\": \"set\",\n  \"status\": \"set\"\n}\n",
	})
	// An invalid value is refused with the registry category.
	got = runConfigAt(t, binary, dir, explicit, "set", "guardrail.screen_timeout_ms", "5")
	expectConfigResult(t, got, result{code: wantInvalid, stderr: "config value error: out_of_range\n"})
	// A stale expected head is refused.
	got = runConfigAt(t, binary, dir, explicit, "set", "system.active_profile", "stale", "--expected-head", "0")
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
	if rows[1].Value == nil || *rows[1].Value != "2500" || rows[1].SwapClass != "restart" {
		t.Fatalf("history first row = %+v", rows[1])
	}
	expectConfigResult(t, runConfigAt(t, binary, dir, explicit, "get", "guardrail.screen_timeout_ms"),
		result{stdout: "10000\n"})
	journal := configJournalRows(t, root, configUpdatedAction)
	if len(journal) != 2 || !strings.Contains(journal[1].Payload, `"history_id":3`) {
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
	if payload.Key != key || payload.ToID != 1 || payload.Source != "rollback" || payload.SwapClass != "restart" {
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
	if len(rows) != 1 || rows[0].ID != 5 || rows[0].Value == nil || *rows[0].Value != "2500" {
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
	assertCompactOutput(t, compacted.stdout, 4)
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
