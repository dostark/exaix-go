package credential

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// MaxSecretBytes bounds the visible ASCII length of a provider credential.
	MaxSecretBytes = 4096

	// EnvCompatTestAPIKey is the loopback fixture provider credential variable name.
	EnvCompatTestAPIKey = "EXA_COMPAT_TEST_API_KEY" //nolint:gosec // Fixed credential identifier.
	// EnvDeepSeekAPIKey is the DeepSeek provider credential variable and keychain name.
	EnvDeepSeekAPIKey = "DEEPSEEK_API_KEY" //nolint:gosec // Fixed credential identifier.
	// EnvOpenAIAPIKey is the OpenAI provider credential variable and keychain name.
	EnvOpenAIAPIKey = "OPENAI_API_KEY" //nolint:gosec // Fixed credential identifier.
	// EnvOpenRouterAPIKey is the default OpenRouter provider credential variable and keychain name.
	EnvOpenRouterAPIKey = "OPENROUTER_API_KEY" //nolint:gosec // Fixed credential identifier.

	redactedText     = "[REDACTED]"
	redactedJSONText = `"[REDACTED]"`
	redactedGoText   = "credential.Secret([REDACTED])"
	minSecretByte    = 0x21
	maxSecretByte    = 0x7e
)

var (
	// ErrNotFound reports that a credential is absent or empty in the queried source.
	ErrNotFound = errors.New("credential_not_found")
	// ErrUnavailable reports an invalid credential value or an unavailable backing store.
	ErrUnavailable = errors.New("credential_unavailable")
)

// SourceKind names the backing store that classified a credential lookup.
type SourceKind string

// Closed credential source identifiers.
const (
	SourceNone        SourceKind = "none"
	SourceEnvironment SourceKind = "environment"
	SourceKeychain    SourceKind = "keychain"
)

// LookupResult pairs a resolved secret with the source that classified the lookup.
type LookupResult struct {
	Secret Secret
	Source SourceKind
}

// Source resolves a named provider credential under a bounded context.
type Source interface {
	Lookup(ctx context.Context, name string) (LookupResult, error)
}

// Fixed Secret Service attributes and values for the journal signing seed.
const (
	JournalSigningAttributeApplication = "application"
	JournalSigningAttributePurpose     = "purpose"
	JournalSigningAttributeWorkspace   = "workspace"
	JournalSigningApplication          = "exaix"
	JournalSigningPurpose              = "journal-signing"
	JournalSigningSeedBytes            = ed25519.SeedSize
)

// AttributeQuery selects the exact journal signing item attributes.
type AttributeQuery struct {
	Application string
	Purpose     string
	Workspace   string
}

// AttributeSource reads a secret by its exact Secret Service attributes.
type AttributeSource interface {
	LookupAttributes(ctx context.Context, query AttributeQuery) (LookupResult, error)
}

// KeychainSource combines named provider key lookup with attribute-based signing seed lookup.
type KeychainSource interface {
	Source
	AttributeSource
}

func validAttributeQuery(query AttributeQuery) bool {
	if query.Application != JournalSigningApplication || query.Purpose != JournalSigningPurpose {
		return false
	}
	_, err := leaf.ParseDigest(query.Workspace)
	return err == nil
}

// Secret holds validated credential bytes behind redacted formatters and scoped access.
type Secret struct {
	value []byte
}

// NewSecret validates raw as 1..4096 visible ASCII bytes with no whitespace.
func NewSecret(raw string) (Secret, error) {
	return NewSecretBytes([]byte(raw))
}

// NewSecretBytes validates raw as 1..4096 visible ASCII bytes with no whitespace and copies it.
func NewSecretBytes(raw []byte) (Secret, error) {
	if len(raw) == 0 || len(raw) > MaxSecretBytes || !validSecretBytes(raw) {
		return Secret{}, ErrUnavailable
	}
	return Secret{value: bytes.Clone(raw)}, nil
}

// IsZero reports whether s holds no secret bytes.
func (s Secret) IsZero() bool {
	return len(s.value) == 0
}

// WithBytes passes a temporary copy of the secret to fn and clears that copy on return.
func (s Secret) WithBytes(fn func(secret []byte) error) error {
	if len(s.value) == 0 || fn == nil {
		return ErrUnavailable
	}
	buf := bytes.Clone(s.value)
	defer clear(buf)
	return fn(buf)
}

// String redacts the secret in standard formatting.
func (Secret) String() string { return redactedText }

// GoString redacts the secret in Go-syntax formatting.
func (Secret) GoString() string { return redactedGoText }

// LogValue redacts the secret in structured slog records.
func (Secret) LogValue() slog.Value { return slog.StringValue(redactedText) }

// MarshalText redacts the secret in text marshaling.
func (Secret) MarshalText() ([]byte, error) { return []byte(redactedText), nil }

// MarshalJSON redacts the secret in JSON marshaling.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(redactedJSONText), nil }

// ValidCredentialName reports whether name is one of the fixed provider credential names.
func ValidCredentialName(name string) bool {
	switch name {
	case EnvCompatTestAPIKey, EnvDeepSeekAPIKey, EnvOpenAIAPIKey, EnvOpenRouterAPIKey:
		return true
	default:
		return false
	}
}

func validSecretBytes(raw []byte) bool {
	for _, b := range raw {
		if b < minSecretByte || b > maxSecretByte {
			return false
		}
	}
	return true
}
