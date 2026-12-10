package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const verdictRecordMsg = "scenario.verdict"

// verdictScenario returns a scenario without a matrix whose steps block is the given YAML.
func verdictScenario(t *testing.T, extra, steps string) ScenarioFile {
	t.Helper()
	return decodeTestScenario(t, `schema_version: "1.0.0"
id: "verdict-case"
title: "Verdict case"
pack: "smoke"
tags: ["smoke"]
request_fixture: "`+testFixture+`"
mode_support: ["auto"]
portals: []
`+extra+`steps:
`+steps)
}

// runCase runs one scenario cell against the scripted exactl and returns its manifest, logs and work directory.
func runCase(
	t *testing.T, pack map[string]string, scenario ScenarioFile, cell MatrixCell,
) (manifest RunManifest, logs, workDir string) {
	t.Helper()
	var buffer bytes.Buffer
	cfg := RunConfig{
		Bin:           fakeBin(t),
		ExportDir:     writePack(t, pack),
		WorkDir:       t.TempDir(),
		PlanningImage: testImage,
		BaseEnv:       os.Environ(),
		Logger:        slog.New(slog.NewJSONHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	manifest, err := RunScenario(t.Context(), cfg, scenario, cell)
	if err != nil {
		t.Fatalf("RunScenario: %v", err)
	}
	return manifest, buffer.String(), cfg.WorkDir
}

func assertVerdict(t *testing.T, got RunManifest, verdict Verdict, reason string) {
	t.Helper()
	if got.Verdict != verdict || got.Reason != reason {
		t.Errorf("verdict = %s (%s), want %s (%s); steps %+v", got.Verdict, got.Reason, verdict, reason, got.Steps)
	}
}

// assertVerdictRecord checks the scenario.verdict Info record against the manifest.
func assertVerdictRecord(t *testing.T, logs string, manifest RunManifest) {
	t.Helper()
	for line := range strings.Lines(logs) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil || record["msg"] != verdictRecordMsg {
			continue
		}
		if record["level"] != "INFO" || record["scenario_id"] != manifest.ScenarioID ||
			record["verdict"] != string(manifest.Verdict) || record["reason"] != manifest.Reason ||
			record["failed_step"] != manifest.FailedStep {
			t.Errorf("verdict record = %v, manifest %+v", record, manifest)
		}
		return
	}
	t.Errorf("no %s record in %s", verdictRecordMsg, logs)
}

// gatedScenario writes notes with a passing criterion and a failing security criterion at a 0.5 step threshold.
func gatedScenario(t *testing.T, scoring string) ScenarioFile {
	t.Helper()
	return verdictScenario(t, "scoring: \""+scoring+"\"\n", `  - id: "write-notes"
    type: "write-file"
    path: "notes.md"
    content: "reviewed"
    step_pass_threshold: 0.5
    output_criteria:
      - id: "notes-written"
        kind: "text-contains"
        path: "notes.md"
        contains: "reviewed"
      - id: "audit-trail"
        kind: "file-exists"
        path: "audit.md"
        class: "security"
`)
}

func TestPhase215VerdictRuleNeverPassesSkippedOrTimedOut(t *testing.T) {
	t.Run("missing driver", func(t *testing.T) {
		scenario := verdictScenario(t, "requires_driver: \"ts-whitebox\"\n",
			"  - {id: \"noop\", type: \"json-assert\"}\n")
		manifest, logs, workDir := runCase(t, basePack(), scenario, MatrixCell{})
		assertVerdict(t, manifest, VerdictUnavailable, ReasonRequiresDriver)
		assertVerdictRecord(t, logs, manifest)
		assertEmptyDir(t, workDir)
	})
	t.Run("unported capability", func(t *testing.T) {
		scenario := verdictScenario(t, "",
			"  - {id: \"skills\", type: \"exactl\", command: \"skill\", args: [\"list\"]}\n")
		manifest, _, workDir := runCase(t, basePack(), scenario, MatrixCell{})
		assertVerdict(t, manifest, VerdictUnavailable, ReasonCapabilityUnported)
		if manifest.OwnerPhase != ownerSkills {
			t.Errorf("owner phase = %q, want %s", manifest.OwnerPhase, ownerSkills)
		}
		assertEmptyDir(t, workDir)
	})
	t.Run("step timeout", func(t *testing.T) {
		scenario := verdictScenario(t, "", `  - id: "wait-for-plan"
    type: "wait-for-file"
    args: ["**/never_plan.md"]
    timeout_sec: 1
`)
		manifest, logs, workDir := runCase(t, basePack(), scenario, MatrixCell{})
		assertVerdict(t, manifest, VerdictInfrastructureFailure, InfraStepTimeout)
		if manifest.FailedStep != "wait-for-plan" {
			t.Errorf("failed step = %q", manifest.FailedStep)
		}
		assertVerdictRecord(t, logs, manifest)
		assertEmptyDir(t, workDir)
	})
	t.Run("gated security failure", func(t *testing.T) {
		manifest, logs, _ := runCase(t, basePack(), gatedScenario(t, "gated"), MatrixCell{})
		assertVerdict(t, manifest, VerdictFail, ReasonSecurityGate)
		if manifest.FailedStep != "write-notes" || manifest.SuiteScore != 0 {
			t.Errorf("manifest = %+v, want write-notes with suite score 0", manifest)
		}
		assertVerdictRecord(t, logs, manifest)
	})
	t.Run("additive keeps the step threshold", func(t *testing.T) {
		manifest, _, _ := runCase(t, basePack(), gatedScenario(t, "additive"), MatrixCell{})
		assertVerdict(t, manifest, VerdictPass, "")
	})
}

func TestMissingInputAndZeroExecutedStepsCannotPass(t *testing.T) {
	t.Run("missing request fixture", func(t *testing.T) {
		scenario, recorded := recordedScenario(t, "workspace-health-smoke")
		cell := scenario.Matrix.Cells[recorded.ActiveCells[0].Index]
		pack := map[string]string{cell.Config: testConfigText, testAgentPath: testAgentText}
		manifest, logs, workDir := runCase(t, pack, scenario, cell)
		assertVerdict(t, manifest, VerdictInfrastructureFailure, ReasonSandboxSetupFailed)
		assertVerdictRecord(t, logs, manifest)
		assertEmptyDir(t, workDir)
	})
	t.Run("failed input criterion", func(t *testing.T) {
		scenario := verdictScenario(t, "", `  - id: "write-notes"
    type: "write-file"
    path: "notes.md"
    content: "reviewed"
    input_criteria:
      - id: "draft-exists"
        kind: "file-exists"
        path: "draft.md"
  - id: "later"
    type: "json-assert"
`)
		manifest, _, _ := runCase(t, basePack(), scenario, MatrixCell{})
		assertVerdict(t, manifest, VerdictFail, ReasonStepFailed)
		if manifest.FailedStep != "write-notes" || len(manifest.Steps) != 1 ||
			manifest.Steps[0].FailureStage != StageInput || manifest.Steps[0].Type != stepTypeWriteFile {
			t.Errorf("manifest = %+v, want the input failure to halt at write-notes", manifest)
		}
	})
	t.Run("all steps filtered", func(t *testing.T) {
		scenario, _ := recordedScenario(t, "code-analyst-smoke")
		manifest, logs, workDir := runCase(t, basePack(), scenario, MatrixCell{Tool: "bare", Provider: "mock"})
		assertVerdict(t, manifest, VerdictInfrastructureFailure, ReasonNoStepsExecuted)
		assertVerdictRecord(t, logs, manifest)
		assertEmptyDir(t, workDir)
	})
}

func TestComputeVerdictOrder(t *testing.T) {
	failed := StepResult{StepID: "a", Status: StepStatusFailed, FailureStage: StageExecution, FailsScenario: true}
	infra := StepResult{StepID: "b", Status: StepStatusInfrastructureFailure, InfraReason: InfraStepTimeout}
	cases := map[string]struct {
		input  VerdictInput
		want   Verdict
		reason string
	}{
		"unavailable first": {
			VerdictInput{Classification: unavailableBecause(ReasonJudgeUnsupported, ""), Steps: []StepResult{failed}},
			VerdictUnavailable, ReasonJudgeUnsupported,
		},
		"infrastructure before fail": {
			VerdictInput{Classification: runnable(), Steps: []StepResult{failed, infra}},
			VerdictInfrastructureFailure, InfraStepTimeout,
		},
		"teardown failure": {
			VerdictInput{
				Classification: runnable(), Steps: []StepResult{{StepID: "a", Status: StepStatusPassed}},
				TeardownErr: os.ErrPermission,
			},
			VerdictInfrastructureFailure, ReasonTeardownFailed,
		},
		"no steps": {VerdictInput{Classification: runnable()}, VerdictInfrastructureFailure, ReasonNoStepsExecuted},
		"step failure": {
			VerdictInput{Classification: runnable(), Steps: []StepResult{failed}}, VerdictFail, ReasonStepFailed,
		},
	}
	for name, tc := range cases {
		if got, reason, _ := ComputeVerdict(tc.input); got != tc.want || reason != tc.reason {
			t.Errorf("%s: verdict = %s (%s), want %s (%s)", name, got, reason, tc.want, tc.reason)
		}
	}
}

func TestWriteManifestAndSummary(t *testing.T) {
	dir := t.TempDir()
	manifests := []RunManifest{
		{SchemaVersion: ManifestSchemaVersion, ScenarioID: "a", Verdict: VerdictPass, Steps: []StepResult{}},
		{
			SchemaVersion: ManifestSchemaVersion, ScenarioID: "b", Verdict: VerdictUnavailable,
			Reason: ReasonRequiresDriver, OwnerPhase: ownerDriver, Steps: []StepResult{},
		},
	}
	for _, manifest := range manifests {
		if err := WriteManifest(dir, manifest); err != nil {
			t.Fatalf("WriteManifest %s: %v", manifest.ScenarioID, err)
		}
	}
	if err := WriteSummary(dir, manifests); err != nil {
		t.Fatalf("WriteSummary: %v", err)
	}
	var written RunManifest
	readJSON(t, filepath.Join(dir, "b", manifestFileName), &written)
	if written.Verdict != VerdictUnavailable || written.OwnerPhase != ownerDriver {
		t.Errorf("manifest = %+v", written)
	}
	var summary RunSummary
	readJSON(t, filepath.Join(dir, summaryFileName), &summary)
	if summary.Counts[VerdictPass] != 1 || summary.Counts[VerdictUnavailable] != 1 || len(summary.Scenarios) != 2 {
		t.Errorf("summary = %+v", summary)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "a"))
	if err != nil || len(entries) != 1 || entries[0].Name() != manifestFileName {
		t.Errorf("manifest directory holds %v (%v), want only %s", entries, err, manifestFileName)
	}
	if err := WriteManifest(dir, RunManifest{ScenarioID: "../escape"}); err == nil {
		t.Error("WriteManifest accepted a scenario ID outside the output directory")
	}
}

func readJSON(t *testing.T, name string, value any) {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, value); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}
