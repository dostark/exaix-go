package daemon_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

func TestOpenCircuitRefusesBeforeSend(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			h := newCircuitHarness(t, kind)
			h.openWithPreDial(t)
			opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
			assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
				leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
				circuitEpoch().Add(l0.CircuitDefaultResetTimeout))
			sends := h.sender.count()
			allowed := h.allowedCount()
			assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
			if h.sender.count() != sends || h.allowedCount() != allowed {
				t.Fatalf("open circuit sent %d permits and %d requests, want %d and %d",
					h.allowedCount(), h.sender.count(), allowed, sends)
			}
			h.clock.Advance(10 * time.Second)
			assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
			denied := h.deniedReasons(t)
			if !slices.Equal(denied, []leaf.ProviderReason{leaf.ProviderCircuitOpen, leaf.ProviderCircuitOpen}) {
				t.Fatalf("denied reasons = %v, want circuit_open twice", denied)
			}
			if h.sender.count() != sends || h.allowedCount() != allowed {
				t.Fatalf("repeated open call sent %d permits and %d requests, want %d and %d",
					h.allowedCount(), h.sender.count(), allowed, sends)
			}
			if len(h.circuitRows(t)) != 1 {
				t.Fatalf("open refusals changed circuit rows: %+v", h.circuitRows(t))
			}
		})
	}
}

//nolint:gocognit // The half-open lifecycle covers two successes, reset count and probe failure together.
func TestHalfOpenClosesAfterTwoSuccesses(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			t.Run("two successes close and reset count", func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				h.openWithPreDial(t)
				h.clock.Advance(l0.CircuitDefaultResetTimeout)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("first half-open success: %v", err)
				}
				half := h.circuitRow(t, daemon.EventProviderCircuitHalfOpened)
				assertCircuitRow(t, half, leaf.CircuitStateOpen, leaf.CircuitStateHalfOpen,
					"", l0.CircuitDefaultFailureThreshold, time.Time{})
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 0)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("second half-open success: %v", err)
				}
				closed := h.circuitRow(t, daemon.EventProviderCircuitClosed)
				assertCircuitRow(t, closed, leaf.CircuitStateHalfOpen, leaf.CircuitStateClosed,
					"", 0, time.Time{})
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				sends := h.sender.count()
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("closed success: %v", err)
				}
				if h.sender.count() != sends+1 || len(h.circuitRows(t)) != 3 {
					t.Fatalf("closed call sends=%d rows=%+v", h.sender.count(), h.circuitRows(t))
				}
				for range l0.CircuitDefaultFailureThreshold - 1 {
					assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
				}
				if len(h.circuitRows(t)) != 3 {
					t.Fatalf("reset count reopened early: %+v", h.circuitRows(t))
				}
				assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
				rows := h.journal.circuitRows(t)
				if len(rows) != 4 {
					t.Fatalf("rows after fifth post-close failure = %+v", rows)
				}
				assertCircuitRow(t, rows[3], leaf.CircuitStateClosed, leaf.CircuitStateOpen,
					leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
					circuitEpoch().Add(l0.CircuitDefaultResetTimeout*2))
			})
			t.Run("probe failure reopens and release grants without change", func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				h.openWithPreDial(t)
				h.clock.Advance(l0.CircuitDefaultResetTimeout)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("first half-open success: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				rows := h.journal.circuitRows(t)
				if len(rows) != 3 {
					t.Fatalf("rows after probe failure = %+v", rows)
				}
				assertCircuitRow(t, rows[2], leaf.CircuitStateHalfOpen, leaf.CircuitStateOpen,
					leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold+1,
					circuitEpoch().Add(l0.CircuitDefaultResetTimeout*2))
				assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
				h.clock.Advance(l0.CircuitDefaultResetTimeout - time.Second)
				assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
				h.clock.Advance(time.Second)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("probe after reopened reset: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 2)
			})
		})
	}
}

//nolint:gocognit,gocyclo // The probe tests cover concurrency, admission release and permit audit failure together.
func TestHalfOpenAllowsOneInFlightProbe(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			t.Run("concurrent calls admit one probe", func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				h.openWithPreDial(t)
				h.clock.Advance(l0.CircuitDefaultResetTimeout)
				started := make(chan struct{})
				release := make(chan struct{})
				var once sync.Once
				h.sender.onSend = func(
					ctx context.Context, _ broker.EgressPermit,
				) (daemon.ProviderHTTPResult, error) {
					once.Do(func() { close(started) })
					select {
					case <-release:
						return circuitSuccessResult(h.model), nil
					case <-ctx.Done():
						return daemon.ProviderHTTPResult{}, ctx.Err()
					}
				}
				probeCall := h.nextCall()
				otherCall := h.nextCall()
				probeDone := make(chan error, 1)
				go func() {
					_, err := h.broker.Complete(t.Context(), probeCall)
					probeDone <- err
				}()
				awaitCircuitSignal(t, "probe call did not reach the sender", started)
				_, err := h.broker.Complete(t.Context(), otherCall)
				assertProviderReason(t, err, leaf.ProviderCircuitOpen)
				if h.sender.count() != l0.CircuitDefaultFailureThreshold+1 {
					t.Fatalf("sends during probe = %d", h.sender.count())
				}
				denied := h.deniedReasons(t)
				if !slices.Equal(denied, []leaf.ProviderReason{leaf.ProviderCircuitOpen}) {
					t.Fatalf("denied reasons = %v", denied)
				}
				close(release)
				if err = awaitCircuitProbe(t, probeDone); err != nil {
					t.Fatalf("probe call error = %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				if err = h.sendSuccess(); err != nil {
					t.Fatalf("second half-open success: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
			})
			t.Run("admission failure releases probe", func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				h.openWithPreDial(t)
				h.clock.Advance(l0.CircuitDefaultResetTimeout)
				h.usage.fail.Store(true)
				assertProviderReason(t, h.sendSuccess(), leaf.ProviderAuditUnavailable)
				if h.sender.count() != l0.CircuitDefaultFailureThreshold || h.allowedCount() != 5 {
					t.Fatalf("admission failure sent %d requests and %d permits",
						h.sender.count(), h.allowedCount())
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 0)
				h.usage.fail.Store(false)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("probe after release: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("closing success: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
			})
			t.Run("permit audit failure releases probe", func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				h.openWithPreDial(t)
				h.clock.Advance(l0.CircuitDefaultResetTimeout)
				failPermit := true
				h.journal.intercept = func(
					_ int, inputs []l1.JournalInput, ack l1.JournalAck,
				) (l1.JournalAck, error) {
					for _, input := range inputs {
						if failPermit && input.ActionType == daemon.EventEgressAllowed {
							failPermit = false
							return l1.JournalAck{}, errJournalDown
						}
					}
					return ack, nil
				}
				assertProviderReason(t, h.sendSuccess(), leaf.ProviderAuditUnavailable)
				if h.sender.count() != l0.CircuitDefaultFailureThreshold || h.allowedCount() != 5 {
					t.Fatalf("permit audit failure sent %d requests and %d permits",
						h.sender.count(), h.allowedCount())
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("probe after permit audit failure: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("closing success: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
			})
		})
	}
}

type circuitTaxonomyCase struct {
	name       string
	status     int
	body       []byte
	sendErr    error
	retryAfter time.Duration
	trigger    string
	wantReason leaf.ProviderReason
	wantClass  l0.OpenRouterFailureClass
	retryable  bool
	cooldown   time.Duration
}

