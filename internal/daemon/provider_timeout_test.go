package daemon_test

import (
	"context"
	"math"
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
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	timeoutHopModel       = "deepseek-v4-pro"
	timeoutPrimaryTarget  = "[models.deepseek]\n"
	timeoutHopTarget      = "[models.pro]\n"
	timeoutActiveChain    = `default_model = "balanced"`
	timeoutNamedModelOnly = `default_model = "deepseek"`
)

// compatibleChainConfigRaw is a chain of two compatible routes with three sends for each call.
func compatibleChainConfigRaw(extra string) string {
	raw := strings.Replace(deepSeekOpenRouterConfigRaw(3, ""),
		`balanced = ["deepseek", "openrouter"]`, `balanced = ["deepseek", "pro"]`, 1)
	return raw + `
[models.pro]
provider = "openai-chat"
model = "deepseek-v4-pro"
max_tokens = 50000

[models.pro.compatible]
profile = "deepseek"
model = "deepseek-v4-pro"
` + extra
}

// sendLimit is the model of one send and the time from the call start to its context deadline.
type sendLimit struct {
	model string
	limit time.Duration
}

// observeSendLimits runs one call whose sends all fail before a write. The clock of a synctest
// bubble starts at bubbleStart and does not move here, so each limit is exact.
func observeSendLimits(
	t *testing.T, raw string, run func(ctx context.Context, provider daemon.ProviderBroker) error,
) []sendLimit {
	t.Helper()
	bubbleStart := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	var sends []sendLimit
	synctest.Test(t, func(t *testing.T) {
		record := func(ctx context.Context, permit broker.EgressPermit) {
			deadline, _ := ctx.Deadline()
			sends = append(sends, sendLimit{model: permit.Route().Model, limit: deadline.Sub(bubbleStart)})
		}
		h := newBubbleHarness(t, decodeFallbackConfig(t, raw), &fakeProviderSender{
			onSend: func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
				record(ctx, permit)
				return daemon.ProviderHTTPResult{}, preSendDialError()
			},
			onSendRound: func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderRoundHTTPResult, error) {
				record(ctx, permit)
				return daemon.ProviderRoundHTTPResult{}, preSendDialError()
			},
		}, (&recordedWait{}).wait)
		assertProviderReason(t, run(t.Context(), h.broker), leaf.ProviderErrorReason)
	})
	return sends
}

func completeForTimeout(ctx context.Context, provider daemon.ProviderBroker) error {
	_, err := provider.Complete(ctx, fallbackCall(1))
	return err
}

func roundForTimeout(ctx context.Context, provider daemon.ProviderBroker) error {
	_, err := provider.CompleteRound(ctx, daemon.AdmittedRound{
		AttemptID: "round-timeout", TraceID: "round-timeout-trace", Mode: attempt.WorkerModeSandboxed,
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
		Request: l0.ProviderRoundRequest{Prompt: "plan the work"},
	})
	return err
}

type namedTimeoutCase struct {
	name string
	raw  string
	// primary and hop are the expected limits of a send to each route.
	primary, hop time.Duration
}

func namedTimeoutCases() []namedTimeoutCase {
	withTargets := func(primary, hop, extra string) string {
		raw := compatibleChainConfigRaw(extra)
		raw = strings.Replace(raw, timeoutPrimaryTarget, timeoutPrimaryTarget+"timeout_ms = "+primary+"\n", 1)
		return strings.Replace(raw, timeoutHopTarget, timeoutHopTarget+"timeout_ms = "+hop+"\n", 1)
	}
	const smallAI = "\n[ai]\nprovider = \"openai-chat\"\ntimeout_ms = 2000\n"
	perRequest := func(raw string) string {
		return strings.Replace(raw, "[ai_retry]\n", "[ai_retry]\ntimeout_per_request_ms = 4000\n", 1)
	}
	return []namedTimeoutCase{
		{
			name: "each route uses its target value", raw: withTargets("5000", "7000", ""),
			primary: 5 * time.Second, hop: 7 * time.Second,
		},
		{
			name: "target value replaces a smaller ai value", raw: withTargets("5000", "7000", smallAI),
			primary: 5 * time.Second, hop: 7 * time.Second,
		},
		{
			name: "one target value does not reach the other route",
			raw: strings.Replace(compatibleChainConfigRaw(smallAI),
				timeoutPrimaryTarget, timeoutPrimaryTarget+"timeout_ms = 5000\n", 1),
			primary: 5 * time.Second, hop: 2 * time.Second,
		},
		{
			name: "per-request retry limit stays", raw: perRequest(withTargets("5000", "3000", "")),
			primary: 4 * time.Second, hop: 3 * time.Second,
		},
		{
			name:    "provider timeout limit stays",
			raw:     withTargets("5000", "7000", "\n[ai_timeout.providers]\nopenai-chat = 3000\n"),
			primary: 3 * time.Second, hop: 3 * time.Second,
		},
		{
			name: "default timeout limit stays", raw: withTargets("90000", "400000", ""),
			primary: schemas.DefaultAITimeoutMs * time.Millisecond,
			hop:     schemas.DefaultAITimeoutMs * time.Millisecond,
		},
		{
			name: "value below one millisecond keeps the ai value", raw: withTargets("0.5", "0.5", smallAI),
			primary: 2 * time.Second, hop: 2 * time.Second,
		},
		{
			name: "unset value keeps the ai value", raw: compatibleChainConfigRaw(smallAI),
			primary: 2 * time.Second, hop: 2 * time.Second,
		},
		{
			name: "unset value keeps the default", raw: compatibleChainConfigRaw(""),
			primary: schemas.DefaultAITimeoutMs * time.Millisecond,
			hop:     schemas.DefaultAITimeoutMs * time.Millisecond,
		},
	}
}

func TestCompatibleNamedModelTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range namedTimeoutCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			primary := sendLimit{model: budgetDeepSeekModel, limit: tc.primary}
			hop := sendLimit{model: timeoutHopModel, limit: tc.hop}
			noChain := strings.Replace(tc.raw, timeoutActiveChain, timeoutNamedModelOnly, 1)
			for _, mode := range []struct {
				name string
				raw  string
				run  func(ctx context.Context, provider daemon.ProviderBroker) error
				want []sendLimit
			}{
				{"primary, retry and hop", tc.raw, completeForTimeout, []sendLimit{primary, primary, hop}},
				{"no active chain", noChain, completeForTimeout, []sendLimit{primary, primary, primary}},
				{"tool round", tc.raw, roundForTimeout, []sendLimit{primary, primary, primary}},
			} {
				if got := observeSendLimits(t, mode.raw, mode.run); !slices.Equal(got, mode.want) {
					t.Errorf("%s: sends = %v, want %v", mode.name, got, mode.want)
				}
			}
		})
	}

	// The config decoder refuses these values, so this case calls the resolver.
	t.Run("null and invalid values keep the ai value", func(t *testing.T) {
		t.Parallel()
		cfg := schemas.Config{AI: &schemas.AiConfig{TimeoutMs: schemas.Set(2000.0)}}
		for name, value := range map[string]schemas.Field[float64]{
			"null": schemas.Null[float64](), "zero": schemas.Set(0.0), "negative": schemas.Set(-1.0),
			"NaN": schemas.Set(math.NaN()), "infinite": schemas.Set(math.Inf(1)),
		} {
			got := daemon.ResolveProviderRequestTimeoutFor(
				cfg, l0.RouteTarget{TimeoutMs: value}, leaf.ProviderOpenAIChat,
			)
			if got != 2*time.Second {
				t.Errorf("%s target value gives %s, want 2s", name, got)
			}
		}
	})
}
