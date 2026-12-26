package l0

import (
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

// Circuit breaker defaults from the recorded provider policy.
const (
	// CircuitDefaultFailureThreshold opens a closed circuit after this many counted failures.
	CircuitDefaultFailureThreshold = 5
	// CircuitDefaultResetTimeout keeps an open circuit open for this wait.
	CircuitDefaultResetTimeout = 60 * time.Second
	// CircuitDefaultHalfOpenSuccessThreshold closes a half-open circuit after this many successes.
	CircuitDefaultHalfOpenSuccessThreshold = 2
	// CircuitOpenAtOnceCooldown keeps an open-at-once circuit open for this wait.
	CircuitOpenAtOnceCooldown = 15 * time.Minute
	// CircuitDefaultPlain429Cooldown sets the plain 429 cooldown when no valid Retry-After is present.
	CircuitDefaultPlain429Cooldown = 60 * time.Second
)

// CircuitLimits holds the thresholds and waits of one circuit breaker.
type CircuitLimits struct {
	FailureThreshold         int
	ResetTimeout             time.Duration
	HalfOpenSuccessThreshold int
	OpenAtOnceCooldown       time.Duration
	Plain429Cooldown         time.Duration
}

// DefaultCircuitLimits returns the recorded circuit breaker defaults.
func DefaultCircuitLimits() CircuitLimits {
	return CircuitLimits{
		FailureThreshold:         CircuitDefaultFailureThreshold,
		ResetTimeout:             CircuitDefaultResetTimeout,
		HalfOpenSuccessThreshold: CircuitDefaultHalfOpenSuccessThreshold,
		OpenAtOnceCooldown:       CircuitOpenAtOnceCooldown,
		Plain429Cooldown:         CircuitDefaultPlain429Cooldown,
	}
}

// CircuitDecision is the admission decision of Circuit.Allow.
type CircuitDecision string

// Circuit decision values.
const (
	CircuitDecisionAllowedClosed        CircuitDecision = "allowed_closed"
	CircuitDecisionAllowedHalfOpenProbe CircuitDecision = "allowed_half_open_probe"
	CircuitDecisionDeniedOpen           CircuitDecision = "denied_open"
	CircuitDecisionDeniedCooldown       CircuitDecision = "denied_cooldown"
	CircuitDecisionDeniedProbeInFlight  CircuitDecision = "denied_probe_in_flight"
)

// CircuitResult is the outcome that Circuit.Record applies.
type CircuitResult string

// Circuit result values.
const (
	CircuitResultSuccess        CircuitResult = "success"
	CircuitResultCountedFailure CircuitResult = "counted_failure"
	CircuitResultOpenAtOnce     CircuitResult = "open_at_once"
	CircuitResultCooldown       CircuitResult = "cooldown"
	CircuitResultNotCounted     CircuitResult = "not_counted"
	CircuitResultProbeReleased  CircuitResult = "probe_released"
)

// CircuitToken binds one admitted attempt to the circuit epoch and half-open probe
// that granted it. A result recorded with a stale token changes no state.
type CircuitToken struct {
	generation uint64
	probe      uint64
}

// CircuitTransition describes the circuit state after an Allow or Record call.
type CircuitTransition struct {
	FromState    leaf.CircuitState
	State        leaf.CircuitState
	Changed      bool
	Cause        leaf.ProviderReason
	FailureCount int
	OpenUntil    time.Time
	// OpenAtOnce reports that an open-at-once failure caused the last opening of an open or
	// half-open circuit. It is false when counted failures caused that opening.
	OpenAtOnce bool
}

// Circuit is an in-memory per-route circuit breaker over an injected clock.
type Circuit struct {
	mu            sync.Mutex
	limits        CircuitLimits
	state         leaf.CircuitState
	failureCount  int
	successCount  int
	probeInFlight bool
	openAtOnce    bool
	openUntil     time.Time
	cooldownUntil time.Time
	generation    uint64
	probeSeq      uint64
}

// NewCircuit starts a closed circuit with the supplied limits.
func NewCircuit(limits CircuitLimits, _ time.Time) *Circuit {
	return &Circuit{limits: limits, state: leaf.CircuitStateClosed, generation: 1}
}

// AllowTicket decides whether a call may proceed at now and returns the token that
// binds the attempt outcome to this admission epoch and probe owner.
func (c *Circuit) AllowTicket(now time.Time) (CircuitDecision, CircuitTransition, CircuitToken) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var decision CircuitDecision
	var transition CircuitTransition
	switch c.state {
	case leaf.CircuitStateClosed:
		decision, transition = c.allowClosed(now)
	case leaf.CircuitStateOpen:
		decision, transition = c.allowOpen(now)
	case leaf.CircuitStateHalfOpen:
		decision, transition = c.allowHalfOpen(now)
	default:
		decision, transition = CircuitDecisionDeniedOpen, c.transition(c.state, c.state, false, "", now)
	}
	var token CircuitToken
	switch decision {
	case CircuitDecisionAllowedClosed:
		token = CircuitToken{generation: c.generation}
	case CircuitDecisionAllowedHalfOpenProbe:
		token = CircuitToken{generation: c.generation, probe: c.probeSeq}
	case CircuitDecisionDeniedOpen, CircuitDecisionDeniedCooldown, CircuitDecisionDeniedProbeInFlight:
		token = CircuitToken{}
	}
	return decision, transition, token
}

