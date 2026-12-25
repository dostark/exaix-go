package l0

import (
	"math"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

// OpenRouterUsageCost holds the settled cost fields of one OpenRouter call.
type OpenRouterUsageCost struct {
	CostUSD                  *float64
	CostSource               string
	Status                   string
	ReportedCreditsUSD       *float64
	UpstreamInferenceCostUSD *float64
	CacheDiscountUSD         *float64
	EstimatedUSD             *float64
	DeltaUSD                 *float64
}

// ReportedCost holds the typed reported cost fields of one OpenRouter response.
type ReportedCost struct {
	CreditsUSD               *float64
	IsBYOK                   bool
	UpstreamInferenceCostUSD *float64
	CacheDiscountUSD         *float64
	CacheWriteTokens         *int64
	ReasoningTokens          *int64
}

// ResolveOpenRouterUsageCost maps one decoded response onto the typed OpenRouter cost contract.
// Provider-reported credits are authoritative; an own-key receipt stays partial at the reserved bound;
// a present invalid reported value resolves unknown; an absent report uses the static estimate;
// usage that names no tokens cannot size that estimate, so it takes the reserved upper bound;
// an absent price remains unknown.
func ResolveOpenRouterUsageCost(
	model string, usage CompatibleChatUsage, reported *ReportedCost, reservedNUSD int64,
) OpenRouterUsageCost {
	cost := OpenRouterUsageCost{EstimatedUSD: reservedEstimateUSD(reservedNUSD)}
	if reported != nil && !validReportedCost(reported) {
		cost.CostSource = UsageCostSourceUnknown
		cost.Status = UsageCostSourceUnknown
		return cost
	}
	if reported != nil && reported.IsBYOK {
		cost.CostSource = UsageCostSourcePartial
		cost.Status = UsageCostSourcePartial
		cost.ReportedCreditsUSD = cloneCostFloat(reported.CreditsUSD)
		cost.UpstreamInferenceCostUSD = cloneCostFloat(reported.UpstreamInferenceCostUSD)
		cost.CacheDiscountUSD = cloneCostFloat(reported.CacheDiscountUSD)
		return cost
	}
	if reported != nil && reported.CreditsUSD != nil {
		credits := *reported.CreditsUSD
		reportedCredits := credits
		cost.CostUSD = &credits
		cost.CostSource = UsageCostSourceProviderReported
		cost.ReportedCreditsUSD = &reportedCredits
		cost.UpstreamInferenceCostUSD = cloneCostFloat(reported.UpstreamInferenceCostUSD)
		cost.CacheDiscountUSD = cloneCostFloat(reported.CacheDiscountUSD)
		cost.DeltaUSD = costEstimateDelta(credits, cost.EstimatedUSD)
		return cost
	}
	if staticCost, priced := PriceOpenRouterUsage(model, usage); priced {
		costUSD := staticCost
		if usage.HasNoTokens() && cost.EstimatedUSD != nil {
			costUSD = *cost.EstimatedUSD
		}
		cost.CostUSD = &costUSD
		cost.CostSource = UsageCostSourceEstimated
		cost.DeltaUSD = costEstimateDelta(costUSD, cost.EstimatedUSD)
		return cost
	}
	cost.CostSource = UsageCostSourceUnknown
	cost.Status = UsageCostSourceUnknown
	return cost
}

func validReportedCost(reported *ReportedCost) bool {
	if reported == nil {
		return false
	}
	for _, value := range []*float64{
		reported.CreditsUSD, reported.UpstreamInferenceCostUSD, reported.CacheDiscountUSD,
	} {
		if value != nil && !validReportedCostValue(value) {
			return false
		}
	}
	return true
}

func validReportedCostValue(value *float64) bool {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 {
		return false
	}
	nano := math.Round(*value * nanoUSDPerUSD)
	return !math.IsNaN(nano) && !math.IsInf(nano, 0) && nano >= 0 && nano < float64(math.MaxInt64)
}

func cloneCostFloat(value *float64) *float64 {
	if !validReportedCostValue(value) {
		return nil
	}
	copied := *value
	return &copied
}

func reservedEstimateUSD(reservedNUSD int64) *float64 {
	if reservedNUSD < 0 {
		return nil
	}
	value := float64(reservedNUSD) / float64(nanoUSDPerUSD)
	return &value
}

func costEstimateDelta(cost float64, estimated *float64) *float64 {
	if estimated == nil {
		return nil
	}
	delta := cost - *estimated
	if math.IsNaN(delta) || math.IsInf(delta, 0) {
		return nil
	}
	return &delta
}

// IsClaude47OrLater reports whether model is a Claude 4.7 or later model identifier.
func IsClaude47OrLater(model string) bool {
	trimmed := strings.TrimPrefix(model, "anthropic/")
	rest, ok := strings.CutPrefix(trimmed, "claude-")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "-")
	if len(parts) != 2 && len(parts) != claudeModelMinorPartCount || parts[0] == "" {
		return false
	}
	major, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	minor := 0
	if len(parts) == claudeModelMinorPartCount {
		minor, err = strconv.Atoi(parts[2])
		if err != nil {
			return false
		}
	}
	return major > 4 || major == 4 && minor >= 7
}

