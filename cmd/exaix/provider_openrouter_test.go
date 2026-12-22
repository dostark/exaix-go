//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	openRouterPromptText = "price this openrouter completion"
	openRouterRepeats    = 2
)

type openRouterConfigSpec struct {
	APIKeyEnv     string
	AllowNet      bool
	Registered    bool
	Routing       string
	MaxTokens     int
	MaxCostPerDay float64
}

func openRouterConfigFromSpec(spec openRouterConfigSpec) string {
	var b strings.Builder
	b.WriteString("[system]\nroot = \".\"\n")
	if spec.AllowNet {
		b.WriteString("allow_net = [\"openrouter.ai\"]\n")
	}
	b.WriteString("[ai]\nprovider = \"openrouter\"\n")
	if spec.MaxTokens > 0 {
		fmt.Fprintf(&b, "max_tokens = %d\n", spec.MaxTokens)
	}
	b.WriteString("[ai_openrouter]\n")
	fmt.Fprintf(&b, "api_key_env = %q\n", spec.APIKeyEnv)
	b.WriteString(spec.Routing)
	if spec.MaxCostPerDay > 0 {
		fmt.Fprintf(&b, "[rate_limiting]\nmax_cost_per_day = %g\n", spec.MaxCostPerDay)
	}
	if spec.Registered {
		b.WriteString("[[security.egress.destinations]]\nid = \"openrouter\"\norigin = \"https://openrouter.ai\"\n" +
			"purposes = [\"generation\"]\nmax_classification = \"internal\"\n")
	}
	return b.String()
}

type openRouterDaemonResult struct {
	rows       []journalstore.ActivityRow
	completion attempt.ProviderCompletion
	err        error
	logs       string
}

