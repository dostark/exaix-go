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
