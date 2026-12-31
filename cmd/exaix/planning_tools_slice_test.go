//go:build linux

package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	toolsSliceTraceID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	toolsSliceBody    = "Implement the login page with tests."
)

const (
	compatibleRoundOneResponse = `{"model":"compat-fixture-v1","choices":[{"message":` +
		`{"role":"assistant","content":"Inspecting alpha first.",` +
		`"reasoning_content":"Need to inspect alpha.","tool_calls":[{"id":"call_native_1",` +
		`"type":"function","function":{"name":"read_file",` +
		`"arguments":"{\"path\":\"src/alpha.ts\"}"}}]},"finish_reason":"tool_calls"}],` +
		`"usage":{"prompt_tokens":50,"completion_tokens":15,"total_tokens":65}}`
	compatibleRoundFinalResponse = `{"model":"compat-fixture-v1","choices":[{"message":` +
		`{"role":"assistant","content":"{\"envelope\":{\"schema_version\":1,` +
		`\"outcome\":\"code_delivery\",\"summary\":\"Plan ready\",\"criteria\":[],` +
		`\"subtasks\":[{\"id\":\"s1\",\"tier\":\"workhorse\",\"owned_globs\":[],` +
		`\"goal\":\"Edit\"}]},\"plan\":{\"description\":\"Plan ready\",\"steps\":` +
		`[{\"step\":1,\"title\":\"Edit\",\"description\":\"Update alpha.\"}]}}"},` +
		`"finish_reason":"stop"}],"usage":{"prompt_tokens":110,"completion_tokens":28,"total_tokens":138}}`
)

func toolsSliceConfig(target, image string, toolsEnabled bool) string {
	config := portalPlanDaemonConfig(target, image)
	config = strings.Replace(config, "strategy = \"pattern\"",
		"strategy = \"recorded\"\nfixtures_dir = \"fixtures\"", 1)
	return config + fmt.Sprintf("tools_enabled = %t\n", toolsEnabled)
}

