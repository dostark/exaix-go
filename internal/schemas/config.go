package schemas

import (
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyTools             = "tools"
	keyOtelExport        = "otel_export"
	keyVerification      = "verification"
	keyLint              = "lint"
	keySystem            = "system"
	keyPaths             = "paths"
	keyAgents            = "agents"
	keyAI                = "ai"
	keyModelSizes        = "model_sizes"
	keyModelPresets      = "model_presets"
	keyMCP               = "mcp"
	keyBudgetEnforcement = "budget_enforcement"
	keyProviderStrategy  = "provider_strategy"
	keyModelRegistry     = "model_registry"
	keySessionDelegate   = "session_delegate"
	keyCliDelegate       = "cli_delegate"
	keyGuardrail         = "guardrail"
	keyDogfood           = "dogfood"
	keyPlanning          = "planning"
	keyDefaultSlot       = "default"
	keyFastSlot          = "fast"
	keyLocalSlot         = "local"
	modelSizeS           = "S"
	modelSizeM           = "M"
	modelSizeL           = "L"
	modelSizeXL          = "XL"
	sizeSCost            = 0.5
	sizeMCost            = 3.0
	sizeLCost            = 15.0
	sizeXLCost           = 75.0
	sizeSContext         = 8192
	sizeMContext         = 32000
	sizeLContext         = 128000
	sizeXLContext        = 200000
	defaultMaxDailyCost  = 5.0
	maxDailyCostLimit    = 1000.0
	keyMemory            = "memory"
	keyPortals           = "portals"
	keyTaskRouting       = "task_routing"
)

// VerificationConfig holds the [verification] configuration block.
type VerificationConfig struct {
	Lint LintSettings
}

// Config holds the decoded top-level Exaix configuration document.
type Config struct {
	Tools             ToolsConfig
	OtelExport        OtelExportConfig
	Verification      VerificationConfig
	System            SystemConfig
	Paths             PathsConfig
	Agents            AgentsConfig
	Skills            SkillsConfig
	AI                *AiConfig
	AIOpenRouter      AIOpenRouterConfig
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
}

// DecodeConfig decodes a TOML Exaix configuration file under limits.
func DecodeConfig(raw []byte, limits Limits) (Config, error) {
	val, err := DecodeTOML(raw, limits)
	if err != nil {
		return Config{}, err
	}
	return decodeConfigValue(val, nil)
}

