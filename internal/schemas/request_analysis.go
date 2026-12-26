package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyExplicit              = "explicit"
	keyInterpretations       = "interpretations"
	keyClarificationQuestion = "clarificationQuestion"
	keyImpact                = "impact"
	keyRequirements          = "requirements"
	keyAcceptanceCriteria    = "acceptanceCriteria"
	keyAmbiguities           = "ambiguities"
	keyActionabilityScore    = "actionabilityScore"
	keyComplexity            = "complexity"
	keyTaskType              = "taskType"
	keyReferencedFiles       = "referencedFiles"
	keyAnalyzedAt            = "analyzedAt"
	keyAnalyzerVersion       = "analyzerVersion"

	// Defaults.
	defaultAnalyzerVersion = "1.0.0"

	// Other.
	// Request analysis.
	maxActionabilityScore = 100
	minGoalPriority       = 1
)

// RequirementType classifies a requirement.
type RequirementType string

// RequirementType values are the closed set of requirement classes.
const (
	RequirementTypeFunctional    RequirementType = "functional"
	RequirementTypeNonFunctional RequirementType = "non-functional"
	RequirementTypeConstraint    RequirementType = "constraint"
)

// ParseRequirementType validates a RequirementType string.
func ParseRequirementType(raw string) (RequirementType, error) {
	return parseLocalEnum("requirement type", raw,
		RequirementTypeFunctional, RequirementTypeNonFunctional, RequirementTypeConstraint,
	)
}

// AmbiguityImpact tells how much an ambiguity can change the outcome.
type AmbiguityImpact string

// AmbiguityImpact values are the closed set of impact levels.
const (
	AmbiguityImpactLow    AmbiguityImpact = "low"
	AmbiguityImpactMedium AmbiguityImpact = "medium"
	AmbiguityImpactHigh   AmbiguityImpact = "high"
)

// ParseAmbiguityImpact validates an AmbiguityImpact string.
func ParseAmbiguityImpact(raw string) (AmbiguityImpact, error) {
	return parseLocalEnum("ambiguity impact", raw, AmbiguityImpactLow, AmbiguityImpactMedium, AmbiguityImpactHigh)
}

// RequestGoal is one goal that the analyzer extracted from a request.
type RequestGoal struct {
	Description string
	Explicit    bool
	Priority    int
}

// Requirement is one requirement that the analyzer extracted from a request.
type Requirement struct {
	Description string
	Confidence  float64
	Type        RequirementType
	Explicit    bool
}

// Ambiguity is one gap or unclear point in a request.
type Ambiguity struct {
	Description           string
	Impact                AmbiguityImpact
	Interpretations       []string
	ClarificationQuestion Field[string]
}

// RequestAnalysisMetadata records when and how an analysis ran.
type RequestAnalysisMetadata struct {
	AnalyzedAt      string
	DurationMs      float64
	Mode            leaf.AnalysisMode
	AnalyzerVersion string
}

// RequestAnalysisCore holds the analysis fields that a model produces.
type RequestAnalysisCore struct {
	Goals              []RequestGoal
	Requirements       []Requirement
	Constraints        []string
	AcceptanceCriteria []string
	Ambiguities        []Ambiguity
	ActionabilityScore int
	Complexity         leaf.TaskComplexity
	TaskType           leaf.TaskType
	Tags               []string
	ReferencedFiles    []string
}

// RequestAnalysis is the full structured analysis of a request.
type RequestAnalysis struct {
	RequestAnalysisCore
	Metadata RequestAnalysisMetadata
}

// DecodeRequestAnalysis decodes one full RequestAnalysis JSON/TOML document under limits.
func DecodeRequestAnalysis(raw []byte, limits Limits) (RequestAnalysis, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return RequestAnalysis{}, err
	}
	return decodeRequestAnalysisValue(val, nil)
}

// DecodeRequestAnalysisCore decodes one RequestAnalysisCore JSON/TOML document under limits.
func DecodeRequestAnalysisCore(raw []byte, limits Limits) (RequestAnalysisCore, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return RequestAnalysisCore{}, err
	}
	return decodeRequestAnalysisCoreValue(val, nil)
}

