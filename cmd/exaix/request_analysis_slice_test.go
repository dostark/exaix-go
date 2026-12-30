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
)

const (
	analysisSliceSimpleBody = "Implement the login page with tests."
	analysisSliceLowScore   = "Phase 1: maybe fix the thing? It should work? Could add tests?"
)

func requestAnalysisModeConfig(mode string) string {
	return planDaemonConfig(planTestImage) + fmt.Sprintf(
		"[request_analysis]\nenabled = true\nmode = %q\n", mode,
	)
}

func recordedAnalysisMockConfig(strict bool) string {
	replacement := fmt.Sprintf(
		"strategy = \"recorded\"\nfixtures_dir = \"fixtures\"\nstrict = %t", strict,
	)
	return strings.Replace(planDaemonConfig(planTestImage), "strategy = \"pattern\"", replacement, 1)
}

func patternAnalysisMockConfig() string {
	return planDaemonConfig(planTestImage)
}

func scriptedAnalysisMockConfig() string {
	return strings.Replace(planDaemonConfig(planTestImage),
		"strategy = \"pattern\"", "strategy = \"scripted\"", 1)
}

func disabledAnalysisConfig(base string) string {
	return base + "[request_analysis]\nenabled = false\n"
}

func writeAnalysisPlanFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	response := surfaceAPlanReplyFromJSON(t,
		`{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}`)
	fixture := map[string]any{
		"promptHash":    "0000000000000000",
		"promptPreview": "",
		"response":      response,
		"model":         "mock:test",
		"tokens":        map[string]any{"input": 10, "output": 5},
		"recordedAt":    "2026-12-16T00:00:00.000Z",
	}
	encoded, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plan.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitForAnalysisEvent(t *testing.T, d planDaemon) {
	t.Helper()
	got := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", daemon.EventRequestAnalyzed, "--since-rowid", "0", "--timeout", "30")
	if got.code != wantOK {
		t.Fatalf("request.analyzed wait = %+v", got)
	}
}

func waitForRequestEvent(t *testing.T, d planDaemon, event string) {
	t.Helper()
	got := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", event, "--since-rowid", "0", "--timeout", "30")
	if got.code != wantOK {
		t.Fatalf("%s wait = %+v", event, got)
	}
}

type analysisEventPayload struct {
	Mode               string  `json:"mode"`
	Complexity         string  `json:"complexity"`
	TaskType           string  `json:"taskType"`
	ActionabilityScore int     `json:"actionabilityScore"`
	DurationMs         float64 `json:"durationMs"`
	RequestLength      int     `json:"requestLength"`
}

func analysisRowsInTrace(
	t *testing.T, d planDaemon, traceID string,
) (payloads []analysisEventPayload, skipped, started int) {
	t.Helper()
	payloads = []analysisEventPayload{}
	for _, row := range traceRows(t, d, traceID) {
		switch row.ActionType {
		case daemon.EventRequestAnalyzed:
			var payload analysisEventPayload
			if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
				t.Fatal(err)
			}
			payloads = append(payloads, payload)
		case "request.analysis.skipped":
			skipped++
		case "llm.call.started":
			started++
		}
	}
	return payloads, skipped, started
}

func analysisSlotBody(t *testing.T, d planDaemon, traceID string) []byte {
	t.Helper()
	descriptorPath := filepath.Join(d.root, ".exa", "runs", strings.ToLower(traceID),
		"slots", "request", "analysis")
	raw, err := os.ReadFile(descriptorPath)
	if err != nil {
		t.Fatal(err)
	}
	var descriptor struct {
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		t.Fatal(err)
	}
	return readPlanObject(t, d, traceID, descriptor.Digest)
}

func TestRequestAnalysisSliceEachMode(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	for _, mode := range []string{"heuristic", "llm", "hybrid"} {
		t.Run(mode, func(t *testing.T) {
			d := startPlanDaemonConfig(t, shortTempDir(t), requestAnalysisModeConfig(mode))
			defer d.stop()
			created := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole)
			waitForAnalysisEvent(t, d)
			d.waitPlanned(t)
			payloads, skipped, _ := analysisRowsInTrace(t, d, created.TraceID)
			if len(payloads) != 1 || payloads[0].Mode != mode {
				t.Fatalf("request.analyzed rows = %+v, want one mode %s", payloads, mode)
			}
			if skipped != 0 {
				t.Fatal("request.analysis.skipped was still journaled")
			}
			raw := analysisSlotBody(t, d, created.TraceID)
			var slot struct {
				Metadata struct {
					Mode       string `json:"mode"`
					AnalyzedAt string `json:"analyzedAt"`
				} `json:"metadata"`
			}
			if err := json.Unmarshal(raw, &slot); err != nil {
				t.Fatal(err)
			}
			if slot.Metadata.Mode != mode || slot.Metadata.AnalyzedAt == "" {
				t.Fatalf("analysis slot metadata = %+v, want mode %s and an analyzedAt stamp", slot.Metadata, mode)
			}
		})
	}
}

