package l0

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// OpenRouter defaults and recorded limits.
const (
	// OpenRouterDefaultModel is the default OpenRouter model identifier.
	OpenRouterDefaultModel = "openai/gpt-4o-mini"
	// OpenRouterOrigin is the pinned OpenRouter origin.
	OpenRouterOrigin = "https://openrouter.ai"
	// OpenRouterChatPath is the pinned OpenRouter chat completions path.
	OpenRouterChatPath = "/api/v1/chat/completions"
	// OpenRouterDefaultTimeoutMs is the default OpenRouter timeout in milliseconds.
	OpenRouterDefaultTimeoutMs = 60_000
	// OpenRouterDefaultRetryMaxAttempts is the default OpenRouter retry attempt count.
	OpenRouterDefaultRetryMaxAttempts = 3
	// OpenRouterDefaultRetryBackoffMs is the default OpenRouter retry backoff in milliseconds.
	OpenRouterDefaultRetryBackoffMs = 1000
	// OpenRouterDefaultResponseBytes is the default raw response size cap.
	OpenRouterDefaultResponseBytes = leaf.OpenaiCompatibleMaxResponseBytes
	// OpenRouterPrivacyMinClassification is the first classification that forces privacy pins.
	OpenRouterPrivacyMinClassification = leaf.DataClassificationConfidential
	// OpenRouterSessionMaxChars bounds the sticky session identifier.
	OpenRouterSessionMaxChars = 256
	// OpenRouterErrorFieldMaxChars bounds one cleaned upstream error field.
	OpenRouterErrorFieldMaxChars = 300
	// OpenRouterModelIDMaxChars bounds one cleaned response model identifier.
	OpenRouterModelIDMaxChars = 200
	// OpenRouterRetryAfterMaxMs caps a parsed Retry-After wait.
	OpenRouterRetryAfterMaxMs = 3_600_000
	// OpenRouterErrorBodyMaxBytes bounds a recorded OpenRouter error body.
	OpenRouterErrorBodyMaxBytes = 64 << 10
	// TokenizerSafetyFactorClaude47 adds input-token headroom for Claude 4.7 and later.
	TokenizerSafetyFactorClaude47 = 1.3
)

// OpenRouter recorded header, site and shaping constants.
const (
	// OpenRouterHeaderReferer carries the ranking site URL.
	OpenRouterHeaderReferer = "HTTP-Referer"
	// OpenRouterHeaderTitle carries the ranking site name.
	OpenRouterHeaderTitle = "X-Title"
	// OpenRouterDefaultSiteName is the default ranking site name.
	OpenRouterDefaultSiteName = "Exaix"
	// OpenRouterDefaultSiteURL is the default ranking site URL.
	OpenRouterDefaultSiteURL = "https://exaix.dev"
	// OpenRouterFinishReasonLength marks a reply cut off at the token limit.
	OpenRouterFinishReasonLength = "length"
	// OpenRouterToolsParameter names the capability parameter that allows tool definitions.
	OpenRouterToolsParameter = "tools"
	// OpenRouterNativeFinishRefusal is the native finish reason that maps to refusal.
	OpenRouterNativeFinishRefusal = "refusal"

	openRouterStructuredSchemaMaxBytes   = 64 << 10
	openRouterStructuredSchemaMaxNesting = 64
	openRouterJSONModeInstruction        = "Respond with a single json object matching the supplied schema. " +
		"This overrides any earlier instruction to use <content> or other wrapper tags. The first character of your " +
		"reply must be {. No prose, no markdown fence."
	openRouterStructuredSchemaName         = "exaix_structured_output"
	openRouterJSONInstructionSeparator     = "\n\n"
	openRouterJSONSchemaInstructionPrefix  = "JSON schema: "
	openRouterStructuredModeJSONSchema     = "json_schema"
	openRouterStructuredModeJSONObject     = "json_object"
	openRouterStructuredReasonRouteRefused = "route_refused_json_schema"
	openRouterToolChoiceAny                = "any"
)

