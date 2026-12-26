package main

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	budgetOpenAIHost = "api.openai.com"
	budgetLunaModel  = "gpt-6-luna"
	budgetCapLine    = "[rate_limiting]\nmax_cost_per_day = 1\n"
	// DeepSeek Flash output of $0.9984. The next default estimate of 2000 output tokens adds $0.0024,
	// which passes the $1 cap.
	budgetNearCap     = 832_000
	budgetNearCapNUSD = 998_400_000
	// DeepSeek Flash output of $0.7992, which leaves $0.2008 of a $1 cap.
	budgetEighty = 666_000
)

// budgetJournal is one journal file that several daemon runs open in turn.
type budgetJournal struct {
	t     *testing.T
	dir   string
	store *journalstore.Store
	clock func() time.Time
}

func newBudgetJournal(t *testing.T) *budgetJournal {
	t.Helper()
	dir := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.Local)
	return openBudgetJournal(t, dir, filepath.Join(dir, "journal.db"), func() time.Time { return now })
}

// openBudgetJournal creates the journal at path for runs whose workspace root is dir.
func openBudgetJournal(t *testing.T, dir, path string, clock func() time.Time) *budgetJournal {
	t.Helper()
	store, err := journalstore.Open(path, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &budgetJournal{t: t, dir: dir, store: store, clock: clock}
}

// run starts a provider from the decoded configuration over the shared journal and completes one call.
func (j *budgetJournal) run(rawConfig string, server *pricingServer) error {
	j.t.Helper()
	decoded, err := schemas.DecodeConfig([]byte(rawConfig), schemas.DefaultLimits())
	if err != nil {
		j.t.Fatal(err)
	}
	startup := l1.StartupConfig{Config: decoded, Generation: "budget-gen-1"}
	provider, err := openDaemonProviderWithSource(
		startup, j.dir, 0, newCheckpointedJournal(j.store, nil),
		slog.New(slog.DiscardHandler), j.clock, nil, server.senderOpts,
	)
	if err != nil {
		j.t.Fatal(err)
	}
	traceID, err := newUUIDv4()
	if err != nil {
		j.t.Fatal(err)
	}
	_, err = provider.broker.Complete(j.t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-budget", TraceID: traceID, Mode: attempt.WorkerModeSandboxed, Prompt: pricingPromptText,
	})
	return err
}

func (j *budgetJournal) usage() l0.DailyUsage {
	j.t.Helper()
	now := j.clock()
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	to := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	usage, err := j.store.DailyUsage(j.t.Context(), now.Format(time.DateOnly), from.UTC(), to.UTC())
	if err != nil {
		j.t.Fatal(err)
	}
	return usage
}

func budgetReason(err error) leaf.ProviderReason {
	if providerErr, ok := errors.AsType[*attempt.ProviderError](err); ok {
		return providerErr.Reason()
	}
	return ""
}

func deepSeekBudgetServer(t *testing.T, completionTokens int) *pricingServer {
	t.Helper()
	t.Setenv(credential.EnvDeepSeekAPIKey, pricingTestSecret)
	return startDeepSeekPricingTLS(t, pricingCompletionJSON("deepseek-flash", 0, completionTokens, 0))
}

func deepSeekBudgetConfig(rateLimiting string) string {
	return deepSeekRealConfig("provider = \"openai-chat\"\n", "") + rateLimiting
}

