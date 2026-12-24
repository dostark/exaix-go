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
	cfg.Usage = journal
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
			cfg.Usage = probe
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
					`"outcome":"charged","cost_nusd":50000000}`),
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
