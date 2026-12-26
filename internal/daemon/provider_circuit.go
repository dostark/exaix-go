package daemon

import (
	"context"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventProviderCircuitOpened records one route circuit opening.
	EventProviderCircuitOpened = "provider.circuit.opened"
	// EventProviderCircuitHalfOpened records one circuit open to half-open claim.
	EventProviderCircuitHalfOpened = "provider.circuit.half_opened"
	// EventProviderCircuitClosed records one circuit closing after recovery.
	EventProviderCircuitClosed = "provider.circuit.closed"
	// EventProviderCircuitCooldown records one route cooldown start.
	EventProviderCircuitCooldown = "provider.circuit.cooldown"

	recordProviderCircuit     = "provider.circuit"
	fieldCircuitDestinationID = "destination_id"
	fieldCircuitProviderID    = "provider_id"
	fieldCircuitModel         = "model"
	fieldCircuitFromState     = "from_state"
	fieldCircuitToState       = "to_state"
	fieldCircuitCause         = "cause"
	fieldCircuitFailureCount  = "failure_count"
	fieldCircuitOpenUntil     = "open_until"
)

type circuitKey struct {
	DestinationID string
	ProviderID    string
	Model         string
}

type circuitRegistry struct {
	mu       sync.Mutex
	limits   l0.CircuitLimits
	circuits map[circuitKey]*l0.Circuit
	clock    func() time.Time
}

func newCircuitRegistry(clock func() time.Time) *circuitRegistry {
	return &circuitRegistry{
		limits:   l0.DefaultCircuitLimits(),
		circuits: make(map[circuitKey]*l0.Circuit),
		clock:    clock,
	}
}

func (r *circuitRegistry) now() time.Time {
	return r.clock()
}

func (r *circuitRegistry) entry(key circuitKey, now time.Time) *l0.Circuit {
	circuit, ok := r.circuits[key]
	if !ok {
		circuit = l0.NewCircuit(r.limits, now)
		r.circuits[key] = circuit
	}
	return circuit
}

// AllowTicket decides one route attempt at now and returns the attempt token.
func (r *circuitRegistry) AllowTicket(
	key circuitKey, now time.Time,
) (l0.CircuitDecision, l0.CircuitTransition, l0.CircuitToken) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entry(key, now).AllowTicket(now)
}

// refuses reports whether AllowTicket would refuse the route at now. It changes no state and creates
// no entry.
func (r *circuitRegistry) refuses(key circuitKey, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	circuit, known := r.circuits[key]
	return known && circuit.Refuses(now)
}

// Record applies one attempt outcome to a route circuit at now.
func (r *circuitRegistry) Record(
	key circuitKey, result l0.CircuitResult, cause leaf.ProviderReason,
	now time.Time, cooldown time.Duration,
) l0.CircuitTransition {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entry(key, now).Record(result, cause, now, cooldown)
}

// RecordTicket applies one attempt outcome only when its token matches the route circuit.
func (r *circuitRegistry) RecordTicket(
	key circuitKey, token l0.CircuitToken, result l0.CircuitResult, cause leaf.ProviderReason,
	now time.Time, cooldown time.Duration,
) (l0.CircuitTransition, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entry(key, now).RecordToken(token, result, cause, now, cooldown)
}

type circuitAttempt struct {
	key           circuitKey
	active        bool
	probe         bool
	token         l0.CircuitToken
	retryAfterCap time.Duration
	// fallbackEligible reports that a refused attempt can use the fallback chain.
	fallbackEligible bool
}

type circuitTransitionPayload struct {
	AttemptID     string              `json:"attempt_id"`
	TraceID       string              `json:"trace_id"`
	DestinationID string              `json:"destination_id"`
	ProviderID    string              `json:"provider_id"`
	Model         string              `json:"model"`
	FromState     leaf.CircuitState   `json:"from_state"`
	ToState       leaf.CircuitState   `json:"to_state"`
	Cause         leaf.ProviderReason `json:"cause,omitempty"`
	FailureCount  int                 `json:"failure_count"`
	OpenUntil     time.Time           `json:"open_until,omitzero"`
	RetryAfterMs  int64               `json:"retry_after_ms,omitempty"`
}

