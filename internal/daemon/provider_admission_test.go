package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	admissionRefused = daemon.EventProviderAdmissionRefused
	callsExceeded    = leaf.ProviderCallsPerMinuteExceeded
	tokensExceeded   = leaf.ProviderTokensPerHourExceeded
	priceUnavailable = leaf.ProviderPricingUnavailable
	budgetExceeded   = leaf.ProviderBudgetExceeded

	nanoUSDPerUSD = int64(1_000_000_000)
)

func admissionSettings(t *testing.T, block string) schemas.RateLimitingConfig {
	t.Helper()
	cfg, err := schemas.DecodeConfig([]byte("[system]\nroot = \".\"\n[rate_limiting]\n"+block), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return cfg.RateLimiting
}

func admissionProviderConfig(
	journal *providerTestJournal, sender *fakeProviderSender, logs *logBuffer, limits schemas.RateLimitingConfig,
) daemon.ProviderConfig {
	cfg := validProviderConfig(journal, sender, logs)
	cfg.Config.RateLimiting = limits
	cfg.Config.AI.Compatible = &schemas.CompatibleChatOverride{Profile: schemas.Set(schemas.CompatibleProfileDeepSeek)}
	cfg.Config.AI.MaxTokens = schemas.Set(50000.0)
	cfg.Config.System.AllowNet = []string{"api.deepseek.com"}
	cfg.Config.Security.Egress.Destinations[0].Origin = "https://api.deepseek.com"
	var ids atomic.Int64
	cfg.NewID = func() (string, error) { return fmt.Sprintf("admission-%d", ids.Add(1)), nil }
	cfg.Clock = func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) }
	cfg.Usage = journal.DailyUsage
	return cfg
}

func admittedProvider(t *testing.T, cfg daemon.ProviderConfig) daemon.ProviderBroker {
	t.Helper()
	provider, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func admissionReply(model string) daemon.ProviderHTTPResult {
	return admissionReplyWithUsage(model, 10, 2)
}

func admissionReplyWithUsage(model string, promptTokens, completionTokens int64) daemon.ProviderHTTPResult {
	return daemon.ProviderHTTPResult{
		StatusCode: providerTestStatusOK,
		Result: l0.CompatibleChatResult{
			Model: model, Content: "verified completion", FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{
				PromptTokens: promptTokens, CompletionTokens: completionTokens,
				TotalTokens: promptTokens + completionTokens,
			},
		},
	}
}

func admissionSender(model string) *fakeProviderSender {
	send := func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		return admissionReply(model), nil
	}
	return &fakeProviderSender{onSend: send}
}

func assertAdmissionRefusal(
	t *testing.T, journal *providerTestJournal, want leaf.ProviderReason, destinationID string,
) {
	t.Helper()
	assertAdmissionJournal(t, journal, want)
	var row struct {
		AttemptID     string              `json:"attempt_id"`
		Provider      string              `json:"provider"`
		Model         string              `json:"model"`
		DestinationID string              `json:"destination_id"`
		Reason        leaf.ProviderReason `json:"reason"`
	}
	if err := json.Unmarshal([]byte(journal.recordFor(t, admissionRefused).Payload), &row); err != nil {
		t.Fatal(err)
	}
	if row.Reason != want || row.AttemptID == "" || row.Provider == "" || row.Model == "" ||
		row.DestinationID != destinationID {
		t.Fatalf("journaled refusal = %+v, want reason %s and destination %q", row, want, destinationID)
	}
}

