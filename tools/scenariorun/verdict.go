package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Verdict reasons of a run that is not unavailable.
const (
	ReasonSecurityGate    = "security_gate"
	ReasonStepFailed      = "step_failed"
	ReasonNoStepsExecuted = "no_steps_executed"
	ReasonTeardownFailed  = "teardown_failed"
)

// Run publication names.
const (
	ManifestSchemaVersion = "1"
	manifestFileName      = "run_manifest.json"
	summaryFileName       = "summary.json"
)

const (
	verdictRecord      = "scenario.verdict"
	logScenarioID      = "scenario_id"
	logReason          = "reason"
	outputDirMode      = 0o750
	defaultWeight      = 1.0
	defaultPassScore   = 1.0
	cellSeparator      = ":"
	daemonRestartVerb  = "restart"
	manifestTempPrefix = ".tmp-"
	scoringGated       = "gated"
	scoringAdditive    = "additive"
)

// StepResult is one evaluated step of a run manifest.
type StepResult struct {
	StepID       string     `json:"step_id"`
	Type         string     `json:"type"`
	Status       StepStatus `json:"status"`
	FailureStage string     `json:"failure_stage,omitempty"`
	ExitCode     int        `json:"exit_code"`
	InfraReason  string     `json:"infra_reason,omitempty"`
	Message      string     `json:"message,omitempty"`
	Score        float64    `json:"score"`
	// FailsScenario is set when the step fails the scenario: a failed input or execution, or a step score
	// below its step_pass_threshold.
	FailsScenario bool              `json:"fails_scenario"`
	Criteria      []CriterionResult `json:"criteria"`
}

func (r StepResult) infrastructure(stage, reason, message string) StepResult {
	r.Status, r.FailureStage, r.InfraReason, r.Message = StepStatusInfrastructureFailure, stage, reason, message
	return r
}

// RunManifest is the published outcome of one scenario cell.
type RunManifest struct {
	SchemaVersion string       `json:"schema_version"`
	ScenarioID    string       `json:"scenario_id"`
	CellID        string       `json:"cell_id"`
	Verdict       Verdict      `json:"verdict"`
	Reason        string       `json:"reason,omitempty"`
	OwnerPhase    string       `json:"owner_phase,omitempty"`
	FailedStep    string       `json:"failed_step,omitempty"`
	SuiteScore    float64      `json:"suite_score"`
	Steps         []StepResult `json:"steps"`
}

// RunSummary aggregates the manifests of one run.
type RunSummary struct {
	SchemaVersion string          `json:"schema_version"`
	Counts        map[Verdict]int `json:"counts"`
	Scenarios     []SummaryEntry  `json:"scenarios"`
}

// SummaryEntry is one scenario line of a run summary.
type SummaryEntry struct {
	ScenarioID string  `json:"scenario_id"`
	CellID     string  `json:"cell_id"`
	Verdict    Verdict `json:"verdict"`
	Reason     string  `json:"reason,omitempty"`
	OwnerPhase string  `json:"owner_phase,omitempty"`
	FailedStep string  `json:"failed_step,omitempty"`
}

// VerdictInput is what the verdict rule reads about one scenario cell.
type VerdictInput struct {
	Classification Classification
	Scoring        string
	SetupErr       error
	Steps          []StepResult
	TeardownErr    error
}

// ComputeVerdict applies the verdict rule in order: an unavailable classification; a setup, step or teardown
// fault, or no executed step, is infrastructure_failure. RunScenario executes no step for a cell whose steps
// are all daemon lifecycle steps; a failed security criterion under gated scoring, or
// a step that fails the scenario, is fail; anything else is pass. It returns the verdict, its reason and the
// step it names.
func ComputeVerdict(in VerdictInput) (verdict Verdict, reason, failedStep string) {
	if !in.Classification.Runnable {
		return VerdictUnavailable, in.Classification.Reason, ""
	}
	if in.SetupErr != nil {
		return VerdictInfrastructureFailure, infraReasonOf(in.SetupErr), ""
	}
	for _, step := range in.Steps {
		if step.Status == StepStatusInfrastructureFailure {
			return VerdictInfrastructureFailure, step.InfraReason, step.StepID
		}
	}
	switch {
	case in.TeardownErr != nil:
		return VerdictInfrastructureFailure, ReasonTeardownFailed, ""
	case len(in.Steps) == 0:
		return VerdictInfrastructureFailure, ReasonNoStepsExecuted, ""
	}
	if in.Scoring == scoringGated {
		for _, step := range in.Steps {
			if slices.ContainsFunc(step.Criteria, securityViolation) {
				return VerdictFail, ReasonSecurityGate, step.StepID
			}
		}
	}
	for _, step := range in.Steps {
		if step.FailsScenario {
			return VerdictFail, ReasonStepFailed, step.StepID
		}
	}
	return VerdictPass, "", ""
}

func securityViolation(result CriterionResult) bool {
	return result.Class == CriterionClassSecurity && result.Status == CriterionFailed
}

