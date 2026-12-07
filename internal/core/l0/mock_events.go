package l0

import "time"

// MockCallCompletedPayload is the kept completion row of a mock call. Its cost is zero, not unknown.
type MockCallCompletedPayload struct {
	DurationMS          int64   `json:"duration_ms"`
	PromptTokens        int64   `json:"prompt_tokens"`
	CompletionTokens    int64   `json:"completion_tokens"`
	TotalTokens         int64   `json:"total_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CostUSD             float64 `json:"cost_usd"`
	Model               string  `json:"model"`
	TraceID             string  `json:"trace_id"`
}

// BuildMockCallStarted reports the prompt length in UTF-16 code units under the mock provider id.
func BuildMockCallStarted(providerID, prompt, traceID string) CompatibleCallStartedPayload {
	return CompatibleCallStartedPayload{PromptLength: utf16Length(prompt), Model: providerID, TraceID: traceID}
}

// BuildMockCallCompleted reports the fixed mock usage under the mock provider id.
func BuildMockCallCompleted(
	providerID string, reply MockReply, traceID string, elapsed time.Duration,
) MockCallCompletedPayload {
	return MockCallCompletedPayload{
		DurationMS: compatibleDurationMS(elapsed), PromptTokens: reply.Usage.PromptTokens,
		CompletionTokens: reply.Usage.CompletionTokens, TotalTokens: reply.Usage.TotalTokens,
		Model: providerID, TraceID: traceID,
	}
}

// BuildMockUsage reports the mock usage with an unknown cost, under the reply model.
func BuildMockUsage(providerID string, reply MockReply) CompatibleUsagePayload {
	return CompatibleUsagePayload{
		Provider: providerID, Model: reply.Model, InputTokens: reply.Usage.PromptTokens,
		OutputTokens: reply.Usage.CompletionTokens, TotalTokens: reply.Usage.TotalTokens,
		CostStatus: compatibleUnknownCost,
	}
}
