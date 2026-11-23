package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyDecisionRef  = "decision_ref"
	keyEffectRef    = "effect_ref"
	keyCause        = "cause"
	keyEventVersion = "version"
)

// SecurityOutcome is what a security decision or effect came to.
type SecurityOutcome string

// SecurityOutcome values are the closed set of security outcomes.
const (
	SecurityOutcomeDenied           SecurityOutcome = "denied"
	SecurityOutcomeApprovalRequired SecurityOutcome = "approval_required"
	SecurityOutcomeApproved         SecurityOutcome = "approved"
	SecurityOutcomeUnknown          SecurityOutcome = "outcome_unknown"
)

// ParseSecurityOutcome validates a SecurityOutcome string.
func ParseSecurityOutcome(raw string) (SecurityOutcome, error) {
	return parseLocalEnum("security outcome", raw,
		SecurityOutcomeDenied, SecurityOutcomeApprovalRequired, SecurityOutcomeApproved, SecurityOutcomeUnknown,
	)
}

// SecurityEvent is version 1 of the security event data. A later version adds fields only through a
// new event version. EffectRef is absent for a denial that happens before any effect exists.
type SecurityEvent struct {
	Version        int
	DecisionRef    leaf.DecisionID
	EffectRef      Field[leaf.EffectID]
	PolicyRevision string
	Outcome        SecurityOutcome
	Cause          string
}

// DecodeSecurityEvent decodes a security event under limits.
func DecodeSecurityEvent(raw []byte, limits Limits) (SecurityEvent, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return SecurityEvent{}, err
	}
	return decodeSecurityEventValue(val, nil)
}

func decodeSecurityEventValue(val Value, base Path) (SecurityEvent, error) {
	known := []string{keyEventVersion, keyDecisionRef, keyEffectRef, keyPolicyRevision, keyOutcomeRecord, keyCause}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return SecurityEvent{}, &ValidationError{Issues: issues}
	}
	var out SecurityEvent
	out.Version, issues = requireSchemaVersion(kept, keyEventVersion, base, issues)
	out.DecisionRef, issues = requireEnum(kept, keyDecisionRef, leaf.ParseDecisionID, base, issues)
	out.EffectRef, issues = optionalEnumField(kept, keyEffectRef, leaf.ParseEffectID, base, issues)
	out.PolicyRevision, issues = requireBounded(kept, keyPolicyRevision, 1, 0, base, issues)
	out.Outcome, issues = requireEnum(kept, keyOutcomeRecord, ParseSecurityOutcome, base, issues)
	out.Cause, issues = requireBounded(kept, keyCause, 1, 0, base, issues)
	if len(issues) > 0 {
		return SecurityEvent{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
