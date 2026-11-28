package schemas

import (
	"slices"
	"strings"
	"unicode"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyParentPlanDigest = "parent_plan_digest"
	keyChildRequestID   = "child_request_id"
	keyChildSpecDigest  = "child_spec_digest"
	keyWorkingBranchRef = "working_branch_ref"
	keyAllowedPaths     = "allowed_paths"

	// The path limit bounds one allowed path.
	maxAllowedPathBytes = 1024
)

// ChildDecisionBinding is the broker-minted scope of one plan-step child run (F11).
// A parsed value is untrusted content. The broker verifies issuance and the trusted caller
// supplies the admitted facts that the dispatch rule compares with this binding.
type ChildDecisionBinding struct {
	ParentRunID      leaf.RunID
	ParentPlanDigest leaf.Digest
	ChildRequestID   leaf.RequestID
	ChildSpecDigest  leaf.Digest
	WorkingBranchRef string
	AllowedPaths     []string
	PolicyRevision   leaf.Digest
}

func registerChildDecisionDecoders(registry map[string]Decoder) {
	registry["factory.ChildDecisionBinding"] = structuredDecoder(decodeChildDecisionBindingValue)
}

// DecodeChildDecisionBinding decodes one broker-minted child decision under limits.
func DecodeChildDecisionBinding(raw []byte, limits Limits) (ChildDecisionBinding, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return ChildDecisionBinding{}, err
	}
	return decodeChildDecisionBindingValue(val, nil)
}

func childDecisionBindingKeys() []string {
	return []string{
		keySchemaVersion, keyParentRunID, keyParentPlanDigest, keyChildRequestID, keyChildSpecDigest,
		keyWorkingBranchRef, keyAllowedPaths, keyPolicyRevision,
	}
}

func decodeChildDecisionBindingValue(val Value, base Path) (ChildDecisionBinding, error) {
	kept, issues := decodeObjectKeys(val, childDecisionBindingKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ChildDecisionBinding{}, &ValidationError{Issues: issues}
	}
	var out ChildDecisionBinding
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.ParentRunID, issues = requireEnum(kept, keyParentRunID, leaf.ParseRunID, base, issues)
	out.ParentPlanDigest, issues = requireDigest(kept, keyParentPlanDigest, base, issues)
	out.ChildRequestID, issues = requireEnum(kept, keyChildRequestID, leaf.ParseRequestID, base, issues)
	out.ChildSpecDigest, issues = requireDigest(kept, keyChildSpecDigest, base, issues)
	out.WorkingBranchRef, issues = requireBounded(kept, keyWorkingBranchRef, 1, 0, base, issues)
	out.AllowedPaths, issues = decodeAllowedPaths(kept, base, issues)
	out.PolicyRevision, issues = requireDigest(kept, keyPolicyRevision, base, issues)
	if len(issues) > 0 {
		return ChildDecisionBinding{}, &ValidationError{Issues: issues}
	}
	validated := out
	if err := validated.Validate(); err != nil {
		return ChildDecisionBinding{}, err
	}
	return out, nil
}

func decodeAllowedPaths(kept map[string]Value, base Path, issues []Issue) ([]string, []Issue) {
	path := base.Append(KeySeg(keyAllowedPaths))
	paths, next := decodeRequiredList(kept, keyAllowedPaths, base, decodeAllowedPath, issues)
	if len(next) > len(issues) {
		return nil, next
	}
	if !slices.IsSorted(paths) {
		return nil, append(next, Issue{Path: path, Code: IssueInvalidValue, Message: "paths are not sorted"})
	}
	if len(slices.Compact(slices.Clone(paths))) != len(paths) {
		return nil, append(next, Issue{Path: path, Code: IssueInvalidValue, Message: "repeated allowed path"})
	}
	return paths, next
}

func decodeAllowedPath(item Value, path Path) (string, error) {
	text, issues := boundedString(item, path, 1, maxAllowedPathBytes, nil)
	if len(issues) > 0 {
		return "", &ValidationError{Issues: issues}
	}
	if !canonicalAllowedPath(text) {
		return "", &ValidationError{Issues: []Issue{{
			Path: path, Code: IssueInvalidString, Message: "invalid portable relative path",
		}}}
	}
	return text, nil
}

// Validate rejects a typed binding with an invalid branch, digest or allowed path list.
func (b ChildDecisionBinding) Validate() error {
	if !slices.IsSorted(b.AllowedPaths) || len(slices.Compact(slices.Clone(b.AllowedPaths))) != len(b.AllowedPaths) {
		return &ValidationError{Issues: []Issue{{
			Path: Path{KeySeg(keyAllowedPaths)}, Code: IssueInvalidValue, Message: "paths are not sorted and unique",
		}}}
	}
	for index, allowed := range b.AllowedPaths {
		if !canonicalAllowedPath(allowed) {
			return &ValidationError{Issues: []Issue{{
				Path: Path{KeySeg(keyAllowedPaths)}.Append(IndexSeg(index)),
				Code: IssueInvalidString, Message: "invalid portable relative path",
			}}}
		}
	}
	runID := string(b.ParentRunID)
	if _, err := leaf.ParseRunID(runID); err != nil || strings.Contains(runID, "/") ||
		b.WorkingBranchRef != "factory/"+runID {
		return &ValidationError{Issues: []Issue{{
			Path: Path{KeySeg(keyWorkingBranchRef)}, Code: IssueInvalidValue,
			Message: "branch is not factory/<parent-run-id>",
		}}}
	}
	for _, digest := range []leaf.Digest{b.ParentPlanDigest, b.ChildSpecDigest, b.PolicyRevision} {
		if _, err := leaf.ParseDigest(string(digest)); err != nil {
			return &ValidationError{Issues: []Issue{{
				Path: nil, Code: IssueInvalidString, Message: "invalid binding digest",
			}}}
		}
	}
	if _, err := leaf.ParseRequestID(string(b.ChildRequestID)); err != nil {
		return &ValidationError{Issues: []Issue{{
			Path: Path{KeySeg(keyChildRequestID)}, Code: IssueInvalidString, Message: "invalid child request ID",
		}}}
	}
	return nil
}

// AllowsPath reports whether a canonical relative write path is a listed root or its descendant.
func (b ChildDecisionBinding) AllowsPath(requested string) bool {
	if !canonicalAllowedPath(requested) {
		return false
	}
	return slices.ContainsFunc(b.AllowedPaths, func(root string) bool {
		return requested == root || strings.HasPrefix(requested, root+"/")
	})
}

func canonicalAllowedPath(raw string) bool {
	if raw == "" || len(raw) > maxAllowedPathBytes || strings.ContainsAny(raw, "\\:") {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return false
		}
	}
	for part := range strings.SplitSeq(raw, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return !strings.HasPrefix(raw, "/") && !strings.HasSuffix(raw, "/")
}