// Refuses reports whether AllowTicket would refuse a call at now. It changes no state.
func (c *Circuit) Refuses(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	cooled := !c.cooldownUntil.IsZero() && now.Before(c.cooldownUntil)
	switch c.state {
	case leaf.CircuitStateClosed:
		return cooled
	case leaf.CircuitStateOpen:
		return now.Before(c.openUntil)
	case leaf.CircuitStateHalfOpen:
		return cooled || c.probeInFlight
	default:
		return true
	}
}

func (c *Circuit) allowClosed(now time.Time) (CircuitDecision, CircuitTransition) {
	if !c.cooldownUntil.IsZero() && now.Before(c.cooldownUntil) {
		transition := c.transition(leaf.CircuitStateClosed, leaf.CircuitStateClosed, false, "", now)
		transition.OpenUntil = c.cooldownUntil
		return CircuitDecisionDeniedCooldown, transition
	}
	return CircuitDecisionAllowedClosed, c.transition(leaf.CircuitStateClosed, leaf.CircuitStateClosed, false, "", now)
}

func (c *Circuit) allowOpen(now time.Time) (CircuitDecision, CircuitTransition) {
	if now.Before(c.openUntil) {
		transition := c.transition(leaf.CircuitStateOpen, leaf.CircuitStateOpen, false, "", now)
		transition.OpenUntil = c.openUntil
		return CircuitDecisionDeniedOpen, transition
	}
	c.state = leaf.CircuitStateHalfOpen
	c.generation++
	c.successCount = 0
	c.probeInFlight = true
	c.probeSeq++
	c.openUntil = time.Time{}
	transition := c.transition(leaf.CircuitStateOpen, leaf.CircuitStateHalfOpen, true, "", now)
	return CircuitDecisionAllowedHalfOpenProbe, transition
}

func (c *Circuit) allowHalfOpen(now time.Time) (CircuitDecision, CircuitTransition) {
	if !c.cooldownUntil.IsZero() && now.Before(c.cooldownUntil) {
		transition := c.transition(leaf.CircuitStateHalfOpen, leaf.CircuitStateHalfOpen, false, "", now)
		transition.OpenUntil = c.cooldownUntil
		return CircuitDecisionDeniedCooldown, transition
	}
	if c.probeInFlight {
		return CircuitDecisionDeniedProbeInFlight,
			c.transition(leaf.CircuitStateHalfOpen, leaf.CircuitStateHalfOpen, false, "", now)
	}
	c.probeInFlight = true
	c.probeSeq++
	return CircuitDecisionAllowedHalfOpenProbe,
		c.transition(leaf.CircuitStateHalfOpen, leaf.CircuitStateHalfOpen, false, "", now)
}

// Record applies a call outcome at now and returns the state transition.
func (c *Circuit) Record(
	result CircuitResult, cause leaf.ProviderReason, now time.Time, cooldown time.Duration,
) CircuitTransition {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recordLocked(result, cause, now, cooldown)
}

