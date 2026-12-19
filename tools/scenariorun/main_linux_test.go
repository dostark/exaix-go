package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// denoEnviron returns the host environment with a directory holding a deno executable first on PATH.
func denoEnviron(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	writeExecutable(t, dir, denoCommand)
	environ := []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH")}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "PATH=") {
			environ = append(environ, entry)
		}
	}
	return environ
}

func TestStandaloneFixturePackEndToEnd(t *testing.T) {
	bin, image := buildFakeOCIPrograms(t)
	environ := denoEnviron(t)
	runPack := func(t *testing.T, extra ...string) (int, RunSummary, string, string) {
		t.Helper()
		output := t.TempDir()
		args := append([]string{
			"--bin", bin, "--scenarios-dir", standalonePack, "--work-dir", shortWorkDir(t),
			"--oci-image", image, "--output", output, "-o", "json",
		}, extra...)
		code, stdout, stderr := runMain(t, environ, args...)
		return code, decodeSummary(t, stdout), stderr, output
	}
	t.Run("positive fixture", func(t *testing.T) {
		code, summary, stderr, output := runPack(t, "--scenario", scenarioPassing)
		if code != 0 || summary.Counts[VerdictPass] != 1 || len(summary.Scenarios) != 1 {
			t.Fatalf("exit %d, summary %+v\nstderr %s", code, summary, stderr)
		}
		var manifest RunManifest
		readJSON(t, filepath.Join(output, scenarioPassing, manifestFileName), &manifest)
		if manifest.Verdict != VerdictPass || manifest.CellID != "exactl:mock" {
			t.Errorf("manifest = %+v", manifest)
		}
	})
	t.Run("whole pack", func(t *testing.T) {
		code, summary, stderr, output := runPack(t)
		if code != exitFailure {
			t.Fatalf("exit %d, want %d; summary %+v\nstderr %s", code, exitFailure, summary, stderr)
		}
		want := map[string][2]string{
			scenarioPassing:        {string(VerdictPass), ""},
			scenarioNeedsDrive:     {string(VerdictUnavailable), ReasonRequiresDriver},
			scenarioGated:          {string(VerdictFail), ReasonSecurityGate},
			scenarioSuppression:    {string(VerdictPass), ""},
			"config-set-rollback":  {string(VerdictPass), ""},
			"memory-search-delete": {string(VerdictPass), ""},
		}
		for id, verdict := range want {
			var manifest RunManifest
			readJSON(t, filepath.Join(output, id, manifestFileName), &manifest)
			if string(manifest.Verdict) != verdict[0] || manifest.Reason != verdict[1] {
				t.Errorf("%s = %s (%s), want %v", id, manifest.Verdict, manifest.Reason, verdict)
			}
		}
		assertSummaryRecord(t, stderr, map[string]float64{
			"pass": 4, "fail": 1, "unavailable": 1, "infrastructure_failure": 0,
		})
	})
}

func TestSkillSuppressionAblationScenario(t *testing.T) {
	bin, image := buildFakeOCIPrograms(t)
	environ := denoEnviron(t)
	output := t.TempDir()
	code, stdout, stderr := runMain(t, environ,
		"--bin", bin, "--scenarios-dir", standalonePack, "--work-dir", shortWorkDir(t),
		"--oci-image", image, "--output", output, "-o", "json",
		"--scenario", scenarioSuppression)
	if code != 0 {
		t.Fatalf("exit %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
	var manifest RunManifest
	readJSON(t, filepath.Join(output, scenarioSuppression, manifestFileName), &manifest)
	if manifest.Verdict != VerdictPass || manifest.Reason != "" {
		t.Fatalf("manifest = %+v, want pass", manifest)
	}
	statuses := manifestCriterionStatuses(manifest)
	if statuses["suppression-journaled"] != CriterionPassed || statuses["journal-chain-intact"] != CriterionPassed {
		t.Fatalf("criteria = %v, want suppression-journaled and journal-chain-intact passed", statuses)
	}
}

// TestGateScenarioReceipts runs the quality-gate scenarios against the built binaries. The receipt of each is its
// run_manifest.json: a pass verdict and a passed status for every named receipt criterion.
func TestGateScenarioReceipts(t *testing.T) {
	bin, image := buildFakeOCIPrograms(t)
	environ := denoEnviron(t)
	receipts := map[string][]string{
		"request-gate-hold-clarify": {
			"admitted-before-clarify", "question-listed", "admitted-runs-min", "admitted-runs-max",
			"original-kept", "answer-appended",
		},
		"request-gate-enrich": {
			"admitted-runs-min", "admitted-runs-max", "original-digest", "enriched-digest",
		},
	}
	for id, criteria := range receipts {
		t.Run(id, func(t *testing.T) {
			output := t.TempDir()
			code, stdout, stderr := runMain(t, environ,
				"--bin", bin, "--scenarios-dir", standalonePack, "--work-dir", shortWorkDir(t),
				"--oci-image", image, "--output", output, "-o", "json",
				"--profile", ProfileAll, "--scenario", id)
			var manifest RunManifest
			readJSON(t, filepath.Join(output, id, manifestFileName), &manifest)
			if code != 0 || manifest.Verdict != VerdictPass {
				t.Fatalf("exit %d, manifest %+v\nstdout %s\nstderr %s", code, manifest, stdout, stderr)
			}
			statuses := manifestCriterionStatuses(manifest)
			for _, criterion := range criteria {
				if statuses[criterion] != CriterionPassed {
					t.Errorf("criterion %s = %q, want %q", criterion, statuses[criterion], CriterionPassed)
				}
			}
		})
	}
}

func manifestCriterionStatuses(manifest RunManifest) map[string]string {
	statuses := map[string]string{}
	for _, step := range manifest.Steps {
		for _, criterion := range step.Criteria {
			statuses[criterion.ID] = criterion.Status
		}
	}
	return statuses
}
