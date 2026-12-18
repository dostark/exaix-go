package schemas

import (
	"math"
	"strconv"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyMaxCallsPerMinute            = "max_calls_per_minute"
	keyMaxTokensPerHour             = "max_tokens_per_hour" //nolint:gosec // Schema field name, not a credential.
	keyCostPer1kTokens              = "cost_per_1k_tokens"  //nolint:gosec // Schema field name, not a credential.
	defaultRateLimitEnabled         = true
	defaultRateLimitCallsPerMinute  = 60
	minRateLimitCallsPerMinute      = 1
	maxRateLimitCallsPerMinute      = 1000
	defaultRateLimitTokensPerHour   = 100000
	minRateLimitTokensPerHour       = 1000
	maxRateLimitTokensPerHour       = 1000000
	defaultRateLimitCostPerDay      = 10.0
	minRateLimitCostPerDay          = 0.01
	maxRateLimitCostPerDay          = 1000
	defaultRateLimitCostPer1kTokens = 0.002
	minRateLimitCostPer1kTokens     = 0.001
	maxRateLimitCostPer1kTokens     = 1
)

// RateLimitingConfig holds the [rate_limiting] configuration block.
type RateLimitingConfig struct {
	Enabled                bool
	MaxCallsPerMinute      float64
	MaxTokensPerHour       float64
	MaxCostPerDay          float64
	CostPer1kTokens        float64
	maxCostPerDayNonFinite bool
}

func defaultRateLimitingConfig() RateLimitingConfig {
	return RateLimitingConfig{
		Enabled: defaultRateLimitEnabled, MaxCallsPerMinute: defaultRateLimitCallsPerMinute,
		MaxTokensPerHour: defaultRateLimitTokensPerHour, MaxCostPerDay: defaultRateLimitCostPerDay,
		CostPer1kTokens: defaultRateLimitCostPer1kTokens,
	}
}

func decodeRateLimitingConfig(
	val Value, out RateLimitingConfig, base Path, issues []Issue,
) (RateLimitingConfig, []Issue) {
	known := []string{
		keyEnabled, keyMaxCallsPerMinute, keyMaxTokensPerHour, keyMaxCostPerDay, keyCostPer1kTokens,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.MaxCallsPerMinute, issues = optionalFloatDefault(
		kept, keyMaxCallsPerMinute, out.MaxCallsPerMinute,
		rangeFloat(minRateLimitCallsPerMinute, maxRateLimitCallsPerMinute), base, issues,
	)
	out.MaxTokensPerHour, issues = optionalFloatDefault(
		kept, keyMaxTokensPerHour, out.MaxTokensPerHour,
		rangeFloat(minRateLimitTokensPerHour, maxRateLimitTokensPerHour), base, issues,
	)
	issues = decodeRateLimitCostPerDay(kept, &out, base, issues)
	out.CostPer1kTokens, issues = optionalFloatDefault(
		kept, keyCostPer1kTokens, out.CostPer1kTokens,
		rangeFloat(minRateLimitCostPer1kTokens, maxRateLimitCostPer1kTokens), base, issues,
	)
	return out, issues
}

func decodeRateLimitCostPerDay(
	fields map[string]Value, out *RateLimitingConfig, base Path, issues []Issue,
) []Issue {
	raw, ok := fields[keyMaxCostPerDay]
	if !ok {
		return issues
	}
	path := base.Append(KeySeg(keyMaxCostPerDay))
	if raw.Kind != KindInt && raw.Kind != KindFloat {
		return append(issues, Issue{Path: path, Code: IssueInvalidType, Message: msgExpectedNumber})
	}
	num, err := strconv.ParseFloat(raw.Number, floatBits)
	if err != nil {
		return append(issues, Issue{Path: path, Code: IssueInvalidType, Message: msgExpectedNumber})
	}
	if math.IsNaN(num) || math.IsInf(num, 0) {
		out.maxCostPerDayNonFinite = true
		return issues
	}
	value, errs := parseFloatBounded(raw, path, rangeFloat(minRateLimitCostPerDay, maxRateLimitCostPerDay))
	if len(errs) > 0 {
		return append(issues, errs...)
	}
	out.MaxCostPerDay = value
	return issues
}

func paidConfigProfile(cfg Config) bool {
	if cfg.AI == nil || cfg.AI.Provider != string(leaf.ProviderOpenAIChat) || cfg.AI.Compatible == nil ||
		!cfg.AI.Compatible.Profile.IsSet() {
		return false
	}
	switch cfg.AI.Compatible.Profile.Value {
	case CompatibleProfileOpenAI, CompatibleProfileDeepSeek:
		return true
	default:
		return false
	}
}