func TestCircuitFailureTaxonomy(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			for _, tc := range circuitTaxonomyCases(kind) {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					decision := daemon.RetryDecisionForRoute(
						kind, tc.status, tc.retryAfter, tc.body, tc.sendErr,
					)
					if decision.Class != tc.wantClass || decision.Reason != tc.wantReason ||
						decision.Retryable != tc.retryable || decision.FailureRetryable != tc.retryable {
						t.Fatalf("decision = %+v, want class=%s reason=%s retryable=%t",
							decision, tc.wantClass, tc.wantReason, tc.retryable)
					}
					h := newCircuitHarness(t, kind)
					runCircuitTaxonomyTrigger(t, h, tc)
				})
			}
		})
	}
}

func runCircuitTaxonomyTrigger(t *testing.T, h *circuitHarness, tc circuitTaxonomyCase) {
	t.Helper()
	trigger := func() error {
		if tc.sendErr != nil {
			return h.sendError(tc.sendErr)
		}
		return h.sendStatus(tc.status, tc.body, tc.retryAfter)
	}
	switch tc.trigger {
	case "counted":
		for range l0.CircuitDefaultFailureThreshold - 1 {
			assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
		}
		if len(h.circuitRows(t)) != 0 {
			t.Fatalf("pre-threshold failures wrote rows: %+v", h.circuitRows(t))
		}
		assertProviderReason(t, trigger(), tc.wantReason)
		opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
		assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
			tc.wantReason, l0.CircuitDefaultFailureThreshold,
			circuitEpoch().Add(l0.CircuitDefaultResetTimeout))
	case "not_counted":
		assertProviderReason(t, trigger(), tc.wantReason)
		h.assertNoCircuitRows(t)
		for range l0.CircuitDefaultFailureThreshold - 1 {
			assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
		}
		h.assertNoCircuitRows(t)
		assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
		opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
		assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
			leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
			circuitEpoch().Add(l0.CircuitDefaultResetTimeout))
	case "open_now":
		assertProviderReason(t, trigger(), tc.wantReason)
		opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
		assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
			tc.wantReason, 1, circuitEpoch().Add(l0.CircuitOpenAtOnceCooldown))
	case "cooldown":
		assertProviderReason(t, trigger(), tc.wantReason)
		cooldown := h.circuitRow(t, daemon.EventProviderCircuitCooldown)
		assertCircuitRow(t, cooldown, leaf.CircuitStateClosed, leaf.CircuitStateClosed,
			tc.wantReason, 0, circuitEpoch().Add(tc.cooldown))
		if cooldown.RetryAfterMs != tc.cooldown.Milliseconds() {
			t.Fatalf("cooldown retry_after_ms = %d, want %d",
				cooldown.RetryAfterMs, tc.cooldown.Milliseconds())
		}
	default:
		t.Fatalf("unknown taxonomy trigger %q", tc.trigger)
	}
}

func circuitTaxonomyCases(kind l0.RouteKind) []circuitTaxonomyCase {
	if kind == l0.RouteKindCompatibleChat {
		return compatibleTaxonomyCases()
	}
	return openRouterTaxonomyCases()
}

func compatibleTaxonomyCases() []circuitTaxonomyCase {
	retryCauses := []circuitTaxonomyCase{
		{
			name: "429 Retry-After 2s", status: 429, retryAfter: 2 * time.Second,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true, cooldown: 2 * time.Second,
		},
		{
			name: "429 Retry-After over cap", status: 429, retryAfter: 10 * time.Second,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true, cooldown: 3 * time.Second,
		},
		{
			name: "429 absent Retry-After", status: 429,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true,
			cooldown: l0.CircuitDefaultPlain429Cooldown,
		},
		{
			name: "429 negative Retry-After", status: 429, retryAfter: -time.Second,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true,
			cooldown: l0.CircuitDefaultPlain429Cooldown,
		},
		{
			name: "429 non-numeric Retry-After", status: 429,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true,
			cooldown: l0.CircuitDefaultPlain429Cooldown,
		},
	}
	openAtOnce := []circuitTaxonomyCase{
		{
			name: "401 open now", status: 401, trigger: "open_now",
			wantReason: leaf.ProviderAuthFailed, wantClass: l0.OpenRouterFailureOpenNow,
		},
		{
			name: "402 open now", status: 402, trigger: "open_now",
			wantReason: leaf.ProviderBillingFailed, wantClass: l0.OpenRouterFailureOpenNow,
		},
		{
			name: "403 open now", status: 403, trigger: "open_now",
			wantReason: leaf.ProviderAuthFailed, wantClass: l0.OpenRouterFailureOpenNow,
		},
	}
	notCounted := []circuitTaxonomyCase{
		{
			name: "400 not counted", status: 400, trigger: "not_counted",
			wantReason: leaf.ProviderErrorReason, wantClass: l0.OpenRouterFailureNotCounted,
		},
		{
			name: "413 not counted", status: 413, trigger: "not_counted",
			wantReason: leaf.ProviderErrorReason, wantClass: l0.OpenRouterFailureNotCounted,
		},
		{
			name: "404 not counted", status: 404, trigger: "not_counted",
			wantReason: leaf.ProviderErrorReason, wantClass: l0.OpenRouterFailureNotCounted,
		},
		{
			name: "302 not counted", status: 302, trigger: "not_counted",
			wantReason: leaf.ProviderRedirectRefused, wantClass: l0.OpenRouterFailureNotCounted,
		},
	}
	counted := []circuitTaxonomyCase{
		{
			name: "408 counted", status: 408, trigger: "counted",
			wantReason: leaf.ProviderErrorReason, wantClass: l0.OpenRouterFailureCountedFailure,
		},
		{
			name: "500 counted", status: 500, trigger: "counted",
			wantReason: leaf.ProviderOutcomeUnknown, wantClass: l0.OpenRouterFailureCountedFailure,
		},
		{
			name: "502 counted", status: 502, trigger: "counted",
			wantReason: leaf.ProviderOutcomeUnknown, wantClass: l0.OpenRouterFailureCountedFailure,
		},
		{
			name: "503 generic counted", status: 503, trigger: "counted",
			wantReason: leaf.ProviderOutcomeUnknown, wantClass: l0.OpenRouterFailureCountedFailure,
		},
		{
			name: "504 counted", status: 504, trigger: "counted",
			wantReason: leaf.ProviderOutcomeUnknown, wantClass: l0.OpenRouterFailureCountedFailure,
		},
	}
	transport := []circuitTaxonomyCase{
		{
			name: "pre-send dial counted", trigger: "counted",
			sendErr: &daemon.ProviderSendError{
				Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
			},
			wantReason: leaf.ProviderErrorReason, wantClass: l0.OpenRouterFailureCountedFailure,
			retryable: true,
		},
		{
			name: "timeout counted", trigger: "counted",
			sendErr: &daemon.ProviderSendError{
				Reason: leaf.ProviderOutcomeUnknown, Stage: daemon.ProviderSendStagePostWrite,
				WriteMayHaveBegun: true,
			},
			wantReason: leaf.ProviderOutcomeUnknown, wantClass: l0.OpenRouterFailureCountedFailure,
		},
	}
	return slices.Concat(retryCauses, openAtOnce, notCounted, counted, transport)
}