func configKnownKeys() []string {
	return []string{
		keyTools, keyOtelExport, keyVerification, keySystem, keyPaths,
		"database", "watcher", keyAgents, keyMemory, keySkills, keyPortals,
		keyAI, keyBindings, keyCatalog, keyModels, keyModelSizes, keyModelPresets,
		"ai_endpoints", "ai_retry", "ai_timeout", "ai_anthropic", "ai_vertex", keyAIOpenRouter,
		keyMCP, "mcp_defaults", "quality_gate", "amendment", keyBudgetEnforcement, "budget",
		keyFlow, "max_flow_retry_cost_usd", "request_analysis", "rate_limiting", "git",
		keyProviderStrategy, keyRouting, keyModelRegistry, keySessionDelegate, keyCliDelegate,
		keyGuardrail, keyHitl, "providers", "mock", "ui", "cost_tracking", "health",
		"portal_knowledge", keyDogfood, "tokenizer", "execution", keyPlanning,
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
		Paths:            defaultPathsConfig(),
		Agents:           defaultAgentsConfig(),
		Skills:           defaultSkillsConfig(),
		AIOpenRouter:     defaultAIOpenRouterConfig(),
		ModelSizes:       defaultModelSizes(),
		MCP:              defaultMCPConfig(),
		ProviderStrategy: defaultProviderStrategyConfig(),
		Hitl:             defaultHitlConfig(),
		Dogfood:          DogfoodConfig{Context: defaultDogfoodContextConfig()},
		Planning:         defaultPlanningConfig(),
	}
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
	if orv, ok := kept[keyAIOpenRouter]; ok {
		out.AIOpenRouter, issues = decodeAIOpenRouterConfig(
			orv, out.AIOpenRouter, base.Append(KeySeg(keyAIOpenRouter)), issues,
		)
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
		cfg.Tools.MaxResponseCalls < cfg.Planning.MaxToolCallsPerRound {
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
	for chainName, chain := range cfg.ProviderStrategy.FallbackChains {
		for idx, target := range chain {
			if !slices.Contains(available, target) {
				issues = append(issues, Issue{
					Path: base.Append(KeySeg(keyProviderStrategy)).
						Append(KeySeg(keyFallbackChains)).
						Append(KeySeg(chainName)).
						Append(IndexSeg(idx)),
					Code:    IssueCustom,
					Message: fmt.Sprintf("unknown fallback target %q", target),
				})
			}
		}
	}
	return issues
}

func availableModelTargets(models map[string]NamedModelConfig, chains map[string][]string) []string {
	builtIn := []string{
		string(leaf.ProviderOllama),
		string(leaf.ProviderAnthropic),
		string(leaf.ProviderOpenAI),
		string(leaf.ProviderGoogle),
		string(leaf.ProviderVertex),
		string(leaf.ProviderOpenRouter),
		string(leaf.ProviderMock),
		defaultAgentModelName,
	}
	targets := make([]string, 0, len(builtIn)+len(models)+len(chains))
	targets = append(targets, builtIn...)
	for k := range models {
		targets = append(targets, k)
	}
	for k := range chains {
		targets = append(targets, k)
	}
	return targets
}

func defaultModelEntries() map[string]NamedModelConfig {
	return map[string]NamedModelConfig{
		keyDefaultSlot: {
			Provider:  string(leaf.ProviderGoogle),
			Model:     defaultFastModelName,
			TimeoutMs: Set(defaultAITimeoutMs),
		},
		keyFastSlot: {
			Provider:  string(leaf.ProviderGoogle),
			Model:     defaultFastModelName,
			TimeoutMs: Set(defaultAITimeoutMs),
		},
		keyLocalSlot: {
			Provider:  string(leaf.ProviderOllama),
			Model:     defaultLocalModelName,
			TimeoutMs: Set(defaultLocalTimeoutMs),
		},
	}
}

func deriveModelsFromAI(ai AiConfig) map[string]NamedModelConfig {
	model := ai.Model.Value
	if !ai.Model.IsSet() {
		if ai.Provider == string(leaf.ProviderOpenAIChat) {
			model = ""
		} else {
			model = defaultModelForProvider(ai.Provider)
		}
	}
	entry := NamedModelConfig{
		Provider:    ai.Provider,
		Model:       model,
		TimeoutMs:   ai.TimeoutMs,
		MaxTokens:   ai.MaxTokens,
		Temperature: ai.Temperature,
		Compatible:  ai.Compatible,
	}
	if ai.BaseURL.IsSet() && ai.BaseURL.Value != "" {
		entry.BaseURL = ai.BaseURL
	}
	return map[string]NamedModelConfig{
		keyDefaultSlot: entry,
		keyFastSlot:    entry,
		keyLocalSlot: {
			Provider:  string(leaf.ProviderOllama),
			Model:     defaultLocalModelName,
			TimeoutMs: Set(defaultLocalTimeoutMs),
		},
	}
}

func defaultModelForProvider(provider string) string {
	switch provider {
	case string(leaf.ProviderMock):
		return defaultMockModelName
	case string(leaf.ProviderOllama):
		return defaultLocalModelName
	default:
		return defaultFastModelName
	}
}

func decodeExplicitModels(
	kept map[string]Value,
	base Path,
) (models map[string]NamedModelConfig, present bool, issues []Issue) {
	mv, ok := kept[keyModels]
	if !ok {
		return nil, false, nil
	}
	p := base.Append(KeySeg(keyModels))
	if mv.Kind != KindMap {
		return nil, false, []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedObject}}
	}
	out := make(map[string]NamedModelConfig, len(mv.Fields))
	known := []string{keyProvider, keyModel, keyTimeoutMs, keyMaxTokens, keyTemperature, keyBaseURL, keyCompatible}
	for name, entryVal := range mv.Fields {
		ep := p.Append(KeySeg(name))
		ek, kIssues := decodeObjectKeys(entryVal, known, UnknownKeysStrip, ep)
		if entryVal.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		var entry NamedModelConfig
		entry.Provider, issues = requireNonEmptyString(ek, keyProvider, ep, issues)
		mField, mIssues := optionalStringField(ek, keyModel, ep, nil)
		issues = append(issues, mIssues...)
		if !mField.IsSet() && entry.Provider != string(leaf.ProviderOpenAIChat) {
			issues = append(issues, Issue{
				Path: ep.Append(KeySeg(keyModel)), Code: IssueCustom, Message: "Model is required for this provider",
			})
		}
		entry.Model = mField.Value
		entry.TimeoutMs, issues = optionalFloatField(ek, keyTimeoutMs, posFloat(), ep, issues)
		entry.MaxTokens, issues = optionalFloatField(ek, keyMaxTokens, posFloat(), ep, issues)
		tempBounds := rangeFloat(defaultAITemperatureMin, defaultAITemperatureMax)
		entry.Temperature, issues = optionalFloatField(ek, keyTemperature, tempBounds, ep, issues)
		entry.BaseURL, issues = optionalStringField(ek, keyBaseURL, ep, issues)
		if cv, hasCompat := ek[keyCompatible]; hasCompat {
			compat, err := decodeCompatibleChatOverrideValue(cv, ep.Append(KeySeg(keyCompatible)))
			if err != nil {
				issues = append(issues, extractIssues(err)...)
			} else {
				entry.Compatible = &compat
			}
		}
		out[name] = entry
	}
	return out, true, issues
}

