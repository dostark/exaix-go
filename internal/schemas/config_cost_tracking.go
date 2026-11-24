package schemas

import (
	"maps"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyBatchDelayMs = "batch_delay_ms"
	keyMaxBatchSize = "max_batch_size"
	keyRates        = "rates"

	defaultCostTrackingBatchDelayMs = 5000
	minCostTrackingBatchDelayMs     = 100
	maxCostTrackingBatchDelayMs     = 60000
	defaultCostTrackingMaxBatchSize = 50
	minCostTrackingMaxBatchSize     = 1
	maxCostTrackingMaxBatchSize     = 1000
	maxCostTrackingRate             = 1
	defaultCostRateOpenAI           = 0.002
	defaultCostRateAnthropic        = 0.005
	defaultCostRateGoogle           = 0.00375
	defaultCostRateVertex           = 0.0025
)

// CostTrackingConfig holds the [cost_tracking] batching settings and provider rates.
type CostTrackingConfig struct {
	BatchDelayMs float64
	MaxBatchSize float64
	Rates        map[string]float64
}

func defaultCostTrackingConfig() CostTrackingConfig {
	return CostTrackingConfig{
		BatchDelayMs: defaultCostTrackingBatchDelayMs,
		MaxBatchSize: defaultCostTrackingMaxBatchSize,
		Rates: map[string]float64{
			string(leaf.ProviderOpenAI):     defaultCostRateOpenAI,
			string(leaf.ProviderAnthropic):  defaultCostRateAnthropic,
			string(leaf.ProviderGoogle):     defaultCostRateGoogle,
			string(leaf.ProviderVertex):     defaultCostRateVertex,
			string(leaf.ProviderOpenRouter): 0,
			string(leaf.ProviderOllama):     0,
			string(leaf.ProviderMock):       0,
		},
	}
}

func decodeCostTrackingConfig(
	val Value, out CostTrackingConfig, base Path, issues []Issue,
) (CostTrackingConfig, []Issue) {
	known := []string{keyBatchDelayMs, keyMaxBatchSize, keyRates}
	kept, foundIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, foundIssues...)
	out.BatchDelayMs, issues = optionalFloatDefault(
		kept, keyBatchDelayMs, out.BatchDelayMs,
		rangeFloat(minCostTrackingBatchDelayMs, maxCostTrackingBatchDelayMs), base, issues,
	)
	out.MaxBatchSize, issues = optionalFloatDefault(
		kept, keyMaxBatchSize, out.MaxBatchSize,
		rangeFloat(minCostTrackingMaxBatchSize, maxCostTrackingMaxBatchSize), base, issues,
	)
	if rates, ok := kept[keyRates]; ok {
		out.Rates, issues = decodeCostTrackingRates(rates, base.Append(KeySeg(keyRates)), issues)
	}
	return out, issues
}

func decodeCostTrackingRates(val Value, base Path, issues []Issue) (map[string]float64, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	rates := make(map[string]float64, len(val.Fields))
	for _, provider := range slices.Sorted(maps.Keys(val.Fields)) {
		rate, errs := parseFloatBounded(
			val.Fields[provider], base.Append(KeySeg(provider)), rangeFloat(0, maxCostTrackingRate),
		)
		issues = append(issues, errs...)
		rates[provider] = rate
	}
	return rates, issues
}
