package l0

import (
	"encoding/json"
	"io/fs"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

const circuitFixturePath = "testdata/reference/provider_circuit.json"

type circuitObservationRef struct {
	ID           string `json:"id"`
	State        string `json:"state"`
	FailureCount int    `json:"failure_count"`
	ErrorName    string `json:"error_name"`
}

type circuitFixture struct {
	Limits struct {
		FailureThreshold         int   `json:"failure_threshold"`
		ResetTimeoutMS           int64 `json:"reset_timeout_ms"`
		HalfOpenSuccessThreshold int   `json:"half_open_success_threshold"`
		OpenAtOnceCooldownMS     int64 `json:"open_at_once_cooldown_ms"`
		Plain429CooldownMS       int64 `json:"plain_429_cooldown_ms"`
	} `json:"limits"`
	TSObservations []circuitObservationRef `json:"ts_observations"`
	Matrix         []circuitMatrixCase     `json:"matrix"`
}

type circuitMatrixOp struct {
	Kind       string `json:"kind"`
	Result     string `json:"result"`
	Cause      string `json:"cause"`
	NowMS      int64  `json:"now_ms"`
	CooldownMS int64  `json:"cooldown_ms"`
}

type circuitMatrixWant struct {
	Decision     *string         `json:"decision"`
	State        *string         `json:"state"`
	FromState    *string         `json:"from_state"`
	Changed      *bool           `json:"changed"`
	Cause        *string         `json:"cause"`
	FailureCount *int            `json:"failure_count"`
	OpenUntilMS  json.RawMessage `json:"open_until_ms"`
}

type circuitMatrixCase struct {
	ID     string            `json:"id"`
	Prefix []circuitMatrixOp `json:"prefix"`
	Op     circuitMatrixOp   `json:"op"`
	Want   circuitMatrixWant `json:"want"`
}

func loadCircuitFixture(t *testing.T) circuitFixture {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, circuitFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture circuitFixture
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.TSObservations) == 0 || len(fixture.Matrix) == 0 {
		t.Fatal("circuit fixture lacks observations or matrix")
	}
	return fixture
}