func TestConcurrentCallsCannotShareRemainingBudget(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	sending, finish := make(chan struct{}, 2), make(chan struct{})
	send := func(ctx context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		sending <- struct{}{}
		select {
		case <-finish:
			return admissionReply("deepseek-flash"), nil
		case <-ctx.Done():
			return daemon.ProviderHTTPResult{}, ctx.Err()
		}
	}
	sender := &fakeProviderSender{onSend: send}
	cfg := admissionProviderConfig(journal, sender, logs, admissionSettings(t, "max_cost_per_day = 0.08\n"))
	provider := admittedProvider(t, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	errs := make(chan error, 2)
	for _, call := range []daemon.AdmittedCompletion{sampleAdmittedCall(), otherwiseSameCall()} {
		go func() {
			_, err := provider.Complete(ctx, call)
			errs <- err
		}()
	}
	select {
	case <-sending:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-errs:
		assertProviderReason(t, err, budgetExceeded)
	case <-sending:
		t.Fatal("both requests reached transport with room for one reservation")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if sender.count() != 1 {
		t.Fatalf("transport received %d calls, want 1", sender.count())
	}
	assertAdmissionJournal(t, journal, budgetExceeded)
	assertAdmissionLog(t, logs)
	close(finish)
	select {
	case err := <-errs:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func otherwiseSameCall() daemon.AdmittedCompletion {
	call := sampleAdmittedCall()
	call.AttemptID += "-second"
	call.TraceID += "-second"
	return call
}

func assertAdmissionJournal(t *testing.T, journal *providerTestJournal, want leaf.ProviderReason) {
	t.Helper()
	actions := journal.actions()
	if !slices.Contains(actions, admissionRefused) {
		t.Fatalf("journal actions = %v, want an admission refusal", actions)
	}
	var row struct {
		AttemptID string              `json:"attempt_id"`
		Provider  string              `json:"provider"`
		Model     string              `json:"model"`
		Reason    leaf.ProviderReason `json:"reason"`
	}
	if err := json.Unmarshal([]byte(journal.recordFor(t, admissionRefused).Payload), &row); err != nil {
		t.Fatal(err)
	}
	if row.AttemptID == "" || row.Provider == "" || row.Model == "" || row.Reason != want {
		t.Fatalf("journaled refusal = %+v, want reason %s and attempt, provider and model", row, want)
	}
}

func assertAdmissionLog(t *testing.T, logs *logBuffer) {
	t.Helper()
	for _, field := range []string{
		`"msg":"provider.admission"`, `"level":"DEBUG"`, `"estimated_tokens":`, `"estimated_cost":`,
		`"outcome":"refused"`,
	} {
		if !strings.Contains(logs.String(), field) {
			t.Errorf("missing admission log field %s", field)
		}
	}
}

func TestAdmissionRefusalJournaledBeforeSend(t *testing.T) {
	t.Run("call limit before measurement", testCallLimitBeforeMeasurement)
	t.Run("tokens limit before mock reply", testTokenLimitBeforeMockReply)
	t.Run("unknown price refuses and charges the reserved bound", testUnknownPriceRefusal)
	t.Run("disabled limits admit paid calls", testDisabledAdmission)
}

func testCallLimitBeforeMeasurement(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	sender := admissionSender("deepseek-flash")
	cfg := admissionProviderConfig(journal, sender, logs, admissionSettings(t, "max_calls_per_minute = 1\n"))
	provider := admittedProvider(t, cfg)
	if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
		t.Fatal(err)
	}
	_, err := provider.Complete(t.Context(), otherwiseSameCall())
	assertProviderReason(t, err, callsExceeded)
	assertAdmissionJournal(t, journal, callsExceeded)
	if sender.count() != 1 || strings.Count(logs.String(), `"msg":"provider.measure"`) != 1 {
		t.Fatal("a call over the minute limit reached measurement or transport")
	}
}

func testTokenLimitBeforeMockReply(t *testing.T) {
	journal := &providerTestJournal{}
	config := schemas.MockConfig{Strategy: leaf.MockStrategySlow}
	selection, err := l0.ResolveProviderSelection(&schemas.AiConfig{Mock: &config}, l0.SelectionEnv{})
	if err != nil {
		t.Fatal(err)
	}
	mock, err := l0.NewMockProvider(selection.Mock, nil, l0.DefaultMockResponses())
	if err != nil {
		t.Fatal(err)
	}
	cfg := admissionProviderConfig(journal, &fakeProviderSender{}, &logBuffer{},
		admissionSettings(t, "max_tokens_per_hour = 1000\n"))
	replies := 0
	cfg.Wait = func(context.Context, time.Duration) error {
		replies++
		return nil
	}
	provider, err := daemon.NewSelectedProviderBroker(selection, mock, cfg)
	if err != nil {
		t.Fatal(err)
	}
	call := sampleAdmittedCall()
	call.Prompt = strings.Repeat("x", leaf.MaxCompletionPromptBytes)
	for range 3 {
		if _, callErr := provider.Complete(t.Context(), call); callErr != nil {
			t.Fatal(callErr)
		}
	}
	over := otherwiseSameCall()
	over.Prompt = call.Prompt
	_, err = provider.Complete(t.Context(), over)
	assertProviderReason(t, err, tokensExceeded)
	assertAdmissionJournal(t, journal, tokensExceeded)
	if actions := journal.actions(); replies != 3 || len(actions) != 10 {
		t.Fatalf("the refused call reached the mock: replies %d, rows %v", replies, actions)
	}
}

func testUnknownPriceRefusal(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	sender := admissionSender("unpriced-snapshot")
	cfg := admissionProviderConfig(journal, sender, logs, admissionSettings(t, ""))
	now := cfg.Clock()
	cfg.Clock = func() time.Time { return now }
	provider := admittedProvider(t, cfg)
	for _, call := range []daemon.AdmittedCompletion{sampleAdmittedCall(), otherwiseSameCall()} {
		_, err := provider.Complete(t.Context(), call)
		assertProviderReason(t, err, priceUnavailable)
	}
	if sender.count() != 2 {
		t.Fatalf("unknown price sends = %d, want 2 within the cap", sender.count())
	}
	settled := journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != 2 {
		t.Fatalf("settlement rows = %d, want 2", len(settled))
	}
	for index, row := range settled {
		if row.Outcome != l0.SettlementCharged || row.CostStatus != "unknown" ||
			row.CostSource != l0.UsageCostSourceUnknown || row.CostNUSD == nil ||
			row.ReservedNUSD == nil || *row.CostNUSD != *row.ReservedNUSD {
			t.Fatalf("unknown price settlement %d = %+v, want charged reserved bound", index, row)
		}
	}
	now = now.AddDate(0, 0, 1)
	sender.onSend = admissionSender("deepseek-flash").onSend
	if _, err := provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
		t.Fatalf("the prior day's reserved charge blocked the next day: %v", err)
	}
}

func testDisabledAdmission(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	sender := admissionSender("deepseek-flash")
	cfg := admissionProviderConfig(journal, sender, logs,
		admissionSettings(t, "enabled = false\nmax_calls_per_minute = 1\nmax_cost_per_day = 10\n"))
	provider := admittedProvider(t, cfg)
	for range 2 {
		if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
			t.Fatal(err)
		}
	}
	if sender.count() != 2 {
		t.Fatalf("disabled limits allowed only %d calls", sender.count())
	}
}

// TestPaidCapAppliesWhenRateLimitingDisabled checks that enabled = false disables only the call windows.
func TestPaidCapAppliesWhenRateLimitingDisabled(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	sender := &fakeProviderSender{
		onSend: func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return admissionReplyWithUsage("deepseek-flash", 1_000_000, 1_000_000), nil
		},
	}
	cfg := admissionProviderConfig(journal, sender, logs,
		admissionSettings(t, "enabled = false\nmax_calls_per_minute = 1\nmax_cost_per_day = 0.5\n"))
	provider := admittedProvider(t, cfg)
	if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
		t.Fatal(err)
	}
	_, err := provider.Complete(t.Context(), otherwiseSameCall())
	assertProviderReason(t, err, budgetExceeded)
	if sender.count() != 1 {
		t.Fatalf("transport received %d calls, want 1", sender.count())
	}
	if permits := journal.ledgerRows(t, daemon.EventEgressAllowed); len(permits) != 1 {
		t.Fatalf("permits = %+v, want one paid permit", permits)
	}
	assertAdmissionRefusal(t, journal, budgetExceeded, "local-fixture")
}