func decodeVerificationConfig(val Value, base Path, issues []Issue) (VerificationConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyLint}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	out := VerificationConfig{Lint: defaultLintSettings()}
	if val.Kind != KindMap {
		return out, issues
	}
	if lv, ok := kept[keyLint]; ok {
		lintCfg, err := decodeLintSettingsValue(lv, base.Append(KeySeg(keyLint)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Lint = lintCfg
		}
	}
	return out, issues
}

func decodeSystemConfig(val Value, base Path, issues []Issue) (SystemConfig, []Issue) {
	known := []string{keyRoot, keyLogLevel, keyVersion, keySchemaVersion, keyAllowNet}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	out := SystemConfig{
		Root:          defaultSystemRoot,
		LogLevel:      leaf.LogLevelInfo,
		SchemaVersion: defaultWorkspaceSchemaVer,
	}
	if val.Kind != KindMap {
		return out, issues
	}
	out.Root, issues = optionalStringDefault(kept, keyRoot, out.Root, base, issues)
	out.LogLevel, issues = optionalEnumDefault(kept, keyLogLevel, out.LogLevel, leaf.ParseLogLevel, base, issues)
	out.Version, issues = optionalStringField(kept, keyVersion, base, issues)
	out.SchemaVersion, issues = optionalStringDefault(kept, keySchemaVersion, out.SchemaVersion, base, issues)
	if anv, ok := kept[keyAllowNet]; ok {
		p := base.Append(KeySeg(keyAllowNet))
		if anv.Kind != KindList {
			issues = append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
		} else {
			list := make([]string, 0, len(anv.Items))
			for i, item := range anv.Items {
				s, errs := validatePatternString(item, allowNetEntryPattern, p.Append(IndexSeg(i)))
				if len(errs) > 0 {
					issues = append(issues, errs...)
					continue
				}
				list = append(list, s)
			}
			out.AllowNet = list
			out.HasAllowNet = true
		}
	}
	return out, issues
}

