package schemas

const (
	// Config keys.
	keyContext             = "context"
	keyPortalAlias         = "portal_alias"
	keyPortalTopK          = "portal_top_k"
	keyMemoryTopK          = "memory_top_k"
	keyPortalTokens        = "portal_tokens"
	keyMemoryTokens        = "memory_tokens"
	keyOutputReserveTokens = "output_reserve_tokens"
	keyQueryChars          = "query_chars"
	keyQueryTimeoutMs      = "query_timeout_ms"
	keyMaxQueryCalls       = "max_query_calls"
	keyMaxQueryTokens      = "max_query_tokens" //nolint:gosec // Schema field name, not a credential.
	keyMaxRecordBytes      = "max_record_bytes"
	keyMaxRecordsPerTrace  = "max_records_per_trace"
	keyRetentionDays       = "retention_days"
	keyConnectionTTLMs     = "connection_ttl_ms"
	keyTrustedAgentRoles   = "trusted_agent_roles"

	// Defaults.
	defaultDogfoodPortalAlias = "exaix-self"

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
)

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

// DogfoodContextConfig holds the [dogfood.context] configuration block.
type DogfoodContextConfig struct {
	Enabled             bool
	PortalAlias         string
	PortalTopK          int
	MemoryTopK          int
	PortalTokens        int
	MemoryTokens        int
	MaxInputTokens      int
	OutputReserveTokens int
	QueryChars          int
	QueryTimeoutMs      int
	MaxQueryCalls       int
	MaxQueryTokens      int
	MaxResponseBytes    int
	MaxRequestBytes     int
	MaxRecordBytes      int
	MaxRecordsPerTrace  int
	RetentionDays       int
	ConnectionTTLMs     int
	TrustedAgentRoles   []string
}

// DogfoodConfig holds the [dogfood] configuration block.
type DogfoodConfig struct {
	Context DogfoodContextConfig
}
