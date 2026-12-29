package attempt

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// AttemptTaskExecuteStep names the worker task that executes one approved plan step.
	AttemptTaskExecuteStep = "execute-step"
	// ContainerWorkDir is the writable work directory mount inside an execute-step worker.
	ContainerWorkDir = "/work"
	// ContainerDepsDir is the read-only host-prefetched dependency cache mount in command containers.
	ContainerDepsDir = "/deps"
	// ExecutionPromptPath names the rendered prompt asset relative to the assets mount.
	ExecutionPromptPath = "task/prompt.txt"
	// ExecutionTaskPath names the strict task asset relative to the assets mount.
	ExecutionTaskPath = "task/step.json"
	// StepResultFilename is the fixed staged result file name.
	StepResultFilename = "step_result.json"
	// MaxExecutionPromptBytes bounds the rendered execute-step prompt.
	MaxExecutionPromptBytes = leaf.MaxPlanningPromptBytes
	// MaxStepTaskBytes bounds the encoded execute-step task asset.
	MaxStepTaskBytes int64 = 2 << 20
	// MaxStepResultBytes bounds the encoded execute-step result asset.
	MaxStepResultBytes int64 = 256 << 10
	// DefaultExecutionMaxToolCalls is the fixed core tool-call budget.
	DefaultExecutionMaxToolCalls = 100
	// DefaultExecutionMaxFileBytes is the default byte bound of one file.
	DefaultExecutionMaxFileBytes int64 = 4 << 20
	// MinExecutionMaxFileBytes is the smallest file byte bound of a task.
	MinExecutionMaxFileBytes int64 = 1024
	// MaxExecutionMaxFileBytes is the largest file byte bound of a task.
	MaxExecutionMaxFileBytes int64 = 32 << 20
	// MinExecutionGrepResults is the smallest text search match limit of a task.
	MinExecutionGrepResults = 1
	// MaxExecutionGrepResults is the largest text search match limit of a task.
	MaxExecutionGrepResults = 200
	// MaxRefusedCalls bounds the refused write-call entries of one report.
	MaxRefusedCalls = 16
	// MaxRefusedPathBytes bounds the canonical path of one refused call.
	MaxRefusedPathBytes = 512
	// MaxReportedParseErrors bounds the parse-error entries of one report.
	MaxReportedParseErrors = 16
	// MaxParseErrorBytes bounds one reported parse-error text.
	MaxParseErrorBytes = 512
	// MaxToolResultEntries bounds the tool results of one native turn.
	MaxToolResultEntries = 128
	// MaxToolResultBytes bounds the content of one tool result.
	MaxToolResultBytes = 64 << 10
	// NativeReplayGroupedRound is the replay mode whose prompt has the history and whose daemon adds the last round.
	NativeReplayGroupedRound = "grouped_round"
	// NativeReplayConversation is the replay mode that repeats the first prompt. The daemon adds the conversation.
	NativeReplayConversation = "native_conversation"
	// IPCOpExecutionComplete names the authenticated worker execution-turn operation.
	IPCOpExecutionComplete = "execution_complete"
	// IPCOpRunCommand names the authenticated worker command-execution operation.
	IPCOpRunCommand = "run_command"

	maxExecutionIterations   = 100
	minExecutionTokens       = 100
	maxExecutionTokens       = 100000
	maxExecutionTemp         = 2.0
	minExecutionResultLine   = 200
	maxExecutionResultLine   = 100000
	maxExecutionCallsPerTurn = 20
	maxExecutionHistory      = 4000000
	maxWorkPathDepth         = 64
	executionSchemaV1        = 1
)

const (
	executionOutcomeCompleted            = "completed"
	executionOutcomeMaxIterationsReached = "max_iterations_reached"
	executionOutcomeFailed               = "failed"
)

// ErrInvalidExecutionTask reports an execute-step task asset outside its strict schema.
var ErrInvalidExecutionTask = errors.New("execution_task_invalid")

// ErrExecutionTaskTooLarge reports a valid task whose encoding is over MaxStepTaskBytes.
var ErrExecutionTaskTooLarge = fmt.Errorf("%w: encoded task is too large", ErrInvalidExecutionTask)

// ErrInvalidStepResult reports a staged execute-step result outside its strict schema.
var ErrInvalidStepResult = errors.New("step_result_invalid")

