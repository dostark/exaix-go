package daemon_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const refusalHopContent = "hop ok"

type refusalReply func() (daemon.ProviderHTTPResult, error)

// refusalHarness is one broker whose primary and hop replies change between calls.
type refusalHarness struct {
	*fallbackHarness
	primary      l0.RouteID
	mu           sync.Mutex
	primaryReply refusalReply
	hopReply     refusalReply
	calls        int
}

func newRefusalHarness(t *testing.T, raw string) *refusalHarness {
	t.Helper()
	h := &refusalHarness{}
	cfg := decodeFallbackConfig(t, raw)
	plan, err := l0.ResolveProviderRoutePlan(cfg, l0.NewSelectionEnv(func(string) (string, bool) { return "", false }))
	if err != nil {
		t.Fatal(err)
	}
	h.primary = l0.RouteID{Provider: leaf.ProviderOpenAIChat, Model: budgetDeepSeekModel}
	if len(plan.Chain) > 0 {
		h.primary = plan.Chain[0]
	}
	h.fallbackHarness = newFallbackHarness(t, cfg, &fakeProviderSender{onSend: h.send})
	return h
}

func (h *refusalHarness) send(
	_ context.Context, permit broker.EgressPermit,
) (daemon.ProviderHTTPResult, error) {
	h.mu.Lock()
	reply := h.hopReply
	if permit.Route().Model == h.primary.Model {
		reply = h.primaryReply
	}
	h.mu.Unlock()
	if reply != nil {
		return reply()
	}
	return successHTTPForPermit(permit, refusalHopContent), nil
}

func (h *refusalHarness) setPrimary(reply refusalReply) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.primaryReply = reply
}

func (h *refusalHarness) setHop(reply refusalReply) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hopReply = reply
}

// fail sends count calls whose primary gives reply. The chain can complete them or not.
func (h *refusalHarness) fail(count int, reply refusalReply) {
	h.setPrimary(reply)
	for range count {
		h.calls++
		_, _ = h.broker.Complete(h.t.Context(), fallbackCall(h.calls))
	}
}

func (h *refusalHarness) openCounted() {
	h.fail(l0.CircuitDefaultFailureThreshold, statusFailure(500, ""))
}

// holdProbe starts one call that keeps the half-open probe of the primary in flight until the test ends.
func (h *refusalHarness) holdProbe() {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.setPrimary(func() (daemon.ProviderHTTPResult, error) {
		once.Do(func() { close(started) })
		<-release
		return dialFailure()
	})
	h.calls++
	call, done := fallbackCall(h.calls), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = h.broker.Complete(context.Background(), call)
	}()
	h.t.Cleanup(func() {
		close(release)
		<-done
	})
	awaitCircuitSignal(h.t, "probe call did not reach the sender", started)
}

type refusedCall struct {
	content string
	err     error
	// sends lists the model of every physical send of the call in order.
	sends []string
	rows  []refusalRow
}

type refusalRow struct {
	Action      string                `json:"-"`
	Ordinal     int                   `json:"ordinal"`
	ProviderID  string                `json:"provider_id"`
	Reason      leaf.ProviderReason   `json:"reason"`
	From        string                `json:"from"`
	To          string                `json:"to"`
	Restriction leaf.RouteRestriction `json:"restriction"`
}

func (c refusedCall) withAction(action string) []refusalRow {
	return slices.DeleteFunc(slices.Clone(c.rows), func(row refusalRow) bool { return row.Action != action })
}

func (c refusedCall) ordinals() []int {
	permits := c.withAction(daemon.EventEgressAllowed)
	ordinals := make([]int, 0, len(permits))
	for _, row := range permits {
		ordinals = append(ordinals, row.Ordinal)
	}
	return ordinals
}