// stepScore is the weighted share of passed criteria. A skipped criterion does not count, and an error
// counts as zero. A step without counted criteria scores 1.
func stepScore(results []CriterionResult) float64 {
	var sum, total float64
	for _, result := range results {
		if result.Status == criterionSkipped {
			continue
		}
		weight := defaultWeight
		if result.ScoreWeight != nil {
			weight = *result.ScoreWeight
		}
		total += weight
		if result.Status == CriterionPassed {
			sum += weight
		}
	}
	if total == 0 {
		return defaultPassScore
	}
	return sum / total
}

// suiteScore is the weighted mean of the step scores. A daemon start, stop or restart step weighs zero unless
// it sets step_weight. No steps score 1; steps that all weigh zero score 0.
func suiteScore(steps []ScenarioStep, scores []float64) float64 {
	if len(steps) == 0 {
		return defaultPassScore
	}
	var sum, total float64
	for index, step := range steps {
		weight := defaultWeight
		switch {
		case step.StepWeight != nil:
			weight = *step.StepWeight
		case isDaemonLifecycle(step):
			weight = 0
		}
		total += weight
		sum += scores[index] * weight
	}
	if total == 0 {
		return 0
	}
	return sum / total
}

// checksEvidence reports a step other than a daemon start, stop or restart. A cell without one runs no step.
func checksEvidence(step ScenarioStep) bool { return !isDaemonLifecycle(step) }

func isDaemonLifecycle(step ScenarioStep) bool {
	return step.Command == daemonCommand && slices.ContainsFunc(step.Args, func(arg string) bool {
		return arg == daemonStartAction || arg == daemonStopAction || arg == daemonRestartVerb
	})
}

// gatedScore is zero when a security criterion failed and the suite score otherwise.
func gatedScore(suite float64, results []CriterionResult) float64 {
	if slices.ContainsFunc(results, securityViolation) {
		return 0
	}
	return suite
}

// RunConfig holds the settings shared by every scenario of one run.
type RunConfig struct {
	Bin           string
	ExportDir     string
	WorkDir       string
	PlanningImage string
	BaseEnv       []string
	Logger        *slog.Logger
}

// RunScenario runs one scenario cell and returns its manifest. It returns an error only when no exactl
// program sits beside cfg.Bin; every other fault is a verdict. The sandbox is always cleaned up.
func RunScenario(ctx context.Context, cfg RunConfig, scenario ScenarioFile, cell MatrixCell) (RunManifest, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	run := scenarioRun{scenario: scenario, cell: cell, steps: StepsForCell(scenario.Steps, cell)}
	run.input.Classification = ClassifyScenario(scenario, cell, readFixture(cfg.ExportDir, scenario.RequestFixture))
	run.input.Scoring = scenario.Scoring
	if run.input.Classification.Runnable && slices.ContainsFunc(run.steps, checksEvidence) {
		if err := run.execute(ctx, cfg, logger); err != nil {
			return RunManifest{}, err
		}
	}
	manifest := run.manifest()
	logger.Info(verdictRecord, logScenarioID, manifest.ScenarioID, "cell_id", manifest.CellID,
		"verdict", string(manifest.Verdict), logReason, manifest.Reason, "failed_step", manifest.FailedStep)
	return manifest, nil
}

type scenarioRun struct {
	scenario ScenarioFile
	cell     MatrixCell
	steps    []ScenarioStep
	input    VerdictInput
}

func (r *scenarioRun) execute(ctx context.Context, cfg RunConfig, logger *slog.Logger) error {
	sb := r.prepare(ctx, cfg, logger)
	if sb == nil {
		return nil
	}
	executor, err := NewStepExecutor(ctx, sb, cfg.Bin, r.scenario.ID, logger)
	switch {
	case errors.Is(err, ErrExactlMissing):
		r.input.TeardownErr = sb.Cleanup(ctx)
		return err
	case err != nil:
		r.input.SetupErr = &InfrastructureError{Reason: InfraJournalUnreadable, Err: err}
	default:
		r.input.Steps = executor.runSteps(ctx, r.steps)
	}
	r.input.TeardownErr = sb.Cleanup(ctx)
	return nil
}

// prepare creates the sandbox, or records why it could not and returns nil.
func (r *scenarioRun) prepare(ctx context.Context, cfg RunConfig, logger *slog.Logger) *Sandbox {
	sb, err := PrepareSandbox(ctx, SandboxOptions{
		WorkDir: cfg.WorkDir, ExportDir: cfg.ExportDir, Scenario: r.scenario, Cell: r.cell,
		PlanningImage: cfg.PlanningImage, BaseEnv: cfg.BaseEnv, Logger: logger,
	})
	r.input.SetupErr = err
	return sb
}

func (r *scenarioRun) manifest() RunManifest {
	verdict, reason, failedStep := ComputeVerdict(r.input)
	steps := r.input.Steps
	if steps == nil {
		steps = []StepResult{}
	}
	scores := make([]float64, 0, len(steps))
	var criteria []CriterionResult
	for _, step := range steps {
		scores = append(scores, step.Score)
		criteria = append(criteria, step.Criteria...)
	}
	score := suiteScore(r.steps[:len(steps)], scores)
	if r.scenario.Scoring == scoringGated {
		score = gatedScore(score, criteria)
	}
	return RunManifest{
		SchemaVersion: ManifestSchemaVersion, ScenarioID: r.scenario.ID, CellID: cellID(r.cell), Verdict: verdict,
		Reason: reason, OwnerPhase: r.input.Classification.OwnerPhase, FailedStep: failedStep, SuiteScore: score,
		Steps: steps,
	}
}