func runOpenRouterThroughDaemon(
	t *testing.T, rawConfig string, senderOpts egress.SenderOptions, call daemon.AdmittedCompletion,
) openRouterDaemonResult {
	t.Helper()
	decoded, err := schemas.DecodeConfig([]byte(rawConfig), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.db")
	store, err := journalstore.Open(journalPath, journalstore.Options{Create: true})
	if err != nil {
		t.Fatalf("journalstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	startup := l1.StartupConfig{Config: decoded, Generation: "openrouter-gen-1"}
	provider, err := openDaemonProviderWithEgress(
		startup, dir, 0, store, logger, time.Now, senderOpts,
	)
	if err != nil {
		t.Fatalf("openDaemonProviderWithEgress: %v", err)
	}
	call = completeOpenRouterCall(t, call)
	completion, completeErr := provider.broker.Complete(t.Context(), call)
	queryStore, err := journalstore.OpenQuery(t.Context(), journalPath, journalstore.QueryOptions{})
	if err != nil {
		t.Fatalf("OpenQuery: %v", err)
	}
	defer func() { _ = queryStore.Close() }()
	rows, err := queryStore.List(
		t.Context(), journalstore.ActivityFilter{Limit: journalstore.DefaultListLimit},
		journalstore.ListOptions{},
	)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return openRouterDaemonResult{rows: rows, completion: completion, err: completeErr, logs: logs.String()}
}

func completeOpenRouterCall(t *testing.T, call daemon.AdmittedCompletion) daemon.AdmittedCompletion {
	t.Helper()
	if call.AttemptID == "" {
		call.AttemptID = "attempt-openrouter"
	}
	if call.TraceID == "" {
		traceID, err := newUUIDv4()
		if err != nil {
			t.Fatal(err)
		}
		call.TraceID = traceID
	}
	if call.Mode == "" {
		call.Mode = attempt.WorkerModeSandboxed
	}
	if call.Prompt == "" {
		call.Prompt = openRouterPromptText
	}
	if call.Task == "" {
		call.Task = daemon.AttemptTaskComplete
	}
	return call
}

func TestBuiltBinaryPlansWithOpenRouter(t *testing.T) {
	t.Run("openrouter route", assertOpenRouterBuiltPlan)
	t.Run("compatible routes unchanged", func(t *testing.T) {
		t.Run("local-test", assertLocalCompatibleBuiltRoute)
		t.Run("deepseek", assertDeepSeekCompatibleBuiltRoute)
		t.Run("openai-chat", assertOpenAIChatCompatibleBuiltRoute)
	})
}

func assertOpenRouterBuiltPlan(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	const apiKeyEnv = "MY_OPENROUTER_KEY"
	t.Setenv(apiKeyEnv, pricingTestSecret)
	ps := startPinnedPricingTLS(t, "openrouter.ai", pricingCompletionJSON("openai/gpt-4o-mini", 10, 5, 0))
	raw := openRouterConfigFromSpec(openRouterConfigSpec{
		APIKeyEnv: apiKeyEnv, AllowNet: true, Registered: true,
	})
	res := runOpenRouterThroughDaemon(
		t, raw, ps.senderOpts,
		daemon.AdmittedCompletion{Task: daemon.AttemptTaskPlan, Prompt: "plan openrouter"},
	)
	if res.err != nil || res.completion.Content != "priced ok" || ps.hits.Load() != 1 {
		t.Fatalf("openrouter completion = %+v, %v, hits=%d", res.completion, res.err, ps.hits.Load())
	}
	if ps.lastReqModel.Load() != "openai/gpt-4o-mini" {
		t.Fatalf("openrouter request model = %v", ps.lastReqModel.Load())
	}
	var allowed *journalstore.ActivityRow
	for i := range res.rows {
		if strings.Contains(res.rows[i].Payload, pricingTestSecret) {
			t.Fatal("openrouter key appeared in journal row")
		}
		if res.rows[i].ActionType == daemon.EventEgressAllowed {
			allowed = &res.rows[i]
		}
	}
	if strings.Contains(res.logs, pricingTestSecret) {
		t.Fatal("openrouter key appeared in logs")
	}
	if allowed == nil {
		t.Fatal("openrouter call did not journal an allowed permit")
	}
	var payload struct {
		ProviderID    string `json:"provider_id"`
		CredentialRef string `json:"credential_ref"`
		Origin        string `json:"origin"`
		Billing       string `json:"billing"`
	}
	if err := json.Unmarshal([]byte(allowed.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ProviderID != "openrouter-openai/gpt-4o-mini" || payload.CredentialRef != apiKeyEnv ||
		payload.Origin != l0.OpenRouterOrigin || payload.Billing != l0.PaidBilling {
		t.Fatalf("allowed permit payload = %+v", payload)
	}
}

func assertLocalCompatibleBuiltRoute(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvCompatTestAPIKey, pricingTestSecret)
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+pricingTestSecret {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(pricingCompletionJSON("compat-fixture-v1", 10, 5, 0)))
	}))
	t.Cleanup(srv.Close)
	res := runOpenRouterThroughDaemon(t, localRealConfig(srv.URL), egress.SenderOptions{}, daemon.AdmittedCompletion{})
	if res.err != nil || res.completion.Content != "priced ok" || hits.Load() != 1 {
		t.Fatalf("local-test completion = %+v, %v, hits=%d", res.completion, res.err, hits.Load())
	}
}

func assertDeepSeekCompatibleBuiltRoute(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvDeepSeekAPIKey, pricingTestSecret)
	ps := startDeepSeekPricingTLS(t, pricingCompletionJSON("deepseek-flash", 10, 5, 0))
	res := runOpenRouterThroughDaemon(
		t, deepSeekRealConfig("provider = \"openai-chat\"\n", ""), ps.senderOpts,
		daemon.AdmittedCompletion{},
	)
	if res.err != nil || res.completion.Content != "priced ok" || ps.hits.Load() != 1 {
		t.Fatalf("deepseek completion = %+v, %v, hits=%d", res.completion, res.err, ps.hits.Load())
	}
}

func assertOpenAIChatCompatibleBuiltRoute(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvOpenAIAPIKey, pricingTestSecret)
	ps := startPinnedPricingTLS(t, "api.openai.com", pricingCompletionJSON("gpt-6-luna", 10, 5, 0))
	raw := "[system]\nroot = \".\"\nallow_net = [\"api.openai.com\"]\n" +
		"[ai]\nprovider = \"openai-chat\"\nmodel = \"gpt-6-luna\"\n" +
		"[ai.compatible]\nprofile = \"openai\"\n" +
		"[[security.egress.destinations]]\nid = \"openai\"\norigin = \"https://api.openai.com\"\n" +
		"purposes = [\"generation\"]\nmax_classification = \"internal\"\n"
	res := runOpenRouterThroughDaemon(t, raw, ps.senderOpts, daemon.AdmittedCompletion{})
	if res.err != nil || res.completion.Content != "priced ok" || ps.hits.Load() != 1 {
		t.Fatalf("openai-chat completion = %+v, %v, hits=%d", res.completion, res.err, ps.hits.Load())
	}
}