// observe runs one call and returns its result with only its own sends and journal rows.
func (h *refusalHarness) observe(run func(attemptNumber int) (string, error)) refusedCall {
	h.t.Helper()
	h.calls++
	h.sender.mu.Lock()
	sent := len(h.sender.permits)
	h.sender.mu.Unlock()
	var out refusedCall
	out.content, out.err = run(h.calls)
	h.sender.mu.Lock()
	for _, permit := range h.sender.permits[sent:] {
		out.sends = append(out.sends, permit.Route().Model)
	}
	h.sender.mu.Unlock()
	h.journal.mu.Lock()
	records := slices.Clone(h.journal.records)
	h.journal.mu.Unlock()
	trace := fallbackCall(h.calls).TraceID
	for _, rec := range slices.DeleteFunc(records, func(rec l1.JournalActivity) bool {
		return rec.TraceID != trace
	}) {
		row := refusalRow{}
		if err := json.Unmarshal([]byte(rec.Payload), &row); err != nil {
			h.t.Fatalf("decode %s: %v", rec.ActionType, err)
		}
		row.Action = rec.ActionType
		out.rows = append(out.rows, row)
	}
	return out
}

func (h *refusalHarness) complete(restriction leaf.RouteRestriction) refusedCall {
	h.t.Helper()
	return h.observe(func(attemptNumber int) (string, error) {
		call := fallbackCall(attemptNumber)
		call.Restriction = restriction
		result, err := h.broker.Complete(h.t.Context(), call)
		return result.Content, err
	})
}

func (h *refusalHarness) completeRound(restriction leaf.RouteRestriction) refusedCall {
	h.t.Helper()
	return h.observe(func(attemptNumber int) (string, error) {
		call := fallbackCall(attemptNumber)
		_, err := h.broker.CompleteRound(h.t.Context(), daemon.AdmittedRound{
			AttemptID: call.AttemptID, TraceID: call.TraceID, Mode: attempt.WorkerModeSandboxed,
			Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
			Restriction: restriction, Request: l0.ProviderRoundRequest{Prompt: "plan the work"},
		})
		return "", err
	})
}

// assertRefusedOnly checks a call that the primary refused and that no hop served.
func assertRefusedOnly(t *testing.T, got refusedCall, reason leaf.ProviderReason) {
	t.Helper()
	assertProviderReason(t, got.err, reason)
	denied := got.withAction(daemon.EventEgressDenied)
	if len(denied) != 1 || denied[0].Reason != reason || denied[0].Ordinal != 1 {
		t.Fatalf("denied rows = %+v, want one %s", denied, reason)
	}
	if len(got.sends) != 0 || len(got.ordinals()) != 0 ||
		len(got.withAction(daemon.EventProviderFallbackAttempted)) != 0 {
		t.Fatalf("refused call sent %v with rows %+v, want no send, permit or hop", got.sends, got.rows)
	}
}

type refusalState struct {
	name   string
	setup  func(h *refusalHarness)
	reason leaf.ProviderReason
}

// eligibleRefusals lists the local refusals of the primary that use the chain.
func eligibleRefusals() []refusalState {
	return []refusalState{
		{name: "cooldown", reason: leaf.ProviderRouteCooldown, setup: func(h *refusalHarness) {
			h.fail(1, statusFailure(429, ""))
		}},
		{name: "open after counted failures", reason: leaf.ProviderCircuitOpen, setup: (*refusalHarness).openCounted},
		{name: "open after dial failures", reason: leaf.ProviderCircuitOpen, setup: func(h *refusalHarness) {
			h.fail(l0.CircuitDefaultFailureThreshold, dialFailure)
		}},
		{name: "probe in flight", reason: leaf.ProviderCircuitOpen, setup: func(h *refusalHarness) {
			h.openCounted()
			h.clock.Advance(l0.CircuitDefaultResetTimeout)
			h.holdProbe()
		}},
		{name: "counted reopen after an auth error", reason: leaf.ProviderCircuitOpen, setup: func(h *refusalHarness) {
			h.fail(1, statusFailure(401, ""))
			h.clock.Advance(l0.CircuitOpenAtOnceCooldown)
			h.fail(1, statusFailure(500, ""))
		}},
		{name: "half-open cooldown", reason: leaf.ProviderRouteCooldown, setup: func(h *refusalHarness) {
			h.fail(1, statusFailure(401, ""))
			h.clock.Advance(l0.CircuitOpenAtOnceCooldown)
			h.fail(1, statusFailure(429, ""))
		}},
	}
}

