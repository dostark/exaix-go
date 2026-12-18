package l0

import (
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

// RateLimits holds the windows and daily cap for a provider route.
type RateLimits struct {
	Enabled        bool
	CallsPerMinute float64
	TokensPerHour  float64
	CostPerDay     float64
}

// RateWindows counts admitted calls and estimated input tokens.
// The caller serializes access with the budget reservation.
type RateWindows struct {
	minute time.Time
	hour   time.Time
	calls  int64
	tokens int64
}

// Admission holds one estimate and the windows that accepted it.
type Admission struct {
	EstimatedTokens int64
	EstimatedNUSD   int64
	minute          time.Time
	hour            time.Time
	active          bool
}

// NewRateWindows starts empty windows at the supplied time.
func NewRateWindows(now time.Time) RateWindows {
	return RateWindows{minute: now, hour: now}
}

// CheckCalls refreshes both windows and checks the minute limit before measurement.
func (w *RateWindows) CheckCalls(now time.Time, limits RateLimits) leaf.ProviderReason {
	if !limits.Enabled {
		return ""
	}
	if now.Sub(w.minute).Milliseconds() > RateLimitWindowMinuteMs {
		w.minute, w.calls = now, 0
	}
	if now.Sub(w.hour).Milliseconds() > leaf.RateLimitWindowHourMs {
		w.hour, w.tokens = now, 0
	}
	if float64(w.calls) >= limits.CallsPerMinute {
		return leaf.ProviderCallsPerMinuteExceeded
	}
	return ""
}

// Admit checks both windows before reserving one call and its input tokens.
func (w *RateWindows) Admit(now time.Time, limits RateLimits, est *Admission) leaf.ProviderReason {
	if !limits.Enabled {
		return ""
	}
	if reason := w.CheckCalls(now, limits); reason != "" {
		return reason
	}
	if est.EstimatedTokens < 0 || float64(est.EstimatedTokens) > limits.TokensPerHour-float64(w.tokens) {
		return leaf.ProviderTokensPerHourExceeded
	}
	w.calls++
	w.tokens += est.EstimatedTokens
	est.minute, est.hour, est.active = w.minute, w.hour, true
	return ""
}

// Settle keeps the reserved estimate in the windows after a reply.
func (w *RateWindows) Settle(est *Admission) {
	est.active = false
}

// Release returns the reserved capacity to each window that still owns it.
func (w *RateWindows) Release(est *Admission) {
	if !est.active {
		return
	}
	if w.minute.Equal(est.minute) {
		w.calls--
	}
	if w.hour.Equal(est.hour) {
		w.tokens -= est.EstimatedTokens
	}
	est.active = false
}

// The paid ledger values. A paid reservation permit carries PaidBilling.
// A settlement row carries one of the three outcomes.
const (
	PaidBilling        = "paid"
	SettlementCharged  = "charged"
	SettlementReleased = "released"
	SettlementUnknown  = "unknown"
)

// DestinationUsage holds the paid ledger totals of one destination or unattributed rows.
type DestinationUsage struct {
	ChargedNUSD  int64
	UnknownCalls int64
	Unresolved   []string
}

// DailyUsage holds the known spend and unsettled paid calls of one local day.
type DailyUsage struct {
	ChargedNUSD   int64
	UnknownCalls  int64
	Unresolved    []string
	ByDestination map[string]DestinationUsage
	Unattributed  DestinationUsage
}

// ForDestination returns one destination's usage plus historical unattributed charges conservatively.
func (d DailyUsage) ForDestination(destinationID string) DailyUsage {
	dest := d.ByDestination[destinationID]
	unresolved := slices.Concat(dest.Unresolved, d.Unattributed.Unresolved)
	slices.Sort(unresolved)
	return DailyUsage{
		ChargedNUSD:  dest.ChargedNUSD + d.Unattributed.ChargedNUSD,
		UnknownCalls: dest.UnknownCalls + d.Unattributed.UnknownCalls,
		Unresolved:   unresolved,
	}
}

// DecidePaidBudget checks a finite cap using integer nano-USD and each open reservation once.
func DecidePaidBudget(
	capNUSD int64, day DailyUsage, open map[string]int64, est int64,
) (leaf.ProviderReason, bool) {
	if day.UnknownCalls != 0 || min(capNUSD, day.ChargedNUSD, est) < 0 {
		return leaf.ProviderPricingUnavailable, false
	}
	for _, id := range day.Unresolved {
		if _, ok := open[id]; !ok {
			return leaf.ProviderPricingUnavailable, false
		}
	}
	remaining := capNUSD - day.ChargedNUSD
	for _, amount := range open {
		if amount < 0 {
			return leaf.ProviderPricingUnavailable, false
		}
		if amount <= remaining {
			remaining -= amount
		} else {
			remaining = -1
		}
	}
	if est > remaining {
		return leaf.ProviderBudgetExceeded, false
	}
	return "", true
}
