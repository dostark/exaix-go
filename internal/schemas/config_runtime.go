package schemas

import "github.com/dostark/exaix-go/internal/leaf"

const (
	// Config keys.
	keyTaskRouting          = "task_routing"
	keyTimeoutSec           = "timeout_sec"
	keyMaxIterations        = "max_iterations"
	keyInjectAciDocs        = "inject_aci_docs"
	keyAciDocPromptMaxChars = "aci_doc_prompt_max_chars"
	keyConvergence          = "convergence"
	keyToolsEnabled         = "tools_enabled"
	keyMaxToolRounds        = "max_tool_rounds"
	keyMaxToolResultTokens  = "max_tool_result_tokens"
	keyMaxToolCallsPerRound = "max_tool_calls_per_round"
	keyContext              = "context"
	keyPortalAlias          = "portal_alias"
	keyPortalTopK           = "portal_top_k"
	keyMemoryTopK           = "memory_top_k"
	keyPortalTokens         = "portal_tokens"
	keyMemoryTokens         = "memory_tokens"
	keyOutputReserveTokens  = "output_reserve_tokens"
	keyQueryChars           = "query_chars"
	keyQueryTimeoutMs       = "query_timeout_ms"
	keyMaxQueryCalls        = "max_query_calls"
	keyMaxQueryTokens       = "max_query_tokens" //nolint:gosec // Schema field name, not a credential.
	keyMaxRecordBytes       = "max_record_bytes"
	keyMaxRecordsPerTrace   = "max_records_per_trace"
	keyRetentionDays        = "retention_days"
	keyConnectionTTLMs      = "connection_ttl_ms"
	keyTrustedAgentRoles    = "trusted_agent_roles"

	// Defaults.
	defaultPlanningToolsEnabled = false
	defaultDogfoodPortalAlias   = "exaix-self"
	defaultMCPEnabled           = true
	defaultMCPServerName        = "exaix"
	defaultMCPVersion           = "1.0.0"
	defaultMCPAuthTokenEnv      = "MCP_AUTH_TOKEN" //nolint:gosec // Environment variable name, not a credential.

	// Names.

	// Agents.
	defaultAgentAciMaxChars   = 12000
	minAgentAciMaxChars       = 1000
	maxAgentAciMaxChars       = 50000
	defaultAgentMaxIterations = 10
	maxAgentIterations        = 100
	defaultAgentTimeoutSec    = 60
	minAgentTimeoutSec        = 1
	maxAgentTimeoutSec        = 300

	// Dogfood context.
	defaultDogfoodConnTTLMs      = 1800000
	minDogfoodConnTTLMs          = 60000
	defaultDogfoodMaxInputTokens = 16384
	defaultDogfoodMemoryTokens   = 1024
	defaultDogfoodOutputReserve  = 4096
	defaultDogfoodPortalTokens   = 2048
	defaultDogfoodMaxQueryCalls  = 16
	defaultDogfoodQueryChars     = 4096
	maxDogfoodQueryChars         = 16384
	defaultDogfoodQueryTimeoutMs = 5000
	maxDogfoodQueryTimeoutMs     = 30000
	defaultDogfoodMaxQueryTokens = 8192
	defaultDogfoodMaxRecBytes    = 262144
	defaultDogfoodMaxRecsTrace   = 128
	defaultDogfoodMaxReqBytes    = 8192
	defaultDogfoodMaxRespBytes   = 32768
	defaultDogfoodRetentionDays  = 7
	maxDogfoodRetentionDays      = 30
	maxDogfoodSectionTokens      = 8192
	defaultDogfoodTopK           = 5
	maxDogfoodTopK               = 20

	// MCP server.
	defaultMCPAuthExpirySec = 3153600000

	// Model size profiles.
	sizeSCost     = 0.5
	sizeSContext  = 32000
	sizeMCost     = 3.0
	sizeMContext  = 128000
	sizeLCost     = 5.0
	sizeLContext  = 200000
	sizeXLCost    = 10.0
	sizeXLContext = 1000000

	// Planning.
	defaultPlanningMaxCallsRound = 3
	maxPlanningMaxCalls          = 20
	defaultPlanningMaxResTokens  = 2000
	minPlanningMaxResTokens      = 256
	maxPlanningMaxResTokens      = 50000
	defaultPlanningMaxRounds     = 2
	minPlanningMaxRounds         = 1
	maxPlanningMaxRounds         = 10

	// Provider strategy.
	defaultMaxDailyCost = 5.0
	maxDailyCostLimit   = 1000.0
)

