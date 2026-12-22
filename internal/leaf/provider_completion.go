package leaf

import "unicode/utf8"

const (
	// MaxCompletionPromptBytes bounds the raw prompt of a completion task.
	MaxCompletionPromptBytes = 1024
	// MaxPlanningPromptBytes bounds the raw prompt of a planning task.
	MaxPlanningPromptBytes = 262144
	// MaxPlanningReplyBytes bounds one planning reply.
	MaxPlanningReplyBytes = 1 << 20
	// ProviderFinishStop identifies a final text completion.
	ProviderFinishStop = "stop"
)

// ValidCompletionPrompt reports whether a nonempty prompt fits the completion task.
func ValidCompletionPrompt(prompt string) bool {
	return prompt != "" && len(prompt) <= MaxCompletionPromptBytes && utf8.ValidString(prompt)
}

// ValidPlanningPrompt reports whether a nonempty planning prompt fits its bound.
func ValidPlanningPrompt(prompt string) bool {
	return prompt != "" && len(prompt) <= MaxPlanningPromptBytes && utf8.ValidString(prompt)
}

// ValidPlanningReply reports whether a nonempty planning reply fits its bound.
func ValidPlanningReply(reply string) bool {
	return reply != "" && len(reply) <= MaxPlanningReplyBytes && utf8.ValidString(reply)
}

// ProviderReason is a stable refusal or failure code shared by the pure provider and attempt layers.
type ProviderReason string

// RouteRestriction names a route that must not fall back to another destination.
type RouteRestriction string

// RouteRestriction values mark content-bound calls that never fall back.
const (
	// RouteRestrictionNone allows the normal fallback policy.
	RouteRestrictionNone RouteRestriction = ""
	// RouteRestrictionPlanningToolRound pins a planning tool round to its route.
	RouteRestrictionPlanningToolRound RouteRestriction = "planning_tool_round"
	// RouteRestrictionPortalContent pins a call that carries portal content to its route.
	RouteRestrictionPortalContent RouteRestriction = "portal_content"
)

// Valid reports whether r is a declared route restriction.
func (r RouteRestriction) Valid() bool {
	switch r {
	case RouteRestrictionNone, RouteRestrictionPlanningToolRound, RouteRestrictionPortalContent:
		return true
	default:
		return false
	}
}

