package l0

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

type openRouterErrorEnvelopeWire struct {
	Error *struct {
		Code     json.RawMessage            `json:"code"`
		Message  json.RawMessage            `json:"message"`
		Metadata map[string]json.RawMessage `json:"metadata"`
	} `json:"error"`
}

type openRouterErrorDetail struct {
	message            string
	errorType          string
	providerName       string
	providerCode       string
	routingStep        string
	limitSource        string
	hasGuardrailMarker bool
	hasRoutingMarker   bool
}

// DecodeOpenRouterError maps one OpenRouter error response to the typed failure taxonomy.
func DecodeOpenRouterError(status int, retryAfter time.Duration, raw []byte) OpenRouterFailure {
	detail := parseOpenRouterErrorDetail(raw)
	message := describeOpenRouterError(status, detail)
	wait := normalizeOpenRouterRetryAfter(retryAfter)
	class, reason, retryable := classifyOpenRouterError(status, detail)
	if status == openRouterHTTPTooManyRequests {
		if wait <= 0 {
			wait = CircuitDefaultPlain429Cooldown
		}
	} else {
		wait = 0
	}
	return OpenRouterFailure{
		Class: class, Reason: reason, Retryable: retryable, RetryAfter: wait, Message: message,
		routingRefusal: status == openRouterHTTPNotFound && openRouterIsRoutingRefusal(detail),
	}
}

func normalizeOpenRouterRetryAfter(retryAfter time.Duration) time.Duration {
	maxWait := time.Duration(OpenRouterRetryAfterMaxMs) * time.Millisecond
	if retryAfter <= 0 {
		return 0
	}
	if retryAfter > maxWait {
		return maxWait
	}
	return retryAfter
}

func classifyOpenRouterError(
	status int, detail *openRouterErrorDetail,
) (OpenRouterFailureClass, leaf.ProviderReason, bool) {
	switch status {
	case openRouterHTTPBadRequest:
		return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false
	case openRouterHTTPUnauthorized:
		return OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, false
	case openRouterHTTPPaymentRequired:
		return OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, false
	case openRouterHTTPForbidden:
		return classifyOpenRouterForbidden(detail)
	case openRouterHTTPNotFound:
		return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false
	case openRouterHTTPRequestTimeout:
		// The sent request can be billed, so a retry can charge one call twice.
		return OpenRouterFailureCountedFailure, leaf.ProviderErrorReason, false
	case openRouterHTTPPayloadTooLarge:
		return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false
	case openRouterHTTPTooManyRequests:
		return OpenRouterFailureCooldown, leaf.ProviderErrorReason, true
	case openRouterHTTPServiceUnavailable:
		if detail != nil && openRouterIsRoutingRefusal(detail) {
			return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, true
		}
		return OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, false
	default:
		if status >= openRouterHTTPMinServerError && status <= openRouterHTTPMaxServerError {
			return OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, false
		}
		return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false
	}
}

func classifyOpenRouterForbidden(
	detail *openRouterErrorDetail,
) (OpenRouterFailureClass, leaf.ProviderReason, bool) {
	if detail != nil && detail.hasGuardrailMarker {
		return OpenRouterFailureNotCounted, leaf.ProviderModerationBlocked, false
	}
	if detail != nil && detail.limitSource != "" {
		return OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, false
	}
	return OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, false
}

func openRouterIsRoutingRefusal(detail *openRouterErrorDetail) bool {
	if detail == nil {
		return false
	}
	if detail.hasRoutingMarker {
		return true
	}
	return strings.Contains(strings.ToLower(detail.message), "no endpoints found")
}

func parseOpenRouterErrorDetail(raw []byte) *openRouterErrorDetail {
	var wire openRouterErrorEnvelopeWire
	if json.Unmarshal(raw, &wire) != nil || wire.Error == nil {
		return nil
	}
	message, _ := parseOpenRouterOptionalString(wire.Error.Message)
	detail := &openRouterErrorDetail{message: cleanOpenRouterErrorField(derefString(message))}
	meta := wire.Error.Metadata
	if meta == nil {
		return detail
	}
	detail.errorType = cleanOpenRouterErrorField(stringFieldRaw(meta["error_type"]))
	detail.providerName = cleanOpenRouterErrorField(stringFieldRaw(meta["provider_name"]))
	detail.providerCode = cleanOpenRouterErrorField(scalarFieldRaw(meta["provider_code"]))
	detail.routingStep = cleanOpenRouterErrorField(stringFieldRaw(meta["failed_routing_step"]))
	detail.limitSource = cleanOpenRouterErrorField(stringFieldRaw(meta["limit_source"]))
	detail.hasGuardrailMarker = anyOpenRouterMarkerPresent(meta, "reasons", "flagged_input", "patterns")
	detail.hasRoutingMarker = anyOpenRouterMarkerPresent(meta, "failed_routing_step", "routing_funnel")
	return detail
}

func stringFieldRaw(raw json.RawMessage) string {
	value, ok := parseOpenRouterOptionalString(raw)
	if !ok || value == nil {
		return ""
	}
	return *value
}

func scalarFieldRaw(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 || !openRouterRawPresent(raw) {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}

func anyOpenRouterMarkerPresent(meta map[string]json.RawMessage, keys ...string) bool {
	for _, key := range keys {
		raw, ok := meta[key]
		if ok && openRouterRawPresent(raw) {
			return true
		}
	}
	return false
}

func cleanOpenRouterErrorField(raw string) string {
	if raw == "" {
		return ""
	}
	return CleanOpenRouterUpstreamText(raw, OpenRouterErrorFieldMaxChars)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func describeOpenRouterError(status int, detail *openRouterErrorDetail) string {
	head := openRouterErrorHead(status, detail)
	if detail == nil {
		return head
	}
	origin := openRouterErrorOrigin(detail)
	if origin != "" {
		return head + " (" + origin + ")"
	}
	return head
}

func openRouterErrorHead(status int, detail *openRouterErrorDetail) string {
	head := "HTTP " + strconv.Itoa(status)
	if detail == nil {
		return head
	}
	if detail.errorType != "" {
		head += " " + detail.errorType
		if detail.message != "" {
			head += ": " + detail.message
		}
		return head
	}
	if detail.message != "" {
		head += " " + detail.message
	}
	return head
}

func openRouterErrorOrigin(detail *openRouterErrorDetail) string {
	var parts []string
	if detail.providerName != "" {
		parts = append(parts, "provider="+detail.providerName)
	}
	if detail.providerCode != "" {
		parts = append(parts, "provider_code="+detail.providerCode)
	}
	if detail.routingStep != "" {
		parts = append(parts, "routing_step="+detail.routingStep)
	}
	return strings.Join(parts, ", ")
}
