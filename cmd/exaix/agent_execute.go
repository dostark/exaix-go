package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

const (
	agentExecuteWord           = "execute-step"
	agentExecuteErrPrefix      = "agent execute-step error: "
	agentExecuteBudgetInvalid  = "execution_timeout_invalid"
	agentExecuteTempPattern    = ".step-result-*.json"
	agentExecuteWorkInvalid    = "work_invalid"
	agentExecuteExchangeFailed = "execution_exchange_failed"
	agentExecuteResultFailed   = "No actions generated in ReAct iteration"
	agentExecuteIterationFmt   = "Reached maximum iterations (%d) without completing task"
	agentExecuteToolBudgetFmt  = "Exceeded maximum tool calls (%d)"
	executionAssetCount        = 2
	// The result keeps this much of the last answer. JSON needs at most 6 bytes for a rune, so 100 written files
	// with the longest paths also fit in attempt.MaxStepResultBytes.
	maxStepAnswerRunes = 4096

	execOutcomeCompleted            = "completed"
	execOutcomeFailed               = "failed"
	execOutcomeMaxIterationsReached = "max_iterations_reached"
	execRoleThought                 = "thought"
	execRoleAction                  = "action"
	execRoleResult                  = "result"
)

// agentExpectedMountsForWork returns the expected root and asset mounts plus the work mount when set.
func agentExpectedMountsForWork(assets, work string) []string {
	mounts := agentExpectedMounts()
	if len(mounts) > 1 {
		mounts[1] = assets
	}
	if work != "" {
		mounts = append(mounts, work)
	}
	return mounts
}

func runAgentExecute(ctx context.Context, paths agentCompletePaths, stderr io.Writer) int {
	token := os.Getenv(attempt.EnvAttemptToken)
	if token == "" {
		return writeLine(stderr, agentExecuteErrPrefix+agentProbeTokenMissing, exitFailure)
	}
	ms, err := strconv.ParseInt(os.Getenv(attempt.EnvCompletionTimeoutMS), 10, 64)
	if err != nil || ms <= 0 || !daemon.ValidAttemptTimeoutMS(ms) {
		return writeLine(stderr, agentExecuteErrPrefix+agentExecuteBudgetInvalid, exitFailure)
	}
	prepared, failure := paths.prepareAndConfine()
	if failure != agentConfinementOK {
		return writeLine(stderr, agentExecuteErrPrefix+agentConfinementReason(failure, false), exitFailure)
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
	defer cancel()
	result, reason := executeStepAndStage(callCtx, prepared, token)
	if reason != "" {
		return writeLine(stderr, agentExecuteErrPrefix+reason, exitFailure)
	}
	if result.Outcome != execOutcomeCompleted {
		return writeLine(stderr, agentExecuteErrPrefix+result.Answer, exitFailure)
	}
	return exitOK
}

func executeStepAndStage(
	ctx context.Context, paths agentCompletePaths, token string,
) (result attempt.StepResult, reason string) {
	task, digests, failure := loadExecutionAssets(paths)
	if failure != "" {
		return attempt.StepResult{}, failure
	}
	if !filepath.IsAbs(paths.work) {
		return attempt.StepResult{}, agentExecuteWorkInvalid
	}
	workRoot, err := os.OpenRoot(paths.work)
	if err != nil {
		return attempt.StepResult{}, agentExecuteWorkInvalid
	}
	defer func() { _ = workRoot.Close() }()
	executor := newCoreToolExecutorWithActions(workRoot, task.Actions)
	executor.maxFileBytes = task.MaxFileBytes
	executor.grepMaxResults, executor.grepExcludeDirs = task.GrepMaxResults, task.GrepExcludeDirs
	executor.options = l0.CoreExecutionOptions{RunCommandEnabled: taskAllowsRunCommand(task)}
	if executor.options.RunCommandEnabled {
		executor.runCommand = workerRunCommand(paths.socket, token)
	}
	result, parseErrors := runReactLoop(ctx, paths.socket, token, task, executor)
	data, err := attempt.EncodeStepResult(result)
	if err != nil {
		return result, agentProbeWriteFailed
	}
	if writeErr := writeExecutionResult(paths.staging, data); writeErr != nil {
		return result, agentProbeWriteFailed
	}
	digest := sha256.Sum256(data)
	report := attempt.WorkerReport{
		Assets: digests, AssetsReadOnly: true,
		SeccompProfileSHA256: workerSeccompProfileSHA256(),
		StepResultSHA256:     leaf.Digest(hex.EncodeToString(digest[:])),
		RefusedCalls:         executor.RefusedCalls(),
		ParseErrors:          parseErrors,
	}
	resp, err := workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpReportResult, Token: token, Report: &report,
	})
	if err != nil || !resp.OK {
		return result, agentProbeReportRefused
	}
	return result, ""
}

