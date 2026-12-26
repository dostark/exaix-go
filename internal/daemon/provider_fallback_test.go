package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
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
	"github.com/dostark/exaix-go/internal/schemas"
)

type fallbackHarness struct {
	t       *testing.T
	broker  daemon.ProviderBroker
	journal *providerTestJournal
	sender  *fakeProviderSender
	logs    *logBuffer
	clock   *circuitFakeClock
}

func decodeFallbackConfig(t *testing.T, raw string) schemas.Config {
	t.Helper()
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

func fallbackBrokerConfig(
	t *testing.T, cfg schemas.Config, journal *providerTestJournal,
	sender *fakeProviderSender, logs *logBuffer, clock *circuitFakeClock,
) daemon.ProviderConfig {
	t.Helper()
	base := validProviderConfig(journal, sender, logs)
	base.Config = cfg
	base.Usage = journal.DailyUsage
	base.Clock = clock.Now
	base.Wait = (&recordedWait{}).wait
	base.Jitter = func() float64 { return 0 }
	env := l0.NewSelectionEnv(func(string) (string, bool) { return "", false })
	plan, err := l0.ResolveProviderRoutePlan(cfg, env)
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	base.RoutePlan = plan
	base.Selection = l0.PrimarySelection(plan, cfg.AI, env)
	return base
}

func newFallbackHarness(
	t *testing.T, cfg schemas.Config, sender *fakeProviderSender,
) *fallbackHarness {
	t.Helper()
	return openFallbackHarness(t, cfg, sender, func(*daemon.ProviderConfig) {})
}

// newBubbleHarness gives the broker the clock of the current synctest bubble, so that its clock and the
// context deadlines agree.
func newBubbleHarness(
	t *testing.T, cfg schemas.Config, sender *fakeProviderSender,
	wait func(ctx context.Context, delay time.Duration) error,
) *fallbackHarness {
	t.Helper()
	return openFallbackHarness(t, cfg, sender, func(options *daemon.ProviderConfig) {
		options.Clock, options.Wait = bubbleNow, wait
	})
}

func openFallbackHarness(
	t *testing.T, cfg schemas.Config, sender *fakeProviderSender, adjust func(*daemon.ProviderConfig),
) *fallbackHarness {
	t.Helper()
	journal, logs := &providerTestJournal{}, &logBuffer{}
	clock := newCircuitFakeClock(circuitEpoch())
	options := fallbackBrokerConfig(t, cfg, journal, sender, logs, clock)
	adjust(&options)
	brokerInstance, err := daemon.NewProviderBroker(options)
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}
	return &fallbackHarness{
		t: t, broker: brokerInstance, journal: journal, sender: sender, logs: logs, clock: clock,
	}
}

// productionAttemptCoordinator builds a coordinator with inert worker seams for direct plan tasks.
func productionAttemptCoordinator(t *testing.T, startup daemon.AttemptCoordinatorConfig) *daemon.AttemptCoordinator {
	t.Helper()
	var (
		idMu   sync.Mutex
		nextID int
	)
	startup.Attempts = &daemon.AttemptSeams{
		Runtime: newFakeRuntime(), Assets: fakeAssets{},
		Workspaces: &fakeWorkspaces{report: attempt.StagingReport{OK: true}},
		Channels:   &fakeChannels{},
		NewToken:   func() (string, error) { return attemptToken, nil },
	}
	if startup.Clock == nil {
		startup.Clock = func() time.Time { return time.Unix(10, 0).UTC() }
	}
	if startup.NewID == nil {
		startup.NewID = func() (string, error) {
			idMu.Lock()
			defer idMu.Unlock()
			nextID++
			return fmt.Sprintf("production-row-%d", nextID), nil
		}
	}
	if startup.Logger == nil {
		startup.Logger = slog.New(slog.DiscardHandler)
	}
	coordinator, err := daemon.NewAttemptCoordinator(startup)
	if err != nil {
		t.Fatalf("NewAttemptCoordinator: %v", err)
	}
	return coordinator
}

func deepSeekOpenRouterConfigRaw(attempts int, retryExtra string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["api.deepseek.com", "openrouter.ai"]

[agents]
default_model = "balanced"

[models.deepseek]
provider = "openai-chat"
max_tokens = 50000

[models.deepseek.compatible]
profile = "deepseek"

[models.openrouter]
provider = "openrouter"
model = "openai/gpt-4o-mini"
max_tokens = 50000

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[ai_openrouter.routing.provider]
only = ["openai"]
order = ["openai"]

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["deepseek", "openrouter"]

[ai_retry]
max_attempts = %d
retry_after_max_ms = 3000
%s

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
`, attempts, retryExtra)
}

func defaultDeepSeekOpenRouterConfig(t *testing.T) schemas.Config {
	t.Helper()
	return decodeFallbackConfig(t, deepSeekOpenRouterConfigRaw(3,
		"[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n"))
}

func openRouterTwoHopConfigRaw(attempts int, retryExtra string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["openrouter.ai"]

[agents]
default_model = "balanced"

[models.primary]
provider = "openrouter"
model = "openai/gpt-4o-mini"
max_tokens = 1000

[models.secondary]
provider = "openrouter"
model = "~deepseek/deepseek-flash-latest"
max_tokens = 1000

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[ai_openrouter.routing.provider]
only = ["openai"]
order = ["openai"]

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["primary", "secondary"]

[ai_retry]
max_attempts = %d
retry_after_max_ms = 3000
%s

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
`, attempts, retryExtra)
}

func successHTTPForPermit(permit broker.EgressPermit, content string) daemon.ProviderHTTPResult {
	return daemon.ProviderHTTPResult{
		StatusCode: providerTestStatusOK, Stage: daemon.ProviderSendStagePostWrite,
		Result: l0.CompatibleChatResult{
			Model: permit.Route().Model, Content: content, FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		},
	}
}

func preSendDialError() error {
	return &daemon.ProviderSendError{
		Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
	}
}

func fallbackCall(attemptNumber int) daemon.AdmittedCompletion {
	return daemon.AdmittedCompletion{
		AttemptID: fmt.Sprintf("fallback-attempt-%d", attemptNumber),
		TraceID:   fmt.Sprintf("fallback-trace-%d", attemptNumber),
		Mode:      attempt.WorkerModeSandboxed,
		Prompt:    "summarize fixture",
	}
}

type fallbackRow struct {
	AttemptID   string                `json:"attempt_id"`
	TraceID     string                `json:"trace_id"`
	From        string                `json:"from"`
	To          string                `json:"to"`
	Reason      leaf.ProviderReason   `json:"reason"`
	HopIndex    int                   `json:"hop_index"`
	Ordinal     int                   `json:"ordinal"`
	Restriction leaf.RouteRestriction `json:"restriction"`
}

func readFallbackRows(t *testing.T, journal *providerTestJournal, event string) []fallbackRow {
	t.Helper()
	journal.mu.Lock()
	records := append([]l1.JournalActivity(nil), journal.records...)
	journal.mu.Unlock()
	var rows []fallbackRow
	for _, rec := range records {
		if rec.ActionType != event {
			continue
		}
		var row fallbackRow
		if err := json.Unmarshal([]byte(rec.Payload), &row); err != nil {
			t.Fatalf("decode %s payload: %v", event, err)
		}
		rows = append(rows, row)
	}
	return rows
}

func fallbackLogRecords(t *testing.T, logs *logBuffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if record["msg"] == "provider.fallback" {
			records = append(records, record)
		}
	}
	return records
}

func TestFallbackChainOrderFromDefaultModel(t *testing.T) {
	t.Parallel()
	cfg := defaultDeepSeekOpenRouterConfig(t)
	var order []string
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		model := permit.Route().Model
		order = append(order, model)
		if model == "deepseek-flash" {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}
		return successHTTPForPermit(permit, "fallback ok"), nil
	}}
	h := newFallbackHarness(t, cfg, sender)
	result, err := h.broker.Complete(t.Context(), fallbackCall(1))
	if err != nil || result.Content != "fallback ok" {
		t.Fatalf("Complete = %+v, %v", result, err)
	}
	if !slices.Equal(order, []string{"deepseek-flash", "openai/gpt-4o-mini"}) {
		t.Fatalf("send order = %v, want primary then openrouter", order)
	}
	if sender.count() != 2 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1, 2}) {
		t.Fatalf("sends = %d ordinals = %v", sender.count(), allowedOrdinals(t, h.journal))
	}
	attempted := readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)
	if len(attempted) != 1 || attempted[0].From != "openai-chat-deepseek-flash" ||
		attempted[0].To != "openrouter-openai/gpt-4o-mini" ||
		attempted[0].Reason != leaf.ProviderErrorReason ||
		attempted[0].HopIndex != 1 || attempted[0].Ordinal != 2 {
		t.Fatalf("attempted rows = %+v", attempted)
	}
}

func downgradeConfigRaw(candidateCeiling string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["api.deepseek.com", "api.openai.com"]

[agents]
default_model = "balanced"

[models.primary]
provider = "openai-chat"
max_tokens = 50000

[models.primary.compatible]
profile = "deepseek"

[models.secondary]
provider = "openai-chat"
model = "gpt-6-luna"
max_tokens = 50000

[models.secondary.compatible]
profile = "openai"

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["primary", "secondary"]

[ai_retry]
max_attempts = 3
[ai_retry.providers.openai-chat]
max_attempts = 1
backoff_base_ms = 100

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"

[[security.egress.destinations]]
id = "openai"
origin = "https://api.openai.com"
purposes = ["generation"]
max_classification = %q
`, candidateCeiling)
}

//nolint:gocognit // The downgrade test checks the skipped and equal ceiling hops together.
func TestFallbackSkipsDowngrade(t *testing.T) {
	t.Parallel()

	t.Run("lower ceiling skips with policy downgrade", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, downgradeConfigRaw("internal"))
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "deepseek-flash" {
				return daemon.ProviderHTTPResult{}, preSendDialError()
			}
			return successHTTPForPermit(permit, "unexpected"), nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		call := fallbackCall(1)
		call.Classification = leaf.DataClassificationRestricted
		_, err := h.broker.Complete(t.Context(), call)
		assertProviderReason(t, err, leaf.ProviderFallbackPolicyDowngrade)
		if sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
			t.Fatalf("lower ceiling hop sent %d requests with ordinals %v",
				sender.count(), allowedOrdinals(t, h.journal))
		}
		skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
		if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderFallbackPolicyDowngrade ||
			skipped[0].To != "openai-chat-gpt-6-luna" || skipped[0].HopIndex != 1 {
			t.Fatalf("skipped rows = %+v", skipped)
		}
	})

	t.Run("equal ceiling dispatches", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, downgradeConfigRaw("restricted"))
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "deepseek-flash" {
				return daemon.ProviderHTTPResult{}, preSendDialError()
			}
			return successHTTPForPermit(permit, "equal ceiling ok"), nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		call := fallbackCall(1)
		call.Classification = leaf.DataClassificationRestricted
		result, err := h.broker.Complete(t.Context(), call)
		if err != nil || result.Content != "equal ceiling ok" || sender.count() != 2 {
			t.Fatalf("equal ceiling result = %+v, %v, sends=%d", result, err, sender.count())
		}
		if len(readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)) != 0 {
			t.Fatal("equal ceiling hop wrote a skipped row")
		}
	})
}

func mockFallbackConfigRaw(target string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["api.deepseek.com"]

[agents]
default_model = "balanced"

[models.deepseek]
provider = "openai-chat"
max_tokens = 50000

[models.deepseek.compatible]
profile = "deepseek"

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["deepseek", %q]

[ai_retry]
max_attempts = 3
[ai_retry.providers.openai-chat]
max_attempts = 1
backoff_base_ms = 100

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"
`, target)
}

