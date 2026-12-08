package l0

import (
	"encoding/json"
	"io/fs"
	"math"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

type rateReferenceCall struct {
	At         int64    `json:"at"`
	Prompt     string   `json:"prompt"`
	Tokens     int64    `json:"tokens"`
	Price      *float64 `json:"price"`
	Fail       bool     `json:"fail"`
	Unknown    bool     `json:"unknownCost"`
	Outcome    string   `json:"outcome"`
	Calls      int64    `json:"calls_this_minute"`
	HourTokens int64    `json:"tokens_this_hour"`
	Cost       float64  `json:"cost_this_day"`
}

type rateReferenceScenario struct {
	ID         string `json:"id"`
	Compatible bool   `json:"compatible"`
	Limits     struct {
		Calls  *float64 `json:"maxCallsPerMinute"`
		Tokens *float64 `json:"maxTokensPerHour"`
		Cost   *float64 `json:"maxCostPerDay"`
	} `json:"limits"`
	Events []rateReferenceCall `json:"calls"`
}

type rateReference struct {
	Suite     string                  `json:"suite"`
	Parent    string                  `json:"reference_parent"`
	Lock      string                  `json:"lock_sha256"`
	Scenarios []rateReferenceScenario `json:"scenarios"`
}

func TestRateWindowsMatchReference(t *testing.T) {
	t.Parallel()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, rateFixture)
	if err != nil {
		t.Fatal(err)
	}
	var fixture rateReference
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Suite != mockProviderSuiteID || fixture.Parent != pinnedParent ||
		fixture.Lock != mockProviderLockSHA256 || len(fixture.Scenarios) != 12 {
		t.Fatal("wrong rate limit reference provenance or case count")
	}
	for _, sc := range fixture.Scenarios {
		t.Run(sc.ID, func(t *testing.T) {
			t.Parallel()
			replayRateScenario(t, sc)
		})
	}
}

func unlimitedLimit(limit *float64) float64 {
	if limit == nil {
		return math.Inf(1)
	}
	return *limit
}

func replayRateScenario(t *testing.T, sc rateReferenceScenario) {
	t.Helper()
	w := NewRateWindows(time.UnixMilli(0))
	limits := RateLimits{
		Enabled: true, CallsPerMinute: unlimitedLimit(sc.Limits.Calls), TokensPerHour: unlimitedLimit(sc.Limits.Tokens),
	}
	var day DailyUsage
	for _, event := range sc.Events {
		if event.At > leaf.RateLimitWindowDayMs {
			day = DailyUsage{}
		}
		got := replayRateCall(&w, limits, sc, event, &day)
		want := goRateExpectation(sc.ID, event)
		if w.calls != want.Calls || w.tokens != want.HourTokens ||
			got != want.Outcome || day.ChargedNUSD != int64(math.Round(want.Cost*1e9)) {
			t.Fatalf("at %d: outcome %q, calls %d, tokens %d, charged %d; want %q, %d, %d, %g USD",
				event.At, got, w.calls, w.tokens, day.ChargedNUSD, want.Outcome, want.Calls, want.HourTokens, want.Cost)
		}
	}
}

func goRateExpectation(id string, event rateReferenceCall) rateReferenceCall {
	switch id {
	case "compatible-tokens-before-cost-without-global-budget":
		// The shared paid cap runs before the tokens check on every paid route.
		event.Outcome = leaf.CostBudgetReasonExceeded
	case "compatible-global-budget-before-tokens":
		// A token refusal leaves no open estimate. Integer nano-USD admits at equality.
		switch event.At {
		case 3:
			event.Outcome, event.Calls, event.HourTokens, event.Cost = "ok", 2, 200, 0.3
		case 4:
			event.Outcome, event.Cost = leaf.CostBudgetReasonExceeded, 0.3
		}
	}
	return event
}

