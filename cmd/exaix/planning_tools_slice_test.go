//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	toolsSliceTraceID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	toolsSliceBody    = "Implement the login page with tests."
)

func toolsSliceConfig(target, image string, toolsEnabled bool) string {
	config := portalPlanDaemonConfig(target, image)
	config = strings.Replace(config, "strategy = \"pattern\"",
		"strategy = \"recorded\"\nfixtures_dir = \"fixtures\"", 1)
	return config + fmt.Sprintf("tools_enabled = %t\n", toolsEnabled)
}

func writeToolsSliceFixture(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, mockFixturesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	response := `{"description":"Read docs.","steps":[{"step":1,"title":"One","description":"First."}]}`
	fixture := map[string]any{
		"promptHash":    "0000000000000000",
		"promptPreview": "",
		"response":      "<content>" + response + "</content>",
		"model":         "mock:test",
		"tokens":        map[string]any{"input": 10, "output": 5},
		"recordedAt":    "2026-12-16T00:00:00.000Z",
		"toolCalls": []map[string]any{{
			"id": "call_1", "name": "read_file", "input": map[string]any{"path": "README.md"},
		}},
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
	root := shortTempDir(t)
	target := filepath.Join(root, "portal-target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "README.md"), []byte("alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeToolsSliceFixture(t, root)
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
