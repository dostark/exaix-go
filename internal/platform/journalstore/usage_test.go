package journalstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // The local-day cases need a zone with a daylight saving change on every host.

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// usageDay is 2026-03-29 in Europe/Berlin, a 23-hour day. Clocks move from 02:00 to 03:00.
const usageDay = "2026-03-29"

type usageRows struct {
	t      *testing.T
	inputs []l1.JournalInput
}

func localDayBounds(t *testing.T) (from, to time.Time) {
	t.Helper()
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	start, err := time.ParseInLocation(time.DateOnly, usageDay, zone)
	if err != nil {
		t.Fatal(err)
	}
	end := time.Date(start.Year(), start.Month(), start.Day()+1, 0, 0, 0, 0, zone)
	if hours := end.Sub(start).Hours(); hours != 23 {
		t.Fatalf("%s lasts %v hours, want the 23-hour change day", usageDay, hours)
	}
	return start.UTC(), end.UTC()
}

func (r *usageRows) add(action string, at time.Time, payload map[string]any) {
	r.t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		r.t.Fatal(err)
	}
	input := appendInput(fmt.Sprintf("usage-%d", len(r.inputs)+1), "usage-trace")
	input.ActionType, input.Payload, input.Timestamp = action, encoded, at
	r.inputs = append(r.inputs, input)
}

// reserve adds an ordinal-1 paid permit with its reservation fields.
func (r *usageRows) reserve(id, profile, day string, at time.Time) {
	r.t.Helper()
	r.reserveDestination(id, profile, day, "", at)
}

// reserveDestination adds an ordinal-1 paid permit with an optional destination attribution.
func (r *usageRows) reserveDestination(id, profile, day, destinationID string, at time.Time) {
	r.t.Helper()
	payload := map[string]any{
		"ordinal": 1, "call_id": id, "billing": l0.PaidBilling, "profile": profile,
		"estimate_nusd": 1000, "budget_day": day, "outcome": "allowed",
	}
	if destinationID != "" {
		payload["destination_id"] = destinationID
	}
	r.add(daemon.EventEgressAllowed, at, payload)
}

func (r *usageRows) settle(id, day, outcome string, cost any, at time.Time) {
	r.t.Helper()
	payload := map[string]any{"call_id": id, "budget_day": day, "outcome": outcome}
	if cost != nil {
		payload["cost_nusd"] = cost
		if outcome == l0.SettlementCharged {
			payload["reserved_nusd"] = cost
		}
	}
	r.add(daemon.EventProviderCallSettled, at, payload)
}

