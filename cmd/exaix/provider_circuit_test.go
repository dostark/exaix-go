//go:build linux

package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

type builtCircuitTransitionPayload struct {
	AttemptID     string              `json:"attempt_id"`
	TraceID       string              `json:"trace_id"`
	DestinationID string              `json:"destination_id"`
	ProviderID    string              `json:"provider_id"`
	Model         string              `json:"model"`
	FromState     leaf.CircuitState   `json:"from_state"`
	ToState       leaf.CircuitState   `json:"to_state"`
	Cause         leaf.ProviderReason `json:"cause"`
	FailureCount  int                 `json:"failure_count"`
	OpenUntil     time.Time           `json:"open_until"`
}

func builtCircuitTransitions(
	t *testing.T, rows []journalstore.ActivityRow, action string,
) []builtCircuitTransitionPayload {
	t.Helper()
	matched := rowsWithAction(rows, action)
	out := make([]builtCircuitTransitionPayload, 0, len(matched))
	for _, row := range matched {
		out = append(out, decodePricedPayload[builtCircuitTransitionPayload](t, row.Payload))
	}
	return out
}

func TestBuiltBinaryCircuitOpensAndRefusesBeforeSend(t *testing.T) {
	t.Run("five compatible failures open circuit and direct calls refuse before send",
		assertBuiltDirectCircuitOpens)
	t.Run("open fallback hop skips with fallback_circuit_open and zero permits",
		assertBuiltFallbackCircuitOpens)
}

//nolint:gocognit,gocyclo // The direct circuit test checks five failures, the opened row and two refusals.
func assertBuiltDirectCircuitOpens(t *testing.T) {
	t.Helper()
	spec := defaultBuiltFallbackConfig()
	spec.DefaultModel = "deepseek"
	spec.FallbackEnabled = false
	cost := builtOpenRouterCostUSD
	mux, run := setupBuiltFallback(t, spec,
		func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusInternalServerError} },
		func(int, []byte) builtTLSReply {
			return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
		})
	for index := range l0.CircuitDefaultFailureThreshold {
		_, err := completeBuiltCall(
			t, run, fmt.Sprintf("direct-circuit-fail-%d", index),
			fmt.Sprintf("direct-circuit-fail-trace-%d", index),
			leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskComplete,
		)
		if budgetReason(err) != leaf.ProviderOutcomeUnknown {
			t.Fatalf("failure %d error = %v, want outcome_unknown", index+1, err)
		}
	}
	if mux.deepSeek.count() != l0.CircuitDefaultFailureThreshold || mux.openRouter.count() != 0 {
		t.Fatalf("sends deepseek=%d openrouter=%d, want %d and 0",
			mux.deepSeek.count(), mux.openRouter.count(), l0.CircuitDefaultFailureThreshold)
	}
	rows := run.rows(t)
	opened := builtCircuitTransitions(t, rows, daemon.EventProviderCircuitOpened)
	if len(opened) != 1 {
		t.Fatalf("opened circuit rows = %+v, want one", opened)
	}
	transition := opened[0]
	if transition.DestinationID != "deepseek" || transition.ProviderID != builtDeepSeekProviderID ||
		transition.Model != builtDeepSeekModel || transition.FromState != leaf.CircuitStateClosed ||
		transition.ToState != leaf.CircuitStateOpen || transition.Cause != leaf.ProviderOutcomeUnknown ||
		transition.FailureCount != l0.CircuitDefaultFailureThreshold ||
		!transition.OpenUntil.Equal(builtFixedClock.Add(l0.CircuitDefaultResetTimeout)) {
		t.Fatalf("circuit opened row = %+v", transition)
	}
	allowed := builtPermitPayloads(t, rows)
	if len(allowed) != l0.CircuitDefaultFailureThreshold {
		t.Fatalf("allowed permits = %d, want %d", len(allowed), l0.CircuitDefaultFailureThreshold)
	}
	for index, attemptID := range []string{"direct-circuit-open-1", "direct-circuit-open-2"} {
		_, err := completeBuiltCall(
			t, run, attemptID, "trace-"+attemptID,
			leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskComplete,
		)
		if budgetReason(err) != leaf.ProviderCircuitOpen {
			t.Fatalf("open call %d error = %v, want circuit_open", index+1, err)
		}
		rows = run.rows(t)
		if got := len(builtPermitPayloads(t, rows)); got != l0.CircuitDefaultFailureThreshold {
			t.Fatalf("open call %d allowed permits = %d, want %d", index+1, got,
				l0.CircuitDefaultFailureThreshold)
		}
		denied := builtEgressPayloads(t, rows, daemon.EventEgressDenied)
		if len(denied) != index+1 {
			t.Fatalf("open call %d denied rows = %d, want %d", index+1, len(denied), index+1)
		}
		for _, row := range denied {
			if row.Reason != leaf.ProviderCircuitOpen || row.ProviderID != builtDeepSeekProviderID ||
				row.DestinationID != "deepseek" {
				t.Fatalf("open call %d denied payload = %+v", index+1, row)
			}
		}
	}
	if mux.deepSeek.count() != l0.CircuitDefaultFailureThreshold || mux.openRouter.count() != 0 {
		t.Fatalf("open calls sent deepseek=%d openrouter=%d",
			mux.deepSeek.count(), mux.openRouter.count())
	}
}