func openRouterTaxonomyCases() []circuitTaxonomyCase {
	body := openRouterErrorBody
	retryCauses := []circuitTaxonomyCase{
		{
			name: "429 Retry-After 2s", status: 429, retryAfter: 2 * time.Second,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true, cooldown: 2 * time.Second,
		},
		{
			name: "429 Retry-After over cap", status: 429, retryAfter: 10 * time.Second,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true, cooldown: 3 * time.Second,
		},
		{
			name: "429 absent Retry-After", status: 429,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true,
			cooldown: l0.CircuitDefaultPlain429Cooldown,
		},
		{
			name: "429 negative Retry-After", status: 429, retryAfter: -time.Second,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true,
			cooldown: l0.CircuitDefaultPlain429Cooldown,
		},
		{
			name: "429 non-numeric Retry-After", status: 429,
			trigger: "cooldown", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCooldown, retryable: true,
			cooldown: l0.CircuitDefaultPlain429Cooldown,
		},
	}
	openAtOnce := []circuitTaxonomyCase{
		{
			name: "401 open now", status: 401, body: body(401, "unauthorized", ""),
			trigger: "open_now", wantReason: leaf.ProviderAuthFailed,
			wantClass: l0.OpenRouterFailureOpenNow,
		},
		{
			name: "402 open now", status: 402, body: body(402, "credits", ""),
			trigger: "open_now", wantReason: leaf.ProviderBillingFailed,
			wantClass: l0.OpenRouterFailureOpenNow,
		},
		{
			name: "403 auth open now", status: 403, body: body(403, "forbidden", ""),
			trigger: "open_now", wantReason: leaf.ProviderAuthFailed,
			wantClass: l0.OpenRouterFailureOpenNow,
		},
		{
			name: "403 billing open now", status: 403,
			body:    body(403, "credits", `{"limit_source":"key_limit"}`),
			trigger: "open_now", wantReason: leaf.ProviderBillingFailed,
			wantClass: l0.OpenRouterFailureOpenNow,
		},
	}
	notCounted := []circuitTaxonomyCase{
		{
			name: "400 not counted", status: 400, body: body(400, "bad", ""),
			trigger: "not_counted", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureNotCounted,
		},
		{
			name: "413 not counted", status: 413, body: body(413, "large", ""),
			trigger: "not_counted", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureNotCounted,
		},
		{
			name: "403 moderation not counted", status: 403,
			body:    body(403, "flagged", `{"reasons":["violence"]}`),
			trigger: "not_counted", wantReason: leaf.ProviderModerationBlocked,
			wantClass: l0.OpenRouterFailureNotCounted,
		},
		{
			name: "404 routing not counted", status: 404,
			body:    body(404, "No endpoints found", `{"failed_routing_step":"Filter"}`),
			trigger: "not_counted", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureNotCounted,
		},
		{
			name: "404 other not counted", status: 404, body: body(404, "missing", ""),
			trigger: "not_counted", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureNotCounted,
		},
		{
			name: "503 routing not counted", status: 503,
			body:    body(503, "No endpoints found", `{"failed_routing_step":"Filter"}`),
			trigger: "not_counted", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureNotCounted, retryable: true,
		},
	}
	counted := []circuitTaxonomyCase{
		{
			name: "408 counted", status: 408, body: body(408, "timeout", ""),
			trigger: "counted", wantReason: leaf.ProviderErrorReason,
			wantClass: l0.OpenRouterFailureCountedFailure,
		},
		{
			name: "500 counted", status: 500, body: body(500, "down", ""),
			trigger: "counted", wantReason: leaf.ProviderOutcomeUnknown,
			wantClass: l0.OpenRouterFailureCountedFailure,
		},
		{
			name: "502 counted", status: 502, body: body(502, "gateway", ""),
			trigger: "counted", wantReason: leaf.ProviderOutcomeUnknown,
			wantClass: l0.OpenRouterFailureCountedFailure,
		},
		{
			name: "503 generic counted", status: 503, body: body(503, "unavailable", ""),
			trigger: "counted", wantReason: leaf.ProviderOutcomeUnknown,
			wantClass: l0.OpenRouterFailureCountedFailure,
		},
		{
			name: "504 counted", status: 504, body: body(504, "timeout", ""),
			trigger: "counted", wantReason: leaf.ProviderOutcomeUnknown,
			wantClass: l0.OpenRouterFailureCountedFailure,
		},
	}
	transport := []circuitTaxonomyCase{
		{
			name: "pre-send dial counted", trigger: "counted",
			sendErr: &daemon.ProviderSendError{
				Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
			},
			wantReason: leaf.ProviderErrorReason,
			wantClass:  l0.OpenRouterFailureCountedFailure, retryable: true,
		},
		{
			name: "timeout counted", trigger: "counted",
			sendErr: &daemon.ProviderSendError{
				Reason: leaf.ProviderOutcomeUnknown, Stage: daemon.ProviderSendStagePostWrite,
				WriteMayHaveBegun: true,
			},
			wantReason: leaf.ProviderOutcomeUnknown,
			wantClass:  l0.OpenRouterFailureCountedFailure,
		},
	}
	return slices.Concat(retryCauses, openAtOnce, notCounted, counted, transport)
}

//nolint:gocognit // The cooldown matrix checks capped and default cooldowns on both routes.
func TestCircuitCooldownExpiresAndRefusesDuringCooldown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		retryAfter time.Duration
		cooldown   time.Duration
	}{
		{name: "valid Retry-After over cap", retryAfter: 10 * time.Second, cooldown: 3 * time.Second},
		{name: "absent Retry-After uses default", cooldown: l0.CircuitDefaultPlain429Cooldown},
	}
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		for _, tc := range cases {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				assertProviderReason(t, h.sendStatus(429, nil, tc.retryAfter), leaf.ProviderErrorReason)
				cooldown := h.circuitRow(t, daemon.EventProviderCircuitCooldown)
				assertCircuitRow(t, cooldown, leaf.CircuitStateClosed, leaf.CircuitStateClosed,
					leaf.ProviderErrorReason, 0, circuitEpoch().Add(tc.cooldown))
				if cooldown.RetryAfterMs != tc.cooldown.Milliseconds() {
					t.Fatalf("cooldown retry_after_ms = %d, want %d",
						cooldown.RetryAfterMs, tc.cooldown.Milliseconds())
				}
				h.clock.Advance(tc.cooldown - time.Second)
				assertProviderReason(t, h.sendSuccess(), leaf.ProviderRouteCooldown)
				if h.sender.count() != 1 || h.allowedCount() != 1 {
					t.Fatalf("cooldown sent %d requests and %d permits, want 1 and 1",
						h.sender.count(), h.allowedCount())
				}
				denied := h.deniedReasons(t)
				if !slices.Equal(denied, []leaf.ProviderReason{leaf.ProviderRouteCooldown}) {
					t.Fatalf("denied reasons = %v, want route_cooldown", denied)
				}
				h.clock.Advance(time.Second)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("call after cooldown: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitCooldown, 1)
				for range l0.CircuitDefaultFailureThreshold - 1 {
					assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitOpened, 0)
				assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitOpened, 1)
			})
		}
	}
}

//nolint:gocognit // The open-at-once scenario checks cooldown bounds, restart and half-open expiry.
func TestCircuitOpenAtOnceCooldownAndRestartReset(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			h := newCircuitHarness(t, kind)
			assertProviderReason(t, h.sendStatus(401, nil, 0), leaf.ProviderAuthFailed)
			opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
			assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
				leaf.ProviderAuthFailed, 1, circuitEpoch().Add(l0.CircuitOpenAtOnceCooldown))
			h.clock.Advance(5 * time.Minute)
			assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
			h.clock.Advance(l0.CircuitOpenAtOnceCooldown - 6*time.Minute)
			assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
			if h.sender.count() != 1 || h.allowedCount() != 1 {
				t.Fatalf("open-at-once cooldown sent %d requests / %d permits, want 1 / 1",
					h.sender.count(), h.allowedCount())
			}
			if len(h.circuitRows(t)) != 1 {
				t.Fatalf("repeated open calls changed circuit rows: %+v", h.circuitRows(t))
			}
			h.clock.Advance(time.Minute)
			if err := h.sendSuccess(); err != nil {
				t.Fatalf("call at fifteen minutes: %v", err)
			}
			half := h.circuitRow(t, daemon.EventProviderCircuitHalfOpened)
			assertCircuitRow(t, half, leaf.CircuitStateOpen, leaf.CircuitStateHalfOpen,
				"", 1, time.Time{})

			openedClock := newCircuitFakeClock(circuitEpoch())
			first := newCircuitHarnessWithClock(t, kind, openedClock)
			assertProviderReason(t, first.sendStatus(401, nil, 0), leaf.ProviderAuthFailed)
			openedClock.Advance(time.Minute)
			restarted := newCircuitHarnessWithClock(t, kind, openedClock)
			if err := restarted.sendSuccess(); err != nil {
				t.Fatalf("restarted broker did not start closed: %v", err)
			}
			if restarted.sender.count() != 1 || len(restarted.circuitRows(t)) != 0 {
				t.Fatalf("restarted broker sends=%d rows=%+v", restarted.sender.count(),
					restarted.circuitRows(t))
			}
		})
	}
}

