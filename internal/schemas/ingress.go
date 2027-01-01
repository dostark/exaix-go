package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyPhoneBridge    = "phone_bridge"
	keyOperatorChatID = "operator_chat_id"
	keyPhonePrincipal = "principal_id"
	keyPhoneTenant    = "tenant_id"
	keyLocalAPI       = "localapi"
	keyLocalAPIListen = "listen"
	keyCertPath       = "cert_path"
	keyKeyPath        = "key_path"
	keyRequestsPerMin = "requests_per_minute"
)

const (
	defaultLocalAPIListen            = "127.0.0.1:8443"
	defaultLocalAPIRequestsPerMinute = 60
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

// LocalAPIConfig holds the [localapi] section: the opt-in inbound-only Team
// TLS surface. The surface stays disabled by default and binds no port in
// Solo. CertPath and KeyPath name the operator TLS pair that startup loads;
// RequestsPerMinute bounds the protected route rate buckets.
type LocalAPIConfig struct {
	Enabled           bool
	Listen            string
	CertPath          string
	KeyPath           string
	RequestsPerMinute int
}

func defaultLocalAPIConfig() LocalAPIConfig {
	return LocalAPIConfig{
		Enabled:           false,
		Listen:            defaultLocalAPIListen,
		RequestsPerMinute: defaultLocalAPIRequestsPerMinute,
	}
}

func decodeLocalAPIConfig(
	val Value, fallback LocalAPIConfig, base Path, issues []Issue,
) (LocalAPIConfig, []Issue) {
	keys := []string{keyEnabled, keyLocalAPIListen, keyCertPath, keyKeyPath, keyRequestsPerMin}
	kept, kIssues := decodeObjectKeys(val, keys, UnknownKeysStrict, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.Listen, issues = optionalStringDefault(
		kept, keyLocalAPIListen, out.Listen, base, issues)
	out.CertPath, issues = optionalStringDefault(
		kept, keyCertPath, out.CertPath, base, issues)
	out.KeyPath, issues = optionalStringDefault(
		kept, keyKeyPath, out.KeyPath, base, issues)
	out.RequestsPerMinute, issues = optionalIntDefault(
		kept, keyRequestsPerMin, out.RequestsPerMinute, minInt(1), base, issues)
	return out, issues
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
