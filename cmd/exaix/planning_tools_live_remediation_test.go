//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	liveToolsEnvRouteTrace    = "77777777-7777-4777-8777-777777777777"
	liveToolsReloadTrace      = "88888888-8888-4888-8888-888888888888"
	liveToolsReloadSecond     = "99999999-9999-4999-8999-999999999999"
	liveToolsSuppressionTrace = "cccccccc-7777-4777-8777-777777777777"
	liveRemediationPrompt     = "Use read_file with path \"src/limits.ts\" in the portal " +
		"(the exact tool path is src/limits.ts). The first plan step must quote the exact value of " +
		"PLANNING_MARKER_LIMIT."
	liveRemediationSecondPrompt = "After the config reload, use read_file with path \"src/limits.ts\" " +
		"in the portal (the exact tool path is src/limits.ts). The first plan step must quote the exact " +
		"value of PLANNING_MARKER_LIMIT."
)

type liveEgressRow struct {
	ConfigGeneration string `json:"config_generation"`
	Model            string `json:"model"`
	DestinationID    string `json:"destination_id"`
	Classification   string `json:"classification"`
	Outcome          string `json:"outcome"`
}

func liveEgressRows(t *testing.T, d planDaemon, traceID string) []liveEgressRow {
	t.Helper()
	var out []liveEgressRow
	for _, row := range traceRows(t, d, traceID) {
		if row.ActionType != daemon.EventEgressAllowed {
			continue
		}
		var payload liveEgressRow
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatalf("decode egress row: %v", err)
		}
		out = append(out, payload)
	}
	return out
}

func liveDeepSeekPortalConfig(target, image, provider, model, ceiling string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["api.deepseek.com"]
[quality_gate]
enabled = false
[[portals]]
alias = "docs"
target_path = %q
[ai]
provider = %q
model = %q
[ai.compatible]
profile = "deepseek"
[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = %q
[planning]
image = %q
tools_enabled = true
max_tool_rounds = 2
max_tool_result_tokens = 2000
max_tool_calls_per_round = 1
[request_analysis]
enabled = false
`, target, provider, model, ceiling, image)
}

func requireLiveDeepSeek(t *testing.T) (image, key string) {
	t.Helper()
	image = liveCompletionImage(t)
	key = os.Getenv(credential.EnvDeepSeekAPIKey)
	if key == "" {
		t.Skip(credential.EnvDeepSeekAPIKey + " is unset")
	}
	return image, key
}

func writeLivePortalMarker(t *testing.T, root, role string) string {
	t.Helper()
	target := filepath.Join(root, "portal-target")
	if err := os.MkdirAll(filepath.Join(target, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"src/limits.ts", "portal/docs/src/limits.ts"} {
		full := filepath.Join(target, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		body := "export const PLANNING_MARKER_LIMIT = \"" + liveToolsMarker + "\";\n"
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLiveReadOnlyBlueprint(t, root, role)
	return target
}

func writeLiveReadOnlyBlueprint(t *testing.T, root, role string) {
	t.Helper()
	agents := filepath.Join(root, "Blueprints", "Agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	blueprint := fmt.Sprintf(`---
agent_role: %q
name: %q
model: ""
model_size: M
permitted_tools:
  - read_file
---

You are a planner. When reading a portal file, call read_file with path "src/limits.ts".
`, role, role)
	if err := os.WriteFile(filepath.Join(agents, role+".md"), []byte(blueprint), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Blueprints", "Skills"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func liveStateDigest(t *testing.T, d planDaemon, traceID string) string {
	t.Helper()
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType != "factory.run.state_changed" || row.TraceID != traceID {
			continue
		}
		var payload struct {
			State         string `json:"state"`
			ContentDigest string `json:"content_digest"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.State == string(leaf.RunStateAwaitingPlanApproval) {
			return payload.ContentDigest
		}
	}
	t.Fatalf("trace %s has no awaiting_plan_approval transition", traceID)
	return ""
}

func assertLivePlanHasMarker(t *testing.T, d planDaemon, traceID, requestID string) {
	t.Helper()
	digest := liveStateDigest(t, d, traceID)
	plan := readPlanObject(t, d, traceID, digest)
	if _, err := schemas.DecodePlan(plan, schemas.DefaultLimits()); err != nil {
		t.Fatalf("live plan does not decode: %v", err)
	}
	if view := d.planView(t, requestID); !strings.Contains(view, liveToolsMarker) {
		t.Fatalf("live plan view lacks the tool marker:\n%s", view)
	}
}

