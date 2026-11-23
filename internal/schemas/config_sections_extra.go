package schemas

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyRoots          = "roots"
	keyPath           = "path"
	keyMaxPrice       = "max_price"
	keyMandatoryRules = "mandatory_rules"
	keyQuantizations  = "quantizations"
	keySiteURL        = "site_url"

	// Defaults.
	defaultOpenRouterKeyEnv   = "OPENROUTER_API_KEY"
	defaultOpenRouterSiteName = "Exaix"
	defaultOpenRouterSiteURL  = "https://exaix.dev"

	// Flow.
	defaultFlowMaxGateEvals = 10
	minFlowGateEvals        = 2
	maxFlowGateEvals        = 100
	minFlowNsPromptBytes    = 1024
	maxFlowNsPromptBytes    = 65536

	// OpenRouter.
	maxOpenRouterModels = 3

	// Skills.
	defaultSkillsContextBudgetChars = 32000
	defaultSkillsMaxKeywords        = 32
	maxSkillsKeywords               = 256
	defaultSkillsMainMaxBytes       = 262144
	minSkillsMainMaxBytes           = 1024
	maxSkillsMainMaxBytes           = 4194304
	defaultSkillsMatchThreshold     = 0.3
	defaultSkillsMaxPerRequest      = 5
	defaultSkillsRefMaxBytes        = 65536
	defaultSkillsRefMaxChars        = 16384
	defaultSkillsRefMaxCount        = 16
	maxSkillsRefCount               = 256
	defaultSkillsRefTotalMaxBytes   = 262144
	defaultSkillsKeywordSaturation  = 2
	maxSkillsSaturation             = 20
	defaultSkillsSidecarMaxBytes    = 65536
	minSkillsSidecarBytes           = 256
	maxSkillsSidecarBytes           = 1048576
	defaultSkillsSnapshotMaxBytes   = 524288
	maxSkillsSnapshotBytes          = 8388608
	defaultSkillsMinWordChars       = 4
	minSkillsWordChars              = 2
	maxSkillsWordChars              = 16
)

// SkillConfigRoot holds one ordered skill root entry under [skills.roots].
type SkillConfigRoot struct {
	Kind leaf.SkillRootKind
	Path string
}

// SkillsConfig holds the [skills] configuration section.
type SkillsConfig struct {
	MaxPerRequest          int
	MatchThreshold         float64
	InjectInPrompt         bool
	LogMatchedIDs          bool
	ContextBudgetChars     int
	RenderMode             leaf.SkillRenderMode
	Roots                  []SkillConfigRoot
	HasRoots               bool
	MainMaxBytes           int
	SidecarMaxBytes        int
	ReferenceMaxBytes      int
	ReferenceMaxChars      int
	ReferenceMaxCount      int
	ReferenceTotalMaxBytes int
	SnapshotMaxBytes       int
	FallbackMinWordChars   int
	FallbackMaxKeywords    int
	KeywordMatchSaturation int
}

// FlowConfig holds the optional [flow] configuration section.
type FlowConfig struct {
	MaxGateEvaluations      int
	NamespacePromptMaxBytes Field[int]
}

// OpenRouterMaxPrice holds optional OpenRouter per-million-token ceilings.
type OpenRouterMaxPrice struct {
	Prompt     Field[float64]
	Completion Field[float64]
	Request    Field[float64]
	Image      Field[float64]
}

// OpenRouterProviderRouting holds [ai_openrouter.routing.provider] settings.
type OpenRouterProviderRouting struct {
	Order             []string
	Only              []string
	Ignore            []string
	Sort              Field[string]
	RequireParameters Field[bool]
	AllowFallbacks    Field[bool]
	Quantizations     []string
	MaxPrice          *OpenRouterMaxPrice
}

// OpenRouterRoutingConfig holds [ai_openrouter.routing] settings.
type OpenRouterRoutingConfig struct {
	Models         []string
	Provider       *OpenRouterProviderRouting
	ZDR            Field[bool]
	DataCollection Field[string]
}

// AIOpenRouterConfig holds the [ai_openrouter] configuration section.
type AIOpenRouterConfig struct {
	APIKeyEnv    string
	SiteName     string
	SiteURL      string
	CacheControl bool
	Routing      *OpenRouterRoutingConfig
}

