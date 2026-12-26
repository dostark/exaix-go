package daemon_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	shareSecondModel  = budgetSecondModel
	longSendLimitsRaw = "[ai_timeout]\ndefault_ms = 60000\n\n[ai_retry]\ntimeout_per_request_ms = 60000\n"
	shareBackoff      = time.Second
	sharePrimaryLimit = 30 * time.Second
	// This limit is longer than the share of a plan attempt, so a share always changes the setup limit.
	usableHopPrimaryLimit = 45 * time.Second
	shareHopLimit         = time.Duration(l0.OpenRouterDefaultTimeoutMs) * time.Millisecond
)

// bubbleNow reads the fake clock of the current synctest bubble from a context deadline. The package
// reads no wall clock, so call it only inside a bubble.
func bubbleNow() time.Time {
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	deadline, _ := ctx.Deadline()
	return deadline.Add(-time.Hour)
}

// bubbleWait waits on the fake clock and ends early with ctx.
func bubbleWait(ctx context.Context, delay time.Duration) error {
	timer, cancel := context.WithTimeout(ctx, delay)
	defer cancel()
	<-timer.Done()
	return ctx.Err()
}

// defaultLimitsConfigRaw is the DeepSeek to OpenRouter chain with each retry and timeout default.
func defaultLimitsConfigRaw() string {
	return strings.Replace(deepSeekOpenRouterConfigRaw(3, ""), "retry_after_max_ms = 3000\n", "", 1)
}

// threeRouteConfigRaw adds a second OpenRouter hop.
func threeRouteConfigRaw() string {
	return strings.Replace(defaultLimitsConfigRaw(),
		`balanced = ["deepseek", "openrouter"]`, `balanced = ["deepseek", "openrouter", "second"]`, 1) +
		"\n[models.second]\nprovider = \"openrouter\"\nmodel = \"" + shareSecondModel + "\"\nmax_tokens = 1000\n"
}

// withTimeout sets the send limit of one named model.
func withTimeout(raw, name string, limit time.Duration) string {
	header := "[models." + name + "]\n"
	return strings.Replace(raw, header, fmt.Sprintf("%stimeout_ms = %d\n", header, limit.Milliseconds()), 1)
}

// timedSend is one send: its route, its start after the start of the test and its two limits.
type timedSend struct {
	model string
	at    time.Duration
	setup time.Duration
	limit time.Duration
}

// timeline is a broker whose clock, waits and deadlines all use the fake clock of one synctest bubble.
type timeline struct {
	*fallbackHarness
	start time.Time
	calls int
	sends []timedSend
	// replies holds the behavior of each model. A model without an entry succeeds.
	replies map[string]sendBehavior
}

// sendBehavior acts as the transport does for one state of a provider.
type sendBehavior func(ctx context.Context, setup time.Duration) (daemon.ProviderHTTPResult, error)

func rateLimited(retryAfter time.Duration) sendBehavior {
	return func(context.Context, time.Duration) (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{
			StatusCode: providerTestStatusTooManyRequests, RetryAfter: retryAfter,
			Stage: daemon.ProviderSendStagePostWrite,
		}, nil
	}
}

func refusedConnection(context.Context, time.Duration) (daemon.ProviderHTTPResult, error) {
	return dialFailure()
}

// setupStall is a provider that never completes the connection setup.
func setupStall(ctx context.Context, setup time.Duration) (daemon.ProviderHTTPResult, error) {
	setupCtx, cancel := context.WithTimeout(ctx, setup)
	defer cancel()
	<-setupCtx.Done()
	return dialFailure()
}

func inTimeline(t *testing.T, raw string, replies map[string]sendBehavior, body func(t *testing.T, line *timeline)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		line := &timeline{start: bubbleNow(), replies: replies}
		sender := &fakeProviderSender{}
		sender.onSend = func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			deadline, _ := ctx.Deadline()
			setup := sender.lastSetupLimit()
			model := permit.Route().Model
			line.sends = append(line.sends, timedSend{
				model: model, at: bubbleNow().Sub(line.start), setup: setup, limit: deadline.Sub(bubbleNow()),
			})
			if reply, ok := line.replies[model]; ok {
				return reply(ctx, setup)
			}
			return successHTTPForPermit(permit, "plan"), nil
		}
		line.fallbackHarness = newBubbleHarness(t, decodeFallbackConfig(t, raw), sender, bubbleWait)
		body(t, line)
	})
}

