package schemas

import (
	"fmt"
	"path"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	defaultSystemRoot            = "."
	defaultWorkspaceSchemaVer    = "1.6.0"
	defaultFlowPathStale         = "Flows"
	defaultPathWorkspace         = "Workspace"
	defaultPathRuntime           = ".exa"
	defaultPathMemory            = "Memory"
	defaultPathPortals           = "Portals"
	defaultPathBlueprints        = "Blueprints"
	defaultPathActive            = "Active"
	defaultPathArchive           = "Archive"
	defaultPathPlans             = "Plans"
	defaultPathRequests          = "Requests"
	defaultPathRejected          = "Rejected"
	defaultPathAgents            = "Agents"
	defaultPathFlows             = "Blueprints/Flows"
	defaultPathWaitStates        = "WaitStates"
	defaultPathMemoryProjects    = "Memory/Projects"
	defaultPathMemoryExecution   = "Memory/Execution"
	defaultPathMemoryIndex       = "Memory/Index"
	defaultPathMemorySkills      = "Memory/Skills"
	defaultPathMemoryPending     = "Memory/Pending"
	defaultPathMemoryTasks       = "Memory/Tasks"
	defaultPathMemoryGlobal      = "Memory/Global"
	defaultAgentModelName        = "default"
	defaultFastModelName         = "gemini-3.8-flash"
	defaultLocalModelName        = "llama3.2"
	defaultMockModelName         = "mock-model"
	defaultLocalTimeoutMs        = 120000.0
	defaultAITimeoutMs           = 30000.0
	defaultAgentTimeoutSec       = 60
	defaultAgentMaxIterations    = 10
	defaultAgentAciMaxChars      = 12000
	defaultPlanningMaxRounds     = 2
	defaultPlanningMaxResTokens  = 2000
	defaultPlanningMaxCallsRound = 3
	defaultPlanningToolsEnabled  = false
	defaultOtelEndpoint          = "http://127.0.0.1:4318/v1/traces"
	defaultOtelProtocol          = "http/json"
	defaultOtelHeadersEnv        = "OTEL_EXPORTER_OTLP_HEADERS"
	defaultOtelTimeoutMs         = 10000.0
	defaultOtelMaxBytes          = 4194304.0
	defaultLintPolicyRoot        = "lint"
	defaultLintFindingsLimit     = 50
	defaultLintJSONMaxBytes      = 8388608
	defaultLintStderrMaxBytes    = 65536
	defaultLintBatchMaxFiles     = 32
	defaultLintGitMaxBytes       = 16777216
	defaultToolsStrictParams     = false
	defaultToolsMaxCallsTurn     = 4
	defaultToolsMaxConcurrent    = 4
	defaultToolsMaxResponseCalls = 64
	defaultToolsMaxArgBytes      = 65536
	defaultToolsMaxReplayBytes   = 1048576
	defaultToolsMaxResultTokens  = 2048
	defaultFetchTimeoutMs        = 5000.0
	defaultFetchMaxRespKB        = 50.0
	defaultGrepMaxResults        = 50.0
	defaultModelRegPriceDays     = 90
	defaultModelRegTimeoutMs     = 15000
	defaultModelRegTopN          = 25
	defaultModelRegPriceTol      = 0.05
	defaultModelRegCostTolPct    = 5.0
	defaultBenchmarkFetchMs      = 30000
	defaultDogfoodPortalAlias    = "exaix-self"
	defaultDogfoodTopK           = 5
	defaultDogfoodPortalTokens   = 2048
	defaultDogfoodMemoryTokens   = 1024
	defaultDogfoodMaxInputTokens = 16384
	defaultDogfoodOutputReserve  = 4096
	defaultDogfoodQueryChars     = 4096
	defaultDogfoodQueryTimeoutMs = 5000
	defaultDogfoodMaxQueryCalls  = 16
	defaultDogfoodMaxQueryTokens = 8192
	defaultDogfoodMaxRespBytes   = 32768
	defaultDogfoodMaxReqBytes    = 8192
	defaultDogfoodMaxRecBytes    = 262144
	defaultDogfoodMaxRecsTrace   = 128
	defaultDogfoodRetentionDays  = 7
	defaultDogfoodConnTTLMs      = 1800000
	defaultMCPEnabled            = true
	defaultMCPServerName         = "exaix"
	defaultMCPVersion            = "1.0.0"
	defaultMCPAuthTokenEnv       = "MCP_AUTH_TOKEN" //nolint:gosec // Environment variable name, not a credential.
	defaultMCPAuthExpirySec      = 3153600000
	allowNetEntryPattern         = `^[\w.-]+(:\d+)?$`
	otelHeadersEnvPattern        = `^[A-Z_][A-Z0-9_]*$`
	minToolsMaxCalls             = 1
	maxToolsMaxCalls             = 20
	maxToolsMaxConcurrent        = 8
	maxToolsMaxResponseCalls     = 128
	minToolsArgBytes             = 1024
	maxToolsArgBytes             = 1048576
	minToolsReplayBytes          = 16384
	maxToolsReplayBytes          = 16777216
	minToolsResultTokens         = 128
	maxToolsResultTokens         = 16384
	minConfirmTimeoutS           = 10.0
	maxConfirmTimeoutS           = 3600.0
	maxLintFindings              = 1000
	minLintJSONBytes             = 65536
	maxLintJSONBytes             = 67108864
	maxLintBatchFiles            = 128
	minPlanningMaxRounds         = 1
	maxPlanningMaxRounds         = 10
	minPlanningMaxResTokens      = 256
	maxPlanningMaxResTokens      = 50000
	maxPlanningMaxCalls          = 20
	minAgentTimeoutSec           = 1
	maxAgentTimeoutSec           = 300
	maxAgentIterations           = 100
	minAgentAciMaxChars          = 1000
	maxAgentAciMaxChars          = 50000
	maxDogfoodTopK               = 20
	maxDogfoodSectionTokens      = 8192
	maxDogfoodQueryChars         = 16384
	maxDogfoodQueryTimeoutMs     = 30000
	maxDogfoodRetentionDays      = 30
	minDogfoodConnTTLMs          = 60000
	minFlowGateEvals             = 2
	maxFlowGateEvals             = 100
	minFlowNsPromptBytes         = 1024
	maxFlowNsPromptBytes         = 65536
	minPortalMaxTokens           = 100
	maxPortalMaxTokens           = 100000
	maxPortalRelevantEntries     = 500
	keyRoot                      = "root"
	keyLogLevel                  = "log_level"
	keyVersion                   = "version"
	keySchemaVersion             = "schema_version"
	keyAllowNet                  = "allow_net"
	keyFlows                     = "flows"
	keyPolicyRoot                = "policy_root"
	keyFindingsLimit             = "findings_limit"
	keyJSONMaxBytes              = "json_max_bytes"
	keyStderrMaxBytes            = "stderr_max_bytes"
	keyBatchMaxFiles             = "batch_max_files"
	keyGitMaxBytes               = "git_max_bytes"
	keyProtocol                  = "protocol"
	keyMaxRequestBytes           = "max_request_bytes"
	keyHeadersEnv                = "headers_env"
	keyStrictParams              = "strict_params"
	keyParallelCalls             = "parallel_calls"
	keyMaxCallsPerTurn           = "max_calls_per_turn"
	keyMaxConcurrentCalls        = "max_concurrent_calls"
	keyMaxResponseCalls          = "max_response_calls"
	keyMaxCallArgumentBytes      = "max_call_argument_bytes"
	keyMaxRoundReplayBytes       = "max_round_replay_bytes"
	keyMaxResultTokens           = "max_result_tokens"
	keyFetchURL                  = "fetch_url"
	keyGrepSearch                = "grep_search"
	keyConfirmationTimeoutS      = "confirmation_timeout_s"
	keyAllowedDomains            = "allowed_domains"
	keyMaxResponseSizeKB         = "max_response_size_kb"
	keyMaxResults                = "max_results"
	keyExcludeDirs               = "exclude_dirs"
	keyDefaultModel              = "default_model"
	keyTimeoutSec                = "timeout_sec"
	keyMaxIterations             = "max_iterations"
	keyInjectAciDocs             = "inject_aci_docs"
	keyAciDocPromptMaxChars      = "aci_doc_prompt_max_chars"
	keyConvergence               = "convergence"
	keyFallbackChains            = "fallback_chains"
	keyToolsEnabled              = "tools_enabled"
	keyMaxToolRounds             = "max_tool_rounds"
	keyMaxToolResultTokens       = "max_tool_result_tokens"
	keyMaxToolCallsPerRound      = "max_tool_calls_per_round"
	keyContext                   = "context"
	keyPortalAlias               = "portal_alias"
	keyPortalTopK                = "portal_top_k"
	keyMemoryTopK                = "memory_top_k"
	keyPortalTokens              = "portal_tokens"
	keyMemoryTokens              = "memory_tokens"
	keyOutputReserveTokens       = "output_reserve_tokens"
	keyQueryChars                = "query_chars"
	keyQueryTimeoutMs            = "query_timeout_ms"
	keyMaxQueryCalls             = "max_query_calls"
	keyMaxQueryTokens            = "max_query_tokens" //nolint:gosec // Schema field name, not a credential.
	keyMaxRecordBytes            = "max_record_bytes"
	keyMaxRecordsPerTrace        = "max_records_per_trace"
	keyRetentionDays             = "retention_days"
	keyConnectionTTLMs           = "connection_ttl_ms"
	keyTrustedAgentRoles         = "trusted_agent_roles"
	keyAdapterBaseURLs           = "adapter_base_urls"
	keyAdmission                 = "admission"
	keyBenchmarkMap              = "benchmark_map"
	keyBenchmarkSource           = "benchmark_source"
	keyRouteOrder                = "route_order"
	keyTaskTypeMap               = "task_type_map"
	benchmarkSweBenchVerified    = "swe_bench_verified"
	benchmarkSweBenchPro         = "swe_bench_pro"
	benchmarkGPQA                = "gpqa"
)

