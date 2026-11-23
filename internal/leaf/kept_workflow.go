package leaf

// ExecutionStatus names the kept execution status string.
type ExecutionStatus string

// ExecutionStatus values match the kept reference strings.
const (
	ExecutionStatusPending   ExecutionStatus = "pending"
	ExecutionStatusActive    ExecutionStatus = "active"
	ExecutionStatusRunning   ExecutionStatus = "running"
	ExecutionStatusCompleted ExecutionStatus = "completed"
	ExecutionStatusFailed    ExecutionStatus = "failed"
)

// ParseExecutionStatus validates an ExecutionStatus string.
func ParseExecutionStatus(raw string) (ExecutionStatus, error) {
	return parseEnum("execution status", raw,
		ExecutionStatusPending, ExecutionStatusActive, ExecutionStatusRunning,
		ExecutionStatusCompleted, ExecutionStatusFailed,
	)
}

// ExecutionStrategyName selects the agent execution strategy on a Flow step.
type ExecutionStrategyName string

// ExecutionStrategyName values match the kept reference strings.
const (
	ExecutionStrategyReact       ExecutionStrategyName = "react"
	ExecutionStrategyMCP         ExecutionStrategyName = "mcp"
	ExecutionStrategyCLIDelegate ExecutionStrategyName = "cli_delegate"
)

// ParseExecutionStrategyName validates an ExecutionStrategyName string.
func ParseExecutionStrategyName(raw string) (ExecutionStrategyName, error) {
	return parseEnum("execution strategy name", raw,
		ExecutionStrategyReact, ExecutionStrategyMCP, ExecutionStrategyCLIDelegate,
	)
}

// FlowConsensusMethod selects how a consensus Flow step decides.
type FlowConsensusMethod string

// FlowConsensusMethod values match the kept reference strings.
const (
	FlowConsensusMajority  FlowConsensusMethod = "majority"
	FlowConsensusWeighted  FlowConsensusMethod = "weighted"
	FlowConsensusUnanimous FlowConsensusMethod = "unanimous"
	FlowConsensusJudge     FlowConsensusMethod = "judge"
)

// ParseFlowConsensusMethod validates a FlowConsensusMethod string.
func ParseFlowConsensusMethod(raw string) (FlowConsensusMethod, error) {
	return parseEnum("flow consensus method", raw,
		FlowConsensusMajority, FlowConsensusWeighted, FlowConsensusUnanimous, FlowConsensusJudge,
	)
}

// FlowGateAction names the outcome action of a Flow gate evaluation.
type FlowGateAction string

// FlowGateAction values match the kept reference strings.
const (
	FlowGateActionPassed               FlowGateAction = "passed"
	FlowGateActionRetry                FlowGateAction = "retry"
	FlowGateActionHalted               FlowGateAction = "halted"
	FlowGateActionContinuedWithWarning FlowGateAction = "continued-with-warning"
)

// ParseFlowGateAction validates a FlowGateAction string.
func ParseFlowGateAction(raw string) (FlowGateAction, error) {
	return parseEnum("flow gate action", raw,
		FlowGateActionPassed, FlowGateActionRetry, FlowGateActionHalted, FlowGateActionContinuedWithWarning,
	)
}

// FlowGateOnFail configures the action when a Flow gate fails.
type FlowGateOnFail string

// FlowGateOnFail values match the kept reference strings.
const (
	FlowGateOnFailRetry               FlowGateOnFail = "retry"
	FlowGateOnFailHalt                FlowGateOnFail = "halt"
	FlowGateOnFailContinueWithWarning FlowGateOnFail = "continue-with-warning"
)

// ParseFlowGateOnFail validates a FlowGateOnFail string.
func ParseFlowGateOnFail(raw string) (FlowGateOnFail, error) {
	return parseEnum("flow gate on-fail", raw,
		FlowGateOnFailRetry, FlowGateOnFailHalt, FlowGateOnFailContinueWithWarning,
	)
}

// FlowInputSource identifies where a Flow step reads its input.
type FlowInputSource string