// HitlRule holds one per-action HITL approval policy rule.
type HitlRule struct {
	Tool           string
	BranchPattern  Field[string]
	PathPattern    Field[string]
	CommandPattern Field[string]
	Tables         []string
	Reason         Field[string]
}

// HitlConfig holds the [hitl] configuration section.
type HitlConfig struct {
	Enabled        bool
	MandatoryRules []HitlRule
}

func defaultSkillsConfig() SkillsConfig {
	return SkillsConfig{
		MaxPerRequest:          defaultSkillsMaxPerRequest,
		MatchThreshold:         defaultSkillsMatchThreshold,
		InjectInPrompt:         true,
		LogMatchedIDs:          true,
		ContextBudgetChars:     defaultSkillsContextBudgetChars,
		RenderMode:             leaf.SkillRenderModeFull,
		MainMaxBytes:           defaultSkillsMainMaxBytes,
		SidecarMaxBytes:        defaultSkillsSidecarMaxBytes,
		ReferenceMaxBytes:      defaultSkillsRefMaxBytes,
		ReferenceMaxChars:      defaultSkillsRefMaxChars,
		ReferenceMaxCount:      defaultSkillsRefMaxCount,
		ReferenceTotalMaxBytes: defaultSkillsRefTotalMaxBytes,
		SnapshotMaxBytes:       defaultSkillsSnapshotMaxBytes,
		FallbackMinWordChars:   defaultSkillsMinWordChars,
		FallbackMaxKeywords:    defaultSkillsMaxKeywords,
		KeywordMatchSaturation: defaultSkillsKeywordSaturation,
	}
}

