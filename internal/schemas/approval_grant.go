package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyGrantID              = "grant_id"
	keyApprovalReceiptID    = "approval_receipt_id"
	keyRequirementID        = "requirement_id"
	keyApproverSubjectID    = "approver_subject_id"
	keyContentDigest        = "content_digest"
	keyExpiresAt            = "expires_at"
	keyAuthorityBindingID   = "authority_binding_id"
	keyAuthorityBindingHash = "authority_binding_digest"
)

// ApprovalGrant is the persisted form of one scoped approval. A grant is pending until a person
// approves it, and it is single-use once approved.
type ApprovalGrant struct {
	GrantID           leaf.GrantID
	OperationID       leaf.OperationID
	ApprovalReceiptID leaf.ApprovalReceiptID
	RequirementID     leaf.RequirementID
	ApproverSubjectID leaf.SubjectID
	TenantID          leaf.TenantID
	ResourceID        leaf.ResourceID
	PolicyRevision    string
	ContentDigest     leaf.Digest
	ExpiresAt         string
	State             leaf.ApprovalGrantState
}

// AuthorityBindingRecord is the persisted identity and digest of an authority binding. The digest
// is the envelope digest of the binding.
type AuthorityBindingRecord struct {
	AuthorityBindingID     leaf.AuthorityBindingID
	AuthorityBindingDigest leaf.Digest
}

// MatchesEnvelope reports whether the recorded digest is the envelope digest of raw.
func (r AuthorityBindingRecord) MatchesEnvelope(raw []byte) (bool, error) {
	digest, err := EnvelopeDigest(raw, AuthorityBindingsDigestSpec())
	if err != nil {
		return false, err
	}
	return digest == r.AuthorityBindingDigest, nil
}

// DecodeApprovalGrant decodes a persisted approval grant under limits.
func DecodeApprovalGrant(raw []byte, limits Limits) (ApprovalGrant, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return ApprovalGrant{}, err
	}
	return decodeApprovalGrantValue(val, nil)
}

// DecodeAuthorityBindingRecord decodes a persisted authority binding record under limits.
func DecodeAuthorityBindingRecord(raw []byte, limits Limits) (AuthorityBindingRecord, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return AuthorityBindingRecord{}, err
	}
	return decodeAuthorityBindingRecordValue(val, nil)
}

func approvalGrantKeys() []string {
	return []string{
		keySchemaVersion, keyGrantID, keyOperationID, keyApprovalReceiptID, keyRequirementID, keyApproverSubjectID,
		keyTenantID, keyResourceID, keyPolicyRevision, keyContentDigest, keyExpiresAt, keyState,
	}
}

func decodeApprovalGrantValue(val Value, base Path) (ApprovalGrant, error) {
	kept, issues := decodeObjectKeys(val, approvalGrantKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ApprovalGrant{}, &ValidationError{Issues: issues}
	}
	var out ApprovalGrant
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.GrantID, issues = requireEnum(kept, keyGrantID, leaf.ParseGrantID, base, issues)
	out.OperationID, issues = requireEnum(kept, keyOperationID, leaf.ParseOperationID, base, issues)
	out.ApprovalReceiptID, issues = requireEnum(kept, keyApprovalReceiptID, parseUUIDReceiptID, base, issues)
	out.RequirementID, issues = requireEnum(kept, keyRequirementID, parseUUIDRequirementID, base, issues)
	out.ApproverSubjectID, issues = requireEnum(kept, keyApproverSubjectID, leaf.ParseSubjectID, base, issues)
	out.TenantID, issues = requireEnum(kept, keyTenantID, leaf.ParseTenantID, base, issues)
	out.ResourceID, issues = requireEnum(kept, keyResourceID, leaf.ParseResourceID, base, issues)
	out.PolicyRevision, issues = requireBounded(kept, keyPolicyRevision, 1, 0, base, issues)
	out.ContentDigest, issues = requireDigest(kept, keyContentDigest, base, issues)
	out.ExpiresAt, issues = requireDateTime(kept, keyExpiresAt, base, issues)
	out.State, issues = requireEnum(kept, keyState, leaf.ParseApprovalGrantState, base, issues)
	if len(issues) > 0 {
		return ApprovalGrant{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeAuthorityBindingRecordValue(val Value, base Path) (AuthorityBindingRecord, error) {
	known := []string{keyAuthorityBindingID, keyAuthorityBindingHash}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return AuthorityBindingRecord{}, &ValidationError{Issues: issues}
	}
	var out AuthorityBindingRecord
	out.AuthorityBindingID, issues = requireEnum(
		kept, keyAuthorityBindingID, leaf.ParseAuthorityBindingID, base, issues,
	)
	out.AuthorityBindingDigest, issues = requireDigest(kept, keyAuthorityBindingHash, base, issues)
	if len(issues) > 0 {
		return AuthorityBindingRecord{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// parseUUIDReceiptID accepts an approval receipt ID only in UUID form.
func parseUUIDReceiptID(raw string) (leaf.ApprovalReceiptID, error) {
	if !isValidUUID(raw) {
		return "", errNotUUID
	}
	return leaf.ParseApprovalReceiptID(raw)
}

// parseUUIDRequirementID accepts a requirement ID only in UUID form.
func parseUUIDRequirementID(raw string) (leaf.RequirementID, error) {
	if !isValidUUID(raw) {
		return "", errNotUUID
	}
	return leaf.ParseRequirementID(raw)
}
