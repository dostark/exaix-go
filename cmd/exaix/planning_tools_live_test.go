//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	liveToolsMarker          = "EXAIX_LIVE_MARKER_c9a41"
	liveToolsMockTrace       = "abababab-4444-4444-8444-444444444444"
	liveToolsMockSeniorTrace = "abababab-5555-4555-8555-555555555555"
	liveToolsDeepSeekTrace   = "abababab-6666-4666-8666-666666666666"
	liveToolsPrompt          = "Inspect src/limits.ts in the portal with read_file before planning. " +
		"The first plan step must quote the exact value of PLANNING_MARKER_LIMIT."
)

func liveToolsBlueprint(role string) string {
	return fmt.Sprintf(`---
agent_role: %q
name: %q
model: ""
model_size: M
permitted_tools:
  - read_file
  - list_directory
  - search_files
  - patch_file
  - write_file
---

You are a planner.
`, role, role)
}

func writeLiveToolsBlueprint(t *testing.T, root, role string) {
	t.Helper()
	agents := filepath.Join(root, "Blueprints", "Agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, role+".md"), []byte(liveToolsBlueprint(role)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Blueprints", "Skills"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func liveToolsMockConfig(target, image string) string {
	config := portalPlanDaemonConfig(target, image)
	config = strings.Replace(config, "strategy = \"pattern\"",
		"strategy = \"recorded\"\nfixtures_dir = \"fixtures\"", 1)
	return config + "tools_enabled = true\nmax_tool_rounds = 2\nmax_tool_calls_per_round = 4\n" +
		"[request_analysis]\nenabled = false\n"
}

func liveToolsFixtureCalls() []map[string]any {
	return []map[string]any{
		{"id": "read_limits", "name": "read_file", "input": map[string]any{"path": "src/limits.ts"}},
		{"id": "write_denied", "name": "write_file", "input": map[string]any{"path": "owned.txt", "content": "x"}},
		{"id": "patch_denied", "name": "patch_file", "input": map[string]any{"path": "owned.txt"}},
		{"id": "fetch_denied", "name": "fetch_url", "input": map[string]any{"url": "https://example.com"}},
	}
}

func traceRowsForAction(rows []daemonActivityRow, action string) []daemonActivityRow {
	out := []daemonActivityRow{}
	for _, row := range rows {
		if row.ActionType == action {
			out = append(out, row)
		}
	}
	return out
}

func liveToolsDynamicRows(t *testing.T, rows []daemonActivityRow) []map[string]any {
	t.Helper()
	out := make([]map[string]any, 0, len(rows))
	for _, row := range traceRowsForAction(rows, "dynamic_tool_call") {
		var payload map[string]any
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, payload)
	}
	return out
}

//nolint:gocognit,gocyclo // The live mock trace check verifies rows, refusals and rounds together.
func assertLiveToolsTrace(t *testing.T, rows []daemonActivityRow, role string) {
	t.Helper()
	skips := traceRowsForAction(rows, daemon.EventPlanningToolsSkipped)
	if len(skips) != 0 {
		t.Fatalf("%s skipped planning tools: %v", role, skips)
	}
	dynamics := liveToolsDynamicRows(t, rows)
	if len(dynamics) != 4 {
		t.Fatalf("%s dynamic rows = %d, want 4: %+v", role, len(dynamics), dynamics)
	}
	seen := map[string]bool{}
	for _, payload := range dynamics {
		tool, _ := payload["tool"].(string)
		summary, _ := payload["resultSummary"].(string)
		switch tool {
		case "read_file":
			if strings.Contains(summary, liveToolsMarker) {
				seen["read"] = true
			}
		default:
			if strings.Contains(summary, "is not in the planning catalog") {
				seen[tool] = true
			}
		}
	}
	for _, want := range []string{"read", "write_file", "patch_file", "fetch_url"} {
		if !seen[want] {
			t.Fatalf("%s dynamic rows lack %s: %+v", role, want, dynamics)
		}
	}
	completed := traceRowsForAction(rows, daemon.EventPlanningToolLoopCompleted)
	if len(completed) != 1 {
		t.Fatalf("%s planning.tools.completed rows = %d, want 1", role, len(completed))
	}
	var completedPayload struct {
		StopReason string `json:"stopReason"`
		Rounds     int    `json:"rounds"`
	}
	if err := json.Unmarshal([]byte(completed[0].Payload), &completedPayload); err != nil {
		t.Fatal(err)
	}
	if completedPayload.StopReason == "" || completedPayload.Rounds != 2 {
		t.Fatalf("%s completed payload = %+v, want stopReason and 2 rounds", role, completedPayload)
	}
	for _, action := range []string{"broker.portal.tools.allowed", "broker.portal.tools.completed"} {
		if len(traceRowsForAction(rows, action)) != 1 {
			t.Fatalf("%s %s rows = %d, want 1", role, action, len(traceRowsForAction(rows, action)))
		}
	}
	if got := len(traceRowsForAction(rows, l0.CompatibleCallStarted)); got != 2 {
		t.Fatalf("%s llm.call.started rows = %d, want 2 mock rounds", role, got)
	}
	if got := len(traceRowsForAction(rows, daemon.EventEgressAllowed)); got != 0 {
		t.Fatalf("%s egress permits = %d, want 0 on the mock route", role, got)
	}
	if got := len(traceRowsForAction(rows, daemon.EventRequestPlanned)); got != 1 {
		t.Fatalf("%s request.planned rows = %d, want 1", role, got)
	}
	for _, row := range traceRowsForAction(rows, daemon.EventPlanningToolsUnported) {
		var payload struct {
			Tools []string `json:"tools"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		for _, name := range payload.Tools {
			if name == "write_file" || name == "patch_file" || name == "fetch_url" {
				t.Fatalf("%s unported row offered a write or network tool: %v", role, payload.Tools)
			}
		}
	}
}

func TestLivePlanningToolsMockInRealOCI(t *testing.T) {
	image := liveCompletionImage(t)
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	for _, tc := range []struct {
		role    string
		traceID string
	}{
		{role: "default", traceID: liveToolsMockTrace},
		{role: "senior-coder", traceID: liveToolsMockSeniorTrace},
	} {
		t.Run(tc.role, func(t *testing.T) {
			root := shortTempDir(t)
			target := filepath.Join(root, "portal-target")
			if err := os.MkdirAll(filepath.Join(target, "src"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "src", "limits.ts"),
				[]byte("export const PLANNING_MARKER_LIMIT = \""+liveToolsMarker+"\";\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			writeLiveToolsBlueprint(t, root, tc.role)
			writeToolsSliceFixtureCalls(t, root, liveToolsFixtureCalls())
			d := planDaemon{
				attemptDaemon: startAttemptDaemonConfig(t, binary, root, liveToolsMockConfig(target, image)),
				root:          root,
			}
			defer d.stop()
			got := runExactl(t, d.binary, "portal", "activate", "docs",
				"--config", d.config, "-o", "json")
			if got.code != wantOK {
				t.Fatalf("portal activate = %+v", got)
			}
			created := d.createRequest(t, toolsSliceBody, tc.role, "--portal", "docs", "--trace-id", tc.traceID)
			d.waitPlanned(t)
			rows := traceRows(t, d, tc.traceID)
			assertLiveToolsTrace(t, rows, tc.role)
			view := d.planView(t, created.RequestID)
			if !strings.Contains(view, "agent_role: "+tc.role) {
				t.Fatalf("%s plan view lacks the role:\n%s", tc.role, view)
			}
			assertLiveJournalVerifies(t, d.attemptDaemon)
			t.Logf("receipt: role=%s image=%s trace=%s dynamic_rows=%d log_verify=ok",
				tc.role, image, tc.traceID, len(liveToolsDynamicRows(t, rows)))
		})
	}
}

func TestLivePlanningToolsDeepSeek(t *testing.T) {
	image := liveCompletionImage(t)
	key := os.Getenv(credential.EnvDeepSeekAPIKey)
	if key == "" {
		t.Skip(credential.EnvDeepSeekAPIKey + " is unset")
	}
	unsetSelectionEnv(t)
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
	writeLiveReadOnlyBlueprint(t, root, leaf.DefaultAgentRole)
	config := fmt.Sprintf(`[system]
root = "."
allow_net = ["api.deepseek.com"]
[quality_gate]
enabled = false
[[portals]]
alias = "docs"
target_path = %q
[ai]
provider = "openai-chat"
model = "deepseek-v4-pro"
[ai.compatible]
profile = "deepseek"
[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"
[planning]
image = %q
tools_enabled = true
max_tool_rounds = 4
max_tool_result_tokens = 2000
max_tool_calls_per_round = 1
[request_analysis]
enabled = false
`, target, image)
	d := planDaemon{
		attemptDaemon: startAttemptDaemonConfig(t, binary, root, config),
		root:          root,
	}
	defer d.stop()
	got := runExactl(t, d.binary, "portal", "activate", "docs", "--config", d.config, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("portal activate = %+v", got)
	}
	created := d.createRequest(t, liveRemediationPrompt, leaf.DefaultAgentRole, "--portal", "docs",
		"--trace-id", liveToolsDeepSeekTrace)
	waitLivePlannedSince(t, d, 0)
	rows := traceRows(t, d, liveToolsDeepSeekTrace)
	dynamics := liveToolsDynamicRows(t, rows)
	foundTool := false
	for _, payload := range dynamics {
		tool, _ := payload["tool"].(string)
		summary, _ := payload["resultSummary"].(string)
		if tool == "read_file" && strings.Contains(summary, liveToolsMarker) {
			foundTool = true
		}
	}
	if !foundTool {
		t.Fatalf("live DeepSeek planning leg made no read_file row for the portal marker: %+v", dynamics)
	}
	digest := stateDigest(t, d, liveToolsDeepSeekTrace)
	plan := readPlanObject(t, d, liveToolsDeepSeekTrace, digest)
	if _, err := schemas.DecodePlan(plan, schemas.DefaultLimits()); err != nil {
		t.Fatalf("live DeepSeek plan does not decode: %v", err)
	}
	view := d.planView(t, created.RequestID)
	if !strings.Contains(view, liveToolsMarker) {
		t.Fatalf("live DeepSeek plan view lacks the tool marker:\n%s", view)
	}
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if strings.Contains(row.Payload, key) {
			t.Fatalf("live DeepSeek key is in journal row %s", row.ActionType)
		}
	}
	assertLiveJournalVerifies(t, d.attemptDaemon)
	t.Logf("receipt: provider=deepseek image=%s trace=%s dynamic_rows=%d log_verify=ok",
		image, liveToolsDeepSeekTrace, len(dynamics))
}

func writeLiveMemorySearchBlueprint(t *testing.T, root, role string) {
	t.Helper()
	agents := filepath.Join(root, "Blueprints", "Agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf(`---
agent_role: %q
name: %q
model: ""
model_size: M
permitted_tools:
  - search_memory
---

You are a planner.
`, role, role)
	if err := os.WriteFile(filepath.Join(agents, role+".md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Blueprints", "Skills"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestLivePlanningSearchMemoryUsesStore(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	root := shortTempDir(t)
	target := filepath.Join(root, "portal-target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	writeLiveMemorySearchBlueprint(t, root, leaf.DefaultAgentRole)
	copyMemoryTree(t, filepath.Join("..", "..", "internal", "platform", "memorystore", "testdata", "memory"),
		filepath.Join(root, "Memory"))
	call := map[string]any{
		"id": "call_memory", "name": "search_memory",
		"input": map[string]any{"query": "config", "limit": 3},
	}
	writeToolsSliceFixtureCalls(t, root, []map[string]any{call})
	binary := buildFakeOCIBinary(t)
	dir := filepath.Dir(binary)
	for name, data := range map[string]string{
		fakePodmanName: fakePodmanScript, "run-plan-agent": fakePlanAgent,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	config := toolsSliceConfig(target, planTestImage, true)
	ensurePortalGitRepo(t, config)
	d := planDaemon{
		attemptDaemon: startAttemptDaemonConfig(t, binary, root, config),
		root:          root,
	}
	defer d.stop()
	activated := runExactl(t, d.binary, "portal", "activate", "docs", "--config", d.config, "-o", "json")
	if activated.code != wantOK {
		t.Fatalf("portal activate = %+v", activated)
	}
	rebuild := runExactl(t, d.binary, "memory", "rebuild-index", "--config", d.config, "-o", "json")
	if rebuild.code != wantOK {
		t.Fatalf("memory rebuild = %+v", rebuild)
	}
	const trace = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	created := createPortalRequest(t, d, "docs", trace, toolsSliceBody)
	if created.code != wantOK {
		t.Fatalf("portal request create = %+v", created)
	}
	d.waitPlanned(t)
	rows := traceRows(t, d, trace)
	if !traceHasSearchMemoryResult(rows) {
		t.Fatalf("trace lacks search_memory result with real store hit: %+v", rows)
	}
	for _, action := range []string{"broker.portal.tools.allowed", "broker.portal.tools.completed"} {
		if len(traceRowsForAction(rows, action)) != 0 {
			t.Fatalf("trace has %s rows for a memory-only tool call", action)
		}
	}
}

func traceHasSearchMemoryResult(rows []daemonActivityRow) bool {
	for _, row := range rows {
		if row.ActionType != "dynamic_tool_call" {
			continue
		}
		var payload struct {
			Tool          string `json:"tool"`
			ResultSummary string `json:"resultSummary"`
			Phase         string `json:"phase"`
		}
		if json.Unmarshal([]byte(row.Payload), &payload) != nil {
			continue
		}
		if payload.Tool == "search_memory" && payload.Phase == "planning" &&
			strings.Contains(payload.ResultSummary, "Config shape") &&
			strings.Contains(payload.ResultSummary, "content_trust") {
			return true
		}
	}
	return false
}