func writeToolsSliceFixtureCalls(t *testing.T, root string, calls []map[string]any) {
	t.Helper()
	dir := filepath.Join(root, mockFixturesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	response := surfaceAPlanReplyFromJSON(t,
		`{"description":"Read docs.","steps":[{"step":1,"title":"One","description":"First."}]}`)
	fixture := map[string]any{
		"promptHash":    "0000000000000000",
		"promptPreview": "",
		"response":      response,
		"model":         "mock:test",
		"tokens":        map[string]any{"input": 10, "output": 5},
		"recordedAt":    "2026-12-16T00:00:00.000Z",
		"toolCalls":     calls,
	}
	encoded, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "round.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

func startToolsSliceDaemon(t *testing.T, toolsEnabled bool) planDaemon {
	t.Helper()
	return startToolsSliceDaemonWith(t, toolsEnabled, map[string]string{
		"README.md": "alpha\n",
	}, []map[string]any{{
		"id": "call_1", "name": "read_file", "input": map[string]any{"path": "README.md"},
	}})
}

func startToolsSliceDaemonWith(
	t *testing.T, toolsEnabled bool, files map[string]string, calls []map[string]any,
) planDaemon {
	t.Helper()
	root := shortTempDir(t)
	target := filepath.Join(root, "portal-target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		full := filepath.Join(target, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeToolsSliceFixtureCalls(t, root, calls)
	return startActivatedPortalDaemon(t, root, toolsSliceConfig(target, planTestImage, toolsEnabled))
}

func createToolsSliceRequest(t *testing.T, d planDaemon) {
	t.Helper()
	got := createPortalRequest(t, d, "docs", toolsSliceTraceID, toolsSliceBody)
	if got.code != wantOK {
		t.Fatalf("portal request create = %+v", got)
	}
	d.waitPlanned(t)
}

func traceRows(t *testing.T, d planDaemon, traceID string) []daemonActivityRow {
	t.Helper()
	rows := []daemonActivityRow{}
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID == traceID {
			rows = append(rows, row)
		}
	}
	return rows
}

//nolint:gocyclo,gocognit // The built-daemon slice test checks the trace together.
func TestPlanningToolsSliceMockGrouped(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startToolsSliceDaemon(t, true)
	defer d.stop()
	createToolsSliceRequest(t, d)
	rows := traceRows(t, d, toolsSliceTraceID)
	seen := map[string]bool{}
	toolRow := false
	for _, row := range rows {
		seen[row.ActionType] = true
		if row.ActionType == "dynamic_tool_call" {
			var payload struct {
				Tool          string `json:"tool"`
				ResultSummary string `json:"resultSummary"`
				Phase         string `json:"phase"`
			}
			if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Tool == "read_file" && strings.Contains(payload.ResultSummary, "alpha") &&
				payload.Phase == "planning" {
				toolRow = true
			}
		}
	}
	for _, want := range []string{
		"dynamic_tool_call", "broker.portal.tools.allowed", "broker.portal.tools.completed",
		daemon.EventPlanningToolLoopCompleted, daemon.EventRequestPlanned,
	} {
		if !seen[want] {
			t.Fatalf("trace lacks %s: %v", want, seen)
		}
	}
	if !toolRow {
		t.Fatalf("dynamic_tool_call row did not carry the read result: %v", rows)
	}
	for _, row := range rows {
		if row.ActionType == daemon.EventAttemptStarted {
			var payload struct {
				Mode string `json:"mode"`
				Task string `json:"task"`
			}
			if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Task == daemon.AttemptTaskPlan && payload.Mode != "sandboxed" {
				t.Fatalf("plan attempt mode = %q, want sandboxed", payload.Mode)
			}
		}
		if row.ActionType == daemon.EventPlanningToolLoopCompleted {
			var payload struct {
				StopReason string `json:"stopReason"`
				Rounds     int    `json:"rounds"`
			}
			if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.StopReason == "" || payload.Rounds != 2 {
				t.Fatalf("completed payload = %+v", payload)
			}
		}
	}
	digest := stateDigest(t, d, toolsSliceTraceID)
	stored := readPlanObject(t, d, toolsSliceTraceID, digest)
	if _, err := schemas.DecodePlan(stored, schemas.DefaultLimits()); err != nil {
		t.Fatalf("stored plan does not decode: %v", err)
	}
}

//nolint:gocognit // The disabled slice test checks the trace together.
func TestPlanningToolsDisabledKeepsSingleCall(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startToolsSliceDaemon(t, false)
	defer d.stop()
	createToolsSliceRequest(t, d)
	rows := traceRows(t, d, toolsSliceTraceID)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.ActionType] = true
		if row.ActionType == "dynamic_tool_call" ||
			strings.HasPrefix(row.ActionType, "broker.portal.tools.") ||
			row.ActionType == daemon.EventPlanningToolLoopCompleted {
			t.Fatalf("disabled tools emitted %s", row.ActionType)
		}
	}
	if !seen[daemon.EventRequestPlanned] {
		t.Fatalf("trace lacks request.planned: %v", seen)
	}
	starts := 0
	for _, row := range rows {
		if row.ActionType == "llm.call.started" {
			starts++
		}
		if row.ActionType == daemon.EventAttemptStarted {
			var payload struct {
				Mode string `json:"mode"`
				Task string `json:"task"`
			}
			if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Task == daemon.AttemptTaskPlan && payload.Mode != "sandboxed" {
				t.Fatalf("plan attempt mode = %q, want sandboxed", payload.Mode)
			}
		}
	}
	if starts != 1 {
		t.Fatalf("planning calls = %d, want one single call", starts)
	}
	digest := stateDigest(t, d, toolsSliceTraceID)
	stored := readPlanObject(t, d, toolsSliceTraceID, digest)
	if _, err := schemas.DecodePlan(stored, schemas.DefaultLimits()); err != nil {
		t.Fatalf("stored plan does not decode: %v", err)
	}
}

