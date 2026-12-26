package attempt

import (
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// MaxCompletionPromptBytes bounds the raw prompt of a completion task.
	MaxCompletionPromptBytes = leaf.MaxCompletionPromptBytes
	// MaxCompletionModelBytes bounds the UTF-8 bytes in the result model.
	MaxCompletionModelBytes = 128
	// MaxCompletionContentBytes bounds the UTF-8 bytes in the result content.
	MaxCompletionContentBytes = 2048
	// MaxCompletionFrameBytes bounds a completion control response line.
	MaxCompletionFrameBytes = 16 << 10
	// MaxPlanningContentBytes bounds the planning reply content.
	MaxPlanningContentBytes = leaf.MaxPlanningReplyBytes
)

// ProviderCompletion is the final text result returned from a provider call.
type ProviderCompletion struct {
	Model        string `json:"model"`
	Content      string `json:"content"`
	FinishReason string `json:"finish_reason"`
}

// Valid reports whether the completion has bounded, non-empty UTF-8 fields and a stop finish reason.
func (c ProviderCompletion) Valid() bool {
	return validCompletionText(c.Model, MaxCompletionModelBytes) &&
		validCompletionText(c.Content, MaxCompletionContentBytes) &&
		c.FinishReason == leaf.ProviderFinishStop
}

// ValidPlan reports whether a planning reply has bounded, non-empty UTF-8 fields and a stop finish reason.
func (c ProviderCompletion) ValidPlan() bool {
	return validCompletionText(c.Model, MaxCompletionModelBytes) &&
		validCompletionText(c.Content, MaxPlanningContentBytes) &&
		c.FinishReason == leaf.ProviderFinishStop
}

func validCompletionText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.TrimSpace(value) != ""
}

// ProviderError holds a validated, printable provider reason.
type ProviderError struct {
	reason leaf.ProviderReason
}

// NewProviderError builds a typed error only for a declared provider reason.
func NewProviderError(reason leaf.ProviderReason) (*ProviderError, bool) {
	if !reason.Valid() {
		return nil, false
	}
	return &ProviderError{reason: reason}, true
}

// Reason returns the closed provider refusal or failure code.
func (err ProviderError) Reason() leaf.ProviderReason {
	if err.reason == "" {
		return leaf.ProviderErrorReason
	}
	return err.reason
}

// Error returns the reason code as plain text.
func (err ProviderError) Error() string { return string(err.Reason()) }