// call runs one attempt with its own deadline and returns the sends of this attempt.
func (l *timeline) call(
	t *testing.T, limit time.Duration, restriction leaf.RouteRestriction,
) ([]timedSend, error) {
	t.Helper()
	l.start, l.sends = bubbleNow(), nil
	l.calls++
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	call := fallbackCall(l.calls)
	call.Restriction = restriction
	_, err := l.broker.Complete(ctx, call)
	return l.sends, err
}

func (l *timeline) mustPlan(t *testing.T, limit time.Duration, want []timedSend) {
	t.Helper()
	sends, err := l.call(t, limit, leaf.RouteRestrictionNone)
	if err != nil {
		t.Fatalf("Complete: %v after sends %+v", err, sends)
	}
	assertTimedSends(t, sends, want)
}

func assertTimedSends(t *testing.T, got, want []timedSend) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("sends = %+v\nwant    %+v", got, want)
	}
}

type outageCase struct {
	name    string
	attempt time.Duration
	outage  sendBehavior
	config  func(raw string) string
	first   []timedSend
	second  []timedSend
	// cooldown is the recorded cooldown. Zero requires a counted failure and no cooldown.
	cooldown time.Duration
	charged  bool
}

func primarySend(at, setup, limit time.Duration) timedSend {
	return timedSend{model: budgetDeepSeekModel, at: at, setup: setup, limit: limit}
}

// lastHopSend is a send to the last route, whose setup can use the complete send limit.
func lastHopSend(at, limit time.Duration) timedSend {
	return timedSend{model: budgetOpenRouterModel, at: at, setup: shareHopLimit, limit: limit}
}

func outageCases() []outageCase {
	const (
		plan = attempt.DefaultAttemptTimeout
		gate = attempt.MaxAttemptTimeout
		full = sharePrimaryLimit
		half = plan / 2
	)
	longWait := func(raw string) string {
		return strings.Replace(raw, "[ai_retry]\n", "[ai_retry]\nretry_after_max_ms = 3600000\n", 1)
	}
	atOnce := []timedSend{lastHopSend(0, shareHopLimit)}
	afterBackoff := []timedSend{
		primarySend(0, full, full), primarySend(shareBackoff, half-shareBackoff, full),
		lastHopSend(shareBackoff, plan-shareBackoff),
	}
	stalled := []timedSend{primarySend(0, half, full), lastHopSend(half, plan-half)}
	stalledGate := []timedSend{
		primarySend(0, full, full), primarySend(full+shareBackoff, full, full),
		lastHopSend(2*full+shareBackoff, shareHopLimit),
	}
	// The gate share is 540 s, so its latest retry start is 270 s.
	const latest = (gate - shareHopLimit) / 2
	return []outageCase{
		{
			name: "plan, 429 with a wait of 60 s", attempt: plan, outage: rateLimited(time.Minute),
			first:  []timedSend{primarySend(0, full, full), lastHopSend(0, shareHopLimit)},
			second: atOnce, cooldown: time.Minute, charged: true,
		},
		{
			name: "plan, 429 at the latest retry start", attempt: plan, outage: rateLimited(15 * time.Second),
			first: []timedSend{
				primarySend(0, full, full), primarySend(15*time.Second, 15*time.Second, full),
				lastHopSend(15*time.Second, 45*time.Second),
			},
			second: atOnce, cooldown: 15 * time.Second, charged: true,
		},
		{
			name: "plan, 429 after the latest retry start", attempt: plan, outage: rateLimited(16 * time.Second),
			first:  []timedSend{primarySend(0, full, full), lastHopSend(0, shareHopLimit)},
			second: atOnce, cooldown: 16 * time.Second, charged: true,
		},
		{
			name: "plan, 429 without a wait", attempt: plan, outage: rateLimited(0),
			first: afterBackoff, second: atOnce, cooldown: l0.CircuitDefaultPlain429Cooldown, charged: true,
		},
		{
			name: "plan, setup stall", attempt: plan, outage: setupStall, first: stalled, second: stalled,
		},
		{
			name: "plan, refused connection", attempt: plan, outage: refusedConnection,
			first: afterBackoff, second: afterBackoff,
		},
		{
			name: "plan, send limit as long as the attempt", attempt: plan, outage: setupStall,
			config: func(raw string) string {
				return withTimeout(strings.Replace(raw, "[ai_retry]\n",
					longSendLimitsRaw, 1), "deepseek", plan)
			},
			first:  []timedSend{primarySend(0, half, plan), lastHopSend(half, plan-half)},
			second: []timedSend{primarySend(0, half, plan), lastHopSend(half, plan-half)},
		},
		{
			name: "gate, 429 with a wait of 60 s", attempt: gate, outage: rateLimited(time.Minute),
			first: []timedSend{
				primarySend(0, full, full), primarySend(time.Minute, full, full),
				lastHopSend(time.Minute, shareHopLimit),
			},
			second: atOnce, cooldown: time.Minute, charged: true,
		},
		{
			name: "gate, 429 at the latest retry start", attempt: gate, outage: rateLimited(latest), config: longWait,
			first: []timedSend{
				primarySend(0, full, full), primarySend(latest, full, full), lastHopSend(latest, shareHopLimit),
			},
			second: atOnce, cooldown: latest, charged: true,
		},
		// The limit of the primary in place of the limit of the hop would allow this retry.
		{
			name: "gate, 429 after the latest retry start", attempt: gate,
			outage: rateLimited(latest + time.Second), config: longWait,
			first:  []timedSend{primarySend(0, full, full), lastHopSend(0, shareHopLimit)},
			second: atOnce, cooldown: latest + time.Second, charged: true,
		},
		{
			name: "gate, setup stall", attempt: gate, outage: setupStall, first: stalledGate, second: stalledGate,
		},
	}
}

