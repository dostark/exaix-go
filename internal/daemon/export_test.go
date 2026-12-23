package daemon

import (
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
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

// RetrySettingsView exposes the resolved retry settings to external daemon tests.
type RetrySettingsView struct {
	MaxAttempts    int
	InitialDelayMs float64
	RetryAfterCap  time.Duration
	RequestTimeout time.Duration
}

// ResolveProviderRetrySettingsFor exposes provider-aware retry settings to external daemon tests.
func ResolveProviderRetrySettingsFor(
	cfg schemas.Config, provider leaf.ProviderType,
) RetrySettingsView {
	settings := resolveProviderRetrySettingsFor(cfg, provider)
	return RetrySettingsView{
		MaxAttempts: settings.maxAttempts, InitialDelayMs: settings.policy.InitialDelayMs,
		RetryAfterCap: settings.retryAfterCap, RequestTimeout: settings.requestTimeout,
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
	return p.registry.Allow(key, now)
}

// Record applies one result to a route key in the breaker registry at now.
func (p *CircuitRegistryProbe) Record(
	destinationID, providerID, model string,
	result l0.CircuitResult, cause leaf.ProviderReason, now time.Time, cooldown time.Duration,
) l0.CircuitTransition {
	key := circuitKey{DestinationID: destinationID, ProviderID: providerID, Model: model}
	return p.registry.Record(key, result, cause, now, cooldown)
}
