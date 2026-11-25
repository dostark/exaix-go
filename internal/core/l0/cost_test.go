package l0

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	costFixtureNow   = "now_ms"
	millisPerDayTest = 24 * 60 * 60 * 1000
)

type costUsage struct {
	PromptTokens     int64       `json:"promptTokens"`
	CompletionTokens int64       `json:"completionTokens"`
	TotalTokens      int64       `json:"totalTokens"`
	CostUSD          *float64    `json:"costUsd"`
	CostSource       *CostSource `json:"costSource"`
}

type costPriceCase struct {
	InputPerMtok   *float64          `json:"inputPerMtok"`
	OutputPerMtok  *float64          `json:"outputPerMtok"`
	Provenance     PricingProvenance `json:"provenance"`
	VerifiedDaysAg *float64          `json:"verifiedDaysAgo"`
}

type costRateConfig struct {
	Rates           map[string]float64 `json:"rates"`
	TolerancePct    *float64           `json:"tolerancePct"`
	StalenessMaxDay *float64           `json:"stalenessMaxDays"`
}

type divergencePayload struct {
	Reported float64 `json:"reported"`
	Computed float64 `json:"computed"`
	DeltaPct float64 `json:"delta_pct"`
}

type stalePayload struct {
	AgeDays int64 `json:"age_days"`
}

type generationCase struct {
	Name       string              `json:"name"`
	Config     costRateConfig      `json:"config"`
	Provider   string              `json:"provider"`
	Model      string              `json:"model"`
	Usage      costUsage           `json:"usage"`
	Pricing    *costPriceCase      `json:"pricing"`
	CostUSD    float64             `json:"cost_usd"`
	CostSource *CostSource         `json:"cost_source"`
	Divergence []divergencePayload `json:"divergence"`
	Stale      []stalePayload      `json:"stale"`
}

type budgetStepCase struct {
	Op           string      `json:"op"`
	Service      string      `json:"service"`
	Transport    string      `json:"transport"`
	EstimatedUSD float64     `json:"estimatedUsd"`
	GlobalCapUSD *float64    `json:"globalCapUsd"`
	ServiceCap   *float64    `json:"serviceCapUsd"`
	State        BudgetState `json:"state"`
	Allowed      bool        `json:"allowed"`
	Reason       *string     `json:"reason"`
}

type groupedFixture struct {
	GroupBy leaf.CostGroupBy    `json:"group_by"`
	Groups  []GroupedCostRecord `json:"groups"`
}

type costFixture struct {
	NowMs      int64            `json:"now_ms"`
	Generation []generationCase `json:"generation"`
	Budget     []struct {
		Name  string           `json:"name"`
		Steps []budgetStepCase `json:"steps"`
	} `json:"budget"`
	Grouping struct {
		Records []ProviderCostRecord `json:"records"`
		Grouped []groupedFixture     `json:"grouped"`
	} `json:"grouping"`
}

func loadCostFixture(t *testing.T) costFixture {
	t.Helper()
	var ref costFixture
	loadBehaviorFixture(t, "cost", &ref)
	return ref
}

func (c generationCase) resolveInput(nowMs int64) ResolveCostInput {
	in := ResolveCostInput{
		Provider: c.Provider, Model: c.Model, Tokens: c.Usage.TotalTokens,
		PromptTokens: c.Usage.PromptTokens, CompletionTokens: c.Usage.CompletionTokens,
		Reported: c.Usage.CostUSD, ReportedSource: c.Usage.CostSource, Rates: ResolveCostRates(c.Config.Rates),
	}
	if c.Pricing != nil {
		pricing := ModelPricing{
			Provider: c.Provider, Model: c.Model, InputPerMtok: c.Pricing.InputPerMtok,
			OutputPerMtok: c.Pricing.OutputPerMtok, Provenance: c.Pricing.Provenance,
		}
		if c.Pricing.VerifiedDaysAg != nil {
			verified := int64(math.Floor(float64(nowMs) - *c.Pricing.VerifiedDaysAg*millisPerDayTest + 0.5))
			pricing.VerifiedAt = &verified
		}
		in.Pricing = &pricing
	}
	return in
}

func (c generationCase) tolerance() float64 {
	if c.Config.TolerancePct != nil {
		return *c.Config.TolerancePct
	}
	return leaf.DefaultCostDivergenceTolerancePct
}

func TestCostArithmeticAndRoundingMatchReference(t *testing.T) {
	ref := loadCostFixture(t)
	for _, tc := range ref.Generation {
		resolved, err := ResolveCost(tc.resolveInput(ref.NowMs))
		if err != nil {
			t.Errorf("%s: %v", tc.Name, err)
			continue
		}
		if resolved.CostUSD != tc.CostUSD {
			t.Errorf("%s: got cost %v, want %v", tc.Name, resolved.CostUSD, tc.CostUSD)
		}
		if tc.CostSource == nil || resolved.Source != *tc.CostSource {
			t.Errorf("%s: got source %q, want %v", tc.Name, resolved.Source, tc.CostSource)
		}
	}
}

