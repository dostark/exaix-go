package leaf

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// DigestHexLength is the required length of a lowercase hex SHA-256 digest.
const DigestHexLength = 64

func parseEnum[T ~string](kind, raw string, allowed ...T) (T, error) {
	candidate := T(raw)
	if slices.Contains(allowed, candidate) {
		return candidate, nil
	}
	return "", fmt.Errorf("invalid %s %q", kind, raw)
}

func parseRefID[T ~string](kind, raw string) (T, error) {
	if raw == "" || !utf8.ValidString(raw) || strings.TrimSpace(raw) != raw {
		return "", fmt.Errorf("invalid %s %q", kind, raw)
	}
	for _, r := range raw {
		if r < ' ' || r == '\x7f' {
			return "", fmt.Errorf("invalid %s %q", kind, raw)
		}
	}
	return T(raw), nil
}

// Digest holds a validated 64-character lowercase hex SHA-256 digest.
type Digest string

// ParseDigest validates a 64-character lowercase hex digest string.
func ParseDigest(raw string) (Digest, error) {
	if len(raw) != DigestHexLength {
		return "", fmt.Errorf("invalid digest length %d", len(raw))
	}
	for i := range len(raw) {
		c := raw[i]
		isDigit := c >= '0' && c <= '9'
		isHex := c >= 'a' && c <= 'f'
		if !isDigit && !isHex {
			return "", fmt.Errorf("invalid digest character at index %d", i)
		}
	}
	return Digest(raw), nil
}

// String returns the digest as a plain string.
func (d Digest) String() string { return string(d) }

// RunID identifies one Factory delivery run.
type RunID string

// ParseRunID validates a non-empty run identifier.
func ParseRunID(raw string) (RunID, error) { return parseRefID[RunID]("run ID", raw) }

// String returns the run identifier as a string.
func (id RunID) String() string { return string(id) }

// RequestID identifies one incoming work request.
type RequestID string

// ParseRequestID validates a non-empty request identifier.
func ParseRequestID(raw string) (RequestID, error) { return parseRefID[RequestID]("request ID", raw) }

// String returns the request identifier as a string.
func (id RequestID) String() string { return string(id) }

// SpecificationID identifies one immutable Factory Specification.
type SpecificationID string

// ParseSpecificationID validates a non-empty specification identifier.
func ParseSpecificationID(raw string) (SpecificationID, error) {
	return parseRefID[SpecificationID]("specification ID", raw)
}

// String returns the specification identifier as a string.
func (id SpecificationID) String() string { return string(id) }

// PhaseID identifies one phase of a Factory Specification.
type PhaseID string

// ParsePhaseID validates a non-empty phase identifier.
func ParsePhaseID(raw string) (PhaseID, error) { return parseRefID[PhaseID]("phase ID", raw) }

// String returns the phase identifier as a string.
func (id PhaseID) String() string { return string(id) }

// CriterionID identifies one acceptance criterion.
type CriterionID string

// ParseCriterionID validates a non-empty criterion identifier.
func ParseCriterionID(raw string) (CriterionID, error) {
	return parseRefID[CriterionID]("criterion ID", raw)
}

// String returns the criterion identifier as a string.
func (id CriterionID) String() string { return string(id) }

// DecisionID identifies one gate decision record.
type DecisionID string

// ParseDecisionID validates a non-empty decision identifier.
func ParseDecisionID(raw string) (DecisionID, error) {
	return parseRefID[DecisionID]("decision ID", raw)
}

// String returns the decision identifier as a string.
func (id DecisionID) String() string { return string(id) }

// EffectID identifies one recorded side effect.
type EffectID string

// ParseEffectID validates a non-empty effect identifier.
func ParseEffectID(raw string) (EffectID, error) { return parseRefID[EffectID]("effect ID", raw) }

// String returns the effect identifier as a string.
func (id EffectID) String() string { return string(id) }

// OperationID identifies one logical operation across retries.
type OperationID string

// ParseOperationID validates a non-empty operation identifier.
func ParseOperationID(raw string) (OperationID, error) {
	return parseRefID[OperationID]("operation ID", raw)
}

// String returns the operation identifier as a string.
func (id OperationID) String() string { return string(id) }

// EvidenceID identifies one recorded verification evidence entry.
type EvidenceID string