func defaultPathsConfig() PathsConfig {
	return PathsConfig{
		Workspace: defaultPathWorkspace, Runtime: defaultPathRuntime, Memory: defaultPathMemory,
		Portals: defaultPathPortals, Blueprints: defaultPathBlueprints, Active: defaultPathActive,
		Archive: defaultPathArchive, Plans: defaultPathPlans, Requests: defaultPathRequests,
		Rejected: defaultPathRejected, Agents: defaultPathAgents, Flows: defaultPathFlows,
		WaitStates: defaultPathWaitStates, MemoryProjects: defaultPathMemoryProjects,
		MemoryExecution: defaultPathMemoryExecution, MemoryIndex: defaultPathMemoryIndex,
		MemorySkills: defaultPathMemorySkills, MemoryPending: defaultPathMemoryPending,
		MemoryTasks: defaultPathMemoryTasks, MemoryGlobal: defaultPathMemoryGlobal,
	}
}

func decodePathsConfig(val Value, fallback PathsConfig, base Path, issues []Issue) (PathsConfig, []Issue) {
	known := []string{
		"workspace", "runtime", keyMemory, keyPortals, "blueprints", "active", "archive",
		"plans", "requests", "rejected", "agents", keyFlows, "waitStates",
		"memoryProjects", "memoryExecution", "memoryIndex", "memorySkills",
		"memoryPending", "memoryTasks", "memoryGlobal",
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	targets := []struct {
		key string
		dst *string
	}{
		{"workspace", &out.Workspace},
		{"runtime", &out.Runtime},
		{keyMemory, &out.Memory},
		{keyPortals, &out.Portals},
		{"blueprints", &out.Blueprints},
		{"active", &out.Active},
		{"archive", &out.Archive},
		{"plans", &out.Plans},
		{"requests", &out.Requests},
		{"rejected", &out.Rejected},
		{"agents", &out.Agents},
		{keyFlows, &out.Flows},
		{"waitStates", &out.WaitStates},
		{"memoryProjects", &out.MemoryProjects},
		{"memoryExecution", &out.MemoryExecution},
		{"memoryIndex", &out.MemoryIndex},
		{"memorySkills", &out.MemorySkills},
		{"memoryPending", &out.MemoryPending},
		{"memoryTasks", &out.MemoryTasks},
		{"memoryGlobal", &out.MemoryGlobal},
	}
	for _, t := range targets {
		*t.dst, issues = optionalStringDefault(kept, t.key, *t.dst, base, issues)
	}
	return out, issues
}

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
		modelSizeS:  {MaxCostPerMTok: sizeSCost, MinContextWindow: sizeSContext, SupportsThinking: false},
		modelSizeM:  {MaxCostPerMTok: sizeMCost, MinContextWindow: sizeMContext, SupportsThinking: true},
		modelSizeL:  {MaxCostPerMTok: sizeLCost, MinContextWindow: sizeLContext, SupportsThinking: true},
		modelSizeXL: {MaxCostPerMTok: sizeXLCost, MinContextWindow: sizeXLContext, SupportsThinking: true},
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

func registerConfigDecoders(registry map[string]Decoder) {
	registry["config.LintSettingsSchema"] = structuredDecoder(decodeLintSettingsValue)
	registry["config.OtelExportConfigSchema"] = structuredDecoder(decodeOtelExportConfigValue)
	registry["config.ToolsConfigSchema"] = structuredDecoder(decodeToolsConfigValue)
	registry["config.ModelRegistryConfigSchema"] = structuredDecoder(decodeModelRegistryConfigValue)
	registry["config.ConfigSchema"] = func(raw []byte, limits Limits) (any, error) {
		return DecodeConfig(raw, limits)
	}
}