func decodeRequestGoalValue(val Value, base Path) (RequestGoal, error) {
	known := []string{keyDescription, keyExplicit, keyPriority}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RequestGoal{}, &ValidationError{Issues: issues}
	}
	var out RequestGoal
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.Explicit, issues = requireBool(kept, keyExplicit, base, issues)
	out.Priority, issues = requireIntBounded(kept, keyPriority, minInt(minGoalPriority), base, issues)
	if len(issues) > 0 {
		return RequestGoal{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequirementValue(val Value, base Path) (Requirement, error) {
	known := []string{keyDescription, keyConfidence, keyType, keyExplicit}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return Requirement{}, &ValidationError{Issues: issues}
	}
	var out Requirement
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.Confidence, issues = requireFloatBounded(kept, keyConfidence, rangeFloat(0, 1), base, issues)
	out.Type, issues = optionalEnumDefault(kept, keyType, RequirementTypeFunctional, ParseRequirementType, base, issues)
	explicit, next := optionalBoolField(kept, keyExplicit, base, issues)
	issues = next
	out.Explicit = ApplyDefault(explicit, true)
	if len(issues) > 0 {
		return Requirement{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeAmbiguityValue(val Value, base Path) (Ambiguity, error) {
	known := []string{keyDescription, keyImpact, keyInterpretations, keyClarificationQuestion}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return Ambiguity{}, &ValidationError{Issues: issues}
	}
	var out Ambiguity
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.Impact, issues = requireEnum(kept, keyImpact, ParseAmbiguityImpact, base, issues)
	out.Interpretations, issues = optionalStringSliceDefault(kept, keyInterpretations, []string{}, base, issues)
	out.ClarificationQuestion, issues = optionalStringField(kept, keyClarificationQuestion, base, issues)
	if len(issues) > 0 {
		return Ambiguity{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequestAnalysisMetadataValue(val Value, base Path) (RequestAnalysisMetadata, error) {
	known := []string{keyAnalyzedAt, keyDurationMs, keyMode, keyAnalyzerVersion}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RequestAnalysisMetadata{}, &ValidationError{Issues: issues}
	}
	var out RequestAnalysisMetadata
	out.AnalyzedAt, issues = requireDateTime(kept, keyAnalyzedAt, base, issues)
	out.DurationMs, issues = requireFloatBounded(kept, keyDurationMs, minFloat(0), base, issues)
	out.Mode, issues = requireEnum(kept, keyMode, leaf.ParseAnalysisMode, base, issues)
	version, next := optionalStringField(kept, keyAnalyzerVersion, base, issues)
	issues = next
	out.AnalyzerVersion = ApplyDefault(version, defaultAnalyzerVersion)
	if len(issues) > 0 {
		return RequestAnalysisMetadata{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requestAnalysisCoreKeys() []string {
	return []string{
		keyGoals, keyRequirements, keyConstraints, keyAcceptanceCriteria, keyAmbiguities, keyActionabilityScore,
		keyComplexity, keyTaskType, keyTags, keyReferencedFiles,
	}
}

func decodeRequestAnalysisCore(kept map[string]Value, base Path, issues []Issue) (RequestAnalysisCore, []Issue) {
	var out RequestAnalysisCore
	out.Goals, issues = decodeRequiredList(kept, keyGoals, base, decodeRequestGoalValue, issues)
	out.Requirements, issues = decodeRequiredList(kept, keyRequirements, base, decodeRequirementValue, issues)
	out.Constraints, issues = requireStringSlice(kept, keyConstraints, base, issues)
	out.AcceptanceCriteria, issues = requireStringSlice(kept, keyAcceptanceCriteria, base, issues)
	out.Ambiguities, issues = decodeRequiredList(kept, keyAmbiguities, base, decodeAmbiguityValue, issues)
	out.ActionabilityScore, issues = requireIntBounded(
		kept, keyActionabilityScore, rangeInt(0, maxActionabilityScore), base, issues,
	)
	out.Complexity, issues = requireEnum(kept, keyComplexity, leaf.ParseTaskComplexity, base, issues)
	out.TaskType, issues = requireEnum(kept, keyTaskType, leaf.ParseTaskType, base, issues)
	out.Tags, issues = requireStringSlice(kept, keyTags, base, issues)
	out.ReferencedFiles, issues = requireStringSlice(kept, keyReferencedFiles, base, issues)
	return out, issues
}

func decodeRequestAnalysisCoreValue(val Value, base Path) (RequestAnalysisCore, error) {
	kept, issues := decodeObjectKeys(val, requestAnalysisCoreKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RequestAnalysisCore{}, &ValidationError{Issues: issues}
	}
	out, issues := decodeRequestAnalysisCore(kept, base, issues)
	if len(issues) > 0 {
		return RequestAnalysisCore{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequestAnalysisValue(val Value, base Path) (RequestAnalysis, error) {
	known := append(requestAnalysisCoreKeys(), keyMetadata)
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RequestAnalysis{}, &ValidationError{Issues: issues}
	}
	var out RequestAnalysis
	out.RequestAnalysisCore, issues = decodeRequestAnalysisCore(kept, base, issues)
	out.Metadata, issues = decodeRequiredObject(kept, keyMetadata, base, decodeRequestAnalysisMetadataValue, issues)
	if len(issues) > 0 {
		return RequestAnalysis{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