// OpenRouter keyword, status and model parsing constants.
const (
	openRouterJSONNull               = "null"
	openRouterKeywordType            = "type"
	openRouterKeywordName            = "name"
	openRouterTextPartType           = "text"
	openRouterHTTPBadRequest         = 400
	openRouterHTTPUnauthorized       = 401
	openRouterHTTPPaymentRequired    = 402
	openRouterHTTPForbidden          = 403
	openRouterHTTPNotFound           = 404
	openRouterHTTPRequestTimeout     = 408
	openRouterHTTPPayloadTooLarge    = 413
	openRouterHTTPTooManyRequests    = 429
	openRouterHTTPMinServerError     = 500
	openRouterHTTPMaxServerError     = 599
	openRouterHTTPServiceUnavailable = 503
	claudeModelMinorPartCount        = 3
)

// UsageCostSource names how a settled call obtained its cost.
const (
	UsageCostSourceProviderReported = string(CostSourceProviderReported)
	UsageCostSourcePartial          = "partial"
	UsageCostSourceEstimated        = string(CostSourceEstimated)
	UsageCostSourceUnknown          = "unknown"
)

var (
	// ErrOpenRouterToolsUnsupported reports a tool-bearing request on an entry without tools support.
	ErrOpenRouterToolsUnsupported = errors.New(string(leaf.ProviderUnsupportedCallOption))
	// ErrOpenRouterPrivacyUnenforceable reports privacy pins that cannot be enforced.
	ErrOpenRouterPrivacyUnenforceable = errors.New(string(leaf.ProviderFallbackPrivacyUnenforceable))
)

//go:embed testdata/reference/openrouter_capabilities.json
var openRouterCapabilitiesJSON []byte

// OpenRouterReasoningCapability describes one model's reasoning controls.
type OpenRouterReasoningCapability struct {
	Mandatory         bool
	SupportedEfforts  []string
	DefaultEffort     string
	SupportsMaxTokens bool
}

// OpenRouterCapability is one recorded static capability entry.
type OpenRouterCapability struct {
	ID                  string
	ContextLength       int
	SupportedParameters []string
	InputPerMtok        *float64
	OutputPerMtok       *float64
	Reasoning           *OpenRouterReasoningCapability
	Tokenizer           string
}

// SupportsTools reports whether the entry lists the tools parameter.
func (c OpenRouterCapability) SupportsTools() bool {
	return slices.Contains(c.SupportedParameters, OpenRouterToolsParameter)
}

// EstimatorModel returns the tokenizer estimator model for the capability family.
func (c OpenRouterCapability) EstimatorModel(configured string) string {
	switch c.Tokenizer {
	case "GPT":
		return "gpt-4o"
	case "Claude":
		return "claude-sonnet-4"
	case "Gemini":
		return "gemini-2.5-flash"
	default:
		return configured
	}
}

// OpenRouterCapabilityTable holds the recorded capability entries by model id.
type OpenRouterCapabilityTable struct {
	entries map[string]OpenRouterCapability
}

// Lookup returns the recorded capability of a model.
func (t OpenRouterCapabilityTable) Lookup(model string) (OpenRouterCapability, bool) {
	entry, ok := t.entries[model]
	return entry, ok
}

type openRouterCapabilityFile struct {
	Entries []openRouterCapabilityEntry `json:"entries"`
}

type openRouterCapabilityEntry struct {
	ID                  string                  `json:"id"`
	ContextLength       int                     `json:"context_length"`
	SupportedParameters []string                `json:"supported_parameters"`
	Reasoning           *openRouterReasoningRef `json:"reasoning"`
	Tokenizer           string                  `json:"tokenizer"`
	Pricing             struct {
		PromptPerToken     string `json:"prompt_per_token"`
		CompletionPerToken string `json:"completion_per_token"`
	} `json:"pricing"`
}

type openRouterReasoningRef struct {
	Mandatory         bool     `json:"mandatory"`
	SupportedEfforts  []string `json:"supported_efforts"`
	DefaultEffort     string   `json:"default_effort"`
	SupportsMaxTokens bool     `json:"supports_max_tokens"`
}