// FlowInputSource values match the kept reference strings.
const (
	FlowInputSourceRequest   FlowInputSource = "request"
	FlowInputSourceStep      FlowInputSource = "step"
	FlowInputSourceAggregate FlowInputSource = "aggregate"
	FlowInputSourceFeedback  FlowInputSource = "feedback"
)

// ParseFlowInputSource validates a FlowInputSource string.
func ParseFlowInputSource(raw string) (FlowInputSource, error) {
	return parseEnum("flow input source", raw,
		FlowInputSourceRequest, FlowInputSourceStep, FlowInputSourceAggregate, FlowInputSourceFeedback,
	)
}

// FlowOutputFormat selects how Flow outputs are combined.
type FlowOutputFormat string

// FlowOutputFormat values match the kept reference strings.
const (
	FlowOutputFormatMarkdown FlowOutputFormat = "markdown"
	FlowOutputFormatJSON     FlowOutputFormat = "json"
	FlowOutputFormatConcat   FlowOutputFormat = "concat"
)

// ParseFlowOutputFormat validates a FlowOutputFormat string.
func ParseFlowOutputFormat(raw string) (FlowOutputFormat, error) {
	return parseEnum("flow output format", raw,
		FlowOutputFormatMarkdown, FlowOutputFormatJSON, FlowOutputFormatConcat,
	)
}

// FlowStepExecutionMode selects declared or dynamic step execution.
type FlowStepExecutionMode string

// FlowStepExecutionMode values match the kept reference strings.
const (
	FlowStepExecutionDeclared FlowStepExecutionMode = "declared"
	FlowStepExecutionDynamic  FlowStepExecutionMode = "dynamic"
)

// ParseFlowStepExecutionMode validates a FlowStepExecutionMode string.
func ParseFlowStepExecutionMode(raw string) (FlowStepExecutionMode, error) {
	return parseEnum("flow step execution mode", raw, FlowStepExecutionDeclared, FlowStepExecutionDynamic)
}

// FlowStepOnErrorAction configures how a Flow handles a step error.
type FlowStepOnErrorAction string

// FlowStepOnErrorAction values match the kept reference strings.
const (
	FlowStepOnErrorRetry      FlowStepOnErrorAction = "retry"
	FlowStepOnErrorFallback   FlowStepOnErrorAction = "fallback"
	FlowStepOnErrorCompensate FlowStepOnErrorAction = "compensate"
	FlowStepOnErrorAbort      FlowStepOnErrorAction = "abort"
)

// ParseFlowStepOnErrorAction validates a FlowStepOnErrorAction string.
func ParseFlowStepOnErrorAction(raw string) (FlowStepOnErrorAction, error) {
	return parseEnum("flow step on-error action", raw,
		FlowStepOnErrorRetry, FlowStepOnErrorFallback, FlowStepOnErrorCompensate, FlowStepOnErrorAbort,
	)
}

// FlowStepSkipCode records why a Flow step was skipped.
type FlowStepSkipCode string

// FlowStepSkipCode values match the kept reference strings.
const (
	FlowStepSkipCondition      FlowStepSkipCode = "condition"
	FlowStepSkipBranchNotTaken FlowStepSkipCode = "branch_not_taken"
)

// ParseFlowStepSkipCode validates a FlowStepSkipCode string.
func ParseFlowStepSkipCode(raw string) (FlowStepSkipCode, error) {
	return parseEnum("flow step skip code", raw, FlowStepSkipCondition, FlowStepSkipBranchNotTaken)
}

// FlowStepType names the kind of a declared Flow step.
type FlowStepType string

// FlowStepType values match the kept reference strings.
const (
	FlowStepTypeAgent                FlowStepType = "agent"
	FlowStepTypeGate                 FlowStepType = "gate"
	FlowStepTypeBranch               FlowStepType = "branch"
	FlowStepTypeConsensus            FlowStepType = "consensus"
	FlowStepTypeVotingGroup          FlowStepType = "voting_group"
	FlowStepTypeSessionDelegateCycle FlowStepType = "session_delegate_cycle"
)