func TestCostDivergenceMatchesReference(t *testing.T) {
	ref := loadCostFixture(t)
	for _, tc := range ref.Generation {
		resolved, err := ResolveCost(tc.resolveInput(ref.NowMs))
		if err != nil || resolved.Reported == nil || resolved.Computed == nil {
			if len(tc.Divergence) != 0 {
				t.Errorf("%s: the reference reports a divergence but there is nothing to compare", tc.Name)
			}
			continue
		}
		delta, diverged := CostDivergence(*resolved.Reported, *resolved.Computed, tc.tolerance())
		if diverged != (len(tc.Divergence) == 1) {
			t.Errorf("%s: got diverged %v, want %d events", tc.Name, diverged, len(tc.Divergence))
		}
		if diverged && delta != tc.Divergence[0].DeltaPct {
			t.Errorf("%s: got delta %v, want %v", tc.Name, delta, tc.Divergence[0].DeltaPct)
		}
	}
}

func TestCostStalePriceAgeMatchesReference(t *testing.T) {
	ref := loadCostFixture(t)
	for _, tc := range ref.Generation {
		if tc.Pricing == nil || tc.Config.StalenessMaxDay == nil {
			continue
		}
		pricing := tc.resolveInput(ref.NowMs).Pricing
		age, stale := StalePriceAge(ref.NowMs, *pricing, *tc.Config.StalenessMaxDay)
		if stale != (len(tc.Stale) == 1) || (stale && age != tc.Stale[0].AgeDays) {
			t.Errorf("%s: got %d %v, want %+v", tc.Name, age, stale, tc.Stale)
		}
	}
}

func TestCostBudgetAdmissionMatchesReference(t *testing.T) {
	for _, scenario := range loadCostFixture(t).Budget {
		for i, step := range scenario.Steps {
			if step.Op != "reserve" {
				continue
			}
			got := AdmitDailyBudget(BudgetReservation{
				Service: step.Service, Transport: step.Transport, EstimatedUSD: step.EstimatedUSD,
				GlobalCapUSD: step.GlobalCapUSD, ServiceCapUSD: step.ServiceCap,
			}, step.State)
			wantReason := ""
			if step.Reason != nil {
				wantReason = *step.Reason
			}
			if got.Allowed != step.Allowed || got.Reason != wantReason {
				t.Errorf("%s step %d: got %+v, want %v %q", scenario.Name, i, got, step.Allowed, wantReason)
			}
		}
	}
}

func TestCostBudgetRejectsAnUnpricedCloudCall(t *testing.T) {
	limit := 5.0
	got := AdmitDailyBudget(BudgetReservation{
		Transport: leaf.BindingTransportCloud, EstimatedUSD: math.NaN(), GlobalCapUSD: &limit,
	}, BudgetState{})
	if got.Allowed || got.Reason != leaf.CostBudgetReasonPricingUnavailable {
		t.Fatalf("got %+v", got)
	}
}

func TestCostGroupingMatchesReference(t *testing.T) {
	ref := loadCostFixture(t)
	for _, want := range ref.Grouping.Grouped {
		got, err := GroupCostRecords(ref.Grouping.Records, want.GroupBy)
		if err != nil {
			t.Fatalf("%s: %v", want.GroupBy, err)
		}
		gotJSON, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		wantJSON, err := json.Marshal(want.Groups)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		requireSameJSON(t, gotJSON, wantJSON)
	}
}

func TestCostGroupingRejectsTheRoleGroup(t *testing.T) {
	if _, err := GroupCostRecords(nil, leaf.CostGroupByRole); err == nil {
		t.Fatal("role grouping must fail: generation calls carry no role")
	}
}

func TestCostRejectsNegativeTokens(t *testing.T) {
	rates := ResolveCostRates(nil)
	if _, err := EstimateCost(rates, "openai", "m", -1, 0); !errors.Is(err, ErrNegativeTokens) {
		t.Fatalf("got %v", err)
	}
	if _, err := EstimateCost(rates, "openai", "m", 10, -1); !errors.Is(err, ErrNegativeTokens) {
		t.Fatalf("got %v", err)
	}
	if _, _, err := SplitPrice(ModelPricing{}, 1, -1); !errors.Is(err, ErrNegativeTokens) {
		t.Fatalf("got %v", err)
	}
}

func FuzzCalculateTokenCost(f *testing.F) {
	f.Add("google", int64(1000), int64(600))
	f.Add("anthropic", int64(0), int64(0))
	f.Add("other", int64(math.MaxInt32), int64(1))
	rates := ResolveCostRates(map[string]float64{"google:m": 0.01})
	f.Fuzz(func(t *testing.T, provider string, tokens, prompt int64) {
		cost, err := EstimateCost(rates, provider, "m", tokens, prompt)
		if tokens < 0 || prompt < 0 {
			if err == nil {
				t.Fatal("a negative token count must fail")
			}
			return
		}
		if err != nil || math.IsNaN(cost) || cost < 0 {
			t.Fatalf("cost %v, error %v", cost, err)
		}
	})
}

func TestCostGroupingCountsUnpricedCallsByRequests(t *testing.T) {
	requests := int64(3)
	priced := 2.0
	records := []ProviderCostRecord{
		{Model: "m", Requests: &requests},
		{Model: "m", EstimatedCostUSD: &priced},
	}
	got, err := GroupCostRecords(records, leaf.CostGroupByModel)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v %v", got, err)
	}
	if got[0].UnpricedCalls != 3 || got[0].Calls != 4 || got[0].EstimatedCostUSD != nil {
		t.Fatalf("got %+v", got[0])
	}
	if got[0].CostBySource[CostSourceEstimated] != priced {
		t.Fatalf("the priced record is missing from its source: %+v", got[0].CostBySource)
	}
}