// DefaultOpenRouterCapabilities parses the embedded recorded capability table.
func DefaultOpenRouterCapabilities() OpenRouterCapabilityTable {
	var file openRouterCapabilityFile
	if err := json.Unmarshal(openRouterCapabilitiesJSON, &file); err != nil {
		return OpenRouterCapabilityTable{entries: map[string]OpenRouterCapability{}}
	}
	entries := make(map[string]OpenRouterCapability, len(file.Entries))
	for _, raw := range file.Entries {
		capability := OpenRouterCapability{
			ID: raw.ID, ContextLength: raw.ContextLength, Tokenizer: raw.Tokenizer,
			SupportedParameters: slices.Clone(raw.SupportedParameters),
			InputPerMtok:        parseOpenRouterPricePerToken(raw.Pricing.PromptPerToken),
			OutputPerMtok:       parseOpenRouterPricePerToken(raw.Pricing.CompletionPerToken),
		}
		if raw.Reasoning != nil {
			capability.Reasoning = &OpenRouterReasoningCapability{
				Mandatory: raw.Reasoning.Mandatory, SupportedEfforts: slices.Clone(raw.Reasoning.SupportedEfforts),
				DefaultEffort: raw.Reasoning.DefaultEffort, SupportsMaxTokens: raw.Reasoning.SupportsMaxTokens,
			}
		}
		entries[raw.ID] = capability
	}
	return OpenRouterCapabilityTable{entries: entries}
}

func parseOpenRouterPricePerToken(raw string) *float64 {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return nil
	}
	perMtok := value * float64(leaf.TokensPerMtok)
	return &perMtok
}

// OpenRouterReasoningBody is the reasoning object placed on the request body.
type OpenRouterReasoningBody struct {
	Effort    string `json:"effort,omitzero"`
	MaxTokens *int64 `json:"max_tokens,omitzero"`
	Enabled   *bool  `json:"enabled,omitzero"`
}

// ReasoningFor selects the reasoning object that the capability entry accepts.
// Effort wins over a budget; thinking off uses enabled false or the lowest listed effort when mandatory.
func ReasoningFor(
	effort string, thinking *bool, thinkingBudget *int64, capability *OpenRouterCapability,
) *OpenRouterReasoningBody {
	if capability == nil || capability.Reasoning == nil {
		return nil
	}
	reasoning := capability.Reasoning
	if effort != "" && slices.Contains(reasoning.SupportedEfforts, effort) {
		return &OpenRouterReasoningBody{Effort: effort}
	}
	if thinkingBudget != nil && reasoning.SupportsMaxTokens {
		return &OpenRouterReasoningBody{MaxTokens: thinkingBudget}
	}
	if thinking != nil && !*thinking {
		if !reasoning.Mandatory {
			enabled := false
			return &OpenRouterReasoningBody{Enabled: &enabled}
		}
		for _, candidate := range []string{"minimal", "low", "medium", "high", "xhigh", "max"} {
			if slices.Contains(reasoning.SupportedEfforts, candidate) {
				return &OpenRouterReasoningBody{Effort: candidate}
			}
		}
	}
	return nil
}

// OpenRouterHints holds the best-effort sampling and parallel-call hints.
type OpenRouterHints struct {
	Temperature       *float64
	TopP              *float64
	Stop              []string
	ParallelToolCalls *bool
}

// DropUnlistedHints removes each hint that the capability entry does not list.
func DropUnlistedHints(hints *OpenRouterHints, capability *OpenRouterCapability) {
	if hints == nil || capability == nil {
		return
	}
	if !slices.Contains(capability.SupportedParameters, "temperature") {
		hints.Temperature = nil
	}
	if !slices.Contains(capability.SupportedParameters, "top_p") {
		hints.TopP = nil
	}
	if !slices.Contains(capability.SupportedParameters, "stop") {
		hints.Stop = nil
	}
	if !slices.Contains(capability.SupportedParameters, "parallel_tool_calls") {
		hints.ParallelToolCalls = nil
	}
}

// RequireParameters sets provider.require_parameters true for a routed feature unless the operator set it.
func RequireParameters(provider *schemas.OpenRouterProviderRouting, routed bool) *schemas.OpenRouterProviderRouting {
	if !routed {
		return provider
	}
	if provider == nil {
		return &schemas.OpenRouterProviderRouting{RequireParameters: schemas.Set(true)}
	}
	if provider.RequireParameters.IsAbsent() {
		copied := *provider
		copied.RequireParameters = schemas.Set(true)
		return &copied
	}
	return provider
}

