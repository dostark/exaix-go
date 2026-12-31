package daemon

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Execute-step HITL journal actions.
const (
	// EventHitlCoveredByPlan records the approved tool coverage summary of one step.
	EventHitlCoveredByPlan = "hitl.covered_by_plan"
	// EventHitlWriteRefused records one uncovered write call refused by worker HITL.
	EventHitlWriteRefused = "hitl.write_refused"
)

// ExecuteStepSpec binds one execute-step attempt to its approved step and task.
type ExecuteStepSpec struct {
	RunID  leaf.RunID
	Step   int
	Prompt string
	Task   attempt.ExecutionTask
	// Native selects native tool turns. Nil is text mode.
	Native *NativeExecutionSpec
}

type attemptParseErrorPayload struct {
	AttemptID string `json:"attempt_id"`
	Iteration int    `json:"iteration"`
	Error     string `json:"error"`
}

type hitlWriteRefusedPayload struct {
	RunID leaf.RunID `json:"run_id"`
	Step  int        `json:"step"`
	Tool  string     `json:"tool"`
	Path  string     `json:"path"`
}

type hitlCoveredByPlanPayload struct {
	RunID   leaf.RunID `json:"run_id"`
	Step    int        `json:"step"`
	Tools   []string   `json:"tools"`
	Refused int        `json:"refused"`
}

type executeStepJudgement struct {
	outcome          attempt.AttemptOutcome
	category, reason string
	result           workerResult
}

// ExecutionTurn admits one authenticated ReAct turn for an execute-step attempt. In native mode the worker
// sends only its prompt and the tool results, and the daemon adds the tools and the replayed conversation.
func (h *attemptHandler) ExecutionTurn(
	ctx context.Context, call l0.ProviderRoundRequest, parseErrors []attempt.ParseErrorEntry,
	results []attempt.ToolResultEntry,
) (l0.ProviderRoundResponse, error) {
	spec, err := h.executionTurnReady(ctx)
	if err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	request, err := h.claimExecutionTurn(call, parseErrors, results, spec)
	if err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	if journalErr := h.journalParseErrors(ctx, parseErrors); journalErr != nil {
		return l0.ProviderRoundResponse{}, journalErr
	}
	classification := h.run.req.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	round := AdmittedRound{
		AttemptID: h.run.attemptID, TraceID: h.run.traceID, Mode: attempt.WorkerModeSandboxed,
		Task: AttemptTaskExecuteStep, Classification: classification, Request: request,
		// The prompt carries portal content, so the round never falls back to another destination.
		Restriction: leaf.RouteRestrictionPortalContent,
	}
	if spec.Native != nil {
		round.InputTokenLimit = spec.Native.PromptTokenLimit
	}
	response, err := h.coordinator.cfg.Provider.CompleteRound(ctx, round)
	if err != nil {
		return l0.ProviderRoundResponse{}, h.recordRoundRefusal(err)
	}
	if ctx.Err() != nil {
		return l0.ProviderRoundResponse{}, h.recordRoundRefusal(providerReasonErr(leaf.ProviderCancelled))
	}
	if spec.Native != nil {
		return h.admitNativeReply(response, spec.Native)
	}
	return response, nil
}

type runCommandSetup struct {
	workspace ExecutionWorkspace
	cfg       schemas.RunCommandConfig
	runner    CommandRunner
}

// RunCommand validates one worker run_command call, runs a daemon command container and
// parks the run for approval when the command reports a missing dependency.
func (h *attemptHandler) RunCommand(
	ctx context.Context, req RunCommandRequest,
) (RunCommandResult, error) {
	setup, err := h.commandRunSetup(req)
	if err != nil {
		return RunCommandResult{}, err
	}
	result, err := h.runCommandContainer(ctx, setup, req)
	if err != nil {
		return RunCommandResult{}, err
	}
	if failure := l0.ClassifyCommandFailure(
		result.ExitCode, result.Stdout+"\n"+result.Stderr,
	); failure == l0.RunCommandReasonDependencyUnavailable {
		return h.resolveDependencyUnavailable(ctx, setup, req)
	}
	return result, nil
}

