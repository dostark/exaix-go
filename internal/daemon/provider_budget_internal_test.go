package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func settlementTestBroker() *providerBroker {
	rowID := 0
	return &providerBroker{cfg: ProviderConfig{
		NewID: func() (string, error) {
			rowID++
			return fmt.Sprintf("settlement-row-%d", rowID), nil
		},
		Clock: func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
	}}
}

// TestSettlementClaimWritesOneSettledRow checks that one reservation yields one settlement row when settled twice.
func TestSettlementClaimWritesOneSettledRow(t *testing.T) {
	t.Parallel()
	const (
		callID   = "call-1"
		reserved = int64(50_000)
	)
	owner := &providerAdmission{}
	reservation := &providerReservation{
		owner: owner, id: callID,
		day:           &providerDay{date: "2026-12-08", open: map[string]int64{callID: reserved}},
		destinationID: "openrouter", estimate: l0.Admission{EstimatedNUSD: reserved},
	}
	broker := settlementTestBroker()
	call := AdmittedCompletion{AttemptID: "attempt-1", TraceID: "trace-1"}
	run := providerDispatch{
		route:       l0.CompatibleRoute{ProviderID: "openrouter-openai/gpt-4o-mini", Model: "openai/gpt-4o-mini"},
		reservation: reservation,
	}
	costNUSD, reservedNUSD := reserved, reserved
	settlement := callSettlement{
		Outcome: l0.SettlementCharged, CostNUSD: &costNUSD,
		CostStatus: l0.UsageCostSourceProviderReported, CostSource: l0.UsageCostSourceProviderReported,
		ReservedNUSD: &reservedNUSD,
	}
	first, err := broker.withSettlement(
		call, run, []l1.JournalInput{{ID: "terminal-1", ActionType: l0.CompatibleCallCompleted}}, settlement,
	)
	if err != nil {
		t.Fatalf("first withSettlement: %v", err)
	}
	second, err := broker.withSettlement(
		call, run, []l1.JournalInput{{ID: "terminal-2", ActionType: l0.CompatibleCallCompleted}}, settlement,
	)
	if err != nil {
		t.Fatalf("second withSettlement: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("first batch rows = %d, want terminal plus settlement", len(first))
	}
	if len(second) != 1 || second[0].ID != "terminal-2" {
		t.Fatalf("second batch = %+v, want unchanged terminal row", second)
	}
	payload := settledPayloadFromBatch(t, first)
	assertChargedSettlement(t, payload, callID, reserved)
	if _, claimed, err := reservation.claimValidatedSettlement(settlement); err != nil || claimed {
		t.Fatalf("settled reservation claimValidatedSettlement = (%v, %v), want (false, nil)", claimed, err)
	}
}

func settledPayloadFromBatch(t *testing.T, inputs []l1.JournalInput) callSettledPayload {
	t.Helper()
	settled := 0
	var payload callSettledPayload
	for _, input := range inputs {
		if input.ActionType != EventProviderCallSettled {
			continue
		}
		settled++
		if input.ID != "settlement-row-1" {
			t.Fatalf("settlement row ID = %q, want settlement-row-1", input.ID)
		}
		if err := json.Unmarshal(input.Payload, &payload); err != nil {
			t.Fatalf("decode settlement payload: %v", err)
		}
	}
	if settled != 1 {
		t.Fatalf("settlement rows = %d, want 1", settled)
	}
	return payload
}

func assertChargedSettlement(t *testing.T, payload callSettledPayload, callID string, reserved int64) {
	t.Helper()
	if payload.CallID != callID || payload.Outcome != l0.SettlementCharged ||
		payload.DestinationID != "openrouter" || payload.BudgetDay != "2026-12-08" {
		t.Fatalf("settlement identity/outcome = %+v, want charged call %q", payload, callID)
	}
	if payload.CostNUSD == nil || *payload.CostNUSD != reserved ||
		payload.ReservedNUSD == nil || *payload.ReservedNUSD != reserved {
		t.Fatalf("settlement amounts = %+v, want cost and reserved %d", payload, reserved)
	}
	if payload.CostStatus != l0.UsageCostSourceProviderReported ||
		payload.CostSource != l0.UsageCostSourceProviderReported {
		t.Fatalf("settlement source/status = %q/%q, want provider_reported",
			payload.CostSource, payload.CostStatus)
	}
}

// TestSettlementClaimRejectsMissingReservation checks nil or unidentified reservations and nil owners.
func TestSettlementClaimRejectsMissingReservation(t *testing.T) {
	t.Parallel()
	broker := settlementTestBroker()
	call := AdmittedCompletion{AttemptID: "attempt-1", TraceID: "trace-1"}
	cost, reserved := int64(50_000), int64(50_000)
	settlement := callSettlement{
		Outcome: l0.SettlementCharged, CostNUSD: &cost,
		CostStatus: l0.UsageCostSourceEstimated, CostSource: l0.UsageCostSourceEstimated,
		ReservedNUSD: &reserved,
	}
	inputs := []l1.JournalInput{{ID: "terminal-1", ActionType: l0.CompatibleCallCompleted}}
	for name, run := range map[string]providerDispatch{
		"nil reservation": {route: l0.CompatibleRoute{ProviderID: "openrouter-model"}},
		"empty reservation id": {
			route: l0.CompatibleRoute{ProviderID: "openrouter-model"},
			reservation: &providerReservation{
				owner: &providerAdmission{}, day: &providerDay{date: "2026-12-08"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := broker.withSettlement(call, run, inputs, settlement)
			if err != nil {
				t.Fatalf("withSettlement: %v", err)
			}
			if len(got) != len(inputs) || got[0].ID != inputs[0].ID {
				t.Fatalf("batch = %+v, want unchanged", got)
			}
		})
	}
	var nilReservation *providerReservation
	if _, claimed, err := nilReservation.claimValidatedSettlement(settlement); err != nil || claimed {
		t.Fatalf("nil reservation claimValidatedSettlement = (%v, %v), want (false, nil)", claimed, err)
	}
	ownerless := &providerReservation{id: "call-1"}
	if _, claimed, err := ownerless.claimValidatedSettlement(settlement); err != nil || claimed {
		t.Fatalf("ownerless reservation claimValidatedSettlement = (%v, %v), want (false, nil)", claimed, err)
	}
}

// TestReservationFinishIsIdempotent checks repeated finish calls do not double-release or overwrite settle.
func TestReservationFinishIsIdempotent(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	owner := &providerAdmission{
		limits:  l0.RateLimits{Enabled: true, CallsPerMinute: 1, TokensPerHour: 1000},
		windows: l0.NewRateWindows(now),
	}
	est := l0.Admission{EstimatedTokens: 500, EstimatedNUSD: 100}
	if reason := owner.windows.Admit(now, owner.limits, &est); reason != "" {
		t.Fatalf("Admit: %s", reason)
	}
	day := &providerDay{date: "2026-12-08", open: map[string]int64{"call-1": 100}}
	reservation := &providerReservation{owner: owner, estimate: est, day: day, id: "call-1"}
	reservation.settle()
	reservation.release()
	if len(day.open) != 0 {
		t.Fatalf("open reservations = %+v, want empty", day.open)
	}
	if reason := owner.windows.CheckCalls(now, owner.limits); reason != "calls_per_minute_exceeded" {
		t.Fatalf("second release undid settled call window: CheckCalls = %q", reason)
	}
	var nilReservation *providerReservation
	nilReservation.release()
	nilReservation.settle()
}

type emptyLedger struct{}

func (emptyLedger) DailyUsage(context.Context, string, time.Time, time.Time) (l0.DailyUsage, error) {
	return l0.DailyUsage{}, nil
}

const (
	capDeepSeek   = "deepseek"
	capOpenRouter = "openrouter"
)

// destinationCapBroker admits paid calls under a global cap and one cap for each of the two destinations.
func destinationCapBroker(now *time.Time, globalNUSD, destinationNUSD int64) *providerBroker {
	usd := func(nusd int64) float64 { return float64(nusd) / nanoUSDPerUSD }
	rowID := 0
	return &providerBroker{
		cfg: ProviderConfig{
			NewID: func() (string, error) {
				rowID++
				return fmt.Sprintf("call-%d", rowID), nil
			},
			Clock: func() time.Time { return *now },
			Usage: emptyLedger{}.DailyUsage,
		},
		admission: &providerAdmission{
			limits:  l0.RateLimits{CostPerDay: usd(globalNUSD)},
			windows: l0.NewRateWindows(*now),
			destinationCaps: map[string]float64{
				capDeepSeek: usd(destinationNUSD), capOpenRouter: usd(destinationNUSD),
			},
		},
	}
}

func reserveFor(
	t *testing.T, b *providerBroker, destinationID string, nusd int64,
) (*providerReservation, leaf.ProviderReason) {
	t.Helper()
	return b.reserveAdmission(t.Context(), admissionTarget{
		profile: schemas.CompatibleProfileOpenRouter, destinationID: destinationID,
	}, l0.Admission{EstimatedNUSD: nusd}, true)
}

func holdFor(t *testing.T, b *providerBroker, destinationID string, nusd int64) *providerReservation {
	t.Helper()
	reservation, reason := reserveFor(t, b, destinationID, nusd)
	if reason != "" {
		t.Fatalf("reserve %d for %q = %s, want admission", nusd, destinationID, reason)
	}
	return reservation
}

func assertReserveReason(
	t *testing.T, b *providerBroker, destinationID string, nusd int64, want leaf.ProviderReason,
) {
	t.Helper()
	reservation, reason := reserveFor(t, b, destinationID, nusd)
	if reason != want {
		t.Fatalf("reserve %d for %q = %q, want %q", nusd, destinationID, reason, want)
	}
	reservation.release()
}

// TestOpenReservationsCountAgainstCaps checks which running calls use each daily cap. Each case has one
// amount that fits exactly and one that is 1 nano-USD too large.
func TestOpenReservationsCountAgainstCaps(t *testing.T) {
	t.Parallel()
	type hold struct {
		destination string
		nusd        int64
	}
	const roomy = 10_000
	cases := []struct {
		name                string
		global, destination int64
		held                []hold
		target              string
		fits                int64
		refusal             leaf.ProviderReason
	}{
		{
			"other destination", roomy, 1000,
			[]hold{{capDeepSeek, 900}},
			capOpenRouter, 1000,
			leaf.ProviderDestinationBudgetExceeded,
		},
		{
			"same destination", roomy, 1000,
			[]hold{{capDeepSeek, 300}, {capOpenRouter, 900}, {capDeepSeek, 200}},
			capDeepSeek, 500, leaf.ProviderDestinationBudgetExceeded,
		},
		{
			"no destination counts for DeepSeek", roomy, 1000,
			[]hold{{"", 400}},
			capDeepSeek, 600,
			leaf.ProviderDestinationBudgetExceeded,
		},
		{
			"no destination counts for OpenRouter", roomy, 1000,
			[]hold{{"", 400}},
			capOpenRouter, 600,
			leaf.ProviderDestinationBudgetExceeded,
		},
		{
			"global cap counts every call", 1000, 1000,
			[]hold{{capDeepSeek, 300}, {capOpenRouter, 200}, {"", 100}},
			capOpenRouter, 400,
			leaf.ProviderBudgetExceeded,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
			b := destinationCapBroker(&now, tc.global, tc.destination)
			for _, held := range tc.held {
				holdFor(t, b, held.destination, held.nusd)
			}
			assertReserveReason(t, b, tc.target, tc.fits+1, tc.refusal)
			assertReserveReason(t, b, tc.target, tc.fits, "")
		})
	}
}

// TestFinishedReservationFreesItsDestinationCap checks that a finished call frees only its own destination.
func TestFinishedReservationFreesItsDestinationCap(t *testing.T) {
	t.Parallel()
	for name, finish := range map[string]func(*providerReservation){
		"release": (*providerReservation).release, "settle": (*providerReservation).settle,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
			b := destinationCapBroker(&now, 10_000, 1000)
			deepSeek := holdFor(t, b, capDeepSeek, 1000)
			openRouter := holdFor(t, b, capOpenRouter, 1000)
			finish(deepSeek)
			assertReserveReason(t, b, capOpenRouter, 1, leaf.ProviderDestinationBudgetExceeded)
			assertReserveReason(t, b, capDeepSeek, 1000, "")
			finish(openRouter)
			assertReserveReason(t, b, capOpenRouter, 1000, "")
			if day := b.admission.day; len(day.open) != 0 || len(day.destinations) != 0 {
				t.Fatalf("finished calls left open = %v, destinations = %v", day.open, day.destinations)
			}
		})
	}
}

