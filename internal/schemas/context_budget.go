package schemas

const (
	// Config keys.
	keySegmentID         = "segmentId"
	keyOriginalTokens    = "originalTokens"
	keyResultingTokens   = "resultingTokens"
	keyCreatedAtCamel    = "createdAt"
	keyMaxContextTokens  = "maxContextTokens"
	keyUsedInputTokens   = "usedInputTokens"
	keyBudgetDecisions   = "decisions"
	keyOverflowRecovered = "overflowRecovered"
)

// ContextSegmentKind classifies a prompt segment for context budgeting.
type ContextSegmentKind string

// ContextSegmentKind values are the closed set of context segment kinds.
const (
	ContextSegmentKindSystem             ContextSegmentKind = "system"
	ContextSegmentKindRequest            ContextSegmentKind = "request"
	ContextSegmentKindAcceptanceCriteria ContextSegmentKind = "acceptance_criteria"
	ContextSegmentKindPlanStep           ContextSegmentKind = "plan_step"
	ContextSegmentKindToolResult         ContextSegmentKind = "tool_result"
	ContextSegmentKindPortalKnowledge    ContextSegmentKind = "portal_knowledge"
	ContextSegmentKindReflection         ContextSegmentKind = "reflection"
	ContextSegmentKindSkills             ContextSegmentKind = "skills"
	ContextSegmentKindSummary            ContextSegmentKind = "summary"
)

// ParseContextSegmentKind validates a ContextSegmentKind string.
func ParseContextSegmentKind(raw string) (ContextSegmentKind, error) {
	return parseLocalEnum("context segment kind", raw,
		ContextSegmentKindSystem, ContextSegmentKindRequest, ContextSegmentKindAcceptanceCriteria,
		ContextSegmentKindPlanStep, ContextSegmentKindToolResult, ContextSegmentKindPortalKnowledge,
		ContextSegmentKindReflection, ContextSegmentKindSkills, ContextSegmentKindSummary,
	)
}

// ContextBudgetAction names the budgeting action taken on a segment.
type ContextBudgetAction string

// ContextBudgetAction values are the closed set of context budget actions.
const (
	ContextBudgetActionKeep      ContextBudgetAction = "keep"
	ContextBudgetActionTrim      ContextBudgetAction = "trim"
	ContextBudgetActionSummarize ContextBudgetAction = "summarize"
	ContextBudgetActionDrop      ContextBudgetAction = "drop"
	ContextBudgetActionCompress  ContextBudgetAction = "compress"
)

// ParseContextBudgetAction validates a ContextBudgetAction string.
func ParseContextBudgetAction(raw string) (ContextBudgetAction, error) {
	return parseLocalEnum("context budget action", raw,
		ContextBudgetActionKeep, ContextBudgetActionTrim, ContextBudgetActionSummarize,
		ContextBudgetActionDrop, ContextBudgetActionCompress,
	)
}

// ContextBudgetDecision records one segment budgeting decision.
type ContextBudgetDecision struct {
	SegmentID       string
	Kind            ContextSegmentKind
	Action          ContextBudgetAction
	OriginalTokens  int
	ResultingTokens int
	Reason          string
	// CreatedAt is absent when the document omits the time. The consumer that records the decision supplies
	// the time of recording, so the decoder returns the same value for the same bytes.
	CreatedAt Field[string]
}

// ContextBudgetSnapshot records the full budgeting snapshot for one step.
type ContextBudgetSnapshot struct {
	TraceID           string
	StepID            string
	Model             string
	MaxContextTokens  int
	UsedInputTokens   int
	Decisions         []ContextBudgetDecision
	OverflowRecovered bool
	DurationMs        Field[int]
}

func registerContextBudgetDecoders(registry map[string]Decoder) {
	registry["context_budget.ContextSegmentKindSchema"] = stringEnumDecoder(ParseContextSegmentKind)
	registry["context_budget.ContextBudgetDecisionSchema"] = structuredDecoder(decodeContextBudgetDecisionValue)
	registry["context_budget.ContextBudgetSnapshotSchema"] = structuredDecoder(decodeContextBudgetSnapshotValue)
}

func decodeContextBudgetDecisionValue(val Value, base Path) (ContextBudgetDecision, error) {
	known := []string{
		keySegmentID, keyKind, keyAction, keyOriginalTokens, keyResultingTokens, keyReason, keyCreatedAtCamel,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ContextBudgetDecision{}, &ValidationError{Issues: issues}
	}
	var out ContextBudgetDecision
	out.SegmentID, issues = requireBounded(kept, keySegmentID, 1, 0, base, issues)
	out.Kind, issues = requireEnum(kept, keyKind, ParseContextSegmentKind, base, issues)
	out.Action, issues = requireEnum(kept, keyAction, ParseContextBudgetAction, base, issues)
	out.OriginalTokens, issues = requireIntBounded(kept, keyOriginalTokens, minInt(0), base, issues)
	out.ResultingTokens, issues = requireIntBounded(kept, keyResultingTokens, minInt(0), base, issues)
	out.Reason, issues = requireBounded(kept, keyReason, 1, 0, base, issues)
	out.CreatedAt, issues = optionalDateTime(kept, keyCreatedAtCamel, base, issues)
	if len(issues) > 0 {
		return ContextBudgetDecision{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeContextBudgetSnapshotValue(val Value, base Path) (ContextBudgetSnapshot, error) {
	known := []string{
		keyTraceIDCamel, keyStepIDCamel, keyModel, keyMaxContextTokens, keyUsedInputTokens,
		keyBudgetDecisions, keyOverflowRecovered, keyDurationMs,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ContextBudgetSnapshot{}, &ValidationError{Issues: issues}
	}
	var out ContextBudgetSnapshot
	out.TraceID, issues = requireBounded(kept, keyTraceIDCamel, 1, 0, base, issues)
	out.StepID, issues = requireBounded(kept, keyStepIDCamel, 1, 0, base, issues)
	out.Model, issues = requireBounded(kept, keyModel, 1, 0, base, issues)
	out.MaxContextTokens, issues = requireIntBounded(kept, keyMaxContextTokens, minInt(1), base, issues)
	out.UsedInputTokens, issues = requireIntBounded(kept, keyUsedInputTokens, minInt(0), base, issues)
	out.Decisions = []ContextBudgetDecision{}
	if dv, ok := kept[keyBudgetDecisions]; ok {
		out.Decisions, issues = decodeList(
			dv, base.Append(KeySeg(keyBudgetDecisions)), decodeContextBudgetDecisionValue, issues,
		)
	}
	out.OverflowRecovered, issues = boolDefault(kept, keyOverflowRecovered, false, base, issues)
	out.DurationMs, issues = optionalIntField(kept, keyDurationMs, minInt(0), base, issues)
	if len(issues) > 0 {
		return ContextBudgetSnapshot{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
