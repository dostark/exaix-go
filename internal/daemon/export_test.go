package daemon

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// BuildRouteRequest exposes the package-level OpenRouter request builder to external daemon tests.
func BuildRouteRequest(
	cfg schemas.Config,
	plan l0.ProviderRoutePlan,
	routeID l0.RouteID,
	route l0.CompatibleRoute,
	req l0.RouteRequest,
	managedHop bool,
) (l0.CompatibleChatRequest, error) {
	return buildRouteRequest(cfg, plan, routeID, route, req, managedHop)
}

// NativeSpecOf exposes the native limits of an attempt to external daemon tests.
func NativeSpecOf(handler WorkerHandler) *NativeExecutionSpec {
	answering, ok := handler.(*attemptHandler)
	if !ok {
		return nil
	}
	return answering.run.req.ExecuteStep.Native
}

// NativeSpecFor exposes the native gate to external daemon tests.
func NativeSpecFor(cfg schemas.Config, selection l0.ProviderSelection) (*NativeExecutionSpec, error) {
	return nativeExecutionSpec(cfg, selection, l0.PromptBudget{})
}

// CutExecutionPrompt exposes the section cuts to external daemon tests.
func CutExecutionPrompt(prompt *attempt.ExecutionPrompt, budget l0.PromptBudgetSections) []string {
	return cutExecutionPrompt(prompt, budget)
}

// RetrySettingsView exposes the resolved retry settings to external daemon tests.
type RetrySettingsView struct {
	MaxAttempts    int
	InitialDelayMs float64
	RetryAfterCap  time.Duration
}

// ResolveProviderRetrySettingsFor exposes provider-aware retry settings to external daemon tests.
func ResolveProviderRetrySettingsFor(
	cfg schemas.Config, provider leaf.ProviderType,
) RetrySettingsView {
	settings := resolveProviderRetrySettingsFor(cfg, provider)
	return RetrySettingsView{
		MaxAttempts: settings.maxAttempts, InitialDelayMs: settings.policy.InitialDelayMs,
		RetryAfterCap: settings.retryAfterCap,
	}
}

// ResolveProviderRequestTimeoutFor exposes the provider timeout precedence to external daemon tests.
func ResolveProviderRequestTimeoutFor(
	cfg schemas.Config, target l0.RouteTarget, provider leaf.ProviderType,
) time.Duration {
	return resolveProviderRequestTimeoutFor(cfg, target, provider)
}

// RetryDecisionView exposes the mapped status/retry decision to external daemon tests.
type RetryDecisionView struct {
	Retryable         bool
	RetryAfter        time.Duration
	Cause             string
	Class             l0.OpenRouterFailureClass
	Reason            leaf.ProviderReason
	FailureRetryable  bool
	FailureRetryAfter time.Duration
}

// RetryDecisionForRoute exposes the single status/retry helper to external daemon tests.
func RetryDecisionForRoute(
	route l0.RouteKind, status int, retryAfter time.Duration, rawErrorBody []byte, sendErr error,
) RetryDecisionView {
	decision := retryDecisionForRoute(route, status, retryAfter, rawErrorBody, sendErr)
	return RetryDecisionView{
		Retryable: decision.Retryable, RetryAfter: decision.RetryAfter, Cause: decision.Cause,
		Class: decision.Failure.Class, Reason: decision.Failure.Reason,
		FailureRetryable: decision.Failure.Retryable, FailureRetryAfter: decision.Failure.RetryAfter,
	}
}

// MeasureModelForRoute exposes the estimator model selector to external daemon tests.
func MeasureModelForRoute(route l0.CompatibleRoute) string {
	return measureModelForRoute(route)
}

// CircuitRegistryProbe exposes the in-memory breaker registry to external daemon tests.
type CircuitRegistryProbe struct {
	registry *circuitRegistry
}

// NewCircuitRegistryProbe builds a breaker registry with the supplied clock.
func NewCircuitRegistryProbe(clock func() time.Time) *CircuitRegistryProbe {
	return &CircuitRegistryProbe{registry: newCircuitRegistry(clock)}
}

// Allow asks the breaker registry for one route key decision at now.
func (p *CircuitRegistryProbe) Allow(
	destinationID, providerID, model string, now time.Time,
) (l0.CircuitDecision, l0.CircuitTransition) {
	key := circuitKey{DestinationID: destinationID, ProviderID: providerID, Model: model}
	decision, transition, _ := p.registry.AllowTicket(key, now)
	return decision, transition
}

// Record applies one result to a route key in the breaker registry at now.
func (p *CircuitRegistryProbe) Record(
	destinationID, providerID, model string,
	result l0.CircuitResult, cause leaf.ProviderReason, now time.Time, cooldown time.Duration,
) l0.CircuitTransition {
	key := circuitKey{DestinationID: destinationID, ProviderID: providerID, Model: model}
	return p.registry.Record(key, result, cause, now, cooldown)
}

// ValidateSettlementWrite exercises the real settlement write path on one active paid reservation.
func ValidateSettlementWrite(
	outcome string, costNUSD, reservedNUSD *int64, source, status string,
) error {
	rowID := 0
	b := &providerBroker{cfg: ProviderConfig{
		NewID: func() (string, error) {
			rowID++
			return fmt.Sprintf("validate-row-%d", rowID), nil
		},
		Clock: func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
	}}
	owner := &providerAdmission{}
	reservation := &providerReservation{
		owner: owner, id: "validate-call",
		day:           &providerDay{date: "2026-12-08", open: map[string]int64{"validate-call": 100}},
		destinationID: "openrouter", estimate: l0.Admission{EstimatedNUSD: 100},
	}
	run := providerDispatch{
		route:       l0.CompatibleRoute{ProviderID: "openrouter-openai/gpt-4o-mini", Model: "openai/gpt-4o-mini"},
		reservation: reservation,
	}
	call := AdmittedCompletion{AttemptID: "validate-attempt", TraceID: "validate-trace"}
	_, err := b.withSettlement(call, run, []l1.JournalInput{{ID: "term-1"}}, callSettlement{
		Outcome: outcome, CostNUSD: costNUSD, CostStatus: status, CostSource: source, ReservedNUSD: reservedNUSD,
	})
	return err
}

// AdmitFallbackHop exposes one hop admission to external daemon tests.
func AdmitFallbackHop(
	ctx context.Context, broker ProviderBroker, route l0.RouteID, req l0.RouteRequest, ordinal int,
) (RouteAdmission, leaf.ProviderReason) {
	b, ok := broker.(*providerBroker)
	if !ok {
		return RouteAdmission{}, leaf.ProviderErrorReason
	}
	return b.admitFallbackHop(ctx, route, req, ordinal)
}

// BrokerCircuits exposes the breaker registry of one broker to external daemon tests.
func BrokerCircuits(broker ProviderBroker) *CircuitRegistryProbe {
	b, ok := broker.(*providerBroker)
	if !ok {
		return nil
	}
	return &CircuitRegistryProbe{registry: b.circuits}
}

// ToNanoUSD exposes the reservation cost conversion, rounded up, to external daemon tests.
func ToNanoUSD(cost float64) (int64, bool) {
	return toNanoUSD(cost, math.Ceil)
}

// ProviderEgressConfigured checks the startup policy of the zero route without credential use or egress.
func ProviderEgressConfigured(cfg schemas.Config) bool {
	return ProviderEgressConfiguredFor(cfg, l0.ProviderRoutePlan{}, l0.ProviderSelection{})
}