func TestLocallyRefusedPrimaryFallsBack(t *testing.T) {
	t.Parallel()
	for _, state := range eligibleRefusals() {
		t.Run(state.name, func(t *testing.T) {
			t.Parallel()
			assertRefusedPrimaryUsesHop(t, state)
		})
	}
	t.Run("hop uses the full shared budget", assertRefusedHopBudget)
	t.Run("primary gets the next probe after the wait", assertRefusedPrimaryRecovers)
	t.Run("failed denied row stops the call", assertUnrecordedRefusalStops)
	t.Run("no hop returns the refusal reason", assertRefusalWithoutHop)
}

// assertRefusedPrimaryUsesHop checks the exact rows of one call whose hop replaces the refused primary.
func assertRefusedPrimaryUsesHop(t *testing.T, state refusalState) {
	t.Helper()
	h := newRefusalHarness(t, deepSeekOpenRouterConfigRaw(3, ""))
	state.setup(h)
	got := h.complete(leaf.RouteRestrictionNone)
	if got.err != nil || got.content != refusalHopContent || !slices.Equal(got.sends, []string{budgetOpenRouterModel}) {
		t.Fatalf("refused call = %q, %v, sends %v, want one hop send", got.content, got.err, got.sends)
	}
	primaryID := h.primary.Key()
	want := []refusalRow{
		{Action: daemon.EventEgressDenied, Ordinal: 1, ProviderID: primaryID, Reason: state.reason},
		{
			Action: daemon.EventProviderFallbackAttempted, Ordinal: 2, Reason: state.reason,
			From: primaryID, To: fallbackHopProviderID,
		},
		{Action: daemon.EventEgressAllowed, Ordinal: 2, ProviderID: fallbackHopProviderID},
	}
	if len(got.rows) < len(want) || !slices.Equal(got.rows[:len(want)], want) {
		t.Fatalf("rows = %+v, want prefix %+v", got.rows, want)
	}
	if len(got.withAction(l0.CompatibleCallStarted)) != 1 ||
		len(got.withAction(daemon.EventProviderCallSettled)) != 1 {
		t.Fatalf("rows = %+v, want one started and one settled row for the hop", got.rows)
	}
	logged := fallbackLogRecords(t, h.logs)
	if last := logged[len(logged)-1]; last["reason"] != string(state.reason) ||
		last["trace_id"] != fallbackCall(h.calls).TraceID || last["outcome"] != "attempted" {
		t.Fatalf("fallback log = %v, want the attempted hop for %s", last, state.reason)
	}
}

func assertRefusedHopBudget(t *testing.T) {
	t.Parallel()
	for attempts, want := range map[int][]int{1: {2}, 3: {2, 3, 4}} {
		h := newRefusalHarness(t, deepSeekOpenRouterConfigRaw(attempts, ""))
		h.openCounted()
		h.setHop(dialFailure)
		got := h.complete(leaf.RouteRestrictionNone)
		assertProviderReason(t, got.err, leaf.ProviderErrorReason)
		if !slices.Equal(got.sends, slices.Repeat([]string{budgetOpenRouterModel}, attempts)) ||
			!slices.Equal(got.ordinals(), want) {
			t.Fatalf("budget %d: sends = %v ordinals = %v, want ordinals %v",
				attempts, got.sends, got.ordinals(), want)
		}
	}
}