// ErrInvalidWorkerReport reports untrusted execution fields outside their bounds.
var ErrInvalidWorkerReport = errors.New("worker_report_invalid")

// ExecutionAction is one approved action carried in an execute-step task.
type ExecutionAction struct {
	Tool        string          `json:"tool"`
	Params      json.RawMessage `json:"params"` // strict JSON object
	Description *string         `json:"description,omitempty"`
}

// ExecutionPrompt carries the prompt inputs of one execute-step task.
type ExecutionPrompt struct {
	SystemPrompt string   `json:"system_prompt"`
	Role         string   `json:"role"`
	Capabilities []string `json:"capabilities"`
	Request      string   `json:"request"`
	Plan         string   `json:"plan"`
	// ApprovedActions is a required string. It is empty when the step has no action.
	ApprovedActions string `json:"approved_actions"`
	Portal          string `json:"portal"`
	TraceID         string `json:"trace_id"`
	// PortalContext, Skills and ToolGuidance are required strings and can be empty.
	PortalContext string `json:"portal_context"`
	Skills        string `json:"skills"`
	ToolGuidance  string `json:"tool_guidance"`
}

// ExecutionTask is the strict task/step.json asset of an execute-step attempt.
type ExecutionTask struct {
	SchemaVersion             int               `json:"schema_version"`
	RunID                     leaf.RunID        `json:"run_id"`
	RequestID                 leaf.RequestID    `json:"request_id"`
	Step                      int               `json:"step"`
	Title                     string            `json:"title"`
	Prompt                    ExecutionPrompt   `json:"prompt"`
	Actions                   []ExecutionAction `json:"actions"`
	AllowedTools              []string          `json:"allowed_tools"`
	MaxIterations             int               `json:"max_iterations"`
	MaxToolCalls              int               `json:"max_tool_calls"`
	MaxFileBytes              int64             `json:"max_file_bytes"`
	GrepMaxResults            int               `json:"grep_max_results"`
	GrepExcludeDirs           []string          `json:"grep_exclude_dirs"` // required; can be empty
	ToolResultHistoryMaxChars int               `json:"tool_result_history_max_chars"`
	HistoryMaxRunes           int               `json:"history_max_runes"` // zero sets no bound for the section
	Temperature               float64           `json:"temperature"`
	MaxTokens                 int               `json:"max_tokens"`
	NativeReplay              string            `json:"native_replay"`      // empty selects text mode
	MaxCallsPerTurn           int               `json:"max_calls_per_turn"` // zero in text mode
}

// StepResult is the strict staged step_result.json asset of an execute-step attempt.
type StepResult struct {
	SchemaVersion int      `json:"schema_version"`
	Answer        string   `json:"answer"`
	Iterations    int      `json:"iterations"`
	ToolCalls     int      `json:"tool_calls"`
	Files         []string `json:"files"`
	Outcome       string   `json:"outcome"` // completed, max_iterations_reached, failed
}

// RefusedCall records one write-class tool call refused before execution.
type RefusedCall struct {
	Tool string `json:"tool"`
	Path string `json:"path"`
}

// ParseErrorEntry records one model-turn parse error reported by a worker.
type ParseErrorEntry struct {
	Iteration int    `json:"iteration"`
	Error     string `json:"error"`
}

// ToolResultEntry answers one tool call of the last native round.
type ToolResultEntry struct {
	ID      string `json:"id"`
	Content string `json:"content"`
	IsError bool   `json:"is_error"`
}

// EncodeStepResult returns the canonical encoding of a valid step result.
func EncodeStepResult(result StepResult) ([]byte, error) {
	if err := validateStepResult(result); err != nil {
		return nil, err
	}
	data, err := jsonv2.Marshal(result)
	if err != nil || int64(len(data)) > MaxStepResultBytes {
		return nil, ErrInvalidStepResult
	}
	return data, nil
}

// DecodeStepResult decodes one bounded strict step result.
func DecodeStepResult(data []byte) (StepResult, error) {
	if int64(len(data)) > MaxStepResultBytes || !utf8.Valid(data) {
		return StepResult{}, ErrInvalidStepResult
	}
	wire, ok := decodeStepResultWire(data)
	if !ok {
		return StepResult{}, ErrInvalidStepResult
	}
	result := wire.result
	if err := validateStepResult(result); err != nil {
		return StepResult{}, ErrInvalidStepResult
	}
	return result, nil
}