func decodeSkillsConfig(
	val Value,
	fallback SkillsConfig,
	base Path,
	issues []Issue,
) (SkillsConfig, []Issue) {
	known := []string{
		"max_per_request", "match_threshold", "inject_in_prompt", "log_matched_ids",
		"context_budget_chars", "render_mode", keyRoots, "main_max_bytes",
		"sidecar_max_bytes", "reference_max_bytes", "reference_max_chars",
		"reference_max_count", "reference_total_max_bytes", "snapshot_max_bytes",
		"fallback_min_word_chars", "fallback_max_keywords", "keyword_match_saturation",
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.MaxPerRequest, issues = optionalIntDefault(
		kept, "max_per_request", out.MaxPerRequest, minInt(1), base, issues,
	)
	out.MatchThreshold, issues = optionalFloatDefault(
		kept, "match_threshold", out.MatchThreshold, rangeFloat(0, 1), base, issues,
	)
	out.InjectInPrompt, issues = optionalBool(kept, "inject_in_prompt", out.InjectInPrompt, base, issues)
	out.LogMatchedIDs, issues = optionalBool(kept, "log_matched_ids", out.LogMatchedIDs, base, issues)
	out.ContextBudgetChars, issues = optionalIntDefault(
		kept, "context_budget_chars", out.ContextBudgetChars, minInt(0), base, issues,
	)
	out.RenderMode, issues = optionalEnumDefault(
		kept, "render_mode", out.RenderMode, leaf.ParseSkillRenderMode, base, issues,
	)
	if rv, ok := kept[keyRoots]; ok {
		out.Roots, issues = decodeSkillConfigRoots(rv, base.Append(KeySeg(keyRoots)), issues)
		out.HasRoots = true
	}
	return decodeSkillsCaps(kept, out, base, issues)
}

func decodeSkillsCaps(
	kept map[string]Value,
	out SkillsConfig,
	base Path,
	issues []Issue,
) (SkillsConfig, []Issue) {
	out.MainMaxBytes, issues = optionalIntDefault(
		kept, "main_max_bytes", out.MainMaxBytes, rangeInt(minSkillsMainMaxBytes, maxSkillsMainMaxBytes), base, issues,
	)
	out.SidecarMaxBytes, issues = optionalIntDefault(
		kept, "sidecar_max_bytes", out.SidecarMaxBytes,
		rangeInt(minSkillsSidecarBytes, maxSkillsSidecarBytes), base, issues,
	)
	out.ReferenceMaxBytes, issues = optionalIntDefault(
		kept, "reference_max_bytes", out.ReferenceMaxBytes,
		rangeInt(minSkillsSidecarBytes, maxSkillsSidecarBytes), base, issues,
	)
	out.ReferenceMaxChars, issues = optionalIntDefault(
		kept, "reference_max_chars", out.ReferenceMaxChars,
		rangeInt(minSkillsSidecarBytes, maxSkillsSidecarBytes), base, issues,
	)
	out.ReferenceMaxCount, issues = optionalIntDefault(
		kept, "reference_max_count", out.ReferenceMaxCount, rangeInt(0, maxSkillsRefCount), base, issues,
	)
	out.ReferenceTotalMaxBytes, issues = optionalIntDefault(
		kept, "reference_total_max_bytes", out.ReferenceTotalMaxBytes,
		rangeInt(minSkillsSidecarBytes, maxSkillsMainMaxBytes), base, issues,
	)
	out.SnapshotMaxBytes, issues = optionalIntDefault(
		kept, "snapshot_max_bytes", out.SnapshotMaxBytes,
		rangeInt(minSkillsMainMaxBytes, maxSkillsSnapshotBytes), base, issues,
	)
	out.FallbackMinWordChars, issues = optionalIntDefault(
		kept, "fallback_min_word_chars", out.FallbackMinWordChars,
		rangeInt(minSkillsWordChars, maxSkillsWordChars), base, issues,
	)
	out.FallbackMaxKeywords, issues = optionalIntDefault(
		kept, "fallback_max_keywords", out.FallbackMaxKeywords, rangeInt(1, maxSkillsKeywords), base, issues,
	)
	out.KeywordMatchSaturation, issues = optionalIntDefault(
		kept, "keyword_match_saturation", out.KeywordMatchSaturation, rangeInt(1, maxSkillsSaturation), base, issues,
	)
	return out, issues
}

func parseConfigurableSkillRootKind(raw string) (leaf.SkillRootKind, error) {
	switch leaf.SkillRootKind(raw) {
	case leaf.SkillRootBlueprint, leaf.SkillRootLearned, leaf.SkillRootProject, leaf.SkillRootDogfood:
		return leaf.SkillRootKind(raw), nil
	default:
		return "", fmt.Errorf("invalid configurable skill root kind %q", raw)
	}
}

func decodeSkillConfigRoots(val Value, base Path, issues []Issue) ([]SkillConfigRoot, []Issue) {
	if val.Kind != KindList {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]SkillConfigRoot, 0, len(val.Items))
	for i, item := range val.Items {
		ip := base.Append(IndexSeg(i))
		kept, kIssues := decodeObjectKeys(item, []string{keyKind, keyPath}, UnknownKeysStrict, ip)
		if item.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		issues = append(issues, kIssues...)
		var root SkillConfigRoot
		root.Kind, issues = requireEnum(kept, keyKind, parseConfigurableSkillRootKind, ip, issues)
		root.Path, issues = requireNonEmptyString(kept, keyPath, ip, issues)
		out = append(out, root)
	}
	return out, issues
}

