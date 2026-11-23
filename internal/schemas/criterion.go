package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyCriterionID = "criterion_id"
	keyCheckKind   = "check_kind"
	keyVisibility  = "visibility"
	keyFixtures    = "fixtures"

	// Patterns.
	earsPattern = `(?s)^(WHEN|WHILE|IF|WHERE|THE) .*\bSHALL\b`
)

// AcceptanceCriterion is a required behavior in EARS form, frozen when the plan is approved. A hidden
// criterion never reaches the implementer. Visibility has no default: a record that omits it is
// rejected, so a hidden criterion cannot become visible by omission.
type AcceptanceCriterion struct {
	CriterionID leaf.CriterionID
	Text        string
	CheckKind   leaf.EvidenceCheckKind
	Visibility  leaf.CriterionVisibility
	Digest      leaf.Digest
	Fixtures    Field[[]string]
}

// DecodeAcceptanceCriterion decodes a persisted acceptance criterion under limits.
func DecodeAcceptanceCriterion(raw []byte, limits Limits) (AcceptanceCriterion, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return AcceptanceCriterion{}, err
	}
	return decodeAcceptanceCriterionValue(val, nil)
}

func decodeAcceptanceCriterionValue(val Value, base Path) (AcceptanceCriterion, error) {
	known := []string{keySchemaVersion, keyCriterionID, keyText, keyCheckKind, keyVisibility, keyDigest, keyFixtures}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return AcceptanceCriterion{}, &ValidationError{Issues: issues}
	}
	var out AcceptanceCriterion
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.CriterionID, issues = requireEnum(kept, keyCriterionID, leaf.ParseCriterionID, base, issues)
	out.Text, issues = requirePatternString(kept, keyText, earsPattern, base, issues)
	out.CheckKind, issues = requireEnum(kept, keyCheckKind, leaf.ParseEvidenceCheckKind, base, issues)
	out.Visibility, issues = requireEnum(kept, keyVisibility, leaf.ParseCriterionVisibility, base, issues)
	out.Digest, issues = requireDigest(kept, keyDigest, base, issues)
	out.Fixtures, issues = decodeFixtureList(kept, base, issues)
	if len(issues) > 0 {
		return AcceptanceCriterion{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFixtureList(kept map[string]Value, base Path, issues []Issue) (Field[[]string], []Issue) {
	fv, ok := kept[keyFixtures]
	if !ok {
		return Absent[[]string](), issues
	}
	p := base.Append(KeySeg(keyFixtures))
	if fv.Kind != KindList {
		return Absent[[]string](), append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]string, 0, len(fv.Items))
	for i, item := range fv.Items {
		var location string
		location, issues = boundedString(item, p.Append(IndexSeg(i)), 1, 0, issues)
		out = append(out, location)
	}
	return Set(out), issues
}