// ParseFlowStepType validates a FlowStepType string.
func ParseFlowStepType(raw string) (FlowStepType, error) {
	return parseEnum("flow step type", raw,
		FlowStepTypeAgent, FlowStepTypeGate, FlowStepTypeBranch,
		FlowStepTypeConsensus, FlowStepTypeVotingGroup, FlowStepTypeSessionDelegateCycle,
	)
}

// GeneralStatus names the kept general status vocabulary.
type GeneralStatus string

// GeneralStatus values match the kept reference strings.
const (
	GeneralStatusUnknown       GeneralStatus = "unknown"
	GeneralStatusActive        GeneralStatus = "active"
	GeneralStatusDelete        GeneralStatus = "delete"
	GeneralStatusInactive      GeneralStatus = "inactive"
	GeneralStatusBroken        GeneralStatus = "broken"
	GeneralStatusPending       GeneralStatus = "pending"
	GeneralStatusCompleted     GeneralStatus = "completed"
	GeneralStatusFailed        GeneralStatus = "failed"
	GeneralStatusConfirmed     GeneralStatus = "confirmed"
	GeneralStatusCancelled     GeneralStatus = "cancelled"
	GeneralStatusDraft         GeneralStatus = "draft"
	GeneralStatusDeprecated    GeneralStatus = "deprecated"
	GeneralStatusPassed        GeneralStatus = "passed"
	GeneralStatusRunning       GeneralStatus = "running"
	GeneralStatusSkipped       GeneralStatus = "skipped"
	GeneralStatusStopped       GeneralStatus = "stopped"
	GeneralStatusReview        GeneralStatus = "review"
	GeneralStatusApproved      GeneralStatus = "approved"
	GeneralStatusRejected      GeneralStatus = "rejected"
	GeneralStatusNeedsRevision GeneralStatus = "needs_revision"
	GeneralStatusError         GeneralStatus = "error"
	GeneralStatusInProgress    GeneralStatus = "in_progress"
	GeneralStatusPlanned       GeneralStatus = "planned"
)

// ParseGeneralStatus validates a GeneralStatus string.
func ParseGeneralStatus(raw string) (GeneralStatus, error) {
	return parseEnum("general status", raw,
		GeneralStatusUnknown, GeneralStatusActive, GeneralStatusDelete, GeneralStatusInactive,
		GeneralStatusBroken, GeneralStatusPending, GeneralStatusCompleted, GeneralStatusFailed,
		GeneralStatusConfirmed, GeneralStatusCancelled, GeneralStatusDraft, GeneralStatusDeprecated,
		GeneralStatusPassed, GeneralStatusRunning, GeneralStatusSkipped, GeneralStatusStopped,
		GeneralStatusReview, GeneralStatusApproved, GeneralStatusRejected, GeneralStatusNeedsRevision,
		GeneralStatusError, GeneralStatusInProgress, GeneralStatusPlanned,
	)
}

// LearningCategory classifies a stored memory learning entry.
type LearningCategory string

// LearningCategory values match the kept reference strings.
const (
	LearningCategoryPattern         LearningCategory = "pattern"
	LearningCategoryAntiPattern     LearningCategory = "anti-pattern"
	LearningCategoryDecision        LearningCategory = "decision"
	LearningCategoryInsight         LearningCategory = "insight"
	LearningCategoryTroubleshooting LearningCategory = "troubleshooting"
)

// ParseLearningCategory validates a LearningCategory string.
func ParseLearningCategory(raw string) (LearningCategory, error) {
	return parseEnum("learning category", raw,
		LearningCategoryPattern, LearningCategoryAntiPattern, LearningCategoryDecision,
		LearningCategoryInsight, LearningCategoryTroubleshooting,
	)
}

// MemoryBankSource identifies the origin of a memory entry.
type MemoryBankSource string

// MemoryBankSource values match the kept reference strings.
const (
	MemorySourceExecution MemoryBankSource = "execution"
	MemorySourceUser      MemoryBankSource = "user"
	MemorySourceAgent     MemoryBankSource = "agent"
	MemorySourceLearned   MemoryBankSource = "learned"
	MemorySourceCore      MemoryBankSource = "core"
	MemorySourceProject   MemoryBankSource = "project"
	MemorySourceFile      MemoryBankSource = "file"
	MemorySourceDatabase  MemoryBankSource = "database"
	MemorySourceLLM       MemoryBankSource = "llm"
)