// EncodeExecutionTask returns the canonical encoding of a valid execute-step task. It returns
// ErrExecutionTaskTooLarge for a valid task over MaxStepTaskBytes.
func EncodeExecutionTask(task ExecutionTask) ([]byte, error) {
	if err := validateExecutionTask(task); err != nil {
		return nil, err
	}
	data, err := jsonv2.Marshal(task)
	if err != nil {
		return nil, ErrInvalidExecutionTask
	}
	if int64(len(data)) > MaxStepTaskBytes {
		return nil, ErrExecutionTaskTooLarge
	}
	return data, nil
}

// DecodeExecutionTask decodes one bounded strict execute-step task.
func DecodeExecutionTask(data []byte) (ExecutionTask, error) {
	if int64(len(data)) > MaxStepTaskBytes || !utf8.Valid(data) {
		return ExecutionTask{}, ErrInvalidExecutionTask
	}
	wire, ok := decodeExecutionTaskWire(data)
	if !ok {
		return ExecutionTask{}, ErrInvalidExecutionTask
	}
	task := wire.task
	if err := validateExecutionTask(task); err != nil {
		return ExecutionTask{}, ErrInvalidExecutionTask
	}
	return task, nil
}

type executionTaskWire struct {
	SchemaVersion             *int                   `json:"schema_version"`
	RunID                     *string                `json:"run_id"`
	RequestID                 *string                `json:"request_id"`
	Step                      *int                   `json:"step"`
	Title                     *string                `json:"title"`
	Prompt                    *executionPromptWire   `json:"prompt"`
	Actions                   *[]executionActionWire `json:"actions"`
	AllowedTools              *[]string              `json:"allowed_tools"`
	MaxIterations             *int                   `json:"max_iterations"`
	MaxToolCalls              *int                   `json:"max_tool_calls"`
	MaxFileBytes              *int64                 `json:"max_file_bytes"`
	GrepMaxResults            *int                   `json:"grep_max_results"`
	GrepExcludeDirs           *[]string              `json:"grep_exclude_dirs"`
	ToolResultHistoryMaxChars *int                   `json:"tool_result_history_max_chars"`
	HistoryMaxRunes           *int                   `json:"history_max_runes"`
	Temperature               *float64               `json:"temperature"`
	MaxTokens                 *int                   `json:"max_tokens"`
	NativeReplay              *string                `json:"native_replay"`
	MaxCallsPerTurn           *int                   `json:"max_calls_per_turn"`
}

type executionPromptWire struct {
	SystemPrompt    *string   `json:"system_prompt"`
	Role            *string   `json:"role"`
	Capabilities    *[]string `json:"capabilities"`
	Request         *string   `json:"request"`
	Plan            *string   `json:"plan"`
	ApprovedActions *string   `json:"approved_actions"`
	Portal          *string   `json:"portal"`
	TraceID         *string   `json:"trace_id"`
	PortalContext   *string   `json:"portal_context"`
	Skills          *string   `json:"skills"`
	ToolGuidance    *string   `json:"tool_guidance"`
}

type executionActionWire struct {
	Tool        *string          `json:"tool"`
	Params      *json.RawMessage `json:"params"`
	Description *string          `json:"description,omitempty"`
}

type decodedExecutionTask struct {
	task ExecutionTask
}

func executionTaskWireComplete(wire executionTaskWire) bool {
	return wire.SchemaVersion != nil && wire.RunID != nil && wire.RequestID != nil && wire.Step != nil &&
		wire.Title != nil && wire.Prompt != nil && wire.Actions != nil && wire.AllowedTools != nil &&
		wire.MaxIterations != nil && wire.MaxToolCalls != nil && wire.MaxFileBytes != nil &&
		wire.ToolResultHistoryMaxChars != nil && wire.Temperature != nil && wire.MaxTokens != nil &&
		toolBoundsWireComplete(wire)
}

func toolBoundsWireComplete(wire executionTaskWire) bool {
	return wire.GrepMaxResults != nil && wire.GrepExcludeDirs != nil && wire.HistoryMaxRunes != nil &&
		wire.NativeReplay != nil && wire.MaxCallsPerTurn != nil
}

func promptBlocksWireComplete(wire executionPromptWire) bool {
	return wire.ApprovedActions != nil && wire.PortalContext != nil && wire.Skills != nil && wire.ToolGuidance != nil
}