func decodeFlowConfigValue(val Value, base Path) (FlowConfig, error) {
	known := []string{"max_gate_evaluations", "namespace_prompt_max_bytes"}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowConfig{}, &ValidationError{Issues: issues}
	}
	out := FlowConfig{MaxGateEvaluations: defaultFlowMaxGateEvals}
	out.MaxGateEvaluations, issues = optionalIntDefault(
		kept, "max_gate_evaluations", out.MaxGateEvaluations,
		rangeInt(minFlowGateEvals, maxFlowGateEvals), base, issues,
	)
	out.NamespacePromptMaxBytes, issues = optionalIntField(
		kept, "namespace_prompt_max_bytes", rangeInt(minFlowNsPromptBytes, maxFlowNsPromptBytes), base, issues,
	)
	if len(issues) > 0 {
		return FlowConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// DecodeOpenRouterOptions decodes an OpenRouter provider-options value from Config.ProviderOptions.
func DecodeOpenRouterOptions(val Value) (AIOpenRouterConfig, error) {
	cfg, issues := decodeAIOpenRouterConfig(val, defaultAIOpenRouterConfig(), nil, nil)
	if len(issues) > 0 {
		return AIOpenRouterConfig{}, &ValidationError{Issues: issues}
	}
	return cfg, nil
}

func decodeProviderOptions(
	kept map[string]Value,
	base Path,
	issues []Issue,
) (map[string]Value, []Issue) {
	specs := []struct {
		section  string
		provider string
		validate func(Value, Path, []Issue) []Issue
	}{
		{
			section:  keyAIOpenRouter,
			provider: string(leaf.ProviderOpenRouter),
			validate: func(v Value, p Path, iss []Issue) []Issue {
				_, next := decodeAIOpenRouterConfig(v, defaultAIOpenRouterConfig(), p, iss)
				return next
			},
		},
		{
			section:  keyAIAnthropic,
			provider: string(leaf.ProviderAnthropic),
			validate: validateAIAnthropicOptions,
		},
		{
			section:  keyAIVertex,
			provider: string(leaf.ProviderVertex),
			validate: validateAIVertexOptions,
		},
	}
	var out map[string]Value
	for _, spec := range specs {
		v, ok := kept[spec.section]
		if !ok {
			continue
		}
		issues = spec.validate(v, base.Append(KeySeg(spec.section)), issues)
		if out == nil {
			out = make(map[string]Value)
		}
		out[spec.provider] = v
	}
	return out, issues
}

func validateAIAnthropicOptions(val Value, base Path, issues []Issue) []Issue {
	known := []string{"api_version", keyDefaultModel, "max_tokens_default", "thinking_default"}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return issues
	}
	_, issues = optionalStringField(kept, "api_version", base, issues)
	_, issues = optionalStringField(kept, keyDefaultModel, base, issues)
	_, issues = optionalFloatField(kept, "max_tokens_default", posFloat(), base, issues)
	_, issues = optionalBoolField(kept, "thinking_default", base, issues)
	return issues
}

func validateAIVertexOptions(val Value, base Path, issues []Issue) []Issue {
	known := []string{"service_account_env", "region"}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return issues
	}
	_, issues = optionalStringField(kept, "service_account_env", base, issues)
	_, issues = optionalStringField(kept, "region", base, issues)
	return issues
}

func defaultAIOpenRouterConfig() AIOpenRouterConfig {
	return AIOpenRouterConfig{
		APIKeyEnv:    defaultOpenRouterKeyEnv,
		SiteName:     defaultOpenRouterSiteName,
		SiteURL:      defaultOpenRouterSiteURL,
		CacheControl: true,
	}
}

func decodeAIOpenRouterConfig(
	val Value,
	fallback AIOpenRouterConfig,
	base Path,
	issues []Issue,
) (AIOpenRouterConfig, []Issue) {
	known := []string{"api_key_env", "site_name", keySiteURL, "cache_control", keyRouting}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.APIKeyEnv, issues = optionalStringDefault(kept, "api_key_env", out.APIKeyEnv, base, issues)
	out.SiteName, issues = optionalStringDefault(kept, "site_name", out.SiteName, base, issues)
	out.SiteURL, issues = optionalStringDefault(kept, keySiteURL, out.SiteURL, base, issues)
	if !isValidURL(out.SiteURL) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keySiteURL)), Code: IssueInvalidString, Message: msgInvalidURL,
		})
	}
	out.CacheControl, issues = optionalBool(kept, "cache_control", out.CacheControl, base, issues)
	if rv, ok := kept[keyRouting]; ok {
		routing, rIssues := decodeOpenRouterRouting(rv, base.Append(KeySeg(keyRouting)))
		issues = append(issues, rIssues...)
		out.Routing = &routing
	}
	return out, issues
}

func decodeOpenRouterRouting(val Value, base Path) (OpenRouterRoutingConfig, []Issue) {
	known := []string{keyModels, keyProvider, "zdr", "data_collection"}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OpenRouterRoutingConfig{}, issues
	}
	var out OpenRouterRoutingConfig
	out.Models, issues = optionalStringSlice(kept, keyModels, base, issues)
	if len(out.Models) > maxOpenRouterModels {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyModels)), Code: IssueTooBig,
			Message: fmt.Sprintf("must have at most %d items", maxOpenRouterModels),
		})
	}
	if pv, ok := kept[keyProvider]; ok {
		prov, pIssues := decodeOpenRouterProviderRouting(pv, base.Append(KeySeg(keyProvider)))
		issues = append(issues, pIssues...)
		out.Provider = &prov
	}
	out.ZDR, issues = optionalBoolField(kept, "zdr", base, issues)
	out.DataCollection, issues = optionalEnumField(
		kept, "data_collection", parseOpenRouterDataCollection, base, issues,
	)
	return out, issues
}

