package l0

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"strconv"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	maxCompatibleSafeInteger = 1<<53 - 1
	compatibleUserRole       = "user"
	compatibleAssistantRole  = "assistant"
	compatibleCachedTokens   = "cached_tokens" //nolint:gosec // Provider usage field name.
	compatibleReasoningCount = "reasoning_tokens"
)

// ErrCompatibleResponseInvalid indicates that a response fails the serial text provider contract.
var ErrCompatibleResponseInvalid = errors.New(string(leaf.ProviderResponseInvalid))

// ErrCompatibleResponseTooLarge marks a response exceeding the resolved route's raw byte cap.
var ErrCompatibleResponseTooLarge = errors.New(string(leaf.ProviderResponseTooLarge))

// ErrCompatiblePromptInvalid indicates that a prompt fails the completion task bounds.
var ErrCompatiblePromptInvalid = errors.New("invalid completion prompt")

// CompatibleChatRequest holds the exact body bytes and their SHA-256 digest.
type CompatibleChatRequest struct {
	Body   []byte
	SHA256 leaf.Digest
}

// CompatibleChatUsage holds the validated counts reported by the provider.
type CompatibleChatUsage struct {
	PromptTokens        int64
	CompletionTokens    int64
	TotalTokens         int64
	CacheReadTokens     *int64
	CacheCreationTokens *int64
	ReasoningTokens     *int64
}

// HasNoTokens reports usage that names no prompt and no completion tokens.
// Compatible responses reach this state only with explicit all-zero counts: parseCompatibleUsage
// rejects absent or null usage. The OpenRouter decoder also yields it for absent or null usage.
func (u CompatibleChatUsage) HasNoTokens() bool {
	return u.PromptTokens == 0 && u.CompletionTokens == 0
}

// CompatibleChatResult contains a single final assistant message and its usage.
type CompatibleChatResult struct {
	Model        string
	Content      string
	FinishReason string
	Usage        CompatibleChatUsage
}

type compatibleUserMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type compatibleRequestWire struct {
	Model       string                   `json:"model"`
	Messages    [1]compatibleUserMessage `json:"messages"`
	MaxTokens   int64                    `json:"max_completion_tokens,omitzero"`
	Temperature jsontext.Value           `json:"temperature,omitzero"`
}

// BuildCompatibleChatRequest projects one text prompt for a pinned route in provider wire order.
func BuildCompatibleChatRequest(route CompatibleRoute, prompt string) (CompatibleChatRequest, error) {
	if CompatibleCredentialEnv(route.Profile) == "" {
		return CompatibleChatRequest{}, ErrCompatibleProfileUnsupported
	}
	if !leaf.ValidCompletionPrompt(prompt) {
		return CompatibleChatRequest{}, ErrCompatiblePromptInvalid
	}
	return buildCompatibleBody(route, prompt)
}

// BuildCompatiblePlanningRequest projects one planning prompt for a pinned route.
func BuildCompatiblePlanningRequest(route CompatibleRoute, prompt string) (CompatibleChatRequest, error) {
	if CompatibleCredentialEnv(route.Profile) == "" {
		return CompatibleChatRequest{}, ErrCompatibleProfileUnsupported
	}
	if !leaf.ValidPlanningPrompt(prompt) {
		return CompatibleChatRequest{}, ErrCompatiblePromptInvalid
	}
	return buildCompatibleBody(route, prompt)
}

func buildCompatibleBody(route CompatibleRoute, prompt string) (CompatibleChatRequest, error) {
	wire := compatibleRequestWire{
		Model: route.Model, Messages: [1]compatibleUserMessage{{Role: compatibleUserRole, Content: prompt}},
		MaxTokens: route.MaxCompletionTokens,
	}
	if route.Temperature.IsSet() {
		if !finiteCompatibleTemperature(route.Temperature.Value) {
			return CompatibleChatRequest{}, ErrCompatibleProfileMismatch
		}
		if route.Profile != schemas.CompatibleProfileOpenAI {
			wire.Temperature = jsontext.Value(jsNumberString(route.Temperature.Value))
		}
	}
	body, err := jsonv2.Marshal(wire)
	if err != nil {
		return CompatibleChatRequest{}, ErrCompatibleProfileMismatch
	}
	digest := sha256.Sum256(body)
	return CompatibleChatRequest{Body: body, SHA256: leaf.Digest(hex.EncodeToString(digest[:]))}, nil
}

type compatibleResponseWire struct {
	Model   string              `json:"model"`
	Choices []compatibleChoice  `json:"choices"`
	Usage   compatibleUsageWire `json:"usage"`
}

type compatibleChoice struct {
	Message      compatibleAssistantMessage `json:"message"`
	FinishReason string                     `json:"finish_reason"`
}

