package leaf

import "unicode/utf8"

const (
	// MaxCompletionPromptBytes bounds the raw prompt of a completion task.
	MaxCompletionPromptBytes = 1024
	// ProviderFinishStop identifies a final text completion.
	ProviderFinishStop = "stop"
)

// ValidCompletionPrompt reports whether a nonempty prompt fits the completion task.
func ValidCompletionPrompt(prompt string) bool {
	return prompt != "" && len(prompt) <= MaxCompletionPromptBytes && utf8.ValidString(prompt)
}

// ProviderReason is a stable refusal or failure code shared by the pure provider and attempt layers.
type ProviderReason string

// Provider refusal and failure reasons form the completion protocol's error vocabulary.
const (
	ProviderDestinationUnregistered ProviderReason = "destination_unregistered"
	ProviderNetPermissionDenied     ProviderReason = "net_permission_denied"
	ProviderPurposeNotAllowed       ProviderReason = "purpose_not_allowed"
	ProviderClassificationDenied    ProviderReason = "classification_exceeds_destination"
	ProviderPayloadTooLarge         ProviderReason = "payload_too_large"
	ProviderProfileUnsupported      ProviderReason = "profile_unsupported"
	ProviderProfileMismatch         ProviderReason = "profile_mismatch"
	ProviderCredentialMissing       ProviderReason = "credential_missing"     //nolint:gosec // Fixed refusal code.
	ProviderCredentialUnavailable   ProviderReason = "credential_unavailable" //nolint:gosec // Fixed refusal code.
	ProviderAddressNotAllowed       ProviderReason = "address_not_allowed"
	ProviderRedirectRefused         ProviderReason = "redirect_refused"
	ProviderResponseTooLarge        ProviderReason = "response_too_large"
	ProviderResponseInvalid         ProviderReason = "response_invalid"
	ProviderErrorReason             ProviderReason = "provider_error"
	ProviderAuditUnavailable        ProviderReason = "audit_unavailable"
	ProviderScopeDenied             ProviderReason = "scope_denied"
	ProviderBusy                    ProviderReason = "busy"
	ProviderCancelled               ProviderReason = "cancelled"
	ProviderOutcomeUnknown          ProviderReason = "outcome_unknown"
	ProviderCallsPerMinuteExceeded  ProviderReason = "calls_per_minute_exceeded"
	ProviderTokensPerHourExceeded   ProviderReason = "tokens_per_hour_exceeded" //nolint:gosec // Fixed refusal code.
	ProviderPricingUnavailable      ProviderReason = CostBudgetReasonPricingUnavailable
	ProviderBudgetExceeded          ProviderReason = CostBudgetReasonExceeded
)

// Valid reports whether reason is a declared provider refusal or failure.
func (reason ProviderReason) Valid() bool {
	switch reason {
	case ProviderDestinationUnregistered, ProviderNetPermissionDenied, ProviderPurposeNotAllowed,
		ProviderClassificationDenied, ProviderPayloadTooLarge, ProviderProfileUnsupported, ProviderProfileMismatch,
		ProviderCredentialMissing, ProviderCredentialUnavailable, ProviderAddressNotAllowed, ProviderRedirectRefused,
		ProviderResponseTooLarge, ProviderResponseInvalid, ProviderErrorReason, ProviderAuditUnavailable,
		ProviderScopeDenied, ProviderBusy, ProviderCancelled, ProviderOutcomeUnknown,
		ProviderCallsPerMinuteExceeded, ProviderTokensPerHourExceeded,
		ProviderPricingUnavailable, ProviderBudgetExceeded:
		return true
	default:
		return false
	}
}