// SessionKey returns the sticky session key for a trace id, or empty when it cannot be sent.
func SessionKey(traceID string, routing *schemas.OpenRouterProviderRouting) string {
	if traceID == "" || len(traceID) > OpenRouterSessionMaxChars {
		return ""
	}
	if routing != nil && routing.Order != nil {
		return ""
	}
	return traceID
}

// CleanOpenRouterUpstreamText replaces Cc and Cf control characters with spaces, trims and caps the text.
func CleanOpenRouterUpstreamText(value string, maxChars int) string {
	if maxChars <= 0 {
		return ""
	}
	valid := strings.ToValidUTF8(value, " ")
	replaced := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, valid)
	trimmed := strings.TrimSpace(replaced)
	var builder strings.Builder
	count := 0
	for _, r := range trimmed {
		if count == maxChars {
			break
		}
		builder.WriteRune(r)
		count++
	}
	return builder.String()
}

// OpenRouterCacheControl is the cache breakpoint marker on a text content part.
type OpenRouterCacheControl struct {
	Type string `json:"type"`
}

// OpenRouterCacheControlPart is one cached user text part.
type OpenRouterCacheControlPart struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text"`
	CacheControl OpenRouterCacheControl `json:"cache_control"`
}

// ApplyCacheControl wraps a leading user prompt in one cache breakpoint for a documented model.
// It returns the plain string when caching is disabled or the model is not listed.
func ApplyCacheControl(content, model string, enabled bool) any {
	if !enabled || !hasOpenRouterExplicitCache(model) {
		return content
	}
	return []OpenRouterCacheControlPart{{
		Type: openRouterTextPartType, Text: content, CacheControl: OpenRouterCacheControl{Type: "ephemeral"},
	}}
}

func hasOpenRouterExplicitCache(model string) bool {
	if strings.HasPrefix(model, "anthropic/claude") || strings.HasPrefix(model, "google/gemini") {
		return true
	}
	switch model {
	case "deepseek/deepseek-v3.2", "qwen/qwen3-max", "qwen/qwen-plus",
		"qwen/qwen3.6-plus", "qwen/qwen3-coder-plus", "qwen/qwen3-coder-flash":
		return true
	default:
		return false
	}
}

// OpenRouterFailureClass names the breaker effect of one OpenRouter failure.
type OpenRouterFailureClass string

// OpenRouter failure classes.
const (
	OpenRouterFailureCountedFailure OpenRouterFailureClass = "counted_failure"
	OpenRouterFailureCooldown       OpenRouterFailureClass = "cooldown"
	OpenRouterFailureOpenNow        OpenRouterFailureClass = "open_now"
	OpenRouterFailureNotCounted     OpenRouterFailureClass = "not_counted"
)

// OpenRouterFailure is the typed failure mapped from one OpenRouter error response.
type OpenRouterFailure struct {
	Class          OpenRouterFailureClass
	Reason         leaf.ProviderReason
	Retryable      bool
	RetryAfter     time.Duration
	Message        string
	routingRefusal bool
}

// OpenRouterResult is one decoded OpenRouter response.
type OpenRouterResult struct {
	Model              string
	Content            string
	FinishReason       string
	NativeFinishReason string
	Usage              CompatibleChatUsage
	ReasoningContent   *string
	ReasoningDetails   []json.RawMessage
	RawToolCalls       json.RawMessage
	ToolCalls          []ProviderToolCall
}

// OpenRouterRequest holds one logical OpenRouter completion request.
type OpenRouterRequest struct {
	Model              string
	Prompt             string
	MaxTokens          int64
	Temperature        schemas.Field[float64]
	TopP               schemas.Field[float64]
	Stop               []string
	TraceID            string
	Config             schemas.AIOpenRouterConfig
	Classification     leaf.DataClassification
	Capability         *OpenRouterCapability
	ManagedHop         bool
	Tools              []Tool
	ToolChoice         string
	ForcedToolName     string
	DisableParallel    bool
	NativeConversation *NativeConversation
	PriorRound         *ProviderToolRound
	JSONSchema         json.RawMessage
	Effort             string
	Thinking           *bool
	ThinkingBudget     *int64
	structuredPlan     *OpenRouterStructuredPlan
}