//nolint:gocognit // The journal test drives every transition and matches each row to its log.
func TestCircuitJournalRowsAndLogs(t *testing.T) {
	t.Parallel()
	const secret = "OPENROUTER-CIRCUIT-SECRET-SENTINEL"
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			h := newCircuitHarness(t, kind)
			secretBody := []byte(`{"error":{"code":429,"message":"` + secret + `"}}`)
			assertProviderReason(t, h.sendStatus(429, secretBody, 2*time.Second), leaf.ProviderErrorReason)
			h.clock.Advance(2 * time.Second)
			for range l0.CircuitDefaultFailureThreshold {
				assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
			}
			h.clock.Advance(l0.CircuitDefaultResetTimeout)
			if err := h.sendSuccess(); err != nil {
				t.Fatalf("half-open success: %v", err)
			}
			if err := h.sendSuccess(); err != nil {
				t.Fatalf("closing success: %v", err)
			}
			rows := h.circuitRows(t)
			if len(rows) != 4 {
				t.Fatalf("circuit rows = %+v, want cooldown, opened, half_opened and closed", rows)
			}
			assertCircuitRow(t, rows[0], leaf.CircuitStateClosed, leaf.CircuitStateClosed,
				leaf.ProviderErrorReason, 0, circuitEpoch().Add(2*time.Second))
			if rows[0].RetryAfterMs != 2000 || rows[2].RetryAfterMs != 0 || rows[3].RetryAfterMs != 0 {
				t.Fatalf("retry_after_ms rows = [%d %d %d], want [2000 0 0]",
					rows[0].RetryAfterMs, rows[2].RetryAfterMs, rows[3].RetryAfterMs)
			}
			assertCircuitRow(t, rows[1], leaf.CircuitStateClosed, leaf.CircuitStateOpen,
				leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
				circuitEpoch().Add(2*time.Second+l0.CircuitDefaultResetTimeout))
			assertCircuitRow(t, rows[2], leaf.CircuitStateOpen, leaf.CircuitStateHalfOpen,
				"", l0.CircuitDefaultFailureThreshold, time.Time{})
			assertCircuitRow(t, rows[3], leaf.CircuitStateHalfOpen, leaf.CircuitStateClosed,
				"", 0, time.Time{})
			h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
			records := loggedRecords(t, h.logs, "provider.circuit")
			if len(records) != len(rows) {
				t.Fatalf("provider.circuit logs = %d, want %d", len(records), len(rows))
			}
			for i, record := range records {
				assertCircuitLogMatchesRow(t, record, rows[i])
			}
			assertJournalHasNoSecret(t, h.journal, secret)
			if strings.Contains(h.logs.String(), secret) {
				t.Fatalf("secret leaked into logs: %s", h.logs.String())
			}
		})
	}
}

//nolint:gocyclo // The log assertion checks every typed field in one correlated record.
func assertCircuitLogMatchesRow(t *testing.T, record map[string]any, row circuitRow) {
	t.Helper()
	for _, field := range []string{
		"attempt_id", "trace_id", "destination_id", "provider_id", "model",
		"from_state", "to_state", "cause", "failure_count", "open_until",
	} {
		if _, ok := record[field]; !ok {
			t.Fatalf("provider.circuit log missing %s: %v", field, record)
		}
	}
	if record["attempt_id"] != row.AttemptID || record["trace_id"] != row.TraceID ||
		record["destination_id"] != row.DestinationID || record["provider_id"] != row.ProviderID ||
		record["model"] != row.Model || record["from_state"] != string(row.FromState) ||
		record["to_state"] != string(row.ToState) || record["cause"] != string(row.Cause) {
		t.Fatalf("provider.circuit log = %v, want row %+v", record, row)
	}
	if count, ok := record["failure_count"].(float64); !ok || int(count) != row.FailureCount {
		t.Fatalf("provider.circuit failure_count = %v, want %d", record["failure_count"],
			row.FailureCount)
	}
	rawUntil, ok := record["open_until"].(string)
	if !ok {
		t.Fatalf("provider.circuit open_until = %v", record["open_until"])
	}
	until, err := time.Parse(time.RFC3339Nano, rawUntil)
	if err != nil {
		t.Fatalf("parse open_until %q: %v", rawUntil, err)
	}
	if !until.Equal(row.OpenUntil) {
		t.Fatalf("provider.circuit open_until = %v, want %v", until, row.OpenUntil)
	}
}

type circuitRouteKey struct {
	destinationID string
	providerID    string
	model         string
}

//nolint:gocognit,gocyclo // The isolation matrix checks three independent key dimensions.
func TestCircuitRouteIsolation(t *testing.T) {
	t.Parallel()
	clock := newCircuitFakeClock(circuitEpoch())
	registry := daemon.NewCircuitRegistryProbe(clock.Now)
	routeA := circuitRouteKey{"dest-a", "openai-chat-deepseek", "deepseek-flash"}
	routeB := circuitRouteKey{"dest-b", "openai-chat-deepseek", "deepseek-flash"}
	routeC := circuitRouteKey{"dest-a", "openai-chat-deepseek", "deepseek-reasoner"}
	routeD := circuitRouteKey{"dest-a", "openai-chat-openai", "deepseek-flash"}
	assertOpenRoute := func(t *testing.T, key circuitRouteKey) {
		t.Helper()
		for range l0.CircuitDefaultFailureThreshold {
			registry.Record(key.destinationID, key.providerID, key.model,
				l0.CircuitResultCountedFailure, leaf.ProviderErrorReason, circuitEpoch(), 0)
		}
		decision, _ := registry.Allow(key.destinationID, key.providerID, key.model,
			circuitEpoch().Add(time.Second))
		if decision != l0.CircuitDecisionDeniedOpen {
			t.Fatalf("%+v decision = %s, want denied_open", key, decision)
		}
	}
	assertClosedRoute := func(t *testing.T, key circuitRouteKey, now time.Time) {
		t.Helper()
		decision, transition := registry.Allow(
			key.destinationID, key.providerID, key.model, now)
		if decision != l0.CircuitDecisionAllowedClosed || transition.Changed ||
			transition.FromState != leaf.CircuitStateClosed || transition.State != leaf.CircuitStateClosed ||
			transition.FailureCount != 0 {
			t.Fatalf("%+v decision = %s transition = %+v, want allowed closed",
				key, decision, transition)
		}
	}
	assertClosedRoutes := func(t *testing.T, now time.Time, keys ...circuitRouteKey) {
		t.Helper()
		for _, key := range keys {
			assertClosedRoute(t, key, now)
		}
	}
	assertOpenRoute(t, routeA)
	assertClosedRoutes(t, circuitEpoch().Add(time.Second), routeB, routeC, routeD)
	routeAAt := circuitEpoch().Add(l0.CircuitDefaultResetTimeout)
	assertClosedRoutes(t, routeAAt, routeB, routeC, routeD)
	decision, transition := registry.Allow(routeA.destinationID, routeA.providerID, routeA.model, routeAAt)
	if decision != l0.CircuitDecisionAllowedHalfOpenProbe || !transition.Changed ||
		transition.FromState != leaf.CircuitStateOpen || transition.State != leaf.CircuitStateHalfOpen {
		t.Fatalf("route A half-open = %s %+v", decision, transition)
	}
	assertClosedRoutes(t, routeAAt, routeB, routeC, routeD)
	first := registry.Record(routeA.destinationID, routeA.providerID, routeA.model,
		l0.CircuitResultSuccess, "", routeAAt, 0)
	if first.Changed || first.State != leaf.CircuitStateHalfOpen {
		t.Fatalf("route A first probe success = %+v", first)
	}
	assertClosedRoutes(t, routeAAt, routeB, routeC, routeD)
	closed := registry.Record(routeA.destinationID, routeA.providerID, routeA.model,
		l0.CircuitResultSuccess, "", routeAAt, 0)
	if !closed.Changed || closed.State != leaf.CircuitStateClosed {
		t.Fatalf("route A closing success = %+v", closed)
	}
	assertClosedRoute(t, routeA, routeAAt.Add(time.Second))
	assertClosedRoutes(t, routeAAt.Add(time.Second), routeB, routeC, routeD)
	assertOpenRoute(t, routeB)
	assertClosedRoutes(t, circuitEpoch().Add(2*time.Second), routeA, routeC, routeD)
	assertOpenRoute(t, routeC)
	assertClosedRoutes(t, circuitEpoch().Add(2*time.Second), routeA, routeD)
	assertOpenRoute(t, routeD)
	assertClosedRoute(t, routeA, circuitEpoch().Add(2*time.Second))
	for _, key := range []circuitRouteKey{routeB, routeC, routeD} {
		decision, _ := registry.Allow(key.destinationID, key.providerID, key.model,
			circuitEpoch().Add(2*time.Second))
		if decision != l0.CircuitDecisionDeniedOpen {
			t.Fatalf("%+v decision = %s, want denied_open", key, decision)
		}
	}
}