func journalReasonRows(
	t *testing.T, rows []journalstore.ActivityRow, action string, want leaf.ProviderReason,
) []journalstore.ActivityRow {
	t.Helper()
	var matched []journalstore.ActivityRow
	for _, row := range rows {
		if row.ActionType != action {
			continue
		}
		if strings.Contains(row.Payload, `"reason":"`+string(want)+`"`) {
			matched = append(matched, row)
		}
	}
	return matched
}

func assertNoAllowedRows(t *testing.T, rows []journalstore.ActivityRow) {
	t.Helper()
	for _, row := range rows {
		if row.ActionType == daemon.EventEgressAllowed {
			t.Fatalf("refused request journaled an allowed permit: %s", row.Payload)
		}
	}
}

func assertOpenRouterRefusalTwice(
	t *testing.T,
	raw string,
	senderOpts egress.SenderOptions,
	call daemon.AdmittedCompletion,
	ps *pricingServer,
	action string,
	want leaf.ProviderReason,
) {
	t.Helper()
	ids := make([]string, 0, openRouterRepeats)
	for range openRouterRepeats {
		res := runOpenRouterThroughDaemon(t, raw, senderOpts, call)
		if budgetReason(res.err) != want {
			t.Fatalf("refusal = %v, want %s", res.err, want)
		}
		assertNoAllowedRows(t, res.rows)
		matched := journalReasonRows(t, res.rows, action, want)
		if len(matched) != 1 {
			t.Fatalf("reason rows = %+v, want one %s row", matched, action)
		}
		ids = append(ids, matched[0].ID)
	}
	if ps.hits.Load() != 0 || ids[0] == ids[1] {
		t.Fatalf("hits=%d refusal ids=%v", ps.hits.Load(), ids)
	}
}

func TestOpenRouterRefusedDestinationSendsNothing(t *testing.T) {
	unsetSelectionEnv(t)
	ps := startPinnedPricingTLS(t, "openrouter.ai", pricingCompletionJSON("openai/gpt-4o-mini", 10, 5, 0))
	t.Run("missing destination", func(t *testing.T) {
		raw := openRouterConfigFromSpec(openRouterConfigSpec{
			APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: true, Registered: false,
		})
		assertOpenRouterRefusalTwice(
			t, raw, ps.senderOpts, daemon.AdmittedCompletion{},
			ps, daemon.EventEgressDenied, leaf.ProviderDestinationUnregistered,
		)
	})
	t.Run("missing allow_net", func(t *testing.T) {
		raw := openRouterConfigFromSpec(openRouterConfigSpec{
			APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: false, Registered: true,
		})
		assertOpenRouterRefusalTwice(
			t, raw, ps.senderOpts, daemon.AdmittedCompletion{},
			ps, daemon.EventEgressDenied, leaf.ProviderNetPermissionDenied,
		)
	})
	t.Run("privacy refused", func(t *testing.T) {
		raw := openRouterConfigFromSpec(openRouterConfigSpec{
			APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: true, Registered: true,
		})
		assertOpenRouterRefusalTwice(
			t, raw, ps.senderOpts,
			daemon.AdmittedCompletion{Classification: leaf.DataClassificationRestricted},
			ps, daemon.EventEgressDenied, leaf.ProviderFallbackPrivacyUnenforceable,
		)
	})
	t.Run("paid cap cannot be bypassed", func(t *testing.T) {
		raw := openRouterConfigFromSpec(openRouterConfigSpec{
			APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: true, Registered: true,
			MaxTokens: 50_000, MaxCostPerDay: 0.01,
		})
		assertOpenRouterRefusalTwice(
			t, raw, ps.senderOpts, daemon.AdmittedCompletion{},
			ps, daemon.EventProviderAdmissionRefused, leaf.ProviderBudgetExceeded,
		)
	})
}
