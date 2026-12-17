package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

type catalogFixture struct {
	Profile  string         `json:"profile"`
	Edition  string         `json:"edition"`
	Entries  []CatalogEntry `json:"entries"`
	Selected []string       `json:"selected"`
}

type recordedCell struct {
	Index    int      `json:"index"`
	Tool     string   `json:"tool"`
	Provider string   `json:"provider"`
	Config   string   `json:"config"`
	Steps    []string `json:"steps"`
}

type smokeCase struct {
	ID             string         `json:"id"`
	YAML           string         `json:"yaml"`
	RequestFixture string         `json:"request_fixture_text"`
	ActiveCells    []recordedCell `json:"active_cells"`
}

type smokeFixture struct {
	Cases []smokeCase `json:"cases"`
}

type baselineFixture struct {
	ConfigPatch []string `json:"config_patch"`
	Verdicts    []struct {
		ID      string `json:"id"`
		Verdict string `json:"verdict"`
	} `json:"verdicts"`
}

const (
	ownerDriver   = "278"
	ownerSkills   = "271"
	ownerAnalysis = "275"
	ownerFlow     = "276"
)

// expectedClassification is the plan's per-ID ledger for the pinned ci-smoke catalog.
// An empty reason marks a runnable case.
func expectedClassification() map[string]Classification {
	return map[string]Classification{
		"code-analyst-smoke":            runnable(),
		"default-smoke":                 runnable(),
		"dogfood-developer-smoke":       runnable(),
		"performance-engineer-smoke":    runnable(),
		"product-manager-smoke":         runnable(),
		"qa-engineer-smoke":             runnable(),
		"quality-judge-smoke":           runnable(),
		"research-synthesizer-smoke":    runnable(),
		"security-expert-smoke":         runnable(),
		"senior-coder-smoke":            runnable(),
		"software-architect-smoke":      runnable(),
		"technical-writer-smoke":        runnable(),
		"test-engineer-smoke":           runnable(),
		"workspace-health-smoke":        runnable(),
		"skill-engine-defaults-merge":   runnable(),
		"skill-engine-trigger-matching": runnable(),
		"skill-pin-batch-1":             runnable(),
		"skill-pin-batch-2":             runnable(),
		"skill-pin-batch-3":             runnable(),
		"skill-pin-batch-4":             runnable(),
		"skill-pin-batch-5":             runnable(),

		"blueprint-authoring-delivery":         unavailable(ReasonRequiresDriver, ownerDriver),
		"implementation-plan-delivery":         unavailable(ReasonRequiresDriver, ownerDriver),
		"phase234-requirements-skill-delivery": unavailable(ReasonRequiresDriver, ownerDriver),
		"portal-knowledge-strategies":          unavailable(ReasonRequiresDriver, ownerDriver),
		"read-file-roundtrip":                  unavailable(ReasonRequiresDriver, ownerDriver),
		"scratchpad-extraction":                unavailable(ReasonRequiresDriver, ownerDriver),
		"skill-evaluation-evidence":            unavailable(ReasonRequiresDriver, ownerDriver),
		"skill-revision-cutover":               unavailable(ReasonRequiresDriver, ownerDriver),

		"foreign-skill-fallback":     unavailable(ReasonCapabilityUnported, ownerSkills),
		"skill-review-approve":       unavailable(ReasonCapabilityUnported, ownerSkills),
		"framework-smoke-validation": unavailable(ReasonCapabilityUnported, ownerAnalysis),
		"pr_review":                  unavailable(ReasonCapabilityUnported, ownerFlow),
	}
}

func runnable() Classification { return Classification{Runnable: true} }

func unavailable(reason, owner string) Classification {
	return Classification{Verdict: VerdictUnavailable, Reason: reason, OwnerPhase: owner}
}

func alwaysOnPath(string) bool { return true }

// classifyRecorded decodes a recorded case and classifies it with its first active cell.
func classifyRecorded(t *testing.T, recorded smokeCase) (ScenarioFile, Classification) {
	t.Helper()
	scenario, err := DecodeScenario([]byte(recorded.YAML))
	if err != nil {
		t.Fatalf("%s: %v", recorded.ID, err)
	}
	var cell MatrixCell
	if active := ActiveCells(scenario, nil, alwaysOnPath); len(active) > 0 {
		cell = scenario.Matrix.Cells[active[0]]
	}
	return scenario, ClassifyScenario(scenario, cell, []byte(recorded.RequestFixture))
}