func TestPrimaryLeavesTimeForHop(t *testing.T) {
	t.Parallel()
	for _, tc := range outageCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := defaultLimitsConfigRaw()
			if tc.config != nil {
				raw = tc.config(raw)
			}
			inTimeline(t, raw, map[string]sendBehavior{budgetDeepSeekModel: tc.outage},
				func(t *testing.T, line *timeline) {
					t.Helper()
					line.mustPlan(t, tc.attempt, tc.first)
					assertPrimaryOutage(t, line, tc)
					line.mustPlan(t, tc.attempt, tc.second)
				})
		})
	}
}

// assertPrimaryOutage checks the settlement of the primary and its recorded cooldown or count.
func assertPrimaryOutage(t *testing.T, line *timeline, tc outageCase) {
	t.Helper()
	settled := line.journal.ledgerRows(t, daemon.EventProviderCallSettled)
	want := l0.SettlementReleased
	if tc.charged {
		want = l0.SettlementCharged
	}
	if len(settled) != 2 || settled[0].Outcome != want || settled[0].CostNUSD == nil ||
		(*settled[0].CostNUSD > 0) != tc.charged {
		t.Fatalf("settlements = %+v, want the primary %s", settled, want)
	}
	rows := line.circuitRows(t)
	if tc.cooldown == 0 {
		if len(rows) != 0 {
			t.Fatalf("circuit rows = %+v, want none", rows)
		}
		return
	}
	if len(rows) != 1 || rows[0].Model != budgetDeepSeekModel ||
		rows[0].RetryAfterMs != tc.cooldown.Milliseconds() {
		t.Fatalf("circuit rows = %+v, want one cooldown of %s", rows, tc.cooldown)
	}
}

func (l *timeline) circuitRows(t *testing.T) []circuitRow {
	t.Helper()
	return l.journal.circuitRows(t)
}

type usableHopCase struct {
	name        string
	raw         string
	restriction leaf.RouteRestriction
	prepare     func(line *timeline)
	// sends is the number of primary sends that wait for the full Retry-After.
	sends  int
	usable bool
	skip   leaf.ProviderReason
}