func openAIBudgetConfig(maxTokens int) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[ai]
provider = "openai-chat"
max_tokens = %d
[ai.compatible]
profile = "openai"
[[security.egress.destinations]]
id = "openai"
origin = %q
purposes = ["generation"]
max_classification = "internal"
`, budgetOpenAIHost, maxTokens, "https://"+budgetOpenAIHost) + budgetCapLine
}

// TestDailyCapSurvivesRestart checks that spend journaled by one run refuses the next run before send.
func TestDailyCapSurvivesRestart(t *testing.T) {
	unsetSelectionEnv(t)
	journal := newBudgetJournal(t)
	server := deepSeekBudgetServer(t, budgetNearCap)
	if err := journal.run(deepSeekBudgetConfig(budgetCapLine), server); err != nil {
		t.Fatalf("first run: %v", err)
	}
	err := journal.run(deepSeekBudgetConfig(budgetCapLine), server)
	if budgetReason(err) != leaf.ProviderBudgetExceeded || server.hits.Load() != 1 {
		t.Fatalf("second run = %v after %d sends, want budget_exceeded before send", err, server.hits.Load())
	}
}

// TestRateLimitingDisabledKeepsLedger checks that disabled windows still journal the paid ledger and paid cap.
func TestRateLimitingDisabledKeepsLedger(t *testing.T) {
	unsetSelectionEnv(t)
	journal := newBudgetJournal(t)
	server := deepSeekBudgetServer(t, budgetNearCap)
	disabled := deepSeekBudgetConfig("[rate_limiting]\nenabled = false\nmax_cost_per_day = 0.5\n")
	if err := journal.run(disabled, server); err != nil {
		t.Fatalf("first run: %v", err)
	}
	err := journal.run(disabled, server)
	if budgetReason(err) != leaf.ProviderBudgetExceeded || server.hits.Load() != 1 {
		t.Fatalf("second run = %v after %d sends, want budget_exceeded while rate limiting is disabled",
			err, server.hits.Load())
	}
	usage := journal.usage()
	if usage.ChargedNUSD != budgetNearCapNUSD || usage.UnknownCalls != 0 ||
		len(usage.Unresolved) != 0 {
		t.Fatalf("usage = %+v, want one charged $0.9984 call", usage)
	}
}

// TestSharedPaidCapAcrossProvidersAndRestart checks one paid budget across a provider switch and restarts.
func TestSharedPaidCapAcrossProvidersAndRestart(t *testing.T) {
	unsetSelectionEnv(t)
	t.Run("provider switch", testPaidCapAcrossProviders)
	t.Run("killed daemon", testKilledDaemonBlocksCappedDay)
}

func testPaidCapAcrossProviders(t *testing.T) {
	journal := newBudgetJournal(t)
	if err := journal.run(deepSeekBudgetConfig(budgetCapLine), deepSeekBudgetServer(t, budgetEighty)); err != nil {
		t.Fatalf("DeepSeek run: %v", err)
	}
	t.Setenv(credential.EnvOpenAIAPIKey, pricingTestSecret)
	luna := startPinnedPricingTLS(t, budgetOpenAIHost, pricingCompletionJSON(budgetLunaModel, 10, 10, 0))
	// Output costs $0.50 per 1M tokens on this route, so these limits estimate about $0.21 and $0.20.
	err := journal.run(openAIBudgetConfig(420_000), luna)
	if budgetReason(err) != leaf.ProviderBudgetExceeded || luna.hits.Load() != 0 {
		t.Fatalf("$0.21 estimate = %v after %d sends, want budget_exceeded before send", err, luna.hits.Load())
	}
	if err = journal.run(openAIBudgetConfig(400_000), luna); err != nil || luna.hits.Load() != 1 {
		t.Fatalf("$0.20 estimate = %v after %d sends, want one admitted send", err, luna.hits.Load())
	}
}

func testKilledDaemonBlocksCappedDay(t *testing.T) {
	journal := newBudgetJournal(t)
	now := journal.clock()
	day := now.Format(time.DateOnly)
	permit := fmt.Appendf(nil, `{"attempt_id":"attempt-killed","ordinal":1,"call_id":"killed-call",`+
		`"billing":%q,"profile":"deepseek","estimate_nusd":2400000,"budget_day":%q,"outcome":"allowed"}`,
		l0.PaidBilling, day)
	started := []byte(`{"provider":"deepseek"}`)
	permitRow := l1.JournalInput{
		ID: "killed-permit", TraceID: "killed-trace", Actor: "daemon", ActionType: daemon.EventEgressAllowed,
		Payload: permit, Timestamp: now.UTC(),
	}
	startedRow := l1.JournalInput{
		ID: "killed-started", TraceID: "killed-trace", Actor: "daemon", ActionType: l0.CompatibleCallStarted,
		Payload: started, Timestamp: now.UTC(),
	}
	if _, err := journal.store.AppendInputs(t.Context(), []l1.JournalInput{permitRow, startedRow}); err != nil {
		t.Fatal(err)
	}
	server := deepSeekBudgetServer(t, 10)
	err := journal.run(deepSeekBudgetConfig(budgetCapLine), server)
	if budgetReason(err) != leaf.ProviderPricingUnavailable || server.hits.Load() != 0 {
		t.Fatalf("same day = %v after %d sends, want pricing_unavailable before send", err, server.hits.Load())
	}
	next := now.AddDate(0, 0, 1)
	journal.clock = func() time.Time { return next }
	if err = journal.run(deepSeekBudgetConfig(budgetCapLine), server); err != nil || server.hits.Load() != 1 {
		t.Fatalf("next day = %v after %d sends, want one admitted send", err, server.hits.Load())
	}
}
