package l0

import (
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// CompatibleCallStarted is the action of a logical provider call start.
	CompatibleCallStarted = leaf.MilestoneLlmCallStarted
	// CompatibleCallCompleted is the action of a successful provider call.
	CompatibleCallCompleted = leaf.MilestoneLlmCallCompleted
	// CompatibleCallFailed is the action of a failed provider call.
	CompatibleCallFailed = "llm.call.failed"
	// CompatibleUsageRecorded is the action that records successful token usage.
	CompatibleUsageRecorded = "llm.usage"

	compatibleUnknownCost = "unknown"
	compatibleErrorType   = "ProviderError"
)

// CompatibleCallStartedPayload describes a call's input size and identity.
type CompatibleCallStartedPayload struct {
	PromptLength int    `json:"prompt_length"`
	Model        string `json:"model"`
	TraceID      string `json:"trace_id"`
}

// BuildCompatibleCallStarted reports the prompt length in Unicode runes.
func BuildCompatibleCallStarted(route CompatibleRoute, prompt, traceID string) CompatibleCallStartedPayload {
	return CompatibleCallStartedPayload{
		PromptLength: utf8.RuneCountInString(prompt), Model: route.ProviderID, TraceID: traceID,
	}
}

// CompatibleCallCompletedPayload reports successful usage with a verified cost or an unknown cost status.
type CompatibleCallCompletedPayload struct {
	DurationMS          int64    `json:"duration_ms"`
	PromptTokens        int64    `json:"prompt_tokens"`
	CompletionTokens    int64    `json:"completion_tokens"`
	TotalTokens         int64    `json:"total_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CostUSD             *float64 `json:"cost_usd,omitempty"`
	CostStatus          string   `json:"cost_status,omitempty"`
	Model               string   `json:"model"`
	TraceID             string   `json:"trace_id"`
	CostSource          string   `json:"cost_source,omitempty"`
	ReservedNUSD        *int64   `json:"reserved_nusd,omitempty"`
}

// BuildCompatibleCallCompleted reports usage under the pinned route model, with a verified cost or unknown status.
func BuildCompatibleCallCompleted(
	route CompatibleRoute, result CompatibleChatResult, traceID string, elapsed time.Duration, cost *float64,
) CompatibleCallCompletedPayload {
	payload := CompatibleCallCompletedPayload{
		DurationMS:   compatibleDurationMS(elapsed),
		PromptTokens: result.Usage.PromptTokens, CompletionTokens: result.Usage.CompletionTokens,
		TotalTokens: result.Usage.TotalTokens, Model: route.Model, TraceID: traceID,
	}
	if result.Usage.CacheReadTokens != nil {
		payload.CacheReadTokens = *result.Usage.CacheReadTokens
	}
	if result.Usage.CacheCreationTokens != nil {
		payload.CacheCreationTokens = *result.Usage.CacheCreationTokens
	}
	if cost != nil {
		costCopy := *cost
		payload.CostUSD = &costCopy
	} else {
		payload.CostStatus = compatibleUnknownCost
	}
	return payload
}

// CompatibleUsagePayload carries usage by provider and pinned model, with a verified cost or unknown status.
type CompatibleUsagePayload struct {
	Provider                 string   `json:"provider"`
	Model                    string   `json:"model"`
	InputTokens              int64    `json:"input_tokens"`
	OutputTokens             int64    `json:"output_tokens"`
	TotalTokens              int64    `json:"total_tokens"`
	CostUSD                  *float64 `json:"cost_usd,omitempty"`
	CostStatus               string   `json:"cost_status,omitempty"`
	CostSource               string   `json:"cost_source,omitempty"`
	ReportedCreditsUSD       *float64 `json:"reported_credits_usd,omitempty"`
	UpstreamInferenceCostUSD *float64 `json:"upstream_inference_cost_usd,omitempty"`
	CacheDiscountUSD         *float64 `json:"cache_discount_usd,omitempty"`
	EstimatedUSD             *float64 `json:"estimated_usd,omitempty"`
	DeltaUSD                 *float64 `json:"delta_usd,omitempty"`
}

// BuildCompatibleUsage projects validated usage with a verified cost or an unknown cost status.
func BuildCompatibleUsage(
	route CompatibleRoute, result CompatibleChatResult, cost *float64,
) CompatibleUsagePayload {
	payload := CompatibleUsagePayload{
		Provider: route.ProviderID, Model: route.Model, InputTokens: result.Usage.PromptTokens,
		OutputTokens: result.Usage.CompletionTokens, TotalTokens: result.Usage.TotalTokens,
	}
	if cost != nil {
		costCopy := *cost
		payload.CostUSD = &costCopy
	} else {
		payload.CostStatus = compatibleUnknownCost
	}
	return payload
}

// BuildOpenRouterUsage projects validated OpenRouter usage and its typed cost onto the llm.usage payload.
func BuildOpenRouterUsage(
	route CompatibleRoute, result CompatibleChatResult, cost OpenRouterUsageCost,
) CompatibleUsagePayload {
	payload := CompatibleUsagePayload{
		Provider: route.ProviderID, Model: route.Model, InputTokens: result.Usage.PromptTokens,
		OutputTokens: result.Usage.CompletionTokens, TotalTokens: result.Usage.TotalTokens,
		CostUSD: cloneCostUSD(cost.CostUSD), CostStatus: cost.Status, CostSource: cost.CostSource,
		ReportedCreditsUSD:       cloneCostUSD(cost.ReportedCreditsUSD),
		UpstreamInferenceCostUSD: cloneCostUSD(cost.UpstreamInferenceCostUSD),
		CacheDiscountUSD:         cloneCostUSD(cost.CacheDiscountUSD),
		EstimatedUSD:             cloneCostUSD(cost.EstimatedUSD),
		DeltaUSD:                 cloneCostUSD(cost.DeltaUSD),
	}
	if payload.CostUSD == nil && payload.CostStatus == "" {
		payload.CostStatus = compatibleUnknownCost
	}
	return payload
}

func cloneCostUSD(value *float64) *float64 {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

// CompatibleCallFailedPayload reports a bounded reason in place of remote error text.
type CompatibleCallFailedPayload struct {
	DurationMS         int64               `json:"duration_ms"`
	Error              leaf.ProviderReason `json:"error"`
	ErrorType          string              `json:"error_type"`
	ProviderReasonCode leaf.ProviderReason `json:"providerReasonCode"`
	Model              string              `json:"model"`
	TraceID            string              `json:"trace_id"`
}

// BuildCompatibleCallFailed uses the closed provider reason vocabulary for both error fields.
func BuildCompatibleCallFailed(
	route CompatibleRoute, reason leaf.ProviderReason, traceID string, elapsed time.Duration,
) CompatibleCallFailedPayload {
	if !reason.Valid() {
		reason = leaf.ProviderErrorReason
	}
	return CompatibleCallFailedPayload{
		DurationMS: compatibleDurationMS(elapsed), Error: reason, ErrorType: compatibleErrorType,
		ProviderReasonCode: reason, Model: route.ProviderID, TraceID: traceID,
	}
}

func compatibleDurationMS(elapsed time.Duration) int64 {
	return max(elapsed, 0).Round(time.Millisecond).Milliseconds()
}