func defaultAgentsConfig() AgentsConfig {
	return AgentsConfig{
		DefaultModel:         defaultAgentModelName,
		TimeoutSec:           defaultAgentTimeoutSec,
		MaxIterations:        defaultAgentMaxIterations,
		InjectAciDocs:        false,
		AciDocPromptMaxChars: defaultAgentAciMaxChars,
	}
}

func decodeAgentsConfig(val Value, fallback AgentsConfig, base Path, issues []Issue) (AgentsConfig, []Issue) {
	known := []string{
		keyDefaultModel, keyTimeoutSec, keyMaxIterations,
		keyInjectAciDocs, keyAciDocPromptMaxChars, keyConvergence,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.DefaultModel, issues = optionalStringDefault(kept, keyDefaultModel, out.DefaultModel, base, issues)
	out.TimeoutSec, issues = optionalIntDefault(
		kept, keyTimeoutSec, out.TimeoutSec, rangeInt(minAgentTimeoutSec, maxAgentTimeoutSec), base, issues,
	)
	out.MaxIterations, issues = optionalIntDefault(
		kept, keyMaxIterations, out.MaxIterations, rangeInt(1, maxAgentIterations), base, issues,
	)
	out.InjectAciDocs, issues = optionalBool(kept, keyInjectAciDocs, out.InjectAciDocs, base, issues)
	out.AciDocPromptMaxChars, issues = optionalIntDefault(
		kept, keyAciDocPromptMaxChars, out.AciDocPromptMaxChars, rangeInt(minAgentAciMaxChars, maxAgentAciMaxChars),
		base, issues,
	)
	return out, issues
}

func defaultPlanningConfig() PlanningConfig {
	return PlanningConfig{
		ToolsEnabled:         defaultPlanningToolsEnabled,
		MaxToolRounds:        defaultPlanningMaxRounds,
		MaxToolResultTokens:  defaultPlanningMaxResTokens,
		MaxToolCallsPerRound: defaultPlanningMaxCallsRound,
	}
}

func decodePlanningConfig(val Value, fallback PlanningConfig, base Path, issues []Issue) (PlanningConfig, []Issue) {
	known := []string{keyToolsEnabled, keyMaxToolRounds, keyMaxToolResultTokens, keyMaxToolCallsPerRound}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.ToolsEnabled, issues = optionalBool(kept, keyToolsEnabled, out.ToolsEnabled, base, issues)
	out.MaxToolRounds, issues = optionalIntDefault(
		kept, keyMaxToolRounds, out.MaxToolRounds, rangeInt(minPlanningMaxRounds, maxPlanningMaxRounds), base, issues,
	)
	out.MaxToolResultTokens, issues = optionalIntDefault(
		kept, keyMaxToolResultTokens, out.MaxToolResultTokens,
		rangeInt(minPlanningMaxResTokens, maxPlanningMaxResTokens), base, issues,
	)
	out.MaxToolCallsPerRound, issues = optionalIntDefault(
		kept, keyMaxToolCallsPerRound, out.MaxToolCallsPerRound, rangeInt(1, maxPlanningMaxCalls), base, issues,
	)
	return out, issues
}

func defaultProviderStrategyConfig() ProviderStrategyConfig {
	return ProviderStrategyConfig{
		PreferFree:         true,
		AllowLocal:         true,
		MaxDailyCostUSD:    defaultMaxDailyCost,
		HealthCheckEnabled: true,
		FallbackEnabled:    true,
		FallbackChains: map[string][]string{
			"balanced":    {string(leaf.ProviderOpenAI), string(leaf.ProviderAnthropic), string(leaf.ProviderGoogle)},
			keyFastSlot:   {string(leaf.ProviderGoogle), string(leaf.ProviderOpenAI)},
			"local_first": {string(leaf.ProviderOllama), string(leaf.ProviderOpenAI)},
		},
		RateLimitWeight: 0,
	}
}

func decodeProviderStrategyConfig(
	val Value,
	fallback ProviderStrategyConfig,
	base Path,
	issues []Issue,
) (ProviderStrategyConfig, []Issue) {
	known := []string{
		"prefer_free", "allow_local", "max_daily_cost_usd", "health_check_enabled",
		"fallback_enabled", keyFallbackChains, "budgets", keyTaskRouting, "rate_limit_weight",
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.PreferFree, issues = optionalBool(kept, "prefer_free", out.PreferFree, base, issues)
	out.AllowLocal, issues = optionalBool(kept, "allow_local", out.AllowLocal, base, issues)
	out.MaxDailyCostUSD, issues = optionalFloatDefault(
		kept, "max_daily_cost_usd", out.MaxDailyCostUSD, rangeFloat(0, maxDailyCostLimit), base, issues,
	)
	out.HealthCheckEnabled, issues = optionalBool(kept, "health_check_enabled", out.HealthCheckEnabled, base, issues)
	out.FallbackEnabled, issues = optionalBool(kept, "fallback_enabled", out.FallbackEnabled, base, issues)
	if _, ok := kept[keyFallbackChains]; ok {
		out.FallbackChains, issues = optionalStringSliceMap(kept, keyFallbackChains, base, issues)
	}
	if _, ok := kept[keyTaskRouting]; ok {
		out.TaskRouting, issues = optionalStringSliceMap(kept, keyTaskRouting, base, issues)
	}
	out.RateLimitWeight, issues = optionalFloatDefault(
		kept, "rate_limit_weight", out.RateLimitWeight, rangeFloat(0, 1), base, issues,
	)
	return out, issues
}

func defaultDogfoodContextConfig() DogfoodContextConfig {
	return DogfoodContextConfig{
		Enabled:             false,
		PortalAlias:         defaultDogfoodPortalAlias,
		PortalTopK:          defaultDogfoodTopK,
		MemoryTopK:          defaultDogfoodTopK,
		PortalTokens:        defaultDogfoodPortalTokens,
		MemoryTokens:        defaultDogfoodMemoryTokens,
		MaxInputTokens:      defaultDogfoodMaxInputTokens,
		OutputReserveTokens: defaultDogfoodOutputReserve,
		QueryChars:          defaultDogfoodQueryChars,
		QueryTimeoutMs:      defaultDogfoodQueryTimeoutMs,
		MaxQueryCalls:       defaultDogfoodMaxQueryCalls,
		MaxQueryTokens:      defaultDogfoodMaxQueryTokens,
		MaxResponseBytes:    defaultDogfoodMaxRespBytes,
		MaxRequestBytes:     defaultDogfoodMaxReqBytes,
		MaxRecordBytes:      defaultDogfoodMaxRecBytes,
		MaxRecordsPerTrace:  defaultDogfoodMaxRecsTrace,
		RetentionDays:       defaultDogfoodRetentionDays,
		ConnectionTTLMs:     defaultDogfoodConnTTLMs,
		TrustedAgentRoles:   []string{"dogfood-coder", "quality-judge"},
	}
}

func decodeDogfoodConfig(val Value, fallback DogfoodConfig, base Path, issues []Issue) (DogfoodConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyContext}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	if cv, ok := kept[keyContext]; ok {
		out.Context, issues = decodeDogfoodContextConfig(cv, out.Context, base.Append(KeySeg(keyContext)), issues)
	}
	return out, issues
}

func decodeDogfoodContextConfig(
	val Value,
	fallback DogfoodContextConfig,
	base Path,
	issues []Issue,
) (DogfoodContextConfig, []Issue) {
	known := []string{
		keyEnabled, keyPortalAlias, keyPortalTopK, keyMemoryTopK, keyPortalTokens,
		keyMemoryTokens, keyMaxInputTokens, keyOutputReserveTokens, keyQueryChars,
		keyQueryTimeoutMs, keyMaxQueryCalls, keyMaxQueryTokens, keyMaxResponseBytes,
		keyMaxRequestBytes, keyMaxRecordBytes, keyMaxRecordsPerTrace, keyRetentionDays,
		keyConnectionTTLMs, keyTrustedAgentRoles,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.PortalAlias, issues = optionalNonEmptyString(kept, keyPortalAlias, out.PortalAlias, base, issues)
	out.PortalTopK, issues = optionalIntDefault(
		kept, keyPortalTopK, out.PortalTopK, rangeInt(1, maxDogfoodTopK), base, issues,
	)
	out.MemoryTopK, issues = optionalIntDefault(
		kept, keyMemoryTopK, out.MemoryTopK, rangeInt(1, maxDogfoodTopK), base, issues,
	)
	out.PortalTokens, issues = optionalIntDefault(
		kept, keyPortalTokens, out.PortalTokens, rangeInt(0, maxDogfoodSectionTokens), base, issues,
	)
	out.MemoryTokens, issues = optionalIntDefault(
		kept, keyMemoryTokens, out.MemoryTokens, rangeInt(0, maxDogfoodSectionTokens), base, issues,
	)
	out.MaxInputTokens, issues = optionalIntDefault(
		kept, keyMaxInputTokens, out.MaxInputTokens, minInt(1), base, issues,
	)
	out.OutputReserveTokens, issues = optionalIntDefault(
		kept, keyOutputReserveTokens, out.OutputReserveTokens, minInt(0), base, issues,
	)
	out.QueryChars, issues = optionalIntDefault(
		kept, keyQueryChars, out.QueryChars, rangeInt(1, maxDogfoodQueryChars), base, issues,
	)
	out.QueryTimeoutMs, issues = optionalIntDefault(
		kept, keyQueryTimeoutMs, out.QueryTimeoutMs, rangeInt(1, maxDogfoodQueryTimeoutMs), base, issues,
	)
	out.MaxQueryCalls, issues = optionalIntDefault(kept, keyMaxQueryCalls, out.MaxQueryCalls, minInt(0), base, issues)
	out.MaxQueryTokens, issues = optionalIntDefault(
		kept, keyMaxQueryTokens, out.MaxQueryTokens, minInt(0), base, issues,
	)
	out.MaxResponseBytes, issues = optionalIntDefault(
		kept, keyMaxResponseBytes, out.MaxResponseBytes, minInt(1), base, issues,
	)
	out.MaxRequestBytes, issues = optionalIntDefault(
		kept, keyMaxRequestBytes, out.MaxRequestBytes, minInt(1), base, issues,
	)
	out.MaxRecordBytes, issues = optionalIntDefault(
		kept, keyMaxRecordBytes, out.MaxRecordBytes, minInt(1), base, issues,
	)
	out.MaxRecordsPerTrace, issues = optionalIntDefault(
		kept, keyMaxRecordsPerTrace, out.MaxRecordsPerTrace, minInt(1), base, issues,
	)
	out.RetentionDays, issues = optionalIntDefault(
		kept, keyRetentionDays, out.RetentionDays, rangeInt(1, maxDogfoodRetentionDays), base, issues,
	)
	out.ConnectionTTLMs, issues = optionalIntDefault(
		kept, keyConnectionTTLMs, out.ConnectionTTLMs, minInt(minDogfoodConnTTLMs), base, issues,
	)
	if tv, ok := kept[keyTrustedAgentRoles]; ok {
		roles, rIssues := decodeNonEmptyStringSlice(tv, base.Append(KeySeg(keyTrustedAgentRoles)), 0, 0)
		issues = append(issues, rIssues...)
		out.TrustedAgentRoles = roles
	}
	if out.OutputReserveTokens >= out.MaxInputTokens {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(keyOutputReserveTokens)),
			Code:    IssueCustom,
			Message: "dogfood.context.output_reserve_tokens must be less than max_input_tokens",
		})
	}
	if out.PortalTokens+out.MemoryTokens > out.MaxInputTokens {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(keyPortalTokens)),
			Code:    IssueCustom,
			Message: "dogfood.context.portal_tokens + memory_tokens must not exceed max_input_tokens",
		})
	}
	return out, issues
}

