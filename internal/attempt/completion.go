package attempt

import (
	jsonv2 "encoding/json/v2"
	"errors"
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
	// MaxCompletionFrameBytes bounds the staged artifact and completion-only IPC frames.
	MaxCompletionFrameBytes = 16 << 10
	// CompletionFilename is the fixed file name of a staged completion.
	CompletionFilename = "completion.json"
	// PlanReplyFilename is the fixed file name of a staged planning reply.
	PlanReplyFilename = "plan_reply.json"
	// MaxPlanningContentBytes bounds the planning reply content.
	MaxPlanningContentBytes = leaf.MaxPlanningReplyBytes
	// MaxPlanningFrameBytes bounds the staged plan reply and the plan-only IPC frame.
	MaxPlanningFrameBytes = MaxPlanningContentBytes + 16<<10
	// CompletionPromptPath names the admitted prompt relative to the assets mount.
	CompletionPromptPath = "task/prompt.txt"
)

// ErrInvalidCompletion indicates that a staged or encoded completion fails its format or bounds.
var ErrInvalidCompletion = errors.New("completion_invalid")

// ProviderCompletion is the final text result used for staging and both IPC replies.
type ProviderCompletion struct {
	Model        string `json:"model"`
	Content      string `json:"content"`
	FinishReason string `json:"finish_reason"`
}

// ProviderReason is the shared provider protocol refusal or failure code.
type ProviderReason = leaf.ProviderReason

// ProviderError holds a validated, printable provider reason.
type ProviderError struct {
	reason ProviderReason
}

// NewProviderError builds a typed error only for a declared provider reason.
func NewProviderError(reason ProviderReason) (*ProviderError, bool) {
	if !reason.Valid() {
		return nil, false
	}
	return &ProviderError{reason: reason}, true
}

// Reason returns the closed provider refusal or failure code.
func (err ProviderError) Reason() ProviderReason {
	if err.reason == "" {
		return leaf.ProviderErrorReason
	}
	return err.reason
}

// Error returns the reason code as plain text.
func (err ProviderError) Error() string { return string(err.Reason()) }

// EncodeCompletion encodes valid completion fields in canonical order, followed by one newline.
func EncodeCompletion(result ProviderCompletion) ([]byte, error) {
	if !validCompletion(result) {
		return nil, ErrInvalidCompletion
	}
	data, err := jsonv2.Marshal(result)
	if err != nil || len(data) >= MaxCompletionFrameBytes {
		return nil, ErrInvalidCompletion
	}
	return append(data, '\n'), nil
}

// DecodeCompletion verifies one bounded object with all three completion fields.
func DecodeCompletion(data []byte) (ProviderCompletion, error) {
	var result ProviderCompletion
	if len(data) > MaxCompletionFrameBytes ||
		jsonv2.Unmarshal(data, &result, jsonv2.RejectUnknownMembers(true)) != nil || !validCompletion(result) {
		return ProviderCompletion{}, ErrInvalidCompletion
	}
	return result, nil
}

func validCompletion(result ProviderCompletion) bool {
	return validCompletionText(result.Model, MaxCompletionModelBytes) &&
		validCompletionText(result.Content, MaxCompletionContentBytes) &&
		result.FinishReason == leaf.ProviderFinishStop
}

func validCompletionText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.TrimSpace(value) != ""
}

// EncodePlanReply encodes valid planning reply fields, followed by one newline.
func EncodePlanReply(result ProviderCompletion) ([]byte, error) {
	if !validPlanReply(result) {
		return nil, ErrInvalidCompletion
	}
	data, err := jsonv2.Marshal(result)
	if err != nil || len(data) >= MaxPlanningFrameBytes {
		return nil, ErrInvalidCompletion
	}
	return append(data, '\n'), nil
}

// DecodePlanReply verifies one bounded planning reply.
func DecodePlanReply(data []byte) (ProviderCompletion, error) {
	var result ProviderCompletion
	if len(data) > MaxPlanningFrameBytes ||
		jsonv2.Unmarshal(data, &result, jsonv2.RejectUnknownMembers(true)) != nil || !validPlanReply(result) {
		return ProviderCompletion{}, ErrInvalidCompletion
	}
	return result, nil
}

func validPlanReply(result ProviderCompletion) bool {
	return validCompletionText(result.Model, MaxCompletionModelBytes) &&
		validCompletionText(result.Content, MaxPlanningContentBytes) &&
		result.FinishReason == leaf.ProviderFinishStop
}

// PlanStagingPolicy accepts one plan reply file within the plan frame bound.
func PlanStagingPolicy() StagingPolicy {
	return StagingPolicy{
		MaxFiles: 1, MaxTotalBytes: MaxPlanningFrameBytes, MaxFileBytes: MaxPlanningFrameBytes,
		MaxDepth: 1, AllowedExts: []string{".json"},
	}
}