type admissionUsageProbe struct {
	reads int
}

func (p *admissionUsageProbe) DailyUsage(
	context.Context, string, time.Time, time.Time,
) (l0.DailyUsage, error) {
	p.reads++
	return l0.DailyUsage{}, nil
}

// TestInvalidInjectedLimitsRefusedBeforeLedger checks injected invalid caps refuse before any ledger read.
func TestInvalidInjectedLimitsRefusedBeforeLedger(t *testing.T) {
	setDestinationCap := func(value float64) func(*daemon.ProviderConfig) {
		return func(cfg *daemon.ProviderConfig) {
			bound := value
			cfg.Config.Security.Egress.Destinations[0].MaxCostPerDay = &bound
		}
	}
	cases := []struct {
		name   string
		mutate func(*daemon.ProviderConfig)
	}{
		{name: "global NaN", mutate: func(cfg *daemon.ProviderConfig) {
			cfg.Config.RateLimiting.MaxCostPerDay = math.NaN()
		}},
		{name: "global positive infinity", mutate: func(cfg *daemon.ProviderConfig) {
			cfg.Config.RateLimiting.MaxCostPerDay = math.Inf(1)
		}},
		{name: "global negative infinity", mutate: func(cfg *daemon.ProviderConfig) {
			cfg.Config.RateLimiting.MaxCostPerDay = math.Inf(-1)
		}},
		{name: "global zero", mutate: func(cfg *daemon.ProviderConfig) {
			cfg.Config.RateLimiting.MaxCostPerDay = 0
		}},
		{name: "global negative", mutate: func(cfg *daemon.ProviderConfig) {
			cfg.Config.RateLimiting.MaxCostPerDay = -0.5
		}},
		{name: "destination NaN", mutate: setDestinationCap(math.NaN())},
		{name: "destination positive infinity", mutate: setDestinationCap(math.Inf(1))},
		{name: "destination negative infinity", mutate: setDestinationCap(math.Inf(-1))},
		{name: "destination zero", mutate: setDestinationCap(0)},
		{name: "destination negative", mutate: setDestinationCap(-0.5)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			journal, logs := &providerTestJournal{}, &logBuffer{}
			sender := admissionSender("deepseek-flash")
			cfg := admissionProviderConfig(journal, sender, logs,
				admissionSettings(t, "max_cost_per_day = 0.1\n"))
			tc.mutate(&cfg)
			probe := &admissionUsageProbe{}
			cfg.Usage = probe.DailyUsage
			_, err := admittedProvider(t, cfg).Complete(t.Context(), sampleAdmittedCall())
			assertProviderReason(t, err, priceUnavailable)
			if probe.reads != 0 {
				t.Fatalf("invalid injected limit read the ledger %d times", probe.reads)
			}
			if sender.count() != 0 {
				t.Fatalf("invalid injected limit reached the transport %d times", sender.count())
			}
			if permits := journal.ledgerRows(t, daemon.EventEgressAllowed); len(permits) != 0 {
				t.Fatalf("invalid injected limit wrote permits: %+v", permits)
			}
			assertAdmissionJournal(t, journal, priceUnavailable)
		})
	}
}

func openAIAdmissionConfig(
	journal *providerTestJournal, sender *fakeProviderSender, logs *logBuffer, limits schemas.RateLimitingConfig,
) daemon.ProviderConfig {
	cfg := admissionProviderConfig(journal, sender, logs, limits)
	cfg.Config.AI.Provider = string(leaf.ProviderOpenAIChat)
	cfg.Config.AI.Compatible = &schemas.CompatibleChatOverride{
		Profile: schemas.Set(schemas.CompatibleProfileOpenAI),
	}
	cfg.Config.AI.MaxTokens = schemas.Set(50000.0)
	cfg.Config.System.AllowNet = []string{"api.openai.com"}
	cfg.Config.Security.Egress.Destinations[0].Origin = "https://api.openai.com"
	return cfg
}