//nolint:gocognit // The integration matrix drives every state and trigger through the real broker.
func TestCircuitStateTriggerIntegration(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			t.Run("closed success, reset and fifth failure", func(t *testing.T) {
				t.Parallel()
				runCircuitClosedSuccessScenario(t, kind)
			})
			t.Run("open denial and two half-open successes close", func(t *testing.T) {
				t.Parallel()
				runCircuitHalfOpenCloseScenario(t, kind)
			})
			t.Run("half-open probe in flight denies second", func(t *testing.T) {
				t.Parallel()
				runCircuitProbeInFlightScenario(t, kind)
			})
			t.Run("half-open failure reopens for reset timeout", func(t *testing.T) {
				t.Parallel()
				runCircuitHalfOpenReopenScenario(t, kind)
			})
			t.Run("half-open not counted and cancel stay half-open", func(t *testing.T) {
				t.Parallel()
				runCircuitHalfOpenNotCountedScenario(t, kind)
			})
			t.Run("half-open open-at-once reopens for cooldown", func(t *testing.T) {
				t.Parallel()
				runCircuitHalfOpenOpenAtOnceScenario(t, kind)
			})
			t.Run("closed not counted, policy and cancel stay closed", func(t *testing.T) {
				t.Parallel()
				runCircuitClosedNotCountedScenario(t, kind)
			})
			t.Run("closed cooldown caps and expires", func(t *testing.T) {
				t.Parallel()
				runCircuitClosedCooldownScenario(t, kind)
			})
			t.Run("restart resets open circuit to closed", func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				h.openWithPreDial(t)
				h.clock.Advance(time.Minute)
				restarted := newCircuitHarnessWithClock(t, kind, h.clock)
				if err := restarted.sendSuccess(); err != nil {
					t.Fatalf("restarted broker: %v", err)
				}
				if restarted.sender.count() != 1 || len(restarted.circuitRows(t)) != 0 {
					t.Fatalf("restarted broker sends=%d rows=%+v", restarted.sender.count(),
						restarted.circuitRows(t))
				}
			})
			t.Run("admission failure after probe claim releases probe", func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				h.openWithPreDial(t)
				h.clock.Advance(l0.CircuitDefaultResetTimeout)
				h.usage.fail.Store(true)
				assertProviderReason(t, h.sendSuccess(), leaf.ProviderAuditUnavailable)
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				h.usage.fail.Store(false)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("probe after admission failure: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("closing success: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
			})
		})
	}
}

func runCircuitClosedSuccessScenario(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("closed success: %v", err)
	}
	h.assertNoCircuitRows(t)
	for range l0.CircuitDefaultFailureThreshold - 1 {
		assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
	}
	h.assertNoCircuitRows(t)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("reset success: %v", err)
	}
	h.assertNoCircuitRows(t)
	for range l0.CircuitDefaultFailureThreshold - 1 {
		assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
	}
	h.assertNoCircuitRows(t)
	assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
	opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
	assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
		leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
		circuitEpoch().Add(l0.CircuitDefaultResetTimeout))
}

func runCircuitHalfOpenCloseScenario(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	h.openWithPreDial(t)
	opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
	assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
		leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
		circuitEpoch().Add(l0.CircuitDefaultResetTimeout))
	h.clock.Advance(l0.CircuitDefaultResetTimeout - time.Second)
	assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
	if h.sender.count() != l0.CircuitDefaultFailureThreshold {
		t.Fatalf("open denial sent %d requests", h.sender.count())
	}
	denied := h.deniedReasons(t)
	if !slices.Equal(denied, []leaf.ProviderReason{leaf.ProviderCircuitOpen}) {
		t.Fatalf("denied reasons = %v", denied)
	}
	h.clock.Advance(time.Second)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("first half-open success: %v", err)
	}
	half := h.circuitRow(t, daemon.EventProviderCircuitHalfOpened)
	assertCircuitRow(t, half, leaf.CircuitStateOpen, leaf.CircuitStateHalfOpen,
		"", l0.CircuitDefaultFailureThreshold, time.Time{})
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("second half-open success: %v", err)
	}
	closed := h.circuitRow(t, daemon.EventProviderCircuitClosed)
	assertCircuitRow(t, closed, leaf.CircuitStateHalfOpen, leaf.CircuitStateClosed,
		"", 0, time.Time{})
	sends := h.sender.count()
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("closed success: %v", err)
	}
	if h.sender.count() != sends+1 || len(h.circuitRows(t)) != 3 {
		t.Fatalf("closed call sends=%d rows=%+v", h.sender.count(), h.circuitRows(t))
	}
}

func runCircuitProbeInFlightScenario(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	h.openWithPreDial(t)
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	h.sender.onSend = func(
		ctx context.Context, _ broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		once.Do(func() { close(started) })
		select {
		case <-release:
			return circuitSuccessResult(h.model), nil
		case <-ctx.Done():
			return daemon.ProviderHTTPResult{}, ctx.Err()
		}
	}
	probeCall := h.nextCall()
	probeDone := make(chan error, 1)
	go func() {
		_, err := h.broker.Complete(t.Context(), probeCall)
		probeDone <- err
	}()
	awaitCircuitSignal(t, "probe call did not reach sender", started)
	assertProviderReason(t, h.call(), leaf.ProviderCircuitOpen)
	close(release)
	if err := awaitCircuitProbe(t, probeDone); err != nil {
		t.Fatalf("probe call error = %v", err)
	}
	h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("closing success: %v", err)
	}
	h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
}

func runCircuitHalfOpenReopenScenario(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	h.openWithPreDial(t)
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("first half-open success: %v", err)
	}
	assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
	rows := h.circuitRows(t)
	if len(rows) != 3 {
		t.Fatalf("rows after probe failure = %+v", rows)
	}
	assertCircuitRow(t, rows[2], leaf.CircuitStateHalfOpen, leaf.CircuitStateOpen,
		leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold+1,
		circuitEpoch().Add(l0.CircuitDefaultResetTimeout*2))
	assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("probe after reopened reset: %v", err)
	}
	h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 2)
}

