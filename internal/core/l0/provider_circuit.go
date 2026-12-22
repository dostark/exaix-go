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

// CircuitTransition describes the circuit state after an Allow or Record call.
type CircuitTransition struct {
	FromState    leaf.CircuitState
	State        leaf.CircuitState
	Changed      bool
	Cause        leaf.ProviderReason
	FailureCount int
	OpenUntil    time.Time
}

// Circuit is an in-memory per-route circuit breaker over an injected clock.
type Circuit struct {
	mu            sync.Mutex
	limits        CircuitLimits
	state         leaf.CircuitState
	failureCount  int
	successCount  int
	probeInFlight bool
	openUntil     time.Time
	cooldownUntil time.Time
}

// NewCircuit starts a closed circuit with the supplied limits.
func NewCircuit(limits CircuitLimits, _ time.Time) *Circuit {
	return &Circuit{limits: limits, state: leaf.CircuitStateClosed}
}

// Allow decides whether a call may proceed at now and claims the single half-open probe.
func (c *Circuit) Allow(now time.Time) (CircuitDecision, CircuitTransition) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.state {
	case leaf.CircuitStateClosed:
		return c.allowClosed(now)
	case leaf.CircuitStateOpen:
		return c.allowOpen(now)
	case leaf.CircuitStateHalfOpen:
		return c.allowHalfOpen(now)
	default:
		return CircuitDecisionDeniedOpen, c.transition(c.state, c.state, false, "", now)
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
	c.successCount = 0
	c.probeInFlight = true
	c.openUntil = time.Time{}
	transition := c.transition(leaf.CircuitStateOpen, leaf.CircuitStateHalfOpen, true, "", now)
	return CircuitDecisionAllowedHalfOpenProbe, transition
}

func (c *Circuit) allowHalfOpen(now time.Time) (CircuitDecision, CircuitTransition) {
	if c.probeInFlight {
		return CircuitDecisionDeniedProbeInFlight,
			c.transition(leaf.CircuitStateHalfOpen, leaf.CircuitStateHalfOpen, false, "", now)
	}
	c.probeInFlight = true
	return CircuitDecisionAllowedHalfOpenProbe,
		c.transition(leaf.CircuitStateHalfOpen, leaf.CircuitStateHalfOpen, false, "", now)
}

// Record applies a call outcome at now and returns the state transition.
func (c *Circuit) Record(
	result CircuitResult, cause leaf.ProviderReason, now time.Time, cooldown time.Duration,
) CircuitTransition {
	c.mu.Lock()
	defer c.mu.Unlock()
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
			c.failureCount = 0
			c.successCount = 0
			c.openUntil = time.Time{}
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
		c.successCount = 0
		c.openUntil = now.Add(c.limits.ResetTimeout)
		return
	}
	if c.state == leaf.CircuitStateClosed && c.failureCount >= c.limits.FailureThreshold {
		c.state = leaf.CircuitStateOpen
		c.openUntil = now.Add(c.limits.ResetTimeout)
	}
}

func (c *Circuit) recordOpenAtOnce(now time.Time) {
	c.probeInFlight = false
	c.failureCount++
	c.successCount = 0
	c.state = leaf.CircuitStateOpen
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
}

func (c *Circuit) transition(
	from, state leaf.CircuitState, changed bool, cause leaf.ProviderReason, now time.Time,
) CircuitTransition {
	transition := CircuitTransition{
		FromState: from, State: state, Changed: changed, Cause: cause, FailureCount: c.failureCount,
	}
	if state == leaf.CircuitStateOpen {
		transition.OpenUntil = c.openUntil
	}
	if state == leaf.CircuitStateClosed && !c.cooldownUntil.IsZero() && now.Before(c.cooldownUntil) {
		transition.OpenUntil = c.cooldownUntil
	}
	return transition
}
