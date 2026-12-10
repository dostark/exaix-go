package main

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const scenarioGuidePath = "../../docs/scenario-runner.md"

var guideExample = regexp.MustCompile("(?s)<!-- (accepted|rejected: ([a-z_]+)) -->\n```yaml\n(.*?)```")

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
	names := []string{
		CategoryTooLarge, CategoryInvalidYAML, CategoryUnknownField, CategoryMissingField, CategoryInvalidValue,
		CategoryUnknownStepType, CategoryUnknownCriterionKind, CategoryDuplicateStepID, CategoryDuplicatePortalAlias,
		CategoryExactlWithoutCommand, CategoryPathlessFileCriterion, CategoryWorkspaceConfigKey,
		CategoryWorkspaceConfigLimit, CategoryMatrixShape, CategoryEmbeddedRequestContent, CategoryJudgeWithoutRubric,
		CategoryStepRule, ReasonRequiresDriver, ReasonCapabilityUnported, ReasonJudgeUnsupported, ProfileSmoke,
		ProfileAll,
	}
	limits := []string{
		strconv.Itoa(MaxScenarioYAMLBytes>>20) + " MiB",
		"at most " + strconv.Itoa(MaxWorkspaceConfigKeys) + " dotted",
	}
	stated := make([]string, 0, len(names)+len(limits))
	stated = append(stated, limits...)
	for _, name := range names {
		stated = append(stated, "`"+name+"`")
	}
	return stated
}
