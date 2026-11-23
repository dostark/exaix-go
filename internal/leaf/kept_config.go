package leaf

// ActivityActor identifies whether a human or system initiated an activity.
type ActivityActor string

// ActivityActor values match the kept reference strings.
const (
	ActivityActorHuman  ActivityActor = "human"
	ActivityActorSystem ActivityActor = "system"
)

// ParseActivityActor validates an ActivityActor string.
func ParseActivityActor(raw string) (ActivityActor, error) {
	return parseEnum("activity actor", raw, ActivityActorHuman, ActivityActorSystem)
}

// AnalysisMode selects how request analysis executes.
type AnalysisMode string

// AnalysisMode values match the kept reference strings.
const (
	AnalysisModeHeuristic AnalysisMode = "heuristic"
	AnalysisModeLLM       AnalysisMode = "llm"
	AnalysisModeHybrid    AnalysisMode = "hybrid"
)

// ParseAnalysisMode validates an AnalysisMode string.
func ParseAnalysisMode(raw string) (AnalysisMode, error) {
	return parseEnum("analysis mode", raw, AnalysisModeHeuristic, AnalysisModeLLM, AnalysisModeHybrid)
}

// ConfidenceAssessmentLevel classifies confidence in an assessment.
type ConfidenceAssessmentLevel string

// ConfidenceAssessmentLevel values match the kept reference strings.
const (
	ConfidenceVeryLow  ConfidenceAssessmentLevel = "very_low"
	ConfidenceLow      ConfidenceAssessmentLevel = "low"
	ConfidenceMedium   ConfidenceAssessmentLevel = "medium"
	ConfidenceHigh     ConfidenceAssessmentLevel = "high"
	ConfidenceVeryHigh ConfidenceAssessmentLevel = "very_high"
)

// ParseConfidenceAssessmentLevel validates a ConfidenceAssessmentLevel string.
func ParseConfidenceAssessmentLevel(raw string) (ConfidenceAssessmentLevel, error) {
	return parseEnum("confidence assessment level", raw,
		ConfidenceVeryLow, ConfidenceLow, ConfidenceMedium, ConfidenceHigh, ConfidenceVeryHigh,
	)
}

// DataFormat names a supported serialization format.
type DataFormat string

// DataFormat values match the kept reference strings.
const (
	DataFormatJSON     DataFormat = "json"
	DataFormatYAML     DataFormat = "yaml"
	DataFormatTOML     DataFormat = "toml"
	DataFormatMarkdown DataFormat = "markdown"
	DataFormatText     DataFormat = "text"
)

// ParseDataFormat validates a DataFormat string.
func ParseDataFormat(raw string) (DataFormat, error) {
	return parseEnum("data format", raw,
		DataFormatJSON, DataFormatYAML, DataFormatTOML, DataFormatMarkdown, DataFormatText,
	)
}

// LogLevel names a logging severity threshold.
type LogLevel string

// LogLevel values match the kept reference strings.
const (
	LogLevelDebug LogLevel = "debug"
	LogLevelInfo  LogLevel = "info"
	LogLevelWarn  LogLevel = "warn"
	LogLevelError LogLevel = "error"
	LogLevelFatal LogLevel = "fatal"
)

// ParseLogLevel validates a LogLevel string.
func ParseLogLevel(raw string) (LogLevel, error) {
	return parseEnum("log level", raw, LogLevelDebug, LogLevelInfo, LogLevelWarn, LogLevelError, LogLevelFatal)
}

// MockStrategy selects how the mock AI provider responds.
type MockStrategy string

// MockStrategy values match the kept reference strings.
const (
	MockStrategyRecorded MockStrategy = "recorded"
	MockStrategyScripted MockStrategy = "scripted"
	MockStrategyPattern  MockStrategy = "pattern"
	MockStrategyFailing  MockStrategy = "failing"
	MockStrategySlow     MockStrategy = "slow"
)

// ParseMockStrategy validates a MockStrategy string.
func ParseMockStrategy(raw string) (MockStrategy, error) {
	return parseEnum("mock strategy", raw,
		MockStrategyRecorded, MockStrategyScripted, MockStrategyPattern, MockStrategyFailing, MockStrategySlow,
	)
}

// OutputContract names the expected output contract of a Blueprint or Flow step.
type OutputContract string