func decodeOpenRouterProviderRouting(val Value, base Path) (OpenRouterProviderRouting, []Issue) {
	known := []string{
		"order", "only", "ignore", "sort",
		"require_parameters", "allow_fallbacks", keyQuantizations, keyMaxPrice,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OpenRouterProviderRouting{}, issues
	}
	var out OpenRouterProviderRouting
	out.Order, issues = optionalStringSlice(kept, "order", base, issues)
	out.Only, issues = optionalStringSlice(kept, "only", base, issues)
	out.Ignore, issues = optionalStringSlice(kept, "ignore", base, issues)
	out.Sort, issues = optionalEnumField(kept, "sort", parseOpenRouterSort, base, issues)
	out.RequireParameters, issues = optionalBoolField(kept, "require_parameters", base, issues)
	out.AllowFallbacks, issues = optionalBoolField(kept, "allow_fallbacks", base, issues)
	if qv, ok := kept[keyQuantizations]; ok {
		out.Quantizations, issues = decodeOpenRouterQuantizations(
			qv, base.Append(KeySeg(keyQuantizations)), issues,
		)
	}
	if mpv, ok := kept[keyMaxPrice]; ok {
		mp, mpIssues := decodeOpenRouterMaxPrice(mpv, base.Append(KeySeg(keyMaxPrice)))
		issues = append(issues, mpIssues...)
		out.MaxPrice = &mp
	}
	return out, issues
}

func decodeOpenRouterQuantizations(val Value, base Path, issues []Issue) ([]string, []Issue) {
	if val.Kind != KindList {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	allowed := []string{
		"int4", "int8", "fp4", "mxfp4", "nvfp4", "fp6",
		"fp8", "mxfp8", "fp16", "bf16", "fp32", "unknown",
	}
	out := make([]string, 0, len(val.Items))
	for i, item := range val.Items {
		ip := base.Append(IndexSeg(i))
		if item.Kind != KindString || !slices.Contains(allowed, item.Text) {
			issues = append(issues, Issue{Path: ip, Code: IssueInvalidValue, Message: "invalid quantization"})
			continue
		}
		out = append(out, item.Text)
	}
	return out, issues
}

func decodeOpenRouterMaxPrice(val Value, base Path) (OpenRouterMaxPrice, []Issue) {
	kept, issues := decodeObjectKeys(val, []string{"prompt", "completion", "request", "image"}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OpenRouterMaxPrice{}, issues
	}
	var out OpenRouterMaxPrice
	out.Prompt, issues = optionalFloatField(kept, "prompt", minFloat(0), base, issues)
	out.Completion, issues = optionalFloatField(kept, "completion", minFloat(0), base, issues)
	out.Request, issues = optionalFloatField(kept, "request", minFloat(0), base, issues)
	out.Image, issues = optionalFloatField(kept, "image", minFloat(0), base, issues)
	return out, issues
}

func parseOpenRouterSort(raw string) (string, error) {
	switch raw {
	case "throughput", "latency", "cost":
		return raw, nil
	default:
		return "", fmt.Errorf("invalid sort %q", raw)
	}
}

func parseOpenRouterDataCollection(raw string) (string, error) {
	switch raw {
	case "allow", "deny":
		return raw, nil
	default:
		return "", fmt.Errorf("invalid data_collection %q", raw)
	}
}

func defaultHitlConfig() HitlConfig {
	return HitlConfig{Enabled: false, MandatoryRules: []HitlRule{}}
}

func decodeHitlConfig(val Value, fallback HitlConfig, base Path, issues []Issue) (HitlConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyEnabled, keyMandatoryRules}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	if rv, ok := kept[keyMandatoryRules]; ok {
		p := base.Append(KeySeg(keyMandatoryRules))
		if rv.Kind != KindList {
			issues = append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
		} else {
			rules := make([]HitlRule, 0, len(rv.Items))
			for i, item := range rv.Items {
				rule, rIssues := decodeHitlRuleValue(item, p.Append(IndexSeg(i)))
				issues = append(issues, rIssues...)
				rules = append(rules, rule)
			}
			out.MandatoryRules = rules
		}
	}
	return out, issues
}

