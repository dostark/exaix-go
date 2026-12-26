package schemas

import (
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyCapabilities2            = "capabilities"
	keyCharacteristics          = "characteristics"
	keyCreatedBy                = "created_by"
	keyDefaultSkills            = "default_skills"
	keyDeprecated               = "deprecated"
	keyHitl2                    = "hitl"
	keyModel2                   = "model"
	keyModelSize                = "model_size"
	keyPreferredProv            = "preferred_provider"
	keyRoutingHint              = "routing_hint"
	keyVersion2                 = "version"
	defaultBlueprintVersion     = "1.0.0"
	keyOutputContract           = "output_contract"
	keyPermittedTools           = "permitted_tools"
	keyRequireSecondaryApproval = "require_secondary_approval"
)

const (
	keyLanguage           = "language"
	keyTaskTypeSnake      = "task_type"
	keyPortalType         = "portal_type"
	keyReflexive          = "reflexive"
	keyMaxReflexion       = "max_reflexion_iterations"
	keyConfidenceRequired = "confidence_required"
	keyMemoryEnabled      = "memory_enabled"
	keyRoutingPreferLocal = "routing_prefer_local"

	defaultMaxReflexionIterations = 3
	minReflexionIterations        = 1
	maxReflexionIterations        = 10
	maxConfidenceRequired         = 100
)

// RuntimeBlueprintFrontmatter holds the frontmatter that the runtime loader accepts.
// It is wider than BlueprintFrontmatter: every field is optional, and it keeps the fields that only the runtime reads.
type RuntimeBlueprintFrontmatter struct {
	AgentRole              Field[string]
	Name                   Field[string]
	Model                  Field[string]
	Provider               Field[string]
	PreferredProvider      Field[string]
	ModelSize              Field[ModelSize]
	Thinking               Field[ThinkingDeclaration]
	Effort                 Field[EffortDeclaration]
	Characteristics        Field[[]string]
	Capabilities           []string
	Version                string
	Description            Field[string]
	RoutingHint            Field[string]
	Language               Field[string]
	TaskType               Field[string]
	PortalType             Field[string]
	Created                Field[string]
	CreatedBy              Field[string]
	Reflexive              bool
	MaxReflexionIterations float64
	ConfidenceRequired     Field[float64]
	MemoryEnabled          bool
	DefaultSkills          Field[[]string]
	PermittedTools         Field[[]string]
	OutputContract         Field[leaf.OutputContract]
	Deprecated             bool
	RoutingPreferLocal     Field[bool]
	Hitl                   Field[RuntimeHitlPolicy]
	SessionDelegate        Field[RuntimeSessionDelegate]
	// UnknownKeys lists the top-level keys that the schema does not know, in sorted order. Their values are dropped.
	UnknownKeys []string
}

func runtimeBlueprintKeys() []string {
	return append(blueprintKeys(), keyProvider, keyLanguage, keyTaskTypeSnake, keyPortalType, keyReflexive,
		keyMaxReflexion, keyConfidenceRequired, keyMemoryEnabled, keyRoutingPreferLocal)
}

// DecodeRuntimeBlueprintFrontmatter decodes one YAML frontmatter document under limits.
// An unknown key is not an error. It is listed and dropped.
func DecodeRuntimeBlueprintFrontmatter(raw []byte, limits Limits) (RuntimeBlueprintFrontmatter, error) {
	val, err := DecodeYAML(raw, limits)
	if err != nil {
		return RuntimeBlueprintFrontmatter{}, err
	}
	return decodeRuntimeBlueprintValue(val, nil)
}

