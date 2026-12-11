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
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestBuiltBinaryRealConfigHeuristicMode(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	const enabled = "[quality_gate]\nenabled = true\nmode = \"heuristic\""
	config := strings.Replace(planDaemonConfig(planTestImage), "[quality_gate]\nenabled = false", enabled, 1)
	d := startPlanDaemonConfig(t, shortTempDir(t), config)
	defer d.stop()
	held := d.createRequest(t, "Why?", leaf.DefaultAgentRole)
	wait := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", "request.clarification.requested", "--since-rowid", "0", "--timeout", "10")
	if wait.code != wantOK {
		t.Fatal(wait)
	}
	list := runExactl(t, d.binary, "log", "list", "--db", d.journal,
		"--filter", "request.clarification.requested", "-o", "json")
	if list.code != wantOK || !strings.Contains(list.stdout, "request.clarification.requested") ||
		!strings.Contains(list.stdout, held.RequestID) {
		t.Fatal(list)
	}
	if _, err := os.Stat(filepath.Join(d.root, ".exa", "runs", held.TraceID)); !os.IsNotExist(err) {
		t.Fatalf("held run exists: %v", err)
	}
	admitted := d.createRequest(t,
		"Update src/parser.go to parse JSON and verify that the API returns the expected result.",
		leaf.DefaultAgentRole)
	d.waitPlanned(t)
	assertStoredHeuristicAssessment(t, d, admitted.TraceID)
	var admissions int
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == "request.quality_gate.skipped" {
			t.Fatal(row)
		}
		if row.ActionType == daemon.EventFactoryIngressAdmitted {
			if row.TraceID != admitted.TraceID {
				t.Fatal(row)
			}
			admissions++
		}
	}
	if admissions != 1 {
		t.Fatalf("got %d admissions", admissions)
	}
}

func assertStoredHeuristicAssessment(t *testing.T, d planDaemon, traceID string) {
	t.Helper()
	var descriptor struct{ Digest string }
	path := filepath.Join(d.root, ".exa", "runs", traceID, "slots", "request", "quality")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &descriptor); err != nil {
		t.Fatal(err)
	}
	var quality struct {
		Score    int
		Metadata struct{ Mode, AssessedAt string }
	}
	body := readPlanObject(t, d, traceID, descriptor.Digest)
	if err = json.Unmarshal(body, &quality); err != nil || quality.Score < 70 ||
		quality.Metadata.Mode != "heuristic" || quality.Metadata.AssessedAt == "" {
		t.Fatalf("quality %+v: %v", quality, err)
	}
}

// startGateDaemon starts a heuristic-mode daemon whose [quality_gate] block also holds the extra keys.
func startGateDaemon(t *testing.T, extra string) planDaemon {
	t.Helper()
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	block := "[quality_gate]\nenabled = true\nmode = \"heuristic\"\n" + extra
	config := strings.Replace(planDaemonConfig(planTestImage), "[quality_gate]\nenabled = false\n", block, 1)
	return startPlanDaemonConfig(t, shortTempDir(t), config)
}

func (d planDaemon) waitEvent(t *testing.T, event string) {
	t.Helper()
	got := runExactl(t, d.binary, "log", "wait", "--db", d.journal, "--event", event, "--since-rowid", "0",
		"--timeout", "30")
	if got.code != wantOK {
		t.Fatalf("%s wait = %+v", event, got)
	}
}

func (d planDaemon) assertNoRun(t *testing.T, traceID string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(d.root, ".exa", "runs", traceID)); !os.IsNotExist(err) {
		t.Fatalf("run %s exists: %v", traceID, err)
	}
	if countRows(t, d, daemon.EventFactoryIngressAdmitted) != 0 {
		t.Fatal("a request was admitted")
	}
}

const enrichmentBandBody = "Rename the `timeout` key to `timeout_ms` in docs/config.md and " +
	"internal/schemas/config.go, and update the decoder tests so that they pass."