func circuitAt(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func applyMatrixOp(c *Circuit, op circuitMatrixOp) (CircuitDecision, CircuitTransition) {
	if op.Kind == "allow" {
		return c.Allow(circuitAt(op.NowMS))
	}
	transition := c.Record(CircuitResult(op.Result), leaf.ProviderReason(op.Cause),
		circuitAt(op.NowMS), time.Duration(op.CooldownMS)*time.Millisecond)
	return "", transition
}

func recordCircuitRamp(c *Circuit, count int, startMS int64) {
	for i := range count {
		c.Record(CircuitResultCountedFailure, leaf.ProviderErrorReason, circuitAt(startMS+int64(i)), 0)
	}
}

func recordCircuitFailures(c *Circuit, ms int64) {
	for range 5 {
		c.Record(CircuitResultCountedFailure, leaf.ProviderErrorReason, circuitAt(ms), 0)
	}
}

func TestCircuitMatchesKeptTransitions(t *testing.T) {
	fixture := loadCircuitFixture(t)
	for _, obs := range fixture.TSObservations {
		t.Run(obs.ID, func(t *testing.T) {
			c := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
			assertKeptCircuitScenario(t, obs, c)
		})
	}
	assertCircuitHalfOpenLifecycle(t)
}

func assertKeptCircuitScenario(t *testing.T, obs circuitObservationRef, c *Circuit) {
	t.Helper()
	switch obs.ID {
	case "four_failures_then_success_resets":
		recordCircuitRamp(c, 4, 0)
		c.Record(CircuitResultSuccess, "", circuitAt(4000), 0)
	case "fifth_failure_opens":
		recordCircuitRamp(c, 5, 0)
	case "open_refuses_before_timeout":
		recordCircuitFailures(c, 1000)
		decision, _ := c.Allow(circuitAt(60_999))
		if decision != CircuitDecisionDeniedOpen || obs.ErrorName == "" {
			t.Fatalf("expected denied open, got %s", decision)
		}
	case "half_open_after_timeout":
		recordCircuitFailures(c, 1000)
		if decision, _ := c.Allow(circuitAt(61_001)); decision != CircuitDecisionAllowedHalfOpenProbe {
			t.Fatalf("Allow = %s", decision)
		}
		c.Record(CircuitResultSuccess, "", circuitAt(61_001), 0)
	case "two_half_open_successes_close":
		recordCircuitFailures(c, 1000)
		c.Allow(circuitAt(61_001))
		c.Record(CircuitResultSuccess, "", circuitAt(61_001), 0)
		c.Record(CircuitResultSuccess, "", circuitAt(61_002), 0)
	default:
		t.Fatalf("unknown TS observation %s", obs.ID)
	}
	if string(c.state) != obs.State || c.failureCount != obs.FailureCount {
		t.Fatalf("%s: go state=%s count=%d, TS state=%s count=%d",
			obs.ID, c.state, c.failureCount, obs.State, obs.FailureCount)
	}
}

func assertCircuitHalfOpenLifecycle(t *testing.T) {
	t.Helper()
	c := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
	recordCircuitFailures(c, 0)
	decision, transition := c.Allow(circuitAt(59_999))
	if decision != CircuitDecisionDeniedOpen || transition.State != leaf.CircuitStateOpen {
		t.Fatalf("open Allow before reset = %s %+v", decision, transition)
	}
	decision, transition = c.Allow(circuitAt(60_000))
	if decision != CircuitDecisionAllowedHalfOpenProbe || !transition.Changed ||
		transition.FromState != leaf.CircuitStateOpen || transition.State != leaf.CircuitStateHalfOpen {
		t.Fatalf("half-open transition = %s %+v", decision, transition)
	}
	if next := c.Record(CircuitResultSuccess, "", circuitAt(60_001), 0); next.State != leaf.CircuitStateHalfOpen {
		t.Fatalf("first half-open success = %+v", next)
	}
	if _, released := c.Allow(circuitAt(60_002)); released.Changed {
		t.Fatalf("released probe grant changed state: %+v", released)
	}
	closed := c.Record(CircuitResultSuccess, "", circuitAt(60_003), 0)
	if !closed.Changed || closed.State != leaf.CircuitStateClosed || c.failureCount != 0 {
		t.Fatalf("second half-open success = %+v count %d", closed, c.failureCount)
	}
	recordCircuitRamp(c, 5, 70_000)
	if c.state != leaf.CircuitStateOpen {
		t.Fatalf("fresh open after close = %s", c.state)
	}
}

func assertMatrixWant(t *testing.T, tc circuitMatrixCase, transition CircuitTransition) {
	t.Helper()
	want := tc.Want
	if want.State != nil && string(transition.State) != *want.State {
		t.Fatalf("state = %q, want %q", transition.State, *want.State)
	}
	if want.FromState != nil && string(transition.FromState) != *want.FromState {
		t.Fatalf("from = %q, want %q", transition.FromState, *want.FromState)
	}
	if want.Changed != nil && transition.Changed != *want.Changed {
		t.Fatalf("changed = %v, want %v", transition.Changed, *want.Changed)
	}
	if want.Cause != nil && string(transition.Cause) != *want.Cause {
		t.Fatalf("cause = %q, want %q", transition.Cause, *want.Cause)
	}
	if want.FailureCount != nil && transition.FailureCount != *want.FailureCount {
		t.Fatalf("failure count = %d, want %d", transition.FailureCount, *want.FailureCount)
	}
	assertTransitionOpenUntil(t, tc.ID, want.OpenUntilMS, transition.OpenUntil)
}

func assertTransitionOpenUntil(t *testing.T, id string, raw json.RawMessage, got time.Time) {
	t.Helper()
	if len(raw) == 0 {
		return
	}
	if string(raw) == "null" {
		if !got.IsZero() {
			t.Fatalf("%s: open until = %v, want zero", id, got)
		}
		return
	}
	var ms int64
	if err := json.Unmarshal(raw, &ms); err != nil {
		t.Fatal(err)
	}
	if !got.Equal(circuitAt(ms)) {
		t.Fatalf("%s: open until = %v, want %v", id, got, circuitAt(ms))
	}
}

func TestCircuitStateTriggerMatrix(t *testing.T) {
	fixture := loadCircuitFixture(t)
	limits := DefaultCircuitLimits()
	if fixture.Limits.FailureThreshold != limits.FailureThreshold ||
		fixture.Limits.HalfOpenSuccessThreshold != limits.HalfOpenSuccessThreshold ||
		fixture.Limits.ResetTimeoutMS != limits.ResetTimeout.Milliseconds() ||
		fixture.Limits.OpenAtOnceCooldownMS != limits.OpenAtOnceCooldown.Milliseconds() ||
		fixture.Limits.Plain429CooldownMS != limits.Plain429Cooldown.Milliseconds() {
		t.Fatal("fixture limits differ from DefaultCircuitLimits")
	}
	for _, tc := range fixture.Matrix {
		t.Run(tc.ID, func(t *testing.T) {
			c := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
			for _, op := range tc.Prefix {
				applyMatrixOp(c, op)
			}
			decision, transition := applyMatrixOp(c, tc.Op)
			if tc.Want.Decision != nil && string(decision) != *tc.Want.Decision {
				t.Fatalf("decision = %q, want %q", decision, *tc.Want.Decision)
			}
			assertMatrixWant(t, tc, transition)
			if string(c.state) != string(transition.State) || c.failureCount != transition.FailureCount {
				t.Fatalf("circuit state diverged from transition: %+v", transition)
			}
		})
	}
}

func TestCircuitOneInFlightProbe(t *testing.T) {
	c := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
	recordCircuitFailures(c, 0)
	if decision, _ := c.Allow(circuitAt(60_001)); decision != CircuitDecisionAllowedHalfOpenProbe {
		t.Fatalf("initial probe = %s", decision)
	}
	c.Record(CircuitResultSuccess, "", circuitAt(60_001), 0)
	start := make(chan struct{})
	decisions := make(chan CircuitDecision, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	for range 2 {
		go func() {
			defer wg.Done()
			<-start
			decision, _ := c.Allow(circuitAt(60_002))
			decisions <- decision
		}()
	}
	close(start)
	wg.Wait()
	close(decisions)
	counts := map[CircuitDecision]int{}
	for decision := range decisions {
		counts[decision]++
	}
	if counts[CircuitDecisionAllowedHalfOpenProbe] != 1 || counts[CircuitDecisionDeniedProbeInFlight] != 1 {
		t.Fatalf("probe decisions = %v", counts)
	}
	if _, transition := c.Allow(circuitAt(60_003)); transition.Changed {
		t.Fatalf("denied probe claimed a transition: %+v", transition)
	}
}

func TestCircuitDefaultsAreNamedConstants(t *testing.T) {
	limits := DefaultCircuitLimits()
	if CircuitDefaultFailureThreshold != 5 || CircuitDefaultHalfOpenSuccessThreshold != 2 ||
		CircuitDefaultResetTimeout != 60*time.Second || CircuitOpenAtOnceCooldown != 15*time.Minute ||
		CircuitDefaultPlain429Cooldown != 60*time.Second {
		t.Fatal("named circuit defaults differ from the recorded values")
	}
	if limits.FailureThreshold != CircuitDefaultFailureThreshold ||
		limits.HalfOpenSuccessThreshold != CircuitDefaultHalfOpenSuccessThreshold ||
		limits.ResetTimeout != CircuitDefaultResetTimeout ||
		limits.OpenAtOnceCooldown != CircuitOpenAtOnceCooldown ||
		limits.Plain429Cooldown != CircuitDefaultPlain429Cooldown {
		t.Fatalf("DefaultCircuitLimits = %+v", limits)
	}
	c := NewCircuit(limits, circuitAt(0))
	transition := c.Record(CircuitResultCooldown, leaf.ProviderErrorReason, circuitAt(1000), 0)
	if !transition.OpenUntil.Equal(circuitAt(1000 + 60_000)) {
		t.Fatalf("default plain 429 cooldown until = %v", transition.OpenUntil)
	}
}