func decodeExecutionTaskWire(data []byte) (decodedExecutionTask, bool) {
	var wire executionTaskWire
	if jsonv2.Unmarshal(data, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		!executionTaskWireComplete(wire) {
		return decodedExecutionTask{}, false
	}
	prompt, ok := decodeExecutionPromptWire(wire.Prompt)
	if !ok {
		return decodedExecutionTask{}, false
	}
	actions, ok := decodeExecutionActionsWire(*wire.Actions)
	if !ok {
		return decodedExecutionTask{}, false
	}
	return decodedExecutionTask{task: ExecutionTask{
		SchemaVersion:             *wire.SchemaVersion,
		RunID:                     leaf.RunID(*wire.RunID),
		RequestID:                 leaf.RequestID(*wire.RequestID),
		Step:                      *wire.Step,
		Title:                     *wire.Title,
		Prompt:                    prompt,
		Actions:                   actions,
		AllowedTools:              append([]string{}, (*wire.AllowedTools)...),
		MaxIterations:             *wire.MaxIterations,
		MaxToolCalls:              *wire.MaxToolCalls,
		MaxFileBytes:              *wire.MaxFileBytes,
		GrepMaxResults:            *wire.GrepMaxResults,
		GrepExcludeDirs:           append([]string{}, (*wire.GrepExcludeDirs)...),
		ToolResultHistoryMaxChars: *wire.ToolResultHistoryMaxChars,
		HistoryMaxRunes:           *wire.HistoryMaxRunes,
		Temperature:               *wire.Temperature,
		MaxTokens:                 *wire.MaxTokens,
		NativeReplay:              *wire.NativeReplay,
		MaxCallsPerTurn:           *wire.MaxCallsPerTurn,
	}}, true
}

func decodeExecutionPromptWire(wire *executionPromptWire) (ExecutionPrompt, bool) {
	if wire == nil || wire.SystemPrompt == nil || wire.Role == nil || wire.Capabilities == nil ||
		wire.Request == nil || wire.Plan == nil || wire.Portal == nil || wire.TraceID == nil ||
		!promptBlocksWireComplete(*wire) {
		return ExecutionPrompt{}, false
	}
	return ExecutionPrompt{
		SystemPrompt:    *wire.SystemPrompt,
		Role:            *wire.Role,
		Capabilities:    append([]string{}, (*wire.Capabilities)...),
		Request:         *wire.Request,
		Plan:            *wire.Plan,
		ApprovedActions: *wire.ApprovedActions,
		Portal:          *wire.Portal,
		TraceID:         *wire.TraceID,
		PortalContext:   *wire.PortalContext,
		Skills:          *wire.Skills,
		ToolGuidance:    *wire.ToolGuidance,
	}, true
}

func decodeExecutionActionsWire(wire []executionActionWire) ([]ExecutionAction, bool) {
	actions := make([]ExecutionAction, 0, len(wire))
	for _, item := range wire {
		if item.Tool == nil || item.Params == nil {
			return nil, false
		}
		action := ExecutionAction{
			Tool:        *item.Tool,
			Params:      append(json.RawMessage(nil), (*item.Params)...),
			Description: item.Description,
		}
		actions = append(actions, action)
	}
	return actions, true
}

type stepResultWire struct {
	SchemaVersion *int      `json:"schema_version"`
	Answer        *string   `json:"answer"`
	Iterations    *int      `json:"iterations"`
	ToolCalls     *int      `json:"tool_calls"`
	Files         *[]string `json:"files"`
	Outcome       *string   `json:"outcome"`
}

type decodedStepResult struct {
	result StepResult
}

func decodeStepResultWire(data []byte) (decodedStepResult, bool) {
	var wire stepResultWire
	if jsonv2.Unmarshal(data, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		wire.SchemaVersion == nil || wire.Answer == nil || wire.Iterations == nil ||
		wire.ToolCalls == nil || wire.Files == nil || wire.Outcome == nil {
		return decodedStepResult{}, false
	}
	return decodedStepResult{result: StepResult{
		SchemaVersion: *wire.SchemaVersion,
		Answer:        *wire.Answer,
		Iterations:    *wire.Iterations,
		ToolCalls:     *wire.ToolCalls,
		Files:         append([]string{}, (*wire.Files)...),
		Outcome:       *wire.Outcome,
	}}, true
}

func validateExecutionTask(task ExecutionTask) error {
	if task.SchemaVersion != executionSchemaV1 || task.Step < 1 {
		return ErrInvalidExecutionTask
	}
	if _, err := leaf.ParseRunID(string(task.RunID)); err != nil {
		return ErrInvalidExecutionTask
	}
	if _, err := leaf.ParseRequestID(string(task.RequestID)); err != nil {
		return ErrInvalidExecutionTask
	}
	if task.Title == "" || !utf8.ValidString(task.Title) {
		return ErrInvalidExecutionTask
	}
	if err := validateExecutionPrompt(task.Prompt); err != nil {
		return err
	}
	if err := validateExecutionActions(task.Actions); err != nil {
		return err
	}
	if err := validateAllowedTools(task.AllowedTools); err != nil {
		return err
	}
	if err := validateExecutionTaskBounds(task); err != nil {
		return err
	}
	return nil
}

func validateExecutionPrompt(prompt ExecutionPrompt) error {
	texts := []string{
		prompt.SystemPrompt, prompt.Role, prompt.Request, prompt.Plan, prompt.ApprovedActions,
		prompt.Portal, prompt.TraceID, prompt.PortalContext, prompt.Skills, prompt.ToolGuidance,
	}
	for _, text := range texts {
		if !utf8.ValidString(text) {
			return ErrInvalidExecutionTask
		}
	}
	if prompt.Capabilities == nil {
		return ErrInvalidExecutionTask
	}
	seen := make(map[string]struct{}, len(prompt.Capabilities))
	for _, capability := range prompt.Capabilities {
		if capability == "" || !utf8.ValidString(capability) {
			return ErrInvalidExecutionTask
		}
		if _, duplicate := seen[capability]; duplicate {
			return ErrInvalidExecutionTask
		}
		seen[capability] = struct{}{}
	}
	return nil
}

func validateExecutionActions(actions []ExecutionAction) error {
	if actions == nil {
		return ErrInvalidExecutionTask
	}
	for _, action := range actions {
		if action.Tool == "" || !utf8.ValidString(action.Tool) || !validJSONObject(action.Params) {
			return ErrInvalidExecutionTask
		}
		if action.Description != nil && !utf8.ValidString(*action.Description) {
			return ErrInvalidExecutionTask
		}
	}
	return nil
}

func validateAllowedTools(tools []string) error {
	if len(tools) == 0 {
		return ErrInvalidExecutionTask
	}
	seen := make(map[string]struct{}, len(tools))
	for _, tool := range tools {
		if tool == "" || !utf8.ValidString(tool) {
			return ErrInvalidExecutionTask
		}
		if _, duplicate := seen[tool]; duplicate {
			return ErrInvalidExecutionTask
		}
		seen[tool] = struct{}{}
	}
	return nil
}

func validateExecutionTaskBounds(task ExecutionTask) error {
	if task.MaxIterations < 1 || task.MaxIterations > maxExecutionIterations {
		return ErrInvalidExecutionTask
	}
	if task.MaxToolCalls != DefaultExecutionMaxToolCalls ||
		task.MaxFileBytes < MinExecutionMaxFileBytes || task.MaxFileBytes > MaxExecutionMaxFileBytes ||
		!validTextLimits(task) || !validNativeLimits(task) {
		return ErrInvalidExecutionTask
	}
	if math.IsNaN(task.Temperature) || math.IsInf(task.Temperature, 0) ||
		task.Temperature < 0 || task.Temperature > maxExecutionTemp {
		return ErrInvalidExecutionTask
	}
	if task.MaxTokens < minExecutionTokens || task.MaxTokens > maxExecutionTokens {
		return ErrInvalidExecutionTask
	}
	return nil
}

func validTextLimits(task ExecutionTask) bool {
	return task.GrepMaxResults >= MinExecutionGrepResults && task.GrepMaxResults <= MaxExecutionGrepResults &&
		task.ToolResultHistoryMaxChars >= minExecutionResultLine &&
		task.ToolResultHistoryMaxChars <= maxExecutionResultLine &&
		task.HistoryMaxRunes >= 0 && task.HistoryMaxRunes <= maxExecutionHistory &&
		task.GrepExcludeDirs != nil &&
		!slices.ContainsFunc(task.GrepExcludeDirs, func(dir string) bool {
			return dir == "" || !utf8.ValidString(dir)
		})
}

func validNativeLimits(task ExecutionTask) bool {
	switch task.NativeReplay {
	case "":
		return task.MaxCallsPerTurn == 0
	case NativeReplayGroupedRound, NativeReplayConversation:
		return task.MaxCallsPerTurn >= 1 && task.MaxCallsPerTurn <= maxExecutionCallsPerTurn
	default:
		return false
	}
}

func validateStepResult(result StepResult) error {
	if result.SchemaVersion != executionSchemaV1 || !utf8.ValidString(result.Answer) ||
		result.Iterations < 0 || result.ToolCalls < 0 || result.Files == nil {
		return ErrInvalidStepResult
	}
	switch result.Outcome {
	case executionOutcomeCompleted, executionOutcomeMaxIterationsReached, executionOutcomeFailed:
	default:
		return ErrInvalidStepResult
	}
	previous := ""
	for index, file := range result.Files {
		if _, ok := canonicalWorkPath(file, leaf.MaxPortalPathBytes); !ok {
			return ErrInvalidStepResult
		}
		if index > 0 && file <= previous {
			return ErrInvalidStepResult
		}
		previous = file
	}
	return nil
}

func validExecutionText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if forbiddenTextRune(r) {
			return false
		}
	}
	return true
}

func forbiddenTextRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029'
}

func validJSONObject(raw []byte) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '{' {
		return false
	}
	var object map[string]json.RawMessage
	if jsonv2.Unmarshal(raw, &object) != nil {
		return false
	}
	return object != nil
}

func canonicalWorkPath(raw string, limit int) (string, bool) {
	if raw == "" || len(raw) > limit || !utf8.ValidString(raw) {
		return "", false
	}
	if strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.Contains(raw, `\`) {
		return "", false
	}
	for _, r := range raw {
		if forbiddenTextRune(r) {
			return "", false
		}
	}
	parts := strings.Split(raw, "/")
	if len(parts) > maxWorkPathDepth {
		return "", false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || isGitLikeComponent(part) {
			return "", false
		}
	}
	return raw, true
}

func isGitLikeComponent(part string) bool {
	trimmed := strings.TrimRight(strings.ToLower(part), ". ")
	return trimmed == ".git" || trimmed == "git~1"
}

// ValidateWorkerReport checks the bounded untrusted execution fields of one worker report.
func ValidateWorkerReport(report WorkerReport, maxIterations int) error {
	if report.StepResultSHA256 != "" {
		if _, err := leaf.ParseDigest(string(report.StepResultSHA256)); err != nil {
			return fmt.Errorf("%w: step result digest", ErrInvalidWorkerReport)
		}
	}
	if err := validateRefusedCalls(report.RefusedCalls); err != nil {
		return err
	}
	return validateReportedParseErrors(report.ParseErrors, maxIterations)
}

func validateRefusedCalls(calls []RefusedCall) error {
	if len(calls) > MaxRefusedCalls {
		return fmt.Errorf("%w: refused call count", ErrInvalidWorkerReport)
	}
	seen := make(map[string]struct{}, len(calls))
	for _, call := range calls {
		if call.Tool == "" || len(call.Tool) > MaxParseErrorBytes || !validExecutionText(call.Tool) {
			return fmt.Errorf("%w: refused call tool", ErrInvalidWorkerReport)
		}
		path, ok := canonicalWorkPath(call.Path, MaxRefusedPathBytes)
		if !ok {
			return fmt.Errorf("%w: refused call path", ErrInvalidWorkerReport)
		}
		key := call.Tool + "\x00" + path
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("%w: duplicate refused call", ErrInvalidWorkerReport)
		}
		seen[key] = struct{}{}
	}
	return nil
}

func validateReportedParseErrors(entries []ParseErrorEntry, maxIterations int) error {
	if len(entries) > MaxReportedParseErrors {
		return fmt.Errorf("%w: parse error count", ErrInvalidWorkerReport)
	}
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.Iteration < 1 || (maxIterations > 0 && entry.Iteration > maxIterations) {
			return fmt.Errorf("%w: parse error iteration", ErrInvalidWorkerReport)
		}
		if entry.Error == "" || len(entry.Error) > MaxParseErrorBytes || !validExecutionText(entry.Error) {
			return fmt.Errorf("%w: parse error text", ErrInvalidWorkerReport)
		}
		key := fmt.Sprintf("%d\x00%s", entry.Iteration, entry.Error)
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("%w: duplicate parse error", ErrInvalidWorkerReport)
		}
		seen[key] = struct{}{}
	}
	return nil
}
