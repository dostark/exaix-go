package l1

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	validatorRole = "validator"

	// EvidenceRejectedRole reports a caller that is not the validator.
	EvidenceRejectedRole = "not_validator"
	// EvidenceRejectedScope reports a run, attempt, generation or subject mismatch.
	EvidenceRejectedScope = "scope_mismatch"
	// EvidenceRejectedContent reports candidate bytes that do not match the binding.
	EvidenceRejectedContent = "content_mismatch"
	// EvidenceRejectedRoots reports overlapping implementer and validator roots.
	EvidenceRejectedRoots = "root_overlap"
	// EvidenceRejectedRecord reports evidence that binds another run, tree, base or verifier.
	EvidenceRejectedRecord = "evidence_mismatch"
)

// TrustedCandidateBinding is the host-verified identity of one candidate.
type TrustedCandidateBinding struct {
	Tenant          leaf.TenantID
	RunID           leaf.RunID
	Attempt         string
	Generation      uint64
	TargetBase      string
	CandidateTree   string
	VerifierSubject leaf.SubjectID
	ContentDigest   string
}

// ValidatorAccess is the host-supplied view of one candidate. The roots stay in the host.
type ValidatorAccess struct {
	Role            string
	Tenant          leaf.TenantID
	RunID           leaf.RunID
	Attempt         string
	Generation      uint64
	VerifierSubject leaf.SubjectID
	Content         []byte
	ContentDigest   string
	ImplementerRoot string
	ValidatorRoot   string
}

// CandidateView is the immutable candidate bytes that one validator checked.
type CandidateView struct {
	binding TrustedCandidateBinding
	content []byte
}

// Binding returns the trusted candidate identity.
func (v CandidateView) Binding() TrustedCandidateBinding { return v.binding }

// Bytes returns a copy of the verified candidate bytes.
func (v CandidateView) Bytes() []byte { return slices.Clone(v.content) }

// EvidenceBindingError reports a refused validator operation with a bounded category.
type EvidenceBindingError struct {
	Category string
}

// Error returns the category and no candidate content or host path.
func (e *EvidenceBindingError) Error() string { return "validator evidence rejected: " + e.Category }

// OpenValidatorView checks the validator access against the trusted binding and returns verified bytes.
func OpenValidatorView(binding TrustedCandidateBinding, access ValidatorAccess) (CandidateView, error) {
	if access.Role != validatorRole {
		return CandidateView{}, &EvidenceBindingError{Category: EvidenceRejectedRole}
	}
	if access.Tenant != binding.Tenant || access.RunID != binding.RunID ||
		access.Attempt != binding.Attempt || access.Generation != binding.Generation ||
		access.VerifierSubject != binding.VerifierSubject || access.VerifierSubject == "" {
		return CandidateView{}, &EvidenceBindingError{Category: EvidenceRejectedScope}
	}
	if !rootsDisjoint(access.ImplementerRoot, access.ValidatorRoot) {
		return CandidateView{}, &EvidenceBindingError{Category: EvidenceRejectedRoots}
	}
	if binding.ContentDigest != "" {
		if access.ContentDigest != binding.ContentDigest || contentDigest(access.Content) != binding.ContentDigest {
			return CandidateView{}, &EvidenceBindingError{Category: EvidenceRejectedContent}
		}
	}
	return CandidateView{binding: binding, content: slices.Clone(access.Content)}, nil
}

// EvidenceSubmission is the validator result for one candidate view.
type EvidenceSubmission struct {
	View            CandidateView
	RunID           leaf.RunID
	Attempt         string
	Generation      uint64
	VerifierSubject leaf.SubjectID
	Evidence        []schemas.Evidence
	Criteria        []schemas.AcceptanceCriterion
}

// AcceptValidatorEvidence binds every record to the trusted candidate and evaluates the criteria.
func AcceptValidatorEvidence(submission EvidenceSubmission) (l0.EvidenceVerdict, error) {
	binding := submission.View.binding
	if submission.RunID != binding.RunID || submission.Attempt != binding.Attempt ||
		submission.Generation != binding.Generation || submission.VerifierSubject != binding.VerifierSubject {
		return l0.EvidenceVerdict{}, &EvidenceBindingError{Category: EvidenceRejectedScope}
	}
	for _, record := range submission.Evidence {
		if record.RunID != binding.RunID || record.VerifierSubjectID != binding.VerifierSubject ||
			record.ParentRevision != binding.TargetBase || record.TreeHash != binding.CandidateTree {
			return l0.EvidenceVerdict{}, &EvidenceBindingError{Category: EvidenceRejectedRecord}
		}
	}
	return l0.VerifyIntegrationEvidence(
		submission.Criteria, submission.Evidence, binding.TargetBase, binding.CandidateTree,
	)
}

func rootsDisjoint(left, right string) bool {
	if left == "" || right == "" || filepath.IsAbs(left) != filepath.IsAbs(right) {
		return false
	}
	leftInRight, errLeft := pathWithin(right, left)
	rightInLeft, errRight := pathWithin(left, right)
	if errLeft != nil || errRight != nil {
		return false
	}
	return !leftInRight && !rightInLeft
}

func pathWithin(parent, child string) (bool, error) {
	relative, err := filepath.Rel(parent, child)
	if err != nil {
		return false, err
	}
	within := relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)))
	return within, nil
}
