package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	scenariosDirEnv  = "EXA_SCENARIOS_DIR"
	smokeManifest    = "testdata/ci_smoke_export.json"
	agentRolePack    = "agent_role_eval"
	agentFlag        = "--agent"
	blueprintAgents  = "Blueprints/Agents"
	blueprintTenant  = "scenariorun"
	reclassifiedCase = "code-analyst-smoke"
)

// smokeExportDir returns the ci-smoke data export named by EXA_SCENARIOS_DIR, or skips the test.
// The export is built outside this repository, so standalone checks run only the local pack.
func smokeExportDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(scenariosDirEnv)
	if dir == "" {
		t.Skipf("%s names no ci-smoke data export", scenariosDirEnv)
	}
	return dir
}

// agentRoles returns the agent roles that the steps of a scenario pass to request create.
func agentRoles(scenario ScenarioFile) []string {
	var roles []string
	for _, step := range scenario.Steps {
		for i, arg := range step.Args {
			if arg == agentFlag && i+1 < len(step.Args) && !slices.Contains(roles, step.Args[i+1]) {
				roles = append(roles, step.Args[i+1])
			}
		}
	}
	return roles
}

func TestAgentRoleBlueprintsLoadInGo(t *testing.T) {
	export := smokeExportDir(t)
	catalog, err := loadCatalog(export)
	if err != nil {
		t.Fatal(err)
	}
	source, err := platform.OpenAgentsSource(filepath.Join(export, blueprintAgents), blueprintTenant, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	expected := expectedClassification()
	for _, id := range slices.Sorted(maps.Keys(expected)) {
		item, found := catalog[id]
		if !found {
			t.Errorf("%s: not in the export", id)
			continue
		}
		if !expected[id].Runnable || item.entry.Pack != agentRolePack {
			continue
		}
		roles := agentRoles(item.scenario)
		if len(roles) == 0 {
			t.Errorf("%s: names no agent role", id)
		}
		for _, role := range roles {
			if _, err := l1.LoadBlueprintWithFragments(t.Context(), source, nil, role, ""); err != nil {
				t.Errorf("%s: blueprint %s: %v", id, role, err)
			}
		}
	}
}

// compareSmoke compares the observed entries with the expected classification by scenario ID.
// It reports a missing, repeated or unexpected case, and a verdict, reason or owner that differs.
// A runnable case must pass; an unavailable case must keep its reason and owner phase.
func compareSmoke(expected map[string]Classification, observed []SummaryEntry) []string {
	var problems []string
	seen := map[string]bool{}
	for _, entry := range observed {
		want, listed := expected[entry.ScenarioID]
		switch {
		case !listed:
			problems = append(problems, entry.ScenarioID+": not in the expected ledger")
			continue
		case seen[entry.ScenarioID]:
			problems = append(problems, entry.ScenarioID+": reported more than once")
			continue
		}
		seen[entry.ScenarioID] = true
		got := SummaryEntry{
			ScenarioID: entry.ScenarioID, Verdict: entry.Verdict, Reason: entry.Reason,
			OwnerPhase: entry.OwnerPhase,
		}
		if wanted := smokeEntries(map[string]Classification{entry.ScenarioID: want})[0]; got != wanted {
			problems = append(problems, entry.ScenarioID+": observed "+describe(got)+", expected "+describe(wanted))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(expected)) {
		if !seen[id] {
			problems = append(problems, id+": missing from the run")
		}
	}
	return problems
}

func describe(entry SummaryEntry) string {
	return string(entry.Verdict) + " (" + entry.Reason + ", owner " + entry.OwnerPhase + ", failed step " +
		entry.FailedStep + ")"
}

// smokeEntries returns the summary entries that match the expected classification exactly.
func smokeEntries(expected map[string]Classification) []SummaryEntry {
	entries := make([]SummaryEntry, 0, len(expected))
	for _, id := range slices.Sorted(maps.Keys(expected)) {
		want := expected[id]
		entry := SummaryEntry{ScenarioID: id, Verdict: VerdictPass}
		if !want.Runnable {
			entry.Verdict, entry.Reason, entry.OwnerPhase = want.Verdict, want.Reason, want.OwnerPhase
		}
		entries = append(entries, entry)
	}
	return entries
}

func TestSmokeAccountingRejectsMissingOrReclassifiedCase(t *testing.T) {
	expected := expectedClassification()
	if problems := compareSmoke(expected, smokeEntries(expected)); len(problems) > 0 {
		t.Fatalf("an exact run reports %v", problems)
	}
	edit := func(change func([]SummaryEntry) []SummaryEntry) []SummaryEntry {
		return change(smokeEntries(expected))
	}
	at := func(entries []SummaryEntry, id string) int {
		return slices.IndexFunc(entries, func(entry SummaryEntry) bool { return entry.ScenarioID == id })
	}
	cases := map[string][]SummaryEntry{
		"runnable regresses to unavailable": edit(func(entries []SummaryEntry) []SummaryEntry {
			i := at(entries, reclassifiedCase)
			entries[i].Verdict, entries[i].Reason = VerdictUnavailable, ReasonCapabilityUnported
			return entries
		}),
		"case disappears": edit(func(entries []SummaryEntry) []SummaryEntry {
			return slices.Delete(entries, 0, 1)
		}),
		"unavailable reason changes": edit(func(entries []SummaryEntry) []SummaryEntry {
			i := at(entries, "read-file-roundtrip")
			entries[i].Reason = ReasonCapabilityUnported
			return entries
		}),
		"owner phase changes": edit(func(entries []SummaryEntry) []SummaryEntry {
			i := at(entries, "pr_review")
			entries[i].OwnerPhase = ownerSkills
			return entries
		}),
		"case runs twice": edit(func(entries []SummaryEntry) []SummaryEntry {
			return append(entries, entries[at(entries, reclassifiedCase)])
		}),
		"unexpected case": edit(func(entries []SummaryEntry) []SummaryEntry {
			return append(entries, SummaryEntry{ScenarioID: "unlisted", Verdict: VerdictPass})
		}),
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			if problems := compareSmoke(expected, entries); len(problems) == 0 {
				t.Error("the comparator accepted the run")
			}
		})
	}
}
