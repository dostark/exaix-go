package schemas

const (
	keyWeight = "weight"
)

const (
	// Config keys.
	keyKeywords  = "keywords"
	keyTaskTypes = "task_types"

	// Patterns.
	keyFilePatterns = "file_patterns"

	// Other.
	// Skill criteria.
	defaultSkillCriterionWeight = 50
	maxSkillCriterionWeight     = 100
)

// SkillTriggers holds the conditions that activate a skill.
type SkillTriggers struct {
	Keywords     Field[[]string]
	TaskTypes    Field[[]string]
	FilePatterns Field[[]string]
	Tags         Field[[]string]
}

// SkillQualityCriterion names one quality check that scores a skill.
type SkillQualityCriterion struct {
	Name        string
	Description Field[string]
	Weight      float64
}

// SkillCompatibility lists the agents and flows a skill may serve.
type SkillCompatibility struct {
	Agents []string
	Flows  Field[[]string]
}

func decodeSkillTriggersValue(val Value, base Path) (SkillTriggers, error) {
	known := []string{keyKeywords, keyTaskTypes, keyFilePatterns, keyTags}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SkillTriggers{}, &ValidationError{Issues: issues}
	}
	var out SkillTriggers
	out.Keywords, issues = optionalStringList(kept, keyKeywords, base, issues)
	out.TaskTypes, issues = optionalStringList(kept, keyTaskTypes, base, issues)
	out.FilePatterns, issues = optionalStringList(kept, keyFilePatterns, base, issues)
	out.Tags, issues = optionalStringList(kept, keyTags, base, issues)
	if len(issues) > 0 {
		return SkillTriggers{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSkillQualityCriterionValue(val Value, base Path) (SkillQualityCriterion, error) {
	known := []string{keyName, keyDescription, keyWeight}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SkillQualityCriterion{}, &ValidationError{Issues: issues}
	}
	var out SkillQualityCriterion
	out.Name, issues = requireString(kept, keyName, base, issues)
	out.Description, issues = optionalStringField(kept, keyDescription, base, issues)
	weight, next := optionalFloatField(kept, keyWeight, rangeFloat(0, maxSkillCriterionWeight), base, issues)
	issues = next
	out.Weight = ApplyDefault(weight, defaultSkillCriterionWeight)
	if len(issues) > 0 {
		return SkillQualityCriterion{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSkillCompatibilityValue(val Value, base Path) (SkillCompatibility, error) {
	known := []string{keyAgents, keyFlows}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SkillCompatibility{}, &ValidationError{Issues: issues}
	}
	return finishCompatibility(kept, base, issues)
}

func decodeStrictSkillCompatibilityValue(val Value, base Path) (SkillCompatibility, error) {
	known := []string{keyAgents, keyFlows}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return SkillCompatibility{}, &ValidationError{Issues: issues}
	}
	return finishCompatibility(kept, base, issues)
}

func finishCompatibility(kept map[string]Value, base Path, issues []Issue) (SkillCompatibility, error) {
	var out SkillCompatibility
	out.Agents, issues = optionalStringSliceDefault(kept, keyAgents, []string{wildcardAgent}, base, issues)
	out.Flows, issues = optionalStringList(kept, keyFlows, base, issues)
	if len(issues) > 0 {
		return SkillCompatibility{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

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
