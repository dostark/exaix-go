package schemas

import (
	"maps"
	"slices"
)

const (
	keyRetryMaxAttempts           = "max_attempts"
	keyBackoffBaseMs              = "backoff_base_ms"
	keyTimeoutPerRequestMs        = "timeout_per_request_ms"
	keyRetryAfterMaxMs            = "retry_after_max_ms"
	keyDefaultMs                  = "default_ms"
	defaultAIRetryMaxAttempts     = 3
	minAIRetryMaxAttempts         = 1
	maxAIRetryMaxAttempts         = 10
	defaultAIRetryBackoffBaseMs   = 1000
	minAIRetryBackoffBaseMs       = 100
	maxAIRetryBackoffBaseMs       = 10000
	defaultAIRetryTimeoutPerReqMs = 30000
	minAIRetryTimeoutPerReqMs     = 1000
	maxAIRetryTimeoutPerReqMs     = 300000
	defaultAIRetryAfterMaxMs      = 60000
	minAIRetryAfterMaxMs          = 1000
	maxAIRetryAfterMaxMs          = 3600000
	minAITimeoutMs                = 1000
	maxAITimeoutMs                = 300000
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
		MaxAttempts: defaultAIRetryMaxAttempts, BackoffBaseMs: defaultAIRetryBackoffBaseMs,
		TimeoutPerRequestMs: defaultAIRetryTimeoutPerReqMs, RetryAfterMaxMs: defaultAIRetryAfterMaxMs,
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
		rangeFloat(minAIRetryMaxAttempts, maxAIRetryMaxAttempts), base, issues,
	)
	out.BackoffBaseMs, issues = optionalFloatDefault(
		kept, keyBackoffBaseMs, out.BackoffBaseMs, rangeFloat(minAIRetryBackoffBaseMs, maxAIRetryBackoffBaseMs),
		base, issues,
	)
	out.TimeoutPerRequestMs, issues = optionalFloatDefault(
		kept, keyTimeoutPerRequestMs, out.TimeoutPerRequestMs,
		rangeFloat(minAIRetryTimeoutPerReqMs, maxAIRetryTimeoutPerReqMs), base, issues,
	)
	out.RetryAfterMaxMs, issues = optionalFloatDefault(
		kept, keyRetryAfterMaxMs, out.RetryAfterMaxMs, rangeFloat(minAIRetryAfterMaxMs, maxAIRetryAfterMaxMs),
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
			kept, keyRetryMaxAttempts, rangeFloat(minAIRetryMaxAttempts, maxAIRetryMaxAttempts), entryBase, issues,
		)
		entry.BackoffBaseMs, issues = requireFloatBounded(
			kept, keyBackoffBaseMs, rangeFloat(minAIRetryBackoffBaseMs, maxAIRetryBackoffBaseMs), entryBase, issues,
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
	bounds := rangeFloat(minAITimeoutMs, maxAITimeoutMs)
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