// enterCircuit claims the route circuit for one attempt or refuses the attempt before any permit.
// A refusal by a cooldown or by a circuit that counted failures opened is fallback-eligible. A circuit
// that an auth or billing error opened is not, so the operator sees the error.
func (b *providerBroker) enterCircuit(
	ctx context.Context, call AdmittedCompletion, plan ordinalOnePlan,
) (circuitAttempt, error) {
	key := circuitKey{
		DestinationID: plan.permit.DestinationID(),
		ProviderID:    plan.route.ProviderID,
		Model:         plan.route.Model,
	}
	now := b.circuits.now()
	decision, transition, token := b.circuits.AllowTicket(key, now)
	switch decision {
	case l0.CircuitDecisionAllowedClosed:
		return circuitAttempt{key: key, active: true, token: token}, nil
	case l0.CircuitDecisionAllowedHalfOpenProbe:
		attempt := circuitAttempt{key: key, active: true, probe: true, token: token}
		if !transition.Changed {
			return attempt, nil
		}
		if err := b.appendCircuitTransition(
			ctx, call, key, EventProviderCircuitHalfOpened, transition, 0,
		); err != nil {
			b.circuits.RecordTicket(
				key, token, l0.CircuitResultProbeReleased, leaf.ProviderAuditUnavailable, now, 0,
			)
			return circuitAttempt{}, err
		}
		return attempt, nil
	case l0.CircuitDecisionDeniedCooldown:
		return b.denyCircuit(ctx, call, plan, key, leaf.ProviderRouteCooldown, true)
	case l0.CircuitDecisionDeniedOpen, l0.CircuitDecisionDeniedProbeInFlight:
		return b.denyCircuit(ctx, call, plan, key, leaf.ProviderCircuitOpen, !transition.OpenAtOnce)
	default:
		return b.denyCircuit(ctx, call, plan, key, leaf.ProviderCircuitOpen, false)
	}
}

// denyCircuit journals one refusal. A refusal without its journal row is never fallback-eligible.
func (b *providerBroker) denyCircuit(
	ctx context.Context, call AdmittedCompletion, plan ordinalOnePlan,
	key circuitKey, reason leaf.ProviderReason, fallbackEligible bool,
) (circuitAttempt, error) {
	size := plan.permit.BodyLen()
	payload := egressAuditPayload{
		AttemptID:        call.AttemptID,
		ConfigGeneration: b.activeConfigGeneration(),
		DestinationID:    key.DestinationID,
		Origin:           plan.permit.Origin(),
		Purpose:          plan.permit.Purpose(),
		Classification:   plan.permit.Classification(),
		PayloadBytes:     &size,
		PayloadDigest:    string(plan.permit.BodySHA256()),
		ProviderID:       key.ProviderID,
		Model:            key.Model,
		CredentialRef:    plan.permit.CredentialRef(),
		Ordinal:          plan.permit.Ordinal(),
	}
	err := b.recordDenial(ctx, call, payload, reason)
	return circuitAttempt{fallbackEligible: fallbackEligible && providerReasonOf(err) == reason}, err
}

func (b *providerBroker) abortCircuit(
	circuit circuitAttempt, cause leaf.ProviderReason,
) {
	if !circuit.active {
		return
	}
	result := l0.CircuitResultNotCounted
	if circuit.probe {
		result = l0.CircuitResultProbeReleased
	}
	if !cause.Valid() {
		cause = leaf.ProviderErrorReason
	}
	b.circuits.RecordTicket(circuit.key, circuit.token, result, cause, b.circuits.now(), 0)
}

func (b *providerBroker) recordCircuitDecision(
	ctx context.Context, call AdmittedCompletion, run providerDispatch, decision retryDecision,
) error {
	result, cooldown, cause := circuitOutcomeForDecision(decision, run.circuit.retryAfterCap)
	return b.recordCircuitOutcome(ctx, call, run, result, cause, cooldown)
}

