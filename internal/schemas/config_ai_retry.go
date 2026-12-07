package schemas

import (
	"maps"
	"slices"
)

const (
	keyRetryMaxAttempts    = "max_attempts"
	keyBackoffBaseMs       = "backoff_base_ms"
	keyTimeoutPerRequestMs = "timeout_per_request_ms"
	keyRetryAfterMaxMs     = "retry_after_max_ms"
	keyDefaultMs           = "default_ms"
)

// Defaults and accepted ranges of the [ai_retry] and [ai_timeout] settings and of ai.timeout_ms.
// The decoder enforces the ranges. Consumers read the same values.
const (
	DefaultAIRetryMaxAttempts     = 3
	MinAIRetryMaxAttempts         = 1
	MaxAIRetryMaxAttempts         = 10
	DefaultAIRetryBackoffBaseMs   = 1000
	MinAIRetryBackoffBaseMs       = 100
	MaxAIRetryBackoffBaseMs       = 10000
	DefaultAIRetryTimeoutPerReqMs = 30000
	MinAIRetryTimeoutPerReqMs     = 1000
	MaxAIRetryTimeoutPerReqMs     = 300000
	DefaultAIRetryAfterMaxMs      = 60000
	MinAIRetryAfterMaxMs          = 1000
	MaxAIRetryAfterMaxMs          = 3600000
	DefaultAITimeoutMs            = 30000.0
	MinAITimeoutMs                = 1000
	MaxAITimeoutMs                = 300000
)

// AIRetryProviderOverride holds one [ai_retry.providers.<name>] entry. Both limits are required.
type AIRetryProviderOverride struct {
	MaxAttempts   float64
	BackoffBaseMs float64
}

// AIRetryConfig holds the [ai_retry] configuration block.
type AIRetryConfig struct {
	MaxAttempts         float64
	BackoffBaseMs       float64
	TimeoutPerRequestMs float64
	RetryAfterMaxMs     float64
	Providers           map[string]AIRetryProviderOverride
}

// AITimeoutConfig holds the [ai_timeout] configuration block.
type AITimeoutConfig struct {
	DefaultMs float64
	Providers map[string]float64
}

func defaultAIRetryConfig() AIRetryConfig {
	return AIRetryConfig{
		MaxAttempts: DefaultAIRetryMaxAttempts, BackoffBaseMs: DefaultAIRetryBackoffBaseMs,
		TimeoutPerRequestMs: DefaultAIRetryTimeoutPerReqMs, RetryAfterMaxMs: DefaultAIRetryAfterMaxMs,
	}
}

func decodeAIRetryConfig(val Value, out AIRetryConfig, base Path, issues []Issue) (AIRetryConfig, []Issue) {
	known := []string{
		keyRetryMaxAttempts, keyBackoffBaseMs, keyTimeoutPerRequestMs, keyRetryAfterMaxMs, keyProviders,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.MaxAttempts, issues = optionalFloatDefault(
		kept, keyRetryMaxAttempts, out.MaxAttempts,
		rangeFloat(MinAIRetryMaxAttempts, MaxAIRetryMaxAttempts), base, issues,
	)
	out.BackoffBaseMs, issues = optionalFloatDefault(
		kept, keyBackoffBaseMs, out.BackoffBaseMs, rangeFloat(MinAIRetryBackoffBaseMs, MaxAIRetryBackoffBaseMs),
		base, issues,
	)
	out.TimeoutPerRequestMs, issues = optionalFloatDefault(
		kept, keyTimeoutPerRequestMs, out.TimeoutPerRequestMs,
		rangeFloat(MinAIRetryTimeoutPerReqMs, MaxAIRetryTimeoutPerReqMs), base, issues,
	)
	out.RetryAfterMaxMs, issues = optionalFloatDefault(
		kept, keyRetryAfterMaxMs, out.RetryAfterMaxMs, rangeFloat(MinAIRetryAfterMaxMs, MaxAIRetryAfterMaxMs),
		base, issues,
	)
	if pv, ok := kept[keyProviders]; ok {
		out.Providers, issues = decodeAIRetryProviders(pv, base.Append(KeySeg(keyProviders)), issues)
	}
	return out, issues
}

func decodeAIRetryProviders(
	val Value, base Path, issues []Issue,
) (map[string]AIRetryProviderOverride, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]AIRetryProviderOverride, len(val.Fields))
	for _, name := range slices.Sorted(maps.Keys(val.Fields)) {
		entryBase := base.Append(KeySeg(name))
		known := []string{keyRetryMaxAttempts, keyBackoffBaseMs}
		kept, kIssues := decodeObjectKeys(val.Fields[name], known, UnknownKeysStrip, entryBase)
		issues = append(issues, kIssues...)
		if kept == nil {
			continue
		}
		var entry AIRetryProviderOverride
		entry.MaxAttempts, issues = requireFloatBounded(
			kept, keyRetryMaxAttempts, rangeFloat(MinAIRetryMaxAttempts, MaxAIRetryMaxAttempts), entryBase, issues,
		)
		entry.BackoffBaseMs, issues = requireFloatBounded(
			kept, keyBackoffBaseMs, rangeFloat(MinAIRetryBackoffBaseMs, MaxAIRetryBackoffBaseMs), entryBase, issues,
		)
		out[name] = entry
	}
	return out, issues
}

func decodeAITimeoutConfig(val Value, out AITimeoutConfig, base Path, issues []Issue) (AITimeoutConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyDefaultMs, keyProviders}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	bounds := rangeFloat(MinAITimeoutMs, MaxAITimeoutMs)
	out.DefaultMs, issues = optionalFloatDefault(kept, keyDefaultMs, out.DefaultMs, bounds, base, issues)
	pv, ok := kept[keyProviders]
	if !ok {
		return out, issues
	}
	provBase := base.Append(KeySeg(keyProviders))
	if pv.Kind != KindMap {
		return out, append(issues, Issue{Path: provBase, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out.Providers = make(map[string]float64, len(pv.Fields))
	for _, name := range slices.Sorted(maps.Keys(pv.Fields)) {
		ms, errs := parseFloatBounded(pv.Fields[name], provBase.Append(KeySeg(name)), bounds)
		issues = append(issues, errs...)
		out.Providers[name] = ms
	}
	return out, issues
}
