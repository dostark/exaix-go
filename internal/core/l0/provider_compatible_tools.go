package l0

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	compatibleToolFinishCalls  = "tool_calls"
	compatibleToolRoleTool     = "tool"
	compatibleToolTypeFunction = "function"
	compatibleReasoningNone    = "none"
)

// ErrCompatibleRequestInvalid reports a tool-round request that cannot be replayed exactly.
var ErrCompatibleRequestInvalid = errors.New("invalid compatible request protocol")

// CompatibleChatToolRoundResult carries one decoded openai-chat tool round.
// Phase 259 ParseCompatibleChatResponse stays strict for single-call Complete.
type CompatibleChatToolRoundResult struct {
	Model            string
	Content          *string
	FinishReason     string
	Refusal          string
	ReasoningContent *string
	ReasoningDetails []json.RawMessage
	RawToolCalls     json.RawMessage
	ToolCalls        []ProviderToolCall
	Usage            CompatibleChatUsage
}

// BuildCompatibleChatToolRequest projects one tool round for a pinned route in provider wire order.
func BuildCompatibleChatToolRequest(
	route CompatibleRoute, request ProviderRoundRequest,
) (CompatibleChatRequest, error) {
	if CompatibleCredentialEnv(route.Profile) == "" {
		return CompatibleChatRequest{}, ErrCompatibleProfileUnsupported
	}
	if !leaf.ValidPlanningPrompt(request.Prompt) {
		return CompatibleChatRequest{}, ErrCompatiblePromptInvalid
	}
	messages, err := buildCompatibleToolMessages(request)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	options, err := compatibleToolOptions(route, request)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	wire := compatibleToolRequestWire{
		Model: route.Model, Messages: messages,
		MaxCompletionTokens: route.MaxCompletionTokens,
		Temperature:         options.temperature,
		ReasoningEffort:     options.reasoningEffort,
		Tools:               options.tools,
		ToolChoice:          options.toolChoice,
		ParallelToolCalls:   options.parallelToolCalls,
	}
	body, err := jsonv2.Marshal(wire, jsonv2.Deterministic(true))
	if err != nil {
		return CompatibleChatRequest{}, ErrCompatibleProfileMismatch
	}
	digest := sha256.Sum256(body)
	return CompatibleChatRequest{Body: body, SHA256: leaf.Digest(hex.EncodeToString(digest[:]))}, nil
}

type compatibleToolRequestOptions struct {
	temperature       jsontext.Value
	reasoningEffort   string
	tools             []compatibleToolDefinitionWire
	toolChoice        string
	parallelToolCalls *bool
}

func compatibleToolOptions(
	route CompatibleRoute, request ProviderRoundRequest,
) (compatibleToolRequestOptions, error) {
	var options compatibleToolRequestOptions
	if route.Temperature.IsSet() {
		if !finiteCompatibleTemperature(route.Temperature.Value) {
			return options, ErrCompatibleProfileMismatch
		}
		if route.Profile != schemas.CompatibleProfileOpenAI && !isOpenAIReasoningModel(route.Model) {
			options.temperature = jsontext.Value(jsNumberString(route.Temperature.Value))
		}
	}
	if len(request.Tools) == 0 {
		return options, nil
	}
	switch request.ToolChoice {
	case "", planningLoopToolChoiceAuto, planningLoopToolChoiceNone:
		options.toolChoice = request.ToolChoice
	default:
		return options, ErrCompatibleRequestInvalid
	}
	options.tools = mapCompatibleToolDefinitions(request.Tools)
	if route.Profile == schemas.CompatibleProfileOpenAI || isOpenAIReasoningModel(route.Model) {
		options.reasoningEffort = compatibleReasoningNone
	}
	if request.DisableParallel && route.Profile != schemas.CompatibleProfileDeepSeek {
		parallel := false
		options.parallelToolCalls = &parallel
	}
	return options, nil
}

