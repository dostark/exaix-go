package daemon

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventProviderAdmissionRefused records a provider limit refusal before dispatch.
	EventProviderAdmissionRefused = "provider.admission.refused"

	recordProviderAdmission = "provider.admission"
	fieldEstimatedTokens    = "estimated_tokens"
	fieldEstimatedCost      = "estimated_cost"
	admissionAllowed        = "allowed"
	admissionRefused        = "refused"
	nanoUSDPerUSD           = 1_000_000_000
)

type providerAdmission struct {
	mu      sync.Mutex
	limits  l0.RateLimits
	windows l0.RateWindows
	day     *providerDay
}

// providerDay holds this run's open paid reservations of one local day. The journal holds the settled ones.
type providerDay struct {
	date string
	open map[string]int64
}

type admissionTarget struct {
	provider string
	model    string
	profile  schemas.CompatibleChatProfile
}

func (t admissionTarget) paid() bool {
	return t.profile == schemas.CompatibleProfileDeepSeek || t.profile == schemas.CompatibleProfileOpenAI
}

type providerReservation struct {
	owner    *providerAdmission
	estimate l0.Admission
	day      *providerDay
	id       string
	capped   bool
}

type admissionRefusalPayload struct {
	AttemptID string              `json:"attempt_id"`
	Provider  string              `json:"provider"`
	Model     string              `json:"model"`
	Reason    leaf.ProviderReason `json:"reason"`
}

func newProviderAdmission(cfg ProviderConfig) *providerAdmission {
	limits := cfg.Config.RateLimiting
	state := &providerAdmission{limits: l0.RateLimits{
		Enabled: limits.Enabled, CallsPerMinute: limits.MaxCallsPerMinute,
		TokensPerHour: limits.MaxTokensPerHour, CostPerDay: limits.MaxCostPerDay,
	}}
	if limits.Enabled {
		state.windows = l0.NewRateWindows(cfg.Clock())
	}
	return state
}

func (b *providerBroker) checkCallLimit(ctx context.Context, call AdmittedCompletion, target admissionTarget) error {
	a := b.admission
	if !a.limits.Enabled {
		return nil
	}
	a.mu.Lock()
	reason := a.windows.CheckCalls(b.cfg.Clock(), a.limits)
	a.mu.Unlock()
	if reason != "" {
		return b.refuseAdmission(ctx, call, target, l0.Admission{}, reason)
	}
	return nil
}

func (b *providerBroker) admit(
	ctx context.Context, call AdmittedCompletion, target admissionTarget, tokens, maxOutput int64,
) (*providerReservation, error) {
	if ctx.Err() != nil {
		return nil, providerReasonErr(leaf.ProviderCancelled)
	}
	estimate := l0.Admission{EstimatedTokens: tokens}
	priced := false
	if target.paid() {
		estimate.EstimatedNUSD, priced = b.estimatePaidCost(target, tokens, maxOutput)
	}
	reservation, reason := b.reserveAdmission(ctx, target, estimate, priced)
	if reason != "" {
		return nil, b.refuseAdmission(ctx, call, target, estimate, reason)
	}
	b.logAdmission(ctx, target, estimate, admissionAllowed)
	return reservation, nil
}

func (b *providerBroker) reserveAdmission(
	ctx context.Context, target admissionTarget, estimate l0.Admission, priced bool,
) (*providerReservation, leaf.ProviderReason) {
	a := b.admission
	a.mu.Lock()
	defer a.mu.Unlock()
	now := b.cfg.Clock()
	if reason := a.windows.CheckCalls(now, a.limits); reason != "" {
		return nil, reason
	}
	reservation := &providerReservation{owner: a, estimate: estimate}
	if target.paid() {
		if reason := a.checkPaid(ctx, now, reservation, priced, b.cfg.Usage); reason != "" {
			return nil, reason
		}
	}
	if reason := a.windows.Admit(now, a.limits, &reservation.estimate); reason != "" {
		return nil, reason
	}
	if reservation.day != nil && !b.openPaidReservation(reservation) {
		a.windows.Release(&reservation.estimate)
		return nil, leaf.ProviderAuditUnavailable
	}
	return reservation, ""
}

