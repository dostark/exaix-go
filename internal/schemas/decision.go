package schemas

import (
	"encoding/json"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyScopeRecord     = "scope"
	keyApprover        = "approver"
	keySubjectID       = "subject_id"
	keyReasonRecord    = "reason"
	keyDecidedAt       = "decided_at"
	keyPlanDigest      = "plan_digest"
	keyCriteriaDigests = "criteria_digests"
	keyHoldoutDigests  = "holdout_digests"
	keyArgumentsDigest = "arguments_digest"
	keyRepositoryID    = "repository_id"
	keyTargetRef       = "target_ref"
	keyBaseRevision    = "base_revision"
	keyCandidateTree   = "candidate_tree"
)

// ApproverKind tells whether a person or a policy made a decision.
type ApproverKind string

// ApproverKind values are the closed set of approver kinds.
const (
	ApproverKindPerson ApproverKind = "person"
	ApproverKindPolicy ApproverKind = "policy"
)

// ParseApproverKind validates an ApproverKind string.
func ParseApproverKind(raw string) (ApproverKind, error) {
	return parseLocalEnum("approver kind", raw, ApproverKindPerson, ApproverKindPolicy)
}

// DecisionApprover names who made a decision. The daemon writes it after it verified the identity,
// and a client never supplies it.
type DecisionApprover struct {
	Kind      ApproverKind
	SubjectID leaf.SubjectID
	TenantID  Field[leaf.TenantID]
}

// PlanScope binds the plan and its frozen criteria and holdout digests to a decision.
type PlanScope struct {
	PlanDigest      leaf.Digest
	CriteriaDigests []leaf.Digest
	HoldoutDigests  []leaf.Digest
}

// MarshalJSON writes the plan scope with an explicit, sorted holdout array.
func (s PlanScope) MarshalJSON() ([]byte, error) {
	if err := s.ValidateHoldoutDigests(); err != nil {
		return nil, err
	}
	holdouts := append([]leaf.Digest{}, s.HoldoutDigests...)
	slices.Sort(holdouts)
	return json.Marshal(struct {
		PlanDigest      leaf.Digest   `json:"plan_digest"`
		CriteriaDigests []leaf.Digest `json:"criteria_digests"`
		HoldoutDigests  []leaf.Digest `json:"holdout_digests"`
	}{s.PlanDigest, s.CriteriaDigests, holdouts})
}

// ValidateHoldoutDigests refuses malformed or repeated digests in a typed plan scope.
func (s PlanScope) ValidateHoldoutDigests() error {
	return validateHoldoutDigests(s.HoldoutDigests, Path{KeySeg(keyHoldoutDigests)})
}

func validateHoldoutDigests(digests []leaf.Digest, path Path) error {
	seen := make(map[leaf.Digest]struct{}, len(digests))
	for index, digest := range digests {
		if _, err := leaf.ParseDigest(string(digest)); err != nil {
			return &ValidationError{Issues: []Issue{{
				Path: path.Append(IndexSeg(index)), Code: IssueInvalidString, Message: err.Error(),
			}}}
		}
		if _, exists := seen[digest]; exists {
			return &ValidationError{Issues: []Issue{{
				Path: path.Append(IndexSeg(index)), Code: IssueInvalidValue, Message: "repeated holdout digest",
			}}}
		}
		seen[digest] = struct{}{}
	}
	return nil
}

// ActionScope binds an action decision to one concrete action on one resource.
type ActionScope struct {
	Action          leaf.ActionKind
	ResourceID      leaf.ResourceID
	OperationID     leaf.OperationID
	ArgumentsDigest leaf.Digest
}

// IntegrationScope binds an integration decision to the repository, the target ref, the base revision
// and the exact candidate tree.
type IntegrationScope struct {
	RepositoryID  leaf.ResourceID
	TargetRef     string
	BaseRevision  string
	CandidateTree string
}

// DecisionScope holds the one scope that matches the gate of a decision.
type DecisionScope struct {
	Plan        Field[PlanScope]
	Action      Field[ActionScope]
	Integration Field[IntegrationScope]
}

// Decision is the authoritative record for one gate. It is write-once content. Consuming a decision
// is the decision consumed journal event. The absence of a decision is never consent.
type Decision struct {
	DecisionID leaf.DecisionID
	RunID      leaf.RunID
	Gate       leaf.DecisionGate
	Scope      DecisionScope
	Outcome    leaf.DecisionOutcome
	Approver   DecisionApprover
	Reason     string
	DecidedAt  string
}

// DecodeDecision decodes a persisted decision under limits.
func DecodeDecision(raw []byte, limits Limits) (Decision, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Decision{}, err
	}
	return decodeDecisionValue(val, nil)
}