// ParseEvidenceID validates a non-empty evidence identifier.
func ParseEvidenceID(raw string) (EvidenceID, error) {
	return parseRefID[EvidenceID]("evidence ID", raw)
}

// String returns the evidence identifier as a string.
func (id EvidenceID) String() string { return string(id) }

// EscalationID identifies one durable escalation record.
type EscalationID string

// maxEscalationIDLength is the largest escalation identifier that a run slot accepts.
const maxEscalationIDLength = 128

// ParseEscalationID validates a lowercase escalation identifier that fits a run slot.
func ParseEscalationID(raw string) (EscalationID, error) {
	if _, err := parseRefID[EscalationID]("escalation ID", raw); err != nil {
		return "", err
	}
	if len(raw) > maxEscalationIDLength {
		return "", fmt.Errorf("invalid escalation ID %q", raw)
	}
	for index, r := range raw {
		isLower := r >= 'a' && r <= 'z'
		isDigit := r >= '0' && r <= '9'
		if index == 0 && !isLower && !isDigit {
			return "", fmt.Errorf("invalid escalation ID %q", raw)
		}
		if !isLower && !isDigit && r != '-' {
			return "", fmt.Errorf("invalid escalation ID %q", raw)
		}
	}
	return EscalationID(raw), nil
}

// String returns the escalation identifier as a string.
func (id EscalationID) String() string { return string(id) }

// PolicyID identifies one repository or security policy.
type PolicyID string

// ParsePolicyID validates a non-empty policy identifier.
func ParsePolicyID(raw string) (PolicyID, error) { return parseRefID[PolicyID]("policy ID", raw) }

// String returns the policy identifier as a string.
func (id PolicyID) String() string { return string(id) }

// GrantID identifies one approval grant record.
type GrantID string

// ParseGrantID validates a non-empty grant identifier.
func ParseGrantID(raw string) (GrantID, error) { return parseRefID[GrantID]("grant ID", raw) }

// String returns the grant identifier as a string.
func (id GrantID) String() string { return string(id) }

// ApprovalReceiptID identifies one approval receipt.
type ApprovalReceiptID string

// ParseApprovalReceiptID validates a non-empty approval receipt identifier.
func ParseApprovalReceiptID(raw string) (ApprovalReceiptID, error) {
	return parseRefID[ApprovalReceiptID]("approval receipt ID", raw)
}

// String returns the approval receipt identifier as a string.
func (id ApprovalReceiptID) String() string { return string(id) }

// RequirementID identifies one approval requirement.
type RequirementID string

// ParseRequirementID validates a non-empty requirement identifier.
func ParseRequirementID(raw string) (RequirementID, error) {
	return parseRefID[RequirementID]("requirement ID", raw)
}

// String returns the requirement identifier as a string.
func (id RequirementID) String() string { return string(id) }

// AuthorityBindingID identifies one immutable authority binding.
type AuthorityBindingID string

// ParseAuthorityBindingID validates a non-empty authority binding identifier.
func ParseAuthorityBindingID(raw string) (AuthorityBindingID, error) {
	return parseRefID[AuthorityBindingID]("authority binding ID", raw)
}

// String returns the authority binding identifier as a string.
func (id AuthorityBindingID) String() string { return string(id) }

// TenantID identifies one tenant boundary.
type TenantID string

// ParseTenantID validates a non-empty tenant identifier.
func ParseTenantID(raw string) (TenantID, error) { return parseRefID[TenantID]("tenant ID", raw) }

// String returns the tenant identifier as a string.
func (id TenantID) String() string { return string(id) }

// ResourceID identifies one governed resource such as a portal or repository.
type ResourceID string

// ParseResourceID validates a non-empty resource identifier.
func ParseResourceID(raw string) (ResourceID, error) {
	return parseRefID[ResourceID]("resource ID", raw)
}

// String returns the resource identifier as a string.
func (id ResourceID) String() string { return string(id) }

// SubjectID identifies one authenticated actor or principal.
type SubjectID string

// ParseSubjectID validates a non-empty subject identifier.
func ParseSubjectID(raw string) (SubjectID, error) { return parseRefID[SubjectID]("subject ID", raw) }

// String returns the subject identifier as a string.
func (id SubjectID) String() string { return string(id) }