// OutputContract values match the kept reference strings.
const (
	OutputContractPlan        OutputContract = "plan"
	OutputContractAnalysis    OutputContract = "analysis"
	OutputContractSecurity    OutputContract = "security"
	OutputContractQA          OutputContract = "qa"
	OutputContractPerformance OutputContract = "performance"
	OutputContractVerdict     OutputContract = "verdict"
)

// ParseOutputContract validates an OutputContract string.
func ParseOutputContract(raw string) (OutputContract, error) {
	return parseEnum("output contract", raw,
		OutputContractPlan, OutputContractAnalysis, OutputContractSecurity,
		OutputContractQA, OutputContractPerformance, OutputContractVerdict,
	)
}

// PermissionAction names a permission verb on a portal resource.
type PermissionAction string

// PermissionAction values match the kept reference strings.
const (
	PermissionActionRead    PermissionAction = "read"
	PermissionActionWrite   PermissionAction = "write"
	PermissionActionExecute PermissionAction = "execute"
	PermissionActionDelete  PermissionAction = "delete"
)

// ParsePermissionAction validates a PermissionAction string.
func ParsePermissionAction(raw string) (PermissionAction, error) {
	return parseEnum("permission action", raw,
		PermissionActionRead, PermissionActionWrite, PermissionActionExecute, PermissionActionDelete,
	)
}

// PortalAnalysisMode selects the depth of portal indexing.
type PortalAnalysisMode string

// PortalAnalysisMode values match the kept reference strings.
const (
	PortalAnalysisQuick    PortalAnalysisMode = "quick"
	PortalAnalysisStandard PortalAnalysisMode = "standard"
	PortalAnalysisDeep     PortalAnalysisMode = "deep"
)

// ParsePortalAnalysisMode validates a PortalAnalysisMode string.
func ParsePortalAnalysisMode(raw string) (PortalAnalysisMode, error) {
	return parseEnum("portal analysis mode", raw,
		PortalAnalysisQuick, PortalAnalysisStandard, PortalAnalysisDeep,
	)
}

// PortalExecutionStrategy selects how a portal isolates Git work.
type PortalExecutionStrategy string

// PortalExecutionStrategy values match the kept reference strings.
const (
	PortalExecutionBranch   PortalExecutionStrategy = "branch"
	PortalExecutionWorktree PortalExecutionStrategy = "worktree"
)

// ParsePortalExecutionStrategy validates a PortalExecutionStrategy string.
func ParsePortalExecutionStrategy(raw string) (PortalExecutionStrategy, error) {
	return parseEnum("portal execution strategy", raw, PortalExecutionBranch, PortalExecutionWorktree)
}

// PortalKnowledgeInclusion selects how portal knowledge enters agent prompts.
type PortalKnowledgeInclusion string

// PortalKnowledgeInclusion values match the kept reference strings.
const (
	PortalKnowledgeSummary  PortalKnowledgeInclusion = "summary"
	PortalKnowledgeAdaptive PortalKnowledgeInclusion = "adaptive"
)

// ParsePortalKnowledgeInclusion validates a PortalKnowledgeInclusion string.
func ParsePortalKnowledgeInclusion(raw string) (PortalKnowledgeInclusion, error) {
	return parseEnum("portal knowledge inclusion", raw, PortalKnowledgeSummary, PortalKnowledgeAdaptive)
}

// PortalOperation names a governed operation against a portal.
type PortalOperation string

// PortalOperation values match the kept reference strings.
const (
	PortalOperationRead  PortalOperation = "read"
	PortalOperationWrite PortalOperation = "write"
	PortalOperationGit   PortalOperation = "git"
)

// ParsePortalOperation validates a PortalOperation string.
func ParsePortalOperation(raw string) (PortalOperation, error) {
	return parseEnum("portal operation", raw, PortalOperationRead, PortalOperationWrite, PortalOperationGit)
}

// ProviderCostTier classifies an AI provider's pricing tier.
type ProviderCostTier string

// ProviderCostTier values match the kept reference strings.
const (
	ProviderCostFree     ProviderCostTier = "free"
	ProviderCostFreemium ProviderCostTier = "freemium"
	ProviderCostPaid     ProviderCostTier = "paid"
	ProviderCostLocal    ProviderCostTier = "local"
)