// TestSharedPaidCapAcrossProvidersAndRestart checks provider switches, window toggles and restarts keep one total.
func TestSharedPaidCapAcrossProvidersAndRestart(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	deepSeekSender := &fakeProviderSender{
		onSend: func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return admissionReplyWithUsage("deepseek-flash", 100_000, 50_000), nil
		},
	}
	deepSeekCfg := admissionProviderConfig(journal, deepSeekSender, logs,
		admissionSettings(t, "max_cost_per_day = 0.1\n"))
	if _, err := admittedProvider(t, deepSeekCfg).Complete(t.Context(), sampleAdmittedCall()); err != nil {
		t.Fatal(err)
	}
	if deepSeekSender.count() != 1 {
		t.Fatalf("DeepSeek sends = %d, want 1", deepSeekSender.count())
	}
	usage, err := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
	if err != nil || usage.ChargedNUSD != 90_000_000 {
		t.Fatalf("journaled usage = %+v (%v), want 90,000,000 nUSD charged", usage, err)
	}
	openAISender := admissionSender("gpt-6-luna")
	openAICfg := openAIAdmissionConfig(journal, openAISender, logs,
		admissionSettings(t, "enabled = false\nmax_cost_per_day = 0.1\n"))
	_, err = admittedProvider(t, openAICfg).Complete(t.Context(), otherwiseSameCall())
	assertProviderReason(t, err, budgetExceeded)
	if openAISender.count() != 0 {
		t.Fatalf("provider switch reset the paid total; sends = %d", openAISender.count())
	}
	restartSender := admissionSender("gpt-6-luna")
	restartCfg := openAIAdmissionConfig(journal, restartSender, logs,
		admissionSettings(t, "enabled = true\nmax_calls_per_minute = 1000\nmax_tokens_per_hour = 1000000\n"+
			"max_cost_per_day = 0.1\n"))
	_, err = admittedProvider(t, restartCfg).Complete(t.Context(), otherwiseSameCall())
	assertProviderReason(t, err, budgetExceeded)
	if restartSender.count() != 0 {
		t.Fatalf("restart or window toggle reset the paid total; sends = %d", restartSender.count())
	}
	if permits := journal.ledgerRows(t, daemon.EventEgressAllowed); len(permits) != 1 {
		t.Fatalf("permits = %+v, want only the first paid permit", permits)
	}
}

// TestDestinationCapRefusesBeforePermit checks a destination cap refusal before any egress permit.
func TestDestinationCapRefusesBeforePermit(t *testing.T) {
	if leaf.ProviderDestinationBudgetExceeded != "destination_budget_exceeded" ||
		!leaf.ProviderDestinationBudgetExceeded.Valid() {
		t.Fatalf("destination reason = %q, valid = %v", leaf.ProviderDestinationBudgetExceeded,
			leaf.ProviderDestinationBudgetExceeded.Valid())
	}
	t.Run("configured destination cap", func(t *testing.T) {
		journal, logs := &providerTestJournal{}, &logBuffer{}
		sender := admissionSender("deepseek-flash")
		capUSD := 0.01
		cfg := admissionProviderConfig(journal, sender, logs,
			admissionSettings(t, "max_cost_per_day = 10\n"))
		cfg.Config.Security.Egress.Destinations[0].ID = "deepseek"
		cfg.Config.Security.Egress.Destinations[0].MaxCostPerDay = &capUSD
		_, err := admittedProvider(t, cfg).Complete(t.Context(), sampleAdmittedCall())
		assertProviderReason(t, err, leaf.ProviderDestinationBudgetExceeded)
		if sender.count() != 0 {
			t.Fatalf("destination refusal reached the transport %d times", sender.count())
		}
		if permits := journal.ledgerRows(t, daemon.EventEgressAllowed); len(permits) != 0 {
			t.Fatalf("destination refusal wrote permits: %+v", permits)
		}
		assertAdmissionRefusal(t, journal, leaf.ProviderDestinationBudgetExceeded, "deepseek")
	})
	t.Run("historical unattributed charge counts conservatively", func(t *testing.T) {
		journal := &providerTestJournal{}
		at := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
		seed := []l1.JournalInput{
			{
				ID: "historical-permit", TraceID: "historical-trace", Actor: "test",
				ActionType: daemon.EventEgressAllowed,
				Payload: []byte(`{"attempt_id":"historical-attempt","ordinal":1,"call_id":"historical-call",` +
					`"billing":"paid","profile":"deepseek","estimate_nusd":1000,"budget_day":"2026-12-08",` +
					`"outcome":"allowed"}`),
				Timestamp: at,
			},
			{
				ID: "historical-settle", TraceID: "historical-trace", Actor: "test",
				ActionType: daemon.EventProviderCallSettled,
				Payload: []byte(`{"call_id":"historical-call","budget_day":"2026-12-08",` +
					`"outcome":"charged","cost_nusd":50000000,"reserved_nusd":50000000}`),
				Timestamp: at.Add(time.Minute),
			},
		}
		if _, err := journal.AppendInputs(t.Context(), seed); err != nil {
			t.Fatal(err)
		}
		sender := admissionSender("deepseek-flash")
		capUSD := 0.08
		cfg := admissionProviderConfig(journal, sender, &logBuffer{},
			admissionSettings(t, "max_cost_per_day = 10\n"))
		cfg.Config.Security.Egress.Destinations[0].ID = "deepseek"
		cfg.Config.Security.Egress.Destinations[0].MaxCostPerDay = &capUSD
		_, err := admittedProvider(t, cfg).Complete(t.Context(), sampleAdmittedCall())
		assertProviderReason(t, err, leaf.ProviderDestinationBudgetExceeded)
		if sender.count() != 0 {
			t.Fatalf("historical unattributed refusal reached the transport %d times", sender.count())
		}
		permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
		if len(permits) != 1 || permits[0].CallID != "historical-call" {
			t.Fatalf("permits = %+v, want only the historical paid permit", permits)
		}
		assertAdmissionRefusal(t, journal, leaf.ProviderDestinationBudgetExceeded, "deepseek")
	})
}

func TestAdmissionReleasesUnsentCall(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	journal.intercept = func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
		if call == 1 {
			return l1.JournalAck{}, errJournalDown
		}
		return ack, nil
	}
	sender := admissionSender("deepseek-flash")
	settings := admissionSettings(t, "max_calls_per_minute = 1\nmax_cost_per_day = 0.08\n")
	provider := admittedProvider(t, admissionProviderConfig(journal, sender, logs, settings))
	_, err := provider.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	if sender.count() != 0 {
		t.Fatal("start batch failure reached transport")
	}
	if _, err := provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
		t.Fatalf("the failed start did not release its admission: %v", err)
	}
}