func defaultModelSizes() map[string]ModelSizeProfile {
	return map[string]ModelSizeProfile{
		string(ModelSizeS):  {MaxCostPerMTok: sizeSCost, MinContextWindow: sizeSContext, SupportsThinking: false},
		string(ModelSizeM):  {MaxCostPerMTok: sizeMCost, MinContextWindow: sizeMContext, SupportsThinking: true},
		string(ModelSizeL):  {MaxCostPerMTok: sizeLCost, MinContextWindow: sizeLContext, SupportsThinking: true},
		string(ModelSizeXL): {MaxCostPerMTok: sizeXLCost, MinContextWindow: sizeXLContext, SupportsThinking: true},
	}
}

func decodeModelSizesMap(val Value, base Path, issues []Issue) (map[string]ModelSizeProfile, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]ModelSizeProfile, len(val.Fields))
	known := []string{"max_cost_per_mtok", "min_context_window", "supports_thinking", "candidates", "characteristics"}
	for k, v := range val.Fields {
		kp := base.Append(KeySeg(k))
		kept, kIssues := decodeObjectKeys(v, known, UnknownKeysStrip, kp)
		if v.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		var prof ModelSizeProfile
		prof.MaxCostPerMTok, issues = requireFloatBounded(kept, "max_cost_per_mtok", minFloat(0), kp, issues)
		prof.MinContextWindow, issues = requireIntBounded(kept, "min_context_window", minInt(1), kp, issues)
		prof.SupportsThinking, issues = requireBool(kept, "supports_thinking", kp, issues)
		prof.Candidates, issues = optionalStringSlice(kept, "candidates", kp, issues)
		prof.Characteristics, issues = optionalStringSliceMap(kept, "characteristics", kp, issues)
		out[k] = prof
	}
	return out, issues
}