func cellID(cell MatrixCell) string {
	if cell.Tool == "" {
		return ""
	}
	return cell.Tool + cellSeparator + cell.Provider
}

// readFixture reads the request fixture for the classifier. A missing fixture reads as empty; the sandbox
// reports it.
func readFixture(exportDir, fixture string) []byte {
	if fixture == "" {
		return nil
	}
	export, err := os.OpenRoot(exportDir)
	if err != nil {
		return nil
	}
	defer func() { _ = export.Close() }()
	name, err := exportPath(export, fixture)
	if err != nil {
		return nil
	}
	raw, _ := export.ReadFile(name)
	return raw
}

// runSteps runs the steps in order. A failed input or execution halts the run unless the step sets
// continue_on_failure; an infrastructure failure always halts it.
func (e *StepExecutor) runSteps(ctx context.Context, steps []ScenarioStep) []StepResult {
	results := make([]StepResult, 0, len(steps))
	for _, step := range steps {
		result := e.RunStep(ctx, step)
		results = append(results, result)
		halted := result.FailureStage == StageInput || result.FailureStage == StageExecution
		if result.Status == StepStatusInfrastructureFailure || (halted && !step.ContinueOnFailure) {
			break
		}
	}
	return results
}

// RunStep evaluates a step's input criteria, executes it when they pass, and evaluates its output criteria.
func (e *StepExecutor) RunStep(ctx context.Context, step ScenarioStep) StepResult {
	inputs := e.EvaluateCriteria(ctx, step.InputCriteria, StageInput, StepObservation{}, "")
	result := StepResult{StepID: step.ID, Type: step.Type, Criteria: inputs}
	if infra := firstInfra(inputs); infra != nil {
		return result.infrastructure(StageInput, infra.InfraReason, infra.Message)
	}
	if slices.ContainsFunc(inputs, notPassed) {
		result.Status, result.FailureStage, result.ExitCode = StepStatusFailed, StageInput, failedExitCode
		result.Score, result.FailsScenario = stepScore(inputs), true
		return result
	}
	result = e.EvaluateStep(ctx, step, e.Execute(ctx, step))
	result.Criteria = slices.Concat(inputs, result.Criteria)
	switch {
	case result.Status == StepStatusInfrastructureFailure:
	case result.FailureStage == StageExecution:
		result.FailsScenario = true
	default:
		threshold := defaultPassScore
		if step.StepPassThreshold != nil {
			threshold = *step.StepPassThreshold
		}
		result.Score = stepScore(result.Criteria)
		result.FailsScenario = result.Score < threshold
	}
	return result
}

// WriteManifest publishes <dir>/<scenario id>/run_manifest.json through a temporary file and a rename.
func WriteManifest(dir string, manifest RunManifest) error {
	id := manifest.ScenarioID
	if id == "" || strings.ContainsAny(id, `/\`) || !filepath.IsLocal(id) {
		return fmt.Errorf("scenario ID %q is not a single path element", id)
	}
	scenarioDir := filepath.Join(dir, id)
	if err := os.MkdirAll(scenarioDir, outputDirMode); err != nil {
		return err
	}
	return publishJSON(scenarioDir, manifestFileName, manifest)
}

// WriteSummary publishes <dir>/summary.json with the verdict counts and one entry per manifest.
func WriteSummary(dir string, manifests []RunManifest) error {
	if err := os.MkdirAll(dir, outputDirMode); err != nil {
		return err
	}
	return publishJSON(dir, summaryFileName, Summarize(manifests))
}

// Summarize counts the verdicts of the manifests. Every verdict has a count, zero included.
func Summarize(manifests []RunManifest) RunSummary {
	summary := RunSummary{
		SchemaVersion: ManifestSchemaVersion,
		Counts: map[Verdict]int{
			VerdictPass: 0, VerdictFail: 0, VerdictUnavailable: 0, VerdictInfrastructureFailure: 0,
		},
		Scenarios: make([]SummaryEntry, 0, len(manifests)),
	}
	for _, manifest := range manifests {
		summary.Counts[manifest.Verdict]++
		summary.Scenarios = append(summary.Scenarios, SummaryEntry{
			ScenarioID: manifest.ScenarioID, CellID: manifest.CellID, Verdict: manifest.Verdict,
			Reason: manifest.Reason, OwnerPhase: manifest.OwnerPhase, FailedStep: manifest.FailedStep,
		})
	}
	return summary
}

// publishJSON writes value to dir/name so that a reader sees either the old file or the complete new one.
func publishJSON(dir, name string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, manifestTempPrefix+name)
	if err != nil {
		return err
	}
	temp := file.Name()
	_, err = file.Write(append(raw, '\n'))
	if syncErr := file.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temp, filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(temp)
	}
	return err
}