func replayRateCall(
	w *RateWindows, limits RateLimits, sc rateReferenceScenario, event rateReferenceCall, day *DailyUsage,
) string {
	now := time.UnixMilli(event.At)
	if reason := w.CheckCalls(now, limits); reason != "" {
		return string(reason)
	}
	estimate := Admission{EstimatedTokens: event.Tokens}
	if !sc.Compatible {
		estimate.EstimatedTokens = min(int64(EstimateTokens(event.Prompt)), leaf.TokenEstimationMaxTokens)
	}
	if sc.Limits.Cost != nil && sc.Compatible {
		if event.Price == nil {
			return leaf.CostBudgetReasonPricingUnavailable
		}
		estimate.EstimatedNUSD = int64(math.Round(*event.Price * 1e9))
		capNUSD := int64(math.Round(*sc.Limits.Cost * 1e9))
		if reason, ok := DecidePaidBudget(capNUSD, *day, nil, estimate.EstimatedNUSD); !ok {
			return string(reason)
		}
	}
	if reason := w.Admit(now, limits, &estimate); reason != "" {
		return string(reason)
	}
	if event.Fail {
		w.Release(&estimate)
		return "inner_failure"
	}
	w.Settle(&estimate)
	if event.Unknown {
		day.UnknownCalls++
		return leaf.CostBudgetReasonPricingUnavailable
	}
	day.ChargedNUSD += estimate.EstimatedNUSD
	return "ok"
}

func TestRateWindowsLateReleaseRespectsReset(t *testing.T) {
	t.Parallel()
	now := time.UnixMilli(0)
	w := NewRateWindows(now)
	limits := RateLimits{Enabled: true, CallsPerMinute: 1, TokensPerHour: 20}
	old := Admission{EstimatedTokens: 10}
	fresh := Admission{EstimatedTokens: 10}
	if w.Admit(now, limits, &old) != "" || w.Admit(now.Add(time.Hour+time.Millisecond), limits, &fresh) != "" {
		t.Fatal("admissions on both sides of the reset must pass")
	}
	w.Release(&old)
	w.Settle(&fresh)
	w.Release(&fresh)
	if w.calls != 1 || w.tokens != 10 {
		t.Fatalf("late or repeated release changed the current window: %d calls, %d tokens", w.calls, w.tokens)
	}
}

func TestDecidePaidBudget(t *testing.T) {
	t.Parallel()
	const capNUSD = 1_000_000_000
	for _, tc := range []struct {
		name string
		day  DailyUsage
		open map[string]int64
		est  int64
		want leaf.ProviderReason
	}{
		{name: "exact", day: DailyUsage{ChargedNUSD: 800_000_000}, est: 200_000_000},
		{
			name: "one nano over", day: DailyUsage{ChargedNUSD: 800_000_000}, est: 200_000_001,
			want: leaf.ProviderReason(leaf.CostBudgetReasonExceeded),
		},
		{
			name: "twenty-one cents", day: DailyUsage{ChargedNUSD: 800_000_000}, est: 210_000_000,
			want: leaf.ProviderReason(leaf.CostBudgetReasonExceeded),
		},
		{
			name: "open call", day: DailyUsage{ChargedNUSD: 800_000_000}, open: map[string]int64{"a": 150_000_000},
			est: 150_000_000, want: leaf.ProviderReason(leaf.CostBudgetReasonExceeded),
		},
		{
			name: "unknown first", day: DailyUsage{ChargedNUSD: capNUSD, UnknownCalls: 1}, est: 1,
			want: leaf.ProviderReason(leaf.CostBudgetReasonPricingUnavailable),
		},
		{
			name: "orphan", day: DailyUsage{Unresolved: []string{"a"}}, est: 1,
			want: leaf.ProviderReason(leaf.CostBudgetReasonPricingUnavailable),
		},
		{
			name: "unresolved open counted once", day: DailyUsage{Unresolved: []string{"a"}, ChargedNUSD: 800_000_000},
			open: map[string]int64{"a": 150_000_000}, est: 50_000_000,
		},
		{
			name: "overflow", open: map[string]int64{"a": math.MaxInt64, "b": math.MaxInt64}, est: 1,
			want: leaf.ProviderReason(leaf.CostBudgetReasonExceeded),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reason, ok := DecidePaidBudget(capNUSD, tc.day, tc.open, tc.est)
			if reason != tc.want || ok != (tc.want == "") {
				t.Fatalf("got (%q, %v), want reason %q", reason, ok, tc.want)
			}
		})
	}
}