func TestPlanningToolsSliceSearchThenRead(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	calls := []map[string]any{
		{"id": "call_search", "name": "search_text", "input": map[string]any{"pattern": "alpha", "path": "."}},
		{"id": "call_read", "name": "read_file", "input": map[string]any{"path": "src/alpha.ts"}},
	}
	d := startToolsSliceDaemonWith(t, true, map[string]string{
		"README.md":    "alpha\n",
		"src/alpha.ts": "export const alpha = 1;\n",
	}, calls)
	defer d.stop()
	createToolsSliceRequest(t, d)
	rows := traceRows(t, d, toolsSliceTraceID)
	var tools []string
	var summaries []string
	for _, row := range rows {
		if row.ActionType != "dynamic_tool_call" {
			continue
		}
		var payload struct {
			Tool          string `json:"tool"`
			ResultSummary string `json:"resultSummary"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		tools = append(tools, payload.Tool)
		summaries = append(summaries, payload.ResultSummary)
	}
	if len(tools) != 2 || tools[0] != "search_text" || tools[1] != "read_file" {
		t.Fatalf("dynamic tools = %v, want search_text then read_file", tools)
	}
	if !strings.Contains(summaries[0], "src/alpha.ts") {
		t.Fatalf("search result summary = %q, want returned path", summaries[0])
	}
	if !strings.Contains(summaries[1], "export const alpha = 1;") {
		t.Fatalf("read result summary = %q, want searched file content", summaries[1])
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.ActionType] = true
	}
	for _, want := range []string{
		"broker.portal.tools.allowed", "broker.portal.tools.completed",
		daemon.EventPlanningToolLoopCompleted, daemon.EventRequestPlanned,
	} {
		if !seen[want] {
			t.Fatalf("trace lacks %s: %v", want, seen)
		}
	}
	digest := stateDigest(t, d, toolsSliceTraceID)
	stored := readPlanObject(t, d, toolsSliceTraceID, digest)
	if _, err := schemas.DecodePlan(stored, schemas.DefaultLimits()); err != nil {
		t.Fatalf("stored plan does not decode: %v", err)
	}
}

func toolsSliceCompatibleConfig(origin, target, image string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[quality_gate]
enabled = false
[[portals]]
alias = "docs"
target_path = %q
[ai]
provider = "openai-chat"
[ai.compatible]
profile = "local-test"
endpoint = %q
allow_insecure_loopback = true
[[security.egress.destinations]]
id = "local-fixture"
origin = %q
purposes = ["generation"]
max_classification = "restricted"
[planning]
image = %q
tools_enabled = true
max_tool_rounds = 2
[request_analysis]
enabled = false
`, strings.TrimPrefix(origin, "http://"), target, origin+"/v1/chat/completions", origin, image)
}

type compatibleRoundServer struct {
	mu        sync.Mutex
	bodies    []string
	responses []string
	// before runs after the call is recorded and before its response is written.
	// Returning true ends the handler without a response.
	before func(index int, r *http.Request) bool
	// respond makes the response from the request body. An empty result selects the recorded response.
	respond func(index int, body string) string
}

func (s *compatibleRoundServer) handle(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
		r.Header.Get("Authorization") != "Bearer "+fixtureCompletionKey {
		t.Errorf("unexpected compatible request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, schemas.DefaultEgressMaxPayloadBytes+1))
	if err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	index := len(s.bodies)
	s.bodies = append(s.bodies, string(body))
	s.mu.Unlock()
	if s.before != nil && s.before(index, r) {
		return
	}
	if index >= len(s.responses) {
		t.Errorf("unexpected compatible call %d", index+1)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	response := s.responses[index]
	if s.respond != nil {
		response = cmp.Or(s.respond(index, string(body)), response)
	}
	_, _ = io.WriteString(w, response)
}

func (s *compatibleRoundServer) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func TestPlanningToolsSliceCompatibleLocalTest(t *testing.T) {
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	server := &compatibleRoundServer{responses: []string{
		compatibleRoundOneResponse, compatibleRoundFinalResponse,
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.handle(t, w, r)
	}))
	defer srv.Close()

	root := shortTempDir(t)
	target := filepath.Join(root, "portal-target")
	if err := os.MkdirAll(filepath.Join(target, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "src", "alpha.ts"),
		[]byte("export const alpha = 1;\nexport const beta = 2;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := startActivatedPortalDaemon(t, root,
		toolsSliceCompatibleConfig(srv.URL, target, planTestImage))
	defer d.stop()
	createToolsSliceRequest(t, d)
	bodies := server.recorded()
	if len(bodies) != 2 {
		t.Fatalf("compatible requests = %d, want 2", len(bodies))
	}
	recordedExpected := readCompatibleBodies(t, "testdata/planning_tools_local_test_bodies.json")
	if len(recordedExpected) != 2 {
		t.Fatalf("recorded bodies = %d, want 2", len(recordedExpected))
	}
	for i := range recordedExpected {
		if bodies[i] != recordedExpected[i] {
			t.Fatalf("compatible request %d differs from recorded body\n got: %s\nwant: %s",
				i+1, bodies[i], recordedExpected[i])
		}
	}
	rows := traceRows(t, d, toolsSliceTraceID)
	seen := map[string]bool{}
	egressAllowed := 0
	for _, row := range rows {
		seen[row.ActionType] = true
		if row.ActionType == daemon.EventEgressAllowed {
			egressAllowed++
		}
	}
	for _, want := range []string{
		"dynamic_tool_call", "broker.portal.tools.allowed", "broker.portal.tools.completed",
		daemon.EventPlanningToolLoopCompleted, daemon.EventRequestPlanned,
	} {
		if !seen[want] {
			t.Fatalf("trace lacks %s: %v", want, seen)
		}
	}
	if egressAllowed != 2 {
		t.Fatalf("egress allowed rows = %d, want one per round", egressAllowed)
	}
	digest := stateDigest(t, d, toolsSliceTraceID)
	stored := readPlanObject(t, d, toolsSliceTraceID, digest)
	if _, err := schemas.DecodePlan(stored, schemas.DefaultLimits()); err != nil {
		t.Fatalf("stored plan does not decode: %v", err)
	}
}

func readCompatibleBodies(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	if err := json.Unmarshal(data, &bodies); err != nil {
		t.Fatal(err)
	}
	return bodies
}
