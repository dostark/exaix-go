package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyAppliesTo     = "applies_to"
	keyLicense       = "license"
	keyCompatibility = "compatibility"
	keyAllowedTools  = "allowed-tools"

	// Other.
	maxSkillCompatibilityLength = 500
	maxSkillDescriptionLength   = 1024
	// Skill folders.
	maxSkillNameLength = 64
)

// SkillFrontmatter holds the frontmatter block of a SKILL.md file.
type SkillFrontmatter struct {
	Name          string
	Description   string
	License       Field[string]
	Compatibility Field[string]
	Metadata      map[string]string
	AllowedTools  []string
}

// SkillAppliesTo lists the agents and flows a skill sidecar names.
type SkillAppliesTo = SkillCompatibility

// SkillOptions holds the authored skill fields that the sidecar and the authoring forms share.
type SkillOptions struct {
	Triggers           Field[SkillTriggers]
	Constraints        Field[[]string]
	OutputRequirements Field[[]string]
	QualityCriteria    Field[[]SkillQualityCriterion]
	Critical           Field[bool]
	Effort             Field[EffortTier]
	Thinking           Field[bool]
	Tools              Field[[]leaf.ToolName]
	AppliesTo          Field[SkillAppliesTo]
	RelatedSkills      Field[[]string]
}

// SkillSidecar holds the exaix.yaml file that sits beside a SKILL.md file.
type SkillSidecar struct {
	SkillOptions
	Title       Field[string]
	Status      Field[leaf.SkillStatus]
	DerivedFrom Field[[]string]
}

// SkillAuthoring holds the fields that create a skill.
type SkillAuthoring struct {
	SkillOptions
	Name         string
	Title        Field[string]
	Description  string
	Instructions string
	Examples     Field[string]
}

// SkillAuthoringUpdate holds the fields that change a skill. Every field is optional.
type SkillAuthoringUpdate struct {
	SkillOptions
	Title        Field[string]
	Description  Field[string]
	Instructions Field[string]
	Examples     Field[string]
}

func registerSkillFolderDecoders(registry map[string]Decoder) {
	registry["skill_folder.SkillFrontmatterSchema"] = yamlStructuredDecoder(decodeSkillFrontmatterValue)
	registry["skill_folder.SkillSidecarSchema"] = yamlStructuredDecoder(decodeSkillSidecarValue)
	registry["skill_folder.SkillAuthoringSchema"] = yamlStructuredDecoder(decodeSkillAuthoringValue)
	registry["skill_folder.SkillAuthoringUpdateSchema"] = yamlStructuredDecoder(decodeSkillAuthoringUpdateValue)
	registry["skill_folder.SkillToolListSchema"] = yamlStructuredDecoder(decodeSkillToolList)
}

func decodeSkillToolList(val Value, base Path) ([]leaf.ToolName, error) {
	return decodeEnumList(leaf.ParseToolName)(val, base)
}

