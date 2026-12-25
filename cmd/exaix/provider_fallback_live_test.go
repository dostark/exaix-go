//go:build linux

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
)

const liveProviderKeysEnv = "EXA_LIVE_PROVIDER_KEYS"

// TestLiveFallbackToOpenRouter is the owner-gated paid receipt for the named-model fallback route.
// It needs EXA_LIVE_PROVIDER_KEYS=1 and OPENROUTER_API_KEY in the test environment.
//
//nolint:gocyclo // The live receipt checks permits, fallback rows, usage and secret absence together.
func TestLiveFallbackToOpenRouter(t *testing.T) {
	if os.Getenv(liveProviderKeysEnv) != "1" {
		t.Skip("set EXA_LIVE_PROVIDER_KEYS=1 and OPENROUTER_API_KEY to run the paid fallback receipt")
	}
	key := os.Getenv(credential.EnvOpenRouterAPIKey)
	if key == "" {
		t.Fatalf("%s is unset", credential.EnvOpenRouterAPIKey)
	}
	unsetSelectionEnv(t)
	unsetCredentialEnv(t, credential.EnvDeepSeekAPIKey)
	spec := defaultBuiltFallbackConfig()
	spec.DeepSeekMaxTokens = 64
	spec.OpenRouterMaxTokens = 64
	spec.MaxCostPerDay = 0.05
	spec.MaxAttempts = 2
	spec.DeepSeekAttempts = 1
	spec.OpenRouterAttempts = 1
	run := openBuiltProvider(t, builtFallbackConfigRaw(spec), egress.SenderOptions{}, builtFixedClock)
	result, err := completeBuiltCall(
		t, run, "live-fallback", "live-fallback-trace",
		leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskComplete,
	)
	if err != nil || result.Content == "" {
		t.Fatalf("live fallback result = %+v, %v", result, err)
	}
	rows := run.rows(t)
	permits := builtPermitPayloads(t, rows)
	if len(permits) != 2 || permits[0].ProviderID != builtDeepSeekProviderID ||
		permits[1].ProviderID != builtOpenRouterProvider ||
		permits[0].Ordinal != 1 || permits[1].Ordinal != 2 {
		t.Fatalf("live permits = %+v", permits)
	}
	attempts := builtFallbackAttempts(t, rows)
	if len(attempts) != 1 || attempts[0].To != builtOpenRouterProvider ||
		attempts[0].Reason == "" {
		t.Fatalf("live fallback attempts = %+v", attempts)
	}
	usage := run.usage(t)
	if usage.ChargedNUSD <= 0 {
		t.Fatalf("live ledger usage = %+v, want a charged fallback call", usage)
	}
	for _, row := range rows {
		if strings.Contains(row.Payload, key) {
			t.Fatalf("provider key appeared in %s row", row.ActionType)
		}
	}
	if strings.Contains(run.logs.String(), key) {
		t.Fatal("provider key appeared in logs")
	}
	t.Logf(
		"receipt: routes=%s->%s refusal=%s permits=%d,%d outcome=%q charged_nusd=%d unknown_calls=%d",
		builtDeepSeekProviderID, builtOpenRouterProvider, attempts[0].Reason,
		permits[0].Ordinal, permits[1].Ordinal, result.Content, usage.ChargedNUSD, usage.UnknownCalls,
	)
}
