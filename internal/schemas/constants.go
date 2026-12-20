package schemas

const (
	minCostTargetTokensPerRequest = 5043

	// Blueprint keys shared by the creation and the runtime decoders.
	keyBranchPattern            = "branch_pattern"
	keyCommandPattern           = "command_pattern"
	keyPathPattern              = "path_pattern"
	keyTables                   = "tables"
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
	keyGates                    = "gates"
	keyLaunchMode               = "launch_mode"
	keyRequireSecondaryApproval = "require_secondary_approval"
)

const (
	keyRequestAnalysis = "request_analysis"

	keyThreshold = "threshold"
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
	defaultMCPAgentRole = "system"

	keyInclusion = "inclusion"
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
	keyAgent               = "agent"
	keyText                = "text"
	keyRequestIDMem        = "request_id"
	keySchemaVersion       = "schema_version"
	keyDigest              = "digest"
	keyEscalationID        = "escalation_id"
	keyRunID               = "run_id"
	keyParentRunID         = "parent_run_id"
	keyParentRequestID     = "parent_request_id"
	keyRecordID            = "record_id"
	// The reachability key pattern names a repo-relative Go path and a Go symbol.
	reachabilityKeyPattern = `^[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*\.go:` +
		`[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`
	keyContentDigest         = "content_digest"
	keyEventVersion          = "version"
	keyTraceIDCamel          = "traceId"
	keyStepIDCamel           = "stepId"
	keyTimestampCamel        = "timestamp"
	keySections              = "sections"
	keySystem                = "system"
	keySchemaVersion2        = "schemaVersion"
	keyOutcome               = "outcome"
	keySubject               = "subject"
	keyDeliverable           = "deliverable"
	keyRequester             = "requester"
	keySpecificationID       = "specification_id"
	keyPhaseID               = "phase_id"
	keyRequestDependsOn      = "depends_on"
	keySummary               = "summary"
	keyExamples2             = "examples"
	keyConfidenceMem         = "confidence"
	keyCategoryMem           = "category"
	keyMCP                   = "mcp"
	keyAction                = "action"
	keyMode2                 = "mode"
	keyContentSHA256         = "content_sha256"
	keyRootKind              = "root_kind"
	keyPortal                = "portal"
	keyConfidence            = "confidence"
	keyRequired              = "required"
	keySkills                = "skills"
	keyTools                 = "tools"
	keyAgents                = "agents"
	keySessionDelegate       = "session_delegate"
	keySteps                 = "steps"
	keyCategory              = "category"
	keyOnFail                = "onFail"
	keyMaxRetries            = "maxRetries"
	keyIncludeRequestCrit    = "includeRequestCriteria"
	keyCondition             = "condition"
	keyPath                  = "path"
	keyGoals                 = "goals"
	keyScope                 = "scope"
	keyIncludes              = "includes"
	keyExcludes              = "excludes"
	keyDecisions             = "decisions"
	keyConstraints           = "constraints"
	keyFields                = "fields"
	keyBinding               = "binding"
	keyTraceID               = "trace_id"
	keyCreatedAt             = "created_at"
	keySourcePath            = "source_path"
	keyTags                  = "tags"
	keyWeight                = "weight"
	keyDescription           = "description"
	keyContext               = "context"
	keyTitle                 = "title"
	keyStatus                = "status"
	keyTriggers              = "triggers"
	keyOutputRequirements    = "output_requirements"
	keyQualityCriteria       = "quality_criteria"
	keyCritical              = "critical"
	keyDerivedFrom           = "derived_from"
	keyRelatedSkills         = "related_skills"
	keyMetadata              = "metadata"
	keyInstructions          = "instructions"
	keyExamples              = "examples"
	keyID2                   = "id"
	keyBranches              = "branches"
	keyNamespaceStep         = "namespace"
	keyAgentRole             = "agent_role"
	keyPriority              = "priority"
	keyOutputContract        = "output_contract"
	keyPermittedTools        = "permitted_tools"
	keyTimeout               = "timeout"
	keyParams                = "params"
	keyIssues                = "issues"
	keyDurationMs            = "durationMs"
	keyType                  = "type"
	keySeverity              = "severity"
	keyMode                  = "mode"
	keyStrategy              = "strategy"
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
	keyCatalog               = "catalog"
	keyBindings              = "bindings"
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
	keyService               = "service"
	keyModelProvider         = "model_provider"
	keyServiceModelID        = "service_model_id"
	keyInterface             = "interface"
	keyThinking              = "thinking"
	keyAdapter               = "adapter"
	keyOverlay               = "overlay"
	keyFormat                = "format"
	keyFrom                  = "from"
	keyMergeMode             = "mergeMode"
	keyData                  = "data"
	keyCreated               = "created"
	keyProject               = "project"
	keySource                = "source"
	keyMessage               = "message"
	keyPaths                 = "paths"
	keyFixturesDir           = "fixtures_dir"
	keyErrorMessage          = "error_message"
	keyDelayMs               = "delay_ms"
	keyMock                  = "mock"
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
	checkKindDenoTask = "deno_task"
	checkKindDenoLint = "deno_lint"

	// Patterns.
	gitRevisionPattern     = `^([0-9a-f]{40}|[0-9a-f]{64})$`
	skillNamePattern       = `^[a-z0-9]+(-[a-z0-9]+)*$`
	envVarNamePattern      = `^[A-Z][A-Z0-9_]*$`
	bindingIDPattern       = `^[a-z0-9][a-z0-9-]*$`
	canonicalModelPattern  = `^[a-z0-9][a-z0-9-]*/[A-Za-z0-9._:-]+$`
	serviceModelIDPattern  = `^[A-Za-z0-9._:/@-]+$`
	bindingSelectorPattern = `^(default|judge|judge:[A-Za-z0-9._-]+|role:[a-z0-9-]+|` +
		`flow:[A-Za-z0-9._*-]+(/step:[A-Za-z0-9._*-]+)?)$`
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

	// AI provider.
	defaultAITemperatureMax = 2.0
	defaultAITemperatureMin = 0.0

	// Flow.
	defaultFlowMaxGateEvals = 10

	// Portal verification.
	maxVerificationRepairs = 5

	// Numeric widths.
	maxSafeInteger = 1<<53 - 1
	floatBits      = 64

	// Other.
	// Blueprints.
	maxBlueprintNameLength = 100
)

// Constants shared by two or more files in this package. See docs/style.md.