func recordHop(line *timeline, result l0.CircuitResult, count int, cooldown time.Duration) {
	circuits := daemon.BrokerCircuits(line.broker)
	for range count {
		circuits.Record("openrouter", fallbackHopProviderID, fallbackHopModel,
			result, leaf.ProviderErrorReason, bubbleNow(), cooldown)
	}
}

// openHop opens the circuit of the hop and moves the clock to the end of its wait.
func openHop(line *timeline) {
	recordHop(line, l0.CircuitResultCountedFailure, l0.CircuitDefaultFailureThreshold, 0)
	_ = bubbleWait(context.Background(), l0.CircuitDefaultResetTimeout)
}

func usableHopCases() []usableHopCase {
	raw := withTimeout(strings.Replace(defaultLimitsConfigRaw(), "[ai_retry]\n", longSendLimitsRaw, 1),
		"deepseek", usableHopPrimaryLimit)
	const chain = `balanced = ["deepseek", "openrouter"]`
	replace := func(old, updated string) string { return strings.Replace(raw, old, updated, 1) }
	ceiling := func() string {
		index := strings.LastIndex(raw, `max_classification = "restricted"`)
		return raw[:index] + strings.Replace(raw[index:], "restricted", "public", 1)
	}
	const all, reserved = 3, 2
	return []usableHopCase{
		{name: "usable hop", raw: raw, sends: 1, usable: true},
		{name: "usable hop that needs a half-open probe", raw: raw, prepare: openHop, sends: 1, usable: true},
		{name: "no active chain", raw: replace(timeoutActiveChain, timeoutNamedModelOnly), sends: all},
		{name: "no route after the primary", raw: replace(chain, `balanced = ["deepseek"]`), sends: all},
		{name: "portal content", raw: raw, restriction: leaf.RouteRestrictionPortalContent, sends: all},
		{name: "planning tool round", raw: raw, restriction: leaf.RouteRestrictionPlanningToolRound, sends: all},
		{name: "global limit of one", raw: replace("max_attempts = 3", "max_attempts = 1"), sends: 1},
		{
			name: "unsupported target", raw: replace(chain, `balanced = ["deepseek", "mock"]`),
			sends: reserved, skip: leaf.ProviderFallbackUnsupported,
		},
		{name: "lower ceiling", raw: ceiling(), sends: reserved, skip: leaf.ProviderFallbackPolicyDowngrade},
		{
			name: "unregistered destination", raw: replace(`, "openrouter.ai"]`, `]`),
			sends: reserved, skip: leaf.ProviderFallbackDestinationUnregistered,
		},
		{
			name: "missing privacy pin", raw: replace(fallbackPinRawBlock, ""),
			sends: reserved, skip: leaf.ProviderFallbackPrivacyUnenforceable,
		},
		{
			name: "missing credential", raw: raw,
			prepare: func(line *timeline) { line.sender.missingKeys = []string{"OPENROUTER_API_KEY"} },
			sends:   reserved, skip: leaf.ProviderFallbackCredentialMissing,
		},
		{
			name: "open circuit", raw: raw,
			prepare: func(line *timeline) {
				recordHop(line, l0.CircuitResultOpenAtOnce, 1, 0)
			}, sends: reserved, skip: leaf.ProviderFallbackCircuitOpen,
		},
		{
			name: "cooldown", raw: raw,
			prepare: func(line *timeline) { recordHop(line, l0.CircuitResultCooldown, 1, time.Hour) },
			sends:   reserved, skip: leaf.ProviderFallbackCircuitOpen,
		},
		{
			name: "probe in flight", raw: raw,
			prepare: func(line *timeline) {
				openHop(line)
				daemon.BrokerCircuits(line.broker).Allow(
					"openrouter", fallbackHopProviderID, fallbackHopModel, bubbleNow())
			}, sends: reserved, skip: leaf.ProviderFallbackCircuitOpen,
		},
	}
}

// Without a usable hop the primary keeps each retry and its complete setup limit.
func TestTimeShareNeedsUsableHop(t *testing.T) {
	t.Parallel()
	for _, tc := range usableHopCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inTimeline(t, tc.raw, map[string]sendBehavior{}, func(t *testing.T, line *timeline) {
				t.Helper()
				assertUsableHopCase(t, line, tc)
			})
		})
	}
}

