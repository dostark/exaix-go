package schemas

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	keyCatalog  = "catalog"
	keyBindings = "bindings"
)

const (
	defaultMCPAgentRole = "system"
	keyPaths            = "paths"
)

const (
	keySystem = "system"
	keyMCP    = "mcp"
)

const (
	keyRateLimiting = "rate_limiting"

	keyTokenizer = "tokenizer"
)

const (
	keyPortalKnowledgeConfig = "portal_knowledge"

	keyQualityGate = "quality_gate"
)

const (
	keyMaxFlowRetryCostUSD = "max_flow_retry_cost_usd"

	keyMockProvider = "mock"
)

const (
	keyExecution = "execution"

	keyMCPDefaults = "mcp_defaults"
)

const (
	keyAmendment = "amendment"

	keyBudget = "budget"
)

const (
	keyAIRetry = "ai_retry"

	keyAITimeout = "ai_timeout"
)

const (
	// Config keys.
	keySecuritySection   = "security"
	keyPolicySection     = "policy"
	keyFlow              = "flow"
	keyHitl              = "hitl"
	keyOtelExport        = "otel_export"
	keyAI                = "ai"
	keyModelSizes        = "model_sizes"
	keyModelPresets      = "model_presets"
	keyBudgetEnforcement = "budget_enforcement"
	keyProviderStrategy  = "provider_strategy"
	keyModelRegistry     = "model_registry"
	keyCliDelegate       = "cli_delegate"
	keyGuardrail         = "guardrail"
	keyDogfood           = "dogfood"
	keyPlanning          = "planning"
	keyDatabase          = "database"
	keyWatcher           = "watcher"
	keyGit               = "git"
	keyUI                = "ui"
	keyCostTracking      = "cost_tracking"
	keyHealth            = "health"
	keyDelegates         = "delegates"

	// Defaults.
	defaultFlowPathStale = "Flows"

	keyAIEndpoints = "ai_endpoints"
)

// Config holds the decoded top-level Exaix configuration document.
type Config struct {
	Tools             ToolsConfig
	OtelExport        OtelExportConfig
	Verification      VerificationConfig
	Security          SecurityConfig
	System            SystemConfig
	Paths             PathsConfig
	Database          DatabaseConfig
	Watcher           WatcherConfig
	Git               GitConfig
	UI                UIConfig
	CostTracking      CostTrackingConfig
	Health            HealthConfig
	Agents            AgentsConfig
	Skills            SkillsConfig
	AI                *AiConfig
	ProviderOptions   map[string]Value
	Bindings          map[string]BindingSpec
	Catalog           *BindingCatalog
	Models            map[string]NamedModelConfig
	ModelSizes        map[string]ModelSizeProfile
	MCP               MCPConfig
	BudgetEnforcement *BudgetPolicy
	Flow              *FlowConfig
	ProviderStrategy  ProviderStrategyConfig
	ModelRegistry     *ModelRegistryConfig
	SessionDelegate   *SessionDelegateConfig
	CliDelegate       *CliDelegateConfig
	Guardrail         *GuardrailConfig
	Hitl              HitlConfig
	Dogfood           DogfoodConfig
	Planning          PlanningConfig
	Policy            PolicyConfig
	Memory            MemoryConfig
	Portals           []PortalPermissions
	AIEndpoints       map[string]string
	AIRetry           AIRetryConfig
	AITimeout         AITimeoutConfig
	MCPDefaults       MCPDefaultsConfig
	QualityGate       QualityGateConfig
	Amendment         AmendmentConfig
	Budget            *BudgetConfig
	// MaxFlowRetryCostUSD caps the cost of flow retries. An absent value leaves the guard off.
	MaxFlowRetryCostUSD Field[float64]
	RequestAnalysis     RequestAnalysisConfig
	RateLimiting        RateLimitingConfig
	Routing             RoutingConfig
	Providers           map[string]ProviderOverride
	Mock                MockProviderConfig
	PortalKnowledge     PortalKnowledgeConfig
	Tokenizer           TokenizerConfig
	Execution           ExecutionConfig
	React               ReactConfig
	Delegates           DelegatesConfig
	PhoneBridge         PhoneBridgeConfig
	LocalAPI            LocalAPIConfig
}