func (h *attemptHandler) commandRunSetup(req RunCommandRequest) (runCommandSetup, error) {
	if h == nil || h.run == nil || h.coordinator == nil ||
		h.run.req.Task != AttemptTaskExecuteStep || h.run.req.ExecuteStep == nil ||
		!runCommandTaskEnabled(h.run.req.ExecuteStep.Task) {
		return runCommandSetup{}, errRunCommandDenied
	}
	workspace, ok := h.workspace.(ExecutionWorkspace)
	if !ok || workspace.WorkDir() == "" || workspace.DepsDir() == "" {
		return runCommandSetup{}, errRunCommandDenied
	}
	if err := validateRunCommandCall(req); err != nil {
		return runCommandSetup{}, err
	}
	cfg := h.coordinator.commandConfig().Config.Tools.RunCommand
	if !cfg.Enabled || attempt.ValidateImageDigest(cfg.Image) != nil {
		return runCommandSetup{}, errRunCommandDenied
	}
	runner := h.coordinator.cfg.CommandRunner
	if runner == nil {
		return runCommandSetup{}, errRunCommandDenied
	}
	return runCommandSetup{workspace: workspace, cfg: cfg, runner: runner}, nil
}

func validateRunCommandCall(req RunCommandRequest) error {
	if err := (l0.CommandPolicy{}).Validate(req.Command, req.Args); err != nil {
		return err
	}
	if req.Cwd != "" {
		if _, valid := l0.CanonicalWorkPath(req.Cwd); !valid {
			return errRunCommandDenied
		}
	}
	return nil
}

func (c *AttemptCoordinator) commandConfig() PlanningConfigSnapshot {
	if c.cfg.PlanningConfig != nil {
		return c.cfg.PlanningConfig()
	}
	return PlanningConfigSnapshot{}
}

func (h *attemptHandler) runCommandContainer(
	ctx context.Context, setup runCommandSetup, req RunCommandRequest,
) (result RunCommandResult, retErr error) {
	commandID, err := h.coordinator.cfg.NewID()
	if err != nil {
		return RunCommandResult{}, err
	}
	depsDir := setup.workspace.DepsDir()
	if handOverErr := h.handOverCommandDeps(ctx, depsDir); handOverErr != nil {
		if reclaimErr := h.reclaimCommandDeps(ctx, depsDir); reclaimErr != nil {
			return RunCommandResult{}, errors.Join(handOverErr, reclaimErr)
		}
		return RunCommandResult{}, handOverErr
	}
	defer func() {
		if reclaimErr := h.reclaimCommandDeps(ctx, depsDir); reclaimErr != nil {
			retErr = errors.Join(retErr, reclaimErr)
		}
	}()
	command := append([]string{req.Command}, req.Args...)
	raw, err := setup.runner.RunCommand(ctx, CommandRunSpec{
		CommandID: commandID, Command: command,
		WorkRoot: setup.workspace.WorkDir(), WorkDir: setup.workspace.WorkDir(),
		DepsRoot: depsDir, DepsDir: depsDir,
		Cwd: req.Cwd, Config: setup.cfg,
	})
	if err != nil {
		return RunCommandResult{}, err
	}
	return RunCommandResult(raw), nil
}

func (h *attemptHandler) handOverCommandDeps(ctx context.Context, depsDir string) error {
	if depsDir == "" {
		return nil
	}
	runtime := h.coordinator.seams.Runtime
	if runtime == nil {
		return errRunCommandDenied
	}
	if err := runtime.HandOverWork(ctx, depsDir); err != nil {
		return fmt.Errorf("%w: deps handover", errRunCommandDenied)
	}
	return nil
}