func runCircuitHalfOpenNotCountedScenario(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	h.openWithPreDial(t)
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("first half-open success: %v", err)
	}
	rowsBefore := len(h.circuitRows(t))
	assertProviderReason(t, h.sendStatus(400, nil, 0), leaf.ProviderErrorReason)
	assertProviderReason(t, h.sendError(&daemon.ProviderSendError{
		Reason: leaf.ProviderCancelled, Stage: daemon.ProviderSendStagePolicy,
	}), leaf.ProviderCancelled)
	if len(h.circuitRows(t)) != rowsBefore {
		t.Fatalf("not-counted half-open triggers wrote rows: %+v", h.circuitRows(t))
	}
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("grant after released probe: %v", err)
	}
	h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
	h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
}

func runCircuitHalfOpenOpenAtOnceScenario(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	h.openWithPreDial(t)
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("first half-open success: %v", err)
	}
	assertProviderReason(t, h.sendStatus(401, nil, 0), leaf.ProviderAuthFailed)
	rows := h.circuitRows(t)
	if len(rows) != 3 {
		t.Fatalf("rows after half-open auth failure = %+v", rows)
	}
	reopenAt := circuitEpoch().Add(l0.CircuitDefaultResetTimeout)
	assertCircuitRow(t, rows[2], leaf.CircuitStateHalfOpen, leaf.CircuitStateOpen,
		leaf.ProviderAuthFailed, l0.CircuitDefaultFailureThreshold+1,
		reopenAt.Add(l0.CircuitOpenAtOnceCooldown))
	h.clock.Advance(l0.CircuitOpenAtOnceCooldown - time.Second)
	assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
	h.clock.Advance(time.Second)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("probe after open-at-once cooldown: %v", err)
	}
	h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 2)
}

func runCircuitClosedNotCountedScenario(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	assertProviderReason(t, h.sendStatus(400, nil, 0), leaf.ProviderErrorReason)
	assertProviderReason(t, h.sendError(&daemon.ProviderSendError{
		Reason: leaf.ProviderCredentialMissing, Stage: daemon.ProviderSendStagePolicy,
	}), leaf.ProviderCredentialMissing)
	assertProviderReason(t, h.sendError(&daemon.ProviderSendError{
		Reason: leaf.ProviderCancelled, Stage: daemon.ProviderSendStagePolicy,
	}), leaf.ProviderCancelled)
	h.assertNoCircuitRows(t)
	for range l0.CircuitDefaultFailureThreshold - 1 {
		assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
	}
	h.assertNoCircuitRows(t)
	assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
	opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
	assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
		leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
		circuitEpoch().Add(l0.CircuitDefaultResetTimeout))
}

//nolint:gocognit // The half-open cooldown integration checks row, denial, permit and close together.
func TestCircuitHalfOpenCooldownRefusesUntilExpiry(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			h := newCircuitHarness(t, kind)
			h.openWithPreDial(t)
			h.clock.Advance(l0.CircuitDefaultResetTimeout)
			assertProviderReason(t, h.sendStatus(429, nil, 2*time.Second), leaf.ProviderErrorReason)
			cooldownAt := circuitEpoch().Add(l0.CircuitDefaultResetTimeout)
			cooldown := h.circuitRow(t, daemon.EventProviderCircuitCooldown)
			assertCircuitRow(t, cooldown, leaf.CircuitStateHalfOpen, leaf.CircuitStateHalfOpen,
				leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
				cooldownAt.Add(2*time.Second))
			if cooldown.RetryAfterMs != 2000 {
				t.Fatalf("cooldown retry_after_ms = %d, want 2000", cooldown.RetryAfterMs)
			}
			h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
			sends := h.sender.count()
			allowed := h.allowedCount()
			h.clock.Advance(time.Second)
			assertProviderReason(t, h.sendSuccess(), leaf.ProviderRouteCooldown)
			if h.sender.count() != sends || h.allowedCount() != allowed {
				t.Fatalf("half-open cooldown sent %d permits and %d requests, want %d and %d",
					h.allowedCount(), h.sender.count(), allowed, sends)
			}
			denied := h.deniedReasons(t)
			if !slices.Equal(denied, []leaf.ProviderReason{leaf.ProviderRouteCooldown}) {
				t.Fatalf("denied reasons = %v, want route_cooldown", denied)
			}
			h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 0)
			h.clock.Advance(time.Second)
			if err := h.sendSuccess(); err != nil {
				t.Fatalf("probe after cooldown: %v", err)
			}
			h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
			h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 0)
			if err := h.sendSuccess(); err != nil {
				t.Fatalf("closing probe after cooldown: %v", err)
			}
			h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
		})
	}
}

//nolint:gocognit // The stale outcome test coordinates the blocked call, probe and denial paths.
func TestCircuitStalePreOpenOutcomeDoesNotReleaseHalfOpenProbe(t *testing.T) {
	t.Parallel()
	lateResults := []struct {
		name string
		make func(model string) daemon.ProviderHTTPResult
		want leaf.ProviderReason
	}{
		{
			name: "late success",
			make: circuitSuccessResult,
		},
		{
			name: "late not counted",
			make: func(string) daemon.ProviderHTTPResult {
				return daemon.ProviderHTTPResult{
					StatusCode: 400, Stage: daemon.ProviderSendStagePostWrite,
				}
			},
			want: leaf.ProviderErrorReason,
		},
	}
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		for _, tc := range lateResults {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				started := make(chan struct{})
				release := make(chan struct{})
				var once sync.Once
				h.sender.onSend = func(ctx context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
					once.Do(func() { close(started) })
					select {
					case <-release:
						return tc.make(h.model), nil
					case <-ctx.Done():
						return daemon.ProviderHTTPResult{}, ctx.Err()
					}
				}
				lateCall := h.nextCall()
				lateDone := make(chan error, 1)
				go func() {
					_, err := h.broker.Complete(t.Context(), lateCall)
					lateDone <- err
				}()
				awaitCircuitSignal(t, "pre-open call did not reach sender", started)
				h.openWithPreDial(t)
				h.clock.Advance(l0.CircuitDefaultResetTimeout)
				probeStarted := make(chan struct{})
				probeRelease := make(chan struct{})
				var probeOnce sync.Once
				var senderCalls atomic.Int64
				h.sender.onSend = func(ctx context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
					if senderCalls.Add(1) == 1 {
						probeOnce.Do(func() { close(probeStarted) })
						select {
						case <-probeRelease:
							return circuitSuccessResult(h.model), nil
						case <-ctx.Done():
							return daemon.ProviderHTTPResult{}, ctx.Err()
						}
					}
					return circuitSuccessResult(h.model), nil
				}
				probeCall := h.nextCall()
				probeDone := make(chan error, 1)
				go func() {
					_, err := h.broker.Complete(t.Context(), probeCall)
					probeDone <- err
				}()
				awaitCircuitSignal(t, "half-open probe did not reach sender", probeStarted)
				close(release)
				err := awaitCircuitProbe(t, lateDone)
				if tc.want == "" {
					if err != nil {
						t.Fatalf("late success error = %v", err)
					}
				} else {
					assertProviderReason(t, err, tc.want)
				}
				beforeSends := h.sender.count()
				beforeAllowed := h.allowedCount()
				assertProviderReason(t, h.sendSuccess(), leaf.ProviderCircuitOpen)
				if h.sender.count() != beforeSends || h.allowedCount() != beforeAllowed {
					t.Fatalf("stale outcome released probe: sends %d->%d, allowed %d->%d",
						beforeSends, h.sender.count(), beforeAllowed, h.allowedCount())
				}
				denied := h.deniedReasons(t)
				if !slices.Equal(denied, []leaf.ProviderReason{leaf.ProviderCircuitOpen}) {
					t.Fatalf("denied reasons = %v, want circuit_open", denied)
				}
				close(probeRelease)
				if err = awaitCircuitProbe(t, probeDone); err != nil {
					t.Fatalf("probe call error = %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 0)
				if err = h.sendSuccess(); err != nil {
					t.Fatalf("closing success = %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
			})
		}
	}
}

//nolint:gocognit // The stale cooldown test coordinates the blocked call, 429 and denial paths.
func TestCircuitStaleSuccessDoesNotClearCooldown(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			h := newCircuitHarness(t, kind)
			started := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			h.sender.onSend = func(ctx context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
				once.Do(func() { close(started) })
				select {
				case <-release:
					return circuitSuccessResult(h.model), nil
				case <-ctx.Done():
					return daemon.ProviderHTTPResult{}, ctx.Err()
				}
			}
			inflight := h.nextCall()
			done := make(chan error, 1)
			go func() {
				_, err := h.broker.Complete(t.Context(), inflight)
				done <- err
			}()
			awaitCircuitSignal(t, "pre-cooldown call did not reach sender", started)
			assertProviderReason(t, h.sendStatus(429, nil, 2*time.Second), leaf.ProviderErrorReason)
			cooldown := h.circuitRow(t, daemon.EventProviderCircuitCooldown)
			assertCircuitRow(t, cooldown, leaf.CircuitStateClosed, leaf.CircuitStateClosed,
				leaf.ProviderErrorReason, 0, circuitEpoch().Add(2*time.Second))
			close(release)
			if err := awaitCircuitProbe(t, done); err != nil {
				t.Fatalf("stale success error = %v", err)
			}
			sends := h.sender.count()
			allowed := h.allowedCount()
			h.clock.Advance(time.Second)
			assertProviderReason(t, h.sendSuccess(), leaf.ProviderRouteCooldown)
			if h.sender.count() != sends || h.allowedCount() != allowed {
				t.Fatalf("stale success cleared cooldown: sends=%d allowed=%d, want %d/%d",
					h.sender.count(), h.allowedCount(), sends, allowed)
			}
			denied := h.deniedReasons(t)
			if !slices.Equal(denied, []leaf.ProviderReason{leaf.ProviderRouteCooldown}) {
				t.Fatalf("denied reasons = %v, want route_cooldown", denied)
			}
			h.clock.Advance(time.Second)
			if err := h.sendSuccess(); err != nil {
				t.Fatalf("call after cooldown = %v", err)
			}
		})
	}
}

