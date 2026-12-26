//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
)

const (
	liveProviderKeysEnv    = "EXA_LIVE_PROVIDER_KEYS"
	liveCredentialRedacted = "[redacted]"
)

// liveResultText formats a provider result and error for test output. A fixed marker replaces the
// credential value, because provider text can repeat it.
func liveResultText(result attempt.ProviderCompletion, err error, secret string) string {
	return strings.ReplaceAll(fmt.Sprintf("%+v, %v", result, err), secret, liveCredentialRedacted)
}

// TestLiveFallbackFailureTextHidesSecret needs no provider key and sends no request.
func TestLiveFallbackFailureTextHidesSecret(t *testing.T) {
	t.Parallel()
	result := attempt.ProviderCompletion{
		Model: "model " + builtTestSecret, Content: "content " + builtTestSecret, FinishReason: "stop",
	}
	text := liveResultText(result, errors.New("refused "+builtTestSecret), builtTestSecret)
	if strings.Contains(text, builtTestSecret) || strings.Count(text, liveCredentialRedacted) != 3 {
		t.Fatal("the failure text does not replace each credential value with the marker")
	}
	for _, kept := range []string{"content ", "stop", "refused "} {
		if !strings.Contains(text, kept) {
			t.Errorf("the failure text dropped %q", kept)
		}
	}
}

// TestLiveFallbackToOpenRouter is the owner-gated paid receipt for the named-model fallback route.
// It needs EXA_LIVE_PROVIDER_KEYS=1 and OPENROUTER_API_KEY in the test environment.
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
		t.Fatalf("live fallback result = %s", liveResultText(result, err, key))
	}
	rows := run.rows(t)
	if leak := builtSecretLeak(rows, run.logs.String(), key); leak != "" {
		t.Fatalf("provider key appeared in %s", leak)
	}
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
	t.Logf(
		"receipt: routes=%s->%s refusal=%s permits=%d,%d outcome=%s charged_nusd=%d unknown_calls=%d",
		builtDeepSeekProviderID, builtOpenRouterProvider, attempts[0].Reason,
		permits[0].Ordinal, permits[1].Ordinal, liveResultText(result, err, key), usage.ChargedNUSD, usage.UnknownCalls,
	)
}