func TestAdmissionTokenRefusalLeavesPaidBudget(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	sender := admissionSender("deepseek-flash")
	settings := admissionSettings(t, "max_tokens_per_hour = 1000\nmax_cost_per_day = 0.08\n")
	cfg := admissionProviderConfig(journal, sender, logs, settings)
	cfg.Tokenizer = &measureEvents{}
	provider := admittedProvider(t, cfg)
	over := sampleAdmittedCall()
	over.Prompt = strings.Repeat("x", leaf.MaxCompletionPromptBytes)
	_, err := provider.Complete(t.Context(), over)
	assertProviderReason(t, err, tokensExceeded)
	assertAdmissionJournal(t, journal, tokensExceeded)
	if _, err := provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
		t.Fatalf("token refusal left a paid reservation: %v", err)
	}
	if sender.count() != 1 {
		t.Fatalf("transport received %d calls, want 1", sender.count())
	}
}

func TestOpenRouterPaidCapRefusesUnpricedModel(t *testing.T) {
	t.Parallel()
	raw := "[system]\nroot = \".\"\nallow_net = [\"openrouter.ai\"]\n" +
		"[ai]\nprovider = \"openrouter\"\nmodel = \"vendor/unpriced\"\n" +
		"[ai_openrouter]\napi_key_env = \"OPENROUTER_API_KEY\"\n" +
		"[rate_limiting]\nmax_cost_per_day = 10\n" +
		"[[security.egress.destinations]]\nid = \"openrouter\"\norigin = \"https://openrouter.ai\"\n" +
		"purposes = [\"generation\"]\nmax_classification = \"internal\"\n"
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	journal, logs := &providerTestJournal{}, &logBuffer{}
	sender := &fakeProviderSender{}
	provider, err := daemon.NewProviderBroker(openRouterTestBrokerConfig(t, cfg, journal, sender, logs))
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, priceUnavailable)
	if sender.count() != 0 {
		t.Fatalf("unpriced model reached sender %d times", sender.count())
	}
	if permits := journal.ledgerRows(t, daemon.EventEgressAllowed); len(permits) != 0 {
		t.Fatalf("unpriced model wrote permits: %+v", permits)
	}
	assertAdmissionRefusal(t, journal, priceUnavailable, "openrouter")
}

// TestUnresolvedReservationRefusesNextPaidCall checks that a terminal settlement append failure leaves
// an unresolved durable reservation and blocks the next paid call across a broker restart.
func TestUnresolvedReservationRefusesNextPaidCall(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	journal.intercept = func(_ int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
		for _, input := range inputs {
			if input.ActionType == daemon.EventProviderCallSettled {
				return l1.JournalAck{}, errJournalDown
			}
		}
		return ack, nil
	}
	sender := admissionSender("deepseek-flash")
	cfg := admissionProviderConfig(journal, sender, &logBuffer{}, admissionSettings(t, "max_cost_per_day = 0.5\n"))
	_, err := admittedProvider(t, cfg).Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
	if len(permits) != 1 || permits[0].CallID == "" {
		t.Fatalf("permits = %+v, want one durable paid reservation", permits)
	}
	if settled := journal.ledgerRows(t, daemon.EventProviderCallSettled); len(settled) != 0 {
		t.Fatalf("settlements = %+v, want none after append failure", settled)
	}
	usage, err := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(usage.Unresolved, []string{permits[0].CallID}) {
		t.Fatalf("DailyUsage.Unresolved = %v, want [%s]", usage.Unresolved, permits[0].CallID)
	}
	// Restart a fresh broker over the same journal with journal writes restored.
	journal.intercept = nil
	restartedSender := admissionSender("deepseek-flash")
	restartedCfg := admissionProviderConfig(
		journal, restartedSender, &logBuffer{}, admissionSettings(t, "max_cost_per_day = 0.5\n"),
	)
	_, err = admittedProvider(t, restartedCfg).Complete(t.Context(), otherwiseSameCall())
	assertProviderReason(t, err, priceUnavailable)
	if restartedSender.count() != 0 {
		t.Fatalf("unresolved reservation after restart reached transport %d times", restartedSender.count())
	}
	if after := journal.ledgerRows(t, daemon.EventEgressAllowed); len(after) != 1 {
		t.Fatalf("unresolved reservation after restart wrote extra permits: %+v", after)
	}
	assertAdmissionRefusal(t, journal, priceUnavailable, "local-fixture")
}

// parkedSend is one send that waits in the transport until the test ends it.
type parkedSend struct {
	permit broker.EgressPermit
	end    chan error
}

func (p parkedSend) succeed() { p.end <- nil }

// parkingSender parks every send that fails does not reject. A rejected send ends before it parks.
func parkingSender(parked chan parkedSend, fails func(broker.EgressPermit) bool) *fakeProviderSender {
	return &fakeProviderSender{onSend: func(
		ctx context.Context, permit broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if fails != nil && fails(permit) {
			return daemon.ProviderHTTPResult{}, preSendDialError()
		}
		send := parkedSend{permit: permit, end: make(chan error, 1)}
		parked <- send
		select {
		case err := <-send.end:
			if err != nil {
				return daemon.ProviderHTTPResult{}, err
			}
			return successHTTPForPermit(permit, "parked ok"), nil
		case <-ctx.Done():
			return daemon.ProviderHTTPResult{}, ctx.Err()
		}
	}}
}

func startCall(
	ctx context.Context, provider daemon.ProviderBroker, call daemon.AdmittedCompletion,
) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := provider.Complete(ctx, call)
		done <- err
	}()
	return done
}

func await[T any](ctx context.Context, t *testing.T, from <-chan T) T {
	t.Helper()
	select {
	case value := <-from:
		return value
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		panic("unreachable")
	}
}