func decodeApproverValue(val Value, base Path) (DecisionApprover, error) {
	known := []string{keyKindRecord, keySubjectID, keyTenantID}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return DecisionApprover{}, &ValidationError{Issues: issues}
	}
	var out DecisionApprover
	out.Kind, issues = requireEnum(kept, keyKindRecord, ParseApproverKind, base, issues)
	out.SubjectID, issues = requireEnum(kept, keySubjectID, leaf.ParseSubjectID, base, issues)
	out.TenantID, issues = optionalEnumField(kept, keyTenantID, leaf.ParseTenantID, base, issues)
	if len(issues) > 0 {
		return DecisionApprover{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodePlanScopeValue(val Value, base Path) (PlanScope, error) {
	known := []string{keyPlanDigest, keyCriteriaDigests, keyHoldoutDigests}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return PlanScope{}, &ValidationError{Issues: issues}
	}
	var out PlanScope
	out.PlanDigest, issues = requireDigest(kept, keyPlanDigest, base, issues)
	out.CriteriaDigests, issues = decodeDigestList(kept, keyCriteriaDigests, base, issues)
	if holdouts, present := kept[keyHoldoutDigests]; present {
		out.HoldoutDigests, issues = decodeHoldoutDigests(holdouts, base.Append(KeySeg(keyHoldoutDigests)), issues)
	}
	if len(issues) > 0 {
		return PlanScope{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// decodeDigestList reads a required, non-empty array of digests.
func decodeDigestList(kept map[string]Value, key string, base Path, issues []Issue) ([]leaf.Digest, []Issue) {
	v, ok := kept[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	if len(v.Items) == 0 {
		issues = append(issues, Issue{Path: p, Code: IssueTooSmall, Message: msgMustNotBeEmpty})
	}
	return decodeList(v, p, decodeDigestItem, issues)
}

func decodeDigestItem(item Value, path Path) (leaf.Digest, error) {
	digest, issues := parseDigestValue(item, path)
	if len(issues) > 0 {
		return "", &ValidationError{Issues: issues}
	}
	return digest, nil
}

func decodeHoldoutDigests(value Value, path Path, issues []Issue) ([]leaf.Digest, []Issue) {
	digests, next := decodeList(value, path, decodeDigestItem, issues)
	if len(next) != len(issues) {
		return nil, next
	}
	if err := validateHoldoutDigests(digests, path); err != nil {
		return nil, append(next, extractIssues(err)...)
	}
	slices.Sort(digests)
	return digests, next
}

func decodeActionScopeValue(val Value, base Path) (ActionScope, error) {
	known := []string{keyActionKind, keyResourceID, keyOperationID, keyArgumentsDigest}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ActionScope{}, &ValidationError{Issues: issues}
	}
	var out ActionScope
	out.Action, issues = requireEnum(kept, keyActionKind, leaf.ParseActionKind, base, issues)
	out.ResourceID, issues = requireEnum(kept, keyResourceID, leaf.ParseResourceID, base, issues)
	out.OperationID, issues = requireEnum(kept, keyOperationID, leaf.ParseOperationID, base, issues)
	out.ArgumentsDigest, issues = requireDigest(kept, keyArgumentsDigest, base, issues)
	if len(issues) > 0 {
		return ActionScope{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeIntegrationScopeValue(val Value, base Path) (IntegrationScope, error) {
	known := []string{keyRepositoryID, keyTargetRef, keyBaseRevision, keyCandidateTree}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return IntegrationScope{}, &ValidationError{Issues: issues}
	}
	var out IntegrationScope
	out.RepositoryID, issues = requireEnum(kept, keyRepositoryID, leaf.ParseResourceID, base, issues)
	out.TargetRef, issues = requireBounded(kept, keyTargetRef, 1, 0, base, issues)
	out.BaseRevision, issues = requirePatternString(kept, keyBaseRevision, gitRevisionPattern, base, issues)
	out.CandidateTree, issues = requirePatternString(kept, keyCandidateTree, gitRevisionPattern, base, issues)
	if len(issues) > 0 {
		return IntegrationScope{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeScopeField[T any](
	sv Value,
	p Path,
	decode func(Value, Path) (T, error),
	issues []Issue,
) (Field[T], []Issue) {
	scope, err := decode(sv, p)
	if err != nil {
		return Absent[T](), append(issues, extractIssues(err)...)
	}
	return Set(scope), issues
}

func decodeDecisionScope(
	kept map[string]Value,
	gate leaf.DecisionGate,
	base Path,
	issues []Issue,
) (DecisionScope, []Issue) {
	var out DecisionScope
	sv, ok := kept[keyScopeRecord]
	p := base.Append(KeySeg(keyScopeRecord))
	if !ok {
		return out, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	switch gate {
	case leaf.DecisionGatePlan:
		out.Plan, issues = decodeScopeField(sv, p, decodePlanScopeValue, issues)
	case leaf.DecisionGateAction:
		out.Action, issues = decodeScopeField(sv, p, decodeActionScopeValue, issues)
	case leaf.DecisionGateIntegration:
		out.Integration, issues = decodeScopeField(sv, p, decodeIntegrationScopeValue, issues)
	}
	return out, issues
}

func decisionKeys() []string {
	return []string{
		keySchemaVersion, keyDecisionID, keyRunID, keyGate, keyScopeRecord, keyOutcomeRecord, keyApprover,
		keyReasonRecord, keyDecidedAt,
	}
}

func decodeDecisionValue(val Value, base Path) (Decision, error) {
	kept, issues := decodeObjectKeys(val, decisionKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return Decision{}, &ValidationError{Issues: issues}
	}
	var out Decision
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.DecisionID, issues = requireEnum(kept, keyDecisionID, leaf.ParseDecisionID, base, issues)
	out.RunID, issues = requireEnum(kept, keyRunID, leaf.ParseRunID, base, issues)
	gateIssues := len(issues)
	out.Gate, issues = requireEnum(kept, keyGate, leaf.ParseDecisionGate, base, issues)
	if len(issues) == gateIssues {
		out.Scope, issues = decodeDecisionScope(kept, out.Gate, base, issues)
	}
	out.Outcome, issues = requireEnum(kept, keyOutcomeRecord, leaf.ParseDecisionOutcome, base, issues)
	out.Approver, issues = decodeRequiredObject(kept, keyApprover, base, decodeApproverValue, issues)
	out.Reason, issues = requireBounded(kept, keyReasonRecord, 1, 0, base, issues)
	out.DecidedAt, issues = requireDateTime(kept, keyDecidedAt, base, issues)
	if len(issues) > 0 {
		return Decision{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