func decodeHitlRuleValue(val Value, base Path) (HitlRule, []Issue) {
	known := []string{keyTool, "branch_pattern", "path_pattern", "command_pattern", "tables", keyReason}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return HitlRule{}, issues
	}
	var out HitlRule
	rawTool, nextIssues := requireNonEmptyString(kept, keyTool, base, issues)
	issues = nextIssues
	if rawTool != "" {
		canonical := canonicalizeToolName(rawTool)
		if !isCanonicalToolName(canonical) {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyTool)), Code: IssueCustom, Message: "Tool name must be canonical",
			})
		} else {
			out.Tool = canonical
		}
	}
	out.BranchPattern, issues = optionalStringField(kept, "branch_pattern", base, issues)
	out.PathPattern, issues = optionalStringField(kept, "path_pattern", base, issues)
	out.CommandPattern, issues = optionalStringField(kept, "command_pattern", base, issues)
	out.Tables, issues = optionalStringSlice(kept, "tables", base, issues)
	out.Reason, issues = optionalStringField(kept, keyReason, base, issues)
	return out, issues
}

func isCanonicalToolName(name string) bool {
	if _, err := leaf.ParseToolName(name); err == nil {
		return true
	}
	_, err := leaf.ParseMCPToolName(name)
	return err == nil
}

func isExactNativeToolName(lower string) bool {
	switch lower {
	case string(leaf.ToolDenoTask), string(leaf.ToolWhoDependsOn),
		string(leaf.ToolQuerySymbols), string(leaf.ToolQueryRelationships),
		string(leaf.ToolGetModuleDependencies), string(leaf.MCPToolRequestCreate),
		string(leaf.MCPToolPlanList), string(leaf.MCPToolPlanApprove),
		string(leaf.MCPToolLogList), string(leaf.MCPToolConfigGet),
		string(leaf.MCPToolConfigSet), string(leaf.MCPToolConfigValidate),
		string(leaf.MCPToolConfigDiff), string(leaf.MCPToolConfigGetProvenance),
		string(leaf.MCPToolConfigApply), string(leaf.MCPToolQuerySymbolReferences):
		return true
	default:
		return false
	}
}

func canonicalizeToolName(name string) string {
	if isCanonicalToolName(name) {
		return name
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	if isExactNativeToolName(lower) {
		return name
	}
	if isCanonicalToolName(lower) {
		return lower
	}
	if target, ok := toolAliasTarget(lower); ok {
		return target
	}
	return name
}

func toolAliasTarget(lower string) (string, bool) {
	switch lower {
	case "glob", "glob_file_search", "file_search", "find_files":
		return string(leaf.ToolSearchFiles), true
	case "grep", "rg", "ripgrep", "text_search", "search_file_content", "grep_files", "grep_search":
		return string(leaf.ToolGrepSearch), true
	case "read", "read_text_file":
		return string(leaf.ToolReadFile), true
	case "write", "create_file":
		return string(leaf.ToolWriteFile), true
	case "edit", "str_replace", "replace":
		return string(leaf.ToolPatchFile), true
	case "list_dir", "ls", "list":
		return string(leaf.ToolListDirectory), true
	case "mkdir":
		return string(leaf.ToolCreateDirectory), true
	case "move", "mv", "rename_file":
		return string(leaf.ToolMoveFile), true
	case "copy", "cp":
		return string(leaf.ToolCopyFile), true
	case "delete", "rm", "remove_file":
		return string(leaf.ToolDeleteFile), true
	case "webfetch", "web_fetch":
		return string(leaf.ToolFetchURL), true
	case "save_memory":
		return string(leaf.ToolRememberFact), true
	case "list_tools":
		return string(leaf.ToolListAvailableTools), true
	default:
		return "", false
	}
}
