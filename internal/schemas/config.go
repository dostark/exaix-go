package schemas

import (
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keySkills            = "skills"
	keyFlow              = "flow"
	keyHitl              = "hitl"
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
	keyLocalSlot         = "local"
	keyMemory            = "memory"
	keyPortals           = "portals"
	keyRoot              = "root"
	keyLogLevel          = "log_level"
	keySchemaVersion     = "schema_version"
	keyAllowNet          = "allow_net"
	keyFlows             = "flows"

	// Defaults.
	defaultSystemRoot          = "."
	defaultWorkspaceSchemaVer  = "1.6.0"
	defaultFlowPathStale       = "Flows"
	defaultPathWorkspace       = "Workspace"
	defaultPathRuntime         = ".exa"
	defaultPathMemory          = "Memory"
	defaultPathPortals         = "Portals"
	defaultPathBlueprints      = "Blueprints"
	defaultPathActive          = "Active"
	defaultPathArchive         = "Archive"
	defaultPathPlans           = "Plans"
	defaultPathRequests        = "Requests"
	defaultPathRejected        = "Rejected"
	defaultPathAgents          = "Agents"
	defaultPathFlows           = "Blueprints/Flows"
	defaultPathWaitStates      = "WaitStates"
	defaultPathMemoryProjects  = "Memory/Projects"
	defaultPathMemoryExecution = "Memory/Execution"
	defaultPathMemoryIndex     = "Memory/Index"
	defaultPathMemorySkills    = "Memory/Skills"
	defaultPathMemoryPending   = "Memory/Pending"
	defaultPathMemoryTasks     = "Memory/Tasks"
	defaultPathMemoryGlobal    = "Memory/Global"
	defaultFastModelName       = "gemini-3.8-flash"
	defaultLocalModelName      = "llama3.2"
	defaultMockModelName       = "mock-model"

	// Patterns.
	allowNetEntryPattern = `^[\w.-]+(:\d+)?$`

	// AI provider.
	defaultAITimeoutMs    = 30000.0
	defaultLocalTimeoutMs = 120000.0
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
		"ai_endpoints", "ai_retry", "ai_timeout", keyAIAnthropic, keyAIVertex, keyAIOpenRouter,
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
	out.ProviderOptions, issues = decodeProviderOptions(kept, base, issues)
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

func registerConfigDecoders(registry map[string]Decoder) {
	registry["config.LintSettingsSchema"] = structuredDecoder(decodeLintSettingsValue)
	registry["config.OtelExportConfigSchema"] = structuredDecoder(decodeOtelExportConfigValue)
	registry["config.ToolsConfigSchema"] = structuredDecoder(decodeToolsConfigValue)
	registry["config.ModelRegistryConfigSchema"] = structuredDecoder(decodeModelRegistryConfigValue)
	registry["config.ConfigSchema"] = func(raw []byte, limits Limits) (any, error) {
		return DecodeConfig(raw, limits)
	}
}