func assertRefusedPrimaryRecovers(t *testing.T) {
	t.Parallel()
	h := newRefusalHarness(t, deepSeekOpenRouterConfigRaw(3, ""))
	h.openCounted()
	if got := h.complete(leaf.RouteRestrictionNone); got.err != nil {
		t.Fatal(got.err)
	}
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	h.setPrimary(nil)
	for range l0.CircuitDefaultHalfOpenSuccessThreshold {
		got := h.complete(leaf.RouteRestrictionNone)
		if got.err != nil || !slices.Equal(got.sends, []string{h.primary.Model}) {
			t.Fatalf("call after the wait = %v, sends %v, want the primary", got.err, got.sends)
		}
	}
	if got := countAction(h.journal.actions(), daemon.EventProviderCircuitClosed); got != 1 {
		t.Fatalf("closed rows = %d, want 1", got)
	}
}

func assertUnrecordedRefusalStops(t *testing.T) {
	t.Parallel()
	for _, state := range eligibleRefusals()[:2] {
		h := newRefusalHarness(t, deepSeekOpenRouterConfigRaw(3, ""))
		state.setup(h)
		h.journal.intercept = func(_ int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
			if inputs[0].ActionType == daemon.EventEgressDenied {
				return l1.JournalAck{}, errJournalDown
			}
			return ack, nil
		}
		got := h.complete(leaf.RouteRestrictionNone)
		assertProviderReason(t, got.err, leaf.ProviderAuditUnavailable)
		if len(got.sends) != 0 || len(got.rows) != 0 {
			t.Fatalf("%s: sends = %v rows = %+v, want none", state.name, got.sends, got.rows)
		}
	}
}

func assertRefusalWithoutHop(t *testing.T) {
	t.Parallel()
	defaults := deepSeekOpenRouterConfigRaw(3, "")
	for name, raw := range map[string]string{
		"no active chain": strings.Replace(defaults, `default_model = "balanced"`, `default_model = "deepseek"`, 1),
		"no candidate": strings.Replace(defaults,
			`balanced = ["deepseek", "openrouter"]`, `balanced = ["deepseek"]`, 1),
	} {
		for _, state := range eligibleRefusals()[:2] {
			t.Run(name+" "+state.name, func(t *testing.T) {
				h := newRefusalHarness(t, raw)
				state.setup(h)
				assertRefusedOnly(t, h.complete(leaf.RouteRestrictionNone), state.reason)
			})
		}
	}
}

func TestAtOnceOpenPrimaryNeverFallsBack(t *testing.T) {
	t.Parallel()
	auth := statusFailure(401, "")
	cases := []struct {
		name  string
		setup func(h *refusalHarness)
	}{
		{name: "401", setup: func(h *refusalHarness) { h.fail(1, auth) }},
		{name: "402", setup: func(h *refusalHarness) { h.fail(1, statusFailure(402, "")) }},
		{name: "auth 403", setup: func(h *refusalHarness) { h.fail(1, statusFailure(403, "")) }},
		{name: "billing 403", setup: func(h *refusalHarness) {
			h.fail(1, statusFailure(403, `{"error":{"message":"credits","metadata":{"limit_source":"credits"}}}`))
		}},
		{name: "probe in flight", setup: func(h *refusalHarness) {
			h.fail(1, auth)
			h.clock.Advance(l0.CircuitOpenAtOnceCooldown)
			h.holdProbe()
		}},
		{name: "auth failure at the probe", setup: func(h *refusalHarness) {
			h.openCounted()
			h.clock.Advance(l0.CircuitDefaultResetTimeout)
			h.fail(1, auth)
		}},
	}
	for route, raw := range map[string]string{
		"openrouter": openRouterTwoHopConfigRaw(3, ""), "deepseek": deepSeekOpenRouterConfigRaw(3, ""),
	} {
		for _, tc := range cases {
			t.Run(route+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				h := newRefusalHarness(t, raw)
				tc.setup(h)
				for range 2 {
					got := h.complete(leaf.RouteRestrictionNone)
					assertRefusedOnly(t, got, leaf.ProviderCircuitOpen)
					if len(got.rows) != 1 {
						t.Fatalf("rows = %+v, want only the denied row", got.rows)
					}
				}
			})
		}
	}
}

