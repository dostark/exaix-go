package l0

import (
	"encoding/json"
	"fmt"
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

//nolint:gocyclo // The half-open cooldown matrix checks denial, expiry and probe ownership together.
func TestCircuitHalfOpenCooldownMatrix(t *testing.T) {
	c := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
	recordCircuitFailures(c, 0)
	decision, transition := c.Allow(circuitAt(60_000))
	if decision != CircuitDecisionAllowedHalfOpenProbe || !transition.Changed ||
		transition.FromState != leaf.CircuitStateOpen ||
		transition.State != leaf.CircuitStateHalfOpen {
		t.Fatalf("half-open claim = %s %+v", decision, transition)
	}
	recorded := c.Record(CircuitResultCooldown, leaf.ProviderErrorReason, circuitAt(60_000), 0)
	cooldownEnd := circuitAt(60_000 + CircuitDefaultPlain429Cooldown.Milliseconds())
	if recorded.State != leaf.CircuitStateHalfOpen ||
		recorded.FromState != leaf.CircuitStateHalfOpen || recorded.Changed ||
		!recorded.OpenUntil.Equal(cooldownEnd) ||
		recorded.FailureCount != CircuitDefaultFailureThreshold {
		t.Fatalf("half-open cooldown record = %+v, want half-open open_until=%v", recorded, cooldownEnd)
	}
	deniedDecision, deniedTransition := c.Allow(circuitAt(
		60_000 + CircuitDefaultPlain429Cooldown.Milliseconds() - 1,
	))
	if deniedDecision != CircuitDecisionDeniedCooldown || deniedTransition.Changed ||
		deniedTransition.State != leaf.CircuitStateHalfOpen ||
		!deniedTransition.OpenUntil.Equal(cooldownEnd) {
		t.Fatalf("Allow during half-open cooldown = %s %+v", deniedDecision, deniedTransition)
	}
	grantDecision, grantTransition := c.Allow(cooldownEnd)
	if grantDecision != CircuitDecisionAllowedHalfOpenProbe || grantTransition.Changed ||
		grantTransition.State != leaf.CircuitStateHalfOpen ||
		grantTransition.FromState != leaf.CircuitStateHalfOpen {
		t.Fatalf("Allow after half-open cooldown = %s %+v", grantDecision, grantTransition)
	}
	if second, _ := c.Allow(cooldownEnd); second != CircuitDecisionDeniedProbeInFlight {
		t.Fatalf("second probe after cooldown = %s, want denied_probe_in_flight", second)
	}
}

//nolint:gocognit,gocyclo // The token test checks stale closed and probe outcomes across half-open and cooldown.
func TestCircuitTokenDiscardsStaleOutcome(t *testing.T) {
	c := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
	decision, _, staleClosed := c.AllowTicket(circuitAt(0))
	if decision != CircuitDecisionAllowedClosed {
		t.Fatalf("initial AllowTicket = %s", decision)
	}
	recordCircuitFailures(c, 0)
	decision, transition, probe := c.AllowTicket(circuitAt(60_000))
	if decision != CircuitDecisionAllowedHalfOpenProbe || !transition.Changed {
		t.Fatalf("half-open claim = %s %+v", decision, transition)
	}
	stale, applied := c.RecordToken(staleClosed, CircuitResultSuccess, "", circuitAt(60_000), 0)
	if applied || stale.State != leaf.CircuitStateHalfOpen ||
		stale.FailureCount != CircuitDefaultFailureThreshold {
		t.Fatalf("stale pre-open success = %+v applied=%v, want ignored", stale, applied)
	}
	if decision, _ = c.Allow(circuitAt(60_000)); decision != CircuitDecisionDeniedProbeInFlight {
		t.Fatalf("stale success released the half-open probe: %s", decision)
	}
	firstProbe, applied := c.RecordToken(probe, CircuitResultSuccess, "", circuitAt(60_000), 0)
	if !applied || firstProbe.State != leaf.CircuitStateHalfOpen {
		t.Fatalf("probe success = %+v applied=%v", firstProbe, applied)
	}
	if _, applied = c.RecordToken(probe, CircuitResultSuccess, "", circuitAt(60_001), 0); applied {
		t.Fatal("reused probe token applied a second success")
	}
	decision, transition = c.Allow(circuitAt(60_001))
	if decision != CircuitDecisionAllowedHalfOpenProbe || transition.Changed {
		t.Fatalf("next probe grant = %s %+v", decision, transition)
	}

	cooldown := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
	_, _, staleSuccess := cooldown.AllowTicket(circuitAt(0))
	_, _, coolingAttempt := cooldown.AllowTicket(circuitAt(0))
	recorded, applied := cooldown.RecordToken(
		coolingAttempt, CircuitResultCooldown, leaf.ProviderErrorReason,
		circuitAt(1000), 2*time.Second,
	)
	if !applied || !recorded.OpenUntil.Equal(circuitAt(3000)) {
		t.Fatalf("cooldown record = %+v applied=%v, want open until 3000", recorded, applied)
	}
	stale, applied = cooldown.RecordToken(staleSuccess, CircuitResultSuccess, "", circuitAt(2000), 0)
	if applied || stale.State != leaf.CircuitStateClosed {
		t.Fatalf("stale success during cooldown = %+v applied=%v", stale, applied)
	}
	decision, transition = cooldown.Allow(circuitAt(2000))
	if decision != CircuitDecisionDeniedCooldown || !transition.OpenUntil.Equal(circuitAt(3000)) {
		t.Fatalf("Allow during cooldown = %s %+v, want denied_cooldown until 3000", decision, transition)
	}
}

// The kind of an open circuit is the kind of the failure that opened or reopened it last.
func TestCircuitReportsOpenAtOnceKind(t *testing.T) {
	const counted, atOnce = CircuitResultCountedFailure, CircuitResultOpenAtOnce
	for _, opening := range []CircuitResult{counted, atOnce} {
		for _, reopening := range []CircuitResult{counted, atOnce} {
			t.Run(string(opening)+" then "+string(reopening), func(t *testing.T) {
				assertCircuitKinds(t, opening, reopening)
			})
		}
	}
}

func assertCircuitKinds(t *testing.T, opening, reopening CircuitResult) {
	t.Helper()
	waits := map[CircuitResult]time.Duration{
		CircuitResultCountedFailure: CircuitDefaultResetTimeout, CircuitResultOpenAtOnce: CircuitOpenAtOnceCooldown,
	}
	openedAtOnce, reopenedAtOnce := opening == CircuitResultOpenAtOnce, reopening == CircuitResultOpenAtOnce
	now := circuitAt(0)
	c := NewCircuit(DefaultCircuitLimits(), now)
	var got CircuitTransition
	for got.State != leaf.CircuitStateOpen {
		if got.OpenAtOnce {
			t.Fatalf("closed circuit = %+v, want no open-at-once kind", got)
		}
		got = c.Record(opening, leaf.ProviderErrorReason, now, 0)
	}
	if got.OpenAtOnce != openedAtOnce {
		t.Fatalf("opened circuit = %+v, want open at once %t", got, openedAtOnce)
	}
	assertCircuitKind(t, c, now, CircuitDecisionDeniedOpen, openedAtOnce)

	now = now.Add(waits[opening])
	assertCircuitKind(t, c, now, CircuitDecisionAllowedHalfOpenProbe, openedAtOnce)
	assertCircuitKind(t, c, now, CircuitDecisionDeniedProbeInFlight, openedAtOnce)
	got = c.Record(reopening, leaf.ProviderErrorReason, now, 0)
	if got.State != leaf.CircuitStateOpen || got.OpenAtOnce != reopenedAtOnce {
		t.Fatalf("reopened circuit = %+v, want open at once %t", got, reopenedAtOnce)
	}
	assertCircuitKind(t, c, now, CircuitDecisionDeniedOpen, reopenedAtOnce)

	now = now.Add(waits[reopening])
	for range CircuitDefaultHalfOpenSuccessThreshold {
		assertCircuitKind(t, c, now, CircuitDecisionAllowedHalfOpenProbe, reopenedAtOnce)
		got = c.Record(CircuitResultSuccess, "", now, 0)
	}
	if got.State != leaf.CircuitStateClosed || got.OpenAtOnce {
		t.Fatalf("closed circuit = %+v, want no open-at-once kind", got)
	}
}

func assertCircuitKind(t *testing.T, c *Circuit, now time.Time, want CircuitDecision, openAtOnce bool) {
	t.Helper()
	decision, transition := c.Allow(now)
	if decision != want || transition.OpenAtOnce != openAtOnce {
		t.Fatalf("Allow = %s %+v, want %s with open at once %t", decision, transition, want, openAtOnce)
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

// circuitRefusalStates builds each circuit state and names the times that decide its next call.
func circuitRefusalStates() map[string]struct {
	build func(c *Circuit)
	atMS  []int64
} {
	open := func(c *Circuit) { recordCircuitFailures(c, 0) }
	probing := func(c *Circuit) {
		open(c)
		c.Allow(circuitAt(60_000))
	}
	return map[string]struct {
		build func(c *Circuit)
		atMS  []int64
	}{
		"closed": {func(*Circuit) {}, []int64{0}},
		"closed, one left": {func(c *Circuit) {
			recordCircuitRamp(c, CircuitDefaultFailureThreshold-1, 0)
		}, []int64{10}},
		"cooled": {func(c *Circuit) {
			c.Record(CircuitResultCooldown, leaf.ProviderErrorReason, circuitAt(0), time.Second)
		}, []int64{0, 999, 1000, 1001}},
		"open": {open, []int64{0, 59_999, 60_000, 60_001}},
		"open at once": {func(c *Circuit) {
			c.Record(CircuitResultOpenAtOnce, leaf.ProviderAuthFailed, circuitAt(0), 0)
		}, []int64{0, 899_999, 900_000}},
		"half-open with a probe": {probing, []int64{60_000, 600_000}},
		"half-open without a probe": {func(c *Circuit) {
			probing(c)
			c.Record(CircuitResultProbeReleased, "", circuitAt(60_000), 0)
		}, []int64{60_000}},
		"half-open and cooled": {func(c *Circuit) {
			probing(c)
			c.Record(CircuitResultCooldown, leaf.ProviderErrorReason, circuitAt(60_000), time.Second)
		}, []int64{60_000, 60_999, 61_000}},
	}
}

func TestCircuitRefusesChangesNoState(t *testing.T) {
	t.Parallel()
	for name, state := range circuitRefusalStates() {
		for _, ms := range state.atMS {
			t.Run(fmt.Sprintf("%s at %d ms", name, ms), func(t *testing.T) {
				t.Parallel()
				asked := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
				control := NewCircuit(DefaultCircuitLimits(), circuitAt(0))
				state.build(asked)
				state.build(control)
				refused := asked.Refuses(circuitAt(ms))
				if again := asked.Refuses(circuitAt(ms)); again != refused {
					t.Fatalf("second Refuses = %t, want %t", again, refused)
				}
				assertSameCircuit(t, asked, control, circuitAt(ms), refused)
			})
		}
	}
}

// assertSameCircuit requires that both circuits give the same next decision and the same outcome.
func assertSameCircuit(t *testing.T, asked, control *Circuit, now time.Time, refused bool) {
	t.Helper()
	decision, transition, token := control.AllowTicket(now)
	if (decision == CircuitDecisionAllowedClosed || decision == CircuitDecisionAllowedHalfOpenProbe) == refused {
		t.Fatalf("Refuses = %t, but AllowTicket = %s", refused, decision)
	}
	askedDecision, askedTransition, askedToken := asked.AllowTicket(now)
	if askedDecision != decision || askedTransition != transition || askedToken != token {
		t.Fatalf("after Refuses: %s %+v %+v, want %s %+v %+v",
			askedDecision, askedTransition, askedToken, decision, transition, token)
	}
	want, wantApplied := control.RecordToken(token, CircuitResultCountedFailure, leaf.ProviderErrorReason, now, 0)
	got, applied := asked.RecordToken(askedToken, CircuitResultCountedFailure, leaf.ProviderErrorReason, now, 0)
	if got != want || applied != wantApplied {
		t.Fatalf("outcome after Refuses = %+v %t, want %+v %t", got, applied, want, wantApplied)
	}
}

// Allow decides one call at now and drops the attempt token.
func (c *Circuit) Allow(now time.Time) (CircuitDecision, CircuitTransition) {
	decision, transition, _ := c.AllowTicket(now)
	return decision, transition
}