func usdOfNUSD(nanoUSD int64) float64 { return float64(nanoUSD) / 1e9 }

// chainCapConfig caps the DeepSeek to OpenRouter chain. A zero destination cap leaves that destination uncapped.
func chainCapConfig(t *testing.T, global, deepSeek, openRouter int64) schemas.Config {
	t.Helper()
	// The attempts budget is shared by the primary and the hop.
	raw := deepSeekOpenRouterConfigRaw(3, "[ai_retry.providers.openai-chat]\nmax_attempts = 1\nbackoff_base_ms = 100\n")
	raw = strings.Replace(raw, "max_cost_per_day = 1000",
		fmt.Sprintf("max_cost_per_day = %.9f", usdOfNUSD(global)), 1)
	for id, capNUSD := range map[string]int64{"deepseek": deepSeek, "openrouter": openRouter} {
		if capNUSD != 0 {
			line := fmt.Sprintf("id = %q\n", id)
			raw = strings.Replace(raw, line, line+fmt.Sprintf("max_cost_per_day = %.9f\n", usdOfNUSD(capNUSD)), 1)
		}
	}
	return decodeFallbackConfig(t, raw)
}

// chainEstimates returns the DeepSeek and OpenRouter reservations of one call that falls back.
func chainEstimates(t *testing.T) (deepSeek, openRouter int64) {
	t.Helper()
	h := newFallbackHarness(t, chainCapConfig(t, nanoUSDPerUSD, 0, 0), dialFailingPrimarySender())
	_, _ = h.broker.Complete(t.Context(), fallbackCall(1))
	estimates := ledgerEstimate(t, h.journal, fallbackCall(1).AttemptID)
	if len(estimates) != 2 || estimates[0] <= 0 || estimates[1] <= 0 {
		t.Fatalf("chain estimates = %v, want two positive reservations", estimates)
	}
	return estimates[0], estimates[1]
}

// assertOneSettlementPerCall checks unique paid call IDs and one settlement row for each of them.
func assertOneSettlementPerCall(t *testing.T, journal *providerTestJournal, wantCalls int) {
	t.Helper()
	reserved := map[string]int{}
	for _, permit := range journal.ledgerRows(t, daemon.EventEgressAllowed) {
		if permit.Billing == l0.PaidBilling {
			reserved[permit.CallID]++
		}
	}
	settled := map[string]int{}
	for _, row := range journal.ledgerRows(t, daemon.EventProviderCallSettled) {
		settled[row.CallID]++
	}
	if len(reserved) != wantCalls || len(settled) != wantCalls {
		t.Fatalf("reserved calls = %d, settled calls = %d, want %d", len(reserved), len(settled), wantCalls)
	}
	for id, count := range reserved {
		if id == "" || count != 1 || settled[id] != 1 {
			t.Fatalf("call %q reserved %d times and settled %d times, want once each", id, count, settled[id])
		}
	}
}

func refusalRows(t *testing.T, journal *providerTestJournal, want leaf.ProviderReason) int {
	t.Helper()
	rows := journalPayloadsFor(t, journal, admissionRefused)
	for _, row := range rows {
		if !strings.Contains(row, fmt.Sprintf("%q:%q", "reason", want)) {
			t.Fatalf("refusal row = %s, want reason %s", row, want)
		}
	}
	return len(rows)
}

func TestConcurrentRoutesShareCap(t *testing.T) {
	t.Parallel()
	deepSeek, openRouter := chainEstimates(t)
	t.Run("global cap", func(t *testing.T) {
		t.Parallel()
		assertRoutesShareGlobalCap(t, deepSeek, openRouter)
	})
	t.Run("destination caps", func(t *testing.T) {
		t.Parallel()
		assertRoutesKeepDestinationCaps(t, deepSeek, openRouter)
	})
	t.Run("one destination cap", func(t *testing.T) {
		t.Parallel()
		assertConcurrentCallsShareDestinationCap(t, deepSeek)
	})
	t.Run("destination caps with a held DeepSeek call", func(t *testing.T) {
		t.Parallel()
		assertHeldDeepSeekKeepsOpenRouterCap(t, deepSeek, openRouter)
	})
}

// assertRoutesShareGlobalCap holds an OpenRouter hop and refuses a DeepSeek call that no longer fits.
func assertRoutesShareGlobalCap(t *testing.T, deepSeek, openRouter int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	parked := make(chan parkedSend, 8)
	sender := parkingSender(parked, func(permit broker.EgressPermit) bool {
		return permit.DestinationID() == "deepseek"
	})
	h := newFallbackHarness(t, chainCapConfig(t, deepSeek+openRouter-1, 0, 0), sender)
	held := startCall(ctx, h.broker, fallbackCall(1))
	hop := await(ctx, t, parked)
	_, err := h.broker.Complete(ctx, fallbackCall(2))
	assertProviderReason(t, err, budgetExceeded)
	if hop.permit.DestinationID() != "openrouter" || sender.count() != 2 ||
		refusalRows(t, h.journal, budgetExceeded) != 1 {
		t.Fatalf("hop = %s, sends = %d, want one held OpenRouter hop and one refusal", hop.permit.DestinationID(),
			sender.count())
	}
	hop.succeed()
	if err = await(ctx, t, held); err != nil {
		t.Fatal(err)
	}
	// No open entry stays in the day: the same chain fits again after the small settled charge.
	next := startCall(ctx, h.broker, fallbackCall(3))
	await(ctx, t, parked).succeed()
	if err = await(ctx, t, next); err != nil {
		t.Fatalf("a finished call kept its reservation: %v", err)
	}
	assertOneSettlementPerCall(t, h.journal, 4)
}

