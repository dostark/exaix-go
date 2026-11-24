package schemas

import (
	"maps"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyCostTier                = "cost_tier"
	keyFreeQuotaPerDay         = "free_quota_requests_per_day"
	keyRateLimitRpm            = "rate_limit_rpm"
	minProviderFreeQuotaPerDay = 0
	minProviderTimeoutMs       = 1000
	maxProviderTimeoutMs       = 300000
	minProviderRateLimitRpm    = 1
	maxProviderRateLimitRpm    = 1000
)

// ProviderOverride holds one [providers.<name>] entry.
type ProviderOverride struct {
	CostTier                Field[leaf.ProviderCostTier]
	FreeQuotaRequestsPerDay Field[float64]
	BaseURL                 Field[string]
	TimeoutMs               Field[float64]
	RateLimitRpm            Field[float64]
}

func decodeProviderOverrides(
	val Value, base Path, issues []Issue,
) (map[string]ProviderOverride, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]ProviderOverride, len(val.Fields))
	for _, name := range slices.Sorted(maps.Keys(val.Fields)) {
		var entry ProviderOverride
		entry, issues = decodeProviderOverride(val.Fields[name], base.Append(KeySeg(name)), issues)
		out[name] = entry
	}
	return out, issues
}

func decodeProviderOverride(val Value, base Path, issues []Issue) (ProviderOverride, []Issue) {
	known := []string{keyCostTier, keyFreeQuotaPerDay, keyBaseURL, keyTimeoutMs, keyRateLimitRpm}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	var out ProviderOverride
	if kept == nil {
		return out, issues
	}
	out.CostTier, issues = optionalEnumField(kept, keyCostTier, leaf.ParseProviderCostTier, base, issues)
	out.FreeQuotaRequestsPerDay, issues = optionalFloatField(
		kept, keyFreeQuotaPerDay, minFloat(minProviderFreeQuotaPerDay), base, issues,
	)
	out.BaseURL, issues = optionalStringField(kept, keyBaseURL, base, issues)
	out.TimeoutMs, issues = optionalFloatField(
		kept, keyTimeoutMs, rangeFloat(minProviderTimeoutMs, maxProviderTimeoutMs), base, issues,
	)
	out.RateLimitRpm, issues = optionalFloatField(
		kept, keyRateLimitRpm, rangeFloat(minProviderRateLimitRpm, maxProviderRateLimitRpm), base, issues,
	)
	return out, issues
}
