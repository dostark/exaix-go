package schemas

const (
	minCostTargetTokensPerRequest = 5043

	// Blueprint keys shared by the creation and the runtime decoders.
	keyBranchPattern  = "branch_pattern"
	keyCommandPattern = "command_pattern"
	keyPathPattern    = "path_pattern"
	keyTables         = "tables"
	keyGates          = "gates"
	keyLaunchMode     = "launch_mode"
)

const (
	keyRequestAnalysis = "request_analysis"
)

const (
	keyOutputTokens = "output_tokens"

	keyProviders = "providers"
)

const (
	keyInputTokens = "input_tokens"

	keyMaxBatchSize = "max_batch_size"
)

const (
	// Request quality keys shared by the published assessment and the assessor response.
	keyScore          = "score"
	keyLevel          = "level"
	keyRecommendation = "recommendation"
	keyEnrichedBody   = "enrichedBody"
	maxQualityScore   = 100
)

const (
	// Config keys.
	keyCheckKind           = "check_kind"
	keyDecisionID          = "decision_id"
	keyGate                = "gate"
	keyOutcomeRecord       = "outcome"
	keyKindRecord          = "kind"
	keyTenantID            = "tenant_id"
	keyTenant              = "tenant"
	supportedSchemaVersion = 1
	keyResourceID          = "resource_id"
	keyOperationID         = "operation_id"
	keyOperations          = "operations"
	keyActionKind          = "action"
	keyRequestIDMem        = "request_id"
	keySchemaVersion       = "schema_version"
	keyDigest              = "digest"
	keyEscalationID        = "escalation_id"
	keyRunID               = "run_id"
	keyParentRunID         = "parent_run_id"
	keyRecordID            = "record_id"
	// The reachability key pattern names a repo-relative Go path and a Go symbol.
	reachabilityKeyPattern = `^[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*\.go:` +
		`[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`
	keyContentDigest         = "content_digest"
	keyEventVersion          = "version"
	keyTraceIDCamel          = "traceId"
	keyTimestampCamel        = "timestamp"
	keySubject               = "subject"
	keyDeliverable           = "deliverable"
	keyRequester             = "requester"
	keySpecificationID       = "specification_id"
	keyPhaseID               = "phase_id"
	keySummary               = "summary"
	keyPortal                = "portal"
	keyConfidence            = "confidence"
	keySkills                = "skills"
	keyTools                 = "tools"
	keyAgents                = "agents"
	keySessionDelegate       = "session_delegate"
	keySteps                 = "steps"
	keyOnFail                = "onFail"
	keyMaxRetries            = "maxRetries"
	keyIncludeRequestCrit    = "includeRequestCriteria"
	keyCondition             = "condition"
	keyPath                  = "path"
	keyGoals                 = "goals"
	keyScope                 = "scope"
	keyIncludes              = "includes"
	keyExcludes              = "excludes"
	keyConstraints           = "constraints"
	keyTraceID               = "trace_id"
	keyCreatedAt             = "created_at"
	keyTags                  = "tags"
	keyDescription           = "description"
	keyContext               = "context"
	keyTitle                 = "title"
	keyStatus                = "status"
	keyMetadata              = "metadata"
	keyInstructions          = "instructions"
	keyExamples              = "examples"
	keyID2                   = "id"
	keyBranches              = "branches"
	keyNamespaceStep         = "namespace"
	keyAgentRole             = "agent_role"
	keyPriority              = "priority"
	keyIssues                = "issues"
	keyDurationMs            = "durationMs"
	keyType                  = "type"
	keySeverity              = "severity"
	keyMode                  = "mode"
	keyName                  = "name"
	keyProfile               = "profile"
	keyEndpoint              = "endpoint"
	keyModel                 = "model"
	keyAllowInsecureLoopback = "allow_insecure_loopback"
	keySupportsToolChoice    = "supports_tool_choice"
	keyHeaders               = "headers"
	keyKeyEnv                = "key_env"
	keyMaxResponseBytes      = "max_response_bytes"
	keyProvider              = "provider"
	keyBaseURL               = "base_url"
	keyTimeoutMs             = "timeout_ms"
	keyMaxTokens             = "max_tokens"
	keyMaxCostPerDay         = "max_cost_per_day"
	keyTemperature           = "temperature"
	keyCompatible            = "compatible"
	keyEnabled               = "enabled"
	keyMaxInputTokens        = "max_input_tokens"
	keyTool                  = "tool"
	keyEffort                = "effort"
	keyTransport             = "transport"
	keyModels                = "models"
	keyReason                = "reason"
	keyKind                  = "kind"
	keyAIAnthropic           = "ai_anthropic"
	keyAIVertex              = "ai_vertex"
	keyAIOpenRouter          = "ai_openrouter"
	keyRouting               = "routing"
	manifestAgentRoleKey     = "agent_role"
	keyFastSlot              = "fast"
	keyVersion               = "version"
	keyMaxRequestBytes       = "max_request_bytes"
	keyMaxResponseCalls      = "max_response_calls"
	keyDefaultModel          = "default_model"
	keyFallbackChains        = "fallback_chains"
	keyMemory                = "memory"
	keyPortals               = "portals"
	keyFlows                 = "flows"
	keyModelProvider         = "model_provider"
	keyInterface             = "interface"
	keyThinking              = "thinking"
	keyOverlay               = "overlay"
	keyFormat                = "format"
	keyFrom                  = "from"
	keyMergeMode             = "mergeMode"
	keyCreated               = "created"
	keySource                = "source"
	keyDelayMs               = "delay_ms"
	keyPolicyRevision        = "policy_revision"
	keyVerification          = "verification"
	keyPlanDigest            = "plan_digest"
	keyRepositoryID          = "repository_id"
	keyBaseRevision          = "base_revision"
	keyPortalAlias           = "portal_alias"
	keyTask                  = "task"
	keyArgs2                 = "args"
	keyPolicy                = "policy"
	keyInclude               = "include"
	keyExclude               = "exclude"
	keyChecks                = "checks"
	keyMaxRepair             = "max_repair_attempts"
	keyCheckTimeo            = "check_timeout_ms"
	keyOutputMax             = "output_max_chars"

	// Defaults.
	defaultAgentModelName = "default"

	// Names.
	objectCollection  = "object"
	listCollection    = "list"
	wildcardAgent     = "*"
	gitDirName        = ".git"
	checkKindDenoTask = "deno_task"
	checkKindDenoLint = "deno_lint"

	// Patterns.
	gitRevisionPattern    = `^([0-9a-f]{40}|[0-9a-f]{64})$`
	envVarNamePattern     = `^[A-Z][A-Z0-9_]*$`
	bindingIDPattern      = `^[a-z0-9][a-z0-9-]*$`
	canonicalModelPattern = `^[a-z0-9][a-z0-9-]*/[A-Za-z0-9._:-]+$`
	lintPolicyNamePattern = `^[a-z][a-z0-9-]*$`

	// Messages.
	msgInvalidUUID     = "invalid uuid"
	msgExpectedArray   = "expected array"
	msgExpectedNumber  = "expected number"
	msgExpectedInteger = "expected integer"
	msgMustNotBeEmpty  = "must not be empty"
	msgMustBePositive  = "must be positive"
	msgInvalidURL      = "invalid url"
	msgInvalidPattern  = "invalid string format"
	msgExpectedObject  = "expected object"
	msgExpectedString  = "expected string"
	msgExpectedBool    = "expected bool"
	msgRequired        = "required"
	// Portable path message.
	msgInvalidPortableRelativePath = "invalid portable relative path"

	// AI provider.
	defaultAITemperatureMax = 2.0
	defaultAITemperatureMin = 0.0

	// Flow.

	// Portal verification.
	maxVerificationRepairs = 5

	// Numeric widths.
	maxSafeInteger = 1<<53 - 1
	floatBits      = 64

	// Other.
	// Blueprints.
)

// Constants shared by two or more files in this package. See docs/style.md.