func (r *usageRows) usage(from, to time.Time) l0.DailyUsage {
	r.t.Helper()
	store := createdJournal(r.t)
	if _, err := store.AppendInputs(r.t.Context(), r.inputs); err != nil {
		r.t.Fatal(err)
	}
	got, err := store.DailyUsage(r.t.Context(), usageDay, from, to)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

// TestDailyUsageSumsLocalDay checks the day attribution of paid reservations and their charged settlements.
func TestDailyUsageSumsLocalDay(t *testing.T) {
	from, to := localDayBounds(t)
	rows := &usageRows{t: t}
	rows.reserve("deepseek-call", "deepseek", usageDay, from.Add(time.Hour))
	rows.settle("deepseek-call", usageDay, l0.SettlementCharged, 300_000_000, from.Add(2*time.Hour))
	rows.reserve("openai-call", "openai", usageDay, from.Add(3*time.Hour))
	rows.settle("openai-call", usageDay, l0.SettlementCharged, 200_000_000, from.Add(4*time.Hour))
	rows.add(daemon.EventEgressAllowed, from.Add(5*time.Hour), map[string]any{"ordinal": 2, "call_id": "openai-call"})
	rows.reserve("before-midnight", "deepseek", usageDay, to.Add(-time.Minute))
	rows.settle("before-midnight", usageDay, l0.SettlementCharged, 100, to.Add(5*time.Minute))
	rows.reserve("stamped-after-midnight", "deepseek", usageDay, to.Add(2*time.Minute))
	rows.settle("stamped-after-midnight", usageDay, l0.SettlementCharged, 50, to.Add(3*time.Minute))
	rows.reserve("previous-day", "deepseek", "2026-03-28", from.Add(-10*time.Minute))
	rows.settle("previous-day", "2026-03-28", l0.SettlementCharged, 7_000, from.Add(-5*time.Minute))
	rows.reserve("next-day", "deepseek", "2026-03-30", to.Add(time.Hour))
	rows.settle("next-day", "2026-03-30", l0.SettlementCharged, 9_000, to.Add(2*time.Hour))
	rows.reserve("outside-window", "deepseek", usageDay, from.Add(-30*time.Hour))
	rows.settle("outside-window", usageDay, l0.SettlementCharged, 11_000, from.Add(time.Minute))
	rows.add("test.action", from.Add(time.Hour), map[string]any{
		"ordinal": 1, "call_id": "other-action", "billing": l0.PaidBilling, "budget_day": usageDay,
	})
	rows.settle("other-action", usageDay, l0.SettlementCharged, 13_000, from.Add(2*time.Hour))
	rows.settle("never-reserved", usageDay, l0.SettlementCharged, 17_000, from.Add(time.Hour))
	rows.add(daemon.EventEgressAllowed, from.Add(6*time.Hour), map[string]any{
		"ordinal": 1, "call_id": "local-test-call", "profile": "local-test", "budget_day": usageDay,
	})
	rows.add(l0.CompatibleUsageRecorded, from.Add(6*time.Hour), map[string]any{"cost_usd": 4.5})
	rows.add(l0.CompatibleCallCompleted, from.Add(6*time.Hour), map[string]any{"cost_usd": 0.25})

	want := l0.DailyUsage{ChargedNUSD: 300_000_000 + 200_000_000 + 100 + 50}
	if got := rows.usage(from, to); got.ChargedNUSD != want.ChargedNUSD || got.UnknownCalls != 0 ||
		len(got.Unresolved) != 0 {
		t.Fatalf("DailyUsage = %+v, want %+v", got, want)
	}
}

// TestDailyUsageCountsUnknownAndUnresolved checks unknown settlements, unsettled reservations
// and permits without billing.
func TestDailyUsageCountsUnknownAndUnresolved(t *testing.T) {
	from, to := localDayBounds(t)
	rows := &usageRows{t: t}
	rows.reserve("unknown-call", "deepseek", usageDay, from.Add(time.Hour))
	rows.settle("unknown-call", usageDay, l0.SettlementUnknown, nil, from.Add(2*time.Hour))
	rows.reserve("charged-without-cost", "openai", usageDay, from.Add(time.Hour))
	rows.settle("charged-without-cost", usageDay, l0.SettlementCharged, nil, from.Add(2*time.Hour))
	rows.reserve("released-call", "deepseek", usageDay, from.Add(time.Hour))
	rows.settle("released-call", usageDay, l0.SettlementReleased, 0, from.Add(2*time.Hour))
	rows.reserve("unsettled-b", "deepseek", usageDay, from.Add(3*time.Hour))
	rows.reserve("unsettled-a", "openai", usageDay, from.Add(4*time.Hour))
	rows.reserve("charged-call", "deepseek", usageDay, from.Add(5*time.Hour))
	rows.settle("charged-call", usageDay, l0.SettlementCharged, 42, from.Add(6*time.Hour))
	rows.add(daemon.EventEgressAllowed, from.Add(time.Hour), map[string]any{
		"ordinal": 1, "call_id": "no-billing", "budget_day": usageDay,
	})

	got := rows.usage(from, to)
	wantUnresolved := []string{"unsettled-a", "unsettled-b"}
	if got.ChargedNUSD != 42 || got.UnknownCalls != 2 || !slices.Equal(got.Unresolved, wantUnresolved) {
		t.Fatalf("DailyUsage = %+v, want 42 nUSD charged, 2 unknown and unsettled-a, unsettled-b unresolved", got)
	}
}

// TestDailyUsageFoldsPerDestination checks the per-destination and unattributed paid totals.
func TestDailyUsageFoldsPerDestination(t *testing.T) {
	from, to := localDayBounds(t)
	rows := &usageRows{t: t}
	rows.reserveDestination("deepseek-charged", "deepseek", usageDay, "deepseek", from.Add(time.Hour))
	rows.settle("deepseek-charged", usageDay, l0.SettlementCharged, 100, from.Add(2*time.Hour))
	rows.reserveDestination("deepseek-unknown", "deepseek", usageDay, "deepseek", from.Add(3*time.Hour))
	rows.settle("deepseek-unknown", usageDay, l0.SettlementCharged, nil, from.Add(4*time.Hour))
	rows.reserveDestination("deepseek-released", "deepseek", usageDay, "deepseek", from.Add(5*time.Hour))
	rows.settle("deepseek-released", usageDay, l0.SettlementReleased, 0, from.Add(6*time.Hour))
	rows.reserveDestination("openai-unknown", "openai", usageDay, "openai", from.Add(7*time.Hour))
	rows.settle("openai-unknown", usageDay, l0.SettlementUnknown, nil, from.Add(8*time.Hour))
	rows.reserveDestination("openai-unsettled", "openai", usageDay, "openai", from.Add(9*time.Hour))
	rows.reserveDestination("unattributed", "deepseek", usageDay, "", from.Add(10*time.Hour))
	rows.settle("unattributed", usageDay, l0.SettlementCharged, 40, from.Add(11*time.Hour))

	got := rows.usage(from, to)
	assertDailyUsageByDestination(t, got)
}

func assertDailyUsageByDestination(t *testing.T, got l0.DailyUsage) {
	t.Helper()
	assertDestinationTotals(t, got)
	assertDestinationOverrides(t, got)
}

func assertDestinationTotals(t *testing.T, got l0.DailyUsage) {
	t.Helper()
	if got.ChargedNUSD != 140 || got.UnknownCalls != 2 || !slices.Equal(got.Unresolved, []string{"openai-unsettled"}) {
		t.Fatalf("DailyUsage = %+v, want 140 charged, 2 unknown and openai-unsettled unresolved", got)
	}
	deepseek := got.ByDestination["deepseek"]
	if deepseek.ChargedNUSD != 100 || deepseek.UnknownCalls != 1 || len(deepseek.Unresolved) != 0 {
		t.Fatalf("deepseek usage = %+v, want charged 100 and one unknown", deepseek)
	}
	openai := got.ByDestination["openai"]
	if openai.ChargedNUSD != 0 || openai.UnknownCalls != 1 ||
		!slices.Equal(openai.Unresolved, []string{"openai-unsettled"}) {
		t.Fatalf("openai usage = %+v, want one unknown and openai-unsettled unresolved", openai)
	}
	if got.Unattributed.ChargedNUSD != 40 || got.Unattributed.UnknownCalls != 0 ||
		len(got.Unattributed.Unresolved) != 0 {
		t.Fatalf("unattributed usage = %+v, want charged 40", got.Unattributed)
	}
}

func assertDestinationOverrides(t *testing.T, got l0.DailyUsage) {
	t.Helper()
	if dest := got.ForDestination("deepseek"); dest.ChargedNUSD != 140 || dest.UnknownCalls != 1 ||
		len(dest.Unresolved) != 0 {
		t.Fatalf("ForDestination(deepseek) = %+v, want destination plus unattributed", dest)
	}
	if dest := got.ForDestination("openai"); dest.ChargedNUSD != 40 || dest.UnknownCalls != 1 ||
		!slices.Equal(dest.Unresolved, []string{"openai-unsettled"}) {
		t.Fatalf("ForDestination(openai) = %+v, want destination plus unattributed", dest)
	}
}

// TestHistoricalPaidRowsStillCount checks historical unattributed charges remain in the workspace total and count
// conservatively for each destination cap across a store restart.
func TestHistoricalPaidRowsStillCount(t *testing.T) {
	from, to := localDayBounds(t)
	path := filepath.Join(t.TempDir(), "journal.db")
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, Create: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := &usageRows{t: t}
	rows.reserveDestination("historical-a", "deepseek", usageDay, "", from.Add(time.Hour))
	rows.settle("historical-a", usageDay, l0.SettlementCharged, 70, from.Add(2*time.Hour))
	rows.reserveDestination("historical-b", "openai", usageDay, "", from.Add(3*time.Hour))
	rows.settle("historical-b", usageDay, l0.SettlementCharged, 15, from.Add(4*time.Hour))
	rows.reserveDestination("current-deepseek", "deepseek", usageDay, "deepseek", from.Add(5*time.Hour))
	rows.settle("current-deepseek", usageDay, l0.SettlementCharged, 30, from.Add(6*time.Hour))
	if _, err = store.AppendInputs(t.Context(), rows.inputs); err != nil {
		t.Fatal(err)
	}
	got, err := store.DailyUsage(t.Context(), usageDay, from, to)
	if err != nil {
		t.Fatal(err)
	}
	assertHistoricalUsage(t, got)
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL})
	if err != nil {
		t.Fatalf("reopen journal: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	after, err := reopened.DailyUsage(t.Context(), usageDay, from, to)
	if err != nil {
		t.Fatal(err)
	}
	assertHistoricalUsage(t, after)
}

func assertHistoricalUsage(t *testing.T, got l0.DailyUsage) {
	t.Helper()
	if got.ChargedNUSD != 115 || got.UnknownCalls != 0 || len(got.Unresolved) != 0 {
		t.Fatalf("DailyUsage = %+v, want 115 charged across historical and current rows", got)
	}
	if got.ByDestination["deepseek"].ChargedNUSD != 30 {
		t.Fatalf("deepseek usage = %+v, want 30", got.ByDestination["deepseek"])
	}
	if got.Unattributed.ChargedNUSD != 85 {
		t.Fatalf("unattributed usage = %+v, want 85", got.Unattributed)
	}
	if dest := got.ForDestination("deepseek"); dest.ChargedNUSD != 115 {
		t.Fatalf("ForDestination(deepseek) = %+v, want conservative 115", dest)
	}
	if dest := got.ForDestination("openai"); dest.ChargedNUSD != 85 {
		t.Fatalf("ForDestination(openai) = %+v, want historical 85", dest)
	}
}

const fallbackLedgerDay = "2026-12-22"

type fallbackLedgerPermit struct {
	Ordinal       int    `json:"ordinal"`
	CallID        string `json:"call_id"`
	Billing       string `json:"billing"`
	Profile       string `json:"profile"`
	EstimateNUSD  *int64 `json:"estimate_nusd"`
	BudgetDay     string `json:"budget_day"`
	DestinationID string `json:"destination_id"`
}

type fallbackLedgerSettlement struct {
	CallID       string `json:"call_id"`
	BudgetDay    string `json:"budget_day"`
	Outcome      string `json:"outcome"`
	CostNUSD     *int64 `json:"cost_nusd"`
	CostStatus   string `json:"cost_status"`
	CostSource   string `json:"cost_source"`
	ReservedNUSD *int64 `json:"reserved_nusd"`
}

type fallbackLedgerSender struct {
	mu    sync.Mutex
	calls int
	send  func(permit broker.EgressPermit) (daemon.ProviderHTTPResult, error)
}

func (s *fallbackLedgerSender) Send(
	_ context.Context, permit broker.EgressPermit, _ time.Duration,
) (daemon.ProviderHTTPResult, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return s.send(permit)
}

func (s *fallbackLedgerSender) CredentialAvailable(context.Context, string) bool { return true }

func (s *fallbackLedgerSender) SendRound(
	context.Context, broker.EgressPermit,
) (daemon.ProviderRoundHTTPResult, error) {
	return daemon.ProviderRoundHTTPResult{}, errors.New("unexpected round send")
}

func (s *fallbackLedgerSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func fallbackLedgerConfigRaw(maxCostPerDay float64) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["openrouter.ai"]

[agents]
default_model = "balanced"

[models.primary]
provider = "openrouter"
model = "openai/gpt-4o-mini"
max_tokens = 20000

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
max_attempts = 3
[ai_retry.providers.openrouter]
max_attempts = 1
backoff_base_ms = 100

[rate_limiting]
max_cost_per_day = %g

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
`, maxCostPerDay)
}

func fallbackLedgerConfig(t *testing.T, maxCostPerDay float64) schemas.Config {
	t.Helper()
	cfg, err := schemas.DecodeConfig(
		[]byte(fallbackLedgerConfigRaw(maxCostPerDay)), schemas.DefaultLimits(),
	)
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

func openFallbackLedgerBroker(
	t *testing.T, path string, create bool, cfg schemas.Config,
	sender daemon.ProviderSender, nextID *int,
) (*Store, daemon.ProviderBroker) {
	t.Helper()
	opts := Options{JournalMode: leaf.SqliteJournalWAL}
	if create {
		opts.Create = true
	}
	store, err := Open(path, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if create {
		if err = store.EnsureSchema(t.Context()); err != nil {
			t.Fatalf("EnsureSchema: %v", err)
		}
	}
	env := l0.NewSelectionEnv(func(string) (string, bool) { return "", false })
	plan, err := l0.ResolveProviderRoutePlan(cfg, env)
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	selection := l0.PrimarySelection(plan, cfg.AI, env)
	provider, err := daemon.NewProviderBroker(daemon.ProviderConfig{
		Config: cfg, ConfigGeneration: "cfg-fallback-ledger",
		Sender: sender, Journal: store, Usage: store,
		Clock: func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
		NewID: func() (string, error) {
			*nextID++
			return fmt.Sprintf("fallback-ledger-row-%d", *nextID), nil
		},
		Logger: slog.New(slog.DiscardHandler), RoutePlan: plan, Selection: selection,
	})
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}
	return store, provider
}

func fallbackLedgerCall(name string) daemon.AdmittedCompletion {
	return daemon.AdmittedCompletion{
		AttemptID: "fallback-ledger-attempt-" + name,
		TraceID:   "fallback-ledger-trace-" + name,
		Mode:      attempt.WorkerModeSandboxed,
		Prompt:    "summarize fixture",
	}
}

func fallbackLedgerDayBounds() (day string, from, to time.Time) {
	day = fallbackLedgerDay
	from = time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	to = from.Add(24 * time.Hour)
	return day, from, to
}

func fallbackLedgerJournalRows(
	t *testing.T, store *Store,
) ([]fallbackLedgerPermit, []fallbackLedgerSettlement) {
	t.Helper()
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatalf("ChainRows: %v", err)
	}
	var permits []fallbackLedgerPermit
	var settled []fallbackLedgerSettlement
	for _, row := range rows {
		switch row.ActionType {
		case daemon.EventEgressAllowed:
			var permit fallbackLedgerPermit
			if err = json.Unmarshal([]byte(row.Payload), &permit); err != nil {
				t.Fatalf("decode permit: %v", err)
			}
			permits = append(permits, permit)
		case daemon.EventProviderCallSettled:
			var settlement fallbackLedgerSettlement
			if err = json.Unmarshal([]byte(row.Payload), &settlement); err != nil {
				t.Fatalf("decode settlement: %v", err)
			}
			settled = append(settled, settlement)
		}
	}
	return permits, settled
}

//nolint:gocyclo // The paid reservation assertion checks each payload field explicitly.
func assertFallbackPaidPermits(
	t *testing.T, permits []fallbackLedgerPermit, day string,
) string {
	t.Helper()
	if len(permits) != 2 {
		t.Fatalf("permits = %+v, want primary and fallback permits", permits)
	}
	fallback := permits[1]
	if fallback.Ordinal != 2 || fallback.CallID == "" ||
		fallback.Billing != l0.PaidBilling ||
		fallback.Profile != string(schemas.CompatibleProfileOpenRouter) ||
		fallback.DestinationID != "openrouter" || fallback.BudgetDay != day ||
		fallback.EstimateNUSD == nil || *fallback.EstimateNUSD <= 0 {
		t.Fatalf("fallback permit = %+v, want a paid reservation at ordinal 2", fallback)
	}
	primary := permits[0]
	if primary.Ordinal != 1 || primary.CallID == "" || primary.CallID == fallback.CallID ||
		primary.Billing != l0.PaidBilling || primary.BudgetDay != day ||
		primary.EstimateNUSD == nil || *primary.EstimateNUSD <= 0 {
		t.Fatalf("primary permit = %+v, want a paid ordinal-1 reservation", primary)
	}
	return fallback.CallID
}

func fallbackLedgerSettlementFor(
	t *testing.T, settled []fallbackLedgerSettlement, callID string,
) fallbackLedgerSettlement {
	t.Helper()
	for _, row := range settled {
		if row.CallID == callID {
			return row
		}
	}
	t.Fatalf("no settlement for call %q in %+v", callID, settled)
	return fallbackLedgerSettlement{}
}

func assertFallbackLedgerUsage(t *testing.T, usage l0.DailyUsage, chargedNUSD int64) {
	t.Helper()
	if usage.ChargedNUSD != chargedNUSD ||
		usage.ByDestination["openrouter"].ChargedNUSD != chargedNUSD ||
		usage.UnknownCalls != 0 ||
		usage.ByDestination["openrouter"].UnknownCalls != 0 ||
		len(usage.Unresolved) != 0 || len(usage.ByDestination["openrouter"].Unresolved) != 0 {
		t.Fatalf("DailyUsage = %+v, want charged %d and 0 unknown for openrouter",
			usage, chargedNUSD)
	}
}

// TestDailyUsageCountsFallbackHopPaidReservations drives the real broker through a dispatched
// fallback hop and checks the SQLite fold for charged, released and unknown outcomes and restart.
//
//nolint:gocognit,gocyclo // The regression test drives the real broker across three paid outcomes and restart.
func TestDailyUsageCountsFallbackHopPaidReservations(t *testing.T) {
	t.Run("charged fallback hop counts and caps across restart", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "journal.db")
		cfg := fallbackLedgerConfig(t, 0.0125)
		nextID := 0
		sender := &fallbackLedgerSender{}
		sender.send = func(permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "openai/gpt-4o-mini" {
				return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
					Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
				}
			}
			return daemon.ProviderHTTPResult{
				StatusCode: 200, Stage: daemon.ProviderSendStagePostWrite,
				Result: l0.CompatibleChatResult{
					Model: permit.Route().Model, Content: "fallback ok", FinishReason: leaf.ProviderFinishStop,
					Usage: l0.CompatibleChatUsage{PromptTokens: 100, CompletionTokens: 500, TotalTokens: 600},
				},
			}, nil
		}
		store, provider := openFallbackLedgerBroker(t, path, true, cfg, sender, &nextID)
		if _, err := provider.Complete(t.Context(), fallbackLedgerCall("charged")); err != nil {
			t.Fatalf("Complete: %v", err)
		}
		permits, settled := fallbackLedgerJournalRows(t, store)
		fallbackCallID := assertFallbackPaidPermits(t, permits, fallbackLedgerDay)
		fallbackSettlement := fallbackLedgerSettlementFor(t, settled, fallbackCallID)
		if fallbackSettlement.BudgetDay != fallbackLedgerDay ||
			fallbackSettlement.Outcome != l0.SettlementCharged ||
			fallbackSettlement.CostNUSD == nil || *fallbackSettlement.CostNUSD <= 0 {
			t.Fatalf("fallback settlement = %+v, want a charged cost", fallbackSettlement)
		}
		charged := *fallbackSettlement.CostNUSD
		day, from, to := fallbackLedgerDayBounds()
		usage, err := store.DailyUsage(t.Context(), day, from, to)
		if err != nil {
			t.Fatalf("DailyUsage: %v", err)
		}
		assertFallbackLedgerUsage(t, usage, charged)
		if err = store.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		restartedStore, restarted := openFallbackLedgerBroker(t, path, false, cfg, sender, &nextID)
		t.Cleanup(func() { _ = restartedStore.Close() })
		after, err := restartedStore.DailyUsage(t.Context(), day, from, to)
		if err != nil {
			t.Fatalf("DailyUsage after restart: %v", err)
		}
		assertFallbackLedgerUsage(t, after, charged)
		callsBefore := sender.count()
		_, err = restarted.Complete(t.Context(), fallbackLedgerCall("charged-restart"))
		var providerErr *attempt.ProviderError
		if !errors.As(err, &providerErr) || providerErr.Reason() != leaf.ProviderBudgetExceeded {
			t.Fatalf("restart Complete = %v, want budget_exceeded", err)
		}
		if sender.count() != callsBefore {
			t.Fatalf("capped call sent %d extra requests", sender.count()-callsBefore)
		}
	})

	t.Run("released fallback hop stays zero and resolved", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "journal.db")
		cfg := fallbackLedgerConfig(t, 1000)
		nextID := 0
		sender := &fallbackLedgerSender{}
		sender.send = func(broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
				Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
			}
		}
		store, provider := openFallbackLedgerBroker(t, path, true, cfg, sender, &nextID)
		t.Cleanup(func() { _ = store.Close() })
		_, err := provider.Complete(t.Context(), fallbackLedgerCall("released"))
		var providerErr *attempt.ProviderError
		if !errors.As(err, &providerErr) || providerErr.Reason() != leaf.ProviderErrorReason {
			t.Fatalf("Complete = %v, want provider_error", err)
		}
		permits, settled := fallbackLedgerJournalRows(t, store)
		fallbackCallID := assertFallbackPaidPermits(t, permits, fallbackLedgerDay)
		fallbackSettlement := fallbackLedgerSettlementFor(t, settled, fallbackCallID)
		if fallbackSettlement.Outcome != l0.SettlementReleased ||
			fallbackSettlement.CostNUSD == nil || *fallbackSettlement.CostNUSD != 0 {
			t.Fatalf("fallback settlement = %+v, want released cost 0", fallbackSettlement)
		}
		day, from, to := fallbackLedgerDayBounds()
		usage, err := store.DailyUsage(t.Context(), day, from, to)
		if err != nil {
			t.Fatalf("DailyUsage: %v", err)
		}
		assertFallbackLedgerUsage(t, usage, 0)
	})

	t.Run("unknown fallback outcome charges reserved amount", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "journal.db")
		cfg := fallbackLedgerConfig(t, 1000)
		nextID := 0
		sender := &fallbackLedgerSender{}
		sender.send = func(permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			if permit.Route().Model == "openai/gpt-4o-mini" {
				return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
					Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
				}
			}
			return daemon.ProviderHTTPResult{StatusCode: 500, Stage: daemon.ProviderSendStagePostWrite}, nil
		}
		store, provider := openFallbackLedgerBroker(t, path, true, cfg, sender, &nextID)
		t.Cleanup(func() { _ = store.Close() })
		_, err := provider.Complete(t.Context(), fallbackLedgerCall("unknown"))
		var providerErr *attempt.ProviderError
		if !errors.As(err, &providerErr) || providerErr.Reason() != leaf.ProviderOutcomeUnknown {
			t.Fatalf("Complete = %v, want outcome_unknown", err)
		}
		permits, settled := fallbackLedgerJournalRows(t, store)
		fallbackCallID := assertFallbackPaidPermits(t, permits, fallbackLedgerDay)
		fallbackReserved := *permits[1].EstimateNUSD
		fallbackSettlement := fallbackLedgerSettlementFor(t, settled, fallbackCallID)
		if fallbackSettlement.Outcome != l0.SettlementCharged ||
			fallbackSettlement.CostNUSD == nil || *fallbackSettlement.CostNUSD != fallbackReserved ||
			fallbackSettlement.ReservedNUSD == nil || *fallbackSettlement.ReservedNUSD != fallbackReserved ||
			fallbackSettlement.CostStatus != "unknown" ||
			fallbackSettlement.CostSource != l0.UsageCostSourceUnknown {
			t.Fatalf("fallback settlement = %+v, want charged unknown at %d", fallbackSettlement, fallbackReserved)
		}
		day, from, to := fallbackLedgerDayBounds()
		usage, err := store.DailyUsage(t.Context(), day, from, to)
		if err != nil {
			t.Fatalf("DailyUsage: %v", err)
		}
		assertFallbackLedgerUsage(t, usage, fallbackReserved)
	})
}

func assertPostSendSettlements(
	t *testing.T, permits []fallbackLedgerPermit, settled []fallbackLedgerSettlement,
) int64 {
	t.Helper()
	if len(permits) != 2 || len(settled) != 2 {
		t.Fatalf("permits = %d, settled = %d, want 2 each", len(permits), len(settled))
	}
	var wantCharged int64
	for i := range 2 {
		if permits[i].EstimateNUSD == nil || *permits[i].EstimateNUSD <= 0 {
			t.Fatalf("permit %d = %+v, want positive estimate", i, permits[i])
		}
		est := *permits[i].EstimateNUSD
		wantCharged += est
		row := fallbackLedgerSettlementFor(t, settled, permits[i].CallID)
		if row.Outcome != l0.SettlementCharged || row.CostNUSD == nil || *row.CostNUSD != est ||
			row.ReservedNUSD == nil || *row.ReservedNUSD != est ||
			row.CostStatus != "unknown" || row.CostSource != l0.UsageCostSourceUnknown {
			t.Fatalf("settlement %d = %+v, want charged unknown at %d", i, row, est)
		}
	}
	return wantCharged
}

// TestDailyUsageCountsPostSendReservedCharge drives the real SQLite fold on post-send charged rejections,
// settled unknown outcomes and unsettled reservations.
func TestDailyUsageCountsPostSendReservedCharge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.db")
	cfg := fallbackLedgerConfig(t, 1000)
	nextID := 0
	callNum := 0
	sender := &fallbackLedgerSender{}
	sender.send = func(broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		callNum++
		if callNum == 1 {
			return daemon.ProviderHTTPResult{StatusCode: 400, Stage: daemon.ProviderSendStagePostWrite}, nil
		}
		return daemon.ProviderHTTPResult{StatusCode: 500, Stage: daemon.ProviderSendStagePostWrite}, nil
	}
	store, provider := openFallbackLedgerBroker(t, path, true, cfg, sender, &nextID)
	t.Cleanup(func() { _ = store.Close() })
	if _, err := provider.Complete(t.Context(), fallbackLedgerCall("post-send-400")); err == nil {
		t.Fatal("expected post-send 400 error")
	}
	if _, err := provider.Complete(t.Context(), fallbackLedgerCall("post-send-500")); err == nil {
		t.Fatal("expected post-send 500 error")
	}
	permits, settled := fallbackLedgerJournalRows(t, store)
	wantCharged := assertPostSendSettlements(t, permits, settled)
	day, from, to := fallbackLedgerDayBounds()
	unsettled := appendInput("unsettled-permit", "unsettled-trace")
	unsettled.ActionType = daemon.EventEgressAllowed
	unsettled.Timestamp = from.Add(2 * time.Hour)
	unsettled.Payload = []byte(`{"ordinal":1,"call_id":"unsettled-call","billing":"paid",` +
		`"profile":"openrouter","estimate_nusd":1000,"budget_day":"2026-12-22",` +
		`"destination_id":"openrouter","outcome":"allowed"}`)
	if _, err := store.AppendInputs(t.Context(), []l1.JournalInput{unsettled}); err != nil {
		t.Fatal(err)
	}
	usage, err := store.DailyUsage(t.Context(), day, from, to)
	if err != nil {
		t.Fatalf("DailyUsage: %v", err)
	}
	if usage.ChargedNUSD != wantCharged || usage.UnknownCalls != 0 ||
		!slices.Equal(usage.Unresolved, []string{"unsettled-call"}) ||
		usage.ByDestination["openrouter"].ChargedNUSD != wantCharged ||
		!slices.Equal(usage.ByDestination["openrouter"].Unresolved, []string{"unsettled-call"}) {
		t.Fatalf("DailyUsage = %+v, want charged %d and unsettled-call unresolved", usage, wantCharged)
	}
}

func assertValidMixedDailyUsageFold(t *testing.T, from, to time.Time) {
	t.Helper()
	rows := &usageRows{t: t}
	rows.reserveDestination("or-released", "openrouter", usageDay, "openrouter", from.Add(time.Hour))
	rows.settle("or-released", usageDay, l0.SettlementReleased, 0, from.Add(time.Hour+time.Minute))
	rows.reserveDestination("or-partial", "openrouter", usageDay, "openrouter", from.Add(2*time.Hour))
	rows.add(daemon.EventProviderCallSettled, from.Add(2*time.Hour+time.Minute), map[string]any{
		"call_id": "or-partial", "budget_day": usageDay, "outcome": l0.SettlementCharged,
		"cost_nusd": 500, "reserved_nusd": 500,
		"cost_status": l0.UsageCostSourcePartial, "cost_source": l0.UsageCostSourcePartial,
	})
	rows.reserveDestination("ds-unknown-charged", "deepseek", usageDay, "deepseek", from.Add(3*time.Hour))
	rows.add(daemon.EventProviderCallSettled, from.Add(3*time.Hour+time.Minute), map[string]any{
		"call_id": "ds-unknown-charged", "budget_day": usageDay, "outcome": l0.SettlementCharged,
		"cost_nusd": 300, "reserved_nusd": 300,
		"cost_status": "unknown", "cost_source": l0.UsageCostSourceUnknown,
	})
	rows.reserveDestination("or-dup", "openrouter", usageDay, "openrouter", from.Add(4*time.Hour))
	rows.settle("or-dup", usageDay, l0.SettlementCharged, 200, from.Add(4*time.Hour+time.Minute))
	rows.settle("or-dup", usageDay, l0.SettlementReleased, 0, from.Add(4*time.Hour+2*time.Minute))
	rows.reserveDestination("ds-unsettled", "deepseek", usageDay, "deepseek", from.Add(5*time.Hour))

	got := rows.usage(from, to)
	if got.ChargedNUSD != 800 || got.UnknownCalls != 1 ||
		!slices.Equal(got.Unresolved, []string{"ds-unsettled"}) {
		t.Fatalf("DailyUsage = %+v, want charged 800, 1 unknown, ds-unsettled unresolved", got)
	}
	if or := got.ByDestination["openrouter"]; or.ChargedNUSD != 500 || or.UnknownCalls != 1 ||
		len(or.Unresolved) != 0 {
		t.Fatalf("openrouter usage = %+v, want charged 500 and 1 unknown", or)
	}
	if ds := got.ByDestination["deepseek"]; ds.ChargedNUSD != 300 || ds.UnknownCalls != 0 ||
		!slices.Equal(ds.Unresolved, []string{"ds-unsettled"}) {
		t.Fatalf("deepseek usage = %+v, want charged 300 and ds-unsettled unresolved", ds)
	}
}

func assertHostileSQLiteSettlementFold(
	t *testing.T, from, to time.Time, name, payload string, rawSQL bool,
) {
	t.Helper()
	store := createdJournal(t)
	rows := &usageRows{t: t}
	rows.reserveDestination("good", "openrouter", usageDay, "openrouter", from.Add(time.Hour))
	rows.settle("good", usageDay, l0.SettlementCharged, 250, from.Add(time.Hour+time.Minute))
	rows.reserveDestination("hostile", "openrouter", usageDay, "openrouter", from.Add(2*time.Hour))
	if _, err := store.AppendInputs(t.Context(), rows.inputs); err != nil {
		t.Fatal(err)
	}
	stamp := from.Add(2*time.Hour + time.Minute)
	if rawSQL {
		_, err := store.db.ExecContext(t.Context(),
			`INSERT INTO activity (id, trace_id, actor, action_type, payload, timestamp)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			"hostile-raw", "usage-trace", "test", daemon.EventProviderCallSettled,
			payload, stamp.UTC().Format(usageTimeLayout),
		)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		bad := appendInput("hostile-settle", "usage-trace")
		bad.ActionType = daemon.EventProviderCallSettled
		bad.Timestamp = stamp
		bad.Payload = []byte(payload)
		if _, err := store.AppendInputs(t.Context(), []l1.JournalInput{bad}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.DailyUsage(t.Context(), usageDay, from, to)
	if err != nil {
		t.Fatalf("DailyUsage(%s) error: %v", name, err)
	}
	if got.ChargedNUSD != 250 || got.ByDestination["openrouter"].ChargedNUSD != 250 {
		t.Fatalf("DailyUsage(%s) = %+v, want good spend 250 preserved", name, got)
	}
	if got.UnknownCalls == 0 {
		t.Fatalf("DailyUsage(%s) = %+v, want UnknownCalls > 0", name, got)
	}
}

// TestDailyUsageFoldsReleasedChargedUnknownPartialAndDestinationRows checks every valid and hostile
// settlement payload class through the real SQLite fold.
func TestDailyUsageFoldsReleasedChargedUnknownPartialAndDestinationRows(t *testing.T) {
	from, to := localDayBounds(t)
	t.Run("folds valid released charged partial unknown duplicate and unsettled rows", func(t *testing.T) {
		assertValidMixedDailyUsageFold(t, from, to)
	})
	const prefix = `{"call_id":"hostile","budget_day":"2026-03-29",`
	hostileCases := []struct {
		name    string
		payload string
		rawSQL  bool
	}{
		{"negative cost", prefix + `"outcome":"charged","cost_nusd":-5,"reserved_nusd":100}`, false},
		{"missing cost on charged", prefix + `"outcome":"charged","reserved_nusd":100}`, false},
		{"overflow cost", prefix + `"outcome":"charged","cost_nusd":9223372036854775808,"reserved_nusd":100}`, false},
		{"max int64 cost", prefix + `"outcome":"charged","cost_nusd":9223372036854775807,"reserved_nusd":100}`, false},
		{"string cost", prefix + `"outcome":"charged","cost_nusd":"100","reserved_nusd":100}`, false},
		{"float cost", prefix + `"outcome":"charged","cost_nusd":10.5,"reserved_nusd":100}`, false},
		{"missing reserved_nusd on charged", prefix + `"outcome":"charged","cost_nusd":0}`, false},
		{"zero reserved", prefix + `"outcome":"charged","cost_nusd":100,"reserved_nusd":0}`, false},
		{"negative reserved", prefix + `"outcome":"charged","cost_nusd":100,"reserved_nusd":-1}`, false},
		{"released non-zero cost", prefix + `"outcome":"released","cost_nusd":25}`, false},
		{"released missing cost", prefix + `"outcome":"released"}`, false},
		{
			"duplicate cost_nusd key",
			prefix + `"outcome":"charged","cost_nusd":999,"cost_nusd":100,"reserved_nusd":100}`,
			true,
		},
		{"duplicate outcome key", prefix + `"outcome":"unknown","outcome":"released","cost_nusd":0}`, true},
		{"null reserved_nusd", prefix + `"outcome":"charged","cost_nusd":100,"reserved_nusd":null}`, false},
		{"null reserved_nusd on released", prefix + `"outcome":"released","cost_nusd":0,"reserved_nusd":null}`, false},
		{
			"invalid cost_source",
			prefix + `"outcome":"charged","cost_nusd":100,"reserved_nusd":100,"cost_source":"bogus"}`,
			false,
		},
		{
			"invalid cost_status",
			prefix + `"outcome":"charged","cost_nusd":100,"reserved_nusd":100,"cost_status":"bogus"}`,
			false,
		},
		{
			"non-string cost_source",
			prefix + `"outcome":"charged","cost_nusd":100,"reserved_nusd":100,"cost_source":123}`,
			false,
		},
		{
			"non-string cost_status",
			prefix + `"outcome":"charged","cost_nusd":100,"reserved_nusd":100,"cost_status":true}`,
			false,
		},
		{"trailing json tokens", prefix + `"outcome":"released","cost_nusd":0} {"extra":1}`, true},
		{"malformed json", `{broken`, true},
	}
	for _, tc := range hostileCases {
		t.Run("hostile/"+tc.name, func(t *testing.T) {
			assertHostileSQLiteSettlementFold(t, from, to, tc.name, tc.payload, tc.rawSQL)
		})
	}
}

func assertCorruptUsageRowFailsClosed(
	t *testing.T, from, to time.Time, actionType, payload string,
) {
	t.Helper()
	store := createdJournal(t)
	rows := &usageRows{t: t}
	rows.reserveDestination("good", "openrouter", usageDay, "openrouter", from.Add(time.Hour))
	rows.settle("good", usageDay, l0.SettlementCharged, 250, from.Add(time.Hour+time.Minute))
	if _, err := store.AppendInputs(t.Context(), rows.inputs); err != nil {
		t.Fatal(err)
	}
	stamp := from.Add(2 * time.Hour)
	_, err := store.db.ExecContext(t.Context(),
		`INSERT INTO activity (id, trace_id, actor, action_type, payload, timestamp)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		"corrupt-row", "usage-trace", "test", actionType,
		payload, stamp.UTC().Format(usageTimeLayout),
	)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.DailyUsage(t.Context(), usageDay, from, to)
	if err != nil {
		t.Fatalf("DailyUsage error: %v", err)
	}
	if got.ChargedNUSD != 250 || got.ByDestination["openrouter"].ChargedNUSD != 250 {
		t.Fatalf("DailyUsage = %+v, want good spend 250 preserved", got)
	}
	if got.UnknownCalls != 1 || got.Unattributed.UnknownCalls != 1 {
		t.Fatalf("DailyUsage = %+v, want 1 unattributed unknown call", got)
	}
}

// TestDailyUsageFailsClosedOnCorruptPermitsAndEmptySettlementCallID checks that corrupt permit rows
// and empty call_id settlement rows increment unknown calls rather than being silently dropped.
func TestDailyUsageFailsClosedOnCorruptPermitsAndEmptySettlementCallID(t *testing.T) {
	from, to := localDayBounds(t)
	cases := []struct {
		name       string
		actionType string
		payload    string
	}{
		{"malformed permit json", daemon.EventEgressAllowed, `{broken`},
		{"non-object permit json", daemon.EventEgressAllowed, `[]`},
		{
			"paid permit missing call_id",
			daemon.EventEgressAllowed,
			`{"ordinal":1,"billing":"paid","budget_day":"2026-03-29","estimate_nusd":1000}`,
		},
		{
			"paid permit empty call_id",
			daemon.EventEgressAllowed,
			`{"ordinal":1,"call_id":"","billing":"paid","budget_day":"2026-03-29","estimate_nusd":1000}`,
		},
		{
			"paid permit non-text call_id",
			daemon.EventEgressAllowed,
			`{"ordinal":1,"call_id":123,"billing":"paid","budget_day":"2026-03-29","estimate_nusd":1000}`,
		},
		{
			"settlement empty call_id",
			daemon.EventProviderCallSettled,
			`{"call_id":"","budget_day":"2026-03-29","outcome":"charged","cost_nusd":100,"reserved_nusd":100}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertCorruptUsageRowFailsClosed(t, from, to, tc.actionType, tc.payload)
		})
	}
}