// EncodeOpenRouterRequest builds the pinned OpenRouter request body and digest.
func EncodeOpenRouterRequest(in OpenRouterRequest) (CompatibleChatRequest, error) {
	if len(in.Tools) > 0 && in.Capability != nil && !in.Capability.SupportsTools() {
		return CompatibleChatRequest{}, ErrOpenRouterToolsUnsupported
	}
	routing, err := OpenRouterPrivacyPlan(in.Config, in.Classification, in.ManagedHop)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	if !leaf.ValidPlanningPrompt(in.Prompt) {
		return CompatibleChatRequest{}, ErrCompatiblePromptInvalid
	}
	if in.MaxTokens < 0 {
		return CompatibleChatRequest{}, ErrCompatibleProfileMismatch
	}
	temperature, err := openRouterTemperature(in.Temperature)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	topP, err := openRouterTopP(in.TopP)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	messages, err := openRouterMessages(in)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	responseFormat, err := openRouterResponseFormat(in, messages, in.Prompt)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	applyOpenRouterCacheControl(messages, in.Model, in.Config.CacheControl)
	tools := openRouterToolDefinitions(in.Tools)
	toolChoice, err := openRouterToolChoice(in)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	reasoning := ReasoningFor(in.Effort, in.Thinking, in.ThinkingBudget, in.Capability)
	hints := openRouterRequestHints(in, temperature, topP, len(tools) > 0)
	DropUnlistedHints(&hints, in.Capability)
	provider := openRouterProviderRouting(routing, len(tools) > 0 || len(responseFormat) > 0 || reasoning != nil)
	wire := openRouterRequestWire{
		Model: in.Model, Messages: messages, MaxTokens: in.MaxTokens, Temperature: hints.Temperature,
		TopP: hints.TopP, Stop: hints.Stop, Tools: tools, ToolChoice: toolChoice,
		ParallelToolCalls: hints.ParallelToolCalls, Reasoning: reasoning,
		ResponseFormat: responseFormat, Provider: provider,
		SessionID: SessionKey(in.TraceID, routing.Provider),
	}
	body, err := jsonv2.Marshal(wire)
	if err != nil {
		return CompatibleChatRequest{}, ErrCompatibleProfileMismatch
	}
	digest := sha256.Sum256(body)
	return CompatibleChatRequest{Body: body, SHA256: leaf.Digest(hex.EncodeToString(digest[:]))}, nil
}

// OpenRouterRetryRequest returns the next request variant after a routing refusal.
// A forced tool choice retries once with auto, then a json_schema plan retries once with json_object.
// It returns ok=false when failure is not a routing refusal or no weaker attempt remains.
func OpenRouterRetryRequest(
	in OpenRouterRequest, failure OpenRouterFailure,
) (OpenRouterRequest, bool, error) {
	if !failure.routingRefusal {
		return in, false, nil
	}
	if openRouterForcedToolChoice(in) {
		next := in
		next.ToolChoice = planningLoopToolChoiceAuto
		next.ForcedToolName = ""
		return next, true, nil
	}
	plan, hasPlan, err := openRouterRequestPlan(in)
	if err != nil {
		return in, false, err
	}
	if !hasPlan || plan.Mode != openRouterStructuredModeJSONSchema {
		return in, false, nil
	}
	fallback, err := PlanOpenRouterRouteFallback(in.JSONSchema)
	if err != nil {
		return in, false, err
	}
	next := in
	next.structuredPlan = &fallback
	return next, true, nil
}

type openRouterRequestWire struct {
	Model             string                   `json:"model"`
	Messages          []any                    `json:"messages"`
	MaxTokens         int64                    `json:"max_tokens,omitzero"`
	Temperature       *float64                 `json:"temperature,omitzero"`
	TopP              *float64                 `json:"top_p,omitzero"`
	Stop              []string                 `json:"stop,omitzero"`
	Tools             []openRouterToolWire     `json:"tools,omitzero"`
	ToolChoice        json.RawMessage          `json:"tool_choice,omitzero"`
	ParallelToolCalls *bool                    `json:"parallel_tool_calls,omitzero"`
	Reasoning         *OpenRouterReasoningBody `json:"reasoning,omitzero"`
	ResponseFormat    json.RawMessage          `json:"response_format,omitzero"`
	Provider          *openRouterProviderWire  `json:"provider,omitzero"`
	SessionID         string                   `json:"session_id,omitzero"`
}