// LintSettings holds bounded operator settings for verification lint checks.
type LintSettings struct {
	PolicyRoot     string
	FindingsLimit  int
	JSONMaxBytes   int
	StderrMaxBytes int
	BatchMaxFiles  int
	GitMaxBytes    int
}

// OtelExportConfig holds additive OTLP snapshot exporter configuration.
type OtelExportConfig struct {
	Endpoint         string
	Protocol         string
	TimeoutMs        float64
	MaxRequestBytes  float64
	MaxResponseBytes float64
	HeadersEnv       string
}

// FetchURLConfig holds [tools.fetch_url] settings.
type FetchURLConfig struct {
	Enabled           bool
	AllowedDomains    []string
	TimeoutMs         float64
	MaxResponseSizeKB float64
}

// GrepSearchConfig holds [tools.grep_search] settings.
type GrepSearchConfig struct {
	MaxResults  float64
	ExcludeDirs []string
}

// ToolsConfig holds the [tools] configuration section.
type ToolsConfig struct {
	StrictParams         bool
	ParallelCalls        leaf.ToolsRoundMode
	MaxCallsPerTurn      int
	MaxConcurrentCalls   int
	MaxResponseCalls     int
	MaxCallArgumentBytes int
	MaxRoundReplayBytes  int
	MaxResultTokens      int
	FetchURL             FetchURLConfig
	GrepSearch           GrepSearchConfig
	ConfirmationTimeoutS Field[float64]
}

