package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keySkillID        = "skill_id"
	keyProject        = "project"
	keyTriggersSource = "triggers_source"
	keyCompatibleWith = "compatible_with"
	keyReferences     = "references"
	keyLinked         = "linked"
	keyContent        = "content"
	keySource         = "source"
	keyID             = "id"

	// Patterns.
	skillReferencePattern = `^references/[a-z0-9]+(-[a-z0-9]+)*\.md$`
)

// SkillTriggersSource tells where a runtime skill got its triggers.
type SkillTriggersSource string

// SkillTriggersSource values are the closed set of trigger origins.
const (
	SkillTriggersSourceAuthored    SkillTriggersSource = "authored"
	SkillTriggersSourceDescription SkillTriggersSource = "description"
)

// ParseSkillTriggersSource validates a SkillTriggersSource string.
func ParseSkillTriggersSource(raw string) (SkillTriggersSource, error) {
	return parseLocalEnum("skill triggers source", raw, SkillTriggersSourceAuthored, SkillTriggersSourceDescription)
}

// SkillReference is one reference file that a runtime skill carries.
type SkillReference struct {
	Path    string
	Content string
	Linked  bool
}

// RuntimeSkill is the loaded view of one skill folder.
type RuntimeSkill struct {
	ID                 string
	SkillID            string
	Name               string
	Title              string
	Description        string
	Status             leaf.SkillStatus
	Source             leaf.MemoryBankSource
	Scope              leaf.MemoryScope
	Project            Field[string]
	RootKind           leaf.SkillRootKind
	Path               string
	ContentSHA256      string
	Triggers           SkillTriggers
	TriggersSource     SkillTriggersSource
	Instructions       string
	Examples           Field[string]
	Constraints        Field[[]string]
	OutputRequirements Field[[]string]
	QualityCriteria    Field[[]SkillQualityCriterion]
	Critical           Field[bool]
	Effort             Field[EffortTier]
	Thinking           Field[bool]
	Tools              Field[[]leaf.ToolName]
	CompatibleWith     Field[SkillCompatibility]
	DerivedFrom        Field[[]string]
	RelatedSkills      Field[[]string]
	References         []SkillReference
}

func registerRuntimeSkillDecoders(registry map[string]Decoder) {
	registry["runtime_skill.RuntimeSkillSchema"] = structuredDecoder(decodeRuntimeSkillValue)
	registry["runtime_skill.SkillTriggersSourceSchema"] = stringEnumDecoder(ParseSkillTriggersSource)
}

func decodeSkillReferenceValue(val Value, base Path) (SkillReference, error) {
	known := []string{keyPath, keyContent, keyLinked}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SkillReference{}, &ValidationError{Issues: issues}
	}
	var out SkillReference
	out.Path, issues = requirePatternString(kept, keyPath, skillReferencePattern, base, issues)
	out.Content, issues = requireString(kept, keyContent, base, issues)
	out.Linked, issues = requireBool(kept, keyLinked, base, issues)
	if len(issues) > 0 {
		return SkillReference{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func runtimeSkillKeys() []string {
	return []string{
		keyID, keySkillID, keyName, keyTitle, keyDescription, keyStatus, keySource, keyScope, keyProject,
		keyRootKind, keyPath, keyContentSHA256, keyTriggers, keyTriggersSource, keyInstructions, keyExamples,
		keyConstraints, keyOutputRequirements, keyQualityCriteria, keyCritical, keyEffort, keyThinking,
		keyTools, keyCompatibleWith, keyDerivedFrom, keyRelatedSkills, keyReferences,
	}
}

func decodeRuntimeSkillValue(val Value, base Path) (RuntimeSkill, error) {
	kept, issues := decodeObjectKeys(val, runtimeSkillKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RuntimeSkill{}, &ValidationError{Issues: issues}
	}
	var out RuntimeSkill
	out.ID, issues = requireUUID(kept, keyID, base, issues)
	out.SkillID, issues = requirePatternString(kept, keySkillID, skillNamePattern, base, issues)
	out.Name, issues = requirePatternString(kept, keyName, skillNamePattern, base, issues)
	out.Title, issues = requireBounded(kept, keyTitle, 1, 0, base, issues)
	out.Description, issues = requireString(kept, keyDescription, base, issues)
	out.Status, issues = requireEnum(kept, keyStatus, leaf.ParseSkillStatus, base, issues)
	out.Source, issues = requireEnum(kept, keySource, leaf.ParseMemoryBankSource, base, issues)
	out.Scope, issues = requireEnum(kept, keyScope, leaf.ParseMemoryScope, base, issues)
	out.Project, issues = optionalStringField(kept, keyProject, base, issues)
	out.RootKind, issues = requireEnum(kept, keyRootKind, leaf.ParseSkillRootKind, base, issues)
	out.Path, issues = requireString(kept, keyPath, base, issues)
	out.ContentSHA256, issues = requirePatternString(kept, keyContentSHA256, `^[a-f0-9]{64}$`, base, issues)
	out.Triggers, issues = decodeRequiredTriggers(kept, base, issues)
	out.TriggersSource, issues = requireEnum(kept, keyTriggersSource, ParseSkillTriggersSource, base, issues)
	out.Instructions, issues = requireString(kept, keyInstructions, base, issues)
	issues = decodeRuntimeSkillOptions(kept, &out, base, issues)
	out.References = []SkillReference{}
	if rv, ok := kept[keyReferences]; ok {
		out.References, issues = decodeList(rv, base.Append(KeySeg(keyReferences)), decodeSkillReferenceValue, issues)
	}
	if len(issues) > 0 {
		return RuntimeSkill{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequiredTriggers(kept map[string]Value, base Path, issues []Issue) (SkillTriggers, []Issue) {
	tv, ok := kept[keyTriggers]
	if !ok {
		return SkillTriggers{}, append(issues, Issue{
			Path: base.Append(KeySeg(keyTriggers)), Code: IssueInvalidType, Message: msgExpectedObject,
		})
	}
	triggers, err := decodeSkillTriggersValue(tv, base.Append(KeySeg(keyTriggers)))
	if err != nil {
		return SkillTriggers{}, append(issues, extractIssues(err)...)
	}
	return triggers, issues
}

func decodeRuntimeSkillOptions(kept map[string]Value, out *RuntimeSkill, base Path, issues []Issue) []Issue {
	out.Examples, issues = optionalStringField(kept, keyExamples, base, issues)
	out.Constraints, issues = optionalStringList(kept, keyConstraints, base, issues)
	out.OutputRequirements, issues = optionalStringList(kept, keyOutputRequirements, base, issues)
	out.QualityCriteria, issues = optionalDecodedList(
		kept, keyQualityCriteria, base, decodeSkillQualityCriterionValue, issues,
	)
	out.Critical, issues = optionalBoolField(kept, keyCritical, base, issues)
	out.Effort, issues = optionalEnumField(kept, keyEffort, ParseEffortTier, base, issues)
	out.Thinking, issues = optionalBoolField(kept, keyThinking, base, issues)
	out.Tools, issues = optionalDecoded(kept, keyTools, base, decodeSkillToolList, issues)
	out.CompatibleWith, issues = optionalDecoded(kept, keyCompatibleWith, base, decodeSkillCompatibilityValue, issues)
	out.DerivedFrom, issues = optionalStringList(kept, keyDerivedFrom, base, issues)
	out.RelatedSkills, issues = optionalStringList(kept, keyRelatedSkills, base, issues)
	return issues
}