// assertRoutesKeepDestinationCaps holds an OpenRouter hop. The hop does not use the DeepSeek cap, and a
// second hop to OpenRouter does not fit the OpenRouter cap. The opposite case
// is in assertHeldDeepSeekKeepsOpenRouterCap.
func assertRoutesKeepDestinationCaps(t *testing.T, deepSeek, openRouter int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	parked := make(chan parkedSend, 8)
	direct := fallbackCall(2)
	sender := parkingSender(parked, func(permit broker.EgressPermit) bool {
		return permit.DestinationID() == "deepseek" && permit.AttemptID() != direct.AttemptID
	})
	h := newFallbackHarness(t, chainCapConfig(t, nanoUSDPerUSD, 2*deepSeek, 2*openRouter-1), sender)
	held := startCall(ctx, h.broker, fallbackCall(1))
	hop := await(ctx, t, parked)
	other := startCall(ctx, h.broker, direct)
	await(ctx, t, parked).succeed()
	if err := await(ctx, t, other); err != nil {
		t.Fatalf("an OpenRouter reservation consumed the DeepSeek destination cap: %v", err)
	}
	_, err := h.broker.Complete(ctx, fallbackCall(3))
	assertProviderReason(t, err, leaf.ProviderFallbackBudget)
	hop.succeed()
	if err = await(ctx, t, held); err != nil {
		t.Fatal(err)
	}
	assertOneSettlementPerCall(t, h.journal, 4)
}