// ParseMemoryBankSource validates a MemoryBankSource string.
func ParseMemoryBankSource(raw string) (MemoryBankSource, error) {
	return parseEnum("memory bank source", raw,
		MemorySourceExecution, MemorySourceUser, MemorySourceAgent, MemorySourceLearned,
		MemorySourceCore, MemorySourceProject, MemorySourceFile, MemorySourceDatabase, MemorySourceLLM,
	)
}

// MemoryOperation names a mutation verb on a memory bank entry.
type MemoryOperation string

// MemoryOperation values match the kept reference strings.
const (
	MemoryOpAdd       MemoryOperation = "add"
	MemoryOpUpdate    MemoryOperation = "update"
	MemoryOpPromote   MemoryOperation = "promote"
	MemoryOpDemote    MemoryOperation = "demote"
	MemoryOpArchive   MemoryOperation = "archive"
	MemoryOpDelete    MemoryOperation = "delete"
	MemoryOpSupersede MemoryOperation = "supersede"
)

// ParseMemoryOperation validates a MemoryOperation string.
func ParseMemoryOperation(raw string) (MemoryOperation, error) {
	return parseEnum("memory operation", raw,
		MemoryOpAdd, MemoryOpUpdate, MemoryOpPromote, MemoryOpDemote,
		MemoryOpArchive, MemoryOpDelete, MemoryOpSupersede,
	)
}

// MemoryReferenceType classifies a linked memory reference.
type MemoryReferenceType string

// MemoryReferenceType values match the kept reference strings.
const (
	MemoryRefFile      MemoryReferenceType = "file"
	MemoryRefAPI       MemoryReferenceType = "api"
	MemoryRefDoc       MemoryReferenceType = "doc"
	MemoryRefURL       MemoryReferenceType = "url"
	MemoryRefExecution MemoryReferenceType = "execution"
)

// ParseMemoryReferenceType validates a MemoryReferenceType string.
func ParseMemoryReferenceType(raw string) (MemoryReferenceType, error) {
	return parseEnum("memory reference type", raw,
		MemoryRefFile, MemoryRefAPI, MemoryRefDoc, MemoryRefURL, MemoryRefExecution,
	)
}

// MemoryScope names the visibility scope of a memory entry.
type MemoryScope string

// MemoryScope values match the kept reference strings.
const (
	MemoryScopeGlobal  MemoryScope = "global"
	MemoryScopeProject MemoryScope = "project"
	MemoryScopeSession MemoryScope = "session"
)

// ParseMemoryScope validates a MemoryScope string.
func ParseMemoryScope(raw string) (MemoryScope, error) {
	return parseEnum("memory scope", raw, MemoryScopeGlobal, MemoryScopeProject, MemoryScopeSession)
}

// MemoryStatus names the lifecycle status of a memory entry.
type MemoryStatus string

// MemoryStatus values match the kept reference strings.
const (
	MemoryStatusPending    MemoryStatus = "pending"
	MemoryStatusApproved   MemoryStatus = "approved"
	MemoryStatusRejected   MemoryStatus = "rejected"
	MemoryStatusArchived   MemoryStatus = "archived"
	MemoryStatusSuperseded MemoryStatus = "superseded"
	MemoryStatusDeleted    MemoryStatus = "deleted"
)

// ParseMemoryStatus validates a MemoryStatus string.
func ParseMemoryStatus(raw string) (MemoryStatus, error) {
	return parseEnum("memory status", raw,
		MemoryStatusPending, MemoryStatusApproved, MemoryStatusRejected,
		MemoryStatusArchived, MemoryStatusSuperseded, MemoryStatusDeleted,
	)
}

// PlanStatus names the kept plan document status string.
type PlanStatus string