// TestDestinationCapDayRollover checks that a call counts on the day of its admission. A call that ends
// after midnight does not free a reservation of the new day.
func TestDestinationCapDayRollover(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 8, 23, 59, 0, 0, time.UTC)
	b := destinationCapBroker(&now, 10_000, 1000)
	yesterday := holdFor(t, b, capDeepSeek, 1000)
	assertReserveReason(t, b, capDeepSeek, 1, leaf.ProviderDestinationBudgetExceeded)
	now = now.Add(2 * time.Minute)
	today := holdFor(t, b, capDeepSeek, 1000)
	yesterday.settle()
	assertReserveReason(t, b, capDeepSeek, 1, leaf.ProviderDestinationBudgetExceeded)
	assertReserveReason(t, b, capOpenRouter, 1000, "")
	today.release()
	assertReserveReason(t, b, capDeepSeek, 1000, "")
}

// TestConcurrentReservationsShareOneDestinationCap starts callers at the same time under a destination cap
// that has room for one of them.
func TestConcurrentReservationsShareOneDestinationCap(t *testing.T) {
	t.Parallel()
	const callers = 8
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	b := destinationCapBroker(&now, 10_000, 1000)
	start := make(chan struct{})
	reasons := make(chan leaf.ProviderReason, callers)
	for range callers {
		go func() {
			<-start
			_, reason := reserveFor(t, b, capDeepSeek, 501)
			reasons <- reason
		}()
	}
	close(start)
	got := map[leaf.ProviderReason]int{}
	for range callers {
		got[<-reasons]++
	}
	if got[""] != 1 || got[leaf.ProviderDestinationBudgetExceeded] != callers-1 {
		t.Fatalf("reservation results = %v, want one admission and %d refusals", got, callers-1)
	}
}