type compatibleToolRequestWire struct {
	Model               string                         `json:"model"`
	Messages            []any                          `json:"messages"`
	MaxCompletionTokens int64                          `json:"max_completion_tokens,omitzero"`
	Temperature         jsontext.Value                 `json:"temperature,omitzero"`
	ReasoningEffort     string                         `json:"reasoning_effort,omitzero"`
	Tools               []compatibleToolDefinitionWire `json:"tools,omitzero"`
	ToolChoice          string                         `json:"tool_choice,omitzero"`
	ParallelToolCalls   *bool                          `json:"parallel_tool_calls,omitzero"`
}

type compatibleToolDefinitionWire struct {
	Type     string                     `json:"type"`
	Function compatibleToolFunctionWire `json:"function"`
}

type compatibleToolFunctionWire struct {
	Name        string                   `json:"name"`
	Description string                   `json:"description"`
	Parameters  compatibleToolSchemaWire `json:"parameters"`
}

type compatibleToolSchemaWire struct {
	Type       string                         `json:"type"`
	Properties map[string]ToolParameterSchema `json:"properties"`
	Required   []string                       `json:"required"`
}

type compatibleUserMessageWire struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type compatibleToolMessageWire struct {
	Role       string `json:"role"`
	ToolCallID string `json:"tool_call_id"`
	Content    string `json:"content"`
}

type compatibleAssistantMessageWire struct {
	Role             string            `json:"role"`
	Content          *string           `json:"content"`
	ReasoningContent *string           `json:"reasoning_content,omitzero"`
	ReasoningDetails []json.RawMessage `json:"reasoning_details,omitzero"`
	ToolCalls        json.RawMessage   `json:"tool_calls"`
}

func mapCompatibleToolDefinitions(tools []Tool) []compatibleToolDefinitionWire {
	out := make([]compatibleToolDefinitionWire, 0, len(tools))
	for _, tool := range tools {
		description := tool.Description
		if tool.NativeDescription != nil {
			description = *tool.NativeDescription
		}
		required := tool.Parameters.Required
		if required == nil {
			required = []string{}
		}
		out = append(out, compatibleToolDefinitionWire{
			Type: compatibleToolTypeFunction,
			Function: compatibleToolFunctionWire{
				Name: tool.Name, Description: description,
				Parameters: compatibleToolSchemaWire{
					Type: tool.Parameters.Type, Properties: tool.Parameters.Properties, Required: required,
				},
			},
		})
	}
	return out
}

func buildCompatibleToolMessages(request ProviderRoundRequest) ([]any, error) {
	if request.NativeConversation != nil {
		return buildCompatibleNativeMessages(request.Prompt, *request.NativeConversation)
	}
	messages := []any{compatibleUserMessageWire{Role: compatibleUserRole, Content: request.Prompt}}
	if request.PriorRound != nil {
		round, err := compatibleRoundMessages(*request.PriorRound)
		if err != nil {
			return nil, err
		}
		messages = append(messages, round...)
	}
	return messages, nil
}

func buildCompatibleNativeMessages(
	prompt string, conversation NativeConversation,
) ([]any, error) {
	if !validNativeConversation(prompt, conversation) {
		return nil, ErrCompatibleRequestInvalid
	}
	messages := []any{compatibleUserMessageWire{Role: compatibleUserRole, Content: conversation.InitialPrompt}}
	var err error
	if len(conversation.Rounds) > 0 {
		messages, err = appendNativeRoundMessages(messages, conversation.Rounds)
	} else {
		messages, err = appendNativeTurnMessages(messages, conversation.Turns)
	}
	if err != nil {
		return nil, err
	}
	if conversation.RoundInstruction != "" {
		messages = append(messages,
			compatibleUserMessageWire{Role: compatibleUserRole, Content: conversation.RoundInstruction})
	}
	return messages, nil
}

func validNativeConversation(prompt string, conversation NativeConversation) bool {
	if prompt != conversation.InitialPrompt {
		return false
	}
	if len(conversation.Rounds) > 0 && len(conversation.Turns) > 0 {
		return false
	}
	return validReplayedCallIDs(conversation)
}

func appendNativeRoundMessages(messages []any, rounds []ProviderToolRound) ([]any, error) {
	for _, round := range rounds {
		roundMessages, err := compatibleRoundMessages(round)
		if err != nil {
			return nil, err
		}
		messages = append(messages, roundMessages...)
	}
	return messages, nil
}