//nolint:gocognit // The policy test checks plan resolution, skip reason and zero permits for both mock paths.
func TestMockFallbackTargetPolicy(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		target string
	}{
		{name: "explicit mock chain target", target: "mock"},
		{name: "built-in default resolves to mock", target: "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := decodeFallbackConfig(t, mockFallbackConfigRaw(tc.target))
			env := l0.NewSelectionEnv(func(string) (string, bool) { return "", false })
			plan, err := l0.ResolveProviderRoutePlan(cfg, env)
			if err != nil {
				t.Fatalf("ResolveProviderRoutePlan: %v", err)
			}
			if len(plan.Chain) != 2 || plan.Chain[1].Provider != leaf.ProviderMock ||
				plan.Targets[plan.Chain[1]].Provider != leaf.ProviderMock {
				t.Fatalf("route plan = %+v, want a config-valid mock chain target", plan)
			}
			sender := &fakeProviderSender{onSend: func(
				_ context.Context, _ broker.EgressPermit,
			) (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{}, preSendDialError()
			}}
			h := newFallbackHarness(t, cfg, sender)
			_, err = h.broker.Complete(t.Context(), fallbackCall(1))
			assertProviderReason(t, err, leaf.ProviderFallbackUnsupported)
			if sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
				t.Fatalf("mock chain hop sends=%d ordinals=%v, want one primary permit",
					sender.count(), allowedOrdinals(t, h.journal))
			}
			if attempted := readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted); len(attempted) != 0 {
				t.Fatalf("mock chain hop attempted rows = %+v, want none", attempted)
			}
			skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
			if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderFallbackUnsupported ||
				skipped[0].HopIndex != 1 || skipped[0].To != "mock-mock-model" ||
				skipped[0].From != "openai-chat-deepseek-flash" {
				t.Fatalf("skipped rows = %+v, want one fallback_unsupported mock hop", skipped)
			}
		})
	}
}