// appendToJournal opens the journal at path, appends inputs and closes it.
func appendToJournal(t *testing.T, path string, create bool, inputs []l1.JournalInput) {
	t.Helper()
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, Create: create})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if create {
		if err = store.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = store.AppendInputs(t.Context(), inputs); err != nil {
		t.Fatal(err)
	}
}

// reopenedUsage folds the usage day through a new store on path, as a restarted daemon does.
func reopenedUsage(t *testing.T, path string, from, to time.Time) l0.DailyUsage {
	t.Helper()
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	usage, err := store.DailyUsage(t.Context(), usageDay, from, to)
	if err != nil {
		t.Fatal(err)
	}
	return usage
}

// TestDailyUsageIgnoresNoDuplicateRowsOnRestart checks the fold of a reopened journal: every charged
// call counts once with its destination, a repeated settlement fails closed and a row that is not a
// ledger row adds nothing.
func TestDailyUsageIgnoresNoDuplicateRowsOnRestart(t *testing.T) {
	from, to := localDayBounds(t)
	rows := &usageRows{t: t}
	charged := func(id, profile, destination, source string, cost int, at time.Time) {
		rows.reserveDestination(id, profile, usageDay, destination, at)
		rows.add(daemon.EventProviderCallSettled, at.Add(time.Minute), map[string]any{
			"call_id": id, "budget_day": usageDay, "outcome": l0.SettlementCharged,
			"cost_nusd": cost, "reserved_nusd": cost, "cost_status": source, "cost_source": source,
		})
	}
	charged("partial", "openrouter", "openrouter", l0.UsageCostSourcePartial, 500, from.Add(time.Hour))
	charged("unknown", "deepseek", "deepseek", l0.UsageCostSourceUnknown, 300, from.Add(2*time.Hour))
	// A cost record of a call is not a ledger row, so it must not add spend.
	rows.add("provider.cost", from.Add(3*time.Hour), map[string]any{
		"call_id": "partial", "budget_day": usageDay, "outcome": l0.SettlementCharged, "cost_nusd": 9000,
	})
	path := filepath.Join(t.TempDir(), "journal.db")
	appendToJournal(t, path, true, rows.inputs)
	got := reopenedUsage(t, path, from, to)
	if got.ChargedNUSD != 800 || got.UnknownCalls != 0 || len(got.Unresolved) != 0 ||
		got.ByDestination["openrouter"].ChargedNUSD != 500 || got.ByDestination["deepseek"].ChargedNUSD != 300 {
		t.Fatalf("DailyUsage after restart = %+v, want 500 and 300 charged once", got)
	}
	first := len(rows.inputs)
	rows.settle("partial", usageDay, l0.SettlementCharged, 500, from.Add(4*time.Hour))
	appendToJournal(t, path, false, rows.inputs[first:])
	got = reopenedUsage(t, path, from, to)
	if got.ChargedNUSD != 300 || got.ByDestination["openrouter"].UnknownCalls != 1 ||
		got.ByDestination["openrouter"].ChargedNUSD != 0 {
		t.Fatalf("DailyUsage with a repeated settlement = %+v, want one unknown openrouter call", got)
	}
}