func loadExecutionAssets(
	paths agentCompletePaths,
) (attempt.ExecutionTask, []attempt.AssetDigest, string) {
	digests, err := digestAssets(paths.assets)
	if err != nil || !executionAssetDigests(digests) || !assetsReadOnly(paths.assets, paths.mounts) {
		return attempt.ExecutionTask{}, nil, agentProbeAssetsInvalid
	}
	taskBytes, err := readExecutionAsset(paths.assets, attempt.ExecutionTaskPath, attempt.MaxStepTaskBytes)
	if err != nil {
		return attempt.ExecutionTask{}, nil, agentProbeAssetsInvalid
	}
	promptBytes, err := readExecutionAsset(
		paths.assets, attempt.ExecutionPromptPath, attempt.MaxExecutionPromptBytes,
	)
	if err != nil {
		return attempt.ExecutionTask{}, nil, agentProbeAssetsInvalid
	}
	task, err := attempt.DecodeExecutionTask(taskBytes)
	if err != nil {
		return attempt.ExecutionTask{}, nil, agentProbeAssetsInvalid
	}
	prompt := string(promptBytes)
	if !utf8.ValidString(prompt) || prompt == "" || len(prompt) > attempt.MaxExecutionPromptBytes {
		return attempt.ExecutionTask{}, nil, agentProbeAssetsInvalid
	}
	expected, err := l0.BuildExecutionPrompt(executionPromptInput(task, nil))
	if err != nil || expected != prompt {
		return attempt.ExecutionTask{}, nil, agentProbeAssetsInvalid
	}
	return task, digests, ""
}

func executionAssetDigests(digests []attempt.AssetDigest) bool {
	if len(digests) != executionAssetCount {
		return false
	}
	paths := make([]string, 0, len(digests))
	for _, digest := range digests {
		paths = append(paths, digest.Path)
	}
	return slices.Contains(paths, attempt.ExecutionTaskPath) &&
		slices.Contains(paths, attempt.ExecutionPromptPath)
}

func readExecutionAsset(assets, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(assets)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, attempt.ErrInvalidExecutionTask
	}
	file, err := root.OpenFile(name, os.O_RDONLY|agentWorkOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, attempt.ErrInvalidExecutionTask
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit || int64(len(data)) != info.Size() {
		return nil, attempt.ErrInvalidExecutionTask
	}
	return data, nil
}

func writeExecutionResult(staging string, data []byte) error {
	file, err := os.CreateTemp(staging, agentExecuteTempPattern)
	if err != nil {
		return err
	}
	tempName := file.Name()
	defer func() { _ = os.Remove(tempName) }()
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if closeErr := file.Close(); closeErr != nil {
		return closeErr
	}
	return os.Rename(tempName, filepath.Join(staging, attempt.StepResultFilename))
}

func executionPromptInput(task attempt.ExecutionTask, history []l0.HistoryEntry) l0.PromptInput {
	return l0.PromptInput{
		SystemPrompt:    task.Prompt.SystemPrompt,
		Role:            task.Prompt.Role,
		Capabilities:    strings.Join(task.Prompt.Capabilities, ", "),
		Request:         task.Prompt.Request,
		Plan:            task.Prompt.Plan,
		ApprovedActions: task.Prompt.ApprovedActions,
		Portal:          task.Prompt.Portal,
		TraceID:         task.Prompt.TraceID,
		PortalContext:   task.Prompt.PortalContext,
		Skills:          task.Prompt.Skills,
		ToolGuidance:    task.Prompt.ToolGuidance,
		History:         history,
		HistoryMaxRunes: task.HistoryMaxRunes,
		VisibleTools:    task.AllowedTools,
		NativeTools:     task.NativeReplay != "",
	}
}

func taskAllowsRunCommand(task attempt.ExecutionTask) bool {
	return slices.Contains(task.AllowedTools, string(leaf.ToolRunCommand))
}

