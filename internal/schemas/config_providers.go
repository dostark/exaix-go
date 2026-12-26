package schemas

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyTaskRouting   = "task_routing"
	keyBudgets       = "budgets"
	keyMaxPrice      = "max_price"
	keyQuantizations = "quantizations"
	keySiteURL       = "site_url"
	keyAPIKeyEnv     = "api_key_env" //nolint:gosec // Configuration key name, not a credential.
	keySiteName      = "site_name"

	// Defaults.
	defaultOpenRouterKeyEnv   = "OPENROUTER_API_KEY"
	defaultOpenRouterSiteName = "Exaix"
	defaultOpenRouterSiteURL  = "https://exaix.dev"
	msgProviderPinBlank       = "provider pin must not be blank"
	msgRoutingModelsRefused   = "openrouter_routing_models_unsupported"
	msgOpenRouterSiteInvalid  = "invalid site name"

	// Provider strategy.
	defaultMaxDailyCost = 5.0
	maxDailyCostLimit   = 1000.0

	// MaxFallbackChainLength bounds the flattened hops of one fallback chain.
	MaxFallbackChainLength = 16
)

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
		"fallback_enabled", keyFallbackChains, keyBudgets, keyTaskRouting, "rate_limit_weight",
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
	if bv, ok := kept[keyBudgets]; ok {
		out.Budgets, issues = decodeProviderBudgets(bv, base.Append(KeySeg(keyBudgets)), issues)
	}
	if _, ok := kept[keyTaskRouting]; ok {
		out.TaskRouting, issues = optionalStringSliceMap(kept, keyTaskRouting, base, issues)
	}
	out.RateLimitWeight, issues = optionalFloatDefault(
		kept, "rate_limit_weight", out.RateLimitWeight, rangeFloat(0, 1), base, issues,
	)
	return out, issues
}

func decodeProviderBudgets(val Value, base Path, issues []Issue) (map[string]float64, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]float64, len(val.Fields))
	for _, provider := range slices.Sorted(maps.Keys(val.Fields)) {
		budget, errs := parseFloatBounded(val.Fields[provider], base.Append(KeySeg(provider)), minFloat(0))
		issues = append(issues, errs...)
		out[provider] = budget
	}
	return out, issues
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

// DecodeOpenRouterOptions decodes an OpenRouter provider-options value from Config.ProviderOptions.
func DecodeOpenRouterOptions(val Value) (AIOpenRouterConfig, error) {
	cfg, issues := decodeAIOpenRouterConfig(val, defaultAIOpenRouterConfig(), nil, nil)
	if len(issues) > 0 {
		return AIOpenRouterConfig{}, &ValidationError{Issues: issues}
	}
	return cfg, nil
}

// DefaultAIOpenRouterConfig returns the built-in [ai_openrouter] defaults.
func DefaultAIOpenRouterConfig() AIOpenRouterConfig {
	return defaultAIOpenRouterConfig()
}

// OpenRouterConfigFrom returns the decoded [ai_openrouter] options or the defaults when the section is absent.
func OpenRouterConfigFrom(cfg Config) (AIOpenRouterConfig, error) {
	val, ok := cfg.ProviderOptions[string(leaf.ProviderOpenRouter)]
	if !ok {
		return DefaultAIOpenRouterConfig(), nil
	}
	return DecodeOpenRouterOptions(val)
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
	known := []string{keyAPIKeyEnv, keySiteName, keySiteURL, "cache_control", keyRouting}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	apiKeyValue, hasAPIKey := kept[keyAPIKeyEnv]
	out.APIKeyEnv, issues = optionalStringDefault(kept, keyAPIKeyEnv, out.APIKeyEnv, base, issues)
	if hasAPIKey && apiKeyValue.Kind == KindString &&
		(apiKeyValue.Text == "" || !matchesPattern(envVarNamePattern, apiKeyValue.Text)) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyAPIKeyEnv)), Code: IssueInvalidString, Message: msgInvalidPattern,
		})
	}
	siteNameValue, hasSiteName := kept[keySiteName]
	out.SiteName, issues = optionalStringDefault(kept, keySiteName, out.SiteName, base, issues)
	if hasSiteName && siteNameValue.Kind == KindString && !validOpenRouterSiteName(siteNameValue.Text) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keySiteName)), Code: IssueInvalidString, Message: msgOpenRouterSiteInvalid,
		})
	}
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
	known := []string{keyProvider, "zdr", "data_collection"}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OpenRouterRoutingConfig{}, issues
	}
	if _, ok := val.Fields[keyModels]; ok {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyModels)), Code: IssueCustom, Message: msgRoutingModelsRefused,
		})
	}
	var out OpenRouterRoutingConfig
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

func validOpenRouterSiteName(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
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
	out.Order, issues = decodeOpenRouterProviderPinList(kept, "order", base, issues)
	out.Only, issues = decodeOpenRouterProviderPinList(kept, "only", base, issues)
	out.Ignore, issues = decodeOpenRouterProviderPinList(kept, "ignore", base, issues)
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

func decodeOpenRouterProviderPinList(
	fields map[string]Value, key string, base Path, issues []Issue,
) ([]string, []Issue) {
	v, ok := fields[key]
	if !ok {
		return nil, issues
	}
	path := base.Append(KeySeg(key))
	if v.Kind != KindList {
		return nil, append(issues, Issue{Path: path, Code: IssueInvalidType, Message: "expected string array"})
	}
	out := make([]string, 0, len(v.Items))
	for index, item := range v.Items {
		if item.Kind != KindString {
			issues = append(issues, Issue{
				Path: path.Append(IndexSeg(index)), Code: IssueInvalidType, Message: msgExpectedString,
			})
			continue
		}
		if strings.TrimSpace(item.Text) == "" {
			issues = append(issues, Issue{
				Path: path.Append(IndexSeg(index)), Code: IssueInvalidString, Message: msgProviderPinBlank,
			})
		}
		out = append(out, item.Text)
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
