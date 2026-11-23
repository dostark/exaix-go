package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyRunnerKind     = "runner_kind"
	keyPlanContextRef = "plan_context_ref"

	// Patterns.
	planContextRefPattern = `^\.exa/PlanContext/[A-Za-z0-9._-]+\.md$`

	// Other.
	// Request.
	defaultRequestPriority = 5
	maxRequestPriority     = 10
)

// Request holds the frontmatter of a request file.
type Request struct {
	TraceID        string
	AgentRole      string
	RunnerKind     Field[string]
	Status         leaf.RequestStatus
	Priority       int
	CreatedAt      Field[string]
	Tags           []string
	Skills         Field[[]string]
	PlanContextRef Field[string]
}

func registerRequestDecoders(registry map[string]Decoder) {
	registry["request.RequestSchema"] = yamlStructuredDecoder(decodeRequestValue)
	registry["request.PlanContextRefSchema"] = patternDecoder(planContextRefPattern)
}

func decodeRequestValue(val Value, base Path) (Request, error) {
	known := []string{
		keyTraceID, keyAgentRole, keyRunnerKind, keyStatus, keyPriority, keyCreatedAt, keyTags, keySkills,
		keyPlanContextRef,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return Request{}, &ValidationError{Issues: issues}
	}
	var out Request
	out.TraceID, issues = requireUUID(kept, keyTraceID, base, issues)
	out.AgentRole, issues = requireBounded(kept, keyAgentRole, 1, 0, base, issues)
	out.RunnerKind, issues = optionalStringField(kept, keyRunnerKind, base, issues)
	out.Status, issues = requireEnum(kept, keyStatus, leaf.ParseRequestStatus, base, issues)
	out.Priority, issues = optionalIntDefault(
		kept, keyPriority, defaultRequestPriority, rangeInt(0, maxRequestPriority), base, issues,
	)
	out.CreatedAt, issues = optionalDateTime(kept, keyCreatedAt, base, issues)
	out.Tags, issues = optionalStringSliceDefault(kept, keyTags, []string{}, base, issues)
	out.Skills, issues = optionalStringList(kept, keySkills, base, issues)
	out.PlanContextRef, issues = optionalPatternField(kept, keyPlanContextRef, planContextRefPattern, base, issues)
	if len(issues) > 0 {
		return Request{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