// ParseProviderCostTier validates a ProviderCostTier string.
func ParseProviderCostTier(raw string) (ProviderCostTier, error) {
	return parseEnum("provider cost tier", raw,
		ProviderCostFree, ProviderCostFreemium, ProviderCostPaid, ProviderCostLocal,
	)
}

// ProviderType identifies a configured AI provider.
type ProviderType string

// ProviderType values match the kept reference strings.
const (
	ProviderOllama      ProviderType = "ollama"
	ProviderAnthropic   ProviderType = "anthropic"
	ProviderOpenAI      ProviderType = "openai"
	ProviderGoogle      ProviderType = "google"
	ProviderVertex      ProviderType = "vertex-ai"
	ProviderOpenRouter  ProviderType = "openrouter"
	ProviderMock        ProviderType = "mock"
	ProviderLlamaCpp    ProviderType = "llamacpp"
	ProviderClaudeCLI   ProviderType = "claude-cli"
	ProviderOpenCodeCLI ProviderType = "opencode-cli"
	ProviderCodexCLI    ProviderType = "codex-cli"
	ProviderOpenAIChat  ProviderType = "openai-chat"
)

// ParseProviderType validates a ProviderType string.
func ParseProviderType(raw string) (ProviderType, error) {
	return parseEnum("provider type", raw,
		ProviderOllama, ProviderAnthropic, ProviderOpenAI, ProviderGoogle,
		ProviderVertex, ProviderOpenRouter, ProviderMock, ProviderLlamaCpp,
		ProviderClaudeCLI, ProviderOpenCodeCLI, ProviderCodexCLI, ProviderOpenAIChat,
	)
}

// QualityGateMode selects how request quality assessment runs.
type QualityGateMode string

// QualityGateMode values match the kept reference strings.
const (
	QualityGateHeuristic QualityGateMode = "heuristic"
	QualityGateLLM       QualityGateMode = "llm"
	QualityGateHybrid    QualityGateMode = "hybrid"
)

// ParseQualityGateMode validates a QualityGateMode string.
func ParseQualityGateMode(raw string) (QualityGateMode, error) {
	return parseEnum("quality gate mode", raw, QualityGateHeuristic, QualityGateLLM, QualityGateHybrid)
}

// SecurityMode names the execution security mode.
type SecurityMode string

// SecurityMode values match the kept reference strings.
const (
	SecurityModeSandboxed SecurityMode = "sandboxed"
	SecurityModeHybrid    SecurityMode = "hybrid"
)

// ParseSecurityMode validates a SecurityMode string.
func ParseSecurityMode(raw string) (SecurityMode, error) {
	return parseEnum("security mode", raw, SecurityModeSandboxed, SecurityModeHybrid)
}

// Severity classifies a validation finding severity.
type Severity string

// Severity values match the kept reference strings.
const (
	SeverityError Severity = "error"
	SeverityWarn  Severity = "warn"
)

// ParseSeverity validates a Severity string.
func ParseSeverity(raw string) (Severity, error) {
	return parseEnum("severity", raw, SeverityError, SeverityWarn)
}

// SqliteJournalMode names a SQLite journal mode setting.
type SqliteJournalMode string

// SqliteJournalMode values match the kept reference strings.
const (
	SqliteJournalDelete   SqliteJournalMode = "delete"
	SqliteJournalTruncate SqliteJournalMode = "truncate"
	SqliteJournalPersist  SqliteJournalMode = "persist"
	SqliteJournalMemory   SqliteJournalMode = "memory"
	SqliteJournalWAL      SqliteJournalMode = "WAL"
	SqliteJournalOff      SqliteJournalMode = "off"
)

// ParseSqliteJournalMode validates a SqliteJournalMode string.
func ParseSqliteJournalMode(raw string) (SqliteJournalMode, error) {
	return parseEnum("sqlite journal mode", raw,
		SqliteJournalDelete, SqliteJournalTruncate, SqliteJournalPersist,
		SqliteJournalMemory, SqliteJournalWAL, SqliteJournalOff,
	)
}

// TaskComplexity classifies the estimated complexity of a task.
type TaskComplexity string

// TaskComplexity values match the kept reference strings.
const (
	TaskComplexitySimple  TaskComplexity = "simple"
	TaskComplexityMedium  TaskComplexity = "medium"
	TaskComplexityComplex TaskComplexity = "complex"
	TaskComplexityEpic    TaskComplexity = "epic"
)