func decodeSkillFrontmatterValue(val Value, base Path) (SkillFrontmatter, error) {
	known := []string{
		keyName, keyDescription, keyLicense, keyCompatibility, keyMetadata, keyAllowedTools,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return SkillFrontmatter{}, &ValidationError{Issues: issues}
	}
	var out SkillFrontmatter
	out.Name, issues = requireSkillName(kept, keyName, base, issues)
	out.Description, issues = requireBounded(kept, keyDescription, 1, maxSkillDescriptionLength, base, issues)
	out.License, issues = optionalStringField(kept, keyLicense, base, issues)
	out.Compatibility, issues = optionalBounded(kept, keyCompatibility, 0, maxSkillCompatibilityLength, base, issues)
	out.Metadata, issues = optionalStringMap(kept, keyMetadata, base, issues)
	out.AllowedTools, issues = optionalStringSlice(kept, keyAllowedTools, base, issues)
	if len(issues) > 0 {
		return SkillFrontmatter{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requireSkillName(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	name, next := requireBounded(fields, key, 1, maxSkillNameLength, base, issues)
	if len(next) > len(issues) {
		return name, next
	}
	return requirePatternString(fields, key, skillNamePattern, base, next)
}

func decodeSkillOptions(kept map[string]Value, base Path, issues []Issue) (SkillOptions, []Issue) {
	var out SkillOptions
	out.Triggers, issues = optionalDecoded(kept, keyTriggers, base, decodeSkillTriggersValue, issues)
	out.Constraints, issues = optionalStringList(kept, keyConstraints, base, issues)
	out.OutputRequirements, issues = optionalStringList(kept, keyOutputRequirements, base, issues)
	out.QualityCriteria, issues = optionalDecodedList(
		kept, keyQualityCriteria, base, decodeSkillQualityCriterionValue, issues,
	)
	out.Critical, issues = optionalBoolField(kept, keyCritical, base, issues)
	out.Effort, issues = optionalEnumField(kept, keyEffort, ParseEffortTier, base, issues)
	out.Thinking, issues = optionalBoolField(kept, keyThinking, base, issues)
	out.Tools, issues = optionalDecoded(kept, keyTools, base, decodeSkillToolList, issues)
	out.AppliesTo, issues = optionalDecoded(kept, keyAppliesTo, base, decodeStrictSkillCompatibilityValue, issues)
	out.RelatedSkills, issues = optionalPatternList(kept, keyRelatedSkills, skillNamePattern, base, issues)
	return out, issues
}

func decodeSkillSidecarValue(val Value, base Path) (SkillSidecar, error) {
	known := []string{
		keyTitle, keyStatus, keyTriggers, keyConstraints, keyOutputRequirements, keyQualityCriteria,
		keyCritical, keyEffort, keyThinking, keyTools, keyAppliesTo, keyDerivedFrom, keyRelatedSkills,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return SkillSidecar{}, &ValidationError{Issues: issues}
	}
	var out SkillSidecar
	out.SkillOptions, issues = decodeSkillOptions(kept, base, issues)
	out.Title, issues = optionalBounded(kept, keyTitle, 1, 0, base, issues)
	out.Status, issues = optionalEnumField(kept, keyStatus, leaf.ParseSkillStatus, base, issues)
	out.DerivedFrom, issues = optionalStringList(kept, keyDerivedFrom, base, issues)
	if len(issues) > 0 {
		return SkillSidecar{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func skillAuthoringKeys(withName bool) []string {
	keys := []string{
		keyTitle, keyDescription, keyInstructions, keyExamples, keyTriggers, keyConstraints,
		keyOutputRequirements, keyQualityCriteria, keyCritical, keyEffort, keyThinking, keyTools,
		keyAppliesTo, keyRelatedSkills,
	}
	if withName {
		keys = append(keys, keyName)
	}
	return keys
}

func decodeSkillAuthoringValue(val Value, base Path) (SkillAuthoring, error) {
	kept, issues := decodeObjectKeys(val, skillAuthoringKeys(true), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return SkillAuthoring{}, &ValidationError{Issues: issues}
	}
	var out SkillAuthoring
	out.SkillOptions, issues = decodeSkillOptions(kept, base, issues)
	out.Name, issues = requireSkillName(kept, keyName, base, issues)
	out.Title, issues = optionalBounded(kept, keyTitle, 1, 0, base, issues)
	out.Description, issues = requireBounded(kept, keyDescription, 1, maxSkillDescriptionLength, base, issues)
	out.Instructions, issues = requireBounded(kept, keyInstructions, 1, 0, base, issues)
	out.Examples, issues = optionalStringField(kept, keyExamples, base, issues)
	if len(issues) > 0 {
		return SkillAuthoring{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSkillAuthoringUpdateValue(val Value, base Path) (SkillAuthoringUpdate, error) {
	kept, issues := decodeObjectKeys(val, skillAuthoringKeys(false), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return SkillAuthoringUpdate{}, &ValidationError{Issues: issues}
	}
	var out SkillAuthoringUpdate
	out.SkillOptions, issues = decodeSkillOptions(kept, base, issues)
	out.Title, issues = optionalBounded(kept, keyTitle, 1, 0, base, issues)
	out.Description, issues = optionalBounded(kept, keyDescription, 1, maxSkillDescriptionLength, base, issues)
	out.Instructions, issues = optionalBounded(kept, keyInstructions, 1, 0, base, issues)
	out.Examples, issues = optionalStringField(kept, keyExamples, base, issues)
	if len(issues) > 0 {
		return SkillAuthoringUpdate{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