// ModelRegistryAdmission holds [model_registry.admission] settings.
type ModelRegistryAdmission struct {
	TopN            int
	KeepNativeWhole bool
}

// BenchmarkSourceConfig holds [model_registry.benchmark_source] settings.
type BenchmarkSourceConfig struct {
	Enabled           bool
	DatasetURL        string
	TrackedBenchmarks []string
	RefreshCron       string
	FetchTimeoutMs    int
}

// ModelRegistryRoutePolicy selects how model routes are ordered.
type ModelRegistryRoutePolicy string

// ModelRegistryRoutePolicy values match the kept reference strings.
const (
	RoutePolicyCheapest    ModelRegistryRoutePolicy = "cheapest"
	RoutePolicyReliability ModelRegistryRoutePolicy = "reliability"
	RoutePolicyNativeFirst ModelRegistryRoutePolicy = "native_first"
	RoutePolicyUserOrder   ModelRegistryRoutePolicy = "user_order"
)

// ParseModelRegistryRoutePolicy validates a ModelRegistryRoutePolicy string.
func ParseModelRegistryRoutePolicy(raw string) (ModelRegistryRoutePolicy, error) {
	switch ModelRegistryRoutePolicy(raw) {
	case RoutePolicyCheapest, RoutePolicyReliability, RoutePolicyNativeFirst, RoutePolicyUserOrder:
		return ModelRegistryRoutePolicy(raw), nil
	default:
		return "", fmt.Errorf("invalid route policy %q", raw)
	}
}

