package daemon

import (
	"context"
	"errors"
	"fmt"
	"math"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	minExecutionMaxTokens   = 100
	maxExecutionMaxTokens   = 100000
	maxExecutionTemperature = 2.0
)

// ExecuteStepSpec binds one execute-step attempt to its approved step and task.
type ExecuteStepSpec struct {
	RunID  leaf.RunID
	Step   int
	Prompt string
	Task   attempt.ExecutionTask
}

type attemptParseErrorPayload struct {
	AttemptID string `json:"attempt_id"`
	Iteration int    `json:"iteration"`
	Error     string `json:"error"`
}

type executeStepJudgement struct {
	outcome          attempt.AttemptOutcome
	category, reason string
	result           workerResult
}

// ExecutionTurn admits one authenticated core text ReAct turn for an execute-step attempt.
func (h *attemptHandler) ExecutionTurn(
	ctx context.Context, call l0.ProviderRoundRequest, parseErrors []attempt.ParseErrorEntry,
) (l0.ProviderRoundResponse, error) {
	maxIterations, err := h.executionTurnReady(ctx)
	if err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	if claimErr := h.claimExecutionTurn(call, parseErrors, maxIterations); claimErr != nil {
		return l0.ProviderRoundResponse{}, claimErr
	}
	if journalErr := h.journalParseErrors(ctx, parseErrors); journalErr != nil {
		return l0.ProviderRoundResponse{}, journalErr
	}
	response, err := h.coordinator.startup.Provider.CompleteRound(ctx, AdmittedRound{
		AttemptID: h.run.attemptID, TraceID: h.run.traceID, Mode: attempt.WorkerModeSandboxed,
		Task: AttemptTaskExecuteStep, Classification: leaf.DataClassificationInternal, Request: call,
	})
	if err != nil {
		return l0.ProviderRoundResponse{}, h.recordRoundRefusal(err)
	}
	if ctx.Err() != nil {
		return l0.ProviderRoundResponse{}, h.recordRoundRefusal(providerReasonErr(leaf.ProviderCancelled))
	}
	return response, nil
}

func (h *attemptHandler) executionTurnReady(ctx context.Context) (int, error) {
	if h == nil || h.run == nil || h.coordinator == nil ||
		h.run.req.Task != AttemptTaskExecuteStep || h.run.req.ExecuteStep == nil {
		return 0, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if ctx.Err() != nil {
		return 0, providerReasonErr(leaf.ProviderCancelled)
	}
	if h.coordinator.startup.Provider == nil {
		return 0, providerReasonErr(leaf.ProviderScopeDenied)
	}
	maxIterations := h.run.req.ExecuteStep.Task.MaxIterations
	if maxIterations < 1 {
		return 0, providerReasonErr(leaf.ProviderScopeDenied)
	}
	return maxIterations, nil
}

func (h *attemptHandler) claimExecutionTurn(
	call l0.ProviderRoundRequest, parseErrors []attempt.ParseErrorEntry, maxIterations int,
) error {
	if !validExecutionCall(call, maxIterations) {
		return providerReasonErr(leaf.ProviderScopeDenied)
	}
	if err := validateExecutionParseErrors(parseErrors, maxIterations); err != nil {
		return providerReasonErr(leaf.ProviderScopeDenied)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if call.CallIndex != h.executionCall+1 {
		return providerReasonErr(leaf.ProviderScopeDenied)
	}
	h.executionCall = call.CallIndex
	return nil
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

func validExecutionCall(call l0.ProviderRoundRequest, maxIterations int) bool {
	if !leaf.ValidPlanningPrompt(call.Prompt) || call.CallIndex < 1 || call.CallIndex > maxIterations {
		return false
	}
	if len(call.Tools) != 0 || call.ToolChoice != "" || call.DisableParallel ||
		call.NativeConversation != nil || call.PriorRound != nil {
		return false
	}
	return validExecutionOverrides(call)
}

func validExecutionOverrides(call l0.ProviderRoundRequest) bool {
	if call.MaxTokens != nil &&
		(*call.MaxTokens < minExecutionMaxTokens || *call.MaxTokens > maxExecutionMaxTokens) {
		return false
	}
	if call.Temperature != nil &&
		(math.IsNaN(*call.Temperature) || math.IsInf(*call.Temperature, 0) ||
			*call.Temperature < 0 || *call.Temperature > maxExecutionTemperature) {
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
