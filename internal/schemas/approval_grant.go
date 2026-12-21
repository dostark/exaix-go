package schemas

import (
	"fmt"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyGrantID              = "grant_id"
	keyApprovalReceiptID    = "approval_receipt_id"
	keyRequirementID        = "requirement_id"
	keyApproverSubjectID    = "approver_subject_id"
	keyExpiresAt            = "expires_at"
	keyAuthorityBindingID   = "authority_binding_id"
	keyAuthorityBindingHash = "authority_binding_digest"
	keyValidationDigest     = "validation_digest"
	keyPortalGeneration     = "portal_generation"

	// Bounds.
	approvalBaseRevisionMaxBytes = 128
)

type approvalGrantVersion int

const (
	approvalGrantVersion1 approvalGrantVersion = 1
	approvalGrantVersion2 approvalGrantVersion = 2
)

// ApprovalGrant is the persisted form of one scoped approval. It is write-once content. State
// transitions of a grant are recorded as journal events.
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
	PlanDigest        leaf.Digest
	ValidationDigest  leaf.Digest
	RepositoryID      leaf.ResourceID
	PortalGeneration  uint64
	BaseRevision      string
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

// EncodeApprovalGrant emits the canonical version 2 grant bytes.
func EncodeApprovalGrant(grant ApprovalGrant) ([]byte, error) {
	if err := validateApprovalGrantUTF8(grant); err != nil {
		return nil, err
	}
	fields := []encodeField{
		fieldValue(keySchemaVersion, int(approvalGrantVersion2)),
		fieldValue(keyGrantID, string(grant.GrantID)),
		fieldValue(keyOperationID, string(grant.OperationID)),
		fieldValue(keyApprovalReceiptID, string(grant.ApprovalReceiptID)),
		fieldValue(keyRequirementID, string(grant.RequirementID)),
		fieldValue(keyApproverSubjectID, string(grant.ApproverSubjectID)),
		fieldValue(keyTenantID, string(grant.TenantID)),
		fieldValue(keyResourceID, string(grant.ResourceID)),
		fieldValue(keyPolicyRevision, grant.PolicyRevision),
		fieldValue(keyContentDigest, string(grant.ContentDigest)),
		fieldValue(keyExpiresAt, grant.ExpiresAt),
		fieldValue(keyPlanDigest, string(grant.PlanDigest)),
		fieldValue(keyValidationDigest, string(grant.ValidationDigest)),
		fieldValue(keyRepositoryID, string(grant.RepositoryID)),
		fieldValue(keyPortalGeneration, grant.PortalGeneration),
		fieldValue(keyBaseRevision, grant.BaseRevision),
	}
	return encodeValidated(fields, func(raw []byte) error {
		_, err := DecodeApprovalGrant(raw, DefaultLimits())
		return err
	})
}

func invalidSchemaValue(field string) error {
	return &ValidationError{Issues: []Issue{{Code: IssueInvalidValue, Message: "invalid " + field}}}
}

func validateApprovalGrantUTF8(grant ApprovalGrant) error {
	values := []string{
		string(grant.GrantID), string(grant.OperationID), string(grant.ApprovalReceiptID),
		string(grant.RequirementID), string(grant.ApproverSubjectID), string(grant.TenantID),
		string(grant.ResourceID), grant.PolicyRevision, string(grant.ContentDigest),
		grant.ExpiresAt, string(grant.PlanDigest), string(grant.ValidationDigest),
		string(grant.RepositoryID), grant.BaseRevision,
	}
	for _, value := range values {
		if !utf8.ValidString(value) {
			return invalidSchemaValue("approval grant text")
		}
	}
	return nil
}

// DecodeApprovalGrant decodes a persisted approval grant under limits.
func DecodeApprovalGrant(raw []byte, limits Limits) (ApprovalGrant, error) {
	if !utf8.Valid(raw) {
		return ApprovalGrant{}, invalidSchemaValue("approval grant text")
	}
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return ApprovalGrant{}, err
	}
	grant, err := decodeApprovalGrantValue(val, nil)
	if err != nil {
		return ApprovalGrant{}, err
	}
	if err := validateApprovalGrantUTF8(grant); err != nil {
		return ApprovalGrant{}, err
	}
	return grant, nil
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
		keyTenantID, keyResourceID, keyPolicyRevision, keyContentDigest, keyExpiresAt,
	}
}

func approvalGrantV2Keys() []string {
	return append(
		approvalGrantKeys(), keyPlanDigest, keyValidationDigest, keyRepositoryID, keyPortalGeneration, keyBaseRevision,
	)
}

func decodeApprovalGrantValue(val Value, base Path) (ApprovalGrant, error) {
	if val.Kind != KindMap {
		return ApprovalGrant{}, &ValidationError{Issues: []Issue{{
			Path: base, Code: IssueInvalidType, Message: msgExpectedObject,
		}}}
	}
	versionPath := base.Append(KeySeg(keySchemaVersion))
	versionVal, ok := val.Fields[keySchemaVersion]
	if !ok {
		return ApprovalGrant{}, &ValidationError{Issues: []Issue{{
			Path: versionPath, Code: IssueInvalidType, Message: msgExpectedInteger,
		}}}
	}
	version, err := parseSafeInt(versionVal, versionPath)
	if err != nil {
		return ApprovalGrant{}, err
	}
	grantVersion := approvalGrantVersion(version)
	if grantVersion != approvalGrantVersion1 && grantVersion != approvalGrantVersion2 {
		return ApprovalGrant{}, &ValidationError{Issues: []Issue{{
			Path: versionPath, Code: IssueInvalidValue, Message: "expected 1 or 2",
		}}}
	}
	keys := approvalGrantKeys()
	if grantVersion == approvalGrantVersion2 {
		keys = approvalGrantV2Keys()
	}
	kept, issues := decodeObjectKeys(val, keys, UnknownKeysStrict, base)
	var out ApprovalGrant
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
	if grantVersion == approvalGrantVersion2 {
		out.PlanDigest, issues = requireDigest(kept, keyPlanDigest, base, issues)
		out.ValidationDigest, issues = requireDigest(kept, keyValidationDigest, base, issues)
		out.RepositoryID, issues = requireEnum(kept, keyRepositoryID, leaf.ParseResourceID, base, issues)
		out.PortalGeneration, issues = requirePositivePortalGeneration(kept, keyPortalGeneration, base, issues)
		out.BaseRevision, issues = requireApprovalBaseRevision(kept, keyBaseRevision, base, issues)
	}
	if len(issues) > 0 {
		return ApprovalGrant{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requirePositivePortalGeneration(
	fields map[string]Value, key string, base Path, issues []Issue,
) (uint64, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || (v.Kind != KindInt && v.Kind != KindFloat) {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedInteger})
	}
	n, err := parseSafeInt(v, p)
	if err != nil {
		return 0, append(issues, extractIssues(err)...)
	}
	if n <= 0 {
		return 0, append(issues, Issue{Path: p, Code: IssueTooSmall, Message: msgMustBePositive})
	}
	return uint64(n), issues
}

func requireApprovalBaseRevision(
	fields map[string]Value, key string, base Path, issues []Issue,
) (string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindString {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if v.Text == "" {
		return "", append(issues, Issue{Path: p, Code: IssueTooSmall, Message: msgMustNotBeEmpty})
	}
	if len(v.Text) > approvalBaseRevisionMaxBytes {
		return "", append(issues, Issue{
			Path: p, Code: IssueTooBig, Message: fmt.Sprintf("exceeds %d bytes", approvalBaseRevisionMaxBytes),
		})
	}
	return v.Text, issues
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
