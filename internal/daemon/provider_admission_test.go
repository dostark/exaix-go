package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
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
	return daemon.ProviderHTTPResult{
		StatusCode: providerTestStatusOK,
		Result: l0.CompatibleChatResult{
			Model: model, Content: "verified completion", FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12},
		},
	}
}

func admissionSender(model string) *fakeProviderSender {
	send := func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		return admissionReply(model), nil
	}
	return &fakeProviderSender{onSend: send}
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
	t.Run("unknown price prevents the next send", testUnknownPriceRefusal)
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
	_, err := provider.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, priceUnavailable)
	_, err = provider.Complete(t.Context(), otherwiseSameCall())
	assertProviderReason(t, err, priceUnavailable)
	assertAdmissionJournal(t, journal, priceUnavailable)
	if sender.count() != 1 {
		t.Fatalf("unknown usage did not block the next send: %d calls", sender.count())
	}
	now = now.AddDate(0, 0, 1)
	sender.onSend = admissionSender("deepseek-flash").onSend
	if _, err = provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
		t.Fatalf("the prior day's unknown price blocked the next day: %v", err)
	}
}

func testDisabledAdmission(t *testing.T) {
	journal, logs := &providerTestJournal{}, &logBuffer{}
	sender := admissionSender("deepseek-flash")
	cfg := admissionProviderConfig(journal, sender, logs,
		admissionSettings(t, "enabled = false\nmax_calls_per_minute = 1\nmax_cost_per_day = 0.01\n"))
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
