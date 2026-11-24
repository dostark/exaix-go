package schemas

const (
	// Config keys.
	keyMilestoneID       = "milestoneId"
	keyMilestoneType     = "milestoneType"
	keyRequiresAttention = "requiresAttention"
	keyAttentionReason   = "attentionReason"
	keyProgressHint      = "progressHint"
	keyOccurredAt        = "occurredAt"
	keyStepsCompleted    = "stepsCompleted"
	keyStepsTotal        = "stepsTotal"
	keyCurrentStepLabel  = "currentStepLabel"

	// Limits and patterns.
	maxMilestoneSummaryChars = 200
	printableASCIIPattern    = `^[\x20-\x7E]*$`
)

// MilestoneType names a semantic progress milestone event.
type MilestoneType string

// MilestoneType values are the closed set of execution milestones.
const (
	MilestoneFlowStarted              MilestoneType = "flow.started"
	MilestoneFlowStepStarted          MilestoneType = "flow.step.started"
	MilestoneFlowStepCompleted        MilestoneType = "flow.step.completed"
	MilestoneFlowStepReplayed         MilestoneType = "flow.step.replayed"
	MilestoneFlowStepSkipped          MilestoneType = "flow.step.skipped"
	MilestoneLLMCallStarted           MilestoneType = "llm.call.started"
	MilestoneLLMCallCompleted         MilestoneType = "llm.call.completed"
	MilestoneToolCallStarted          MilestoneType = "tool.call.started"
	MilestoneToolCallCompleted        MilestoneType = "tool.call.completed"
	MilestoneContextCompactionApplied MilestoneType = "context.compaction.applied"
	MilestoneApprovalGateEntered      MilestoneType = "approval.gate.entered"
	MilestoneApprovalGateResolved     MilestoneType = "approval.gate.resolved"
	MilestoneChildRunSpawned          MilestoneType = "child_run.spawned"
	MilestoneChildRunCompleted        MilestoneType = "child_run.completed"
	MilestoneResourceLockWaiting      MilestoneType = "resource_lock.waiting"
	MilestoneResourceLockAcquired     MilestoneType = "resource_lock.acquired"
	MilestoneFlowCompleted            MilestoneType = "flow.completed"
	MilestoneFlowFailed               MilestoneType = "flow.failed"
)

// ParseMilestoneType validates a MilestoneType string.
func ParseMilestoneType(raw string) (MilestoneType, error) {
	return parseLocalEnum("milestone type", raw,
		MilestoneFlowStarted, MilestoneFlowStepStarted, MilestoneFlowStepCompleted,
		MilestoneFlowStepReplayed, MilestoneFlowStepSkipped, MilestoneLLMCallStarted,
		MilestoneLLMCallCompleted, MilestoneToolCallStarted, MilestoneToolCallCompleted,
		MilestoneContextCompactionApplied, MilestoneApprovalGateEntered, MilestoneApprovalGateResolved,
		MilestoneChildRunSpawned, MilestoneChildRunCompleted, MilestoneResourceLockWaiting,
		MilestoneResourceLockAcquired, MilestoneFlowCompleted, MilestoneFlowFailed,
	)
}

// MilestoneProgressHint carries optional step-progress metadata for a milestone.
type MilestoneProgressHint struct {
	StepsCompleted   Field[int]
	StepsTotal       Field[int]
	CurrentStepLabel Field[string]
}

// ExecutionMilestone is a semantic progress milestone projected from domain events.
type ExecutionMilestone struct {
	MilestoneID       string
	TraceID           string
	MilestoneType     MilestoneType
	RequiresAttention bool
	AttentionReason   Field[string]
	ProgressHint      Field[MilestoneProgressHint]
	OccurredAt        string
	Summary           string
}

func registerMilestoneEventDecoders(registry map[string]Decoder) {
	registry["milestone_event.ExecutionMilestoneSchema"] = structuredDecoder(decodeExecutionMilestoneValue)
}

func decodeMilestoneProgressHintValue(val Value, base Path) (MilestoneProgressHint, error) {
	known := []string{keyStepsCompleted, keyStepsTotal, keyCurrentStepLabel}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MilestoneProgressHint{}, &ValidationError{Issues: issues}
	}
	var out MilestoneProgressHint
	out.StepsCompleted, issues = optionalIntField(kept, keyStepsCompleted, minInt(0), base, issues)
	out.StepsTotal, issues = optionalIntField(kept, keyStepsTotal, minInt(1), base, issues)
	out.CurrentStepLabel, issues = optionalStringField(kept, keyCurrentStepLabel, base, issues)
	if len(issues) > 0 {
		return MilestoneProgressHint{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeExecutionMilestoneValue(val Value, base Path) (ExecutionMilestone, error) {
	known := []string{
		keyMilestoneID, keyTraceIDCamel, keyMilestoneType, keyRequiresAttention,
		keyAttentionReason, keyProgressHint, keyOccurredAt, keySummary,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ExecutionMilestone{}, &ValidationError{Issues: issues}
	}
	var out ExecutionMilestone
	out.MilestoneID, issues = requireUUID(kept, keyMilestoneID, base, issues)
	out.TraceID, issues = requireBounded(kept, keyTraceIDCamel, 1, 0, base, issues)
	out.MilestoneType, issues = requireEnum(kept, keyMilestoneType, ParseMilestoneType, base, issues)
	out.RequiresAttention, issues = boolDefault(kept, keyRequiresAttention, false, base, issues)
	if ar, ok := kept[keyAttentionReason]; ok {
		s, errs := validatePatternString(ar, printableASCIIPattern, base.Append(KeySeg(keyAttentionReason)))
		if len(errs) > 0 {
			issues = append(issues, errs...)
		} else {
			out.AttentionReason = Set(s)
		}
	}
	out.ProgressHint, issues = optionalDecoded(
		kept, keyProgressHint, base, decodeMilestoneProgressHintValue, issues,
	)
	out.OccurredAt, issues = requireDateTime(kept, keyOccurredAt, base, issues)
	out.Summary, issues = requireBounded(kept, keySummary, 1, maxMilestoneSummaryChars, base, issues)
	if sv, ok := kept[keySummary]; ok && sv.Kind == KindString {
		_, errs := validatePatternString(sv, printableASCIIPattern, base.Append(KeySeg(keySummary)))
		issues = append(issues, errs...)
	}
	if len(issues) > 0 {
		return ExecutionMilestone{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