// ModelRegistryConfig holds the optional [model_registry] block.
type ModelRegistryConfig struct {
	Enabled                    bool
	CatalogRefreshCron         string
	PricingRefreshCron         string
	PriceStalenessMaxDays      int
	RefreshTimeoutMs           int
	RefreshOnStart             bool
	Admission                  ModelRegistryAdmission
	RoutePolicy                ModelRegistryRoutePolicy
	RoutePolicyPriceTolerance  float64
	RouteOrder                 map[string][]string
	BenchmarkSource            BenchmarkSourceConfig
	CostDivergenceTolerancePct float64
	BenchmarkMap               map[leaf.TaskType][]string
	TaskTypeMap                map[string]leaf.TaskType
	UsageTiebreak              bool
	AdapterBaseURLs            map[string]string
}

// SystemConfig holds the [system] configuration block.
type SystemConfig struct {
	Root          string
	LogLevel      leaf.LogLevel
	Version       Field[string]
	SchemaVersion string
	AllowNet      []string
	HasAllowNet   bool
}

// PathsConfig holds the [paths] configuration block.
type PathsConfig struct {
	Workspace       string
	Runtime         string
	Memory          string
	Portals         string
	Blueprints      string
	Active          string
	Archive         string
	Plans           string
	Requests        string
	Rejected        string
	Agents          string
	Flows           string
	WaitStates      string
	MemoryProjects  string
	MemoryExecution string
	MemoryIndex     string
	MemorySkills    string
	MemoryPending   string
	MemoryTasks     string
	MemoryGlobal    string
}

// AgentsConfig holds the [agents] configuration block.
type AgentsConfig struct {
	DefaultModel         string
	TimeoutSec           int
	MaxIterations        int
	InjectAciDocs        bool
	AciDocPromptMaxChars int
}

// PlanningConfig holds the [planning] configuration block.
type PlanningConfig struct {
	ToolsEnabled         bool
	MaxToolRounds        int
	MaxToolResultTokens  int
	MaxToolCallsPerRound int
}

// ProviderStrategyConfig holds the [provider_strategy] configuration block.
type ProviderStrategyConfig struct {
	PreferFree         bool
	AllowLocal         bool
	MaxDailyCostUSD    float64
	HealthCheckEnabled bool
	FallbackEnabled    bool
	FallbackChains     map[string][]string
	Budgets            map[string]float64
	TaskRouting        map[string][]string
	RateLimitWeight    float64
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

// NamedModelConfig holds one entry of the [models] table.
type NamedModelConfig struct {
	Provider    string
	Model       string
	TimeoutMs   Field[float64]
	MaxTokens   Field[float64]
	Temperature Field[float64]
	BaseURL     Field[string]
	Compatible  *CompatibleChatOverride
}

// ModelSizeProfile holds one capability profile under [model_sizes].
type ModelSizeProfile struct {
	MaxCostPerMTok   float64
	MinContextWindow int
	SupportsThinking bool
	Candidates       []string
	Characteristics  map[string][]string
}

// MCPConfig holds the [mcp] configuration section.
type MCPConfig struct {
	Enabled                bool
	Transport              leaf.MCPTransportType
	ServerName             string
	Version                string
	RequireAuth            bool
	AuthTokenEnv           string
	AuthTokenExpirySeconds int
}

func isLintPolicyRoot(raw string) bool {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "\\") {
		return false
	}
	cleaned := path.Clean(strings.ReplaceAll(raw, "\\", "/"))
	parts := strings.Split(cleaned, "/")
	return len(parts) > 0 && parts[0] == defaultLintPolicyRoot
}