func TestCircuitCooldownPreservesFailureCount(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			h := newCircuitHarness(t, kind)
			for range 2 {
				assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
			}
			h.assertNoCircuitRows(t)
			assertProviderReason(t, h.sendStatus(429, nil, 2*time.Second), leaf.ProviderErrorReason)
			cooldown := h.circuitRow(t, daemon.EventProviderCircuitCooldown)
			assertCircuitRow(t, cooldown, leaf.CircuitStateClosed, leaf.CircuitStateClosed,
				leaf.ProviderErrorReason, 2, circuitEpoch().Add(2*time.Second))
			h.clock.Advance(2 * time.Second)
			for range 2 {
				assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
			}
			h.assertCircuitRowCount(t, daemon.EventProviderCircuitOpened, 0)
			assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
			opened := h.circuitRow(t, daemon.EventProviderCircuitOpened)
			assertCircuitRow(t, opened, leaf.CircuitStateClosed, leaf.CircuitStateOpen,
				leaf.ProviderErrorReason, l0.CircuitDefaultFailureThreshold,
				circuitEpoch().Add(2*time.Second).Add(l0.CircuitDefaultResetTimeout))
		})
	}
}

func TestCircuitRowAppendFailureKeepsTerminalAccounting(t *testing.T) {
	t.Parallel()
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		t.Run(string(kind)+"/completed", func(t *testing.T) {
			t.Parallel()
			assertCircuitRowFailureKeepsCompleted(t, kind)
		})
		t.Run(string(kind)+"/outcome unknown", func(t *testing.T) {
			t.Parallel()
			assertCircuitRowFailureKeepsUnknownOutcome(t, kind)
		})
	}
}

func assertCircuitRowFailureKeepsCompleted(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	h.openWithPreDial(t)
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("first half-open success: %v", err)
	}
	intercepted := false
	h.journal.intercept = func(_ int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
		for _, input := range inputs {
			if input.ActionType == daemon.EventProviderCircuitClosed {
				intercepted = true
				return l1.JournalAck{}, errJournalDown
			}
		}
		return ack, nil
	}
	completedBefore := countAction(h.journal.actions(), l0.CompatibleCallCompleted)
	usageBefore := countAction(h.journal.actions(), l0.CompatibleUsageRecorded)
	settledBefore := len(h.journal.ledgerRows(t, daemon.EventProviderCallSettled))
	assertProviderReason(t, h.sendSuccess(), leaf.ProviderAuditUnavailable)
	if !intercepted {
		t.Fatal("circuit closed append was not intercepted")
	}
	actions := h.journal.actions()
	if countAction(actions, l0.CompatibleCallCompleted) != completedBefore+1 ||
		countAction(actions, l0.CompatibleUsageRecorded) != usageBefore+1 {
		t.Fatalf("terminal rows missing after circuit append failure: %v", actions)
	}
	settled := h.journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != settledBefore+1 {
		t.Fatalf("settlement rows = %d, want %d", len(settled), settledBefore+1)
	}
	permits := h.journal.ledgerRows(t, daemon.EventEgressAllowed)
	last := settled[len(settled)-1]
	if last.CallID == "" || last.CallID != permits[len(permits)-1].CallID ||
		last.Outcome != l0.SettlementCharged || last.CostNUSD == nil {
		t.Fatalf("settlement = %+v, want charged settlement for the sent call", last)
	}
}

func assertCircuitRowFailureKeepsUnknownOutcome(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	for range l0.CircuitDefaultFailureThreshold - 1 {
		assertProviderReason(t, h.sendPreDialFailure(), leaf.ProviderErrorReason)
	}
	intercepted := false
	h.journal.intercept = func(_ int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
		for _, input := range inputs {
			if input.ActionType == daemon.EventProviderCircuitOpened {
				intercepted = true
				return l1.JournalAck{}, errJournalDown
			}
		}
		return ack, nil
	}
	failedBefore := countAction(h.journal.actions(), l0.CompatibleCallFailed)
	settledBefore := len(h.journal.ledgerRows(t, daemon.EventProviderCallSettled))
	err := h.sendStatus(500, openRouterErrorBody(500, "down", ""), 0)
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	if !intercepted {
		t.Fatal("circuit opened append was not intercepted")
	}
	actions := h.journal.actions()
	if countAction(actions, l0.CompatibleCallFailed) != failedBefore+1 {
		t.Fatalf("terminal failure row missing after circuit append failure: %v", actions)
	}
	settled := h.journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != settledBefore+1 {
		t.Fatalf("settlement rows = %d, want %d", len(settled), settledBefore+1)
	}
	permits := h.journal.ledgerRows(t, daemon.EventEgressAllowed)
	last := settled[len(settled)-1]
	if last.CallID == "" || last.CallID != permits[len(permits)-1].CallID ||
		last.Outcome == l0.SettlementReleased || last.Outcome == "" {
		t.Fatalf("settlement = %+v, want retained charge for outcome_unknown", last)
	}
}