func appendNativeTurnMessages(messages []any, turns []ProviderTurn) ([]any, error) {
	for _, turn := range turns {
		turnMessages, err := compatibleTurnMessages(turn)
		if err != nil {
			return nil, err
		}
		messages = append(messages, turnMessages...)
	}
	return messages, nil
}

func validReplayedCallIDs(conversation NativeConversation) bool {
	seen := map[string]struct{}{}
	for _, turn := range conversation.Turns {
		if !registerReplayedID(seen, turn.ToolUseID) {
			return false
		}
	}
	for _, round := range conversation.Rounds {
		for _, call := range round.Calls {
			if !registerReplayedID(seen, call.ToolUseID) {
				return false
			}
		}
	}
	return true
}

func registerReplayedID(seen map[string]struct{}, id string) bool {
	if jsTrim(id) == "" {
		return false
	}
	if _, duplicate := seen[id]; duplicate {
		return false
	}
	seen[id] = struct{}{}
	return true
}

func compatibleRoundMessages(round ProviderToolRound) ([]any, error) {
	assistant := round.Assistant
	if assistant.Provider != "" && assistant.Provider != string(leaf.ProviderOpenAIChat) {
		return nil, ErrCompatibleRequestInvalid
	}
	rawCalls, err := compatibleAssistantToolCalls(assistant)
	if err != nil {
		return nil, err
	}
	messages := make([]any, 0, 1+len(round.Calls))
	messages = append(messages, compatibleAssistantMessageWire{
		Role: compatibleAssistantRole, Content: cloneStringPointer(assistant.AssistantContent),
		ReasoningContent: cloneStringPointer(assistant.ReasoningContent),
		ReasoningDetails: slicesCloneRawMessages(assistant.ReasoningDetails),
		ToolCalls:        rawCalls,
	})
	for _, call := range round.Calls {
		messages = append(messages, compatibleToolMessageWire{
			Role: compatibleToolRoleTool, ToolCallID: call.ToolUseID,
			Content: toolResultContentText(call.ToolResultContent),
		})
	}
	return messages, nil
}

func compatibleAssistantToolCalls(assistant ProviderAssistantReplay) (json.RawMessage, error) {
	if len(assistant.RawToolCalls) > 0 && string(bytes.TrimSpace(assistant.RawToolCalls)) != planningLoopJSONNullText {
		return cloneRawMessage(assistant.RawToolCalls), nil
	}
	raw, err := synthesizeRawToolCalls(assistant.ToolCalls)
	if err != nil {
		return nil, ErrCompatibleRequestInvalid
	}
	return raw, nil
}

func compatibleTurnMessages(turn ProviderTurn) ([]any, error) {
	arguments, err := json.Marshal(turn.ToolInput)
	if err != nil {
		return nil, ErrCompatibleRequestInvalid
	}
	rawCalls, err := json.Marshal([]rawOpenAIToolCall{{
		ID: turn.ToolUseID, Type: compatibleToolTypeFunction,
		Function: rawOpenAIFunction{Name: turn.ToolName, Arguments: string(arguments)},
	}})
	if err != nil {
		return nil, ErrCompatibleRequestInvalid
	}
	return []any{
		compatibleAssistantMessageWire{
			Role: compatibleAssistantRole, Content: cloneStringPointer(turn.AssistantContent),
			ReasoningContent: cloneStringPointer(turn.ReasoningContent),
			ToolCalls:        rawCalls,
		},
		compatibleToolMessageWire{
			Role: compatibleToolRoleTool, ToolCallID: turn.ToolUseID,
			Content: toolResultContentText(turn.ToolResultContent),
		},
	}, nil
}

func slicesCloneRawMessages(items []json.RawMessage) []json.RawMessage {
	if len(items) == 0 {
		return nil
	}
	out := make([]json.RawMessage, len(items))
	for index, item := range items {
		out[index] = cloneRawMessage(item)
	}
	return out
}