type reactLoop struct {
	ctx        context.Context
	socket     string
	token      string
	task       attempt.ExecutionTask
	executor   *coreToolExecutor
	history    []l0.HistoryEntry
	written    map[string]struct{}
	pending    []attempt.ParseErrorEntry
	results    []attempt.ToolResultEntry // answers to the tool calls of the last native reply
	toolCalls  int
	iterations int
}

func runReactLoop(
	ctx context.Context, socket, token string, task attempt.ExecutionTask, executor *coreToolExecutor,
) (attempt.StepResult, []attempt.ParseErrorEntry) {
	loop := &reactLoop{
		ctx: ctx, socket: socket, token: token, task: task, executor: executor,
		written: map[string]struct{}{},
	}
	for iteration := 1; iteration <= task.MaxIterations; iteration++ {
		loop.iterations = iteration
		if result, done := loop.runTurn(iteration); done {
			return result, loop.pending
		}
	}
	return loop.finish(execOutcomeMaxIterationsReached,
		fmt.Sprintf(agentExecuteIterationFmt, task.MaxIterations)), loop.pending
}

func (l *reactLoop) finish(outcome, answer string) attempt.StepResult {
	files := make([]string, 0, len(l.written))
	for path := range l.written {
		files = append(files, path)
	}
	slices.Sort(files)
	return attempt.StepResult{
		SchemaVersion: 1, Answer: l0.TruncateRunes(answer, maxStepAnswerRunes), Iterations: l.iterations,
		ToolCalls: l.toolCalls, Files: files, Outcome: outcome,
	}
}

func (l *reactLoop) runTurn(iteration int) (attempt.StepResult, bool) {
	round, failure := l.requestTurn(iteration)
	if failure != nil {
		return *failure, true
	}
	return l.handleResponse(iteration, round)
}

func (l *reactLoop) requestTurn(iteration int) (l0.ProviderRoundResponse, *attempt.StepResult) {
	prompt, err := l0.BuildExecutionPrompt(executionPromptInput(l.task, l.history))
	if err != nil {
		result := l.finish(execOutcomeFailed, err.Error())
		return l0.ProviderRoundResponse{}, &result
	}
	maxTokens := int64(l.task.MaxTokens)
	temperature := l.task.Temperature
	raw, err := workeripc.EncodeExecutionRequest(l0.ProviderRoundRequest{
		Prompt: prompt, CallIndex: iteration, MaxTokens: &maxTokens, Temperature: &temperature,
	})
	if err != nil {
		result := l.finish(execOutcomeFailed, err.Error())
		return l0.ProviderRoundResponse{}, &result
	}
	resp, err := workeripc.Send(l.ctx, l.socket, workeripc.Request{
		Op: attempt.IPCOpExecutionComplete, Token: l.token, Execution: &raw, ParseErrors: l.pending,
		ToolResults: l.results,
	})
	l.pending, l.results = make([]attempt.ParseErrorEntry, 0), nil
	if err != nil {
		reason := agentExecuteExchangeFailed
		if errors.Is(err, workeripc.ErrExecutionFrame) {
			reason = workeripc.ErrExecutionFrame.Error()
		}
		result := l.finish(execOutcomeFailed, reason)
		return l0.ProviderRoundResponse{}, &result
	}
	if !resp.OK {
		failure := resp.Error
		if failure == "" {
			failure = string(leaf.ProviderErrorReason)
		}
		result := l.finish(execOutcomeFailed, failure)
		return l0.ProviderRoundResponse{}, &result
	}
	if resp.Execution == nil {
		result := l.finish(execOutcomeFailed, string(leaf.ProviderResponseInvalid))
		return l0.ProviderRoundResponse{}, &result
	}
	round, err := workeripc.DecodeExecutionResponse(*resp.Execution)
	if err != nil {
		result := l.finish(execOutcomeFailed, string(leaf.ProviderResponseInvalid))
		return l0.ProviderRoundResponse{}, &result
	}
	return round, nil
}

func (l *reactLoop) handleResponse(
	iteration int, round l0.ProviderRoundResponse,
) (attempt.StepResult, bool) {
	if l.task.NativeReplay != "" {
		return l.handleNativeResponse(round)
	}
	parsed := l0.ParseReActResponse(round.Content, l.executor.options)
	l.pending = appendExecutionParseErrors(l.pending, iteration, parsed.ParseErrors)
	if parsed.Thought != "" {
		l.addHistory(execRoleThought, parsed.Thought)
	}
	if parsed.IsComplete && len(parsed.Actions) == 0 {
		return l.finish(execOutcomeCompleted, round.Content), true
	}
	if len(parsed.Actions) == 0 {
		return l.finish(execOutcomeFailed, agentExecuteResultFailed), true
	}
	if l.toolCalls+len(parsed.Actions) > l.task.MaxToolCalls {
		return l.finish(execOutcomeFailed,
			fmt.Sprintf(agentExecuteToolBudgetFmt, l.task.MaxToolCalls)), true
	}
	allSucceeded, failure := l.executeActions(parsed.Actions)
	if failure != nil {
		return *failure, true
	}
	if parsed.IsComplete && allSucceeded {
		return l.finish(execOutcomeCompleted, round.Content), true
	}
	return attempt.StepResult{}, false
}

