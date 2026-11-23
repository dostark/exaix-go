package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyModel2          = "model"
	keyModelSize       = "model_size"
	keyCharacteristics = "characteristics"
	keyPreferredProv   = "preferred_provider"
	keyCapabilities2   = "capabilities"
	keyDeprecated      = "deprecated"
	keyCreated         = "created"
	keyCreatedBy       = "created_by"
	keyVersion2        = "version"
	keyRoutingHint     = "routing_hint"
	keyDefaultSkills   = "default_skills"
	keyHitl2           = "hitl"

	// Defaults.
	defaultBlueprintVersion = "1.0.0"

	// Names.
	blueprintVersionFormat = `^\d+\.\d+\.\d+$`

	// Patterns.
	agentRolePattern      = `^[a-z0-9-]+$`
	blueprintModelPattern = `^[a-z]+:[a-z0-9.:/-]+$`

	// Other.
	// Blueprints.
	maxBlueprintNameLength = 100
)

// BlueprintFrontmatter holds the frontmatter of an agent blueprint file.
type BlueprintFrontmatter struct {
	AgentRole       string
	Name            string
	Model           Field[string]
	ModelSize       Field[ModelSize]
	Characteristics Field[[]string]
	Thinking        Field[ThinkingDeclaration]
	Effort          Field[EffortDeclaration]
	PreferredProv   Field[string]
	Capabilities    []string
	Deprecated      Field[bool]
	Created         string
	CreatedBy       string
	Version         string
	Description     Field[string]
	RoutingHint     Field[string]
	DefaultSkills   Field[[]string]
	OutputContract  Field[leaf.OutputContract]
	PermittedTools  Field[[]string]
	Hitl            Field[HitlPolicy]
	SessionDelegate Field[SessionDelegateConfig]
}

// IsReservedAgentRole reports whether a blueprint may not use agentRole.
func IsReservedAgentRole(agentRole string) bool {
	return agentRole == string(leaf.ActivityActorSystem) || agentRole == string(leaf.TaskTypeTest)
}

func registerBlueprintDecoders(registry map[string]Decoder) {
	registry["blueprint.BlueprintFrontmatterSchema"] = yamlStructuredDecoder(decodeBlueprintFrontmatterValue)
}

func blueprintKeys() []string {
	return []string{
		keyAgentRole, keyName, keyModel2, keyModelSize, keyCharacteristics, keyThinking, keyEffort, keyPreferredProv,
		keyCapabilities2, keyDeprecated, keyCreated, keyCreatedBy, keyVersion2, keyDescription, keyRoutingHint,
		keyDefaultSkills, keyOutputContract, keyPermittedTools, keyHitl2, keySessionDelegate,
	}
}

func decodeBlueprintFrontmatterValue(val Value, base Path) (BlueprintFrontmatter, error) {
	kept, issues := decodeObjectKeys(val, blueprintKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return BlueprintFrontmatter{}, &ValidationError{Issues: issues}
	}
	var out BlueprintFrontmatter
	out.AgentRole, issues = requirePatternString(kept, keyAgentRole, agentRolePattern, base, issues)
	out.Name, issues = requireBounded(kept, keyName, 1, maxBlueprintNameLength, base, issues)
	out.Model, issues = decodeBlueprintModel(kept, base, issues)
	out.ModelSize, issues = optionalEnumField(kept, keyModelSize, ParseModelSize, base, issues)
	out.Characteristics, issues = optionalStringList(kept, keyCharacteristics, base, issues)
	out.Thinking, issues = optionalDecoded(kept, keyThinking, base, adaptIssues(decodeThinkingDeclarationValue), issues)
	out.Effort, issues = optionalEnumField(kept, keyEffort, ParseEffortDeclaration, base, issues)
	out.PreferredProv, issues = optionalStringField(kept, keyPreferredProv, base, issues)
	out.Capabilities, issues = optionalStringSliceDefault(kept, keyCapabilities2, []string{}, base, issues)
	out.Deprecated, issues = optionalBoolField(kept, keyDeprecated, base, issues)
	out.Created, issues = requireDateTime(kept, keyCreated, base, issues)
	out.CreatedBy, issues = requireString(kept, keyCreatedBy, base, issues)
	out.Version, issues = decodeBlueprintVersion(kept, base, issues)
	out.Description, issues = optionalStringField(kept, keyDescription, base, issues)
	out.RoutingHint, issues = optionalStringField(kept, keyRoutingHint, base, issues)
	out.DefaultSkills, issues = optionalStringList(kept, keyDefaultSkills, base, issues)
	out.OutputContract, issues = optionalEnumField(kept, keyOutputContract, leaf.ParseOutputContract, base, issues)
	out.PermittedTools, issues = optionalDecoded(kept, keyPermittedTools, base, decodePermittedTools, issues)
	out.Hitl, issues = optionalDecoded(kept, keyHitl2, base, decodeHitlPolicyValue, issues)
	out.SessionDelegate, issues = optionalDecoded(
		kept, keySessionDelegate, base, decodeSessionDelegateConfigValue, issues,
	)
	if len(issues) > 0 {
		return BlueprintFrontmatter{}, &ValidationError{Issues: issues}
	}
	return out, nil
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

// decodeBlueprintModel reads the optional provider:model string. An empty string means the
// model resolver picks the model, so it counts as absent.
func decodeBlueprintModel(kept map[string]Value, base Path, issues []Issue) (Field[string], []Issue) {
	if v, ok := kept[keyModel2]; ok && v.Kind == KindString && v.Text == "" {
		return Absent[string](), issues
	}
	return optionalPatternField(kept, keyModel2, blueprintModelPattern, base, issues)
}

func decodeBlueprintVersion(kept map[string]Value, base Path, issues []Issue) (string, []Issue) {
	field, next := optionalPatternField(kept, keyVersion2, blueprintVersionFormat, base, issues)
	return ApplyDefault(field, defaultBlueprintVersion), next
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