//nolint:gocognit,gocyclo // The default-config test runs the recorded, pattern and scripted mock strategies.
func TestRequestAnalysisDefaultConfigKeepsPlanFixtures(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))

	run := func(t *testing.T, config string, fixture, waitPlan bool) (planDaemon, string, []byte) {
		t.Helper()
		root := shortTempDir(t)
		if fixture {
			writeAnalysisPlanFixture(t, filepath.Join(root, "fixtures"))
		}
		d := startPlanDaemonConfig(t, root, config)
		t.Cleanup(d.stop)
		created := d.createRequest(t, analysisSliceLowScore, leaf.DefaultAgentRole)
		if waitPlan {
			d.waitPlanned(t)
			digest := stateDigest(t, d, created.TraceID)
			return d, created.TraceID, readPlanObject(t, d, created.TraceID, digest)
		}
		return d, created.TraceID, nil
	}

	assertFallbackRun := func(t *testing.T, traceID string, d planDaemon, plan []byte) {
		t.Helper()
		waitForAnalysisEvent(t, d)
		payloads, skipped, started := analysisRowsInTrace(t, d, traceID)
		if len(payloads) != 1 || payloads[0].Mode != "llm" ||
			payloads[0].ActionabilityScore != 0 || payloads[0].TaskType != "unknown" {
			t.Fatalf("request.analyzed rows = %+v, want the empty LLM fallback", payloads)
		}
		if skipped != 0 {
			t.Fatal("request.analysis.skipped was still journaled")
		}
		if started != 2 {
			t.Fatalf("llm.call.started rows = %d, want the analysis and plan calls only", started)
		}
		raw := analysisSlotBody(t, d, traceID)
		var slot struct {
			ActionabilityScore int    `json:"actionabilityScore"`
			TaskType           string `json:"taskType"`
			Metadata           struct {
				Mode string `json:"mode"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(raw, &slot); err != nil {
			t.Fatal(err)
		}
		if slot.ActionabilityScore != 0 || slot.TaskType != "unknown" || slot.Metadata.Mode != "llm" {
			t.Fatalf("analysis slot = %+v, want the empty LLM fallback", slot)
		}
		if plan == nil {
			t.Fatal("analysis-enabled plan fixture did not publish a plan")
		}
	}

	t.Run("recorded not strict", func(t *testing.T) {
		config := recordedAnalysisMockConfig(false)
		disabledD, disabledTrace, disabledPlan := run(t, disabledAnalysisConfig(config), true, true)
		disabledPayloads, _, _ := analysisRowsInTrace(t, disabledD, disabledTrace)
		if len(disabledPayloads) != 0 {
			t.Fatalf("disabled analysis journaled %+v", disabledPayloads)
		}
		enabledD, enabledTrace, enabledPlan := run(t, config, true, true)
		assertFallbackRun(t, enabledTrace, enabledD, enabledPlan)
		if string(enabledPlan) != string(disabledPlan) {
			t.Fatalf("analysis changed the plan: got %s, want %s", enabledPlan, disabledPlan)
		}
	})

	t.Run("recorded strict", func(t *testing.T) {
		config := recordedAnalysisMockConfig(true)
		_, _, disabledPlan := run(t, disabledAnalysisConfig(config), true, true)
		enabledD, enabledTrace, enabledPlan := run(t, config, true, true)
		assertFallbackRun(t, enabledTrace, enabledD, enabledPlan)
		if string(enabledPlan) != string(disabledPlan) {
			t.Fatalf("analysis changed the plan: got %s, want %s", enabledPlan, disabledPlan)
		}
	})

	t.Run("pattern", func(t *testing.T) {
		config := patternAnalysisMockConfig()
		_, _, disabledPlan := run(t, disabledAnalysisConfig(config), false, true)
		enabledD, enabledTrace, enabledPlan := run(t, config, false, true)
		assertFallbackRun(t, enabledTrace, enabledD, enabledPlan)
		if string(enabledPlan) != string(disabledPlan) {
			t.Fatalf("analysis changed the plan: got %s, want %s", enabledPlan, disabledPlan)
		}
	})

	t.Run("scripted", func(t *testing.T) {
		config := scriptedAnalysisMockConfig()
		d, traceID, _ := run(t, config, false, false)
		waitForRequestEvent(t, d, daemon.EventRequestFailed)
		payloads, skipped, started := analysisRowsInTrace(t, d, traceID)
		if len(payloads) != 1 || payloads[0].Mode != "llm" ||
			payloads[0].ActionabilityScore != 0 || payloads[0].TaskType != "unknown" {
			t.Fatalf("request.analyzed rows = %+v, want the empty LLM fallback", payloads)
		}
		if skipped != 0 {
			t.Fatal("request.analysis.skipped was still journaled")
		}
		if started != 4 {
			t.Fatalf("llm.call.started rows = %d, want one analysis and three plan calls without a reviewer", started)
		}
		// The built-in scripted mock cycles one fixed response; the first call belongs to analysis,
		// and the following plan calls consume the next responses without a reviewer call.
	})
}

func assertSingleAnalysisMode(
	t *testing.T, d planDaemon, traceID string, want leaf.AnalysisMode,
) {
	t.Helper()
	payloads, skipped, _ := analysisRowsInTrace(t, d, traceID)
	if len(payloads) != 1 || payloads[0].Mode != string(want) {
		t.Fatalf("request.analyzed rows = %+v, want one mode %s", payloads, want)
	}
	if skipped != 0 {
		t.Fatal("request.analysis.skipped was still journaled")
	}
}

func TestRequestAnalyzeFlagEachPath(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	t.Run("non-portal heuristic", func(t *testing.T) {
		d := startPlanDaemonConfig(t, shortTempDir(t),
			disabledAnalysisConfig(planDaemonConfig(planTestImage)))
		defer d.stop()
		created := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole, "--analyze")
		waitForAnalysisEvent(t, d)
		d.waitPlanned(t)
		assertSingleAnalysisMode(t, d, created.TraceID, leaf.AnalysisModeHeuristic)
	})
	t.Run("non-portal llm", func(t *testing.T) {
		d := startPlanDaemonConfig(t, shortTempDir(t),
			disabledAnalysisConfig(planDaemonConfig(planTestImage)))
		defer d.stop()
		created := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole,
			"--analyze", "--engine", "llm")
		waitForAnalysisEvent(t, d)
		d.waitPlanned(t)
		assertSingleAnalysisMode(t, d, created.TraceID, leaf.AnalysisModeLLM)
	})
	t.Run("portal heuristic", func(t *testing.T) {
		root := shortTempDir(t)
		target := filepath.Join(root, "portal-target")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		config := portalPlanDaemonConfig(target, planTestImage) +
			"[request_analysis]\nenabled = false\n"
		d := startActivatedPortalDaemon(t, root, config)
		defer d.stop()
		created := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole,
			"--portal", "docs", "--analyze")
		waitForAnalysisEvent(t, d)
		d.waitPlanned(t)
		assertSingleAnalysisMode(t, d, created.TraceID, leaf.AnalysisModeHeuristic)
		name, parsed := readOnlyRequest(t, root)
		raw, err := os.ReadFile(filepath.Join(root, "Workspace", "Requests", name))
		if err != nil {
			t.Fatal(err)
		}
		if parsed.Frontmatter.Analyze == nil || *parsed.Frontmatter.Analyze != leaf.AnalysisModeHeuristic ||
			!strings.Contains(string(raw), "analyze: heuristic") {
			t.Fatalf("portal request did not carry analyze key:\n%s", raw)
		}
	})
	t.Run("no flag journals no analysis", func(t *testing.T) {
		d := startPlanDaemonConfig(t, shortTempDir(t),
			disabledAnalysisConfig(planDaemonConfig(planTestImage)))
		defer d.stop()
		created := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole)
		d.waitPlanned(t)
		payloads, skipped, _ := analysisRowsInTrace(t, d, created.TraceID)
		if len(payloads) != 0 || skipped != 0 {
			t.Fatalf("unflagged request analytics = %+v, skipped = %d", payloads, skipped)
		}
		_, parsed := readOnlyRequest(t, d.root)
		if parsed.Frontmatter.Analyze != nil {
			t.Fatalf("unflagged request has analyze = %v", parsed.Frontmatter.Analyze)
		}
	})
}

func TestRequestAnalyzeOverridesConfigWithoutDoubleAnalysis(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPlanDaemonConfig(t, shortTempDir(t), requestAnalysisModeConfig("heuristic"))
	defer d.stop()
	created := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole,
		"--analyze", "--engine", "llm")
	waitForAnalysisEvent(t, d)
	d.waitPlanned(t)
	payloads, skipped, started := analysisRowsInTrace(t, d, created.TraceID)
	if len(payloads) != 1 || payloads[0].Mode != string(leaf.AnalysisModeLLM) || skipped != 0 {
		t.Fatalf("request.analyzed rows = %+v, skipped = %d, want one mode llm", payloads, skipped)
	}
	if started != 2 {
		t.Fatalf("llm.call.started rows = %d, want analysis and plan calls only", started)
	}
}

func TestRequestAnalyzeSurvivesRestart(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	root := shortTempDir(t)
	config := disabledAnalysisConfig(planDaemonConfig(planTestImage))
	configPath := writeDaemonConfig(t, root, config)
	writePlanBlueprint(t, root, leaf.DefaultAgentRole)
	binary := buildFakeOCIBinary(t)
	input := writeRequestInput(t, root, analysisSliceSimpleBody+"\n")
	got := runExactl(t, binary, "request", "create", "--config", configPath,
		"--file", input, "--agent", leaf.DefaultAgentRole, "--analyze", "-o", "json")
	if got.code != wantOK {
		t.Fatalf("stopped-daemon request create = %+v", got)
	}
	created := decodeRequestCreate(t, got.stdout)
	d := startPlanDaemonConfig(t, root, config)
	defer d.stop()
	waitForAnalysisEvent(t, d)
	d.waitPlanned(t)
	assertSingleAnalysisMode(t, d, created.TraceID, leaf.AnalysisModeHeuristic)
}
