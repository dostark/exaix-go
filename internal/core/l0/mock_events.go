package l0

import (
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventMockFixtureDrift is the Go-only action of a call-site replay whose prompt hash changed.
	EventMockFixtureDrift = "mock.fixture.drift"

	mockErrorType = "MockLLMError"
)

// MockFixtureDriftPayload names the drifted call site and both prompt hashes. It holds no prompt text.
type MockFixtureDriftPayload struct {
	AttemptID    string `json:"attempt_id"`
	CallSite     string `json:"call_site"`
	ExpectedHash string `json:"expected_hash"`
	ActualHash   string `json:"actual_hash"`
}

// MockCallFailedPayload reports a mock failure by its stable code. It never holds the refusal message.
type MockCallFailedPayload struct {
	DurationMS         int64               `json:"duration_ms"`
	Error              string              `json:"error"`
	ErrorType          string              `json:"error_type"`
	ProviderReasonCode leaf.ProviderReason `json:"providerReasonCode"`
	Model              string              `json:"model"`
	TraceID            string              `json:"trace_id"`
}

// MockUsagePayload is the kept usage row of a mock call. A recorded cost replaces the unknown cost status.
type MockUsagePayload struct {
	Provider     string   `json:"provider"`
	Model        string   `json:"model"`
	InputTokens  int64    `json:"input_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	TotalTokens  int64    `json:"total_tokens"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
	CostStatus   string   `json:"cost_status,omitempty"`
}

// MockCallCompletedPayload is the kept completion row of a mock call. Its cost is the recorded cost, or zero.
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

// BuildMockCallStarted reports the prompt length in Unicode runes under the mock provider id.
func BuildMockCallStarted(providerID, prompt, traceID string) CompatibleCallStartedPayload {
	return CompatibleCallStartedPayload{
		PromptLength: utf8.RuneCountInString(prompt), Model: providerID, TraceID: traceID,
	}
}

// BuildMockCallCompleted reports the fixed mock usage and the recorded cost under the mock provider id.
func BuildMockCallCompleted(
	providerID string, reply MockReply, traceID string, elapsed time.Duration,
) MockCallCompletedPayload {
	return MockCallCompletedPayload{
		DurationMS: compatibleDurationMS(elapsed), PromptTokens: reply.Usage.PromptTokens,
		CompletionTokens: reply.Usage.CompletionTokens, TotalTokens: reply.Usage.TotalTokens,
		CostUSD: reply.CostUSD.Value, Model: providerID, TraceID: traceID,
	}
}

// BuildMockUsage reports the mock usage under the reply model, with the recorded cost or an unknown cost.
func BuildMockUsage(providerID string, reply MockReply) MockUsagePayload {
	usage := MockUsagePayload{
		Provider: providerID, Model: reply.Model, InputTokens: reply.Usage.PromptTokens,
		OutputTokens: reply.Usage.CompletionTokens, TotalTokens: reply.Usage.TotalTokens,
	}
	if reply.CostUSD.IsSet() {
		usage.CostUSD = &reply.CostUSD.Value
	} else {
		usage.CostStatus = compatibleUnknownCost
	}
	return usage
}

// BuildMockCallFailed reports a mock failure code and the provider reason that the worker receives.
func BuildMockCallFailed(
	providerID, code string, reason leaf.ProviderReason, traceID string, elapsed time.Duration,
) MockCallFailedPayload {
	return MockCallFailedPayload{
		DurationMS: compatibleDurationMS(elapsed), Error: code, ErrorType: mockErrorType,
		ProviderReasonCode: reason, Model: providerID, TraceID: traceID,
	}
}

// BuildMockFixtureDrift reports a drifted call-site replay of one attempt.
func BuildMockFixtureDrift(attemptID string, drift MockDrift) MockFixtureDriftPayload {
	return MockFixtureDriftPayload{
		AttemptID: attemptID, CallSite: DescribeCallSite(drift.CallSite),
		ExpectedHash: drift.ExpectedHash, ActualHash: drift.ActualHash,
	}
}