func decodeRuntimeBlueprintValue(val Value, base Path) (RuntimeBlueprintFrontmatter, error) {
	known := runtimeBlueprintKeys()
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RuntimeBlueprintFrontmatter{}, &ValidationError{Issues: issues}
	}
	var out RuntimeBlueprintFrontmatter
	for key := range val.Fields {
		if !slices.Contains(known, key) {
			out.UnknownKeys = append(out.UnknownKeys, key)
		}
	}
	slices.Sort(out.UnknownKeys)
	issues = decodeRuntimeStrings(kept, &out, base, issues)
	issues = decodeRuntimeDeclarations(kept, &out, base, issues)
	issues = decodeRuntimeSettings(kept, &out, base, issues)
	if len(issues) > 0 {
		return RuntimeBlueprintFrontmatter{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRuntimeStrings(
	kept map[string]Value, out *RuntimeBlueprintFrontmatter, base Path, issues []Issue,
) []Issue {
	out.AgentRole, issues = optionalBounded(kept, keyAgentRole, 1, 0, base, issues)
	out.Name, issues = optionalBounded(kept, keyName, 1, 0, base, issues)
	out.Model, issues = optionalStringField(kept, keyModel2, base, issues)
	out.Provider, issues = optionalStringField(kept, keyProvider, base, issues)
	out.PreferredProvider, issues = optionalBounded(kept, keyPreferredProv, 1, 0, base, issues)
	out.Description, issues = optionalStringField(kept, keyDescription, base, issues)
	out.RoutingHint, issues = optionalStringField(kept, keyRoutingHint, base, issues)
	out.Language, issues = optionalBounded(kept, keyLanguage, 1, 0, base, issues)
	out.TaskType, issues = optionalBounded(kept, keyTaskTypeSnake, 1, 0, base, issues)
	out.PortalType, issues = optionalBounded(kept, keyPortalType, 1, 0, base, issues)
	out.Created, issues = optionalStringField(kept, keyCreated, base, issues)
	out.CreatedBy, issues = optionalStringField(kept, keyCreatedBy, base, issues)
	version, issues := optionalStringField(kept, keyVersion2, base, issues)
	out.Version = ApplyDefault(version, defaultBlueprintVersion)
	return issues
}

func decodeRuntimeDeclarations(
	kept map[string]Value, out *RuntimeBlueprintFrontmatter, base Path, issues []Issue,
) []Issue {
	out.ModelSize, issues = optionalEnumField(kept, keyModelSize, ParseModelSize, base, issues)
	out.Thinking, issues = optionalDecoded(kept, keyThinking, base, adaptIssues(decodeThinkingDeclarationValue), issues)
	out.Effort, issues = optionalEnumField(kept, keyEffort, ParseEffortDeclaration, base, issues)
	out.Characteristics, issues = optionalStringList(kept, keyCharacteristics, base, issues)
	out.Capabilities, issues = optionalStringSliceDefault(kept, keyCapabilities2, []string{}, base, issues)
	out.DefaultSkills, issues = optionalStringList(kept, keyDefaultSkills, base, issues)
	out.PermittedTools, issues = optionalDecoded(kept, keyPermittedTools, base, decodePermittedTools, issues)
	out.OutputContract, issues = optionalEnumField(kept, keyOutputContract, leaf.ParseOutputContract, base, issues)
	out.Hitl, issues = optionalDecoded(kept, keyHitl2, base, decodeRuntimeHitlPolicy, issues)
	out.SessionDelegate, issues = optionalDecoded(kept, keySessionDelegate, base, decodeRuntimeSessionDelegate, issues)
	return issues
}

func decodeRuntimeSettings(
	kept map[string]Value, out *RuntimeBlueprintFrontmatter, base Path, issues []Issue,
) []Issue {
	out.Reflexive, issues = optionalBool(kept, keyReflexive, false, base, issues)
	out.MemoryEnabled, issues = optionalBool(kept, keyMemoryEnabled, false, base, issues)
	out.Deprecated, issues = optionalBool(kept, keyDeprecated, false, base, issues)
	out.RoutingPreferLocal, issues = optionalBoolField(kept, keyRoutingPreferLocal, base, issues)
	iterations := floatBounds{
		minVal: minReflexionIterations, maxVal: maxReflexionIterations, hasMin: true, hasMax: true,
	}
	out.MaxReflexionIterations, issues = optionalFloatDefault(
		kept, keyMaxReflexion, defaultMaxReflexionIterations, iterations, base, issues,
	)
	confidence := floatBounds{minVal: 0, maxVal: maxConfidenceRequired, hasMin: true, hasMax: true}
	out.ConfidenceRequired, issues = optionalFloatField(kept, keyConfidenceRequired, confidence, base, issues)
	return issues
}

// RuntimeHitlRule is one rule that requires a second approval. Unlike the creation rule it requires a reason.
type RuntimeHitlRule struct {
	Tool           string
	CommandPattern Field[string]
	PathPattern    Field[string]
	BranchPattern  Field[string]
	Tables         Field[[]string]
	Reason         string
}

// RuntimeHitlPolicy lists the rules of a blueprint. It is empty when the file lists none.
type RuntimeHitlPolicy struct {
	RequireSecondaryApproval []RuntimeHitlRule
}

func decodeRuntimeHitlPolicy(val Value, base Path) (RuntimeHitlPolicy, error) {
	kept, issues := decodeObjectKeys(val, []string{keyRequireSecondaryApproval}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RuntimeHitlPolicy{}, &ValidationError{Issues: issues}
	}
	out := RuntimeHitlPolicy{RequireSecondaryApproval: []RuntimeHitlRule{}}
	if list, ok := kept[keyRequireSecondaryApproval]; ok {
		out.RequireSecondaryApproval, issues = decodeList(
			list, base.Append(KeySeg(keyRequireSecondaryApproval)), decodeRuntimeHitlRule, issues,
		)
	}
	if len(issues) > 0 {
		return RuntimeHitlPolicy{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRuntimeHitlRule(item Value, base Path) (RuntimeHitlRule, error) {
	known := []string{keyTool, keyCommandPattern, keyPathPattern, keyBranchPattern, keyTables, keyReason}
	kept, issues := decodeObjectKeys(item, known, UnknownKeysStrip, base)
	if item.Kind != KindMap {
		return RuntimeHitlRule{}, &ValidationError{Issues: issues}
	}
	var out RuntimeHitlRule
	tool, issues := requireBounded(kept, keyTool, 1, 0, base, issues)
	if tool != "" {
		canonical := canonicalizeToolName(tool)
		if isCanonicalToolName(canonical) {
			out.Tool = canonical
		} else {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyTool)), Code: IssueCustom, Message: "Tool name must be canonical",
			})
		}
	}
	out.CommandPattern, issues = optionalStringField(kept, keyCommandPattern, base, issues)
	out.PathPattern, issues = optionalStringField(kept, keyPathPattern, base, issues)
	out.BranchPattern, issues = optionalStringField(kept, keyBranchPattern, base, issues)
	out.Tables, issues = optionalStringList(kept, keyTables, base, issues)
	out.Reason, issues = requireBounded(kept, keyReason, 1, 0, base, issues)
	if len(issues) > 0 {
		return RuntimeHitlRule{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// RuntimeSessionDelegate is the session delegation block. The runtime keeps any extra key for the daemon.
type RuntimeSessionDelegate struct {
	Enabled    bool
	Tool       string
	Model      Field[string]
	Gates      Field[[]string]
	LaunchMode Field[string]
	// Extra holds the keys that the schema does not name.
	Extra map[string]Value
}

func decodeRuntimeSessionDelegate(val Value, base Path) (RuntimeSessionDelegate, error) {
	known := []string{keyEnabled, keyTool, keyModel, keyGates, keyLaunchMode}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysPassthrough, base)
	if val.Kind != KindMap {
		return RuntimeSessionDelegate{}, &ValidationError{Issues: issues}
	}
	out := RuntimeSessionDelegate{Extra: map[string]Value{}}
	for key, value := range kept {
		if !slices.Contains(known, key) {
			out.Extra[key] = value
		}
	}
	out.Enabled, issues = optionalBool(kept, keyEnabled, false, base, issues)
	out.Tool, issues = requireBounded(kept, keyTool, 1, 0, base, issues)
	out.Model, issues = optionalBounded(kept, keyModel, 1, 0, base, issues)
	out.Gates, issues = optionalStringList(kept, keyGates, base, issues)
	out.LaunchMode, issues = optionalStringField(kept, keyLaunchMode, base, issues)
	if len(issues) > 0 {
		return RuntimeSessionDelegate{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func blueprintKeys() []string {
	return []string{
		keyAgentRole, keyName, keyModel2, keyModelSize, keyCharacteristics, keyThinking, keyEffort, keyPreferredProv,
		keyCapabilities2, keyDeprecated, keyCreated, keyCreatedBy, keyVersion2, keyDescription, keyRoutingHint,
		keyDefaultSkills, keyOutputContract, keyPermittedTools, keyHitl2, keySessionDelegate,
	}
}

// adaptIssues wraps a decoder that reports issues so it fits the error-returning decoder form.
func adaptIssues[T any](fn func(Value, Path) (T, []Issue)) func(Value, Path) (T, error) {
	return func(val Value, p Path) (T, error) {
		out, issues := fn(val, p)
		if len(issues) > 0 {
			var zero T
			return zero, &ValidationError{Issues: issues}
		}
		return out, nil
	}
}

// decodePermittedTools canonicalizes each tool name and keeps only names that the tool
// vocabularies know. Retired names and case variants fail.
func decodePermittedTools(val Value, base Path) ([]string, error) {
	items, issues := decodeList(val, base, func(item Value, p Path) (string, error) {
		if item.Kind != KindString {
			return "", &ValidationError{Issues: []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedString}}}
		}
		name := canonicalizeToolName(item.Text)
		_, mcpErr := leaf.ParseMCPToolName(name)
		_, toolErr := leaf.ParseToolName(name)
		if mcpErr != nil && toolErr != nil {
			return "", &ValidationError{Issues: []Issue{{
				Path: p, Code: IssueInvalidValue, Message: "unknown tool name " + item.Text,
			}}}
		}
		return name, nil
	}, nil)
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return items, nil
}