// ParseCompatibleChatToolRoundResponse validates a bounded tool-round response and returns its replay fields.
func ParseCompatibleChatToolRoundResponse(
	body []byte, route CompatibleRoute,
) (CompatibleChatToolRoundResult, error) {
	if len(body) > route.MaxResponseBytes {
		return CompatibleChatToolRoundResult{}, ErrCompatibleResponseTooLarge
	}
	var wire compatibleToolRoundResponseWire
	if jsonv2.Unmarshal(body, &wire) != nil || wire.Model == "" || len(wire.Choices) != 1 {
		return CompatibleChatToolRoundResult{}, ErrCompatibleResponseInvalid
	}
	choice := wire.Choices[0]
	finishReason, ok := decodeJSONString(choice.FinishReason)
	if !ok || (finishReason != leaf.ProviderFinishStop && finishReason != compatibleToolFinishCalls) {
		return CompatibleChatToolRoundResult{}, ErrCompatibleResponseInvalid
	}
	result, err := parseCompatibleToolMessage(choice.Message)
	if err != nil {
		return CompatibleChatToolRoundResult{}, err
	}
	if (len(result.ToolCalls) > 0) != (finishReason == compatibleToolFinishCalls) {
		return CompatibleChatToolRoundResult{}, ErrCompatibleResponseInvalid
	}
	if len(result.ToolCalls) == 0 && (result.Content == nil || jsTrim(*result.Content) == "") {
		return CompatibleChatToolRoundResult{}, ErrCompatibleResponseInvalid
	}
	usage, err := parseCompatibleUsage(wire.Usage)
	if err != nil {
		return CompatibleChatToolRoundResult{}, err
	}
	result.Model = wire.Model
	result.FinishReason = finishReason
	result.Usage = usage
	return result, nil
}

type compatibleToolRoundResponseWire struct {
	Model   string                      `json:"model"`
	Choices []compatibleToolRoundChoice `json:"choices"`
	Usage   compatibleUsageWire         `json:"usage"`
}

type compatibleToolRoundChoice struct {
	Message      compatibleToolRoundMessage `json:"message"`
	FinishReason json.RawMessage            `json:"finish_reason"`
}

type compatibleToolRoundMessage struct {
	Role             json.RawMessage `json:"role"`
	Content          json.RawMessage `json:"content"`
	Refusal          json.RawMessage `json:"refusal"`
	ReasoningContent json.RawMessage `json:"reasoning_content"`
	ReasoningDetails json.RawMessage `json:"reasoning_details"`
	ToolCalls        json.RawMessage `json:"tool_calls"`
}

func parseCompatibleToolMessage(message compatibleToolRoundMessage) (CompatibleChatToolRoundResult, error) {
	role, ok := decodeJSONString(message.Role)
	if !ok || role != compatibleAssistantRole {
		return CompatibleChatToolRoundResult{}, ErrCompatibleResponseInvalid
	}
	content, err := decodeNullableJSONString(message.Content, true)
	if err != nil {
		return CompatibleChatToolRoundResult{}, err
	}
	refusal, err := decodeNullableJSONString(message.Refusal, false)
	if err != nil {
		return CompatibleChatToolRoundResult{}, err
	}
	refusalValue := ""
	if refusal != nil {
		refusalValue = *refusal
	}
	if refusalValue != "" {
		return CompatibleChatToolRoundResult{}, ErrCompatibleResponseInvalid
	}
	reasoning, err := decodeOptionalJSONString(message.ReasoningContent)
	if err != nil {
		return CompatibleChatToolRoundResult{}, err
	}
	details, err := parseCompatibleReasoningDetails(message.ReasoningDetails)
	if err != nil {
		return CompatibleChatToolRoundResult{}, err
	}
	calls, rawCalls, err := parseCompatibleToolCalls(message.ToolCalls)
	if err != nil {
		return CompatibleChatToolRoundResult{}, err
	}
	return CompatibleChatToolRoundResult{
		Content: content, Refusal: refusalValue, ReasoningContent: reasoning,
		ReasoningDetails: details, RawToolCalls: rawCalls, ToolCalls: calls,
	}, nil
}

func decodeJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func decodeNullableJSONString(raw json.RawMessage, required bool) (*string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if required {
			return nil, ErrCompatibleResponseInvalid
		}
		//nolint:nilnil // An absent optional field is valid.
		return nil, nil
	}
	if string(trimmed) == planningLoopJSONNullText {
		//nolint:nilnil // A JSON null optional field is valid.
		return nil, nil
	}
	value, ok := decodeJSONString(trimmed)
	if !ok {
		return nil, ErrCompatibleResponseInvalid
	}
	return &value, nil
}

func decodeOptionalJSONString(raw json.RawMessage) (*string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		//nolint:nilnil // An absent optional field is valid.
		return nil, nil
	}
	value, ok := decodeJSONString(trimmed)
	if !ok {
		return nil, ErrCompatibleResponseInvalid
	}
	return &value, nil
}

func parseCompatibleReasoningDetails(raw json.RawMessage) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if !validCompatibleReasoningDetails(jsontext.Value(trimmed)) {
		return nil, ErrCompatibleResponseInvalid
	}
	var details []json.RawMessage
	if err := json.Unmarshal(trimmed, &details); err != nil {
		return nil, ErrCompatibleResponseInvalid
	}
	for _, detail := range details {
		if openRouterJSONHasForbiddenControl(detail) {
			return nil, ErrCompatibleResponseInvalid
		}
	}
	return details, nil
}

func parseCompatibleToolCalls(raw json.RawMessage) ([]ProviderToolCall, json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil, nil
	}
	if trimmed[0] != '[' {
		return nil, nil, ErrCompatibleResponseInvalid
	}
	if openRouterJSONHasForbiddenControl(trimmed) {
		return nil, nil, ErrCompatibleResponseInvalid
	}
	var rawCalls []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawCalls); err != nil {
		return nil, nil, ErrCompatibleResponseInvalid
	}
	calls := make([]ProviderToolCall, 0, len(rawCalls))
	for _, rawCall := range rawCalls {
		call, err := parseCompatibleToolCall(rawCall)
		if err != nil {
			return nil, nil, err
		}
		calls = append(calls, call)
	}
	return calls, cloneRawMessage(json.RawMessage(trimmed)), nil
}

func parseCompatibleToolCall(raw json.RawMessage) (ProviderToolCall, error) {
	var wire struct {
		ID       json.RawMessage `json:"id"`
		Type     json.RawMessage `json:"type"`
		Function json.RawMessage `json:"function"`
	}
	if json.Unmarshal(raw, &wire) != nil {
		return ProviderToolCall{}, ErrCompatibleResponseInvalid
	}
	id, ok := decodeJSONString(wire.ID)
	if !ok || id == "" || openRouterHasStrictControl(id) {
		return ProviderToolCall{}, ErrCompatibleResponseInvalid
	}
	callType, ok := decodeJSONString(wire.Type)
	if !ok || callType != compatibleToolTypeFunction {
		return ProviderToolCall{}, ErrCompatibleResponseInvalid
	}
	var function struct {
		Name      json.RawMessage `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(wire.Function, &function) != nil {
		return ProviderToolCall{}, ErrCompatibleResponseInvalid
	}
	name, ok := decodeJSONString(function.Name)
	if !ok || name == "" || openRouterHasStrictControl(name) {
		return ProviderToolCall{}, ErrCompatibleResponseInvalid
	}
	arguments, ok := decodeJSONString(function.Arguments)
	if !ok {
		return ProviderToolCall{}, ErrCompatibleResponseInvalid
	}
	if openRouterJSONHasForbiddenControl([]byte(arguments)) {
		return ProviderToolCall{}, ErrCompatibleResponseInvalid
	}
	var input ToolParams
	if err := json.Unmarshal([]byte(arguments), &input); err != nil {
		return ProviderToolCall{}, ErrCompatibleResponseInvalid
	}
	return ProviderToolCall{
		ID: id, Name: name, Input: input, RawArguments: arguments,
	}, nil
}

func isOpenAIReasoningModel(model string) bool {
	if len(model) >= 2 && model[0] == 'o' && model[1] >= '0' && model[1] <= '9' {
		return true
	}
	return strings.HasPrefix(model, "gpt-") && len(model) >= 5 && model[4] >= '5' && model[4] <= '9'
}