// DelegatesConfig holds the [delegates] section for opt-in Mode B host delegation.
type DelegatesConfig struct {
	Enabled bool
}

func defaultDelegatesConfig() DelegatesConfig {
	return DelegatesConfig{Enabled: false}
}

func decodeDelegatesConfig(
	val Value, fallback DelegatesConfig, base Path, issues []Issue,
) (DelegatesConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyEnabled}, UnknownKeysStrict, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	return out, issues
}

// DecodeConfig decodes a TOML Exaix configuration file under limits.
func DecodeConfig(raw []byte, limits Limits) (Config, error) {
	val, err := DecodeTOML(raw, limits)
	if err != nil {
		return Config{}, err
	}
	return decodeConfigValue(val, nil)
}

// DecodeConfigValue decodes a normalized configuration value under limits.
func DecodeConfigValue(value Value, limits Limits) (Config, error) {
	resolved := resolveLimits(limits)
	if err := checkConfigValueLimits(value, 0, resolved); err != nil {
		return Config{}, err
	}
	return decodeConfigValue(value, nil)
}

func checkConfigValueLimits(value Value, depth int, limits Limits) error {
	if err := checkDepthLimit(depth, limits.MaxNestingDepth); err != nil {
		return err
	}
	if len(value.Fields) > limits.MaxCollectionEntries {
		return collectionLimitError(objectCollection, limits.MaxCollectionEntries)
	}
	if len(value.Items) > limits.MaxCollectionEntries {
		return collectionLimitError(listCollection, limits.MaxCollectionEntries)
	}
	for _, child := range value.Fields {
		if err := checkConfigValueLimits(child, depth+1, limits); err != nil {
			return err
		}
	}
	for _, child := range value.Items {
		if err := checkConfigValueLimits(child, depth+1, limits); err != nil {
			return err
		}
	}
	return nil
}

func configKnownKeys() []string {
	return []string{
		keyTools, keyOtelExport, keyVerification, keySecuritySection, keySystem, keyPaths,
		keyDatabase, keyWatcher, keyAgents, keyMemory, keySkills, keyPortals,
		keyAI, keyBindings, keyCatalog, keyModels, keyModelSizes, keyModelPresets,
		"ai_endpoints", "ai_retry", "ai_timeout", keyAIAnthropic, keyAIVertex, keyAIOpenRouter,
		keyMCP, "mcp_defaults", "quality_gate", "amendment", keyBudgetEnforcement, "budget",
		keyFlow, "max_flow_retry_cost_usd", "request_analysis", "rate_limiting", keyGit,
		keyProviderStrategy, keyPolicySection, keyRouting, keyModelRegistry, keySessionDelegate, keyCliDelegate,
		keyGuardrail, keyHitl, "providers", "mock", keyUI, keyCostTracking, keyHealth,
		"portal_knowledge", keyDogfood, "tokenizer", "execution", keyPlanning, keyReact, keyDelegates,
		keyPhoneBridge, keyLocalAPI,
	}
}

func decodeConfigValue(val Value, base Path) (Config, error) {
	kept, issues := decodeObjectKeys(val, configKnownKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return Config{}, &ValidationError{Issues: issues}
	}
	out := defaultConfig()
	if _, hasRetired := kept[keyModelPresets]; hasRetired {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(keyModelPresets)),
			Code:    IssueInvalidType,
			Message: "model_presets was renamed to model_sizes: rename the section in your configuration",
		})
	}
	issues = decodeConfigCoreSections(kept, &out, base, issues)
	issues = decodeOperationalConfig(kept, &out, base, issues)
	issues = decodeRuntimeConfig(kept, &out, base, issues)
	issues = decodeGateConfig(kept, &out, base, issues)
	issues = decodeConfigOptionalSections(kept, &out, base, issues)
	explicitModels, hasModels, mIssues := decodeExplicitModels(kept, base)
	issues = append(issues, mIssues...)
	issues = append(issues, validateConfigRefinements(out, explicitModels, base)...)
	if len(issues) > 0 {
		return Config{}, &ValidationError{Issues: issues}
	}
	switch {
	case hasModels:
		out.Models = explicitModels
	case out.AI != nil:
		out.Models = deriveModelsFromAI(*out.AI)
	default:
		out.Models = defaultModelEntries()
	}
	return out, nil
}