// Provider refusal and failure reasons form the completion protocol's error vocabulary.
const (
	ProviderDestinationUnregistered   ProviderReason = "destination_unregistered"
	ProviderNetPermissionDenied       ProviderReason = "net_permission_denied"
	ProviderPurposeNotAllowed         ProviderReason = "purpose_not_allowed"
	ProviderClassificationDenied      ProviderReason = "classification_exceeds_destination"
	ProviderPayloadTooLarge           ProviderReason = "payload_too_large"
	ProviderProfileUnsupported        ProviderReason = "profile_unsupported"
	ProviderProfileMismatch           ProviderReason = "profile_mismatch"
	ProviderCredentialMissing         ProviderReason = "credential_missing"     //nolint:gosec // Fixed refusal code.
	ProviderCredentialUnavailable     ProviderReason = "credential_unavailable" //nolint:gosec // Fixed refusal code.
	ProviderAddressNotAllowed         ProviderReason = "address_not_allowed"
	ProviderRedirectRefused           ProviderReason = "redirect_refused"
	ProviderResponseTooLarge          ProviderReason = "response_too_large"
	ProviderResponseInvalid           ProviderReason = "response_invalid"
	ProviderErrorReason               ProviderReason = "provider_error"
	ProviderAuditUnavailable          ProviderReason = "audit_unavailable"
	ProviderScopeDenied               ProviderReason = "scope_denied"
	ProviderBusy                      ProviderReason = "busy"
	ProviderCancelled                 ProviderReason = "cancelled"
	ProviderOutcomeUnknown            ProviderReason = "outcome_unknown"
	ProviderCallsPerMinuteExceeded    ProviderReason = "calls_per_minute_exceeded"
	ProviderTokensPerHourExceeded     ProviderReason = "tokens_per_hour_exceeded" //nolint:gosec // Fixed refusal code.
	ProviderPricingUnavailable        ProviderReason = CostBudgetReasonPricingUnavailable
	ProviderBudgetExceeded            ProviderReason = CostBudgetReasonExceeded
	ProviderDestinationBudgetExceeded ProviderReason = "destination_budget_exceeded"
	// ProviderPortalBindingStale reports a portal binding that is no longer live during a tool round.
	ProviderPortalBindingStale ProviderReason = "portal_binding_stale"
	// ProviderContextBudgetExceeded reports a native tool round over its prompt budget.
	ProviderContextBudgetExceeded ProviderReason = "context_budget_exceeded"
	// ProviderContentRestrictedToRoute reports a restricted call that never falls back.
	ProviderContentRestrictedToRoute ProviderReason = "content_restricted_to_route"
	// ProviderFallbackPolicyDowngrade reports a hop that would lower the classification ceiling.
	ProviderFallbackPolicyDowngrade ProviderReason = "fallback_policy_downgrade"
	// ProviderFallbackDestinationUnregistered reports a hop whose destination is not registered.
	ProviderFallbackDestinationUnregistered ProviderReason = "fallback_destination_unregistered"
	// ProviderFallbackCredentialMissing reports a hop without an available credential.
	ProviderFallbackCredentialMissing ProviderReason = "fallback_credential_missing" //nolint:gosec // Fixed code.
	// ProviderFallbackBudget reports a hop refused by budget admission.
	ProviderFallbackBudget ProviderReason = "fallback_budget"
	// ProviderFallbackCircuitOpen reports a hop whose circuit is open or cooling down.
	ProviderFallbackCircuitOpen ProviderReason = "fallback_circuit_open"
	// ProviderFallbackPrivacyUnenforceable reports a hop whose privacy pins cannot be enforced.
	ProviderFallbackPrivacyUnenforceable ProviderReason = "fallback_privacy_unenforceable"
	// ProviderFallbackUnsupported reports a hop whose provider target is not ported.
	ProviderFallbackUnsupported ProviderReason = "fallback_unsupported"
	// ProviderCircuitOpen reports a route refused while its circuit is open.
	ProviderCircuitOpen ProviderReason = "circuit_open"
	// ProviderRouteCooldown reports a route refused during its cooldown.
	ProviderRouteCooldown ProviderReason = "route_cooldown"
	// ProviderAuthFailed reports a provider authentication failure.
	ProviderAuthFailed ProviderReason = "provider_auth_failed"
	// ProviderBillingFailed reports a provider billing or credit failure.
	ProviderBillingFailed ProviderReason = "provider_billing_failed"
	// ProviderModerationBlocked reports a provider moderation or guardrail refusal.
	ProviderModerationBlocked ProviderReason = "moderation_blocked"
	// ProviderUnsupportedCallOption reports a call option that the provider capability does not support.
	ProviderUnsupportedCallOption ProviderReason = "unsupported_call_option"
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
		ProviderPricingUnavailable, ProviderBudgetExceeded, ProviderDestinationBudgetExceeded,
		ProviderPortalBindingStale, ProviderContextBudgetExceeded,
		ProviderContentRestrictedToRoute, ProviderFallbackPolicyDowngrade,
		ProviderFallbackDestinationUnregistered, ProviderFallbackCredentialMissing,
		ProviderFallbackBudget, ProviderFallbackCircuitOpen, ProviderFallbackPrivacyUnenforceable,
		ProviderFallbackUnsupported, ProviderCircuitOpen, ProviderRouteCooldown,
		ProviderAuthFailed, ProviderBillingFailed, ProviderModerationBlocked,
		ProviderUnsupportedCallOption:
		return true
	default:
		return false
	}
}