type openRouterProviderWire struct {
	Order             []string                `json:"order,omitzero"`
	Only              []string                `json:"only,omitzero"`
	Ignore            []string                `json:"ignore,omitzero"`
	Sort              string                  `json:"sort,omitzero"`
	RequireParameters *bool                   `json:"require_parameters,omitzero"`
	AllowFallbacks    *bool                   `json:"allow_fallbacks,omitzero"`
	Quantizations     []string                `json:"quantizations,omitzero"`
	MaxPrice          *openRouterMaxPriceWire `json:"max_price,omitzero"`
	ZDR               *bool                   `json:"zdr,omitzero"`
	DataCollection    string                  `json:"data_collection,omitzero"`
}

type openRouterMaxPriceWire struct {
	Prompt     *float64 `json:"prompt,omitzero"`
	Completion *float64 `json:"completion,omitzero"`
	Request    *float64 `json:"request,omitzero"`
	Image      *float64 `json:"image,omitzero"`
}

type openRouterToolWire struct {
	Type     string                 `json:"type"`
	Function openRouterFunctionWire `json:"function"`
}

type openRouterFunctionWire struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitzero"`
	Parameters  ToolSchema `json:"parameters"`
}

type openRouterUserWire struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type openRouterAssistantWire struct {
	Role             string            `json:"role"`
	Content          *string           `json:"content"`
	ReasoningDetails []json.RawMessage `json:"reasoning_details,omitzero"`
	ToolCalls        json.RawMessage   `json:"tool_calls,omitzero"`
}

type openRouterToolMessageWire struct {
	Role       string `json:"role"`
	ToolCallID string `json:"tool_call_id"`
	Content    string `json:"content"`
}

func openRouterTemperature(value schemas.Field[float64]) (*float64, error) {
	if value.IsAbsent() {
		//nolint:nilnil // An absent temperature omits the field.
		return nil, nil
	}
	if value.IsNull() || !finiteCompatibleTemperature(value.Value) {
		return nil, ErrCompatibleProfileMismatch
	}
	out := value.Value
	return &out, nil
}

func openRouterTopP(value schemas.Field[float64]) (*float64, error) {
	if value.IsAbsent() {
		//nolint:nilnil // An absent top_p omits the field.
		return nil, nil
	}
	if value.IsNull() || !finiteCompatibleTemperature(value.Value) {
		return nil, ErrCompatibleProfileMismatch
	}
	out := value.Value
	return &out, nil
}

func openRouterMessages(in OpenRouterRequest) ([]any, error) {
	if in.NativeConversation != nil {
		return openRouterNativeMessages(in.Prompt, *in.NativeConversation)
	}
	messages := []any{&openRouterUserWire{Role: compatibleUserRole, Content: in.Prompt}}
	if in.PriorRound != nil {
		round, err := openRouterRoundMessages(*in.PriorRound)
		if err != nil {
			return nil, err
		}
		messages = append(messages, round...)
	}
	return messages, nil
}

func openRouterNativeMessages(prompt string, conversation NativeConversation) ([]any, error) {
	if !validNativeConversation(prompt, conversation) {
		return nil, ErrCompatibleRequestInvalid
	}
	messages := []any{&openRouterUserWire{Role: compatibleUserRole, Content: conversation.InitialPrompt}}
	var err error
	if len(conversation.Rounds) > 0 {
		messages, err = appendOpenRouterRounds(messages, conversation.Rounds)
	} else {
		messages, err = appendOpenRouterTurns(messages, conversation.Turns)
	}
	if err != nil {
		return nil, err
	}
	if conversation.RoundInstruction != "" {
		messages = append(messages,
			&openRouterUserWire{Role: compatibleUserRole, Content: conversation.RoundInstruction})
	}
	return messages, nil
}

func appendOpenRouterRounds(messages []any, rounds []ProviderToolRound) ([]any, error) {
	for _, round := range rounds {
		roundMessages, err := openRouterRoundMessages(round)
		if err != nil {
			return nil, err
		}
		messages = append(messages, roundMessages...)
	}
	return messages, nil
}