func defaultConfig() Config {
	return Config{
		Tools:            defaultToolsConfig(),
		OtelExport:       defaultOtelExportConfig(),
		Verification:     VerificationConfig{Lint: defaultLintSettings()},
		Security:         defaultSecurityConfig(),
		Paths:            defaultPathsConfig(),
		Database:         defaultDatabaseConfig(),
		Watcher:          defaultWatcherConfig(),
		Git:              defaultGitConfig(),
		UI:               defaultUIConfig(),
		CostTracking:     defaultCostTrackingConfig(),
		Health:           defaultHealthConfig(),
		Agents:           defaultAgentsConfig(),
		Skills:           defaultSkillsConfig(),
		ModelSizes:       defaultModelSizes(),
		MCP:              defaultMCPConfig(),
		ProviderStrategy: defaultProviderStrategyConfig(),
		Hitl:             defaultHitlConfig(),
		Dogfood:          DogfoodConfig{Context: defaultDogfoodContextConfig()},
		Planning:         defaultPlanningConfig(),
		Policy:           defaultPolicyConfig(),
		Memory:           defaultMemoryConfig(),
		Portals:          []PortalPermissions{},
		AIEndpoints:      map[string]string{},
		AIRetry:          defaultAIRetryConfig(),
		AITimeout:        AITimeoutConfig{DefaultMs: DefaultAITimeoutMs},
		MCPDefaults:      MCPDefaultsConfig{AgentRole: defaultMCPAgentRole},
		QualityGate:      defaultQualityGateConfig(),
		Amendment:        defaultAmendmentConfig(),
		RequestAnalysis:  defaultRequestAnalysisConfig(),
		RateLimiting:     defaultRateLimitingConfig(),
		Routing:          defaultRoutingConfig(),
		Providers:        map[string]ProviderOverride{},
		Mock:             defaultMockProviderConfig(),
		PortalKnowledge:  defaultPortalKnowledgeConfig(),
		Tokenizer:        defaultTokenizerConfig(),
		Execution:        defaultExecutionConfig(),
		React:            defaultReactConfig(),
		Delegates:        defaultDelegatesConfig(),
		PhoneBridge:      defaultPhoneBridgeConfig(),
		LocalAPI:         defaultLocalAPIConfig(),
	}
}

func decodeOperationalConfig(kept map[string]Value, out *Config, base Path, issues []Issue) []Issue {
	out.Database, issues = decodeConfigBlock(kept, keyDatabase, out.Database, base, issues, decodeDatabaseConfig)
	out.Watcher, issues = decodeConfigBlock(kept, keyWatcher, out.Watcher, base, issues, decodeWatcherConfig)
	out.Git, issues = decodeConfigBlock(kept, keyGit, out.Git, base, issues, decodeGitConfig)
	out.UI, issues = decodeConfigBlock(kept, keyUI, out.UI, base, issues, decodeUIConfig)
	out.CostTracking, issues = decodeConfigBlock(
		kept, keyCostTracking, out.CostTracking, base, issues, decodeCostTrackingConfig,
	)
	out.Health, issues = decodeConfigBlock(kept, keyHealth, out.Health, base, issues, decodeHealthConfig)
	return issues
}