func decodeLintSettingsValue(val Value, base Path) (LintSettings, error) {
	known := []string{
		keyPolicyRoot, keyFindingsLimit, keyJSONMaxBytes,
		keyStderrMaxBytes, keyBatchMaxFiles, keyGitMaxBytes,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return LintSettings{}, &ValidationError{Issues: issues}
	}
	out := defaultLintSettings()
	out.PolicyRoot, issues = optionalStringDefault(kept, keyPolicyRoot, out.PolicyRoot, base, issues)
	if !isLintPolicyRoot(out.PolicyRoot) {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(keyPolicyRoot)),
			Code:    IssueCustom,
			Message: "policy_root must be a relative path at or below the lint directory",
		})
	}
	out.FindingsLimit, issues = optionalIntDefault(
		kept, keyFindingsLimit, out.FindingsLimit, rangeInt(1, maxLintFindings), base, issues,
	)
	out.JSONMaxBytes, issues = optionalIntDefault(
		kept, keyJSONMaxBytes, out.JSONMaxBytes, rangeInt(minLintJSONBytes, maxLintJSONBytes), base, issues,
	)
	out.StderrMaxBytes, issues = optionalIntDefault(
		kept, keyStderrMaxBytes, out.StderrMaxBytes, rangeInt(minToolsArgBytes, maxToolsArgBytes), base, issues,
	)
	out.BatchMaxFiles, issues = optionalIntDefault(
		kept, keyBatchMaxFiles, out.BatchMaxFiles, rangeInt(1, maxLintBatchFiles), base, issues,
	)
	out.GitMaxBytes, issues = optionalIntDefault(
		kept, keyGitMaxBytes, out.GitMaxBytes, rangeInt(minLintJSONBytes, maxLintJSONBytes), base, issues,
	)
	if len(issues) > 0 {
		return LintSettings{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func defaultLintSettings() LintSettings {
	return LintSettings{
		PolicyRoot:     defaultLintPolicyRoot,
		FindingsLimit:  defaultLintFindingsLimit,
		JSONMaxBytes:   defaultLintJSONMaxBytes,
		StderrMaxBytes: defaultLintStderrMaxBytes,
		BatchMaxFiles:  defaultLintBatchMaxFiles,
		GitMaxBytes:    defaultLintGitMaxBytes,
	}
}

func decodeOtelExportConfigValue(val Value, base Path) (OtelExportConfig, error) {
	known := []string{
		keyEndpoint, keyProtocol, keyTimeoutMs,
		keyMaxRequestBytes, keyMaxResponseBytes, keyHeadersEnv,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OtelExportConfig{}, &ValidationError{Issues: issues}
	}
	out := defaultOtelExportConfig()
	out.Endpoint, issues = optionalStringDefault(kept, keyEndpoint, out.Endpoint, base, issues)
	if !isValidURL(out.Endpoint) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyEndpoint)), Code: IssueInvalidString, Message: msgInvalidURL,
		})
	}
	out.Protocol, issues = optionalStringDefault(kept, keyProtocol, out.Protocol, base, issues)
	if out.Protocol != defaultOtelProtocol {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyProtocol)), Code: IssueInvalidValue, Message: "expected " + defaultOtelProtocol,
		})
	}
	out.TimeoutMs, issues = optionalFloatDefault(kept, keyTimeoutMs, out.TimeoutMs, minFloat(1), base, issues)
	out.MaxRequestBytes, issues = optionalFloatDefault(
		kept, keyMaxRequestBytes, out.MaxRequestBytes, rangeFloat(1, defaultOtelMaxBytes), base, issues,
	)
	out.MaxResponseBytes, issues = optionalFloatDefault(
		kept, keyMaxResponseBytes, out.MaxResponseBytes, minFloat(1), base, issues,
	)
	out.HeadersEnv, issues = optionalStringDefault(kept, keyHeadersEnv, out.HeadersEnv, base, issues)
	if !matchesPattern(otelHeadersEnvPattern, out.HeadersEnv) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHeadersEnv)), Code: IssueInvalidString, Message: msgInvalidPattern,
		})
	}
	if len(issues) > 0 {
		return OtelExportConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func defaultOtelExportConfig() OtelExportConfig {
	return OtelExportConfig{
		Endpoint:         defaultOtelEndpoint,
		Protocol:         defaultOtelProtocol,
		TimeoutMs:        defaultOtelTimeoutMs,
		MaxRequestBytes:  defaultOtelMaxBytes,
		MaxResponseBytes: defaultOtelMaxBytes,
		HeadersEnv:       defaultOtelHeadersEnv,
	}
}

func defaultToolsConfig() ToolsConfig {
	return ToolsConfig{
		StrictParams:         defaultToolsStrictParams,
		ParallelCalls:        leaf.ToolsRoundModeAuto,
		MaxCallsPerTurn:      defaultToolsMaxCallsTurn,
		MaxConcurrentCalls:   defaultToolsMaxConcurrent,
		MaxResponseCalls:     defaultToolsMaxResponseCalls,
		MaxCallArgumentBytes: defaultToolsMaxArgBytes,
		MaxRoundReplayBytes:  defaultToolsMaxReplayBytes,
		MaxResultTokens:      defaultToolsMaxResultTokens,
		FetchURL: FetchURLConfig{
			Enabled:           false,
			AllowedDomains:    []string{"deno.land", "docs.deno.com", "npmjs.com", "github.com", "stackoverflow.com"},
			TimeoutMs:         defaultFetchTimeoutMs,
			MaxResponseSizeKB: defaultFetchMaxRespKB,
		},
		GrepSearch: GrepSearchConfig{
			MaxResults:  defaultGrepMaxResults,
			ExcludeDirs: []string{".git", "node_modules", "dist", "coverage"},
		},
	}
}

func decodeToolsConfigValue(val Value, base Path) (ToolsConfig, error) {
	known := []string{
		keyStrictParams, keyParallelCalls, keyMaxCallsPerTurn, keyMaxConcurrentCalls,
		keyMaxResponseCalls, keyMaxCallArgumentBytes, keyMaxRoundReplayBytes,
		keyMaxResultTokens, keyFetchURL, keyGrepSearch, keyConfirmationTimeoutS,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolsConfig{}, &ValidationError{Issues: issues}
	}
	out := defaultToolsConfig()
	out.StrictParams, issues = optionalBool(kept, keyStrictParams, out.StrictParams, base, issues)
	out.ParallelCalls, issues = optionalEnumDefault(
		kept, keyParallelCalls, out.ParallelCalls, leaf.ParseToolsRoundMode, base, issues,
	)
	out.MaxCallsPerTurn, issues = optionalIntDefault(
		kept, keyMaxCallsPerTurn, out.MaxCallsPerTurn, rangeInt(minToolsMaxCalls, maxToolsMaxCalls), base, issues,
	)
	out.MaxConcurrentCalls, issues = optionalIntDefault(
		kept, keyMaxConcurrentCalls, out.MaxConcurrentCalls, rangeInt(minToolsMaxCalls, maxToolsMaxConcurrent), base,
		issues,
	)
	out.MaxResponseCalls, issues = optionalIntDefault(
		kept, keyMaxResponseCalls, out.MaxResponseCalls, rangeInt(minToolsMaxCalls, maxToolsMaxResponseCalls), base,
		issues,
	)
	out.MaxCallArgumentBytes, issues = optionalIntDefault(
		kept, keyMaxCallArgumentBytes, out.MaxCallArgumentBytes, rangeInt(minToolsArgBytes, maxToolsArgBytes), base,
		issues,
	)
	out.MaxRoundReplayBytes, issues = optionalIntDefault(
		kept, keyMaxRoundReplayBytes, out.MaxRoundReplayBytes, rangeInt(minToolsReplayBytes, maxToolsReplayBytes),
		base, issues,
	)
	out.MaxResultTokens, issues = optionalIntDefault(
		kept, keyMaxResultTokens, out.MaxResultTokens, rangeInt(minToolsResultTokens, maxToolsResultTokens), base,
		issues,
	)
	if fv, ok := kept[keyFetchURL]; ok {
		out.FetchURL, issues = decodeFetchURLConfig(fv, out.FetchURL, base.Append(KeySeg(keyFetchURL)), issues)
	}
	if gv, ok := kept[keyGrepSearch]; ok {
		out.GrepSearch, issues = decodeGrepSearchConfig(gv, out.GrepSearch, base.Append(KeySeg(keyGrepSearch)), issues)
	}
	out.ConfirmationTimeoutS, issues = optionalFloatField(
		kept, keyConfirmationTimeoutS, rangeFloat(minConfirmTimeoutS, maxConfirmTimeoutS), base, issues,
	)
	if len(issues) > 0 {
		return ToolsConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFetchURLConfig(val Value, fallback FetchURLConfig, base Path, issues []Issue) (FetchURLConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(
		val, []string{keyEnabled, keyAllowedDomains, keyTimeoutMs, keyMaxResponseSizeKB}, UnknownKeysStrip, base,
	)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.AllowedDomains, issues = optionalStringSliceDefault(kept, keyAllowedDomains, out.AllowedDomains, base, issues)
	out.TimeoutMs, issues = optionalFloatDefault(kept, keyTimeoutMs, out.TimeoutMs, floatBounds{}, base, issues)
	out.MaxResponseSizeKB, issues = optionalFloatDefault(
		kept, keyMaxResponseSizeKB, out.MaxResponseSizeKB, floatBounds{}, base, issues,
	)
	return out, issues
}

func decodeGrepSearchConfig(
	val Value,
	fallback GrepSearchConfig,
	base Path,
	issues []Issue,
) (GrepSearchConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyMaxResults, keyExcludeDirs}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.MaxResults, issues = optionalFloatDefault(kept, keyMaxResults, out.MaxResults, floatBounds{}, base, issues)
	out.ExcludeDirs, issues = optionalStringSliceDefault(kept, keyExcludeDirs, out.ExcludeDirs, base, issues)
	return out, issues
}

func defaultModelRegistryConfig() ModelRegistryConfig {
	return ModelRegistryConfig{
		Enabled:                   false,
		CatalogRefreshCron:        "0 */6 * * *",
		PricingRefreshCron:        "0 3 * * *",
		PriceStalenessMaxDays:     defaultModelRegPriceDays,
		RefreshTimeoutMs:          defaultModelRegTimeoutMs,
		RefreshOnStart:            false,
		Admission:                 ModelRegistryAdmission{TopN: defaultModelRegTopN, KeepNativeWhole: true},
		RoutePolicy:               RoutePolicyCheapest,
		RoutePolicyPriceTolerance: defaultModelRegPriceTol,
		RouteOrder:                map[string][]string{},
		BenchmarkSource: BenchmarkSourceConfig{
			Enabled:           true,
			DatasetURL:        "https://models.dev/models.json",
			TrackedBenchmarks: []string{benchmarkSweBenchVerified, benchmarkSweBenchPro, benchmarkGPQA},
			RefreshCron:       "0 5 * * 0",
			FetchTimeoutMs:    defaultBenchmarkFetchMs,
		},
		CostDivergenceTolerancePct: defaultModelRegCostTolPct,
		BenchmarkMap: map[leaf.TaskType][]string{
			leaf.TaskTypeFeature:  {benchmarkSweBenchVerified},
			leaf.TaskTypeBugfix:   {benchmarkSweBenchVerified},
			leaf.TaskTypeRefactor: {benchmarkSweBenchVerified, benchmarkSweBenchPro},
			leaf.TaskTypeTest:     {benchmarkSweBenchVerified},
			leaf.TaskTypeAnalysis: {benchmarkGPQA},
		},
		TaskTypeMap:     map[string]leaf.TaskType{},
		UsageTiebreak:   false,
		AdapterBaseURLs: map[string]string{},
	}
}

func decodeModelRegistryConfigValue(val Value, base Path) (ModelRegistryConfig, error) {
	known := []string{
		keyEnabled, "catalog_refresh_cron", "pricing_refresh_cron", "price_staleness_max_days",
		"refresh_timeout_ms", "refresh_on_start", keyAdmission, "route_policy",
		"route_policy_price_tolerance", keyRouteOrder, keyBenchmarkSource,
		"cost_divergence_tolerance_pct", keyBenchmarkMap, keyTaskTypeMap,
		"usage_tiebreak", keyAdapterBaseURLs,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ModelRegistryConfig{}, &ValidationError{Issues: issues}
	}
	out := defaultModelRegistryConfig()
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.CatalogRefreshCron, issues = optionalStringDefault(
		kept, "catalog_refresh_cron", out.CatalogRefreshCron, base, issues,
	)
	out.PricingRefreshCron, issues = optionalStringDefault(
		kept, "pricing_refresh_cron", out.PricingRefreshCron, base, issues,
	)
	out.PriceStalenessMaxDays, issues = optionalIntDefault(
		kept, "price_staleness_max_days", out.PriceStalenessMaxDays, minInt(1), base, issues,
	)
	out.RefreshTimeoutMs, issues = optionalIntDefault(
		kept, "refresh_timeout_ms", out.RefreshTimeoutMs, minInt(1), base, issues,
	)
	out.RefreshOnStart, issues = optionalBool(kept, "refresh_on_start", out.RefreshOnStart, base, issues)
	if av, ok := kept[keyAdmission]; ok {
		out.Admission, issues = decodeModelRegistryAdmission(
			av, out.Admission, base.Append(KeySeg(keyAdmission)), issues,
		)
	}
	out.RoutePolicy, issues = optionalEnumDefault(
		kept, "route_policy", out.RoutePolicy, ParseModelRegistryRoutePolicy, base, issues,
	)
	out.RoutePolicyPriceTolerance, issues = optionalFloatDefault(
		kept, "route_policy_price_tolerance", out.RoutePolicyPriceTolerance, minFloat(0), base, issues,
	)
	if _, ok := kept[keyRouteOrder]; ok {
		out.RouteOrder, issues = optionalStringSliceMap(kept, keyRouteOrder, base, issues)
	}
	if bv, ok := kept[keyBenchmarkSource]; ok {
		out.BenchmarkSource, issues = decodeBenchmarkSourceConfig(
			bv, out.BenchmarkSource, base.Append(KeySeg(keyBenchmarkSource)), issues,
		)
	}
	out.CostDivergenceTolerancePct, issues = optionalFloatDefault(
		kept, "cost_divergence_tolerance_pct", out.CostDivergenceTolerancePct, minFloat(0), base, issues,
	)
	if bmv, ok := kept[keyBenchmarkMap]; ok {
		out.BenchmarkMap, issues = decodeBenchmarkMap(bmv, base.Append(KeySeg(keyBenchmarkMap)), issues)
	}
	if tmv, ok := kept[keyTaskTypeMap]; ok {
		out.TaskTypeMap, issues = decodeTaskTypeMap(tmv, base.Append(KeySeg(keyTaskTypeMap)), issues)
	}
	out.UsageTiebreak, issues = optionalBool(kept, "usage_tiebreak", out.UsageTiebreak, base, issues)
	if _, ok := kept[keyAdapterBaseURLs]; ok {
		out.AdapterBaseURLs, issues = optionalStringMap(kept, keyAdapterBaseURLs, base, issues)
	}
	if len(issues) > 0 {
		return ModelRegistryConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeModelRegistryAdmission(
	val Value,
	fallback ModelRegistryAdmission,
	base Path,
	issues []Issue,
) (ModelRegistryAdmission, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{"top_n", "keep_native_whole"}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.TopN, issues = optionalIntDefault(kept, "top_n", out.TopN, minInt(1), base, issues)
	out.KeepNativeWhole, issues = optionalBool(kept, "keep_native_whole", out.KeepNativeWhole, base, issues)
	return out, issues
}

func decodeBenchmarkSourceConfig(
	val Value,
	fallback BenchmarkSourceConfig,
	base Path,
	issues []Issue,
) (BenchmarkSourceConfig, []Issue) {
	known := []string{keyEnabled, "dataset_url", "tracked_benchmarks", "refresh_cron", "fetch_timeout_ms"}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.DatasetURL, issues = optionalStringDefault(kept, "dataset_url", out.DatasetURL, base, issues)
	out.TrackedBenchmarks, issues = optionalStringSliceDefault(
		kept, "tracked_benchmarks", out.TrackedBenchmarks, base, issues,
	)
	out.RefreshCron, issues = optionalStringDefault(kept, "refresh_cron", out.RefreshCron, base, issues)
	out.FetchTimeoutMs, issues = optionalIntDefault(
		kept, "fetch_timeout_ms", out.FetchTimeoutMs, minInt(1), base, issues,
	)
	return out, issues
}

func decodeBenchmarkMap(val Value, base Path, issues []Issue) (map[leaf.TaskType][]string, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[leaf.TaskType][]string, len(val.Fields))
	for k, v := range val.Fields {
		kp := base.Append(KeySeg(k))
		tt, err := leaf.ParseTaskType(k)
		if err != nil {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidValue, Message: err.Error()})
			continue
		}
		if v.Kind != KindList {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidType, Message: msgExpectedArray})
			continue
		}
		list := make([]string, 0, len(v.Items))
		for i, item := range v.Items {
			if item.Kind != KindString {
				issues = append(issues, Issue{
					Path: kp.Append(IndexSeg(i)), Code: IssueInvalidType, Message: msgExpectedString,
				})
				continue
			}
			list = append(list, item.Text)
		}
		out[tt] = list
	}
	return out, issues
}

func decodeTaskTypeMap(val Value, base Path, issues []Issue) (map[string]leaf.TaskType, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]leaf.TaskType, len(val.Fields))
	for k, v := range val.Fields {
		tt, err := parseEnumField(v, base.Append(KeySeg(k)), leaf.ParseTaskType)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out[k] = tt
	}
	return out, issues
}
