package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyPhoneBridge    = "phone_bridge"
	keyOperatorChatID = "operator_chat_id"
	keyPhonePrincipal = "principal_id"
	keyPhoneTenant    = "tenant_id"
)

// IngressEnvelope is the normalized external message that enters the ingress gateway.
// SenderClaim is claim-only provenance and never supplies identity. RouteID is the
// transport-verified routing key the gateway passes to its principal resolver. Trust
// must be leaf.ContentTrustUntrusted; the gateway refuses every other claimed value.
type IngressEnvelope struct {
	AdapterID       string
	ExternalEventID string
	Text            string
	SenderClaim     string
	SenderIsBot     bool
	SenderIsSelf    bool
	ThreadID        string
	RouteID         string
	Trust           leaf.ContentTrust
}

// PhoneBridgeConfig holds the [phone_bridge] section: the Solo operator binding.
// OperatorChatID is the verified chat-route key, and PrincipalID with TenantID are
// the verified identity that the binding resolves to. A disabled or incomplete
// binding resolves no principal. The enabled flag and the operator binding are
// frozen at daemon startup; a config change takes effect only on a daemon
// restart (owner decision 2027-01-01).
type PhoneBridgeConfig struct {
	Enabled        bool
	OperatorChatID string
	PrincipalID    string
	TenantID       string
}

func defaultPhoneBridgeConfig() PhoneBridgeConfig {
	return PhoneBridgeConfig{Enabled: false}
}

func decodePhoneBridgeConfig(
	val Value, fallback PhoneBridgeConfig, base Path, issues []Issue,
) (PhoneBridgeConfig, []Issue) {
	keys := []string{keyEnabled, keyOperatorChatID, keyPhonePrincipal, keyPhoneTenant}
	kept, kIssues := decodeObjectKeys(val, keys, UnknownKeysStrict, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.OperatorChatID, issues = optionalStringDefault(
		kept, keyOperatorChatID, out.OperatorChatID, base, issues)
	out.PrincipalID, issues = optionalStringDefault(
		kept, keyPhonePrincipal, out.PrincipalID, base, issues)
	out.TenantID, issues = optionalStringDefault(
		kept, keyPhoneTenant, out.TenantID, base, issues)
	return out, issues
}