// assertHeldDeepSeekKeepsOpenRouterCap holds DeepSeek calls that fill the DeepSeek cap. They do not use
// the OpenRouter cap, which fits one hop exactly, and one more DeepSeek call does not fit.
func assertHeldDeepSeekKeepsOpenRouterCap(t *testing.T, deepSeek, openRouter int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	parked := make(chan parkedSend, 8)
	falling := fallbackCall(2)
	sender := parkingSender(parked, func(permit broker.EgressPermit) bool {
		return permit.DestinationID() == "deepseek" && permit.AttemptID() == falling.AttemptID
	})
	h := newFallbackHarness(t, chainCapConfig(t, nanoUSDPerUSD, 2*deepSeek, openRouter), sender)
	first := startCall(ctx, h.broker, fallbackCall(1))
	firstSend := await(ctx, t, parked)
	chained := startCall(ctx, h.broker, falling)
	var hop parkedSend
	select {
	case hop = <-parked:
	case err := <-chained:
		t.Fatalf("a held DeepSeek reservation used the OpenRouter destination cap: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if firstSend.permit.DestinationID() != "deepseek" || hop.permit.DestinationID() != "openrouter" {
		t.Fatalf("held sends = %s and %s, want deepseek and openrouter",
			firstSend.permit.DestinationID(), hop.permit.DestinationID())
	}
	second := startCall(ctx, h.broker, fallbackCall(3))
	secondSend := await(ctx, t, parked)
	_, err := h.broker.Complete(ctx, fallbackCall(4))
	assertProviderReason(t, err, leaf.ProviderDestinationBudgetExceeded)
	for _, send := range []parkedSend{firstSend, hop, secondSend} {
		send.succeed()
	}
	for _, done := range []<-chan error{first, chained, second} {
		if err = await(ctx, t, done); err != nil {
			t.Fatal(err)
		}
	}
	assertOneSettlementPerCall(t, h.journal, 4)
}

// assertConcurrentCallsShareDestinationCap starts two DeepSeek calls at once under a DeepSeek cap that has
// room for one of them.
func assertConcurrentCallsShareDestinationCap(t *testing.T, deepSeek int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	parked := make(chan parkedSend, 2)
	h := newFallbackHarness(t, chainCapConfig(t, nanoUSDPerUSD, 2*deepSeek-1, 0), parkingSender(parked, nil))
	results := make(chan error, 2)
	for number := 1; number <= 2; number++ {
		go func() {
			_, err := h.broker.Complete(ctx, fallbackCall(number))
			results <- err
		}()
	}
	held := await(ctx, t, parked)
	assertProviderReason(t, await(ctx, t, results), leaf.ProviderDestinationBudgetExceeded)
	held.succeed()
	if err := await(ctx, t, results); err != nil {
		t.Fatal(err)
	}
	assertOneSettlementPerCall(t, h.journal, 1)
}

// admitOrRefuse collects one outcome per started call: a parked send or a budget refusal.
func admitOrRefuse(
	ctx context.Context, t *testing.T, calls int, parked <-chan parkedSend, results <-chan error,
) (admitted []parkedSend, refused int) {
	t.Helper()
	for range calls {
		select {
		case send := <-parked:
			admitted = append(admitted, send)
		case err := <-results:
			assertProviderReason(t, err, budgetExceeded)
			refused++
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	return admitted, refused
}

func TestConcurrentReservationsUnderRace(t *testing.T) {
	t.Parallel()
	const hops, directs, directFits = 4, 12, 4
	deepSeek, openRouter := chainEstimates(t)
	capNUSD := hops*openRouter + directFits*deepSeek + deepSeek - 1
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	parked := make(chan parkedSend, hops+directs)
	hopping := map[string]bool{}
	for number := range hops {
		hopping[fallbackCall(number).AttemptID] = true
	}
	h := newFallbackHarness(t, chainCapConfig(t, capNUSD, 0, 0), parkingSender(parked,
		func(permit broker.EgressPermit) bool {
			return hopping[permit.AttemptID()] && permit.DestinationID() == "deepseek"
		}))
	results := make(chan error, hops+directs)
	start := func(from, count int) {
		for number := from; number < from+count; number++ {
			go func() {
				_, err := h.broker.Complete(ctx, fallbackCall(number))
				results <- err
			}()
		}
	}
	start(0, hops)
	held, _ := admitOrRefuse(ctx, t, hops, parked, results)
	start(hops, directs)
	admitted, refused := admitOrRefuse(ctx, t, directs, parked, results)
	held = append(held, admitted...)
	if len(held) != hops+directFits || refused != directs-directFits {
		t.Fatalf("admitted = %d, refused = %d, want %d and %d", len(held), refused,
			hops+directFits, directs-directFits)
	}
	for _, send := range held {
		send.succeed()
	}
	for range held {
		if err := await(ctx, t, results); err != nil {
			t.Fatal(err)
		}
	}
	if got := refusalRows(t, h.journal, budgetExceeded); got != refused {
		t.Fatalf("refusal rows = %d, want %d", got, refused)
	}
	// Each hop call reserves twice: the released primary and the hop.
	assertOneSettlementPerCall(t, h.journal, 2*hops+directFits)
	usage, err := h.journal.DailyUsage(ctx, h.clock.Now().Format(time.DateOnly), time.Time{}, time.Time{})
	if err != nil || usage.ChargedNUSD > capNUSD || len(usage.Unresolved) != 0 || usage.UnknownCalls != 0 {
		t.Fatalf("usage = %+v (%v), want resolved spend within %d", usage, err, capNUSD)
	}
}

func TestConcurrentReleaseAndHeldReservation(t *testing.T) {
	t.Parallel()
	named := func(name string) daemon.AdmittedCompletion {
		call := sampleAdmittedCall()
		call.AttemptID += name
		call.TraceID += name
		return call
	}
	config := func(journal *providerTestJournal, sender *fakeProviderSender, capNUSD int64) daemon.ProviderConfig {
		cfg := admissionProviderConfig(journal, sender, &logBuffer{},
			admissionSettings(t, fmt.Sprintf("max_cost_per_day = %.9f\n", usdOfNUSD(capNUSD))))
		cfg.Config.AIRetry.MaxAttempts = 1
		return cfg
	}
	probe := &providerTestJournal{}
	if _, err := admittedProvider(t, config(probe, admissionSender("deepseek-flash"), nanoUSDPerUSD)).
		Complete(t.Context(), named("-probe")); err != nil {
		t.Fatal(err)
	}
	estimate := openRouterReservationNUSD(t, probe)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	journal := &providerTestJournal{}
	parked := make(chan parkedSend, 8)
	sender := parkingSender(parked, nil)
	provider := admittedProvider(t, config(journal, sender, 2*estimate))
	held := startCall(ctx, provider, named("-held"))
	heldSend := await(ctx, t, parked)
	released := startCall(ctx, provider, named("-released"))
	releasedSend := await(ctx, t, parked)
	_, err := provider.Complete(ctx, named("-full"))
	assertProviderReason(t, err, budgetExceeded)
	releasedSend.end <- preSendDialError()
	assertProviderReason(t, await(ctx, t, released), leaf.ProviderErrorReason)
	reused := startCall(ctx, provider, named("-reused"))
	reusedSend := await(ctx, t, parked)
	_, err = provider.Complete(ctx, named("-still-held"))
	assertProviderReason(t, err, budgetExceeded)
	heldSend.succeed()
	reusedSend.succeed()
	for _, done := range []<-chan error{held, reused} {
		if err = await(ctx, t, done); err != nil {
			t.Fatal(err)
		}
	}
	after := startCall(ctx, provider, named("-after"))
	await(ctx, t, parked).succeed()
	if err = await(ctx, t, after); err != nil {
		t.Fatalf("a finished call kept a stale reservation: %v", err)
	}
	assertOneSettlementPerCall(t, journal, 4)
}

func TestOpenRouterDestinationCapAndGlobalCapTogether(t *testing.T) {
	t.Parallel()
	// The output bound keeps every cap above the configuration minimum of 0.01 USD.
	const maxOutput = 50_000
	probe := &providerTestJournal{}
	reply := openRouterReplySender(openRouterCostReply("openai/gpt-4o-mini", 10, 5, nil))
	if _, err := openRouterBudgetBroker(t, openRouterBudgetConfig(t, 10, maxOutput), probe, reply).
		Complete(t.Context(), sampleAdmittedCall()); err != nil {
		t.Fatal(err)
	}
	estimate := openRouterReservationNUSD(t, probe)
	cases := []struct {
		name                string
		global, destination int64
		want                leaf.ProviderReason
	}{
		{"global cap below the estimate", estimate - 1, estimate, budgetExceeded},
		{"destination cap below the estimate", estimate, estimate - 1, leaf.ProviderDestinationBudgetExceeded},
		{"within both caps", estimate, estimate, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := openRouterBudgetConfig(t, usdOfNUSD(tc.global), maxOutput)
			capUSD := usdOfNUSD(tc.destination)
			cfg.Security.Egress.Destinations[0].MaxCostPerDay = &capUSD
			journal := &providerTestJournal{}
			sender := openRouterReplySender(openRouterCostReply("openai/gpt-4o-mini", 10, 5, nil))
			_, callErr := openRouterBudgetBroker(t, cfg, journal, sender).Complete(t.Context(), sampleAdmittedCall())
			permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
			if tc.want == "" {
				if callErr != nil || sender.count() != 1 || len(permits) != 1 {
					t.Fatalf("within both caps: err = %v, sends = %d, permits = %d", callErr, sender.count(),
						len(permits))
				}
				return
			}
			assertProviderReason(t, callErr, tc.want)
			assertAdmissionRefusal(t, journal, tc.want, "openrouter")
			if sender.count() != 0 || len(permits) != 0 {
				t.Fatalf("refusal sent %d times with permits %+v", sender.count(), permits)
			}
		})
	}
}