func assertLiveReadMarker(t *testing.T, rows []daemonActivityRow) {
	t.Helper()
	for _, payload := range liveToolsDynamicRows(t, rows) {
		tool, _ := payload["tool"].(string)
		summary, _ := payload["resultSummary"].(string)
		if tool == "read_file" && strings.Contains(summary, liveToolsMarker) {
			return
		}
	}
	t.Fatalf("live planning leg made no read_file row for the portal marker: %+v", liveToolsDynamicRows(t, rows))
}

func assertLiveKeyAbsent(t *testing.T, d planDaemon, key string) {
	t.Helper()
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if strings.Contains(row.Payload, key) {
			t.Fatalf("live DeepSeek key is in journal row %s", row.ActionType)
		}
	}
}

func waitLivePlannedSince(t *testing.T, d planDaemon, cursor int64) {
	t.Helper()
	got := runExactl(t, d.binary, "log", "wait", "--db", d.journal, "--event", daemon.EventRequestPlanned,
		"--since-rowid", strconv.FormatInt(cursor, 10), "--timeout", "120")
	if got.code != wantOK {
		for _, row := range readDaemonActivityRows(t, d.journal) {
			t.Logf("%s %s %s", row.TraceID, row.ActionType, row.Payload)
		}
		t.Fatalf("request.planned wait = %+v", got)
	}
}

func TestLivePlanningToolsEnvSelectedRoute(t *testing.T) {
	image, key := requireLiveDeepSeek(t)
	unsetSelectionEnv(t)
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderOpenAIChat))
	t.Setenv(l0.EnvLLMModel, "deepseek-v4-pro")
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	root := shortTempDir(t)
	target := writeLivePortalMarker(t, root, leaf.DefaultAgentRole)
	config := liveDeepSeekPortalConfig(target, image, string(leaf.ProviderMock), "deepseek-flash", "restricted")
	d := planDaemon{
		attemptDaemon: startAttemptDaemonConfig(t, binary, root, config),
		root:          root,
	}
	defer d.stop()
	got := runExactl(t, d.binary, "portal", "activate", "docs", "--config", d.config, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("portal activate = %+v", got)
	}
	cursor := journalHeadRowID(t, d.journal)
	created := d.createRequest(t, liveRemediationPrompt, leaf.DefaultAgentRole, "--portal", "docs",
		"--trace-id", liveToolsEnvRouteTrace)
	waitLivePlannedSince(t, d, cursor)
	rows := traceRows(t, d, liveToolsEnvRouteTrace)
	if skips := traceRowsForAction(rows, daemon.EventPlanningToolsSkipped); len(skips) != 0 {
		t.Fatalf("env-selected route skipped planning tools: %+v", skips)
	}
	assertLiveReadMarker(t, rows)
	assertLivePlanHasMarker(t, d, liveToolsEnvRouteTrace, created.RequestID)
	egress := liveEgressRows(t, d, liveToolsEnvRouteTrace)
	if len(egress) == 0 {
		t.Fatal("env-selected live route wrote no broker.egress.allowed row")
	}
	for _, row := range egress {
		if row.Model != "deepseek-v4-pro" || row.DestinationID != "deepseek" ||
			row.Classification != string(leaf.DataClassificationRestricted) || row.Outcome != "allowed" {
			t.Fatalf("env-selected egress row = %+v, want deepseek-v4-pro restricted allowed", row)
		}
	}
	assertLiveKeyAbsent(t, d, key)
	assertLiveJournalVerifies(t, d.attemptDaemon)
	t.Logf("receipt: provider=env-selected-openai-chat model=deepseek-v4-pro "+
		"image=%s trace=%s egress_rows=%d log_verify=ok",
		image, liveToolsEnvRouteTrace, len(egress))
}

