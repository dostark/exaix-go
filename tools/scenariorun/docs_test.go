package main

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const scenarioGuidePath = "../../docs/scenario-runner.md"

var (
	guideExample        = regexp.MustCompile("(?s)<!-- (accepted|rejected: ([a-z_]+)) -->\n```yaml\n(.*?)```")
	guideVerdictExample = regexp.MustCompile(
		"(?s)<!-- verdict: ([a-z_]+)(?: ([a-z_]+))? exit: ([0-9]) -->\n```yaml\n(.*?)```")
)

// TestGuideSchemaExamplesDecode decodes the guide's examples with the real decoder and checks its stated limits.
func TestGuideSchemaExamplesDecode(t *testing.T) {
	data, err := os.ReadFile(scenarioGuidePath)
	if err != nil {
		t.Fatal(err)
	}
	guide := string(data)
	checkGuideExamples(t, guide)
	for _, text := range guideStatements() {
		if !strings.Contains(guide, text) {
			t.Errorf("guide does not state %q", text)
		}
	}
	for _, forbidden := range []string{"Phase ", "D-26", "TypeScript", "/home/"} {
		if strings.Contains(guide, forbidden) {
			t.Errorf("guide must not mention %q", forbidden)
		}
	}
}

// checkGuideExamples requires an accepted and a rejected example and decodes each one to its stated outcome.
func checkGuideExamples(t *testing.T, guide string) {
	t.Helper()
	var accepted, rejected int
	for _, example := range guideExample.FindAllStringSubmatch(guide, -1) {
		got, want := decodeCategory(t, example[3]), example[2]
		if example[1] == "accepted" {
			accepted++
		} else {
			rejected++
		}
		if got != want {
			t.Errorf("guide example %q decodes as %q, want %q", example[1], got, want)
		}
	}
	if accepted == 0 || rejected == 0 {
		t.Fatalf("the guide needs an accepted and a rejected example, found %d and %d", accepted, rejected)
	}
}

// guideStatements lists the limits, reasons, profiles and categories that the guide must state.
func guideStatements() []string {
	vars := make([]string, 0, len(knownVarNames()))
	for _, name := range knownVarNames() {
		vars = append(vars, "$"+name)
	}
	names := slices.Concat([]string{
		CategoryTooLarge, CategoryInvalidYAML, CategoryUnknownField, CategoryMissingField, CategoryInvalidValue,
		CategoryUnknownStepType, CategoryUnknownCriterionKind, CategoryDuplicateStepID, CategoryDuplicatePortalAlias,
		CategoryExactlWithoutCommand, CategoryPathlessFileCriterion, CategoryWorkspaceConfigKey,
		CategoryWorkspaceConfigLimit, CategoryMatrixShape, CategoryEmbeddedRequestContent, CategoryJudgeWithoutRubric,
		CategoryStepRule, ReasonRequiresDriver, ReasonCapabilityUnported, ReasonJudgeUnsupported, ProfileSmoke,
		ProfileAll, string(VerdictPass), string(VerdictFail), string(VerdictUnavailable),
		string(VerdictInfrastructureFailure), ReasonSecurityGate, ReasonStepFailed, ReasonNoStepsExecuted,
		ReasonTeardownFailed, InfraCriterionUnsupported, CriterionClassSecurity, manifestFileName, summaryFileName,
		ReasonExportMismatch, ReasonCredentialMissing, runRecord, "--fail-on-unavailable", "--export-manifest",
		InfraStepFieldUnsupported, InfraVariableUnset, InfraStepTimeout, ReasonPlanningImageMissing,
		ReasonSandboxPathRejected, PortalDeclaredUnused, scenariosDirEnv, InfraInterrupted,
		systemTable + "." + systemRootKey, systemTable, pathsTable, teardownRecord, teardownStopFailed,
		teardownStopTimeout, teardownKilled, teardownAlreadyGone, teardownKillFailed,
	}, slices.Sorted(maps.Keys(stepFields())), vars)
	limits := []string{
		strconv.Itoa(MaxScenarioYAMLBytes>>20) + " MiB",
		"at most " + strconv.Itoa(MaxWorkspaceConfigKeys) + " dotted",
		strconv.Itoa(MaxStepTimeoutSec) + " with `" + CategoryInvalidValue + "`",
		"a rejected export always exits " + strconv.Itoa(exitFailure) + " or " + strconv.Itoa(exitUsage),
	}
	stated := make([]string, 0, len(names)+len(limits))
	stated = append(stated, limits...)
	for _, name := range names {
		stated = append(stated, "`"+name+"`")
	}
	return stated
}

// TestScenarioRunnerGuideExamples runs each verdict example of the guide as a one-scenario pack through the
// command. It compares the verdict, the reason and the exit status to the guide, needs all four verdicts and needs
// an example whose workspace_config tries to move the workspace.
func TestScenarioRunnerGuideExamples(t *testing.T) {
	data, err := os.ReadFile(scenarioGuidePath)
	if err != nil {
		t.Fatal(err)
	}
	bin := fakeBin(t)
	verdicts := map[Verdict]bool{}
	movedWorkspace := false
	for _, example := range guideVerdictExample.FindAllStringSubmatch(string(data), -1) {
		movedWorkspace = movedWorkspace || triesToMoveWorkspace(example[4])
		files := basePack()
		files[catalogDir+"/example.yaml"] = example[4]
		code, stdout, stderr := runMain(t, os.Environ(), "--bin", bin, "--scenarios-dir", writePack(t, files),
			"--oci-image", testImage, "--work-dir", t.TempDir(), "-o", formatJSON)
		summary := decodeSummary(t, stdout)
		if len(summary.Scenarios) != 1 {
			t.Fatalf("example %s %s ran %d scenarios\n%s", example[1], example[2], len(summary.Scenarios), stderr)
		}
		got := summary.Scenarios[0]
		if string(got.Verdict) != example[1] || got.Reason != example[2] || strconv.Itoa(code) != example[3] {
			t.Errorf("example %s: verdict %s (%s), exit %d; the guide says %s (%s), exit %s\n%s",
				got.ScenarioID, got.Verdict, got.Reason, code, example[1], example[2], example[3], stderr)
		}
		verdicts[got.Verdict] = true
	}
	for _, verdict := range []Verdict{VerdictPass, VerdictFail, VerdictUnavailable, VerdictInfrastructureFailure} {
		if !verdicts[verdict] {
			t.Errorf("the guide has no %s example", verdict)
		}
	}
	if !movedWorkspace {
		t.Error("the guide has no example of a workspace_config key that moves the workspace")
	}
}

// triesToMoveWorkspace reports whether a scenario example sets a workspace_config key that the runner refuses.
func triesToMoveWorkspace(example string) bool {
	scenario, err := DecodeScenario([]byte(example))
	if err != nil {
		return false
	}
	for key := range scenario.WorkspaceConfig {
		if movesWorkspace(splitConfigKey(key)) {
			return true
		}
	}
	return false
}
