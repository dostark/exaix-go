package l0

import (
	"errors"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

// ErrNegativeTokens reports a negative token count.
var ErrNegativeTokens = errors.New("token counts must not be negative")

// ErrInvalidCostGroup reports a cost grouping that this build does not support.
var ErrInvalidCostGroup = errors.New("invalid cost group")

const (
	unknownCostGroup = "(unknown)"
	roundHalf        = 0.5
)

// CostRates maps a provider, or a provider and model key, to a blended price per 1000 tokens.
type CostRates map[string]float64

// ResolveCostRates returns the default provider rates with the configured rates laid over them.
func ResolveCostRates(configured map[string]float64) CostRates {
	rates := CostRates{
		"openai":     leaf.CostRateOpenai,
		"anthropic":  leaf.CostRateAnthropic,
		"google":     leaf.CostRateGoogle,
		"vertex":     leaf.CostRateVertex,
		"openrouter": leaf.CostRateOpenrouter,
		"ollama":     leaf.CostRateOllama,
		"llamacpp":   leaf.CostRateLlamacpp,
		"mock":       leaf.CostRateMock,
	}
	maps.Copy(rates, configured)
	return rates
}

func checkTokens(tokens ...int64) error {
	if slices.ContainsFunc(tokens, func(count int64) bool { return count < 0 }) {
		return ErrNegativeTokens
	}
	return nil
}

// EstimateCost estimates the cost of a call from the blended rate of its provider or provider and model.
// Google bills prompt tokens at the input rate and the other tokens at the output rate.
func EstimateCost(rates CostRates, provider, model string, tokens, promptTokens int64) (float64, error) {
	if err := checkTokens(tokens, promptTokens); err != nil {
		return 0, err
	}
	rate, found := 0.0, false
	if model != "" {
		rate, found = rates[provider+":"+model]
	}
	if !found {
		rate = rates[provider]
	}
	if provider == "google" {
		inputTokens := min(promptTokens, tokens)
		input := float64(float64(inputTokens) * leaf.CostRateGoogleInput)
		output := float64(float64(tokens-inputTokens) * rate)
		return float64(input+output) / leaf.TokensPerCostUnit, nil
	}
	return float64(rate * (float64(tokens) / leaf.TokensPerCostUnit)), nil
}

// SplitPrice prices a call from the input and output price per million tokens of a model.
// The second result is false when the pricing has neither price.
func SplitPrice(pricing ModelPricing, promptTokens, completionTokens int64) (cost float64, priced bool, err error) {
	if err := checkTokens(promptTokens, completionTokens); err != nil {
		return 0, false, err
	}
	if pricing.InputPerMtok == nil && pricing.OutputPerMtok == nil {
		return 0, false, nil
	}
	inputCost := float64(float64(deref(pricing.InputPerMtok))*float64(promptTokens)) / leaf.TokensPerMtok
	outputCost := float64(float64(deref(pricing.OutputPerMtok))*float64(completionTokens)) / leaf.TokensPerMtok
	return inputCost + outputCost, true, nil
}

func deref(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

// CostDivergence returns the distance in percent between a reported and a computed cost.
// The second result is true when the distance exceeds the tolerance. A computed cost of zero never diverges.
func CostDivergence(reported, computed, tolerancePct float64) (deltaPct float64, diverged bool) {
	if computed == 0 {
		return 0, false
	}
	deltaPct = float64(math.Abs(reported-computed)/computed) * leaf.PercentScale
	return deltaPct, deltaPct > tolerancePct
}

// StalePriceAge returns the age in whole days of a static price and whether it is older than maxDays.
func StalePriceAge(nowMs int64, pricing ModelPricing, maxDays float64) (ageDays int64, stale bool) {
	const millisPerDay = 24 * 60 * 60 * 1000
	if pricing.Provenance != PricingProvenanceStatic || pricing.VerifiedAt == nil {
		return 0, false
	}
	age := float64(nowMs-*pricing.VerifiedAt) / millisPerDay
	return int64(math.Floor(age + roundHalf)), age > maxDays
}

// ResolveCostInput holds what ResolveCost needs to price one call.
type ResolveCostInput struct {
	Provider         string
	Model            string
	Tokens           int64
	PromptTokens     int64
	CompletionTokens int64
	Reported         *float64
	ReportedSource   *CostSource
	Pricing          *ModelPricing
	Rates            CostRates
}

// ResolvedCost is the cost of one call and where it came from.
// Reported and Computed hold the two values that a caller compares with CostDivergence.
type ResolvedCost struct {
	CostUSD  float64
	Source   CostSource
	Reported *float64
	Computed *float64
}

// ResolveCost picks the cost of a call. A valid reported cost wins over a registry computed split price,
// and the blended estimate comes last.
func ResolveCost(in ResolveCostInput) (ResolvedCost, error) {
	var reported *float64
	if in.Reported != nil && !math.IsNaN(*in.Reported) && !math.IsInf(*in.Reported, 0) && *in.Reported >= 0 {
		reported = in.Reported
	}
	var computed *float64
	if in.Pricing != nil && in.Model != "" {
		price, priced, err := SplitPrice(*in.Pricing, in.PromptTokens, in.CompletionTokens)
		if err != nil {
			return ResolvedCost{}, err
		}
		if priced {
			computed = &price
		}
	}
	switch {
	case reported != nil:
		source := CostSourceProviderReported
		if in.ReportedSource != nil {
			source = *in.ReportedSource
		}
		return ResolvedCost{CostUSD: *reported, Source: source, Reported: reported, Computed: computed}, nil
	case computed != nil:
		return ResolvedCost{CostUSD: *computed, Source: CostSourceRegistryComputed, Computed: computed}, nil
	}
	estimate, err := EstimateCost(in.Rates, in.Provider, in.Model, in.Tokens, in.PromptTokens)
	return ResolvedCost{CostUSD: estimate, Source: CostSourceEstimated}, err
}

// BudgetReservation asks to reserve an upper bound of a call cost against the daily caps.
type BudgetReservation struct {
	Service       string
	Transport     string
	EstimatedUSD  float64
	GlobalCapUSD  *float64
	ServiceCapUSD *float64
}

// BudgetState is the spend that counts against the caps before the reservation.
type BudgetState struct {
	PersistedCloud   float64 `json:"persistedCloud"`
	ReservedCloud    float64 `json:"reservedCloud"`
	PersistedService float64 `json:"persistedService"`
	ReservedService  float64 `json:"reservedService"`
}

// BudgetAllowance is the decision on a reservation. Reason is empty when the reservation is allowed.
type BudgetAllowance struct {
	Allowed bool
	Reason  string
}

// AdmitDailyBudget decides a reservation from the spend and the reservations that already count.
// An unpriced cloud call under a global cap is refused. Spend over a cap is refused, and spend at the cap passes.
func AdmitDailyBudget(request BudgetReservation, state BudgetState) BudgetAllowance {
	cloud := request.Transport == leaf.BindingTransportCloud
	unpriced := math.IsNaN(request.EstimatedUSD) || math.IsInf(request.EstimatedUSD, 0)
	if cloud && request.GlobalCapUSD != nil && unpriced {
		return BudgetAllowance{Reason: leaf.CostBudgetReasonPricingUnavailable}
	}
	if request.GlobalCapUSD != nil &&
		state.PersistedCloud+state.ReservedCloud+request.EstimatedUSD > *request.GlobalCapUSD {
		return BudgetAllowance{Reason: leaf.CostBudgetReasonExceeded}
	}
	if request.ServiceCapUSD != nil &&
		state.PersistedService+state.ReservedService+request.EstimatedUSD > *request.ServiceCapUSD {
		return BudgetAllowance{Reason: leaf.CostBudgetReasonExceeded}
	}
	return BudgetAllowance{Allowed: true}
}

func costGroupKey(record ProviderCostRecord, groupBy leaf.CostGroupBy) string {
	switch groupBy {
	case leaf.CostGroupByModel:
		return record.Model
	case leaf.CostGroupByService:
		return orUnknownGroup(record.Service)
	default:
		return orUnknownGroup(record.Portal)
	}
}

func orUnknownGroup(value *string) string {
	if value == nil {
		return unknownCostGroup
	}
	return *value
}

func emptyCostGroup(group string) GroupedCostRecord {
	zero := 0.0
	return GroupedCostRecord{
		Group: group, EstimatedCostUSD: &zero,
		CostBySource: map[CostSource]float64{
			CostSourceProviderReported: 0, CostSourceRegistryComputed: 0, CostSourceEstimated: 0,
		},
	}
}

// addRecordToCostGroup adds one record to its group. A record with no price counts as unpriced
// and makes the total of the group unknown.
func addRecordToCostGroup(row *GroupedCostRecord, record ProviderCostRecord) {
	calls := int64(1)
	if record.Requests != nil {
		calls = *record.Requests
	}
	row.Calls += calls
	row.PromptTokens += record.PromptTokens
	row.CompletionTokens += record.CompletionTokens
	if record.CacheReadTokens != nil {
		row.CacheReadTokens += *record.CacheReadTokens
	}
	if record.CacheCreationTokens != nil {
		row.CacheCreationTokens += *record.CacheCreationTokens
	}
	if record.EstimatedCostUSD == nil {
		row.UnpricedCalls += calls
		row.EstimatedCostUSD = nil
		return
	}
	source := CostSourceEstimated
	if record.CostSource != nil {
		source = *record.CostSource
	}
	row.CostBySource[source] += *record.EstimatedCostUSD
	if row.EstimatedCostUSD != nil {
		total := *row.EstimatedCostUSD + *record.EstimatedCostUSD
		row.EstimatedCostUSD = &total
	}
}

// GroupCostRecords groups cost records by model, portal or service and sorts the groups by name.
// The sort is by byte order. The reference sorts by locale. The role group is not available.
func GroupCostRecords(records []ProviderCostRecord, groupBy leaf.CostGroupBy) ([]GroupedCostRecord, error) {
	switch groupBy {
	case leaf.CostGroupByModel, leaf.CostGroupByPortal, leaf.CostGroupByService:
	case leaf.CostGroupByRole:
		return nil, errors.New("role cost grouping is not available: generation calls have no role attribution")
	default:
		return nil, ErrInvalidCostGroup
	}
	rows := map[string]*GroupedCostRecord{}
	for _, record := range records {
		key := costGroupKey(record, groupBy)
		row, found := rows[key]
		if !found {
			created := emptyCostGroup(key)
			row = &created
			rows[key] = row
		}
		addRecordToCostGroup(row, record)
	}
	grouped := make([]GroupedCostRecord, 0, len(rows))
	for _, row := range rows {
		grouped = append(grouped, *row)
	}
	slices.SortFunc(grouped, func(a, b GroupedCostRecord) int { return strings.Compare(a.Group, b.Group) })
	return grouped, nil
}