func assertUsableHopCase(t *testing.T, line *timeline, tc usableHopCase) {
	t.Helper()
	// This wait is longer than half of the share of a plan attempt and fits two times in the attempt.
	const wait = 20 * time.Second
	if tc.prepare != nil {
		tc.prepare(line)
	}
	var beforeSend []string
	var beforeLogs string
	line.replies[budgetDeepSeekModel] = func(
		ctx context.Context, setup time.Duration,
	) (daemon.ProviderHTTPResult, error) {
		if len(line.sends) == 1 {
			beforeSend, beforeLogs = line.journal.actions(), line.logs.String()
		}
		return rateLimited(wait)(ctx, setup)
	}
	sends, err := line.call(t, attempt.DefaultAttemptTimeout, tc.restriction)
	var want []timedSend
	for index := range tc.sends {
		at := time.Duration(index) * wait
		want = append(want, primarySend(at, usableHopPrimaryLimit,
			min(usableHopPrimaryLimit, attempt.DefaultAttemptTimeout-at)))
	}
	if tc.usable {
		want[0].setup = attempt.DefaultAttemptTimeout / 2
		want = append(want, lastHopSend(0, shareHopLimit))
	}
	assertTimedSends(t, sends, want)
	assertCheckIsSilent(t, beforeSend, beforeLogs)
	assertHopResult(t, line, tc, err)
}

// assertCheckIsSilent requires that only the permit of the primary was written before its first send.
func assertCheckIsSilent(t *testing.T, actions []string, logs string) {
	t.Helper()
	if want := []string{daemon.EventEgressAllowed, l0.CompatibleCallStarted}; !slices.Equal(actions, want) {
		t.Fatalf("rows before the first send = %v, want %v", actions, want)
	}
	for _, hidden := range []string{"provider.fallback", "provider.circuit", "openrouter", "OPENROUTER_API_KEY"} {
		if strings.Contains(logs, hidden) {
			t.Fatalf("logs before the first send name %q: %s", hidden, logs)
		}
	}
}

func assertHopResult(t *testing.T, line *timeline, tc usableHopCase, err error) {
	t.Helper()
	skipped := readFallbackRows(t, line.journal, daemon.EventProviderFallbackSkipped)
	switch {
	case tc.usable:
		if err != nil || len(skipped) != 0 {
			t.Fatalf("Complete = %v with skips %+v, want the reply of the hop", err, skipped)
		}
	case tc.skip != "":
		assertProviderReason(t, err, tc.skip)
		if len(skipped) != 1 || skipped[0].Reason != tc.skip {
			t.Fatalf("skipped rows = %+v, want one %s", skipped, tc.skip)
		}
	default:
		assertProviderReason(t, err, leaf.ProviderErrorReason)
	}
	if !tc.usable && slices.Contains(line.journal.actions(), daemon.EventProviderCircuitHalfOpened) {
		t.Fatal("the check claimed a circuit probe")
	}
}

// A tool round never falls back. Its retries and send limits stay, and its setup has no other limit.
func TestToolRoundHasNoTimeShare(t *testing.T) {
	t.Parallel()
	const wait = 20 * time.Second
	inTimeline(t, defaultLimitsConfigRaw(), nil, func(t *testing.T, line *timeline) {
		t.Helper()
		var starts []time.Duration
		line.sender.onSendRound = func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			starts = append(starts, bubbleNow().Sub(line.start))
			return daemon.ProviderRoundHTTPResult{
				StatusCode: providerTestStatusTooManyRequests, RetryAfter: wait,
				Stage: daemon.ProviderSendStagePostWrite,
			}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), attempt.DefaultAttemptTimeout)
		defer cancel()
		assertProviderReason(t, roundForTimeout(ctx, line.broker), leaf.ProviderErrorReason)
		if want := []time.Duration{0, wait, 2 * wait}; !slices.Equal(starts, want) {
			t.Fatalf("round sends start at %v, want %v", starts, want)
		}
	})
}