// ParseTaskComplexity validates a TaskComplexity string.
func ParseTaskComplexity(raw string) (TaskComplexity, error) {
	return parseEnum("task complexity", raw,
		TaskComplexitySimple, TaskComplexityMedium, TaskComplexityComplex, TaskComplexityEpic,
	)
}

// TaskType classifies the category of a software request.
type TaskType string

// TaskType values match the kept reference strings.
const (
	TaskTypeTest     TaskType = "test"
	TaskTypeBugfix   TaskType = "bugfix"
	TaskTypeFeature  TaskType = "feature"
	TaskTypeRefactor TaskType = "refactor"
	TaskTypeDocs     TaskType = "docs"
	TaskTypeAnalysis TaskType = "analysis"
	TaskTypeInfra    TaskType = "infra"
	TaskTypeSecurity TaskType = "security"
	TaskTypeCommit   TaskType = "commit"
	TaskTypeUnknown  TaskType = "unknown"
)

// ParseTaskType validates a TaskType string.
func ParseTaskType(raw string) (TaskType, error) {
	return parseEnum("task type", raw,
		TaskTypeTest, TaskTypeBugfix, TaskTypeFeature, TaskTypeRefactor, TaskTypeDocs,
		TaskTypeAnalysis, TaskTypeInfra, TaskTypeSecurity, TaskTypeCommit, TaskTypeUnknown,
	)
}

// TokenizerBackend selects how prompt tokens are counted.
type TokenizerBackend string

// TokenizerBackend values match the kept reference strings.
const (
	TokenizerAuto  TokenizerBackend = "auto"
	TokenizerLocal TokenizerBackend = "local"
	TokenizerAPI   TokenizerBackend = "api"
)

// ParseTokenizerBackend validates a TokenizerBackend string.
func ParseTokenizerBackend(raw string) (TokenizerBackend, error) {
	return parseEnum("tokenizer backend", raw, TokenizerAuto, TokenizerLocal, TokenizerAPI)
}

// ToolsRoundLoop identifies which agent loop applies a tools-round policy.
type ToolsRoundLoop string

// ToolsRoundLoop values match the kept reference strings.
const (
	ToolsRoundLoopPlanning ToolsRoundLoop = "planning"
	ToolsRoundLoopReact    ToolsRoundLoop = "react"
)

// ParseToolsRoundLoop validates a ToolsRoundLoop string.
func ParseToolsRoundLoop(raw string) (ToolsRoundLoop, error) {
	return parseEnum("tools round loop", raw, ToolsRoundLoopPlanning, ToolsRoundLoopReact)
}

// ToolsRoundMode enables or disables bounded tool-round enforcement.
type ToolsRoundMode string

// ToolsRoundMode values match the kept reference strings.
const (
	ToolsRoundModeAuto ToolsRoundMode = "auto"
	ToolsRoundModeOff  ToolsRoundMode = "off"
)

// ParseToolsRoundMode validates a ToolsRoundMode string.
func ParseToolsRoundMode(raw string) (ToolsRoundMode, error) {
	return parseEnum("tools round mode", raw, ToolsRoundModeAuto, ToolsRoundModeOff)
}

// VotingModelSlot selects which configured model slot participates in voting.
type VotingModelSlot string

// VotingModelSlot values match the kept reference strings.
const (
	VotingModelSlotDefault VotingModelSlot = "default"
	VotingModelSlotFast    VotingModelSlot = "fast"
	VotingModelSlotLocal   VotingModelSlot = "local"
)

// ParseVotingModelSlot validates a VotingModelSlot string.
func ParseVotingModelSlot(raw string) (VotingModelSlot, error) {
	return parseEnum("voting model slot", raw,
		VotingModelSlotDefault, VotingModelSlotFast, VotingModelSlotLocal,
	)
}

// VotingStrategy selects how multi-agent votes combine.
type VotingStrategy string

// VotingStrategy values match the kept reference strings.
const (
	VotingStrategyMajority VotingStrategy = "majority"
	VotingStrategyWeighted VotingStrategy = "weighted"
	VotingStrategyLLMJudge VotingStrategy = "llm-judge"
)

// ParseVotingStrategy validates a VotingStrategy string.
func ParseVotingStrategy(raw string) (VotingStrategy, error) {
	return parseEnum("voting strategy", raw,
		VotingStrategyMajority, VotingStrategyWeighted, VotingStrategyLLMJudge,
	)
}
