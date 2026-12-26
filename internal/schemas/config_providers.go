package schemas

import (
	"fmt"
	"maps"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyTaskRouting   = "task_routing"
	keyBudgets       = "budgets"
	keyMaxPrice      = "max_price"
	keyQuantizations = "quantizations"
	keySiteURL       = "site_url"

	// Defaults.
	defaultOpenRouterSiteURL = "https://exaix.dev"

	// OpenRouter.
	maxOpenRouterModels = 3

	// Provider strategy.
	defaultMaxDailyCost = 5.0
	maxDailyCostLimit   = 1000.0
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
			validate: validateAIOpenRouterOptions,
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

func validateAIOpenRouterOptions(val Value, base Path, issues []Issue) []Issue {
	known := []string{"api_key_env", "site_name", keySiteURL, "cache_control", keyRouting}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return issues
	}
	_, issues = optionalStringField(kept, "api_key_env", base, issues)
	_, issues = optionalStringField(kept, "site_name", base, issues)
	siteURL, issues := optionalStringDefault(kept, keySiteURL, defaultOpenRouterSiteURL, base, issues)
	if !isValidURL(siteURL) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keySiteURL)), Code: IssueInvalidString, Message: msgInvalidURL,
		})
	}
	_, issues = optionalBoolField(kept, "cache_control", base, issues)
	if rv, ok := kept[keyRouting]; ok {
		issues = validateOpenRouterRouting(rv, base.Append(KeySeg(keyRouting)), issues)
	}
	return issues
}

func validateOpenRouterRouting(val Value, base Path, issues []Issue) []Issue {
	known := []string{keyModels, keyProvider, "zdr", "data_collection"}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return issues
	}
	models, issues := optionalStringSlice(kept, keyModels, base, issues)
	if len(models) > maxOpenRouterModels {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyModels)), Code: IssueTooBig,
			Message: fmt.Sprintf("must have at most %d items", maxOpenRouterModels),
		})
	}
	if pv, ok := kept[keyProvider]; ok {
		issues = validateOpenRouterProviderRouting(pv, base.Append(KeySeg(keyProvider)), issues)
	}
	_, issues = optionalBoolField(kept, "zdr", base, issues)
	_, issues = optionalEnumField(kept, "data_collection", parseOpenRouterDataCollection, base, issues)
	return issues
}

func validateOpenRouterProviderRouting(val Value, base Path, issues []Issue) []Issue {
	known := []string{
		"order", "only", "ignore", "sort",
		"require_parameters", "allow_fallbacks", keyQuantizations, keyMaxPrice,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return issues
	}
	_, issues = optionalStringSlice(kept, "order", base, issues)
	_, issues = optionalStringSlice(kept, "only", base, issues)
	_, issues = optionalStringSlice(kept, "ignore", base, issues)
	_, issues = optionalEnumField(kept, "sort", parseOpenRouterSort, base, issues)
	_, issues = optionalBoolField(kept, "require_parameters", base, issues)
	_, issues = optionalBoolField(kept, "allow_fallbacks", base, issues)
	if qv, ok := kept[keyQuantizations]; ok {
		issues = validateOpenRouterQuantizations(qv, base.Append(KeySeg(keyQuantizations)), issues)
	}
	if mpv, ok := kept[keyMaxPrice]; ok {
		issues = validateOpenRouterMaxPrice(mpv, base.Append(KeySeg(keyMaxPrice)), issues)
	}
	return issues
}

func validateOpenRouterQuantizations(val Value, base Path, issues []Issue) []Issue {
	if val.Kind != KindList {
		return append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	allowed := []string{
		"int4", "int8", "fp4", "mxfp4", "nvfp4", "fp6",
		"fp8", "mxfp8", "fp16", "bf16", "fp32", "unknown",
	}
	for i, item := range val.Items {
		if item.Kind != KindString || !slices.Contains(allowed, item.Text) {
			issues = append(issues, Issue{
				Path: base.Append(IndexSeg(i)), Code: IssueInvalidValue, Message: "invalid quantization",
			})
		}
	}
	return issues
}

func validateOpenRouterMaxPrice(val Value, base Path, issues []Issue) []Issue {
	kept, kIssues := decodeObjectKeys(val, []string{"prompt", "completion", "request", "image"}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return issues
	}
	for _, key := range []string{"prompt", "completion", "request", "image"} {
		_, issues = optionalFloatField(kept, key, minFloat(0), base, issues)
	}
	return issues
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