func TestHopsShareRemainingTime(t *testing.T) {
	t.Parallel()
	const plan = attempt.DefaultAttemptTimeout
	secondHop := func(at, setup, limit time.Duration) timedSend {
		return timedSend{model: shareSecondModel, at: at, setup: setup, limit: limit}
	}
	t.Run("the first hop leaves time for the second", func(t *testing.T) {
		t.Parallel()
		inTimeline(t, threeRouteConfigRaw(), map[string]sendBehavior{
			budgetDeepSeekModel: setupStall, budgetOpenRouterModel: setupStall,
		}, func(t *testing.T, line *timeline) {
			t.Helper()
			line.mustPlan(t, plan, []timedSend{
				primarySend(0, plan/2, sharePrimaryLimit),
				{model: budgetOpenRouterModel, at: plan / 2, setup: plan / 4, limit: plan / 2},
				secondHop(plan*3/4, shareHopLimit, plan/4),
			})
		})
	})
	t.Run("three stalled routes end with the attempt", func(t *testing.T) {
		t.Parallel()
		inTimeline(t, threeRouteConfigRaw(), map[string]sendBehavior{
			budgetDeepSeekModel: setupStall, budgetOpenRouterModel: setupStall, shareSecondModel: setupStall,
		}, func(t *testing.T, line *timeline) {
			t.Helper()
			sends, err := line.call(t, plan, leaf.RouteRestrictionNone)
			assertProviderReason(t, err, leaf.ProviderErrorReason)
			if len(sends) != 3 || bubbleNow().Sub(line.start) != plan {
				t.Fatalf("sends = %+v after %s, want three in %s", sends, bubbleNow().Sub(line.start), plan)
			}
		})
	})
	t.Run("an unusable first hop gives no reserve", func(t *testing.T) {
		t.Parallel()
		const secondLimit = 10 * time.Second
		raw := strings.Replace(threeRouteConfigRaw(), "[ai_retry]\n",
			longSendLimitsRaw, 1)
		raw = withTimeout(withTimeout(raw, "deepseek", plan), "second", secondLimit)
		inTimeline(t, raw, map[string]sendBehavior{budgetDeepSeekModel: setupStall},
			func(t *testing.T, line *timeline) {
				t.Helper()
				recordHop(line, l0.CircuitResultOpenAtOnce, 1, 0)
				line.mustPlan(t, plan, []timedSend{
					primarySend(0, plan-secondLimit, plan),
					secondHop(plan-secondLimit, secondLimit, secondLimit),
				})
			})
	})
}

func TestSetupTimeoutCountsAndFallsBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply sendBehavior
		body  func(t *testing.T, line *timeline)
	}{
		{"five setup timeouts open only the circuit of their route", setupStall, assertFiveSetupTimeouts},
		{"a setup timeout after a 429 stays charged", nil, assertSetupTimeoutAfterRateLimit},
		{"a sent request never becomes a setup failure", unknownOutcome, assertSentRequestIsTerminal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inTimeline(t, defaultLimitsConfigRaw(), map[string]sendBehavior{budgetDeepSeekModel: tc.reply}, tc.body)
		})
	}
}

func assertFiveSetupTimeouts(t *testing.T, line *timeline) {
	t.Helper()
	const plan = attempt.DefaultAttemptTimeout
	for range l0.CircuitDefaultFailureThreshold {
		if rows := line.circuitRows(t); len(rows) != 0 {
			t.Fatalf("circuit rows before the last failure = %+v", rows)
		}
		line.mustPlan(t, plan, []timedSend{
			primarySend(0, plan/2, sharePrimaryLimit), lastHopSend(plan/2, plan/2),
		})
	}
	rows := line.circuitRows(t)
	if len(rows) != 1 || rows[0].Model != budgetDeepSeekModel || rows[0].ToState != leaf.CircuitStateOpen ||
		rows[0].FailureCount != l0.CircuitDefaultFailureThreshold {
		t.Fatalf("circuit rows = %+v, want one opening of the primary", rows)
	}
	settled := line.journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != 2*l0.CircuitDefaultFailureThreshold {
		t.Fatalf("settlements = %+v, want two for each call", settled)
	}
	for index := 0; index < len(settled); index += 2 {
		row := settled[index]
		if row.Outcome != l0.SettlementReleased || row.CostNUSD == nil || *row.CostNUSD != 0 {
			t.Fatalf("settlement of the primary = %+v, want released with no cost", row)
		}
	}
	line.mustPlan(t, plan, []timedSend{lastHopSend(0, shareHopLimit)})
}