func TestSelectSmokeAndClassifyMatchesReference(t *testing.T) {
	catalog := readReference[catalogFixture](t, "catalog.json")
	selected := SelectCatalog(catalog.Entries, ProfileSmoke, EditionSolo)
	if !slices.Equal(selected, catalog.Selected) {
		t.Fatalf("selected = %v, want %v", selected, catalog.Selected)
	}
	if expected := slices.Sorted(maps.Keys(expectedClassification())); !slices.Equal(expected, catalog.Selected) {
		t.Fatalf("the expected ledger lists %v, the pinned selection is %v", expected, catalog.Selected)
	}
	cases := readReference[smokeFixture](t, "ci_smoke_cases.json")
	recordedIDs := make([]string, 0, len(cases.Cases))
	for _, recorded := range cases.Cases {
		recordedIDs = append(recordedIDs, recorded.ID)
		scenario, got := classifyRecorded(t, recorded)
		if want := expectedClassification()[recorded.ID]; got != want {
			t.Errorf("%s: classification = %+v, want %+v", recorded.ID, got, want)
		}
		active := ActiveCells(scenario, nil, alwaysOnPath)
		if len(active) != len(recorded.ActiveCells) {
			t.Fatalf("%s: active cells = %v, recorded %+v", recorded.ID, active, recorded.ActiveCells)
		}
		for i, index := range active {
			cell := scenario.Matrix.Cells[index]
			steps := stepIDs(StepsForCell(scenario.Steps, cell))
			want := recorded.ActiveCells[i]
			if index != want.Index || cell.Tool != want.Tool || !slices.Equal(steps, want.Steps) {
				t.Errorf("%s: cell %d %s steps %v, recorded %+v", recorded.ID, index, cell.Tool, steps, want)
			}
		}
	}
	if !slices.Equal(recordedIDs, catalog.Selected) {
		t.Fatalf("recorded cases %v differ from the selection %v", recordedIDs, catalog.Selected)
	}
}

func stepIDs(steps []ScenarioStep) []string {
	ids := make([]string, 0, len(steps))
	for _, step := range steps {
		ids = append(ids, step.ID)
	}
	return ids
}

func TestSelectCatalogRejectsUnsafeAndForeignEditions(t *testing.T) {
	entries := []CatalogEntry{
		{ID: "ok", Tags: []string{"smoke"}, ModeSupport: []string{"auto"}},
		{ID: "solo", Tags: []string{"smoke"}, ModeSupport: []string{"auto"}, Edition: EditionSolo},
		{ID: "team", Tags: []string{"smoke"}, ModeSupport: []string{"auto"}, Edition: "team"},
		{ID: "manual", Tags: []string{"smoke"}, ModeSupport: []string{"step"}},
		{ID: "live", Tags: []string{"smoke", "provider-live"}, ModeSupport: []string{"auto"}},
		{ID: "not-smoke", Tags: []string{"workspace"}, ModeSupport: []string{"auto"}},
	}
	if got := SelectCatalog(entries, ProfileSmoke, EditionSolo); !slices.Equal(got, []string{"ok", "solo"}) {
		t.Fatalf("ci-smoke = %v", got)
	}
	if got := SelectCatalog(entries, ProfileAll, EditionSolo); !slices.Equal(got, []string{"not-smoke", "ok", "solo"}) {
		t.Fatalf("all = %v", got)
	}
}