// RecordToken applies a call outcome only when token still belongs to the current
// circuit epoch and probe owner. The boolean reports whether the outcome applied.
func (c *Circuit) RecordToken(
	token CircuitToken, result CircuitResult, cause leaf.ProviderReason,
	now time.Time, cooldown time.Duration,
) (CircuitTransition, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ticketValid(token) {
		return c.transition(c.state, c.state, false, "", now), false
	}
	return c.recordLocked(result, cause, now, cooldown), true
}

func (c *Circuit) ticketValid(token CircuitToken) bool {
	if token.generation != c.generation {
		return false
	}
	if token.probe != 0 {
		return c.state == leaf.CircuitStateHalfOpen && c.probeInFlight &&
			token.probe == c.probeSeq
	}
	return c.state == leaf.CircuitStateClosed
}

func (c *Circuit) recordLocked(
	result CircuitResult, cause leaf.ProviderReason, now time.Time, cooldown time.Duration,
) CircuitTransition {
	from := c.state
	switch result {
	case CircuitResultSuccess:
		c.recordSuccess()
	case CircuitResultCountedFailure:
		c.recordCountedFailure(now)
	case CircuitResultOpenAtOnce:
		c.recordOpenAtOnce(now)
	case CircuitResultCooldown:
		c.recordCooldown(now, cooldown)
	case CircuitResultNotCounted, CircuitResultProbeReleased:
		c.probeInFlight = false
	default:
		c.probeInFlight = false
	}
	return c.transition(from, c.state, from != c.state, cause, now)
}

func (c *Circuit) recordSuccess() {
	if c.state == leaf.CircuitStateHalfOpen {
		c.probeInFlight = false
		c.successCount++
		if c.successCount >= c.limits.HalfOpenSuccessThreshold {
			c.state = leaf.CircuitStateClosed
			c.generation++
			c.failureCount = 0
			c.successCount = 0
			c.openUntil = time.Time{}
			c.cooldownUntil = time.Time{}
		}
		return
	}
	c.failureCount = 0
	c.successCount = 0
	c.cooldownUntil = time.Time{}
}

func (c *Circuit) recordCountedFailure(now time.Time) {
	c.probeInFlight = false
	c.failureCount++
	if c.state == leaf.CircuitStateHalfOpen {
		c.state = leaf.CircuitStateOpen
		c.openAtOnce = false
		c.generation++
		c.successCount = 0
		c.openUntil = now.Add(c.limits.ResetTimeout)
		return
	}
	if c.state == leaf.CircuitStateClosed && c.failureCount >= c.limits.FailureThreshold {
		c.state = leaf.CircuitStateOpen
		c.openAtOnce = false
		c.generation++
		c.openUntil = now.Add(c.limits.ResetTimeout)
	}
}

func (c *Circuit) recordOpenAtOnce(now time.Time) {
	c.probeInFlight = false
	c.failureCount++
	c.successCount = 0
	c.state = leaf.CircuitStateOpen
	c.openAtOnce = true
	c.generation++
	c.openUntil = now.Add(c.limits.OpenAtOnceCooldown)
}

func (c *Circuit) recordCooldown(now time.Time, cooldown time.Duration) {
	c.probeInFlight = false
	if cooldown <= 0 {
		cooldown = c.limits.Plain429Cooldown
		if cooldown <= 0 {
			cooldown = CircuitDefaultPlain429Cooldown
		}
	}
	c.cooldownUntil = now.Add(cooldown)
	c.generation++
}

func (c *Circuit) transition(
	from, state leaf.CircuitState, changed bool, cause leaf.ProviderReason, now time.Time,
) CircuitTransition {
	transition := CircuitTransition{
		FromState: from, State: state, Changed: changed, Cause: cause, FailureCount: c.failureCount,
		OpenAtOnce: c.openAtOnce && state != leaf.CircuitStateClosed,
	}
	if state == leaf.CircuitStateOpen {
		transition.OpenUntil = c.openUntil
	}
	if (state == leaf.CircuitStateClosed || state == leaf.CircuitStateHalfOpen) &&
		!c.cooldownUntil.IsZero() && now.Before(c.cooldownUntil) {
		transition.OpenUntil = c.cooldownUntil
	}
	return transition
}