func (l *reactLoop) executeActions(actions []l0.ReactAction) (bool, *attempt.StepResult) {
	allSucceeded := true
	for _, action := range actions {
		canonical, err := l0.CanonicalizeCoreExecutionCall(action.Tool, action.Params, l.executor.options)
		if err != nil {
			result := l.finish(execOutcomeFailed, fmt.Sprintf(coreToolUnsupportedFmt, action.Tool))
			return false, &result
		}
		result := executeCoreTool(l.ctx, l.executor, l0.ProviderToolCall{
			ID: fmt.Sprintf("call-%d", l.toolCalls+1), Name: action.Tool, Input: action.Params,
		})
		l.toolCalls++
		if !result.Success {
			allSucceeded = false
		}
		l.recordAction(action, canonical, result)
		if l.ctx.Err() != nil {
			failure := l.finish(execOutcomeFailed, coreContextErrorText(l.ctx.Err()))
			return false, &failure
		}
	}
	return allSucceeded, nil
}

func (l *reactLoop) recordAction(
	action l0.ReactAction, canonical l0.CanonicalizedToolCall, result l0.ToolResult,
) {
	if result.Success {
		l.recordWrittenFile(action)
	}
	if l.task.NativeReplay == attempt.NativeReplayConversation {
		return // the daemon replays the calls and the results
	}
	paramsJSON, _ := json.Marshal(canonical.Params)
	l.addHistory(execRoleAction, leaf.ReactCallingToolPrefix+canonical.Name+"("+string(paramsJSON)+")")
	l.addHistory(execRoleResult, l0.FormatToolResultHistoryLine(
		canonical.Name, executionToolResultContent(result), l.task.ToolResultHistoryMaxChars,
	))
}

func (l *reactLoop) addHistory(role, content string) {
	l.history = l0.AppendHistory(l.history, l0.HistoryEntry{Role: role, Content: content}, l.task.HistoryMaxRunes)
}

// recordWrittenFile adds the file that a successful write, patch, move or copy made or changed. A move
// removes its source from the list.
func (l *reactLoop) recordWrittenFile(action l0.ReactAction) {
	write, ok, err := l0.ExecutionWriteCallOf(action.Tool, action.Params)
	if err != nil || !ok {
		return
	}
	if write.Tool == string(leaf.ToolMoveFile) {
		delete(l.written, write.Source)
	}
	switch write.Tool {
	case string(leaf.ToolWriteFile), string(leaf.ToolPatchFile),
		string(leaf.ToolMoveFile), string(leaf.ToolCopyFile):
		l.written[write.Target] = struct{}{}
	}
}

func executionToolResultContent(result l0.ToolResult) string {
	if result.Success {
		if len(result.Data) == 0 {
			return "{}"
		}
		return string(result.Data)
	}
	if result.Error != nil {
		return *result.Error
	}
	return "Unknown error"
}

func appendExecutionParseErrors(
	pending []attempt.ParseErrorEntry, iteration int, messages []string,
) []attempt.ParseErrorEntry {
	seen := make(map[string]struct{}, len(pending))
	for _, entry := range pending {
		seen[fmt.Sprintf("%d\x00%s", entry.Iteration, entry.Error)] = struct{}{}
	}
	for _, message := range messages {
		if len(pending) >= attempt.MaxReportedParseErrors {
			break
		}
		message = truncateExecutionError(message)
		if message == "" {
			continue
		}
		key := fmt.Sprintf("%d\x00%s", iteration, message)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		pending = append(pending, attempt.ParseErrorEntry{Iteration: iteration, Error: message})
	}
	return pending
}

func truncateExecutionError(message string) string {
	if len(message) <= attempt.MaxParseErrorBytes {
		return message
	}
	cut := message[:attempt.MaxParseErrorBytes]
	for cut != "" && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}