func appendOpenRouterTurns(messages []any, turns []ProviderTurn) ([]any, error) {
	for _, turn := range turns {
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
		messages = append(messages,
			&openRouterAssistantWire{
				Role: compatibleAssistantRole, Content: cloneStringPointer(turn.AssistantContent),
				ToolCalls: rawCalls,
			},
			&openRouterToolMessageWire{
				Role: compatibleToolRoleTool, ToolCallID: turn.ToolUseID,
				Content: toolResultContentText(turn.ToolResultContent),
			},
		)
	}
	return messages, nil
}

func openRouterRoundMessages(round ProviderToolRound) ([]any, error) {
	assistant := round.Assistant
	if assistant.Provider != "" && assistant.Provider != string(leaf.ProviderOpenRouter) {
		return nil, ErrCompatibleRequestInvalid
	}
	rawCalls, err := compatibleAssistantToolCalls(assistant)
	if err != nil {
		return nil, err
	}
	messages := make([]any, 0, 1+len(round.Calls))
	messages = append(messages, &openRouterAssistantWire{
		Role: compatibleAssistantRole, Content: cloneStringPointer(assistant.AssistantContent),
		ReasoningDetails: slicesCloneRawMessages(assistant.ReasoningDetails), ToolCalls: rawCalls,
	})
	for _, call := range round.Calls {
		messages = append(messages, &openRouterToolMessageWire{
			Role: compatibleToolRoleTool, ToolCallID: call.ToolUseID,
			Content: toolResultContentText(call.ToolResultContent),
		})
	}
	return messages, nil
}

func openRouterResponseFormat(
	in OpenRouterRequest, messages []any, prompt string,
) (json.RawMessage, error) {
	plan, hasPlan, err := openRouterRequestPlan(in)
	if err != nil {
		return nil, err
	}
	if !hasPlan {
		return nil, nil
	}
	if plan.PromptInstruction != "" {
		effective, applyErr := ApplyJSONModeInstruction(prompt, plan.PromptInstruction)
		if applyErr != nil {
			return nil, applyErr
		}
		if !replaceOpenRouterPromptMessage(messages, prompt, effective) {
			return nil, ErrCompatiblePromptInvalid
		}
	}
	return plan.ResponseFormat, nil
}

func openRouterRequestPlan(
	in OpenRouterRequest,
) (OpenRouterStructuredPlan, bool, error) {
	if len(bytes.TrimSpace(in.JSONSchema)) == 0 {
		return OpenRouterStructuredPlan{}, false, nil
	}
	if in.structuredPlan != nil {
		return *in.structuredPlan, true, nil
	}
	plan, err := PlanOpenRouterOutput(in.JSONSchema)
	if err != nil {
		return OpenRouterStructuredPlan{}, false, err
	}
	return plan, true, nil
}

func openRouterForcedToolChoice(in OpenRouterRequest) bool {
	if len(in.Tools) == 0 {
		return false
	}
	if in.ForcedToolName == "" && in.ToolChoice != openRouterToolChoiceAny {
		return false
	}
	if len(in.Tools) != 1 {
		return false
	}
	if in.ForcedToolName != "" {
		return true
	}
	return in.ToolChoice == openRouterToolChoiceAny && in.Tools[0].Name != ""
}

func applyOpenRouterCacheControl(messages []any, model string, enabled bool) {
	if !enabled || len(messages) == 0 {
		return
	}
	user, ok := messages[0].(*openRouterUserWire)
	if !ok {
		return
	}
	content, ok := user.Content.(string)
	if !ok {
		return
	}
	user.Content = ApplyCacheControl(content, model, enabled)
}

func replaceOpenRouterPromptMessage(messages []any, prompt, effective string) bool {
	for _, message := range messages {
		user, ok := message.(*openRouterUserWire)
		if !ok {
			continue
		}
		content, isString := user.Content.(string)
		if isString && content == prompt {
			user.Content = effective
			return true
		}
	}
	return false
}

func openRouterToolDefinitions(tools []Tool) []openRouterToolWire {
	if len(tools) == 0 {
		return nil
	}
	out := make([]openRouterToolWire, 0, len(tools))
	for _, tool := range tools {
		description := tool.Description
		if tool.NativeDescription != nil {
			description = *tool.NativeDescription
		}
		out = append(out, openRouterToolWire{
			Type: compatibleToolTypeFunction,
			Function: openRouterFunctionWire{
				Name: tool.Name, Description: description, Parameters: tool.Parameters,
			},
		})
	}
	return out
}