//nolint:gocognit,gocyclo // The fallback circuit test checks five counted failures and the skip call.
func assertBuiltFallbackCircuitOpens(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvOpenRouterAPIKey, builtTestSecret)
	unsetCredentialEnv(t, credential.EnvDeepSeekAPIKey)
	mux := startBuiltTLSMux(t,
		func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusInternalServerError} },
		func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusInternalServerError} })
	run := openBuiltProvider(t, builtFallbackConfigRaw(defaultBuiltFallbackConfig()), mux.opts, builtFixedClock)
	for index := range l0.CircuitDefaultFailureThreshold {
		_, err := completeBuiltCall(
			t, run, fmt.Sprintf("fallback-circuit-fail-%d", index),
			fmt.Sprintf("fallback-circuit-fail-trace-%d", index),
			leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
		)
		if budgetReason(err) != leaf.ProviderOutcomeUnknown {
			t.Fatalf("fallback failure %d error = %v, want outcome_unknown", index+1, err)
		}
	}
	if mux.deepSeek.count() != 0 ||
		mux.openRouter.count() != l0.CircuitDefaultFailureThreshold {
		t.Fatalf("sends deepseek=%d openrouter=%d, want 0 and %d",
			mux.deepSeek.count(), mux.openRouter.count(), l0.CircuitDefaultFailureThreshold)
	}
	rows := run.rows(t)
	opened := builtCircuitTransitions(t, rows, daemon.EventProviderCircuitOpened)
	if len(opened) != 1 {
		t.Fatalf("opened circuit rows = %+v, want one", opened)
	}
	transition := opened[0]
	if transition.DestinationID != "openrouter" || transition.ProviderID != builtOpenRouterProvider ||
		transition.Model != builtOpenRouterModel || transition.FromState != leaf.CircuitStateClosed ||
		transition.ToState != leaf.CircuitStateOpen || transition.Cause != leaf.ProviderOutcomeUnknown ||
		transition.FailureCount != l0.CircuitDefaultFailureThreshold {
		t.Fatalf("openrouter circuit opened row = %+v", transition)
	}
	before := builtPermitPayloads(t, rows)
	if len(before) != 2*l0.CircuitDefaultFailureThreshold ||
		builtProviderPermitCount(before, builtOpenRouterProvider) != l0.CircuitDefaultFailureThreshold {
		t.Fatalf("before skip permits = %+v", before)
	}
	_, err := completeBuiltCall(
		t, run, "fallback-circuit-skip", "trace-fallback-circuit-skip",
		leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
	)
	if budgetReason(err) != leaf.ProviderFallbackCircuitOpen {
		t.Fatalf("open hop error = %v, want fallback_circuit_open", err)
	}
	if mux.deepSeek.count() != 0 ||
		mux.openRouter.count() != l0.CircuitDefaultFailureThreshold {
		t.Fatalf("skip call sent deepseek=%d openrouter=%d",
			mux.deepSeek.count(), mux.openRouter.count())
	}
	rows = run.rows(t)
	after := builtPermitPayloads(t, rows)
	if len(after) != len(before)+1 ||
		builtProviderPermitCount(after, builtOpenRouterProvider) != l0.CircuitDefaultFailureThreshold {
		t.Fatalf("skip permits = %+v, want only the primary permit added", after)
	}
	skips := builtFallbackSkips(t, rows)
	if len(skips) != 1 || skips[0].Reason != leaf.ProviderFallbackCircuitOpen ||
		skips[0].From != builtDeepSeekProviderID || skips[0].To != builtOpenRouterProvider ||
		skips[0].HopIndex != 1 {
		t.Fatalf("fallback circuit skips = %+v", skips)
	}
}

func builtProviderPermitCount(permits []builtPermitPayload, providerID string) int {
	count := 0
	for _, permit := range permits {
		if permit.ProviderID == providerID {
			count++
		}
	}
	return count
}
