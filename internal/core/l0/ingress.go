package l0

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"unicode"

	"github.com/dostark/exaix-go/internal/leaf"
)

// ingressDomain separates ingress keys from every other digest of the system.
const ingressDomain = "exaix.ingress.v1\x00"

// ingressIdentityMax bounds one verified adapter identity field.
const ingressIdentityMax = 512

// IngressIdentity holds the authenticated facts that scope one ingress event.
// The adapter supplies the tenant, the source and its own registered instance identity.
type IngressIdentity struct {
	TenantID  leaf.TenantID
	Source    leaf.IngressSourceKind
	AdapterID string
	EventID   string
}

// DeriveIngressKey returns the lowercase hex SHA-256 key of one verified ingress event.
// It hashes a domain tag and then the tenant, source, adapter and event identity.
// Each field has a 4 byte big endian length in front of it, so a field shift changes the key.
func DeriveIngressKey(identity IngressIdentity) (string, error) {
	if _, err := leaf.ParseTenantID(string(identity.TenantID)); err != nil {
		return "", invalidInput("%v", err)
	}
	if _, err := leaf.ParseIngressSourceKind(string(identity.Source)); err != nil {
		return "", invalidInput("%v", err)
	}
	for _, field := range []string{identity.AdapterID, identity.EventID} {
		if !canonicalIngressIdentity(field) {
			return "", invalidInput("invalid ingress identity")
		}
	}
	fields := []string{
		string(identity.TenantID), string(identity.Source), identity.AdapterID, identity.EventID,
	}
	hash := sha256.New()
	hash.Write([]byte(ingressDomain))
	for _, field := range fields {
		var length [4]byte
		binary.BigEndian.PutUint32(length[:], uint32(len(field))) //nolint:gosec // The fields are bounded.
		hash.Write(length[:])
		hash.Write([]byte(field))
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func canonicalIngressIdentity(raw string) bool {
	if raw == "" || len(raw) > ingressIdentityMax || strings.TrimSpace(raw) != raw {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