// checkPaid applies the shared paid cap to the journaled ledger of the day and this run's open reservations.
// A failed or missing ledger read refuses the call before any permit.
func (a *providerAdmission) checkPaid(
	ctx context.Context, now time.Time, reservation *providerReservation, priced bool, ledger UsageReader,
) leaf.ProviderReason {
	date, from, to := localDay(now)
	if a.day == nil || date > a.day.date {
		a.day = &providerDay{date: date, open: make(map[string]int64)}
	}
	reservation.day = a.day
	reservation.capped = a.limits.Enabled && !math.IsInf(a.limits.CostPerDay, 1)
	if !reservation.capped {
		return ""
	}
	capNUSD, validCap := toNanoUSD(a.limits.CostPerDay, math.Round)
	if !validCap || !priced || date < a.day.date {
		return leaf.ProviderPricingUnavailable
	}
	if ledger == nil {
		return leaf.ProviderAuditUnavailable
	}
	usage, err := ledger.DailyUsage(ctx, date, from, to)
	if err != nil {
		return leaf.ProviderAuditUnavailable
	}
	reason, _ := l0.DecidePaidBudget(capNUSD, usage, a.day.open, reservation.estimate.EstimatedNUSD)
	return reason
}

func (b *providerBroker) openPaidReservation(reservation *providerReservation) bool {
	id, err := b.cfg.NewID()
	if err != nil || id == "" {
		return false
	}
	open := reservation.day.open
	if _, exists := open[id]; exists {
		return false
	}
	reservation.id = id
	open[id] = reservation.estimate.EstimatedNUSD
	return true
}

func (b *providerBroker) estimatePaidCost(
	target admissionTarget, tokens, maxOutput int64,
) (int64, bool) {
	if maxOutput == 0 {
		maxOutput = leaf.TokenEstimationMaxTokens
	}
	price := b.prices[string(target.profile)+":"+target.model]
	usage := l0.CompatibleChatUsage{PromptTokens: tokens, CompletionTokens: maxOutput}
	cost, priced := l0.PriceCompatibleUsage(target.profile, target.model, usage, &price)
	if !priced {
		return 0, false
	}
	return toNanoUSD(cost, math.Ceil)
}

func toNanoUSD(cost float64, round func(float64) float64) (int64, bool) {
	nano := round(cost * nanoUSDPerUSD)
	if math.IsNaN(nano) || nano < 0 || nano >= float64(math.MaxInt64) {
		return 0, false
	}
	return int64(nano), true
}

func (r *providerReservation) release() {
	r.finish(false)
}

// settle keeps the token estimate of a call that may have generated output.
func (r *providerReservation) settle() {
	r.finish(true)
}

// finish resolves the window reservation and drops the open paid estimate. The settlement row is the charge.
func (r *providerReservation) finish(generated bool) {
	a := r.owner
	a.mu.Lock()
	defer a.mu.Unlock()
	if !generated {
		a.windows.Release(&r.estimate)
	} else {
		a.windows.Settle(&r.estimate)
	}
	if r.day != nil && r.id != "" {
		delete(r.day.open, r.id)
		r.id = ""
	}
}

func (b *providerBroker) refuseAdmission(
	ctx context.Context, call AdmittedCompletion,
	target admissionTarget, estimate l0.Admission, reason leaf.ProviderReason,
) error {
	b.logAdmission(ctx, target, estimate, admissionRefused)
	payload := admissionRefusalPayload{
		AttemptID: call.AttemptID, Provider: target.provider, Model: target.model, Reason: reason,
	}
	input, err := b.newJournalInput(call.TraceID, target.provider, EventProviderAdmissionRefused, payload)
	if err != nil {
		return b.auditUnavailable(call, EventProviderAdmissionRefused)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, []l1.JournalInput{input})
	if err != nil || !validJournalAck(ack, singleRowAckCount) {
		return b.auditUnavailable(call, EventProviderAdmissionRefused)
	}
	return providerReasonErr(reason)
}

func (b *providerBroker) logAdmission(
	ctx context.Context, target admissionTarget, estimate l0.Admission, outcome string,
) {
	b.cfg.Logger.DebugContext(ctx, recordProviderAdmission,
		fieldMeasureProvider, target.provider,
		fieldEstimatedTokens, estimate.EstimatedTokens,
		fieldEstimatedCost, float64(estimate.EstimatedNUSD)/nanoUSDPerUSD,
		fieldProviderOutcome, outcome,
	)
}
