package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyRequired = "required"
)

const (
	// Config keys.
	keyRevisionID      = "revision_id"
	keyMatchSource     = "match_source"
	keyMatchedTaskType = "matched_task_types"
	keyRenderMode      = "render_mode"
	keyContentIncluded = "content_included"

	// Patterns.
	sha256HexPattern = `^[0-9a-f]{64}$`
	pinPortalPattern = `^[A-Za-z0-9][A-Za-z0-9._-]*$`

	// Other.
	// Skill pins.
	pinPathMaxLength     = 512
	pinTaskTypeMaxLength = 64
)

// SkillPin records the skill revision that a plan or request resolved.
type SkillPin struct {
	Name             string
	RevisionID       string
	ContentSHA256    string
	RootKind         leaf.SkillRootKind
	SourcePath       string
	Portal           Field[string]
	MatchSource      leaf.SkillMatchSource
	Confidence       float64
	MatchedTaskTypes []string
	Required         bool
	RenderMode       leaf.SkillRenderOutcome
	ContentIncluded  bool
}

func registerSkillPinDecoders(registry map[string]Decoder) {
	registry["skill_pin.SkillPinSchema"] = structuredDecoder(decodeSkillPinValue)
	registry["skill_pin.SkillPinVectorSchema"] = structuredDecoder(decodeSkillPinVectorValue)
}

func decodeSkillPinValue(val Value, base Path) (SkillPin, error) {
	known := []string{
		keyName, keyRevisionID, keyContentSHA256, keyRootKind, keySourcePath, keyPortal, keyMatchSource,
		keyConfidence, keyMatchedTaskType, keyRequired, keyRenderMode, keyContentIncluded,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return SkillPin{}, &ValidationError{Issues: issues}
	}
	var out SkillPin
	out.Name, issues = requireSkillName(kept, keyName, base, issues)
	out.RevisionID, issues = requireUUID(kept, keyRevisionID, base, issues)
	out.ContentSHA256, issues = requirePatternString(kept, keyContentSHA256, sha256HexPattern, base, issues)
	out.RootKind, issues = requireEnum(kept, keyRootKind, leaf.ParseSkillRootKind, base, issues)
	out.SourcePath, issues = requireBounded(kept, keySourcePath, 1, pinPathMaxLength, base, issues)
	out.Portal, issues = decodeNullablePortal(kept, base, issues)
	out.MatchSource, issues = requireEnum(kept, keyMatchSource, leaf.ParseSkillMatchSource, base, issues)
	out.Confidence, issues = requireFloatBounded(kept, keyConfidence, rangeFloat(0, 1), base, issues)
	out.MatchedTaskTypes, issues = decodePinTaskTypes(kept, base, issues)
	out.Required, issues = requireBool(kept, keyRequired, base, issues)
	out.RenderMode, issues = requireEnum(kept, keyRenderMode, leaf.ParseSkillRenderOutcome, base, issues)
	out.ContentIncluded, issues = requireBool(kept, keyContentIncluded, base, issues)
	if len(issues) > 0 {
		return SkillPin{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeNullablePortal(kept map[string]Value, base Path, issues []Issue) (Field[string], []Issue) {
	v, ok := kept[keyPortal]
	p := base.Append(KeySeg(keyPortal))
	if !ok {
		return Absent[string](), append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if v.Kind == KindNull {
		return Null[string](), issues
	}
	s, errs := validatePatternString(v, pinPortalPattern, p)
	if len(errs) > 0 {
		return Absent[string](), append(issues, errs...)
	}
	return Set(s), issues
}

func decodePinTaskTypes(kept map[string]Value, base Path, issues []Issue) ([]string, []Issue) {
	v, ok := kept[keyMatchedTaskType]
	p := base.Append(KeySeg(keyMatchedTaskType))
	if !ok {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	if v.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]string, 0, len(v.Items))
	for i, item := range v.Items {
		var s string
		s, issues = boundedString(item, p.Append(IndexSeg(i)), 1, pinTaskTypeMaxLength, issues)
		out = append(out, s)
	}
	return out, issues
}

func decodeSkillPinVectorValue(val Value, base Path) ([]SkillPin, error) {
	pins, issues := decodeList(val, base, decodeSkillPinValue, nil)
	seen := make(map[string]bool, len(pins))
	if val.Kind == KindList && len(issues) == 0 {
		for i, pin := range pins {
			if seen[pin.Name] {
				issues = append(issues, Issue{
					Path: base.Append(IndexSeg(i)).Append(KeySeg(keyName)), Code: IssueCustom,
					Message: "duplicate skill pin \"" + pin.Name + "\"",
				})
			}
			seen[pin.Name] = true
		}
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return pins, nil
}