func decodeRuntimeConfig(kept map[string]Value, out *Config, base Path, issues []Issue) []Issue {
	out.Memory, issues = decodeConfigBlock(kept, keyMemory, out.Memory, base, issues, decodeMemoryConfig)
	if pv, ok := kept[keyPortals]; ok {
		out.Portals, issues = decodeList(pv, base.Append(KeySeg(keyPortals)), decodePortalPermissionsValue, issues)
	}
	if _, ok := kept[keyAIEndpoints]; ok {
		out.AIEndpoints, issues = optionalStringMap(kept, keyAIEndpoints, base, issues)
	}
	out.AIRetry, issues = decodeConfigBlock(kept, keyAIRetry, out.AIRetry, base, issues, decodeAIRetryConfig)
	out.AITimeout, issues = decodeConfigBlock(kept, keyAITimeout, out.AITimeout, base, issues, decodeAITimeoutConfig)
	if pv, ok := kept[keyProviders]; ok {
		out.Providers, issues = decodeProviderOverrides(pv, base.Append(KeySeg(keyProviders)), issues)
	}
	out.Mock, issues = decodeConfigBlock(kept, keyMockProvider, out.Mock, base, issues, decodeMockProviderConfig)
	out.RateLimiting, issues = decodeConfigBlock(
		kept, keyRateLimiting, out.RateLimiting, base, issues, decodeRateLimitingConfig,
	)
	out.Routing, issues = decodeConfigBlock(kept, keyRouting, out.Routing, base, issues, decodeRoutingConfig)
	return issues
}

func decodeGateConfig(kept map[string]Value, out *Config, base Path, issues []Issue) []Issue {
	out.MCPDefaults, issues = decodeConfigBlock(
		kept, keyMCPDefaults, out.MCPDefaults, base, issues, decodeMCPDefaultsConfig,
	)
	out.QualityGate, issues = decodeConfigBlock(
		kept, keyQualityGate, out.QualityGate, base, issues, decodeQualityGateConfig,
	)
	out.Amendment, issues = decodeConfigBlock(kept, keyAmendment, out.Amendment, base, issues, decodeAmendmentConfig)
	out.Budget, issues = decodeOptionalPtr(kept, keyBudget, base, decodeBudgetConfigValue, issues)
	out.MaxFlowRetryCostUSD, issues = optionalFloatField(kept, keyMaxFlowRetryCostUSD, minFloat(0), base, issues)
	out.RequestAnalysis, issues = decodeConfigBlock(
		kept, keyRequestAnalysis, out.RequestAnalysis, base, issues, decodeRequestAnalysisConfig,
	)
	out.PortalKnowledge, issues = decodeConfigBlock(
		kept, keyPortalKnowledgeConfig, out.PortalKnowledge, base, issues, decodePortalKnowledgeConfig,
	)
	out.Tokenizer, issues = decodeConfigBlock(kept, keyTokenizer, out.Tokenizer, base, issues, decodeTokenizerConfig)
	out.Execution, issues = decodeConfigBlock(kept, keyExecution, out.Execution, base, issues, decodeExecutionConfig)
	out.React, issues = decodeConfigBlock(kept, keyReact, out.React, base, issues, decodeReactConfig)
	out.Delegates, issues = decodeConfigBlock(kept, keyDelegates, out.Delegates, base, issues, decodeDelegatesConfig)
	out.PhoneBridge, issues = decodeConfigBlock(
		kept, keyPhoneBridge, out.PhoneBridge, base, issues, decodePhoneBridgeConfig,
	)
	out.LocalAPI, issues = decodeConfigBlock(
		kept, keyLocalAPI, out.LocalAPI, base, issues, decodeLocalAPIConfig,
	)
	return issues
}

func decodeConfigCoreSections(kept map[string]Value, out *Config, base Path, issues []Issue) []Issue {
	if tools, next := decodeOptionalPtr(kept, keyTools, base, decodeToolsConfigValue, issues); tools != nil {
		out.Tools = *tools
		issues = next
	} else {
		issues = next
	}
	if otel, next := decodeOptionalPtr(kept, keyOtelExport, base, decodeOtelExportConfigValue, issues); otel != nil {
		out.OtelExport = *otel
		issues = next
	} else {
		issues = next
	}
	if vv, ok := kept[keyVerification]; ok {
		out.Verification, issues = decodeVerificationConfig(vv, base.Append(KeySeg(keyVerification)), issues)
	}
	out.Security, issues = decodeConfigBlock(
		kept, keySecuritySection, out.Security, base, issues, decodeSecurityConfig,
	)
	if sv, ok := kept[keySystem]; !ok {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keySystem)), Code: IssueInvalidType, Message: msgExpectedObject,
		})
	} else {
		out.System, issues = decodeSystemConfig(sv, base.Append(KeySeg(keySystem)), issues)
	}
	return decodeConfigBehaviorSections(kept, out, base, issues)
}