// PlanStatus values match the kept reference strings.
const (
	PlanStatusReview           PlanStatus = "review"
	PlanStatusApproved         PlanStatus = "approved"
	PlanStatusActive           PlanStatus = "active"
	PlanStatusCompleted        PlanStatus = "completed"
	PlanStatusFailed           PlanStatus = "failed"
	PlanStatusError            PlanStatus = "error"
	PlanStatusRejected         PlanStatus = "rejected"
	PlanStatusNeedsRevision    PlanStatus = "needs_revision"
	PlanStatusPending          PlanStatus = "pending"
	PlanStatusAmendmentPending PlanStatus = "amendment_pending"
)

// ParsePlanStatus validates a PlanStatus string.
func ParsePlanStatus(raw string) (PlanStatus, error) {
	return parseEnum("plan status", raw,
		PlanStatusReview, PlanStatusApproved, PlanStatusActive, PlanStatusCompleted, PlanStatusFailed,
		PlanStatusError, PlanStatusRejected, PlanStatusNeedsRevision, PlanStatusPending, PlanStatusAmendmentPending,
	)
}

// RequestStatus names the kept request file status string.
type RequestStatus string

// RequestStatus values match the kept reference strings.
const (
	RequestStatusPending            RequestStatus = "pending"
	RequestStatusPlanned            RequestStatus = "planned"
	RequestStatusInProgress         RequestStatus = "in_progress"
	RequestStatusCompleted          RequestStatus = "completed"
	RequestStatusFailed             RequestStatus = "failed"
	RequestStatusCancelled          RequestStatus = "cancelled"
	RequestStatusNeedsClarification RequestStatus = "needs_clarification"
	RequestStatusRefining           RequestStatus = "refining"
	RequestStatusEnriching          RequestStatus = "enriching"
	RequestStatusAnalyzing          RequestStatus = "analyzing"
)

// ParseRequestStatus validates a RequestStatus string.
func ParseRequestStatus(raw string) (RequestStatus, error) {
	return parseEnum("request status", raw,
		RequestStatusPending, RequestStatusPlanned, RequestStatusInProgress, RequestStatusCompleted,
		RequestStatusFailed, RequestStatusCancelled, RequestStatusNeedsClarification,
		RequestStatusRefining, RequestStatusEnriching, RequestStatusAnalyzing,
	)
}

// ReviewSource identifies whether a review came from a user or automation.
type ReviewSource string

// ReviewSource values match the kept reference strings.
const (
	ReviewSourceUser ReviewSource = "user"
	ReviewSourceAuto ReviewSource = "auto"
)

// ParseReviewSource validates a ReviewSource string.
func ParseReviewSource(raw string) (ReviewSource, error) {
	return parseEnum("review source", raw, ReviewSourceUser, ReviewSourceAuto)
}

// SkillMatchSource records how a skill was selected for a run.
type SkillMatchSource string

// SkillMatchSource values match the kept reference strings.
const (
	SkillMatchMatched    SkillMatchSource = "matched"
	SkillMatchDefault    SkillMatchSource = "default"
	SkillMatchPinned     SkillMatchSource = "pinned"
	SkillMatchPlanPinned SkillMatchSource = "plan_pinned"
)

// ParseSkillMatchSource validates a SkillMatchSource string.
func ParseSkillMatchSource(raw string) (SkillMatchSource, error) {
	return parseEnum("skill match source", raw,
		SkillMatchMatched, SkillMatchDefault, SkillMatchPinned, SkillMatchPlanPinned,
	)
}

// SkillRenderMode selects how skill text renders into a prompt.
type SkillRenderMode string

// SkillRenderMode values match the kept reference strings.
const (
	SkillRenderModeFull    SkillRenderMode = "full"
	SkillRenderModeTrimmed SkillRenderMode = "trimmed"
)

// ParseSkillRenderMode validates a SkillRenderMode string.
func ParseSkillRenderMode(raw string) (SkillRenderMode, error) {
	return parseEnum("skill render mode", raw, SkillRenderModeFull, SkillRenderModeTrimmed)
}

// SkillRenderOutcome reports how a skill rendered under a prompt budget.
type SkillRenderOutcome string

// SkillRenderOutcome values match the kept reference strings.
const (
	SkillRenderOutcomeFull     SkillRenderOutcome = "full"
	SkillRenderOutcomeTrimmed  SkillRenderOutcome = "trimmed"
	SkillRenderOutcomeCritical SkillRenderOutcome = "critical"
)