func assertSetupTimeoutAfterRateLimit(t *testing.T, line *timeline) {
	t.Helper()
	const plan = attempt.DefaultAttemptTimeout
	line.replies[budgetDeepSeekModel] = func(
		ctx context.Context, setup time.Duration,
	) (daemon.ProviderHTTPResult, error) {
		if len(line.sends) == 1 {
			return rateLimited(0)(ctx, setup)
		}
		return setupStall(ctx, setup)
	}
	line.mustPlan(t, plan, []timedSend{
		primarySend(0, sharePrimaryLimit, sharePrimaryLimit),
		primarySend(shareBackoff, plan/2-shareBackoff, sharePrimaryLimit),
		lastHopSend(plan/2, plan/2),
	})
	settled := line.journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != 2 || settled[0].Outcome != l0.SettlementCharged ||
		settled[0].CostNUSD == nil || *settled[0].CostNUSD <= 0 {
		t.Fatalf("settlements = %+v, want the primary charged at its reserve", settled)
	}
}

// unknownOutcome is a provider that gets the request and does not answer before the send limit.
func unknownOutcome(ctx context.Context, _ time.Duration) (daemon.ProviderHTTPResult, error) {
	<-ctx.Done()
	return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
		Reason: leaf.ProviderOutcomeUnknown, Stage: daemon.ProviderSendStagePostWrite, WriteMayHaveBegun: true,
	}
}

func assertSentRequestIsTerminal(t *testing.T, line *timeline) {
	t.Helper()
	sends, err := line.call(t, attempt.DefaultAttemptTimeout, leaf.RouteRestrictionNone)
	assertProviderReason(t, err, leaf.ProviderOutcomeUnknown)
	assertTimedSends(t, sends, []timedSend{primarySend(0, sharePrimaryLimit, sharePrimaryLimit)})
	settled := line.journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != 1 || settled[0].Outcome != l0.SettlementCharged {
		t.Fatalf("settlements = %+v, want one charge", settled)
	}
}

// A cancelled call stays cancelled when the transport reports only its own expired limit.
func TestCancelledCallIsNotASetupTimeout(t *testing.T) {
	t.Parallel()
	for name, run := range map[string]func(context.Context, daemon.ProviderBroker) error{
		"completion": completeForTimeout, "round": roundForTimeout,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inTimeline(t, defaultLimitsConfigRaw(), nil, func(t *testing.T, line *timeline) {
				t.Helper()
				assertCancelledAtDeadline(t, line, run)
			})
		})
	}
}

func assertCancelledAtDeadline(
	t *testing.T, line *timeline, run func(context.Context, daemon.ProviderBroker) error,
) {
	t.Helper()
	var cancel context.CancelFunc
	line.replies = map[string]sendBehavior{
		budgetDeepSeekModel: func(ctx context.Context, setup time.Duration) (daemon.ProviderHTTPResult, error) {
			defer cancel()
			return setupStall(ctx, setup)
		},
	}
	line.sender.onSendRound = func(
		ctx context.Context, _ broker.EgressPermit,
	) (daemon.ProviderRoundHTTPResult, error) {
		defer cancel()
		<-ctx.Done()
		return daemon.ProviderRoundHTTPResult{}, preSendDialError()
	}
	// One more counted failure than the threshold would open the circuit.
	const calls = l0.CircuitDefaultFailureThreshold + 1
	for range calls {
		var ctx context.Context
		ctx, cancel = context.WithCancel(t.Context())
		err := run(ctx, line.broker)
		cancel()
		assertProviderReason(t, err, leaf.ProviderCancelled)
	}
	if rows := line.circuitRows(t); len(rows) != 0 {
		t.Fatalf("circuit rows = %+v, want none", rows)
	}
	if rows := readFallbackRows(t, line.journal, daemon.EventProviderFallbackAttempted); len(rows) != 0 {
		t.Fatalf("fallback rows = %+v, want none", rows)
	}
	if sends := line.sender.count(); sends != calls {
		t.Fatalf("sends = %d, want one for each call", sends)
	}
}