func unsupportedTargetConfigRaw(target string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["api.deepseek.com"]

[ai]
provider = "openai-chat"
model = "deepseek-flash"
max_tokens = 50000

[ai.compatible]
profile = "deepseek"

[agents]
default_model = "balanced"

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["default", %q]

[ai_retry]
max_attempts = 3
[ai_retry.providers.openai-chat]
max_attempts = 1
backoff_base_ms = 100

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"
`, target)
}

//nolint:gocognit,gocyclo // The skip matrix checks every unported target, the unregistered destination and default.
func TestFallbackSkipsUnsupportedAndUnregisteredHops(t *testing.T) {
	t.Parallel()

	for _, target := range []string{"anthropic", "google", "ollama", "vertex-ai", "openai"} {
		t.Run("unsupported "+target, func(t *testing.T) {
			t.Parallel()
			cfg := decodeFallbackConfig(t, unsupportedTargetConfigRaw(target))
			sender := &fakeProviderSender{onSend: func(
				_ context.Context, _ broker.EgressPermit,
			) (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{}, preSendDialError()
			}}
			h := newFallbackHarness(t, cfg, sender)
			_, err := h.broker.Complete(t.Context(), fallbackCall(1))
			assertProviderReason(t, err, leaf.ProviderFallbackUnsupported)
			if sender.count() != 1 || len(allowedOrdinals(t, h.journal)) != 1 {
				t.Fatalf("unsupported hop sent %d requests", sender.count())
			}
			skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
			if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderFallbackUnsupported ||
				!strings.HasPrefix(skipped[0].To, target+"-") {
				t.Fatalf("skipped rows = %+v", skipped)
			}
		})
	}

	t.Run("missing destination skips unregistered", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, downgradeConfigRaw("restricted"))
		cfg.Security.Egress.Destinations = cfg.Security.Egress.Destinations[:1]
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, _ broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}}
		h := newFallbackHarness(t, cfg, sender)
		_, err := h.broker.Complete(t.Context(), fallbackCall(1))
		assertProviderReason(t, err, leaf.ProviderFallbackDestinationUnregistered)
		if sender.count() != 1 || len(allowedOrdinals(t, h.journal)) != 1 {
			t.Fatalf("unregistered hop sent %d requests", sender.count())
		}
		skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
		if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderFallbackDestinationUnregistered {
			t.Fatalf("skipped rows = %+v", skipped)
		}
	})

	t.Run("built-in default resolves configured route", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, `[system]
root = "."
allow_net = ["api.deepseek.com", "api.openai.com"]

[agents]
default_model = "balanced"

[models.primary]
provider = "openai-chat"
max_tokens = 50000

[models.primary.compatible]
profile = "deepseek"

[models.default]
provider = "openai-chat"
model = "gpt-6-luna"
max_tokens = 50000

[models.default.compatible]
profile = "openai"

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["primary", "default"]

[ai_retry]
max_attempts = 3
[ai_retry.providers.openai-chat]
max_attempts = 1
backoff_base_ms = 100

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"

[[security.egress.destinations]]
id = "openai"
origin = "https://api.openai.com"
purposes = ["generation"]
max_classification = "restricted"
`)
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "deepseek-flash" {
				return daemon.ProviderHTTPResult{}, preSendDialError()
			}
			return successHTTPForPermit(permit, "default route ok"), nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		result, err := h.broker.Complete(t.Context(), fallbackCall(1))
		if err != nil || result.Content != "default route ok" || sender.count() != 2 {
			t.Fatalf("default hop result = %+v, %v, sends=%d", result, err, sender.count())
		}
		if sender.permits[1].Route().Model != "gpt-6-luna" {
			t.Fatalf("default hop model = %s, want gpt-6-luna", sender.permits[1].Route().Model)
		}
	})
}

func mixedSkipConfigRaw() string {
	return `[system]
root = "."
allow_net = ["api.deepseek.com", "api.openai.com"]

[agents]
default_model = "balanced"

[models.primary]
provider = "openai-chat"
max_tokens = 50000

[models.primary.compatible]
profile = "deepseek"

[models.secondary]
provider = "openai-chat"
model = "gpt-6-luna"
max_tokens = 50000

[models.secondary.compatible]
profile = "openai"

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["primary", "openai", "secondary"]

[ai_retry]
max_attempts = 3
[ai_retry.providers.openai-chat]
max_attempts = 1
backoff_base_ms = 100

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"

[[security.egress.destinations]]
id = "openai"
origin = "https://api.openai.com"
purposes = ["generation"]
max_classification = "internal"
`
}

func TestFallbackReturnsFirstSkipReasonForAllSkippedCandidates(t *testing.T) {
	t.Parallel()
	cfg := decodeFallbackConfig(t, mixedSkipConfigRaw())
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, _ broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{}, preSendDialError()
	}}
	h := newFallbackHarness(t, cfg, sender)
	call := fallbackCall(1)
	call.Classification = leaf.DataClassificationRestricted
	_, err := h.broker.Complete(t.Context(), call)
	assertProviderReason(t, err, leaf.ProviderFallbackUnsupported)
	if sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
		t.Fatalf("all-skipped chain sends=%d ordinals=%v",
			sender.count(), allowedOrdinals(t, h.journal))
	}
	if len(readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)) != 0 {
		t.Fatal("all-skipped chain wrote an attempted row")
	}
	skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
	if len(skipped) != 2 ||
		skipped[0].Reason != leaf.ProviderFallbackUnsupported || skipped[0].HopIndex != 1 ||
		skipped[1].Reason != leaf.ProviderFallbackPolicyDowngrade || skipped[1].HopIndex != 2 ||
		skipped[0].From != "openai-chat-deepseek-flash" ||
		skipped[1].From != "openai-chat-deepseek-flash" ||
		skipped[0].To != "openai-openai-model" ||
		skipped[1].To != "openai-chat-gpt-6-luna" {
		t.Fatalf("all-skipped rows = %+v", skipped)
	}
}

func TestFallbackSkippedHopUsesNoAttemptOrOrdinal(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(mixedSkipConfigRaw(), "[ai_retry]\nmax_attempts = 3", "[ai_retry]\nmax_attempts = 2", 1)
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if permit.Route().Model == fallbackPrimaryModel {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}
		return successHTTPForPermit(permit, "third target ok"), nil
	}}
	h := newFallbackHarness(t, decodeFallbackConfig(t, raw), sender)
	result, err := h.broker.Complete(t.Context(), fallbackCall(1))
	if err != nil || result.Content != "third target ok" || sender.count() != 2 {
		t.Fatalf("third target = %+v, %v, sends=%d", result, err, sender.count())
	}
	if !slices.Equal(allowedOrdinals(t, h.journal), []int{1, 2}) {
		t.Fatalf("ordinals = %v", allowedOrdinals(t, h.journal))
	}
	skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
	if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderFallbackUnsupported {
		t.Fatalf("skipped rows = %+v", skipped)
	}
}

// One singleton pin block serves the OpenRouter primary and its managed OpenRouter hop.
func TestFallbackOnePinBlockServesPrimaryAndHopAtRestricted(t *testing.T) {
	t.Parallel()
	cfg := decodeFallbackConfig(t, openRouterTwoHopConfigRaw(2,
		"[ai_retry.providers.openrouter]\nmax_attempts = 1\nbackoff_base_ms = 100\n"))
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if permit.Route().Model == "openai/gpt-4o-mini" {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}
		return successHTTPForPermit(permit, "pinned hop ok"), nil
	}}
	h := newFallbackHarness(t, cfg, sender)
	call := fallbackCall(1)
	call.Classification = leaf.DataClassificationRestricted
	result, err := h.broker.Complete(t.Context(), call)
	if err != nil || result.Content != "pinned hop ok" || sender.count() != 2 {
		t.Fatalf("restricted chain = %+v, %v, sends=%d", result, err, sender.count())
	}
	for _, permit := range sender.permits {
		assertPinnedHopBody(t, permit)
	}
	refused := fallbackCall(2)
	refused.Classification = leaf.DataClassificationConfidential
	_, err = h.broker.Complete(t.Context(), refused)
	assertProviderReason(t, err, leaf.ProviderScopeDenied)
	if sender.count() != 2 {
		t.Fatalf("confidential call sent %d requests", sender.count()-2)
	}
}

//nolint:gocognit,gocyclo // The tool round test checks CompleteRound and the empty-final completion together.
func TestToolRoundsNeverFallBack(t *testing.T) {
	t.Parallel()
	cfg := defaultDeepSeekOpenRouterConfig(t)
	sender := &fakeProviderSender{onSendRound: func(
		_ context.Context, _ broker.EgressPermit,
	) (daemon.ProviderRoundHTTPResult, error) {
		return daemon.ProviderRoundHTTPResult{}, preSendDialError()
	}}
	h := newFallbackHarness(t, cfg, sender)
	_, err := h.broker.CompleteRound(t.Context(), daemon.AdmittedRound{
		AttemptID: "round-attempt", TraceID: "round-trace", Mode: attempt.WorkerModeSandboxed,
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
		Request: l0.ProviderRoundRequest{Prompt: "plan the work"},
	})
	assertProviderReason(t, err, leaf.ProviderErrorReason)
	if sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
		t.Fatalf("tool round fallback sends=%d ordinals=%v", sender.count(), allowedOrdinals(t, h.journal))
	}
	skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
	if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderContentRestrictedToRoute ||
		skipped[0].Restriction != leaf.RouteRestrictionPlanningToolRound {
		t.Fatalf("tool round skipped rows = %+v", skipped)
	}

	t.Run("empty final completion stays restricted", func(t *testing.T) {
		t.Parallel()
		journal, logs := &providerTestJournal{}, &logBuffer{}
		providerSender := &fakeProviderSender{onSend: func(
			_ context.Context, _ broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}}
		clock := newCircuitFakeClock(circuitEpoch())
		brokerInstance, brokerErr := daemon.NewProviderBroker(
			fallbackBrokerConfig(t, cfg, journal, providerSender, logs, clock),
		)
		if brokerErr != nil {
			t.Fatal(brokerErr)
		}
		wrapper := &emptyFinalFallbackProvider{
			completion: brokerInstance,
			replies: []l0.ProviderRoundResponse{
				{Model: "mock:test", FinishReason: leaf.ProviderFinishStop},
				{Model: "mock:test", FinishReason: leaf.ProviderFinishStop},
			},
		}
		sessionJournal := &toolsTestJournal{}
		nextID := 0
		loop := testLoopConfig(t)
		session, sessionErr := daemon.NewPlanningToolSession(daemon.PlanningToolSessionConfig{
			AttemptID: "attempt-empty", TraceID: toolsTestTraceID, Role: "coder",
			Binding: daemon.PortalBinding{Alias: "docs", Generation: 1, GrantID: "grant-1"},
			Loop:    loop, Classification: leaf.DataClassificationRestricted,
			ConfigSource:   testConfigSource([]schemas.PortalPermissions{{Alias: "docs"}}),
			BindingChecker: (&sequenceBindingChecker{}).BindingRefusal, Provider: wrapper,
			Portal: (&fakePortalReader{}).ExecuteReadTools, Journal: sessionJournal,
			Clock: func() time.Time { return time.Unix(10, 0).UTC() },
			NewID: func() (string, error) {
				nextID++
				return fmt.Sprintf("row-%d", nextID), nil
			},
		})
		if sessionErr != nil {
			t.Fatal(sessionErr)
		}
		if _, runErr := session.Run(t.Context(), "attempt-empty"); runErr == nil {
			t.Fatal("empty-final session succeeded despite primary failure")
		}
		if len(wrapper.completeCalls) != 1 ||
			wrapper.completeCalls[0].Restriction != leaf.RouteRestrictionPlanningToolRound {
			t.Fatalf("empty-final completion = %+v", wrapper.completeCalls)
		}
		if providerSender.count() != 1 || len(allowedOrdinals(t, journal)) != 1 {
			t.Fatalf("empty-final fallback sent %d requests", providerSender.count())
		}
		rows := readFallbackRows(t, journal, daemon.EventProviderFallbackSkipped)
		if len(rows) != 1 || rows[0].Reason != leaf.ProviderContentRestrictedToRoute ||
			rows[0].Restriction != leaf.RouteRestrictionPlanningToolRound {
			t.Fatalf("empty-final skipped rows = %+v", rows)
		}
	})
}

func TestCompleteRoundForcesPlanningToolRoundRestriction(t *testing.T) {
	t.Parallel()
	cfg := defaultDeepSeekOpenRouterConfig(t)
	sender := &fakeProviderSender{onSendRound: func(
		_ context.Context, _ broker.EgressPermit,
	) (daemon.ProviderRoundHTTPResult, error) {
		return daemon.ProviderRoundHTTPResult{}, preSendDialError()
	}}
	h := newFallbackHarness(t, cfg, sender)
	_, err := h.broker.CompleteRound(t.Context(), daemon.AdmittedRound{
		AttemptID: "round-zero", TraceID: "round-zero-trace", Mode: attempt.WorkerModeSandboxed,
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
		Request: l0.ProviderRoundRequest{Prompt: "plan the work"},
	})
	assertProviderReason(t, err, leaf.ProviderErrorReason)
	if sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
		t.Fatalf("forced restriction sends=%d ordinals=%v", sender.count(), allowedOrdinals(t, h.journal))
	}
	skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
	if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderContentRestrictedToRoute ||
		skipped[0].Restriction != leaf.RouteRestrictionPlanningToolRound {
		t.Fatalf("forced restriction skipped rows = %+v", skipped)
	}

	portalSender := &fakeProviderSender{onSendRound: func(
		_ context.Context, _ broker.EgressPermit,
	) (daemon.ProviderRoundHTTPResult, error) {
		return daemon.ProviderRoundHTTPResult{}, preSendDialError()
	}}
	portalHarness := newFallbackHarness(t, cfg, portalSender)
	_, err = portalHarness.broker.CompleteRound(t.Context(), daemon.AdmittedRound{
		AttemptID: "round-portal", TraceID: "round-portal-trace", Mode: attempt.WorkerModeSandboxed,
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
		Restriction: leaf.RouteRestrictionPortalContent,
		Request:     l0.ProviderRoundRequest{Prompt: "plan the work"},
	})
	assertProviderReason(t, err, leaf.ProviderErrorReason)
	if portalSender.count() != 1 || !slices.Equal(allowedOrdinals(t, portalHarness.journal), []int{1}) {
		t.Fatalf("portal round restriction sends=%d ordinals=%v",
			portalSender.count(), allowedOrdinals(t, portalHarness.journal))
	}
	portalSkipped := readFallbackRows(t, portalHarness.journal, daemon.EventProviderFallbackSkipped)
	if len(portalSkipped) != 1 || portalSkipped[0].Reason != leaf.ProviderContentRestrictedToRoute ||
		portalSkipped[0].Restriction != leaf.RouteRestrictionPortalContent {
		t.Fatalf("portal round skipped rows = %+v", portalSkipped)
	}

	unknown := &fakeProviderSender{}
	unknownHarness := newFallbackHarness(t, cfg, unknown)
	_, err = unknownHarness.broker.CompleteRound(t.Context(), daemon.AdmittedRound{
		AttemptID: "round-unknown", TraceID: "round-unknown-trace", Mode: attempt.WorkerModeSandboxed,
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
		Restriction: leaf.RouteRestriction("unknown"),
		Request:     l0.ProviderRoundRequest{Prompt: "plan the work"},
	})
	assertProviderReason(t, err, leaf.ProviderScopeDenied)
	if unknown.count() != 0 || len(allowedOrdinals(t, unknownHarness.journal)) != 0 {
		t.Fatalf("unknown restriction sent %d requests", unknown.count())
	}
}

// attemptRestrictedRunner runs PlanAttemptSpec calls through a provider broker.
type attemptRestrictedRunner struct {
	broker       daemon.ProviderBroker
	journal      *providerTestJournal
	attempts     int
	restrictions []leaf.RouteRestriction
}

func (r *attemptRestrictedRunner) RunPlanAttempt(
	ctx context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	r.attempts++
	r.restrictions = append(r.restrictions, spec.RouteRestriction)
	_, err := r.broker.Complete(ctx, daemon.AdmittedCompletion{
		AttemptID: fmt.Sprintf("plan-attempt-%d", r.attempts),
		TraceID:   spec.TraceID, Mode: attempt.WorkerModeSandboxed, Prompt: spec.Prompt,
		Task: daemon.AttemptTaskPlan, Classification: spec.Classification,
		Restriction: spec.RouteRestriction,
	})
	if err != nil {
		reason := string(leaf.ProviderErrorReason)
		if providerErr, ok := errors.AsType[*attempt.ProviderError](err); ok {
			reason = string(providerErr.Reason())
		}
		return daemon.PlanAttemptResult{
			Category: daemon.AttemptCategoryFailed, Reason: reason,
		}, nil
	}
	return completedReply(validPlanReply), nil
}

//nolint:gocyclo // The portal and plain carrier assertions share one harness.
func TestPortalContentNeverFallsBack(t *testing.T) {
	t.Parallel()
	portal := &flippingPortal{}
	cfg := defaultDeepSeekOpenRouterConfig(t)
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if permit.Route().Model == "deepseek-flash" {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}
		return successHTTPForPermit(permit, "fallback plan"), nil
	}}
	providerJournal := &providerTestJournal{}
	logs := &logBuffer{}
	clock := newCircuitFakeClock(circuitEpoch())
	providerInstance, err := daemon.NewProviderBroker(
		fallbackBrokerConfig(t, cfg, providerJournal, sender, logs, clock),
	)
	if err != nil {
		t.Fatal(err)
	}
	runner := &attemptRestrictedRunner{broker: providerInstance, journal: providerJournal}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Bindings, cfg.BindingChecker = portal.PortalBinding, portal.BindingRefusal
		cfg.PortalContext = portal.BuildListing
		cfg.Attempts = runner.RunPlanAttempt
	})
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
		t.Fatal(err)
	}
	if runner.attempts != 1 || sender.count() != 1 || !slices.Equal(allowedOrdinals(t, providerJournal), []int{1}) {
		t.Fatalf("portal attempt fallback attempts=%d sends=%d ordinals=%v",
			runner.attempts, sender.count(), allowedOrdinals(t, providerJournal))
	}
	if !slices.Equal(runner.restrictions, []leaf.RouteRestriction{leaf.RouteRestrictionPortalContent}) {
		t.Fatalf("portal attempt restrictions = %q, want portal_content", runner.restrictions)
	}
	skipped := readFallbackRows(t, providerJournal, daemon.EventProviderFallbackSkipped)
	if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderContentRestrictedToRoute ||
		skipped[0].Restriction != leaf.RouteRestrictionPortalContent {
		t.Fatalf("portal skipped rows = %+v", skipped)
	}

	plainRunner := &attemptRestrictedRunner{broker: providerInstance, journal: providerJournal}
	plain := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Attempts = plainRunner.RunPlanAttempt
	})
	if plainErr := plain.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); plainErr != nil {
		t.Fatal(plainErr)
	}
	if plainRunner.attempts != 1 || sender.count() != 3 {
		t.Fatalf("plain attempt fallback attempts=%d sends=%d", plainRunner.attempts, sender.count())
	}
	if !slices.Equal(plainRunner.restrictions, []leaf.RouteRestriction{leaf.RouteRestrictionNone}) {
		t.Fatalf("plain attempt restrictions = %q, want none", plainRunner.restrictions)
	}
	if got := lastRunState(t, plain.journal); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("plain fallback run state = %q", got)
	}
}

func TestProductionPlanPortalContentNeverFallsBack(t *testing.T) {
	t.Parallel()
	cfg := defaultDeepSeekOpenRouterConfig(t)
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, _ broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{}, preSendDialError()
	}}
	journal := &providerTestJournal{}
	logs := &logBuffer{}
	clock := newCircuitFakeClock(circuitEpoch())
	base := fallbackBrokerConfig(t, cfg, journal, sender, logs, clock)
	provider, err := daemon.NewProviderBroker(base)
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}
	coordinator := productionAttemptCoordinator(t, daemon.AttemptCoordinatorConfig{
		Journal: journal, Provider: provider, RoutePlan: base.RoutePlan,
		ProviderSelection: base.Selection, Clock: clock.Now,
		Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	})
	prompt := "plan the portal request"
	response := coordinator.Run(t.Context(), daemon.AttemptRunRequest{
		Image: attemptImage, Task: daemon.AttemptTaskPlan, Role: "coder", Prompt: &prompt,
		Classification:   leaf.DataClassificationRestricted,
		RouteRestriction: leaf.RouteRestrictionPortalContent,
	})
	if response.Category != daemon.AttemptCategoryFailed ||
		response.Reason != string(leaf.ProviderErrorReason) {
		t.Fatalf("response = %+v, want the original provider_error failure", response)
	}
	if sender.count() != 1 {
		t.Fatalf("portal plan sends = %d, want one primary send", sender.count())
	}
	if got := allowedOrdinals(t, journal); !slices.Equal(got, []int{1}) {
		t.Fatalf("allowed ordinals = %v, want the primary permit only", got)
	}
	if rows := readFallbackRows(t, journal, daemon.EventProviderFallbackAttempted); len(rows) != 0 {
		t.Fatalf("fallback attempted rows = %+v, want none", rows)
	}
	skipped := readFallbackRows(t, journal, daemon.EventProviderFallbackSkipped)
	if len(skipped) != 1 || skipped[0].Reason != leaf.ProviderContentRestrictedToRoute ||
		skipped[0].Restriction != leaf.RouteRestrictionPortalContent {
		t.Fatalf("fallback skipped rows = %+v, want portal_content restriction", skipped)
	}
}

func TestNoFallbackAfterUnknownOutcome(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		sendErr error
		want    leaf.ProviderReason
	}{
		{
			name: "outcome_unknown",
			sendErr: &daemon.ProviderSendError{
				Reason: leaf.ProviderOutcomeUnknown, Stage: daemon.ProviderSendStagePostWrite,
				WriteMayHaveBegun: true,
			},
			want: leaf.ProviderOutcomeUnknown,
		},
		{
			name: "response_invalid",
			sendErr: &daemon.ProviderSendError{
				Reason: leaf.ProviderResponseInvalid, Stage: daemon.ProviderSendStagePostWrite,
				WriteMayHaveBegun: true,
			},
			want: leaf.ProviderResponseInvalid,
		},
		{
			name: "response_too_large",
			sendErr: &daemon.ProviderSendError{
				Reason: leaf.ProviderResponseTooLarge, Stage: daemon.ProviderSendStagePostWrite,
				WriteMayHaveBegun: true,
			},
			want: leaf.ProviderResponseTooLarge,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := defaultDeepSeekOpenRouterConfig(t)
			sender := &fakeProviderSender{onSend: func(
				_ context.Context, _ broker.EgressPermit,
			) (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{}, tc.sendErr
			}}
			h := newFallbackHarness(t, cfg, sender)
			_, err := h.broker.Complete(t.Context(), fallbackCall(1))
			assertProviderReason(t, err, tc.want)
			if sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
				t.Fatalf("failure sent %d requests ordinals=%v", sender.count(), allowedOrdinals(t, h.journal))
			}
			if len(readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)) != 0 {
				t.Fatal("unknown outcome dispatched a fallback hop")
			}
		})
	}
}

//nolint:gocognit,gocyclo // The taxonomy matrix checks every non-fallback status and the three fallback cases together.
func TestNoFallbackAfterOpenAtOnceOr408(t *testing.T) {
	t.Parallel()
	routingBody := []byte(`{"error":{"message":"no endpoints found","metadata":{"failed_routing_step":"router"}}}`)
	guardrailBody := []byte(`{"error":{"message":"blocked","metadata":{"reasons":["policy"]}}}`)
	billingBody := []byte(`{"error":{"message":"credits","metadata":{"limit_source":"credits"}}}`)
	noFallback := []struct {
		name   string
		status int
		body   []byte
		want   leaf.ProviderReason
		sends  int
	}{
		{name: "401", status: 401, want: leaf.ProviderAuthFailed, sends: 1},
		{name: "402", status: 402, want: leaf.ProviderBillingFailed, sends: 1},
		{name: "auth 403", status: 403, want: leaf.ProviderAuthFailed, sends: 1},
		{name: "billing 403", status: 403, body: billingBody, want: leaf.ProviderBillingFailed, sends: 1},
		{
			name: "moderation 403", status: 403, body: guardrailBody,
			want: leaf.ProviderModerationBlocked, sends: 1,
		},
		{name: "408", status: 408, want: leaf.ProviderErrorReason, sends: 1},
		{name: "500", status: 500, want: leaf.ProviderOutcomeUnknown, sends: 1},
		{name: "502", status: 502, want: leaf.ProviderOutcomeUnknown, sends: 1},
		{name: "503 generic", status: 503, want: leaf.ProviderOutcomeUnknown, sends: 1},
		{
			name: "moderation", status: 403, body: guardrailBody,
			want: leaf.ProviderModerationBlocked, sends: 1,
		},
	}
	retryExtra := "[ai_retry.providers.openrouter]\nmax_attempts = 2\nbackoff_base_ms = 100\n"
	for _, tc := range noFallback {
		t.Run("no fallback "+tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := decodeFallbackConfig(t, openRouterTwoHopConfigRaw(3, retryExtra))
			sender := &fakeProviderSender{onSend: func(
				_ context.Context, permit broker.EgressPermit,
			) (daemon.ProviderHTTPResult, error) {
				if permit.Route().Model != "openai/gpt-4o-mini" {
					return successHTTPForPermit(permit, "unexpected fallback"), nil
				}
				return daemon.ProviderHTTPResult{
					StatusCode: tc.status, RawErrorBody: tc.body, Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			}}
			h := newFallbackHarness(t, cfg, sender)
			_, err := h.broker.Complete(t.Context(), fallbackCall(1))
			assertProviderReason(t, err, tc.want)
			if sender.count() != tc.sends {
				t.Fatalf("sends = %d, want %d", sender.count(), tc.sends)
			}
			if len(readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)) != 0 {
				t.Fatalf("non-fallback failure dispatched a hop")
			}
		})
	}

	t.Run("pre-send dial falls back and counts", func(t *testing.T) {
		t.Parallel()
		cfg := defaultDeepSeekOpenRouterConfig(t)
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "deepseek-flash" {
				return daemon.ProviderHTTPResult{}, preSendDialError()
			}
			return successHTTPForPermit(permit, "fallback ok"), nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		for call := 1; call <= l0.CircuitDefaultFailureThreshold; call++ {
			if _, err := h.broker.Complete(t.Context(), fallbackCall(call)); err != nil {
				t.Fatalf("call %d: %v", call, err)
			}
		}
		if sender.count() != l0.CircuitDefaultFailureThreshold*2 {
			t.Fatalf("dial sends = %d", sender.count())
		}
		opened := h.journal.circuitRows(t)
		if len(opened) != 1 || opened[0].FailureCount != l0.CircuitDefaultFailureThreshold ||
			opened[0].Cause != leaf.ProviderErrorReason {
			t.Fatalf("dial circuit rows = %+v", opened)
		}
		if len(readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)) !=
			l0.CircuitDefaultFailureThreshold {
			t.Fatal("dial fallback attempts missing")
		}
	})

	t.Run("429 after retries falls back with cooldown", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, openRouterTwoHopConfigRaw(3, retryExtra))
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "openai/gpt-4o-mini" {
				return daemon.ProviderHTTPResult{
					StatusCode: 429, RetryAfter: time.Second, Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			}
			return successHTTPForPermit(permit, "429 fallback ok"), nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		result, err := h.broker.Complete(t.Context(), fallbackCall(1))
		if err != nil || result.Content != "429 fallback ok" || sender.count() != 3 {
			t.Fatalf("429 fallback = %+v, %v, sends=%d", result, err, sender.count())
		}
		rows := h.journal.circuitRows(t)
		if len(rows) != 1 || rows[0].RetryAfterMs != 1000 {
			t.Fatalf("429 circuit rows = %+v", rows)
		}
	})

	t.Run("503 routing refusal falls back without counting", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, openRouterTwoHopConfigRaw(3, retryExtra))
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "openai/gpt-4o-mini" {
				return daemon.ProviderHTTPResult{
					StatusCode: 503, RawErrorBody: routingBody,
					Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			}
			return successHTTPForPermit(permit, "503 fallback ok"), nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		result, err := h.broker.Complete(t.Context(), fallbackCall(1))
		if err != nil || result.Content != "503 fallback ok" || sender.count() != 3 {
			t.Fatalf("503 routing fallback = %+v, %v, sends=%d", result, err, sender.count())
		}
		if rows := h.journal.circuitRows(t); len(rows) != 0 {
			t.Fatalf("503 routing refusal changed circuit rows: %+v", rows)
		}
	})
}

func TestFallbackPlanErrorReturnsOriginalFailure(t *testing.T) {
	t.Parallel()
	baseConfig := defaultDeepSeekOpenRouterConfig(t)
	primary := l0.RouteID{Provider: leaf.ProviderOpenAIChat, Model: "deepseek-flash"}
	openRouter := l0.RouteID{Provider: leaf.ProviderOpenRouter, Model: "openai/gpt-4o-mini"}
	cases := map[string][]l0.RouteID{
		"duplicate target": {primary, openRouter, openRouter},
		"blank target":     {primary, {Provider: leaf.ProviderMock, Model: ""}},
		"unknown provider": {primary, {Provider: "unknown-provider", Model: "model"}},
		"failed absent":    {openRouter, {Provider: leaf.ProviderMock, Model: "mock-model"}},
	}
	for name, chain := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, planErr := l0.PlanFallback(chain, primary, l0.RouteRequest{})
			if !errors.Is(planErr, l0.ErrFallbackChainInvalid) {
				t.Fatalf("PlanFallback error = %v, want ErrFallbackChainInvalid", planErr)
			}
			journal, logs := &providerTestJournal{}, &logBuffer{}
			clock := newCircuitFakeClock(circuitEpoch())
			sender := &fakeProviderSender{onSend: func(
				_ context.Context, _ broker.EgressPermit,
			) (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{}, preSendDialError()
			}}
			brokerCfg := fallbackBrokerConfig(t, baseConfig, journal, sender, logs, clock)
			brokerCfg.RoutePlan.Chain = slices.Clone(chain)
			providerInstance, err := daemon.NewProviderBroker(brokerCfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = providerInstance.Complete(t.Context(), fallbackCall(1))
			assertProviderReason(t, err, leaf.ProviderErrorReason)
			if sender.count() != 1 || !slices.Equal(allowedOrdinals(t, journal), []int{1}) {
				t.Fatalf("invalid chain sent %d requests ordinals=%v",
					sender.count(), allowedOrdinals(t, journal))
			}
		})
	}
}

func TestFallbackNeverResendsAfterDeliveredOutput(t *testing.T) {
	t.Parallel()

	t.Run("successful result sends once", func(t *testing.T) {
		t.Parallel()
		cfg := defaultDeepSeekOpenRouterConfig(t)
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return successHTTPForPermit(permit, "delivered ok"), nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		result, err := h.broker.Complete(t.Context(), fallbackCall(1))
		if err != nil || result.Content != "delivered ok" {
			t.Fatalf("Complete = %+v, %v", result, err)
		}
		if sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
			t.Fatalf("delivered result sent %d requests", sender.count())
		}
		if len(readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)) != 0 {
			t.Fatal("delivered result dispatched a fallback hop")
		}
	})

	t.Run("partial result does not fall back", func(t *testing.T) {
		t.Parallel()
		cfg := defaultDeepSeekOpenRouterConfig(t)
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			result := successHTTPForPermit(permit, "")
			return result, nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		_, err := h.broker.Complete(t.Context(), fallbackCall(1))
		assertProviderReason(t, err, leaf.ProviderResponseInvalid)
		if sender.count() != 1 {
			t.Fatalf("partial result sent %d requests", sender.count())
		}
	})
}

//nolint:gocognit // The budget test checks dial, 429 and hop-boundary exhaustion together.
func TestFallbackAttemptBudgetShared(t *testing.T) {
	t.Parallel()

	t.Run("dial retries and hop stay within max attempts", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, deepSeekOpenRouterConfigRaw(3,
			"[ai_retry.providers.openai-chat]\nmax_attempts = 2\nbackoff_base_ms = 100\n"+
				"[ai_retry.providers.openrouter]\nmax_attempts = 2\nbackoff_base_ms = 100\n"))
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, _ broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}}
		h := newFallbackHarness(t, cfg, sender)
		_, err := h.broker.Complete(t.Context(), fallbackCall(1))
		assertProviderReason(t, err, leaf.ProviderErrorReason)
		if sender.count() != 3 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1, 2, 3}) {
			t.Fatalf("shared budget sends=%d ordinals=%v",
				sender.count(), allowedOrdinals(t, h.journal))
		}
	})

	t.Run("429 retries and hop stay within max attempts", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, deepSeekOpenRouterConfigRaw(3,
			"[ai_retry.providers.openai-chat]\nmax_attempts = 2\nbackoff_base_ms = 100\n"+
				"[ai_retry.providers.openrouter]\nmax_attempts = 2\nbackoff_base_ms = 100\n"))
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "deepseek-flash" {
				return daemon.ProviderHTTPResult{
					StatusCode: 429, Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			}
			return successHTTPForPermit(permit, "429 budget ok"), nil
		}}
		h := newFallbackHarness(t, cfg, sender)
		result, err := h.broker.Complete(t.Context(), fallbackCall(1))
		if err != nil || result.Content != "429 budget ok" || sender.count() != 3 {
			t.Fatalf("429 shared budget = %+v, %v, sends=%d", result, err, sender.count())
		}
		if !slices.Equal(allowedOrdinals(t, h.journal), []int{1, 2, 3}) {
			t.Fatalf("429 shared budget ordinals = %v", allowedOrdinals(t, h.journal))
		}
	})

	t.Run("hop uses the reserved last send", func(t *testing.T) {
		t.Parallel()
		cfg := decodeFallbackConfig(t, deepSeekOpenRouterConfigRaw(2,
			"[ai_retry.providers.openai-chat]\nmax_attempts = 2\nbackoff_base_ms = 100\n"))
		sender := &fakeProviderSender{onSend: func(
			_ context.Context, _ broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}}
		h := newFallbackHarness(t, cfg, sender)
		_, err := h.broker.Complete(t.Context(), fallbackCall(1))
		assertProviderReason(t, err, leaf.ProviderErrorReason)
		if sender.count() != 2 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1, 2}) {
			t.Fatalf("hop boundary sends=%d ordinals=%v",
				sender.count(), allowedOrdinals(t, h.journal))
		}
		attempted := readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)
		if len(attempted) != 1 || attempted[0].Ordinal != 2 {
			t.Fatalf("attempted rows = %+v, want one hop on the reserved last send", attempted)
		}
	})
}

const (
	budgetDeepSeekModel   = "deepseek-flash"
	budgetOpenRouterModel = "openai/gpt-4o-mini"
	budgetSecondModel     = "~deepseek/deepseek-flash-latest"
)

// retryOverrideRaw renders one per-provider retry override block.
func retryOverrideRaw(provider string, attempts int) string {
	return fmt.Sprintf("[ai_retry.providers.%s]\nmax_attempts = %d\nbackoff_base_ms = 100\n", provider, attempts)
}

func dialFailure() (daemon.ProviderHTTPResult, error) {
	return daemon.ProviderHTTPResult{}, preSendDialError()
}

func statusFailure(status int, body string) func() (daemon.ProviderHTTPResult, error) {
	return func() (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{
			StatusCode: status, RawErrorBody: []byte(body), Stage: daemon.ProviderSendStagePostWrite,
		}, nil
	}
}

type attemptBudgetCase struct {
	name        string
	raw         string
	failure     func() (daemon.ProviderHTTPResult, error)
	restriction leaf.RouteRestriction
	// wantRoutes lists the model of every physical send in order. Every send fails.
	wantRoutes []string
	// wantSkip is the reason of the only skipped hop and of the call.
	wantSkip leaf.ProviderReason
}

// assertAttemptBudget runs one call whose sends all fail and checks permits, ordinals and routes.
func assertAttemptBudget(t *testing.T, tc attemptBudgetCase) {
	t.Helper()
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, _ broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		return tc.failure()
	}}
	h := newFallbackHarness(t, decodeFallbackConfig(t, tc.raw), sender)
	call := fallbackCall(1)
	call.Restriction = tc.restriction
	_, err := h.broker.Complete(t.Context(), call)
	if err == nil {
		t.Fatal("Complete succeeded, want a provider failure")
	}
	routes := make([]string, 0, len(sender.permits))
	for _, permit := range sender.permits {
		routes = append(routes, permit.Route().Model)
	}
	ordinals := make([]int, 0, len(tc.wantRoutes))
	for index := range tc.wantRoutes {
		ordinals = append(ordinals, index+1)
	}
	if !slices.Equal(routes, tc.wantRoutes) || !slices.Equal(allowedOrdinals(t, h.journal), ordinals) {
		t.Fatalf("sends = %v ordinals = %v, want %v ordinals %v",
			routes, allowedOrdinals(t, h.journal), tc.wantRoutes, ordinals)
	}
	wantHop := slices.ContainsFunc(tc.wantRoutes, func(model string) bool { return model != tc.wantRoutes[0] })
	attempted := readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)
	if (len(attempted) > 0) != wantHop {
		t.Fatalf("attempted hop rows = %+v, want a dispatched hop: %t", attempted, wantHop)
	}
	if tc.wantSkip != "" {
		assertProviderReason(t, err, tc.wantSkip)
		skipped := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
		if len(skipped) != 1 || skipped[0].Reason != tc.wantSkip {
			t.Fatalf("skipped rows = %+v, want one %s", skipped, tc.wantSkip)
		}
	}
}

// A provider override bounds the attempts of that provider only and never raises the shared budget.
func TestFallbackAttemptBudgetProviderOverrideBound(t *testing.T) {
	t.Parallel()
	const primary, hop = budgetDeepSeekModel, budgetOpenRouterModel
	cases := []attemptBudgetCase{
		{
			name: "fallback override above global", failure: dialFailure,
			raw:        deepSeekOpenRouterConfigRaw(3, retryOverrideRaw("openrouter", 10)),
			wantRoutes: []string{primary, primary, hop},
		},
		{
			name: "primary override above global", failure: dialFailure,
			raw:        deepSeekOpenRouterConfigRaw(3, retryOverrideRaw("openai-chat", 5)),
			wantRoutes: []string{primary, primary, hop},
		},
		{
			name: "primary override below global leaves the rest to the hop", failure: dialFailure,
			raw: deepSeekOpenRouterConfigRaw(3,
				retryOverrideRaw("openai-chat", 1)+retryOverrideRaw("openrouter", 10)),
			wantRoutes: []string{primary, hop, hop},
		},
		{
			name: "restricted call with primary override above global", failure: dialFailure,
			raw:         deepSeekOpenRouterConfigRaw(3, retryOverrideRaw("openai-chat", 10)),
			restriction: leaf.RouteRestrictionPortalContent,
			wantRoutes:  []string{primary, primary, primary},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertAttemptBudget(t, tc)
		})
	}

	t.Run("tool round with primary override above global", func(t *testing.T) {
		t.Parallel()
		sender := &fakeProviderSender{onSendRound: func(
			_ context.Context, _ broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			return daemon.ProviderRoundHTTPResult{}, preSendDialError()
		}}
		h := newFallbackHarness(t, decodeFallbackConfig(t,
			deepSeekOpenRouterConfigRaw(3, retryOverrideRaw("openai-chat", 10))), sender)
		_, err := h.broker.CompleteRound(t.Context(), daemon.AdmittedRound{
			AttemptID: "round-budget", TraceID: "round-budget-trace", Mode: attempt.WorkerModeSandboxed,
			Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
			Request: l0.ProviderRoundRequest{Prompt: "plan the work"},
		})
		assertProviderReason(t, err, leaf.ProviderErrorReason)
		if sender.count() != 3 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1, 2, 3}) {
			t.Fatalf("round sends = %d ordinals = %v, want 3 primary sends",
				sender.count(), allowedOrdinals(t, h.journal))
		}
	})
}

// The primary leaves the last send of the shared budget to the chain only when a fallback can use it.
func TestFallbackPrimaryReservesLastSend(t *testing.T) {
	t.Parallel()
	const primary, hop = budgetDeepSeekModel, budgetOpenRouterModel
	defaults := deepSeekOpenRouterConfigRaw(3, "")
	routingRefusal := statusFailure(503,
		`{"error":{"message":"no endpoints found","metadata":{"failed_routing_step":"router"}}}`)
	noChain := strings.Replace(defaults, `default_model = "balanced"`, `default_model = "deepseek"`, 1)
	lastInChain := strings.Replace(defaults,
		`balanced = ["deepseek", "openrouter"]`, `balanced = ["deepseek"]`, 1)
	skippedHop := strings.Replace(defaults,
		`"api.deepseek.com", "openrouter.ai"`, `"api.deepseek.com"`, 1)
	cases := []attemptBudgetCase{
		{
			name: "dial failure", raw: defaults, failure: dialFailure,
			wantRoutes: []string{primary, primary, hop},
		},
		{
			name: "429", raw: defaults, failure: statusFailure(429, ""),
			wantRoutes: []string{primary, primary, hop},
		},
		{
			name: "503 routing refusal", raw: openRouterTwoHopConfigRaw(3, ""), failure: routingRefusal,
			wantRoutes: []string{budgetOpenRouterModel, budgetOpenRouterModel, budgetSecondModel},
		},
		{
			name: "global one leaves no fallback", raw: deepSeekOpenRouterConfigRaw(1, ""),
			failure: dialFailure, wantRoutes: []string{primary},
		},
		{
			name: "no active chain", raw: noChain, failure: dialFailure,
			wantRoutes: []string{primary, primary, primary},
		},
		{
			name: "no candidate after the primary", raw: lastInChain, failure: dialFailure,
			wantRoutes: []string{primary, primary, primary},
		},
		{
			name: "portal content", raw: defaults, failure: dialFailure,
			restriction: leaf.RouteRestrictionPortalContent,
			wantRoutes:  []string{primary, primary, primary},
		},
		{
			name: "tool round completion", raw: defaults, failure: dialFailure,
			restriction: leaf.RouteRestrictionPlanningToolRound,
			wantRoutes:  []string{primary, primary, primary},
		},
		{
			name: "skipped hop does not return the reserved send", raw: skippedHop, failure: dialFailure,
			wantRoutes: []string{primary, primary}, wantSkip: leaf.ProviderFallbackDestinationUnregistered,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertAttemptBudget(t, tc)
		})
	}
}

//nolint:gocognit,gocyclo // The journal test checks attempted and skipped rows, logs and secret exclusion together.
func TestFallbackJournalAndLogRecords(t *testing.T) {
	t.Parallel()
	cfg := defaultDeepSeekOpenRouterConfig(t)
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if permit.Route().Model == "deepseek-flash" {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}
		return successHTTPForPermit(permit, "journal ok"), nil
	}}
	h := newFallbackHarness(t, cfg, sender)
	h.logs.mu.Lock()
	h.logs.buf.Reset()
	h.logs.mu.Unlock()
	if _, err := h.broker.Complete(t.Context(), fallbackCall(7)); err != nil {
		t.Fatal(err)
	}
	wantActions := []string{
		daemon.EventEgressAllowed, l0.CompatibleCallStarted,
		l0.CompatibleCallFailed, daemon.EventProviderCallSettled,
		daemon.EventProviderFallbackAttempted,
		daemon.EventEgressAllowed, l0.CompatibleCallStarted,
		l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded, daemon.EventProviderCallSettled,
	}
	if actions := h.journal.actions(); !slices.Equal(actions, wantActions) {
		t.Fatalf("journal actions = %v, want %v", actions, wantActions)
	}
	attempted := readFallbackRows(t, h.journal, daemon.EventProviderFallbackAttempted)
	if len(attempted) != 1 || attempted[0].AttemptID != "fallback-attempt-7" ||
		attempted[0].TraceID != "fallback-trace-7" ||
		attempted[0].From != "openai-chat-deepseek-flash" ||
		attempted[0].To != "openrouter-openai/gpt-4o-mini" ||
		attempted[0].Reason != leaf.ProviderErrorReason || attempted[0].HopIndex != 1 ||
		attempted[0].Ordinal != 2 {
		t.Fatalf("attempted rows = %+v", attempted)
	}
	records := fallbackLogRecords(t, h.logs)
	if len(records) == 0 {
		t.Fatal("missing provider.fallback log")
	}
	foundAttempted := false
	for _, record := range records {
		if record["outcome"] != "attempted" {
			continue
		}
		foundAttempted = true
		if record["attempt_id"] != "fallback-attempt-7" || record["trace_id"] != "fallback-trace-7" ||
			record["from"] != "openai-chat-deepseek-flash" ||
			record["to"] != "openrouter-openai/gpt-4o-mini" ||
			record["reason"] != string(leaf.ProviderErrorReason) || record["hop_index"] != float64(1) {
			t.Fatalf("provider.fallback attempted log = %+v", record)
		}
	}
	if !foundAttempted {
		t.Fatalf("missing attempted provider.fallback log in %+v", records)
	}
	if strings.Contains(h.logs.String(), "summarize fixture") ||
		strings.Contains(h.logs.String(), "OPENROUTER_API_KEY") {
		t.Fatalf("fallback logs leaked prompt or key: %s", h.logs.String())
	}

	unsupportedCfg := decodeFallbackConfig(t, unsupportedTargetConfigRaw("openai"))
	unsupportedSender := &fakeProviderSender{onSend: func(
		_ context.Context, _ broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{}, preSendDialError()
	}}
	unsupported := newFallbackHarness(t, unsupportedCfg, unsupportedSender)
	unsupported.logs.mu.Lock()
	unsupported.logs.buf.Reset()
	unsupported.logs.mu.Unlock()
	_, err := unsupported.broker.Complete(t.Context(), fallbackCall(8))
	assertProviderReason(t, err, leaf.ProviderFallbackUnsupported)
	skipped := readFallbackRows(t, unsupported.journal, daemon.EventProviderFallbackSkipped)
	if len(skipped) != 1 || skipped[0].AttemptID != "fallback-attempt-8" ||
		skipped[0].TraceID != "fallback-trace-8" ||
		skipped[0].From != "openai-chat-deepseek-flash" ||
		!strings.HasPrefix(skipped[0].To, "openai-") ||
		skipped[0].Reason != leaf.ProviderFallbackUnsupported || skipped[0].HopIndex != 1 {
		t.Fatalf("skipped rows = %+v", skipped)
	}
	records = fallbackLogRecords(t, unsupported.logs)
	foundSkipped := false
	for _, record := range records {
		if record["outcome"] != "skipped" {
			continue
		}
		foundSkipped = true
		if record["attempt_id"] != "fallback-attempt-8" || record["trace_id"] != "fallback-trace-8" ||
			record["reason"] != string(leaf.ProviderFallbackUnsupported) ||
			record["hop_index"] != float64(1) {
			t.Fatalf("provider.fallback skipped log = %+v", record)
		}
	}
	if !foundSkipped {
		t.Fatalf("missing skipped provider.fallback log in %+v", records)
	}

	t.Run("skipped hop does not burn the permit ordinal", func(t *testing.T) {
		t.Parallel()
		mixedCfg := decodeFallbackConfig(t, `[system]
root = "."
allow_net = ["api.deepseek.com", "openrouter.ai"]

[models.primary]
provider = "openai-chat"
max_tokens = 50000

[models.primary.compatible]
profile = "deepseek"

[agents]
default_model = "balanced"

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["primary", "openai", "openrouter"]

[ai_openrouter.routing.provider]
only = ["openai"]
order = ["openai"]

[ai_retry]
max_attempts = 3
[ai_retry.providers.openai-chat]
max_attempts = 1
backoff_base_ms = 100

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
`)
		mixedSender := &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "deepseek-flash" {
				return daemon.ProviderHTTPResult{}, preSendDialError()
			}
			return successHTTPForPermit(permit, "mixed ok"), nil
		}}
		mixed := newFallbackHarness(t, mixedCfg, mixedSender)
		result, runErr := mixed.broker.Complete(t.Context(), fallbackCall(9))
		if runErr != nil || result.Content != "mixed ok" {
			t.Fatalf("mixed fallback = %+v, %v", result, runErr)
		}
		if mixedSender.count() != 2 || !slices.Equal(allowedOrdinals(t, mixed.journal), []int{1, 2}) {
			t.Fatalf("mixed route sends=%d ordinals=%v",
				mixedSender.count(), allowedOrdinals(t, mixed.journal))
		}
		attempted := readFallbackRows(t, mixed.journal, daemon.EventProviderFallbackAttempted)
		if len(attempted) != 1 || attempted[0].Ordinal != 2 || attempted[0].HopIndex != 2 ||
			attempted[0].To != "openrouter-openai/gpt-4o-mini" {
			t.Fatalf("mixed attempted rows = %+v", attempted)
		}
	})
}

type fallbackAppendBatch struct {
	actions []string
	inputs  []l1.JournalInput
}

func captureFallbackBatches(h *fallbackHarness) *[]fallbackAppendBatch {
	var batches []fallbackAppendBatch
	h.journal.intercept = func(
		_ int, inputs []l1.JournalInput, ack l1.JournalAck,
	) (l1.JournalAck, error) {
		actions := make([]string, len(inputs))
		for index, input := range inputs {
			actions[index] = input.ActionType
		}
		batches = append(batches, fallbackAppendBatch{
			actions: actions, inputs: slices.Clone(inputs),
		})
		return ack, nil
	}
	return &batches
}

func fallbackPermitIdentity(t *testing.T, input l1.JournalInput) (providerID string, ordinal int) {
	t.Helper()
	var payload struct {
		ProviderID string `json:"provider_id"`
		Ordinal    int    `json:"ordinal"`
	}
	if err := json.Unmarshal(input.Payload, &payload); err != nil {
		t.Fatalf("decode permit payload: %v", err)
	}
	return payload.ProviderID, payload.Ordinal
}

func fallbackStartedIdentity(
	t *testing.T, input l1.JournalInput,
) (target string, payload l0.CompatibleCallStartedPayload) {
	t.Helper()
	if err := json.Unmarshal(input.Payload, &payload); err != nil {
		t.Fatalf("decode started payload: %v", err)
	}
	if input.Target != nil {
		target = *input.Target
	}
	return target, payload
}

func fallbackRetryingHopSender() *fakeProviderSender {
	hopCalls := 0
	var mu sync.Mutex
	return &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if permit.Route().Model == fallbackPrimaryModel {
			return daemon.ProviderHTTPResult{
				StatusCode: 429, Stage: daemon.ProviderSendStagePostWrite,
			}, nil
		}
		mu.Lock()
		defer mu.Unlock()
		hopCalls++
		if hopCalls == 1 {
			return daemon.ProviderHTTPResult{
				StatusCode: 429, Stage: daemon.ProviderSendStagePostWrite,
			}, nil
		}
		return successHTTPForPermit(permit, "hop ok"), nil
	}}
}

func assertFallbackStartedRow(
	t *testing.T, batch fallbackAppendBatch, traceID string, promptLength int,
) (target string, ordinal int) {
	t.Helper()
	wantBatch := []string{daemon.EventEgressAllowed, l0.CompatibleCallStarted}
	if !slices.Equal(batch.actions, wantBatch) {
		t.Fatalf("started batch actions = %v, want %v", batch.actions, wantBatch)
	}
	providerID, ordinal := fallbackPermitIdentity(t, batch.inputs[0])
	target, payload := fallbackStartedIdentity(t, batch.inputs[1])
	if target != providerID || batch.inputs[1].TraceID != traceID ||
		payload.Model != providerID || payload.TraceID != traceID ||
		payload.PromptLength != promptLength {
		t.Fatalf("started row = target %q trace %q payload %+v, permit provider %q",
			target, batch.inputs[1].TraceID, payload, providerID)
	}
	return target, ordinal
}

func assertFallbackStartedBatches(
	t *testing.T, batches *[]fallbackAppendBatch, traceID string, promptLength int,
) {
	t.Helper()
	primaryStarted := 0
	hopStarted := 0
	for _, batch := range *batches {
		if !slices.Contains(batch.actions, l0.CompatibleCallStarted) {
			continue
		}
		target, ordinal := assertFallbackStartedRow(t, batch, traceID, promptLength)
		switch target {
		case fallbackHopProviderID:
			hopStarted++
			if ordinal != fallbackHopOrdinal {
				t.Fatalf("hop first permit ordinal = %d, want %d", ordinal, fallbackHopOrdinal)
			}
		case fallbackPrimaryProviderID:
			primaryStarted++
			if ordinal != fallbackPrimaryOrdinal {
				t.Fatalf("primary permit ordinal = %d, want %d", ordinal, fallbackPrimaryOrdinal)
			}
		default:
			t.Fatalf("unexpected started target %q", target)
		}
	}
	if primaryStarted != 1 || hopStarted != 1 {
		t.Fatalf("started rows primary=%d hop=%d, want one per dispatched hop",
			primaryStarted, hopStarted)
	}
}

func TestFallbackHopFirstPermitIncludesStartedRow(t *testing.T) {
	t.Parallel()
	const (
		attemptNumber = 21
		promptLength  = 17
		traceID       = "fallback-trace-21"
	)
	cases := []struct {
		name      string
		retries   string
		sender    func() *fakeProviderSender
		wantSends int
	}{
		{
			name:      "dispatched hop",
			retries:   "[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n",
			sender:    dialFailingPrimarySender,
			wantSends: 2,
		},
		{
			name: "hop retry keeps one started row",
			retries: "[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n" +
				"[ai_retry.providers.openrouter]\nmax_attempts = 2\nbackoff_base_ms = 100\n",
			sender:    fallbackRetryingHopSender,
			wantSends: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := decodeFallbackConfig(t, deepSeekOpenRouterConfigRaw(3, tc.retries))
			sender := tc.sender()
			h := newFallbackHarness(t, cfg, sender)
			batches := captureFallbackBatches(h)
			if _, err := h.broker.Complete(t.Context(), fallbackCall(attemptNumber)); err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if sender.count() != tc.wantSends {
				t.Fatalf("sends = %d, want %d", sender.count(), tc.wantSends)
			}
			assertFallbackStartedBatches(t, batches, traceID, promptLength)
		})
	}

	t.Run("short hop permit ack withholds the hop", func(t *testing.T) {
		t.Parallel()
		testFallbackShortHopPermitAckRefusal(t, attemptNumber+1)
	})
}

func testFallbackShortHopPermitAckRefusal(t *testing.T, attemptNumber int) {
	t.Helper()
	cfg := decodeFallbackConfig(t, deepSeekOpenRouterConfigRaw(3,
		"[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n"))
	sender := dialFailingPrimarySender()
	h := newFallbackHarness(t, cfg, sender)
	h.journal.intercept = func(
		_ int, inputs []l1.JournalInput, ack l1.JournalAck,
	) (l1.JournalAck, error) {
		if len(inputs) == 0 || inputs[0].ActionType != daemon.EventEgressAllowed {
			return ack, nil
		}
		providerID, _ := fallbackPermitIdentity(t, inputs[0])
		if providerID == fallbackHopProviderID {
			ack.Rows = 1
		}
		return ack, nil
	}
	_, err := h.broker.Complete(t.Context(), fallbackCall(attemptNumber))
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	if sender.count() != 1 {
		t.Fatalf("sends = %d, want the primary send only", sender.count())
	}
	if slices.Contains(h.journal.actions(), l0.CompatibleCallCompleted) {
		t.Fatalf("hop completion recorded after a refused permit ack: %v", h.journal.actions())
	}
}

const (
	fallbackPrimaryModel      = "deepseek-flash"
	fallbackPrimaryProviderID = "openai-chat-deepseek-flash"
	fallbackPrimaryOrdinal    = 1
	fallbackHopModel          = "openai/gpt-4o-mini"
	fallbackHopProviderID     = "openrouter-openai/gpt-4o-mini"
	fallbackHopOrdinal        = 2
	fallbackPinRawBlock       = "[ai_openrouter.routing.provider]\nonly = [\"openai\"]\norder = [\"openai\"]\n"
)

func fallbackHopRouteID() l0.RouteID {
	return l0.RouteID{Provider: leaf.ProviderOpenRouter, Model: fallbackHopModel}
}

// restrictedFallbackConfigRaw is the DeepSeek to OpenRouter chain with a chosen pin block.
func restrictedFallbackConfigRaw(pinBlock string) string {
	return strings.Replace(deepSeekOpenRouterConfigRaw(3,
		"[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n"),
		fallbackPinRawBlock, pinBlock, 1)
}

func dialFailingPrimarySender() *fakeProviderSender {
	return &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if permit.Route().Model == fallbackPrimaryModel {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}
		return successHTTPForPermit(permit, "hop ok"), nil
	}}
}

// openHopCircuit opens the OpenRouter hop circuit of one broker and moves the clock past the reset time.
func openHopCircuit(h *fallbackHarness) {
	probe := daemon.BrokerCircuits(h.broker)
	for range l0.CircuitDefaultFailureThreshold {
		probe.Record("openrouter", "openrouter-"+fallbackHopModel, fallbackHopModel,
			l0.CircuitResultCountedFailure, leaf.ProviderErrorReason, h.clock.Now(), 0)
	}
	h.clock.Advance(l0.CircuitDefaultResetTimeout)
}

func assertSkippedHop(t *testing.T, h *fallbackHarness, want leaf.ProviderReason) {
	t.Helper()
	rows := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
	if len(rows) != 1 || rows[0].Reason != want || rows[0].To != fallbackHopProviderID {
		t.Fatalf("skipped rows = %+v, want %s", rows, want)
	}
	if h.sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
		t.Fatalf("skipped hop sends=%d ordinals=%v", h.sender.count(), allowedOrdinals(t, h.journal))
	}
}

func TestManagedOpenRouterHopSendsZeroOnPrivacyRefusal(t *testing.T) {
	t.Parallel()
	for name, pinBlock := range map[string]string{
		"no pin":     "",
		"only alone": "[ai_openrouter.routing.provider]\nonly = [\"openai\"]\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := decodeFallbackConfig(t, restrictedFallbackConfigRaw(pinBlock))
			h := newFallbackHarness(t, cfg, dialFailingPrimarySender())
			openHopCircuit(h)
			call := fallbackCall(1)
			call.Classification = leaf.DataClassificationRestricted
			_, err := h.broker.Complete(t.Context(), call)
			assertProviderReason(t, err, leaf.ProviderFallbackPrivacyUnenforceable)
			assertSkippedHop(t, h, leaf.ProviderFallbackPrivacyUnenforceable)
			if slices.Contains(h.journal.actions(), daemon.EventProviderCircuitHalfOpened) {
				t.Fatal("privacy skip claimed a circuit probe")
			}
			decision, transition := daemon.BrokerCircuits(h.broker).Allow(
				"openrouter", "openrouter-"+fallbackHopModel, fallbackHopModel, h.clock.Now())
			if decision != l0.CircuitDecisionAllowedHalfOpenProbe || !transition.Changed {
				t.Fatalf("probe after skip = %s, %+v", decision, transition)
			}
		})
	}
}

func TestFallbackHopCredentialMissingSkip(t *testing.T) {
	t.Parallel()
	sender := dialFailingPrimarySender()
	sender.missingKeys = []string{"OPENROUTER_API_KEY"}
	h := newFallbackHarness(t, defaultDeepSeekOpenRouterConfig(t), sender)
	openHopCircuit(h)
	_, err := h.broker.Complete(t.Context(), fallbackCall(1))
	assertProviderReason(t, err, leaf.ProviderFallbackCredentialMissing)
	assertSkippedHop(t, h, leaf.ProviderFallbackCredentialMissing)
	if slices.Contains(h.journal.actions(), daemon.EventProviderCircuitHalfOpened) {
		t.Fatal("credential skip claimed a circuit probe")
	}
	if strings.Contains(h.logs.String(), "OPENROUTER_API_KEY") {
		t.Fatalf("credential skip logged the key name: %s", h.logs.String())
	}
}

// cancellingCredentialSender cancels the call during one hop credential lookup.
type cancellingCredentialSender struct {
	*fakeProviderSender
	cancel   context.CancelFunc
	cancelAt int
	lookups  int
}

func (s *cancellingCredentialSender) CredentialAvailable(context.Context, string) bool {
	s.lookups++
	if s.lookups == s.cancelAt {
		s.cancel()
		return false
	}
	return true
}

func TestFallbackHopCancelledCredentialLookupIsTerminal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		cancelAt int
		sends    int
	}{
		{name: "lookup before the first primary send", cancelAt: 1, sends: 0},
		{name: "lookup of the hop admission", cancelAt: 2, sends: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			journal, logs := &providerTestJournal{}, &logBuffer{}
			sender := dialFailingPrimarySender()
			cfg := fallbackBrokerConfig(t, defaultDeepSeekOpenRouterConfig(t), journal, sender, logs,
				newCircuitFakeClock(circuitEpoch()))
			lookups := &cancellingCredentialSender{
				fakeProviderSender: sender, cancel: cancel, cancelAt: tc.cancelAt,
			}
			cfg.Sender = lookups
			provider, err := daemon.NewProviderBroker(cfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = provider.Complete(ctx, fallbackCall(1))
			assertProviderReason(t, err, leaf.ProviderCancelled)
			if rows := readFallbackRows(t, journal, daemon.EventProviderFallbackSkipped); len(rows) != 0 {
				t.Fatalf("cancelled lookup journalled a skip: %+v", rows)
			}
			if sender.count() != tc.sends || !slices.Equal(allowedOrdinals(t, journal), []int{1}) {
				t.Fatalf("cancelled lookup sends=%d ordinals=%v", sender.count(), allowedOrdinals(t, journal))
			}
			if lookups.lookups != tc.cancelAt {
				t.Fatalf("lookups = %d, want %d", lookups.lookups, tc.cancelAt)
			}
		})
	}
}

// destinationCappedConfig caps one destination of the DeepSeek to OpenRouter chain.
func destinationCappedConfig(t *testing.T, destinationCap string) schemas.Config {
	t.Helper()
	return decodeFallbackConfig(t, deepSeekOpenRouterConfigRaw(3,
		"[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n")+
		destinationCap)
}

func TestFallbackHopBudgetSkip(t *testing.T) {
	t.Parallel()
	const tinyCap = "max_cost_per_day = 0.000001\n"

	t.Run("destination cap skips the hop and releases the probe", func(t *testing.T) {
		t.Parallel()
		h := newFallbackHarness(t, destinationCappedConfig(t, tinyCap), dialFailingPrimarySender())
		openHopCircuit(h)
		_, err := h.broker.Complete(t.Context(), fallbackCall(1))
		assertProviderReason(t, err, leaf.ProviderFallbackBudget)
		assertSkippedHop(t, h, leaf.ProviderFallbackBudget)
		decision, transition := daemon.BrokerCircuits(h.broker).Allow(
			"openrouter", "openrouter-"+fallbackHopModel, fallbackHopModel, h.clock.Now())
		if decision != l0.CircuitDecisionAllowedHalfOpenProbe || transition.Changed {
			t.Fatalf("probe after budget skip = %s, %+v", decision, transition)
		}
	})

	for name, tc := range map[string]struct {
		model string
		want  leaf.ProviderReason
		fail  bool
	}{
		"unpriced hop is terminal": {model: "unpriced/model", want: leaf.ProviderPricingUnavailable},
		"ledger error is terminal": {model: fallbackHopModel, want: leaf.ProviderAuditUnavailable, fail: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := strings.Replace(deepSeekOpenRouterConfigRaw(3,
				"[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n"),
				fmt.Sprintf("model = %q", fallbackHopModel), fmt.Sprintf("model = %q", tc.model), 1)
			journal, logs := &providerTestJournal{}, &logBuffer{}
			clock := newCircuitFakeClock(circuitEpoch())
			usage := &circuitToggleUsage{journal: journal}
			sender := dialFailingPrimarySender()
			if tc.fail {
				sender.onSend = func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
					usage.fail.Store(true)
					return daemon.ProviderHTTPResult{}, preSendDialError()
				}
			}
			brokerCfg := fallbackBrokerConfig(t, decodeFallbackConfig(t, raw), journal, sender, logs, clock)
			brokerCfg.Usage = usage.DailyUsage
			provider, err := daemon.NewProviderBroker(brokerCfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = provider.Complete(t.Context(), fallbackCall(1))
			assertProviderReason(t, err, tc.want)
			if sender.count() != 1 || len(readFallbackRows(t, journal, daemon.EventProviderFallbackSkipped)) != 0 {
				t.Fatalf("terminal refusal sends=%d", sender.count())
			}
		})
	}
}

func TestFallbackHopCircuitOpenSkip(t *testing.T) {
	t.Parallel()
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if permit.Route().Model == fallbackPrimaryModel {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}
		return daemon.ProviderHTTPResult{StatusCode: 500, Stage: daemon.ProviderSendStagePostWrite}, nil
	}}
	h := newFallbackHarness(t, defaultDeepSeekOpenRouterConfig(t), sender)
	resetPrimary := func() {
		daemon.BrokerCircuits(h.broker).Record("deepseek", "openai-chat-"+fallbackPrimaryModel,
			fallbackPrimaryModel, l0.CircuitResultSuccess, "", h.clock.Now(), 0)
	}
	for attemptNumber := range l0.CircuitDefaultFailureThreshold {
		if _, err := h.broker.Complete(t.Context(), fallbackCall(attemptNumber)); err == nil {
			t.Fatal("failing hop succeeded")
		}
		resetPrimary()
	}
	before := sender.count()
	for attemptNumber := range 2 {
		_, err := h.broker.Complete(t.Context(), fallbackCall(100+attemptNumber))
		assertProviderReason(t, err, leaf.ProviderFallbackCircuitOpen)
		resetPrimary()
	}
	if sender.count() != before+2 || len(readFallbackRows(t, h.journal,
		daemon.EventProviderFallbackSkipped)) != 2 {
		t.Fatalf("open hop sends=%d before=%d", sender.count(), before)
	}

	cooling := newFallbackHarness(t, defaultDeepSeekOpenRouterConfig(t), dialFailingPrimarySender())
	daemon.BrokerCircuits(cooling.broker).Record("openrouter", fallbackHopProviderID, fallbackHopModel,
		l0.CircuitResultCooldown, leaf.ProviderErrorReason, cooling.clock.Now(), time.Minute)
	_, err := cooling.broker.Complete(t.Context(), fallbackCall(1))
	assertProviderReason(t, err, leaf.ProviderFallbackCircuitOpen)
	assertSkippedHop(t, cooling, leaf.ProviderFallbackCircuitOpen)
}

func TestFallbackHealthCheckUsesLocalValidationWithoutEgress(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			t.Parallel()
			raw := strings.Replace(deepSeekOpenRouterConfigRaw(3,
				"[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n"),
				"fallback_enabled = true\n",
				fmt.Sprintf("fallback_enabled = true\nhealth_check_enabled = %t\n", enabled), 1)
			h := newFallbackHarness(t, decodeFallbackConfig(t, raw), dialFailingPrimarySender())
			result, err := h.broker.Complete(t.Context(), fallbackCall(1))
			if err != nil || result.Content != "hop ok" || h.sender.count() != 2 ||
				!slices.Equal(allowedOrdinals(t, h.journal), []int{1, 2}) {
				t.Fatalf("health check hop = %+v, %v, sends=%d", result, err, h.sender.count())
			}
			refused := strings.Replace(raw, fmt.Sprintf("model = %q", fallbackHopModel),
				"model = \"unpriced/model\"", 1)
			other := newFallbackHarness(t, decodeFallbackConfig(t, refused), dialFailingPrimarySender())
			_, err = other.broker.Complete(t.Context(), fallbackCall(2))
			assertProviderReason(t, err, leaf.ProviderPricingUnavailable)
			if other.sender.count() != 1 || !slices.Equal(allowedOrdinals(t, other.journal), []int{1}) {
				t.Fatalf("unpriced hop sends=%d", other.sender.count())
			}

			keyless := dialFailingPrimarySender()
			keyless.missingKeys = []string{"OPENROUTER_API_KEY"}
			missing := newFallbackHarness(t, decodeFallbackConfig(t, raw), keyless)
			_, err = missing.broker.Complete(t.Context(), fallbackCall(3))
			assertProviderReason(t, err, leaf.ProviderFallbackCredentialMissing)
			assertSkippedHop(t, missing, leaf.ProviderFallbackCredentialMissing)

			cfg := decodeFallbackConfig(t, raw)
			cfg.Security.Egress.Destinations = cfg.Security.Egress.Destinations[:1]
			// The sender is also keyless: the destination refusal must come before the credential lookup.
			both := dialFailingPrimarySender()
			both.missingKeys = []string{"OPENROUTER_API_KEY"}
			unregistered := newFallbackHarness(t, cfg, both)
			_, err = unregistered.broker.Complete(t.Context(), fallbackCall(4))
			assertProviderReason(t, err, leaf.ProviderFallbackDestinationUnregistered)
			assertSkippedHop(t, unregistered, leaf.ProviderFallbackDestinationUnregistered)
		})
	}
}

func openRouterPermitBody(
	t *testing.T, permit broker.EgressPermit,
) (body, provider map[string]any) {
	t.Helper()
	if err := json.Unmarshal(permit.Body(), &body); err != nil {
		t.Fatal(err)
	}
	provider, ok := body["provider"].(map[string]any)
	if !ok {
		t.Fatalf("permit body has no provider routing: %s", permit.Body())
	}
	return body, provider
}

func assertPinnedHopBody(t *testing.T, permit broker.EgressPermit) {
	t.Helper()
	_, provider := openRouterPermitBody(t, permit)
	if !reflect.DeepEqual(provider["only"], []any{"openai"}) ||
		!reflect.DeepEqual(provider["order"], []any{"openai"}) ||
		!reflect.DeepEqual(provider["allow_fallbacks"], false) {
		t.Fatalf("hop provider routing = %+v", provider)
	}
}

func ledgerEstimate(t *testing.T, journal *providerTestJournal, attemptID string) []int64 {
	t.Helper()
	var estimates []int64
	for _, payload := range journalPayloadsFor(t, journal, daemon.EventEgressAllowed) {
		var row struct {
			AttemptID    string `json:"attempt_id"`
			EstimateNUSD *int64 `json:"estimate_nusd"`
		}
		if err := json.Unmarshal([]byte(payload), &row); err != nil {
			t.Fatal(err)
		}
		if row.AttemptID == attemptID && row.EstimateNUSD != nil {
			estimates = append(estimates, *row.EstimateNUSD)
		}
	}
	return estimates
}

func TestFallbackPerHopPermitAndReservationHandoff(t *testing.T) {
	t.Parallel()
	rejectingSender := func() *fakeProviderSender {
		hopCalls := 0
		var mu sync.Mutex
		return &fakeProviderSender{onSend: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == fallbackPrimaryModel {
				return daemon.ProviderHTTPResult{StatusCode: 429, Stage: daemon.ProviderSendStagePostWrite}, nil
			}
			mu.Lock()
			defer mu.Unlock()
			hopCalls++
			if hopCalls == 1 {
				return daemon.ProviderHTTPResult{StatusCode: 429, Stage: daemon.ProviderSendStagePostWrite}, nil
			}
			return successHTTPForPermit(permit, "hop ok"), nil
		}}
	}
	retries := "[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n" +
		"[ai_retry.providers.openrouter]\nmax_attempts = 2\nbackoff_base_ms = 100\n"

	sender := rejectingSender()
	h := newFallbackHarness(t, decodeFallbackConfig(t, deepSeekOpenRouterConfigRaw(3, retries)), sender)
	result, err := h.broker.Complete(t.Context(), fallbackCall(1))
	if err != nil || result.Content != "hop ok" || sender.count() != 3 ||
		!slices.Equal(allowedOrdinals(t, h.journal), []int{1, 2, 3}) {
		t.Fatalf("hop with retry = %+v, %v, sends=%d", result, err, sender.count())
	}
	primary, hop, retry := sender.permits[0], sender.permits[1], sender.permits[2]
	if primary.DestinationID() != "deepseek" || hop.DestinationID() != "openrouter" ||
		primary.CredentialRef() == hop.CredentialRef() || primary.Ordinal() == hop.Ordinal() ||
		primary.BodySHA256() == hop.BodySHA256() {
		t.Fatalf("hop permit identity = %+v then %+v", primary, hop)
	}
	assertPinnedHopBody(t, hop)
	assertPinnedHopBody(t, retry)
	estimates := ledgerEstimate(t, h.journal, "fallback-attempt-1")
	if len(estimates) != 2 || estimates[0] <= 0 || estimates[1] <= 0 {
		t.Fatalf("one reservation per hop = %v", estimates)
	}

	assertCappedHopSkips(t, retries, estimates, rejectingSender())
	assertConcurrentFallbackStaysInCap(t, retries, estimates)
	assertRoundHopPayload(t)
}

// assertCappedHopSkips checks that the charged primary leaves less than the hop estimate under the cap.
func assertCappedHopSkips(t *testing.T, retries string, estimates []int64, sender *fakeProviderSender) {
	t.Helper()
	tight := float64(estimates[0]+estimates[1]-1) / 1e9
	capped := newFallbackHarness(t, cappedChainConfig(t, retries, tight), sender)
	_, err := capped.broker.Complete(t.Context(), fallbackCall(1))
	assertProviderReason(t, err, leaf.ProviderFallbackBudget)
	if capped.sender.count() != 1 {
		t.Fatalf("capped chain sends=%d", capped.sender.count())
	}
}

func cappedChainConfig(t *testing.T, retries string, capUSD float64) schemas.Config {
	t.Helper()
	return decodeFallbackConfig(t, strings.Replace(
		deepSeekOpenRouterConfigRaw(3, retries), "max_cost_per_day = 1000",
		fmt.Sprintf("max_cost_per_day = %.9f", capUSD), 1))
}

func assertDistinctOrdinals(t *testing.T, permits []broker.EgressPermit) {
	t.Helper()
	seen := map[string]bool{}
	for _, permit := range permits {
		key := fmt.Sprintf("%s/%d", permit.AttemptID(), permit.Ordinal())
		if seen[key] {
			t.Fatalf("duplicate ordinal %s", key)
		}
		seen[key] = true
	}
}

func assertConcurrentFallbackStaysInCap(t *testing.T, retries string, estimates []int64) {
	t.Helper()
	const calls = 4
	capNUSD := 2*estimates[0] + 2*estimates[1]
	sender := &fakeProviderSender{onSend: func(
		_ context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if permit.Route().Model == fallbackPrimaryModel {
			return daemon.ProviderHTTPResult{StatusCode: 429, Stage: daemon.ProviderSendStagePostWrite}, nil
		}
		return successHTTPForPermit(permit, "concurrent ok"), nil
	}}
	h := newFallbackHarness(t, cappedChainConfig(t, retries, float64(capNUSD)/1e9), sender)
	var wg sync.WaitGroup
	for number := range calls {
		wg.Go(func() { _, _ = h.broker.Complete(t.Context(), fallbackCall(number)) })
	}
	wg.Wait()
	assertDistinctOrdinals(t, sender.permits)
	usage, err := h.journal.DailyUsage(t.Context(), h.clock.Now().Format(time.DateOnly), time.Time{}, time.Time{})
	if err != nil || usage.ChargedNUSD > capNUSD || len(sender.permits) == 0 {
		t.Fatalf("concurrent spend charged=%d cap=%d err=%v", usage.ChargedNUSD, capNUSD, err)
	}
}

func assertRoundHopPayload(t *testing.T) {
	t.Helper()
	h := newFallbackHarness(t, defaultDeepSeekOpenRouterConfig(t), dialFailingPrimarySender())
	round := l0.ProviderRoundRequest{
		Prompt: "plan the work", DisableParallel: true, ToolChoice: "auto",
		Tools: []l0.Tool{{Name: "read_file", Description: "Read one file."}},
		PriorRound: &l0.ProviderToolRound{
			Assistant: l0.ProviderAssistantReplay{
				Provider:  string(leaf.ProviderOpenRouter),
				ToolCalls: []l0.ProviderToolCall{{ID: "call_1", Name: "read_file", RawArguments: `{}`}},
			},
			Calls: []l0.ProviderToolResultEntry{{
				ToolUseID: "call_1", ToolName: "read_file", ToolResultContent: json.RawMessage(`"BODY"`),
			}},
		},
	}
	admission, reason := daemon.AdmitFallbackHop(t.Context(), h.broker, fallbackHopRouteID(), l0.RouteRequest{
		AttemptID: "round-hop", TraceID: "round-hop-trace", Task: daemon.AttemptTaskPlan,
		Classification: leaf.DataClassificationRestricted, Prompt: round.Prompt, Round: &round,
	}, 2)
	if reason != "" {
		t.Fatalf("round hop admission = %s", reason)
	}
	body, provider := openRouterPermitBody(t, admission.Permit)
	if admission.Permit.Ordinal() != 2 || admission.Permit.DestinationID() != "openrouter" ||
		admission.Reservation == nil || body["tools"] == nil ||
		!reflect.DeepEqual(body["parallel_tool_calls"], false) ||
		!reflect.DeepEqual(provider["zdr"], true) || !reflect.DeepEqual(provider["allow_fallbacks"], false) {
		t.Fatalf("round hop body = %s", admission.Permit.Body())
	}
	if !bytes.Contains(admission.Permit.Body(), []byte(`"tool_call_id":"call_1"`)) {
		t.Fatalf("round hop lost the prior round: %s", admission.Permit.Body())
	}
	_, reason = daemon.AdmitFallbackHop(t.Context(), h.broker, fallbackHopRouteID(), l0.RouteRequest{
		Restriction: leaf.RouteRestrictionPortalContent,
	}, 2)
	if reason != leaf.ProviderContentRestrictedToRoute {
		t.Fatalf("restricted hop = %s", reason)
	}
}

func TestAllHopsOpenFailsFast(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(deepSeekOpenRouterConfigRaw(3,
		"[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n"),
		`balanced = ["deepseek", "openrouter"]`, `balanced = ["deepseek", "openrouter", "second"]`, 1) +
		"\n[models.second]\nprovider = \"openrouter\"\nmodel = \"~deepseek/deepseek-flash-latest\"\n"
	h := newFallbackHarness(t, decodeFallbackConfig(t, raw), dialFailingPrimarySender())
	probe := daemon.BrokerCircuits(h.broker)
	for _, model := range []string{fallbackHopModel, "~deepseek/deepseek-flash-latest"} {
		for range l0.CircuitDefaultFailureThreshold {
			probe.Record("openrouter", "openrouter-"+model, model,
				l0.CircuitResultCountedFailure, leaf.ProviderErrorReason, h.clock.Now(), 0)
		}
	}
	_, err := h.broker.Complete(t.Context(), fallbackCall(1))
	assertProviderReason(t, err, leaf.ProviderFallbackCircuitOpen)
	rows := readFallbackRows(t, h.journal, daemon.EventProviderFallbackSkipped)
	if len(rows) != 2 || h.sender.count() != 1 || !slices.Equal(allowedOrdinals(t, h.journal), []int{1}) {
		t.Fatalf("all open rows=%+v sends=%d", rows, h.sender.count())
	}
}