//nolint:gocognit,gocyclo // The live reload test checks two requests, reload and both egress generations.
func TestLivePlanningToolsReloadKeepsStartupEgress(t *testing.T) {
	image, key := requireLiveDeepSeek(t)
	unsetSelectionEnv(t)
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	root := shortTempDir(t)
	target := writeLivePortalMarker(t, root, leaf.DefaultAgentRole)
	config := liveDeepSeekPortalConfig(target, image, string(leaf.ProviderOpenAIChat), "deepseek-v4-pro", "restricted")
	d := planDaemon{
		attemptDaemon: startAttemptDaemonConfig(t, binary, root, config),
		root:          root,
	}
	defer d.stop()
	got := runExactl(t, d.binary, "portal", "activate", "docs", "--config", d.config, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("portal activate = %+v", got)
	}
	cursor := journalHeadRowID(t, d.journal)
	first := d.createRequest(t, liveRemediationPrompt, leaf.DefaultAgentRole, "--portal", "docs",
		"--trace-id", liveToolsReloadTrace)
	waitLivePlannedSince(t, d, cursor)
	firstRows := traceRows(t, d, liveToolsReloadTrace)
	assertLiveReadMarker(t, firstRows)
	assertLivePlanHasMarker(t, d, liveToolsReloadTrace, first.RequestID)
	initialStatus := daemonStatusSnapshot(t, d)
	if initialStatus.ConfigGeneration == nil || *initialStatus.ConfigGeneration != configFileGeneration(t, d.config) {
		t.Fatalf("initial status generation = %v, want config file hash", initialStatus.ConfigGeneration)
	}
	for _, row := range liveEgressRows(t, d, liveToolsReloadTrace) {
		if row.ConfigGeneration != *initialStatus.ConfigGeneration {
			t.Fatalf("initial egress generation = %q, want %q", row.ConfigGeneration, *initialStatus.ConfigGeneration)
		}
	}

	updated := strings.Replace(config, `max_classification = "restricted"`, `max_classification = "internal"`, 1)
	if updated == config {
		t.Fatal("config did not contain the destination ceiling")
	}
	writeConfigText(t, d.config, updated)
	newGeneration := configFileGeneration(t, d.config)
	reloaded := runExactl(t, d.binary, "config", "reload", "--config", d.config, "-o", "json")
	if reloaded.code != wantOK {
		t.Fatalf("config reload = %+v", reloaded)
	}
	var reloadOutput configReloadOutput
	if err := json.Unmarshal([]byte(reloaded.stdout), &reloadOutput); err != nil {
		t.Fatalf("decode reload output: %v", err)
	}
	if reloadOutput.Event != daemon.EventConfigReloadApplied || reloadOutput.Generation != newGeneration {
		t.Fatalf("reload output = %+v, want generation %s", reloadOutput, newGeneration)
	}
	status := daemonStatusSnapshot(t, d)
	if status.ConfigGeneration == nil || *status.ConfigGeneration != newGeneration {
		t.Fatalf("status generation after reload = %v, want %s", status.ConfigGeneration, newGeneration)
	}

	cursor = journalHeadRowID(t, d.journal)
	second := d.createRequest(t, liveRemediationSecondPrompt, leaf.DefaultAgentRole, "--portal", "docs",
		"--trace-id", liveToolsReloadSecond)
	waitLivePlannedSince(t, d, cursor)
	secondRows := traceRows(t, d, liveToolsReloadSecond)
	if skips := traceRowsForAction(secondRows, daemon.EventPlanningToolsSkipped); len(skips) != 0 {
		t.Fatalf("reload split the gate decision: %+v", skips)
	}
	assertLiveReadMarker(t, secondRows)
	assertLivePlanHasMarker(t, d, liveToolsReloadSecond, second.RequestID)
	egress := liveEgressRows(t, d, liveToolsReloadSecond)
	if len(egress) == 0 {
		t.Fatal("post-reload live route wrote no broker.egress.allowed row")
	}
	for _, row := range egress {
		if row.ConfigGeneration != newGeneration {
			t.Fatalf("post-reload egress generation = %q, want active status generation %q",
				row.ConfigGeneration, newGeneration)
		}
		if row.Model != "deepseek-v4-pro" || row.DestinationID != "deepseek" ||
			row.Classification != string(leaf.DataClassificationRestricted) {
			t.Fatalf("post-reload egress row = %+v, want restricted deepseek route", row)
		}
	}
	assertLiveKeyAbsent(t, d, key)
	assertLiveJournalVerifies(t, d.attemptDaemon)
	t.Logf("receipt: provider=deepseek reload_ceiling=restricted->internal startup_ceiling=kept "+
		"image=%s traces=%s,%s egress_rows=%d active_generation=%s log_verify=ok",
		image, liveToolsReloadTrace, liveToolsReloadSecond, len(egress), newGeneration)
}

