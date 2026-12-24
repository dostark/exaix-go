//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

type fallbackCmdSender struct {
	mu    sync.Mutex
	calls []broker.EgressPermit
}

func (s *fallbackCmdSender) Send(
	_ context.Context, permit broker.EgressPermit,
) (daemon.ProviderHTTPResult, error) {
	s.mu.Lock()
	s.calls = append(s.calls, permit)
	s.mu.Unlock()
	if permit.Route().Model == "deepseek-flash" {
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
		}
	}
	return daemon.ProviderHTTPResult{
		StatusCode: 200, Stage: daemon.ProviderSendStagePostWrite,
		Result: l0.CompatibleChatResult{
			Model: permit.Route().Model, Content: "fallback ok", FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		},
	}, nil
}

func (s *fallbackCmdSender) CredentialAvailable(context.Context, string) bool { return true }

func (s *fallbackCmdSender) SendRound(
	context.Context, broker.EgressPermit,
) (daemon.ProviderRoundHTTPResult, error) {
	return daemon.ProviderRoundHTTPResult{}, errors.New("unexpected SendRound")
}

func (s *fallbackCmdSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func fallbackCmdConfigRaw(enabled bool, defaultModel, chain string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["api.deepseek.com", "openrouter.ai"]

[agents]
default_model = %q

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
fallback_enabled = %t

[provider_strategy.fallback_chains]
balanced = %s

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
`, defaultModel, enabled, chain)
}

func newFallbackCmdBroker(
	t *testing.T, cfg schemas.Config, sender *fallbackCmdSender,
) daemon.ProviderBroker {
	t.Helper()
	store, err := journalstore.Open(filepath.Join(t.TempDir(), "journal.db"), journalstore.Options{Create: true})
	if err != nil {
		t.Fatalf("journalstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	env := l0.NewSelectionEnv(func(string) (string, bool) { return "", false })
	plan, err := l0.ResolveProviderRoutePlan(cfg, env)
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	selection := l0.PrimarySelection(plan, cfg.AI, env)
	nextID := 0
	provider, err := daemon.NewProviderBroker(daemon.ProviderConfig{
		Config: cfg, ConfigGeneration: "cfg-1", Sender: sender, Journal: store, Usage: store,
		Clock: func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
		NewID: func() (string, error) {
			nextID++
			return fmt.Sprintf("row-%d", nextID), nil
		},
		Logger: slog.New(slog.DiscardHandler), RoutePlan: plan, Selection: selection,
	})
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}
	return provider
}

//nolint:gocognit,gocyclo // The config test checks the two-hop, one-hop and disabled chain cases together.
func TestRealConfigFallbackEnabled(t *testing.T) {
	t.Parallel()

	t.Run("two-hop chain changes route and falls back once", func(t *testing.T) {
		t.Parallel()
		raw := fallbackCmdConfigRaw(true, "balanced", "[\"deepseek\", \"openrouter\"]")
		cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeConfig: %v", err)
		}
		sender := &fallbackCmdSender{}
		provider := newFallbackCmdBroker(t, cfg, sender)
		result, err := provider.Complete(t.Context(), daemon.AdmittedCompletion{
			AttemptID: "cmd-fallback-1", TraceID: "cmd-fallback-trace-1",
			Mode: attempt.WorkerModeSandboxed, Prompt: "summarize fixture",
		})
		if err != nil || result.Content != "fallback ok" {
			t.Fatalf("Complete = %+v, %v", result, err)
		}
		if sender.count() != 2 || sender.calls[0].Route().Model != "deepseek-flash" ||
			sender.calls[1].Route().Model != "openai/gpt-4o-mini" ||
			sender.calls[0].Route().ProviderID == sender.calls[1].Route().ProviderID {
			t.Fatalf("fallback routes = %d calls %+v", sender.count(), sender.calls)
		}
	})

	t.Run("one-hop chain sends once", func(t *testing.T) {
		t.Parallel()
		raw := fallbackCmdConfigRaw(true, "balanced", "[\"deepseek\"]")
		cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeConfig: %v", err)
		}
		sender := &fallbackCmdSender{}
		provider := newFallbackCmdBroker(t, cfg, sender)
		_, err = provider.Complete(t.Context(), daemon.AdmittedCompletion{
			AttemptID: "cmd-fallback-2", TraceID: "cmd-fallback-trace-2",
			Mode: attempt.WorkerModeSandboxed, Prompt: "summarize fixture",
		})
		var providerErr *attempt.ProviderError
		if !errors.As(err, &providerErr) || providerErr.Reason() != leaf.ProviderErrorReason ||
			sender.count() != 1 {
			t.Fatalf("one-hop failure = %v, sends=%d", err, sender.count())
		}
	})

	t.Run("fallback disabled does not send again", func(t *testing.T) {
		t.Parallel()
		raw := fallbackCmdConfigRaw(false, "deepseek", "[\"deepseek\", \"openrouter\"]")
		cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeConfig: %v", err)
		}
		sender := &fallbackCmdSender{}
		provider := newFallbackCmdBroker(t, cfg, sender)
		_, err = provider.Complete(t.Context(), daemon.AdmittedCompletion{
			AttemptID: "cmd-fallback-3", TraceID: "cmd-fallback-trace-3",
			Mode: attempt.WorkerModeSandboxed, Prompt: "summarize fixture",
		})
		var providerErr *attempt.ProviderError
		if !errors.As(err, &providerErr) || providerErr.Reason() != leaf.ProviderErrorReason ||
			sender.count() != 1 {
			t.Fatalf("disabled fallback failure = %v, sends=%d", err, sender.count())
		}
	})
}