func (b *providerBroker) recordCircuitOutcome(
	ctx context.Context, call AdmittedCompletion, run providerDispatch,
	result l0.CircuitResult, cause leaf.ProviderReason, cooldown time.Duration,
) error {
	if !run.circuit.active {
		return nil
	}
	transition, applied := b.circuits.RecordTicket(
		run.circuit.key, run.circuit.token, result, cause, b.circuits.now(), cooldown,
	)
	if !applied {
		return nil
	}
	event := circuitEventFor(result, transition)
	if event == "" {
		return nil
	}
	return b.appendCircuitTransition(ctx, call, run.circuit.key, event, transition, cooldown)
}

func (b *providerBroker) appendCircuitTransition(
	ctx context.Context, call AdmittedCompletion, key circuitKey,
	event string, transition l0.CircuitTransition, retryAfter time.Duration,
) error {
	payload := circuitTransitionPayload{
		AttemptID: call.AttemptID, TraceID: call.TraceID,
		DestinationID: key.DestinationID, ProviderID: key.ProviderID, Model: key.Model,
		FromState: transition.FromState, ToState: transition.State,
		Cause: transition.Cause, FailureCount: transition.FailureCount,
		OpenUntil: transition.OpenUntil,
	}
	if event == EventProviderCircuitCooldown {
		if retryAfter <= 0 {
			retryAfter = l0.CircuitDefaultPlain429Cooldown
		}
		payload.RetryAfterMs = retryAfter.Milliseconds()
	}
	input, err := b.newJournalInput(call.TraceID, key.ProviderID, event, payload)
	if err != nil {
		return b.auditUnavailable(call, event)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, []l1.JournalInput{input})
	if err != nil || !validJournalAck(ack, singleRowAckCount) {
		return b.auditUnavailable(call, event)
	}
	b.logCircuitTransition(call, key, transition)
	return nil
}

func (b *providerBroker) logCircuitTransition(
	call AdmittedCompletion, key circuitKey, transition l0.CircuitTransition,
) {
	b.cfg.Logger.Warn(
		recordProviderCircuit,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldCircuitDestinationID, key.DestinationID,
		fieldCircuitProviderID, key.ProviderID,
		fieldCircuitModel, key.Model,
		fieldCircuitFromState, string(transition.FromState),
		fieldCircuitToState, string(transition.State),
		fieldCircuitCause, string(transition.Cause),
		fieldCircuitFailureCount, transition.FailureCount,
		fieldCircuitOpenUntil, transition.OpenUntil.UTC(),
	)
}

func circuitEventFor(result l0.CircuitResult, transition l0.CircuitTransition) string {
	if result == l0.CircuitResultCooldown {
		return EventProviderCircuitCooldown
	}
	if !transition.Changed {
		return ""
	}
	switch transition.State {
	case leaf.CircuitStateOpen:
		return EventProviderCircuitOpened
	case leaf.CircuitStateHalfOpen:
		return EventProviderCircuitHalfOpened
	case leaf.CircuitStateClosed:
		return EventProviderCircuitClosed
	default:
		return ""
	}
}

func circuitOutcomeForDecision(
	decision retryDecision, retryAfterCap time.Duration,
) (l0.CircuitResult, time.Duration, leaf.ProviderReason) {
	if decision.Failure.Reason == "" && decision.Failure.Class == "" {
		return l0.CircuitResultSuccess, 0, ""
	}
	cause := decision.Failure.Reason
	switch decision.Failure.Class {
	case l0.OpenRouterFailureCountedFailure:
		return l0.CircuitResultCountedFailure, 0, cause
	case l0.OpenRouterFailureCooldown:
		return l0.CircuitResultCooldown, circuitCooldown(decision.RetryAfter, retryAfterCap), cause
	case l0.OpenRouterFailureOpenNow:
		return l0.CircuitResultOpenAtOnce, 0, cause
	case l0.OpenRouterFailureNotCounted:
		return l0.CircuitResultNotCounted, 0, cause
	default:
		return l0.CircuitResultNotCounted, 0, cause
	}
}

func circuitCooldown(retryAfter, retryAfterCap time.Duration) time.Duration {
	if retryAfter <= 0 {
		return l0.CircuitDefaultPlain429Cooldown
	}
	if retryAfterCap > 0 && retryAfter > retryAfterCap {
		return retryAfterCap
	}
	return retryAfter
}