func TestLocallyRefusedPrimaryKeepsRouteRestriction(t *testing.T) {
	t.Parallel()
	calls := []struct {
		name        string
		restriction leaf.RouteRestriction
		run         func(h *refusalHarness) refusedCall
	}{
		{
			name: "portal content", restriction: leaf.RouteRestrictionPortalContent,
			run: func(h *refusalHarness) refusedCall { return h.complete(leaf.RouteRestrictionPortalContent) },
		},
		{
			name: "tool round completion", restriction: leaf.RouteRestrictionPlanningToolRound,
			run: func(h *refusalHarness) refusedCall { return h.complete(leaf.RouteRestrictionPlanningToolRound) },
		},
		{
			name: "tool round", restriction: leaf.RouteRestrictionPlanningToolRound,
			run: func(h *refusalHarness) refusedCall { return h.completeRound(leaf.RouteRestrictionNone) },
		},
	}
	for _, state := range eligibleRefusals() {
		for _, call := range calls {
			t.Run(call.name+" "+state.name, func(t *testing.T) {
				t.Parallel()
				h := newRefusalHarness(t, deepSeekOpenRouterConfigRaw(3, ""))
				state.setup(h)
				got := call.run(h)
				assertRefusedOnly(t, got, state.reason)
				skipped := got.withAction(daemon.EventProviderFallbackSkipped)
				if len(got.rows) != 2 || len(skipped) != 1 ||
					skipped[0].Reason != leaf.ProviderContentRestrictedToRoute ||
					skipped[0].Restriction != call.restriction {
					t.Fatalf("rows = %+v, want one %s skip", got.rows, call.restriction)
				}
			})
		}
	}
}

func TestLocallyRefusedPrimaryAllRoutesRefused(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(deepSeekOpenRouterConfigRaw(3, ""),
		`balanced = ["deepseek", "openrouter"]`, `balanced = ["deepseek", "openrouter", "second"]`, 1) +
		"\n[models.second]\nprovider = \"openrouter\"\nmodel = \"" + budgetSecondModel + "\"\nmax_tokens = 1000\n"
	for _, state := range eligibleRefusals()[:2] {
		t.Run(state.name, func(t *testing.T) {
			t.Parallel()
			h := newRefusalHarness(t, raw)
			state.setup(h)
			probe := daemon.BrokerCircuits(h.broker)
			probe.Record("openrouter", fallbackHopProviderID, fallbackHopModel,
				l0.CircuitResultCooldown, leaf.ProviderErrorReason, h.clock.Now(), time.Minute)
			got := h.complete(leaf.RouteRestrictionNone)
			if got.err != nil || !slices.Equal(got.sends, []string{budgetSecondModel}) ||
				!slices.Equal(got.ordinals(), []int{2}) {
				t.Fatalf("call with a cooled hop = %v, sends %v ordinals %v, want the second hop",
					got.err, got.sends, got.ordinals())
			}
			skipped := got.withAction(daemon.EventProviderFallbackSkipped)
			if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderFallbackCircuitOpen ||
				skipped[0].To != fallbackHopProviderID {
				t.Fatalf("skipped rows = %+v, want the cooled hop", skipped)
			}

			probe.Record("openrouter", "openrouter-"+budgetSecondModel, budgetSecondModel,
				l0.CircuitResultOpenAtOnce, leaf.ProviderAuthFailed, h.clock.Now(), 0)
			got = h.complete(leaf.RouteRestrictionNone)
			assertProviderReason(t, got.err, leaf.ProviderFallbackCircuitOpen)
			if len(got.sends) != 0 || len(got.rows) != 3 ||
				len(got.withAction(daemon.EventEgressDenied)) != 1 ||
				len(got.withAction(daemon.EventProviderFallbackSkipped)) != 2 {
				t.Fatalf("all refused: sends %v rows %+v, want one denied and two skipped rows", got.sends, got.rows)
			}
		})
	}
}