type compatibleAssistantMessage struct {
	Role             string         `json:"role"`
	Content          string         `json:"content"`
	Refusal          string         `json:"refusal"`
	ToolCalls        jsontext.Value `json:"tool_calls"`
	ReasoningContent jsontext.Value `json:"reasoning_content"`
	ReasoningDetails jsontext.Value `json:"reasoning_details"`
}

type compatibleUsageWire struct {
	PromptTokens      jsontext.Value `json:"prompt_tokens"`
	CompletionTokens  jsontext.Value `json:"completion_tokens"`
	TotalTokens       jsontext.Value `json:"total_tokens"`
	PromptDetails     jsontext.Value `json:"prompt_tokens_details"`
	CompletionDetails jsontext.Value `json:"completion_tokens_details"`
}

// ParseCompatibleChatResponse validates one bounded response and returns final text and usage.
func ParseCompatibleChatResponse(body []byte, route CompatibleRoute) (CompatibleChatResult, error) {
	if len(body) > route.MaxResponseBytes {
		return CompatibleChatResult{}, ErrCompatibleResponseTooLarge
	}
	var wire compatibleResponseWire
	if jsonv2.Unmarshal(body, &wire) != nil || wire.Model == "" || len(wire.Choices) != 1 {
		return CompatibleChatResult{}, ErrCompatibleResponseInvalid
	}
	choice := wire.Choices[0]
	if choice.FinishReason != leaf.ProviderFinishStop || !validCompatibleAssistant(choice.Message) {
		return CompatibleChatResult{}, ErrCompatibleResponseInvalid
	}
	usage, err := parseCompatibleUsage(wire.Usage)
	if err != nil {
		return CompatibleChatResult{}, err
	}
	return CompatibleChatResult{
		Model: wire.Model, Content: choice.Message.Content, FinishReason: choice.FinishReason, Usage: usage,
	}, nil
}

func validCompatibleAssistant(message compatibleAssistantMessage) bool {
	if message.Role != compatibleAssistantRole || jsTrim(message.Content) == "" || message.Refusal != "" {
		return false
	}
	if len(message.ToolCalls) != 0 && !emptyCompatibleCalls(message.ToolCalls) {
		return false
	}
	if len(message.ReasoningContent) != 0 && message.ReasoningContent.Kind() != '"' {
		return false
	}
	return validCompatibleReasoningDetails(message.ReasoningDetails)
}

func emptyCompatibleCalls(raw jsontext.Value) bool {
	var calls []jsontext.Value
	return raw.Kind() == '[' && jsonv2.Unmarshal(raw, &calls) == nil && len(calls) == 0
}

func validCompatibleReasoningDetails(raw jsontext.Value) bool {
	if len(raw) == 0 {
		return true
	}
	var details []jsontext.Value
	if raw.Kind() != '[' || jsonv2.Unmarshal(raw, &details) != nil {
		return false
	}
	for _, detail := range details {
		if detail.Kind() != '{' {
			return false
		}
	}
	return true
}

func parseCompatibleUsage(wire compatibleUsageWire) (CompatibleChatUsage, error) {
	prompt, promptOK := compatibleTokenCount(wire.PromptTokens)
	completion, completionOK := compatibleTokenCount(wire.CompletionTokens)
	total, totalOK := compatibleTokenCount(wire.TotalTokens)
	if !promptOK || !completionOK || !totalOK || prompt+completion != total {
		return CompatibleChatUsage{}, ErrCompatibleResponseInvalid
	}
	cache, cacheOK := compatibleTokenDetail(wire.PromptDetails, compatibleCachedTokens, prompt)
	reasoning, reasoningOK := compatibleTokenDetail(wire.CompletionDetails, compatibleReasoningCount, completion)
	if !cacheOK || !reasoningOK {
		return CompatibleChatUsage{}, ErrCompatibleResponseInvalid
	}
	return CompatibleChatUsage{
		PromptTokens: prompt, CompletionTokens: completion, TotalTokens: total,
		CacheReadTokens: cache, ReasoningTokens: reasoning,
	}, nil
}

func compatibleTokenCount(raw jsontext.Value) (int64, bool) {
	count, err := strconv.ParseInt(string(raw), 10, 64)
	return count, err == nil && count >= 0 && count <= maxCompatibleSafeInteger
}

func compatibleTokenDetail(raw jsontext.Value, key string, parent int64) (*int64, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	var details map[string]jsontext.Value
	if raw.Kind() != '{' || jsonv2.Unmarshal(raw, &details) != nil {
		return nil, false
	}
	value, present := details[key]
	if !present {
		return nil, true
	}
	count, ok := compatibleTokenCount(value)
	if !ok || count > parent {
		return nil, false
	}
	return &count, true
}