func TestCircuitRowAppendFailureKeepsRoundTerminalAccounting(t *testing.T) {
	t.Parallel()
	h := newCircuitHarness(t, l0.RouteKindOpenRouter)
	h.openWithPreDial(t)
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	h.sender.onSendRound = func(
		context.Context, broker.EgressPermit,
	) (daemon.ProviderRoundHTTPResult, error) {
		content := "verified round"
		return daemon.ProviderRoundHTTPResult{
			StatusCode: providerTestStatusOK, Stage: daemon.ProviderSendStagePostWrite,
			Result: l0.CompatibleChatToolRoundResult{
				Model: h.model, Content: &content, FinishReason: leaf.ProviderFinishStop,
				Usage: l0.CompatibleChatUsage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18},
			},
		}, nil
	}
	roundCall := func(attemptID, traceID string) daemon.AdmittedRound {
		round := openRouterInternalRound(false)
		round.AttemptID = attemptID
		round.TraceID = traceID
		return round
	}
	if _, err := h.broker.CompleteRound(t.Context(), roundCall("round-1", "round-trace-1")); err != nil {
		t.Fatalf("first half-open round success: %v", err)
	}
	intercepted := false
	h.journal.intercept = func(_ int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
		for _, input := range inputs {
			if input.ActionType == daemon.EventProviderCircuitClosed {
				intercepted = true
				return l1.JournalAck{}, errJournalDown
			}
		}
		return ack, nil
	}
	completedBefore := countAction(h.journal.actions(), l0.CompatibleCallCompleted)
	usageBefore := countAction(h.journal.actions(), l0.CompatibleUsageRecorded)
	settledBefore := len(h.journal.ledgerRows(t, daemon.EventProviderCallSettled))
	_, err := h.broker.CompleteRound(t.Context(), roundCall("round-2", "round-trace-2"))
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	if !intercepted {
		t.Fatal("round circuit closed append was not intercepted")
	}
	actions := h.journal.actions()
	if countAction(actions, l0.CompatibleCallCompleted) != completedBefore+1 ||
		countAction(actions, l0.CompatibleUsageRecorded) != usageBefore+1 {
		t.Fatalf("round terminal rows missing after circuit append failure: %v", actions)
	}
	settled := h.journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != settledBefore+1 {
		t.Fatalf("round settlement rows = %d, want %d", len(settled), settledBefore+1)
	}
	last := settled[len(settled)-1]
	permits := h.journal.ledgerRows(t, daemon.EventEgressAllowed)
	if last.CallID == "" || last.CallID != permits[len(permits)-1].CallID ||
		last.Outcome != l0.SettlementCharged || last.CostNUSD == nil {
		t.Fatalf("round settlement = %+v, want charged settlement for the sent round", last)
	}
}

// TestInputTokenLimitReleasesHalfOpenProbe refuses the half-open probe for its size. The refusal must write no
// permit and must free the probe for the next round.
func TestInputTokenLimitReleasesHalfOpenProbe(t *testing.T) {
	t.Parallel()
	h := newCircuitHarness(t, l0.RouteKindOpenRouter)
	h.openWithPreDial(t)
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
	h.sender.onSendRound = func(
		context.Context, broker.EgressPermit,
	) (daemon.ProviderRoundHTTPResult, error) {
		content := "verified round"
		return daemon.ProviderRoundHTTPResult{
			StatusCode: providerTestStatusOK, Stage: daemon.ProviderSendStagePostWrite,
			Result: l0.CompatibleChatToolRoundResult{
				Model: h.model, Content: &content, FinishReason: leaf.ProviderFinishStop,
			},
		}, nil
	}
	counts := func() [4]int {
		actions := h.journal.actions()
		return [4]int{
			h.allowedCount(), countAction(actions, l0.CompatibleCallStarted),
			countAction(actions, daemon.EventProviderCallSettled), h.sender.count(),
		}
	}
	before := counts()
	round := openRouterInternalRound(false)
	round.InputTokenLimit = 1
	_, err := h.broker.CompleteRound(t.Context(), round)
	assertProviderReason(t, err, leaf.ProviderContextBudgetExceeded)
	h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, 1)
	if after := counts(); after != before {
		t.Fatalf("permits, started calls, settlements and sends = %v, want %v", after, before)
	}
	round.InputTokenLimit = 0
	if _, err = h.broker.CompleteRound(t.Context(), round); err != nil {
		t.Fatalf("probe after the refused round: %v", err)
	}
}

//nolint:gocognit // The journal failure tests check three failure modes and probe release together.
func TestCircuitHalfOpenRowJournalFailureReleasesProbe(t *testing.T) {
	t.Parallel()
	failures := []struct {
		name     string
		arm      func(h *circuitHarness)
		wantRows int
	}{
		{
			name: "new journal input error",
			arm: func(h *circuitHarness) {
				h.failNewID.Store(true)
			},
		},
		{
			name: "append error",
			arm: func(h *circuitHarness) {
				h.journal.intercept = func(
					_ int, inputs []l1.JournalInput, ack l1.JournalAck,
				) (l1.JournalAck, error) {
					for _, input := range inputs {
						if input.ActionType == daemon.EventProviderCircuitHalfOpened {
							return l1.JournalAck{}, errJournalDown
						}
					}
					return ack, nil
				}
			},
		},
		{
			name: "bad ack",
			arm: func(h *circuitHarness) {
				h.journal.intercept = func(
					_ int, inputs []l1.JournalInput, ack l1.JournalAck,
				) (l1.JournalAck, error) {
					for _, input := range inputs {
						if input.ActionType == daemon.EventProviderCircuitHalfOpened {
							ack.Rows = 2
						}
					}
					return ack, nil
				}
			},
			wantRows: 1,
		},
	}
	for _, kind := range []l0.RouteKind{l0.RouteKindCompatibleChat, l0.RouteKindOpenRouter} {
		for _, failure := range failures {
			t.Run(string(kind)+"/"+failure.name, func(t *testing.T) {
				t.Parallel()
				h := newCircuitHarness(t, kind)
				h.openWithPreDial(t)
				h.clock.Advance(l0.CircuitDefaultResetTimeout)
				failure.arm(h)
				assertProviderReason(t, h.sendSuccess(), leaf.ProviderAuditUnavailable)
				if h.sender.count() != l0.CircuitDefaultFailureThreshold ||
					h.allowedCount() != l0.CircuitDefaultFailureThreshold {
					t.Fatalf("failed half-open claim sent %d requests and %d permits, want %d and %d",
						h.sender.count(), h.allowedCount(),
						l0.CircuitDefaultFailureThreshold, l0.CircuitDefaultFailureThreshold)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, failure.wantRows)
				h.failNewID.Store(false)
				h.journal.intercept = nil
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("probe after released claim: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitHalfOpened, failure.wantRows)
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 0)
				if err := h.sendSuccess(); err != nil {
					t.Fatalf("closing success: %v", err)
				}
				h.assertCircuitRowCount(t, daemon.EventProviderCircuitClosed, 1)
			})
		}
	}
}

func runCircuitClosedCooldownScenario(t *testing.T, kind l0.RouteKind) {
	t.Helper()
	h := newCircuitHarness(t, kind)
	assertProviderReason(t, h.sendStatus(429, nil, 10*time.Second), leaf.ProviderErrorReason)
	cooldown := h.circuitRow(t, daemon.EventProviderCircuitCooldown)
	assertCircuitRow(t, cooldown, leaf.CircuitStateClosed, leaf.CircuitStateClosed,
		leaf.ProviderErrorReason, 0, circuitEpoch().Add(3*time.Second))
	if cooldown.RetryAfterMs != 3000 {
		t.Fatalf("cooldown retry_after_ms = %d, want 3000", cooldown.RetryAfterMs)
	}
	h.clock.Advance(2 * time.Second)
	assertProviderReason(t, h.sendSuccess(), leaf.ProviderRouteCooldown)
	if h.sender.count() != 1 {
		t.Fatalf("cooldown denial sent requests: %d", h.sender.count())
	}
	h.clock.Advance(time.Second)
	if err := h.sendSuccess(); err != nil {
		t.Fatalf("call after cooldown: %v", err)
	}
}
