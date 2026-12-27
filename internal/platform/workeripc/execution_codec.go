package workeripc

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// MaxExecutionRequestBytes bounds one execution_complete request line.
	MaxExecutionRequestBytes = 2 << 20
	// MaxExecutionResponseBytes bounds one execution_complete response line.
	MaxExecutionResponseBytes = 1 << 20

	maxExecutionCallIndex   = 100
	minExecutionMaxTokens   = 100
	maxExecutionMaxTokens   = 100000
	maxExecutionTemperature = 2.0
	executionJSONNull       = "null"
)

// ErrExecutionFrame reports an execution turn that is not valid or that is over its size limit.
var ErrExecutionFrame = errors.New("execution_frame_invalid")

type executionRequestWire struct {
	Prompt      jsontext.Value `json:"prompt"`
	CallIndex   jsontext.Value `json:"call_index"`
	MaxTokens   jsontext.Value `json:"max_tokens"`
	Temperature jsontext.Value `json:"temperature"`
}

type executionRequestEncodeWire struct {
	Prompt      string   `json:"prompt"`
	CallIndex   int      `json:"call_index"`
	MaxTokens   *int64   `json:"max_tokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
}

type executionToolCallWire struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Input        *l0.ToolParams `json:"input"` // null for arguments that are not a JSON object
	RawArguments string         `json:"raw_arguments,omitempty"`
}

type executionResponseWire struct {
	Model            string                  `json:"model"`
	Content          string                  `json:"content"`
	FinishReason     string                  `json:"finish_reason"`
	StopReason       string                  `json:"stop_reason,omitempty"`
	ReasoningContent *string                 `json:"reasoning_content,omitempty"`
	ReasoningDetails []json.RawMessage       `json:"reasoning_details,omitempty"`
	RawToolCalls     json.RawMessage         `json:"raw_tool_calls,omitempty"`
	ToolCalls        []executionToolCallWire `json:"tool_calls,omitempty"`
	PromptTokens     int                     `json:"prompt_tokens"`
	CompletionTokens int                     `json:"completion_tokens"`
}

// EncodeExecutionRequest encodes the core text execution turn fields of one provider round request.
func EncodeExecutionRequest(call l0.ProviderRoundRequest) (json.RawMessage, error) {
	if !validExecutionRequestCall(call) {
		return nil, ErrExecutionFrame
	}
	wire := executionRequestEncodeWire{Prompt: call.Prompt, CallIndex: call.CallIndex}
	if call.MaxTokens != nil {
		value := *call.MaxTokens
		wire.MaxTokens = &value
	}
	if call.Temperature != nil {
		value := *call.Temperature
		wire.Temperature = &value
	}
	raw, err := jsonv2.Marshal(wire)
	if err != nil || len(raw) > MaxExecutionRequestBytes {
		return nil, ErrExecutionFrame
	}
	return json.RawMessage(raw), nil
}

// DecodeExecutionRequest decodes one strict execution_complete request body.
func DecodeExecutionRequest(raw []byte) (l0.ProviderRoundRequest, error) {
	if len(raw) == 0 || len(raw) > MaxExecutionRequestBytes {
		return l0.ProviderRoundRequest{}, ErrExecutionFrame
	}
	var wire executionRequestWire
	if jsonv2.Unmarshal(raw, &wire, jsonv2.RejectUnknownMembers(true)) != nil {
		return l0.ProviderRoundRequest{}, ErrExecutionFrame
	}
	prompt, ok := decodeExecutionString(wire.Prompt)
	if !ok || !leaf.ValidPlanningPrompt(prompt) {
		return l0.ProviderRoundRequest{}, ErrExecutionFrame
	}
	callIndex, ok := decodeExecutionInt(wire.CallIndex)
	if !ok || callIndex < 1 || callIndex > maxExecutionCallIndex {
		return l0.ProviderRoundRequest{}, ErrExecutionFrame
	}
	maxTokens, ok := decodeExecutionMaxTokens(wire.MaxTokens)
	if !ok {
		return l0.ProviderRoundRequest{}, ErrExecutionFrame
	}
	temperature, ok := decodeExecutionTemperature(wire.Temperature)
	if !ok {
		return l0.ProviderRoundRequest{}, ErrExecutionFrame
	}
	return l0.ProviderRoundRequest{
		Prompt: prompt, CallIndex: callIndex, MaxTokens: maxTokens, Temperature: temperature,
	}, nil
}

func decodeExecutionMaxTokens(raw jsontext.Value) (*int64, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	value, ok := decodeExecutionInt64(raw)
	if !ok || value < minExecutionMaxTokens || value > maxExecutionMaxTokens {
		return nil, false
	}
	return &value, true
}

func decodeExecutionTemperature(raw jsontext.Value) (*float64, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	value, ok := decodeExecutionFloat(raw)
	if !ok || !validExecutionTemperature(value) {
		return nil, false
	}
	return &value, true
}

func validExecutionRequestCall(call l0.ProviderRoundRequest) bool {
	if !leaf.ValidPlanningPrompt(call.Prompt) || call.CallIndex < 1 || call.CallIndex > maxExecutionCallIndex {
		return false
	}
	if len(call.Tools) != 0 || call.ToolChoice != "" || call.DisableParallel ||
		call.NativeConversation != nil || call.PriorRound != nil {
		return false
	}
	if call.MaxTokens != nil && (*call.MaxTokens < minExecutionMaxTokens || *call.MaxTokens > maxExecutionMaxTokens) {
		return false
	}
	return call.Temperature == nil || validExecutionTemperature(*call.Temperature)
}

func validExecutionTemperature(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= maxExecutionTemperature
}

// EncodeExecutionResponse encodes one provider round response for the execution_complete reply.
func EncodeExecutionResponse(response l0.ProviderRoundResponse) (json.RawMessage, error) {
	if !utf8.ValidString(response.Model) || !utf8.ValidString(response.Content) ||
		!utf8.ValidString(response.FinishReason) || !utf8.ValidString(response.StopReason) {
		return nil, ErrExecutionFrame
	}
	if response.ReasoningContent != nil && !utf8.ValidString(*response.ReasoningContent) {
		return nil, ErrExecutionFrame
	}
	wire := executionResponseWire{
		Model: response.Model, Content: response.Content, FinishReason: response.FinishReason,
		StopReason: response.StopReason, ReasoningContent: response.ReasoningContent,
		ReasoningDetails: response.ReasoningDetails, RawToolCalls: response.RawToolCalls,
		PromptTokens: response.PromptTokens, CompletionTokens: response.CompletionTokens,
	}
	calls, ok := encodeExecutionToolCalls(response.ToolCalls)
	if !ok {
		return nil, ErrExecutionFrame
	}
	wire.ToolCalls = calls
	raw, err := jsonv2.Marshal(wire)
	if err != nil || len(raw) > MaxExecutionResponseBytes {
		return nil, ErrExecutionFrame
	}
	return json.RawMessage(raw), nil
}

// DecodeExecutionResponse decodes one strict execution_complete response body.
func DecodeExecutionResponse(raw []byte) (l0.ProviderRoundResponse, error) {
	if len(raw) == 0 || len(raw) > MaxExecutionResponseBytes {
		return l0.ProviderRoundResponse{}, ErrExecutionFrame
	}
	var wire executionResponseWire
	if jsonv2.Unmarshal(raw, &wire, jsonv2.RejectUnknownMembers(true)) != nil {
		return l0.ProviderRoundResponse{}, ErrExecutionFrame
	}
	if !utf8.ValidString(wire.Model) || !utf8.ValidString(wire.Content) ||
		!utf8.ValidString(wire.FinishReason) || !utf8.ValidString(wire.StopReason) {
		return l0.ProviderRoundResponse{}, ErrExecutionFrame
	}
	if wire.ReasoningContent != nil && !utf8.ValidString(*wire.ReasoningContent) {
		return l0.ProviderRoundResponse{}, ErrExecutionFrame
	}
	response := l0.ProviderRoundResponse{
		Model: wire.Model, Content: wire.Content, FinishReason: wire.FinishReason,
		StopReason: wire.StopReason, ReasoningContent: wire.ReasoningContent,
		ReasoningDetails: wire.ReasoningDetails, RawToolCalls: wire.RawToolCalls,
		PromptTokens: wire.PromptTokens, CompletionTokens: wire.CompletionTokens,
	}
	calls, ok := decodeExecutionToolCalls(wire.ToolCalls)
	if !ok {
		return l0.ProviderRoundResponse{}, ErrExecutionFrame
	}
	response.ToolCalls = calls
	return response, nil
}

func validToolCallText(id, name, arguments string) bool {
	return utf8.ValidString(id) && utf8.ValidString(name) && utf8.ValidString(arguments)
}

func encodeExecutionToolCalls(calls []l0.ProviderToolCall) ([]executionToolCallWire, bool) {
	var wire []executionToolCallWire
	for _, call := range calls {
		if !validToolCallText(call.ID, call.Name, call.RawArguments) {
			return nil, false
		}
		item := executionToolCallWire{ID: call.ID, Name: call.Name, RawArguments: call.RawArguments}
		if call.Input != nil {
			item.Input = &call.Input
		}
		wire = append(wire, item)
	}
	return wire, true
}

func decodeExecutionToolCalls(wire []executionToolCallWire) ([]l0.ProviderToolCall, bool) {
	var calls []l0.ProviderToolCall
	for _, item := range wire {
		if !validToolCallText(item.ID, item.Name, item.RawArguments) {
			return nil, false
		}
		call := l0.ProviderToolCall{ID: item.ID, Name: item.Name, RawArguments: item.RawArguments}
		if item.Input != nil {
			call.Input = *item.Input
		}
		calls = append(calls, call)
	}
	return calls, true
}

func decodeExecutionString(raw jsontext.Value) (string, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte(executionJSONNull)) {
		return "", false
	}
	var value string
	if jsonv2.Unmarshal(raw, &value) != nil || !utf8.ValidString(value) {
		return "", false
	}
	return value, true
}

func decodeExecutionInt(raw jsontext.Value) (int, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte(executionJSONNull)) {
		return 0, false
	}
	var value int
	if jsonv2.Unmarshal(raw, &value) != nil {
		return 0, false
	}
	return value, true
}

func decodeExecutionInt64(raw jsontext.Value) (int64, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte(executionJSONNull)) {
		return 0, false
	}
	var value int64
	if jsonv2.Unmarshal(raw, &value) != nil {
		return 0, false
	}
	return value, true
}

func decodeExecutionFloat(raw jsontext.Value) (float64, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte(executionJSONNull)) {
		return 0, false
	}
	var value float64
	if jsonv2.Unmarshal(raw, &value) != nil {
		return 0, false
	}
	return value, true
}

func decodeExecutionParseErrors(raw jsontext.Value) ([]attempt.ParseErrorEntry, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte(executionJSONNull)) {
		return nil, false
	}
	var wire []struct {
		Iteration *int    `json:"iteration"`
		Error     *string `json:"error"`
	}
	if jsonv2.Unmarshal(raw, &wire, jsonv2.RejectUnknownMembers(true)) != nil {
		return nil, false
	}
	entries := make([]attempt.ParseErrorEntry, 0, len(wire))
	for _, item := range wire {
		if item.Iteration == nil || item.Error == nil {
			return nil, false
		}
		entries = append(entries, attempt.ParseErrorEntry{Iteration: *item.Iteration, Error: *item.Error})
	}
	err := attempt.ValidateWorkerReport(attempt.WorkerReport{ParseErrors: entries}, maxExecutionCallIndex)
	if err != nil {
		return nil, false
	}
	return entries, true
}

func decodeExecutionToolResults(raw jsontext.Value) ([]attempt.ToolResultEntry, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte(executionJSONNull)) {
		return nil, false
	}
	var wire []struct {
		ID      *string `json:"id"`
		Content *string `json:"content"`
		IsError *bool   `json:"is_error"`
	}
	if jsonv2.Unmarshal(raw, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		len(wire) > attempt.MaxToolResultEntries {
		return nil, false
	}
	results := make([]attempt.ToolResultEntry, 0, len(wire))
	for _, item := range wire {
		if item.ID == nil || item.Content == nil || item.IsError == nil || *item.ID == "" ||
			len(*item.ID) > leaf.MaxToolCallIDBytes || len(*item.Content) > attempt.MaxToolResultBytes {
			return nil, false
		}
		results = append(results, attempt.ToolResultEntry{ID: *item.ID, Content: *item.Content, IsError: *item.IsError})
	}
	return results, true
}

func decodeExecutionResponseLine(line []byte) (Response, bool) {
	if len(line) > MaxExecutionResponseBytes {
		return Response{}, false
	}
	var wire struct {
		Version   int            `json:"v"`
		OK        *bool          `json:"ok"`
		Error     jsontext.Value `json:"error"`
		Execution jsontext.Value `json:"execution"`
	}
	if jsonv2.Unmarshal(line, &wire, jsonv2.RejectUnknownMembers(true)) != nil ||
		wire.Version != ProtocolVersion || wire.OK == nil {
		return Response{}, false
	}
	resp := Response{Version: wire.Version, OK: *wire.OK}
	if resp.OK {
		if len(wire.Error) != 0 || len(wire.Execution) == 0 {
			return Response{}, false
		}
		if _, err := DecodeExecutionResponse(wire.Execution); err != nil {
			return Response{}, false
		}
		raw := append(json.RawMessage(nil), wire.Execution...)
		resp.Execution = &raw
		return resp, true
	}
	if len(wire.Execution) != 0 || jsonv2.Unmarshal(wire.Error, &resp.Error) != nil {
		return Response{}, false
	}
	switch resp.Error {
	case attempt.IPCReasonBadRequest, attempt.IPCReasonUnauthorized:
		return resp, true
	default:
		return resp, leaf.ProviderReason(resp.Error).Valid()
	}
}
