package main

import (
	"bufio"
	"bytes"
	"slices"
	"strings"
)

// Verdict is the closed outcome set of one scenario run.
type Verdict string

// Scenario verdicts.
const (
	VerdictPass                  Verdict = "pass"
	VerdictFail                  Verdict = "fail"
	VerdictUnavailable           Verdict = "unavailable"
	VerdictInfrastructureFailure Verdict = "infrastructure_failure"
)

// Unavailable reasons.
const (
	ReasonRequiresDriver     = "requires_driver"
	ReasonCapabilityUnported = "capability_unported"
	ReasonJudgeUnsupported   = "judge_unsupported"
	ReasonCredentialMissing  = "credential_missing" // #nosec G101 -- a verdict reason name, not a credential.
)

// Catalog profiles and the default edition.
const (
	ProfileSmoke = "ci-smoke"
	ProfileAll   = "all"
	EditionSolo  = "solo"
)

const (
	ownerDriverPhase   = "278"
	ownerSkillsPhase   = "271"
	ownerAnalysisPhase = "275"
	ownerFlowPhase     = "276"
	smokeTag           = "smoke"
	autoMode           = "auto"
	denoCommand        = "deno"
	skillCommand       = "skill"
	skillEventPrefix   = "skills."
	analyzeFlag        = "--analyze"
	flowFlag           = "--flow"
	eventFlag          = "--event"
	frontmatterFence   = "---"
	flowFrontmatterKey = "flow:"
)

func ciExcludedTags() []string { return []string{"manual-only", "provider-live", "live", "docker"} }

// executedStepTypes are the black-box step types that the runner executes.
func executedStepTypes() []string {
	return []string{
		StepExactl, "wait-for-file", "json-assert", "file-contains", "journal-assert", "write-file", "remove-files",
	}
}

// CatalogEntry holds the selection fields of one scenario in a catalog.
type CatalogEntry struct {
	ID           string   `json:"id"`
	ScenarioPath string   `json:"scenario_path"`
	Pack         string   `json:"pack"`
	Tags         []string `json:"tags"`
	ModeSupport  []string `json:"mode_support"`
	Edition      string   `json:"edition"`
}

// Classification says whether a scenario runs, and why not when it cannot.
type Classification struct {
	Runnable   bool
	Verdict    Verdict
	Reason     string
	OwnerPhase string
}

// SelectCatalog returns the sorted IDs that a profile selects for an edition.
// Every profile keeps only auto scenarios without a CI-excluded tag; ci-smoke also needs the smoke tag.
func SelectCatalog(entries []CatalogEntry, profile, edition string) []string {
	var selected []string
	for _, entry := range entries {
		if !slices.Contains(entry.ModeSupport, autoMode) || hasAny(entry.Tags, ciExcludedTags()) {
			continue
		}
		if profile == ProfileSmoke && !slices.Contains(entry.Tags, smokeTag) {
			continue
		}
		if entry.Edition != "" && entry.Edition != edition {
			continue
		}
		selected = append(selected, entry.ID)
	}
	slices.Sort(selected)
	return selected
}

func hasAny(values, wanted []string) bool {
	return slices.ContainsFunc(values, func(value string) bool { return slices.Contains(wanted, value) })
}

// ActiveCells returns the indexes of the matrix cells whose binary, opt-in and key are present.
func ActiveCells(scenario ScenarioFile, env map[string]string, binOnPath func(string) bool) []int {
	if scenario.Matrix == nil {
		return nil
	}
	var active []int
	for index, cell := range scenario.Matrix.Cells {
		if !binOnPath(cell.RequiresBin) {
			continue
		}
		if cell.RequiresOptIn != "" && env[cell.RequiresOptIn] == "" {
			continue
		}
		if cell.RequiresKey != "" && env[cell.RequiresKey] == "" {
			continue
		}
		active = append(active, index)
	}
	return active
}