type openRouterNamedToolChoice struct {
	Type     string                      `json:"type"`
	Function openRouterNamedToolFunction `json:"function"`
}

type openRouterNamedToolFunction struct {
	Name string `json:"name"`
}

func openRouterToolChoice(in OpenRouterRequest) (json.RawMessage, error) {
	if in.ToolChoice == planningLoopToolChoiceNone {
		return json.RawMessage(`"none"`), nil
	}
	if raw, ok, err := openRouterForcedToolChoiceWire(in); ok || err != nil {
		return raw, err
	}
	switch in.ToolChoice {
	case "":
		return nil, nil
	case planningLoopToolChoiceAuto, openRouterToolChoiceAny:
		return json.RawMessage(`"auto"`), nil
	default:
		return nil, ErrCompatibleRequestInvalid
	}
}

func openRouterForcedToolChoiceWire(
	in OpenRouterRequest,
) (raw json.RawMessage, ok bool, err error) {
	if in.ForcedToolName == "" && in.ToolChoice != openRouterToolChoiceAny {
		return nil, false, nil
	}
	if len(in.Tools) == 0 {
		if in.ToolChoice == openRouterToolChoiceAny {
			return json.RawMessage(`"auto"`), true, nil
		}
		return nil, false, nil
	}
	name := in.ForcedToolName
	if name == "" && len(in.Tools) == 1 {
		name = in.Tools[0].Name
	}
	if len(in.Tools) == 1 && name != "" {
		encoded, marshalErr := json.Marshal(openRouterNamedToolChoice{
			Type: "function", Function: openRouterNamedToolFunction{Name: name},
		})
		if marshalErr != nil {
			return nil, true, ErrCompatibleRequestInvalid
		}
		return encoded, true, nil
	}
	return json.RawMessage(`"auto"`), true, nil
}

func openRouterRequestHints(
	in OpenRouterRequest, temperature, topP *float64, hasTools bool,
) OpenRouterHints {
	hints := OpenRouterHints{Temperature: temperature, TopP: topP, Stop: in.Stop}
	if hasTools && in.DisableParallel && in.ToolChoice != planningLoopToolChoiceNone {
		parallel := false
		hints.ParallelToolCalls = &parallel
	}
	return hints
}

func openRouterProviderRouting(
	routing schemas.OpenRouterRoutingConfig, routed bool,
) *openRouterProviderWire {
	provider := routing.Provider
	if provider != nil || routed {
		provider = RequireParameters(provider, routed)
	}
	if provider == nil && routing.ZDR.IsAbsent() && routing.DataCollection.IsAbsent() {
		return nil
	}
	wire := &openRouterProviderWire{
		ZDR:            openRouterFieldPointer(routing.ZDR),
		DataCollection: openRouterFieldString(routing.DataCollection),
	}
	if provider == nil {
		return wire
	}
	wire.Order = provider.Order
	wire.Only = provider.Only
	wire.Ignore = provider.Ignore
	wire.Sort = openRouterFieldString(provider.Sort)
	wire.RequireParameters = openRouterFieldPointer(provider.RequireParameters)
	wire.AllowFallbacks = openRouterFieldPointer(provider.AllowFallbacks)
	wire.Quantizations = provider.Quantizations
	if provider.MaxPrice != nil {
		wire.MaxPrice = &openRouterMaxPriceWire{
			Prompt:     openRouterFieldPointer(provider.MaxPrice.Prompt),
			Completion: openRouterFieldPointer(provider.MaxPrice.Completion),
			Request:    openRouterFieldPointer(provider.MaxPrice.Request),
			Image:      openRouterFieldPointer(provider.MaxPrice.Image),
		}
	}
	return wire
}

func openRouterFieldPointer[T any](field schemas.Field[T]) *T {
	if !field.IsSet() {
		return nil
	}
	value := field.Value
	return &value
}

func openRouterFieldString(field schemas.Field[string]) string {
	if !field.IsSet() {
		return ""
	}
	return field.Value
}