// TestRealConfigGateOptIns proves that each [quality_gate] opt-in field changes the outcome through the real
// config of a built daemon. TestPlanningSkipsUnportedGatesFromRealConfig proves enabled = false.
func TestRealConfigGateOptIns(t *testing.T) {
	t.Run("block_unactionable", checkBlockUnactionableOptIn)
	t.Run("thresholds", checkThresholdsOptIn)
	t.Run("auto_enrich", checkAutoEnrichOptIn)
	t.Run("max_clarification_rounds", checkClarificationRoundsOptIn)
}

func checkBlockUnactionableOptIn(t *testing.T) {
	d := startGateDaemon(t, "block_unactionable = true\n")
	defer d.stop()
	refused := d.createRequest(t, "Why?", leaf.DefaultAgentRole)
	d.waitEvent(t, l1.ActionRequestQualityRejected)
	d.assertNoRun(t, refused.TraceID)
	if countRows(t, d, l1.ActionRequestClarificationRequested) != 0 {
		t.Fatal("block_unactionable held the request instead of refusing it")
	}
}

func checkThresholdsOptIn(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "scenarios", "fixtures", "request.md"))
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := schemas.DecodeConfig([]byte("[system]\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	assessment := l0.AssessHeuristic(string(raw), defaults.QualityGate.Thresholds)
	if outcome, decideErr := l0.GateDecision(assessment, defaults.QualityGate); decideErr != nil ||
		outcome != l0.GateClarify {
		t.Fatalf("default outcome %s (score %d): %v", outcome, assessment.Score, decideErr)
	}
	d := startGateDaemon(t, "[quality_gate.thresholds]\nenrichment = 25\nproceed = 30\n")
	defer d.stop()
	admitted := d.createRequest(t, string(raw), leaf.DefaultAgentRole)
	d.waitPlanned(t)
	if countRows(t, d, l1.ActionRequestClarificationRequested) != 0 {
		t.Fatal("configured thresholds still held the request")
	}
	assertStoredScore(t, d, admitted.TraceID, assessment.Score)
}

func assertStoredScore(t *testing.T, d planDaemon, traceID string, want int) {
	t.Helper()
	var descriptor struct{ Digest string }
	raw, err := os.ReadFile(filepath.Join(d.root, ".exa", "runs", traceID, "slots", "request", "quality"))
	if err != nil || json.Unmarshal(raw, &descriptor) != nil {
		t.Fatalf("quality slot: %v", err)
	}
	var quality struct{ Score int }
	if err = json.Unmarshal(readPlanObject(t, d, traceID, descriptor.Digest), &quality); err != nil ||
		quality.Score != want {
		t.Fatalf("stored score %d, want %d: %v", quality.Score, want, err)
	}
}

func checkAutoEnrichOptIn(t *testing.T) {
	d := startGateDaemon(t, "auto_enrich = false\n")
	defer d.stop()
	admitted := d.createRequest(t, enrichmentBandBody, leaf.DefaultAgentRole)
	d.waitPlanned(t)
	enriched := filepath.Join(d.root, ".exa", "runs", admitted.TraceID, "slots", "request", "enriched")
	if _, err := os.Stat(enriched); !os.IsNotExist(err) {
		t.Fatalf("auto_enrich = false stored an enrichment: %v", err)
	}
	if countRows(t, d, daemon.EventRequestQualityEnriched) != 0 {
		t.Fatal("auto_enrich = false journaled an enrichment")
	}
}

func checkClarificationRoundsOptIn(t *testing.T) {
	d := startGateDaemon(t, "max_clarification_rounds = 1\n")
	defer d.stop()
	held := d.holdRequest(t)
	answer := runExactl(t, d.binary, "request", "clarify", held.RequestID, "--answer", "q1-1=How?",
		"--config", d.config)
	if answer.code != wantOK {
		t.Fatal(answer)
	}
	d.waitEvent(t, l1.ActionRequestClarificationExhausted)
	d.assertNoRun(t, held.TraceID)
}

// gateModeTrace fixes the request ID request-33333333, which names the intake call site of the fixture.
const gateModeTrace = "33333333-3333-4333-8333-333333333333"

// TestRealConfigGateModes proves that the model assessment reaches the gate through the real config of a
// built daemon and the recorded mock provider: in hybrid mode it decides a borderline request, and in llm
// mode an assessment that is not valid holds the request.
func TestRealConfigGateModes(t *testing.T) {
	t.Run("hybrid", checkHybridModelDecides)
	t.Run("llm", checkLLMHoldsInvalidAssessment)
}

// startModeDaemon starts a daemon with the recorded mock and the gate in mode. A non-empty response is
// recorded as the assessment of the intake call site of gateModeTrace.
func startModeDaemon(t *testing.T, mode, response string) planDaemon {
	t.Helper()
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	root := shortTempDir(t)
	mock := "strategy = \"recorded\""
	if response != "" {
		writeIntakeFixture(t, filepath.Join(root, "fixtures"), response)
		mock += "\nfixtures_dir = \"fixtures\""
	}
	config := strings.Replace(planDaemonConfig(planTestImage), "strategy = \"pattern\"", mock, 1)
	gate := "[quality_gate]\nenabled = true\nmode = \"" + mode + "\""
	config = strings.Replace(config, "[quality_gate]\nenabled = false", gate, 1)
	return startPlanDaemonConfig(t, root, config)
}

func writeIntakeFixture(t *testing.T, dir, response string) {
	t.Helper()
	fixture, err := json.Marshal(map[string]any{
		"promptHash": "0000000000000000", "promptPreview": "recorded intake assessment",
		"response": response, "model": "recorded-model", "tokens": map[string]int{"input": 1, "output": 1},
		"recordedAt": "2026-12-11T00:00:00.000Z",
		"callSite":   map[string]any{"scenarioId": "request-" + gateModeTrace[:8], "stepId": "intake", "callIndex": 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "intake.json"), fixture, 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkHybridModelDecides(t *testing.T) {
	defaults, err := schemas.DecodeConfig([]byte("[system]\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	heuristic := l0.AssessHeuristic(enrichmentBandBody, defaults.QualityGate.Thresholds)
	if outcome, decideErr := l0.GateDecision(heuristic, defaults.QualityGate); decideErr != nil ||
		outcome != l0.GateEnrich {
		t.Fatalf("heuristic outcome %s (score %d): %v", outcome, heuristic.Score, decideErr)
	}
	const modelScore = 80
	d := startModeDaemon(t, "hybrid", fmt.Sprintf(
		`{"score":%d,"level":"good","issues":[],"recommendation":"proceed"}`, modelScore))
	defer d.stop()
	admitted := d.createRequest(t, enrichmentBandBody, leaf.DefaultAgentRole, "--trace-id", gateModeTrace)
	d.waitPlanned(t)
	var assessed struct {
		Mode  string `json:"mode"`
		Score int    `json:"score"`
	}
	row := gateRow(t, d, daemon.EventRequestQualityAssessed)
	if err = json.Unmarshal([]byte(row.Payload), &assessed); err != nil ||
		assessed.Mode != "hybrid" || assessed.Score != modelScore {
		t.Fatalf("assessment %+v: %v", assessed, err)
	}
	if countRows(t, d, daemon.EventRequestQualityEnriched) != 0 ||
		countRows(t, d, daemon.EventRequestQualityGateFailed) != 0 ||
		countRows(t, d, daemon.EventFactoryIngressAdmitted) != 1 {
		t.Fatal("the model assessment did not decide the request")
	}
	assertStoredScore(t, d, admitted.TraceID, modelScore)
}

func checkLLMHoldsInvalidAssessment(t *testing.T) {
	d := startModeDaemon(t, "llm", "")
	defer d.stop()
	held := d.createRequest(t, enrichmentBandBody, leaf.DefaultAgentRole, "--trace-id", gateModeTrace)
	d.waitEvent(t, l1.ActionRequestClarificationRequested)
	var failed struct{ Reason, Cause string }
	row := gateRow(t, d, daemon.EventRequestQualityGateFailed)
	if err := json.Unmarshal([]byte(row.Payload), &failed); err != nil ||
		failed.Reason != "assessment_unavailable" || failed.Cause != "response_invalid" {
		t.Fatalf("gate failure %+v: %v", failed, err)
	}
	d.assertNoRun(t, held.TraceID)
}

func gateRow(t *testing.T, d planDaemon, action string) daemonActivityRow {
	t.Helper()
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == action {
			return row
		}
	}
	t.Fatalf("no %s row", action)
	return daemonActivityRow{}
}
