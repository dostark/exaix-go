//go:build linux

package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

func TestLiveAdminCommands(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPortalPlanDaemon(t)
	defer d.stop()
	runLiveConfigAdmin(t, d)
	runLiveMemoryAdmin(t, d)
	runLiveCostReport(t, d)
}

func runLiveConfigAdmin(t *testing.T, d planDaemon) {
	t.Helper()
	const key = "guardrail.screen_timeout_ms"
	cursor := journalHeadRowID(t, d.journal)
	set := runExactl(t, d.binary, "config", "set", key, "2500", "--config", d.config)
	if set.code != wantOK || set.stderr != "" {
		t.Fatalf("config set = %+v", set)
	}
	waitForConfigEventSince(t, d, daemon.EventConfigReloadApplied, cursor)
	status := daemonStatusSnapshot(t, d)
	if status.ConfigGeneration == nil || *status.ConfigGeneration == configFileGeneration(t, d.config) {
		t.Fatalf("status generation = %v, want a generation with the override", status.ConfigGeneration)
	}
	assertLiveAppliedGeneration(t, d, *status.ConfigGeneration)
	expectLiveConfigGet(t, d, key, "2500\n")
	locked := runExactl(t, d.binary, "config", "lock", "add", key,
		"--reason", "admin flow", "--config", d.config, "-o", "json")
	if locked.code != wantOK || !strings.Contains(locked.stdout, `"status": "locked"`) {
		t.Fatalf("config lock add = %+v", locked)
	}
	refused := runExactl(t, d.binary, "config", "set", key, "3000", "--config", d.config)
	if refused.code != exitFailure || refused.stderr != "config store error: key_locked\n" {
		t.Fatalf("locked config set = %+v", refused)
	}
	expectLiveConfigGet(t, d, key, "2500\n")
	if unlocked := runExactl(t, d.binary, "config", "lock", "remove", key,
		"--config", d.config); unlocked.code != wantOK {
		t.Fatalf("config lock remove = %+v", unlocked)
	}
	if second := runExactl(t, d.binary, "config", "set", key, "3000",
		"--config", d.config); second.code != wantOK {
		t.Fatalf("second config set = %+v", second)
	}
	rolled := runExactl(t, d.binary, "config", "rollback", key, "1", "--config", d.config, "-o", "json")
	if rolled.code != wantOK || !strings.Contains(rolled.stdout, `"status": "rolled_back"`) {
		t.Fatalf("config rollback = %+v", rolled)
	}
	expectLiveConfigGet(t, d, key, "2500\n")
	if rows := configRowsWithAction(t, d, "config.rolled_back"); len(rows) != 1 {
		t.Fatalf("config.rolled_back rows = %+v, want one", rows)
	}
}

func assertLiveAppliedGeneration(t *testing.T, d planDaemon, generation string) {
	t.Helper()
	rows := configRowsWithAction(t, d, daemon.EventConfigReloadApplied)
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

func expectLiveConfigGet(t *testing.T, d planDaemon, key, want string) {
	t.Helper()
	got := runExactl(t, d.binary, "config", "get", key, "--config", d.config)
	if got.code != wantOK || got.stdout != want {
		t.Fatalf("config get %s = %+v, want %q", key, got, want)
	}
}

func runLiveMemoryAdmin(t *testing.T, d planDaemon) {
	t.Helper()
	copyMemoryTree(t, filepath.Join("..", "..", "internal", "platform", "memorystore", "testdata", "memory"),
		filepath.Join(d.root, "Memory"))
	rebuild := runExactl(t, d.binary, "memory", "rebuild-index", "--config", d.config, "-o", "json")
	if rebuild.code != wantOK || !strings.Contains(rebuild.stdout, `"status": "rebuilt"`) {
		t.Fatalf("memory rebuild = %+v", rebuild)
	}
	const learningID = "00000000-0000-4000-8000-000000000002"
	search := runExactl(t, d.binary, "memory", "search", "config", "--config", d.config, "-o", "json")
	if search.code != wantOK || !strings.Contains(search.stdout, learningID) {
		t.Fatalf("memory search before delete = %+v", search)
	}
	deleted := runExactl(t, d.binary, "memory", "delete", learningID,
		"--reason", "operator_requested", "--config", d.config, "-o", "json")
	if deleted.code != wantOK || !strings.Contains(deleted.stdout, `"status": "deleted"`) {
		t.Fatalf("memory delete = %+v", deleted)
	}
	after := runExactl(t, d.binary, "memory", "search", "config", "--config", d.config, "-o", "json")
	if after.code != wantOK || strings.Contains(after.stdout, learningID) {
		t.Fatalf("memory search after delete = %+v", after)
	}
	rows := configJournalRows(t, d.root, "memory.learning.deleted")
	if len(rows) != 1 || rows[0].Target != learningID ||
		!strings.Contains(rows[0].Payload, `"reason":"operator_requested"`) {
		t.Fatalf("memory.learning.deleted rows = %+v", rows)
	}
}

func runLiveCostReport(t *testing.T, d planDaemon) {
	t.Helper()
	const trace = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	created := createPortalRequest(t, d, "docs", trace, "Implement the login page with tests.")
	if created.code != wantOK {
		t.Fatalf("portal request create = %+v", created)
	}
	d.waitPlanned(t)
	usage := false
	for _, row := range traceRows(t, d, trace) {
		if row.ActionType == l0.CompatibleUsageRecorded {
			usage = true
		}
	}
	if !usage {
		t.Fatalf("trace rows lack usage: %+v", traceRows(t, d, trace))
	}
	report := runExactl(t, d.binary, "cost", "report", "--config", d.config)
	if report.code != wantOK || report.stderr != "" {
		t.Fatalf("cost report = %+v", report)
	}
	for _, want := range []string{"Timestamp", "bbbbbbbb", "docs", "unknown", "Total Cost:", "Total Tokens:"} {
		if !strings.Contains(report.stdout, want) {
			t.Fatalf("cost report lacks %q:\n%s", want, report.stdout)
		}
	}
}