// ParseSkillRenderOutcome validates a SkillRenderOutcome string.
func ParseSkillRenderOutcome(raw string) (SkillRenderOutcome, error) {
	return parseEnum("skill render outcome", raw,
		SkillRenderOutcomeFull, SkillRenderOutcomeTrimmed, SkillRenderOutcomeCritical,
	)
}

// SkillRootKind identifies the storage root of a skill file.
type SkillRootKind string

// SkillRootKind values match the kept reference strings.
const (
	SkillRootBlueprint   SkillRootKind = "blueprint"
	SkillRootLearned     SkillRootKind = "learned"
	SkillRootProject     SkillRootKind = "project"
	SkillRootDogfood     SkillRootKind = "dogfood"
	SkillRootEvalOverlay SkillRootKind = "eval-overlay"
)

// ParseSkillRootKind validates a SkillRootKind string.
func ParseSkillRootKind(raw string) (SkillRootKind, error) {
	return parseEnum("skill root kind", raw,
		SkillRootBlueprint, SkillRootLearned, SkillRootProject, SkillRootDogfood, SkillRootEvalOverlay,
	)
}

// SkillStatus names the lifecycle status of a skill definition.
type SkillStatus string

// SkillStatus values match the kept reference strings.
const (
	SkillStatusDraft      SkillStatus = "draft"
	SkillStatusActive     SkillStatus = "active"
	SkillStatusDeprecated SkillStatus = "deprecated"
)

// ParseSkillStatus validates a SkillStatus string.
func ParseSkillStatus(raw string) (SkillStatus, error) {
	return parseEnum("skill status", raw, SkillStatusDraft, SkillStatusActive, SkillStatusDeprecated)
}

// StepAttemptClass classifies why a Flow step attempt ran.
type StepAttemptClass string

// StepAttemptClass values match the kept reference strings.
const (
	StepAttemptInitial StepAttemptClass = "initial"
	StepAttemptRetry   StepAttemptClass = "retry"
	StepAttemptResume  StepAttemptClass = "resume"
	StepAttemptReplay  StepAttemptClass = "replay"
)

// ParseStepAttemptClass validates a StepAttemptClass string.
func ParseStepAttemptClass(raw string) (StepAttemptClass, error) {
	return parseEnum("step attempt class", raw,
		StepAttemptInitial, StepAttemptRetry, StepAttemptResume, StepAttemptReplay,
	)
}

// StepExecutionDisposition records how a Flow step reached its result.
type StepExecutionDisposition string

// StepExecutionDisposition values match the kept reference strings.
const (
	StepDispositionExecuted       StepExecutionDisposition = "executed"
	StepDispositionReplayed       StepExecutionDisposition = "replayed"
	StepDispositionSkippedByReuse StepExecutionDisposition = "skipped_by_reuse"
	StepDispositionInvalidated    StepExecutionDisposition = "invalidated"
)

// ParseStepExecutionDisposition validates a StepExecutionDisposition string.
func ParseStepExecutionDisposition(raw string) (StepExecutionDisposition, error) {
	return parseEnum("step execution disposition", raw,
		StepDispositionExecuted, StepDispositionReplayed,
		StepDispositionSkippedByReuse, StepDispositionInvalidated,
	)
}

// StepSideEffectClass classifies the side effects a Flow step may perform.
type StepSideEffectClass string

// StepSideEffectClass values match the kept reference strings.
const (
	StepSideEffectNone  StepSideEffectClass = "none"
	StepSideEffectLLM   StepSideEffectClass = "llm"
	StepSideEffectTool  StepSideEffectClass = "tool"
	StepSideEffectGit   StepSideEffectClass = "git"
	StepSideEffectMixed StepSideEffectClass = "mixed"
)

// ParseStepSideEffectClass validates a StepSideEffectClass string.
func ParseStepSideEffectClass(raw string) (StepSideEffectClass, error) {
	return parseEnum("step side-effect class", raw,
		StepSideEffectNone, StepSideEffectLLM, StepSideEffectTool, StepSideEffectGit, StepSideEffectMixed,
	)
}