func writeLiveAblationBlueprint(t *testing.T, root string) {
	t.Helper()
	agents := filepath.Join(root, "Blueprints", "Agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	blueprint := fmt.Sprintf(`---
agent_role: %q
name: %q
model: ""
model_size: M
default_skills: [default-skill, kept-skill]
permitted_tools:
  - read_file
  - list_directory
  - search_files
  - patch_file
  - write_file
---

You are a planner.
`, leaf.DefaultAgentRole, leaf.DefaultAgentRole)
	if err := os.WriteFile(filepath.Join(agents, leaf.DefaultAgentRole+".md"),
		[]byte(blueprint), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"default-skill", "kept-skill"} {
		writeResolverSkill(t, filepath.Join(root, "Blueprints"), name, name, "")
	}
}

// TestLivePlanningToolsSkillSuppression drives the daemon process with EXA_EVAL_SUPPRESS_SKILLS in its real
// environment, runs one mock OCI attempt and checks the journaled skills.resolved payload.
func TestLivePlanningToolsSkillSuppression(t *testing.T) {
	image := liveCompletionImage(t)
	unsetSelectionEnv(t)
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	t.Setenv(evalSuppressSkillsEnv, "default-skill,ghost-skill")
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	root := shortTempDir(t)
	target := filepath.Join(root, "portal-target")
	if err := os.MkdirAll(filepath.Join(target, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "src", "limits.ts"),
		[]byte("export const PLANNING_MARKER_LIMIT = \""+liveToolsMarker+"\";\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeLiveAblationBlueprint(t, root)
	writeToolsSliceFixtureCalls(t, root, liveToolsFixtureCalls())
	d := planDaemon{
		attemptDaemon: startAttemptDaemonConfig(t, binary, root, liveToolsMockConfig(target, image)),
		root:          root,
	}
	defer d.stop()
	got := runExactl(t, d.binary, "portal", "activate", "docs", "--config", d.config, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("portal activate = %+v", got)
	}
	d.createRequest(t, toolsSliceBody, leaf.DefaultAgentRole, "--portal", "docs",
		"--trace-id", liveToolsSuppressionTrace)
	d.waitPlanned(t)
	rows := traceRows(t, d, liveToolsSuppressionTrace)
	assertLiveToolsTrace(t, rows, leaf.DefaultAgentRole)
	resolvedRows := traceRowsForAction(rows, daemon.EventSkillsResolved)
	if len(resolvedRows) != 1 {
		t.Fatalf("skills.resolved rows = %d, want 1", len(resolvedRows))
	}
	var payload struct {
		AgentRole          string   `json:"agent_role"`
		SkillIDs           []string `json:"skill_ids"`
		SkillCount         int      `json:"skill_count"`
		PinnedSkillIDs     []string `json:"pinned_skill_ids"`
		MatchedSkillIDs    []string `json:"matched_skill_ids"`
		DefaultSkillIDs    []string `json:"default_skill_ids"`
		SuppressedSkillIDs []string `json:"suppressed_skill_ids"`
	}
	if err := json.Unmarshal([]byte(resolvedRows[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.AgentRole != leaf.DefaultAgentRole || !slices.Equal(payload.SkillIDs, []string{"kept-skill"}) ||
		payload.SkillCount != 1 || len(payload.PinnedSkillIDs) != 0 || len(payload.MatchedSkillIDs) != 0 ||
		!slices.Equal(payload.DefaultSkillIDs, []string{"default-skill", "kept-skill"}) ||
		!slices.Equal(payload.SuppressedSkillIDs, []string{"default-skill"}) {
		t.Fatalf("skills.resolved payload = %+v, want only kept-skill and suppressed default-skill", payload)
	}
	assertLiveJournalVerifies(t, d.attemptDaemon)
	t.Logf("receipt: suppressed=default-skill missing=ghost-skill image=%s trace=%s log_verify=ok",
		image, liveToolsSuppressionTrace)
}