// TestSendMayHaveStartedFailsClosed checks that only confirmed pre-send policy or dial failures return false.
func TestSendMayHaveStartedFailsClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		statusCode int
		stage      ProviderSendStage
		sendErr    error
		want       bool
	}{
		{"nil error zero status empty stage", 0, "", nil, true},
		{"nil error zero status dial stage", 0, ProviderSendStageDial, nil, true},
		{"nil error ok status", 200, "", nil, true},
		{
			"status code present with dial error", 200, ProviderSendStageDial,
			&ProviderSendError{Stage: ProviderSendStageDial}, true,
		},
		{
			"post-write stage with dial error", 0, ProviderSendStagePostWrite,
			&ProviderSendError{Stage: ProviderSendStageDial}, true,
		},
		{"empty stage on send error", 0, "", &ProviderSendError{}, true},
		{"unknown stage on send error", 0, "", &ProviderSendError{Stage: ProviderSendStage("unknown")}, true},
		{
			"write may have begun on dial error", 0, "",
			&ProviderSendError{Stage: ProviderSendStageDial, WriteMayHaveBegun: true}, true,
		},
		{
			"write may have begun on policy error", 0, "",
			&ProviderSendError{Stage: ProviderSendStagePolicy, WriteMayHaveBegun: true}, true,
		},
		{
			"post-write send error", 0, "",
			&ProviderSendError{Stage: ProviderSendStagePostWrite}, true,
		},
		{"non-ProviderSendError", 0, "", errors.New("transport failed"), true},
		{"confirmed pre-send policy failure", 0, "", &ProviderSendError{Stage: ProviderSendStagePolicy}, false},
		{"confirmed pre-send dial failure", 0, "", &ProviderSendError{Stage: ProviderSendStageDial}, false},
		{
			"confirmed pre-send dial failure with dial stage", 0, ProviderSendStageDial,
			&ProviderSendError{Stage: ProviderSendStageDial}, false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := sendMayHaveStarted(tc.statusCode, tc.stage, tc.sendErr); got != tc.want {
				t.Fatalf("sendMayHaveStarted(%d, %q, %v) = %v, want %v",
					tc.statusCode, tc.stage, tc.sendErr, got, tc.want)
			}
		})
	}
}