func (h *attemptHandler) reclaimCommandDeps(ctx context.Context, depsDir string) error {
	if depsDir == "" {
		return nil
	}
	runtime := h.coordinator.seams.Runtime
	if runtime == nil {
		return errRunCommandDenied
	}
	if err := runtime.ReclaimWork(context.WithoutCancel(ctx), depsDir); err != nil {
		return fmt.Errorf("%w: deps reclaim", errRunCommandDenied)
	}
	return nil
}

func (h *attemptHandler) resolveDependencyUnavailable(
	ctx context.Context, setup runCommandSetup, req RunCommandRequest,
) (RunCommandResult, error) {
	toolchain, detected := l0.DetectToolchain(req.Command)
	gate := h.coordinator.cfg.Dependencies
	if !detected || gate == nil {
		return RunCommandResult{}, errRunCommandDenied
	}
	payload := runCommandDepUnavailablePayload{
		RunID: h.run.req.RunID, TraceID: h.run.traceID,
		Reason: l0.RunCommandReasonDependencyUnavailable, Toolchain: string(toolchain),
	}
	if err := h.coordinator.appendRow(ctx, h.run, EventRunCommandDepUnavailable, payload); err != nil {
		return RunCommandResult{}, err
	}
	h.coordinator.logger.Warn(EventRunCommandDepUnavailable,
		fieldRunID, string(h.run.req.RunID), fieldTraceIDValue, h.run.traceID,
		fieldReasonCode, payload.Reason, fieldToolchain, payload.Toolchain)
	h.noteRequestedDependency(toolchain)
	approved, err := gate.AwaitApproval(ctx, DependencyRequest{
		RunID: h.run.req.RunID, TraceID: h.run.traceID, Step: h.run.req.Step,
		Toolchain: toolchain, WorkDir: setup.workspace.WorkDir(), DepsDir: setup.workspace.DepsDir(),
		Classification: h.run.req.Classification, Taint: h.run.req.DependencyTaint,
	})
	if err != nil {
		return RunCommandResult{}, err
	}
	if !approved {
		return RunCommandResult{}, errDependencyNotPending
	}
	h.clearRequestedDependencies()
	return h.runCommandContainer(ctx, setup, req)
}

