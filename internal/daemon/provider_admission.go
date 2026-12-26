package daemon

import (
	"context"
	"maps"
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
	mu              sync.Mutex
	limits          l0.RateLimits
	windows         l0.RateWindows
	day             *providerDay
	destinationCaps map[string]float64
}

// providerDay holds this run's open paid reservations of one local day. The journal holds the settled ones.
type providerDay struct {
	date string
	open map[string]int64
	// destinations holds the known destination of each open reservation.
	destinations map[string]string
}

// openFor returns the open reservations that count against the cap of one destination. A reservation
// without a known destination counts against each cap.
func (d *providerDay) openFor(destinationID string) map[string]int64 {
	open := maps.Clone(d.open)
	maps.DeleteFunc(open, func(id string, _ int64) bool {
		held := d.destinations[id]
		return held != "" && held != destinationID
	})
	return open
}

type admissionTarget struct {
	provider      string
	model         string
	profile       schemas.CompatibleChatProfile
	destinationID string
}

func (t admissionTarget) paid() bool {
	return t.profile == schemas.CompatibleProfileDeepSeek || t.profile == schemas.CompatibleProfileOpenAI ||
		t.profile == schemas.CompatibleProfileOpenRouter
}

type providerReservation struct {
	owner         *providerAdmission
	estimate      l0.Admission
	day           *providerDay
	id            string
	capped        bool
	settled       bool
	finished      bool
	destinationID string
}

type admissionRefusalPayload struct {
	AttemptID     string              `json:"attempt_id"`
	Provider      string              `json:"provider"`
	Model         string              `json:"model"`
	DestinationID string              `json:"destination_id,omitempty"`
	Reason        leaf.ProviderReason `json:"reason"`
}

func newProviderAdmission(cfg ProviderConfig) *providerAdmission {
	limits := cfg.Config.RateLimiting
	state := &providerAdmission{limits: l0.RateLimits{
		Enabled: limits.Enabled, CallsPerMinute: limits.MaxCallsPerMinute,
		TokensPerHour: limits.MaxTokensPerHour, CostPerDay: limits.MaxCostPerDay,
	}, destinationCaps: map[string]float64{}}
	for _, destination := range cfg.Config.Security.Egress.Destinations {
		if destination.MaxCostPerDay != nil {
			state.destinationCaps[destination.ID] = *destination.MaxCostPerDay
		}
	}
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
		if reason := a.checkPaid(ctx, now, reservation, priced, target, b.cfg.Usage); reason != "" {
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
	ctx context.Context, now time.Time, reservation *providerReservation, priced bool,
	target admissionTarget, ledger func(ctx context.Context, day string, from, to time.Time) (l0.DailyUsage, error),
) leaf.ProviderReason {
	date, from, to := localDay(now)
	if a.day == nil || date > a.day.date {
		a.day = &providerDay{date: date, open: make(map[string]int64), destinations: make(map[string]string)}
	}
	reservation.day = a.day
	reservation.destinationID = target.destinationID
	reservation.capped = true
	caps, valid := paidCaps(
		a.limits.CostPerDay, a.destinationCaps, target.destinationID,
	)
	if !valid || !priced || date < a.day.date {
		return leaf.ProviderPricingUnavailable
	}
	if ledger == nil {
		return leaf.ProviderAuditUnavailable
	}
	usage, err := ledger(ctx, date, from, to)
	if err != nil {
		return leaf.ProviderAuditUnavailable
	}
	if reason, _ := l0.DecidePaidBudget(
		caps.global, usage, a.day.open, reservation.estimate.EstimatedNUSD,
	); reason != "" {
		return reason
	}
	if !caps.hasDest {
		return ""
	}
	return destinationBudgetReason(
		caps.destination, usage, a.day.openFor(target.destinationID),
		reservation.estimate.EstimatedNUSD, target.destinationID,
	)
}

type paidCapLimits struct {
	global      int64
	destination int64
	hasDest     bool
}

func paidCaps(
	costPerDay float64, destinationCaps map[string]float64, destinationID string,
) (paidCapLimits, bool) {
	global, validGlobal := validatePaidCap(costPerDay)
	if !validGlobal {
		return paidCapLimits{}, false
	}
	if destinationID == "" {
		return paidCapLimits{global: global}, true
	}
	destinationCap, ok := destinationCaps[destinationID]
	if !ok {
		return paidCapLimits{global: global}, true
	}
	destination, validDestination := validatePaidCap(destinationCap)
	if !validDestination {
		return paidCapLimits{}, false
	}
	return paidCapLimits{global: global, destination: destination, hasDest: true}, true
}

func destinationBudgetReason(
	capNUSD int64, usage l0.DailyUsage, open map[string]int64, estimate int64, destinationID string,
) leaf.ProviderReason {
	reason, _ := l0.DecidePaidBudget(capNUSD, usage.ForDestination(destinationID), open, estimate)
	if reason == leaf.ProviderBudgetExceeded {
		return leaf.ProviderDestinationBudgetExceeded
	}
	return reason
}

func validatePaidCap(costPerDay float64) (int64, bool) {
	if math.IsNaN(costPerDay) || math.IsInf(costPerDay, 0) || costPerDay <= 0 {
		return 0, false
	}
	return toNanoUSD(costPerDay, math.Round)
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
	reservation.day.destinations[id] = reservation.destinationID
	return true
}

func (b *providerBroker) estimatePaidCost(
	target admissionTarget, tokens, maxOutput int64,
) (int64, bool) {
	if maxOutput == 0 {
		maxOutput = leaf.TokenEstimationMaxTokens
	}
	if target.profile == schemas.CompatibleProfileOpenRouter {
		return l0.EstimateOpenRouterCost(target.model, tokens, maxOutput)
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

// finish resolves the window reservation and drops the open paid estimate once.
// The settlement row is the durable charge.
func (r *providerReservation) finish(generated bool) {
	if r == nil || r.owner == nil {
		return
	}
	a := r.owner
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.finished {
		return
	}
	r.finished = true
	if !generated {
		a.windows.Release(&r.estimate)
	} else {
		a.windows.Settle(&r.estimate)
	}
	if r.day != nil && r.id != "" {
		delete(r.day.open, r.id)
		delete(r.day.destinations, r.id)
		r.id = ""
	}
}

func (b *providerBroker) refuseAdmission(
	ctx context.Context, call AdmittedCompletion,
	target admissionTarget, estimate l0.Admission, reason leaf.ProviderReason,
) error {
	b.logAdmission(ctx, target, estimate, admissionRefused)
	payload := admissionRefusalPayload{
		AttemptID: call.AttemptID, Provider: target.provider, Model: target.model,
		DestinationID: target.destinationID, Reason: reason,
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