// No provider status is retryable without being fallback-eligible today, so this drives the rule directly.
func TestReservesSendForFallbackRequiresEligiblePrimaryFailure(t *testing.T) {
	t.Parallel()
	primary := l0.RouteID{Provider: leaf.ProviderOpenRouter, Model: "primary-model"}
	hop := l0.RouteID{Provider: leaf.ProviderOpenRouter, Model: "hop-model"}
	b := &providerBroker{cfg: ProviderConfig{RoutePlan: l0.ProviderRoutePlan{Chain: []l0.RouteID{primary, hop}}}}
	decide := func(class l0.OpenRouterFailureClass) retryDecision {
		return retryDecision{Retryable: true, Failure: l0.OpenRouterFailure{Retryable: true, Class: class}}
	}
	cases := []struct {
		name       string
		decision   retryDecision
		remaining  int
		managedHop bool
		want       bool
	}{
		{name: "eligible at the last send", decision: decide(l0.OpenRouterFailureCooldown), remaining: 1, want: true},
		{name: "eligible with two sends left", decision: decide(l0.OpenRouterFailureCooldown), remaining: 2},
		{name: "retryable but not eligible", decision: decide(l0.OpenRouterFailureCountedFailure), remaining: 1},
		{name: "fallback hop", decision: decide(l0.OpenRouterFailureCooldown), remaining: 1, managedHop: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run := providerDispatch{
				route:      l0.CompatibleRoute{Kind: l0.RouteKindOpenRouter, Model: primary.Model},
				budget:     &logicalAttemptBudget{remaining: tc.remaining},
				managedHop: tc.managedHop,
			}
			if got := b.reservesSendForFallback(AdmittedCompletion{}, run, tc.decision, nil); got != tc.want {
				t.Fatalf("reservesSendForFallback = %t, want %t", got, tc.want)
			}
		})
	}
}