// StepsForCell returns the steps that run in a cell: those with no cell list and those naming the cell tool.
// A zero cell, for a scenario without a matrix, runs every step.
func StepsForCell(steps []ScenarioStep, cell MatrixCell) []ScenarioStep {
	if cell.Tool == "" {
		return steps
	}
	var selected []ScenarioStep
	for _, step := range steps {
		if len(step.Cells) == 0 || slices.Contains(step.Cells, cell.Tool) {
			selected = append(selected, step)
		}
	}
	return selected
}

// ClassifyScenario decides from the steps of one cell whether the Go runner can execute a scenario.
// A TypeScript driver comes first, then an unported capability, then an unsupported judge.
func ClassifyScenario(scenario ScenarioFile, cell MatrixCell, fixtureRaw []byte) Classification {
	steps := StepsForCell(scenario.Steps, cell)
	if scenario.RequiresDriver != "" || slices.ContainsFunc(steps, needsDriver) {
		return unavailableBecause(ReasonRequiresDriver, ownerDriverPhase)
	}
	if owner, unported := unportedOwner(scenario, steps, fixtureRaw); unported {
		return unavailableBecause(ReasonCapabilityUnported, owner)
	}
	if slices.ContainsFunc(steps, needsJudge) {
		return unavailableBecause(ReasonJudgeUnsupported, "")
	}
	return Classification{Runnable: true}
}

func unavailableBecause(reason, owner string) Classification {
	return Classification{Verdict: VerdictUnavailable, Reason: reason, OwnerPhase: owner}
}

func needsDriver(step ScenarioStep) bool {
	return step.Type == StepRunScript || step.Type == StepTestRun
}

func needsJudge(step ScenarioStep) bool {
	if step.Type == StepJudge {
		return true
	}
	return slices.ContainsFunc(slices.Concat(step.InputCriteria, step.OutputCriteria), func(criterion Criterion) bool {
		return criterion.Kind == criterionKindLLMJudge
	})
}

// unportedOwner names the phase that owns the first unported capability that a step or the fixture needs.
func unportedOwner(scenario ScenarioFile, steps []ScenarioStep, fixtureRaw []byte) (string, bool) {
	for _, step := range steps {
		if owner := stepOwner(step); owner != "" {
			return owner, true
		}
	}
	if scenario.FlowFixture != "" || fixtureNamesFlow(fixtureRaw) {
		return ownerFlowPhase, true
	}
	executed := executedStepTypes()
	if slices.ContainsFunc(steps, func(step ScenarioStep) bool { return !slices.Contains(executed, step.Type) }) {
		return "", true
	}
	return "", false
}

func isSkillEvent(action string) bool { return strings.HasPrefix(action, skillEventPrefix) }

func stepOwner(step ScenarioStep) string {
	if isSkillEvent(step.ActionType) ||
		slices.ContainsFunc(step.ActionTypes, isSkillEvent) {
		return ownerSkillsPhase
	}
	if step.Type != StepExactl {
		return ""
	}
	switch {
	case step.Command == skillCommand, waitsForSkillEvent(step.Args):
		return ownerSkillsPhase
	case step.Command == exactlRequestCommand && slices.Contains(step.Args, analyzeFlag):
		return ownerAnalysisPhase
	case step.Command == exactlRequestCommand && slices.Contains(step.Args, flowFlag):
		return ownerFlowPhase
	}
	return ""
}

func waitsForSkillEvent(args []string) bool {
	index := slices.Index(args, eventFlag)
	return index >= 0 && index+1 < len(args) && strings.HasPrefix(args[index+1], skillEventPrefix)
}

// fixtureNamesFlow reports whether the request fixture frontmatter names a flow.
func fixtureNamesFlow(raw []byte) bool {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != frontmatterFence {
		return false
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == frontmatterFence {
			return false
		}
		if strings.HasPrefix(line, flowFrontmatterKey) {
			return true
		}
	}
	return false
}