func decodeConfigBehaviorSections(kept map[string]Value, out *Config, base Path, issues []Issue) []Issue {
	if pv, ok := kept[keyPaths]; ok {
		out.Paths, issues = decodePathsConfig(pv, out.Paths, base.Append(KeySeg(keyPaths)), issues)
	}
	if av, ok := kept[keyAgents]; ok {
		out.Agents, issues = decodeAgentsConfig(av, out.Agents, base.Append(KeySeg(keyAgents)), issues)
	}
	if skv, ok := kept[keySkills]; ok {
		out.Skills, issues = decodeSkillsConfig(skv, out.Skills, base.Append(KeySeg(keySkills)), issues)
	}
	if plv, ok := kept[keyPlanning]; ok {
		out.Planning, issues = decodePlanningConfig(plv, out.Planning, base.Append(KeySeg(keyPlanning)), issues)
	}
	if psv, ok := kept[keyProviderStrategy]; ok {
		out.ProviderStrategy, issues = decodeProviderStrategyConfig(
			psv, out.ProviderStrategy, base.Append(KeySeg(keyProviderStrategy)), issues,
		)
	}
	if dv, ok := kept[keyDogfood]; ok {
		out.Dogfood, issues = decodeDogfoodConfig(dv, out.Dogfood, base.Append(KeySeg(keyDogfood)), issues)
	}
	return issues
}

func decodeConfigOptionalSections(kept map[string]Value, out *Config, base Path, issues []Issue) []Issue {
	out.AI, issues = decodeOptionalPtr(kept, keyAI, base, decodeAiConfigValue, issues)
	out.ProviderOptions, issues = decodeProviderOptions(kept, base, issues)
	if pv, ok := kept[keyPolicySection]; ok {
		policy, err := decodePolicyConfigValue(pv, base.Append(KeySeg(keyPolicySection)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Policy = policy
		}
	}
	if bv, ok := kept[keyBindings]; ok {
		tbl, err := decodeBindingsTableValue(bv, base.Append(KeySeg(keyBindings)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Bindings = tbl
		}
	}
	out.Catalog, issues = decodeOptionalPtr(kept, keyCatalog, base, decodeBindingCatalogValue, issues)
	if msv, ok := kept[keyModelSizes]; ok {
		out.ModelSizes, issues = decodeModelSizesMap(msv, base.Append(KeySeg(keyModelSizes)), issues)
	}
	if mcpv, ok := kept[keyMCP]; ok {
		out.MCP, issues = decodeMCPConfig(mcpv, out.MCP, base.Append(KeySeg(keyMCP)), issues)
	}
	out.BudgetEnforcement, issues = decodeOptionalPtr(kept, keyBudgetEnforcement, base, decodeBudgetPolicyValue, issues)
	out.Flow, issues = decodeOptionalPtr(kept, keyFlow, base, decodeFlowConfigValue, issues)
	out.ModelRegistry, issues = decodeOptionalPtr(kept, keyModelRegistry, base, decodeModelRegistryConfigValue, issues)
	out.SessionDelegate, issues = decodeOptionalPtr(
		kept, keySessionDelegate, base, decodeSessionDelegateConfigValue, issues,
	)
	out.CliDelegate, issues = decodeOptionalPtr(kept, keyCliDelegate, base, decodeCliDelegateConfigValue, issues)
	out.Guardrail, issues = decodeOptionalPtr(kept, keyGuardrail, base, decodeGuardrailConfigValue, issues)
	if hv, ok := kept[keyHitl]; ok {
		out.Hitl, issues = decodeHitlConfig(hv, out.Hitl, base.Append(KeySeg(keyHitl)), issues)
	}
	return issues
}

func validateConfigRefinements(cfg Config, explicitModels map[string]NamedModelConfig, base Path) []Issue {
	var issues []Issue
	if cfg.Tools.MaxResponseCalls < cfg.Tools.MaxCallsPerTurn ||
		float64(cfg.Tools.MaxResponseCalls) < cfg.Planning.MaxToolCallsPerRound {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyTools)).Append(KeySeg(keyMaxResponseCalls)),
			Code: IssueCustom,
			Message: fmt.Sprintf(
				"tools.max_response_calls (%d) must be at least the loop caps",
				cfg.Tools.MaxResponseCalls,
			),
		})
	}
	if cfg.Paths.Flows == defaultFlowPathStale {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(keyPaths)).Append(KeySeg(keyFlows)),
			Code:    IssueCustom,
			Message: "paths.flows cannot use the retired default value Flows",
		})
	}
	available := availableModelTargets(explicitModels, cfg.ProviderStrategy.FallbackChains)
	if cfg.Agents.DefaultModel != "" && !slices.Contains(available, cfg.Agents.DefaultModel) {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(keyAgents)).Append(KeySeg(keyDefaultModel)),
			Code:    IssueCustom,
			Message: fmt.Sprintf("default_model %q not found in models or fallback_chains", cfg.Agents.DefaultModel),
		})
	}
	if cfg.RateLimiting.maxCostPerDayNonFinite {
		issue := Issue{
			Path:    base.Append(KeySeg(keyRateLimiting)).Append(KeySeg(keyMaxCostPerDay)),
			Code:    IssueInvalidType,
			Message: msgExpectedNumber,
		}
		if paidConfigProfile(cfg) {
			issue.Code, issue.Message = IssueCustom, "paid_cap_required"
		}
		issues = append(issues, issue)
	}
	return validateFallbackChainRefinements(cfg, available, base, issues)
}

