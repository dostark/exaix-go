package l0

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const actorSeparator = ":"

func parseEnum[T ~string](kind, raw string, allowed ...T) (T, error) {
	candidate := T(raw)
	if slices.Contains(allowed, candidate) {
		return candidate, nil
	}
	return "", fmt.Errorf("invalid %s %q", kind, raw)
}

// Actor identifies who performed an action: an actor type, optionally followed by a colon and a name.
type Actor string

// ParseActor validates an actor type with an optional colon-separated name.
func ParseActor(raw string) (Actor, error) {
	kind, _, _ := strings.Cut(raw, actorSeparator)
	if _, err := leaf.ParseActorType(kind); err != nil {
		return "", fmt.Errorf("invalid actor %q", raw)
	}
	return Actor(raw), nil
}

// ChatFormat selects the wire format of a chat model.
type ChatFormat string

// ChatFormat values are the closed set of chat wire formats.
const (
	ChatFormatAnthropic ChatFormat = "anthropic"
	ChatFormatOpenAI    ChatFormat = "openai"
	ChatFormatNative    ChatFormat = "native"
)

// ParseChatFormat validates a ChatFormat string.
func ParseChatFormat(raw string) (ChatFormat, error) {
	return parseEnum("chat format", raw, ChatFormatAnthropic, ChatFormatOpenAI, ChatFormatNative)
}

// CostSource records how the cost of a generation was determined.
type CostSource string

// CostSource values are the closed set of cost origins.
const (
	CostSourceProviderReported CostSource = "provider_reported"
	CostSourceRegistryComputed CostSource = "registry_computed"
	CostSourceEstimated        CostSource = "estimated"
)

// ParseCostSource validates a CostSource string.
func ParseCostSource(raw string) (CostSource, error) {
	return parseEnum("cost source", raw, CostSourceProviderReported, CostSourceRegistryComputed, CostSourceEstimated)
}

// PricingProvenance records where a model price came from.
type PricingProvenance string

// PricingProvenance values are the closed set of price origins.
const (
	PricingProvenanceEndpoint     PricingProvenance = "endpoint"
	PricingProvenanceStatic       PricingProvenance = "static"
	PricingProvenanceRemoteStatic PricingProvenance = "remote_static"
	PricingProvenanceUnknown      PricingProvenance = "unknown"
)

// ParsePricingProvenance validates a PricingProvenance string.
func ParsePricingProvenance(raw string) (PricingProvenance, error) {
	return parseEnum("pricing provenance", raw,
		PricingProvenanceEndpoint, PricingProvenanceStatic, PricingProvenanceRemoteStatic, PricingProvenanceUnknown,
	)
}

// MemoryNotificationType names the kind of a system notification.
type MemoryNotificationType string

// MemoryNotificationType values are the closed set of notification kinds.
const (
	NotificationMemoryUpdatePending       MemoryNotificationType = "memory_update_pending"
	NotificationMemoryUpdatePendingDigest MemoryNotificationType = "memory_update_pending_digest"
	NotificationMemoryApproved            MemoryNotificationType = "memory_approved"
	NotificationMemoryRejected            MemoryNotificationType = "memory_rejected"
	NotificationAmendmentPending          MemoryNotificationType = "amendment_pending"
	NotificationAmendmentApproved         MemoryNotificationType = "amendment_approved"
	NotificationAmendmentRejected         MemoryNotificationType = "amendment_rejected"
	NotificationAmendmentExpired          MemoryNotificationType = "amendment_expired"
	NotificationInfo                      MemoryNotificationType = "info"
	NotificationSuccess                   MemoryNotificationType = "success"
	NotificationWarning                   MemoryNotificationType = "warning"
	NotificationError                     MemoryNotificationType = "error"
)

// ParseMemoryNotificationType validates a MemoryNotificationType string.
func ParseMemoryNotificationType(raw string) (MemoryNotificationType, error) {
	return parseEnum("notification type", raw,
		NotificationMemoryUpdatePending, NotificationMemoryUpdatePendingDigest, NotificationMemoryApproved,
		NotificationMemoryRejected, NotificationAmendmentPending, NotificationAmendmentApproved,
		NotificationAmendmentRejected, NotificationAmendmentExpired, NotificationInfo, NotificationSuccess,
		NotificationWarning, NotificationError,
	)
}