// EstimateOpenRouterCostForCapability computes the upper-bound reservation in nano-USD from a capability.
func EstimateOpenRouterCostForCapability(
	model string, capability OpenRouterCapability, tokens, maxOutput int64,
) (nanoUSD int64, priced bool) {
	if tokens < 0 || maxOutput < 0 || !validOpenRouterRate(capability.InputPerMtok) ||
		!validOpenRouterRate(capability.OutputPerMtok) {
		return 0, false
	}
	inputTokens := tokens
	if IsClaude47OrLater(model) {
		factored := math.Ceil(float64(tokens) * TokenizerSafetyFactorClaude47)
		if math.IsNaN(factored) || math.IsInf(factored, 0) || factored >= math.MaxInt64 {
			return 0, false
		}
		inputTokens = int64(factored)
	}
	cost := (float64(inputTokens)*(*capability.InputPerMtok) +
		float64(maxOutput)*(*capability.OutputPerMtok)) / float64(leaf.TokensPerMtok)
	nano := math.Ceil(cost * float64(nanoUSDPerUSD))
	if math.IsNaN(nano) || math.IsInf(nano, 0) || nano < 0 || nano >= float64(math.MaxInt64) {
		return 0, false
	}
	return int64(nano), true
}

// EstimateOpenRouterCost computes the upper-bound reservation from the static capability table.
func EstimateOpenRouterCost(model string, tokens, maxOutput int64) (int64, bool) {
	capability, ok := DefaultOpenRouterCapabilities().Lookup(model)
	if !ok {
		return 0, false
	}
	return EstimateOpenRouterCostForCapability(model, capability, tokens, maxOutput)
}

// PriceOpenRouterUsage prices token usage from the static capability table.
// The finite non-negative cost converts to an int64 nano-USD; otherwise it returns priced=false.
func PriceOpenRouterUsage(model string, usage CompatibleChatUsage) (costUSD float64, priced bool) {
	capability, ok := DefaultOpenRouterCapabilities().Lookup(model)
	if !ok || usage.PromptTokens < 0 || usage.CompletionTokens < 0 ||
		usage.PromptTokens > maxCompatibleSafeInteger || usage.CompletionTokens > maxCompatibleSafeInteger ||
		!validOpenRouterRate(capability.InputPerMtok) || !validOpenRouterRate(capability.OutputPerMtok) {
		return 0, false
	}
	cost := (float64(usage.PromptTokens)*(*capability.InputPerMtok) +
		float64(usage.CompletionTokens)*(*capability.OutputPerMtok)) / float64(leaf.TokensPerMtok)
	if !validReportedCostValue(&cost) {
		return 0, false
	}
	return cost, true
}

const nanoUSDPerUSD = 1_000_000_000

func validOpenRouterRate(rate *float64) bool {
	return rate != nil && !math.IsNaN(*rate) && !math.IsInf(*rate, 0) && *rate >= 0
}