func validateFallbackChainRefinements(
	cfg Config, available []string, base Path, issues []Issue,
) []Issue {
	chainBase := base.Append(KeySeg(keyProviderStrategy)).Append(KeySeg(keyFallbackChains))
	for _, chainName := range slices.Sorted(maps.Keys(cfg.ProviderStrategy.FallbackChains)) {
		issues = validateOneFallbackChain(cfg.ProviderStrategy.FallbackChains, available, chainBase, chainName, issues)
	}
	return issues
}

func validateOneFallbackChain(
	chains map[string][]string, available []string, chainBase Path, chainName string, issues []Issue,
) []Issue {
	chain := chains[chainName]
	if invalidFallbackChain(chains, chainName) {
		issues = append(issues, Issue{
			Path: chainBase.Append(KeySeg(chainName)), Code: IssueCustom, Message: "fallback_chain_invalid",
		})
	}
	for idx, target := range chain {
		if strings.TrimSpace(target) == "" || slices.Contains(available, target) {
			continue
		}
		issues = append(issues, Issue{
			Path:    chainBase.Append(KeySeg(chainName)).Append(IndexSeg(idx)),
			Code:    IssueCustom,
			Message: fmt.Sprintf("unknown fallback target %q", target),
		})
	}
	return issues
}

func invalidFallbackChain(chains map[string][]string, chainName string) bool {
	flattened, ok := flattenFallbackTargets(chains, chainName, map[string]bool{})
	if !ok || len(flattened) > MaxFallbackChainLength {
		return true
	}
	return fallbackTargetsDuplicate(flattened)
}

func flattenFallbackTargets(
	chains map[string][]string, name string, visiting map[string]bool,
) ([]string, bool) {
	if visiting[name] {
		return nil, false
	}
	visiting[name] = true
	defer delete(visiting, name)
	targets := chains[name]
	flattened := make([]string, 0, len(targets))
	for _, target := range targets {
		if strings.TrimSpace(target) == "" {
			return nil, false
		}
		if _, nested := chains[target]; nested {
			child, ok := flattenFallbackTargets(chains, target, visiting)
			if !ok {
				return nil, false
			}
			flattened = append(flattened, child...)
		} else {
			flattened = append(flattened, target)
		}
		if len(flattened) > MaxFallbackChainLength {
			return nil, false
		}
	}
	return flattened, true
}

func fallbackTargetsDuplicate(targets []string) bool {
	seen := make(map[string]bool, len(targets))
	for _, target := range targets {
		if seen[target] {
			return true
		}
		seen[target] = true
	}
	return false
}