func (h *attemptHandler) executionTurnReady(ctx context.Context) (*ExecuteStepSpec, error) {
	if h == nil || h.run == nil || h.coordinator == nil ||
		h.run.req.Task != AttemptTaskExecuteStep || h.run.req.ExecuteStep == nil {
		return nil, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if ctx.Err() != nil {
		return nil, providerReasonErr(leaf.ProviderCancelled)
	}
	if h.coordinator.cfg.Provider == nil {
		return nil, providerReasonErr(leaf.ProviderScopeDenied)
	}
	spec := h.run.req.ExecuteStep
	if spec.Task.MaxIterations < 1 {
		return nil, providerReasonErr(leaf.ProviderScopeDenied)
	}
	return spec, nil
}

func (h *attemptHandler) claimExecutionTurn(
	call l0.ProviderRoundRequest, parseErrors []attempt.ParseErrorEntry, results []attempt.ToolResultEntry,
	spec *ExecuteStepSpec,
) (l0.ProviderRoundRequest, error) {
	if !validExecutionCall(call, spec.Task) {
		return l0.ProviderRoundRequest{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if err := validateExecutionParseErrors(parseErrors, spec.Task.MaxIterations); err != nil {
		return l0.ProviderRoundRequest{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if call.CallIndex != h.executionCall+1 || (spec.Native == nil && len(results) != 0) {
		return l0.ProviderRoundRequest{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if spec.Native != nil {
		request, err := h.native.claim(call, results, spec)
		if err != nil {
			return l0.ProviderRoundRequest{}, h.refuseNativeRound(call.CallIndex, err)
		}
		call = request
	}
	h.executionCall = call.CallIndex
	return call, nil
}

func (h *attemptHandler) journalParseErrors(
	ctx context.Context, parseErrors []attempt.ParseErrorEntry,
) error {
	for _, entry := range parseErrors {
		payload := attemptParseErrorPayload{
			AttemptID: h.run.attemptID, Iteration: entry.Iteration, Error: entry.Error,
		}
		if err := h.coordinator.appendRow(ctx, h.run, leaf.ReactEventActionParseFailed, payload); err != nil {
			return providerReasonErr(leaf.ProviderAuditUnavailable)
		}
	}
	return nil
}

func (h *attemptHandler) recordRoundRefusal(err error) error {
	reason := leaf.ProviderErrorReason
	if refusal, ok := errors.AsType[*attempt.ProviderError](err); ok {
		reason = refusal.Reason()
	}
	h.mu.Lock()
	h.providerRefusal = reason
	h.mu.Unlock()
	return providerReasonErr(reason)
}

func validExecutionCall(call l0.ProviderRoundRequest, task attempt.ExecutionTask) bool {
	if !leaf.ValidPlanningPrompt(call.Prompt) || call.CallIndex < 1 || call.CallIndex > task.MaxIterations {
		return false
	}
	if len(call.Tools) != 0 || call.ToolChoice != "" || call.DisableParallel ||
		call.NativeConversation != nil || call.PriorRound != nil {
		return false
	}
	return validExecutionOverrides(call, task)
}

func validExecutionOverrides(call l0.ProviderRoundRequest, task attempt.ExecutionTask) bool {
	if call.MaxTokens == nil || *call.MaxTokens != int64(task.MaxTokens) ||
		*call.MaxTokens < minExecutionMaxTokens || *call.MaxTokens > maxExecutionMaxTokens {
		return false
	}
	if call.Temperature == nil || *call.Temperature != task.Temperature ||
		math.IsNaN(*call.Temperature) || math.IsInf(*call.Temperature, 0) ||
		*call.Temperature < 0 || *call.Temperature > maxExecutionTemperature {
		return false
	}
	return true
}

func validateExecutionParseErrors(entries []attempt.ParseErrorEntry, maxIterations int) error {
	if err := attempt.ValidateWorkerReport(attempt.WorkerReport{ParseErrors: entries}, maxIterations); err != nil {
		return err
	}
	for _, entry := range entries {
		if !validExecutionReportText(entry.Error) {
			return attempt.ErrInvalidWorkerReport
		}
	}
	return nil
}

func validateExecuteStepReport(report attempt.WorkerReport, maxIterations int) error {
	if maxIterations < 1 {
		return fmt.Errorf("%w: max iterations", attempt.ErrInvalidWorkerReport)
	}
	if err := attempt.ValidateWorkerReport(report, maxIterations); err != nil {
		return err
	}
	for _, call := range report.RefusedCalls {
		if !l0.IsExecutionWriteTool(call.Tool) {
			return fmt.Errorf("%w: refused call tool", attempt.ErrInvalidWorkerReport)
		}
		if _, ok := l0.CanonicalWorkPath(call.Path); !ok {
			return fmt.Errorf("%w: refused call path", attempt.ErrInvalidWorkerReport)
		}
	}
	for _, entry := range report.ParseErrors {
		if !validExecutionReportText(entry.Error) {
			return fmt.Errorf("%w: parse error text", attempt.ErrInvalidWorkerReport)
		}
	}
	return nil
}

func validExecutionReportText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

func executeStepMaxIterations(req AttemptRunRequest) int {
	if req.ExecuteStep == nil {
		return 0
	}
	return req.ExecuteStep.Task.MaxIterations
}

func executeStepCategory(
	run *attemptRun, category, reason string, result workerResult,
) (resultCategory, resultReason string, reportValid bool) {
	if result.report == nil {
		if category == AttemptCategoryCancelled {
			return category, AttemptReasonAttemptCancelled, false
		}
		if reason == attempt.OutcomeTimedOut {
			return AttemptCategoryFailed, AttemptReasonAttemptTimeout, false
		}
		return AttemptCategoryFailed, AttemptReasonAttemptFailed, false
	}
	if err := validateExecuteStepReport(*result.report, executeStepMaxIterations(run.req)); err != nil {
		if category == AttemptCategoryCancelled {
			return category, AttemptReasonAttemptCancelled, false
		}
		return AttemptCategoryFailed, AttemptReasonAttemptFailed, false
	}
	if category == AttemptCategoryCancelled {
		return category, AttemptReasonAttemptCancelled, true
	}
	if category == AttemptCategoryFailed {
		if result.refusal.Valid() {
			return category, string(result.refusal), true
		}
		if reason == attempt.OutcomeTimedOut {
			return category, AttemptReasonAttemptTimeout, true
		}
		return category, AttemptReasonAttemptFailed, true
	}
	return category, reason, true
}

func checkExecuteStepResult(
	staging attempt.StagingReport, report attempt.WorkerReport, category string,
) bool {
	if report.StepResultSHA256 == "" {
		return category != AttemptCategoryCompleted && len(staging.Entries) == 0
	}
	if len(staging.Entries) != 1 {
		return false
	}
	entry := staging.Entries[0]
	return entry.RelPath == attempt.StepResultFilename && entry.SHA256 == string(report.StepResultSHA256)
}

func (c *AttemptCoordinator) journalTerminalParseErrors(
	ctx context.Context, run *attemptRun, entries []attempt.ParseErrorEntry,
) error {
	for _, entry := range entries {
		payload := attemptParseErrorPayload{
			AttemptID: run.attemptID, Iteration: entry.Iteration, Error: entry.Error,
		}
		if err := c.appendRow(ctx, run, leaf.ReactEventActionParseFailed, payload); err != nil {
			return err
		}
	}
	return nil
}

func (c *AttemptCoordinator) journalHitlEvents(
	ctx context.Context, run *attemptRun, result workerResult, reportValid bool,
) error {
	if run == nil || run.req.ExecuteStep == nil {
		return nil
	}
	if result.reportRejected || (result.report != nil && !reportValid) {
		return nil
	}
	refused, err := c.journalHitlRefusals(ctx, run, result.report, reportValid)
	if err != nil {
		return err
	}
	payload := hitlCoveredByPlanPayload{
		RunID:   run.req.RunID,
		Step:    run.req.Step,
		Tools:   approvedStepToolNames(run.req.ExecuteStep.Task.Actions),
		Refused: refused,
	}
	return c.appendRow(ctx, run, EventHitlCoveredByPlan, payload)
}

func (c *AttemptCoordinator) journalHitlRefusals(
	ctx context.Context, run *attemptRun, report *attempt.WorkerReport, reportValid bool,
) (int, error) {
	if !reportValid || report == nil {
		return 0, nil
	}
	refused := 0
	for _, call := range report.RefusedCalls {
		canonicalPath, ok := l0.CanonicalWorkPath(call.Path)
		if !ok || len(canonicalPath) > attempt.MaxRefusedPathBytes {
			continue
		}
		payload := hitlWriteRefusedPayload{
			RunID: run.req.RunID,
			Step:  run.req.Step,
			Tool:  l0.CanonicalizeToolName(call.Tool),
			Path:  canonicalPath,
		}
		if err := c.appendRow(ctx, run, EventHitlWriteRefused, payload); err != nil {
			return 0, err
		}
		refused++
	}
	return refused, nil
}

func approvedStepToolNames(actions []attempt.ExecutionAction) []string {
	seen := make(map[string]struct{}, len(actions))
	tools := make([]string, 0, len(actions))
	for _, action := range actions {
		name := l0.CanonicalizeToolName(action.Tool)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		tools = append(tools, name)
	}
	slices.Sort(tools)
	return tools
}

// workerResult holds what one worker reported and the last provider refusal that it received.
type workerResult struct {
	report                *attempt.WorkerReport
	reportRejected        bool
	refusal               leaf.ProviderReason
	requestedDependencies []string
}