func requireFloatBounded(
	fields map[string]Value,
	key string,
	b floatBounds,
	base Path,
	issues []Issue,
) (float64, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedNumber})
	}
	n, errs := parseFloatBounded(v, p, b)
	return n, append(issues, errs...)
}

func defaultMCPConfig() MCPConfig {
	return MCPConfig{
		Enabled:                defaultMCPEnabled,
		Transport:              leaf.MCPTransportStdio,
		ServerName:             defaultMCPServerName,
		Version:                defaultMCPVersion,
		RequireAuth:            false,
		AuthTokenEnv:           defaultMCPAuthTokenEnv,
		AuthTokenExpirySeconds: defaultMCPAuthExpirySec,
	}
}

func decodeMCPConfig(val Value, fallback MCPConfig, base Path, issues []Issue) (MCPConfig, []Issue) {
	known := []string{
		keyEnabled, keyTransport, "server_name", keyVersion,
		"require_auth", "auth_token_env", "auth_token_expiry_seconds",
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.Transport, issues = optionalEnumDefault(
		kept, keyTransport, out.Transport, leaf.ParseMCPTransportType, base, issues,
	)
	out.ServerName, issues = optionalStringDefault(kept, "server_name", out.ServerName, base, issues)
	out.Version, issues = optionalStringDefault(kept, keyVersion, out.Version, base, issues)
	out.RequireAuth, issues = optionalBool(kept, "require_auth", out.RequireAuth, base, issues)
	out.AuthTokenEnv, issues = optionalStringDefault(kept, "auth_token_env", out.AuthTokenEnv, base, issues)
	out.AuthTokenExpirySeconds, issues = optionalIntDefault(
		kept, "auth_token_expiry_seconds", out.AuthTokenExpirySeconds, minInt(1), base, issues,
	)
	return out, issues
}