func TestReferenceBaselineWithoutAnalysis(t *testing.T) {
	baseline := readReference[baselineFixture](t, "baseline.json")
	want := []string{"[request_analysis] enabled = false", "[quality_gate] enabled = false"}
	if !slices.Equal(baseline.ConfigPatch, want) {
		t.Fatalf("config patch = %v, want %v", baseline.ConfigPatch, want)
	}
	var runnableIDs []string
	for id, classification := range expectedClassification() {
		if classification.Runnable {
			runnableIDs = append(runnableIDs, id)
		}
	}
	slices.Sort(runnableIDs)
	passed := make([]string, 0, len(baseline.Verdicts))
	for _, verdict := range baseline.Verdicts {
		if verdict.Verdict != string(VerdictPass) {
			t.Errorf("%s: baseline verdict = %s", verdict.ID, verdict.Verdict)
		}
		passed = append(passed, verdict.ID)
	}
	slices.Sort(passed)
	if !slices.Equal(passed, runnableIDs) {
		t.Fatalf("baseline lists %v, the runnable cases are %v", passed, runnableIDs)
	}
}

func TestLiveOnlyJudgeDoesNotExcludeMockCell(t *testing.T) {
	cases := readReference[smokeFixture](t, "ci_smoke_cases.json")
	index := slices.IndexFunc(cases.Cases, func(entry smokeCase) bool { return entry.ID == "default-smoke" })
	if index < 0 {
		t.Fatal("default-smoke is not recorded")
	}
	scenario, mock := classifyRecorded(t, cases.Cases[index])
	if !mock.Runnable {
		t.Fatalf("mock cell = %+v, want runnable", mock)
	}
	live := slices.IndexFunc(scenario.Matrix.Cells, func(cell MatrixCell) bool { return cell.Tool == "live" })
	if live < 0 {
		t.Fatal("default-smoke has no live cell")
	}
	if slices.Contains(ActiveCells(scenario, nil, alwaysOnPath), live) {
		t.Fatal("the opt-in live cell is active without its opt-in")
	}
	optedIn := ActiveCells(scenario, map[string]string{
		scenario.Matrix.Cells[live].RequiresOptIn: "1", scenario.Matrix.Cells[live].RequiresKey: "key",
	}, alwaysOnPath)
	if !slices.Contains(optedIn, live) {
		t.Fatalf("opted-in cells = %v, want the live cell %d", optedIn, live)
	}
	got := ClassifyScenario(scenario, scenario.Matrix.Cells[live], nil)
	if got.Verdict != VerdictUnavailable || got.Reason != ReasonJudgeUnsupported {
		t.Fatalf("live cell = %+v, want unavailable judge_unsupported", got)
	}
}

func TestCatalogRunsSkillEventScenarios(t *testing.T) {
	cases := readReference[smokeFixture](t, "ci_smoke_cases.json")
	for _, id := range []string{
		"skill-engine-defaults-merge", "skill-engine-trigger-matching",
		"skill-pin-batch-1", "skill-pin-batch-2", "skill-pin-batch-3", "skill-pin-batch-4", "skill-pin-batch-5",
	} {
		index := slices.IndexFunc(cases.Cases, func(entry smokeCase) bool { return entry.ID == id })
		if index < 0 {
			t.Fatalf("%s is not recorded", id)
		}
		_, got := classifyRecorded(t, cases.Cases[index])
		if got.Verdict == VerdictUnavailable && got.Reason == ReasonCapabilityUnported {
			t.Fatalf("%s is still capability_unported: %+v", id, got)
		}
	}
}

func TestCatalogRunsAnalyzeScenarios(t *testing.T) {
	cases := readReference[smokeFixture](t, "ci_smoke_cases.json")
	found := 0
	for _, recorded := range cases.Cases {
		if !strings.Contains(recorded.YAML, "--analyze") {
			continue
		}
		found++
		_, got := classifyRecorded(t, recorded)
		wantsAnalysis := strings.Contains(recorded.YAML, "type: wait-for-file") &&
			strings.Contains(recorded.YAML, "_analysis.json")
		if wantsAnalysis {
			if got.Verdict != VerdictUnavailable || got.Reason != ReasonCapabilityUnported ||
				got.OwnerPhase != ownerAnalysis {
				t.Fatalf("%s = %+v, want capability_unported for the analysis artifact wait", recorded.ID, got)
			}
			continue
		}
		if got.Verdict == VerdictUnavailable && got.Reason == ReasonCapabilityUnported {
			t.Fatalf("%s is still capability_unported: %+v", recorded.ID, got)
		}
	}
	if found == 0 {
		t.Fatal("no recorded scenario runs --analyze")
	}
}
