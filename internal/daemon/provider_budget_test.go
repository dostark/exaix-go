package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
	// The local date of the admission clock in admissionProviderConfig.
	budgetDay = "2026-12-08"
	// The HTTP answers of the settlement cases.
	statusTooManyRequests = 429
	statusBadRequest      = 400
	statusUnavailable     = 503
	statusRequestTimeout  = 408
)

// ledgerRow holds the reservation and settlement fields of a paid permit or a settlement row.
type ledgerRow struct {
	Ordinal       int     `json:"ordinal"`
	CallID        string  `json:"call_id"`
	Billing       string  `json:"billing"`
	Profile       string  `json:"profile"`
	EstimateNUSD  *int64  `json:"estimate_nusd"`
	BudgetDay     string  `json:"budget_day"`
	DestinationID string  `json:"destination_id"`
	Outcome       string  `json:"outcome"`
	CostNUSD      *int64  `json:"cost_nusd"`
	CostStatus    string  `json:"cost_status"`
	CostSource    string  `json:"cost_source"`
	ReservedNUSD  *int64  `json:"reserved_nusd"`
	CostUSD       float64 `json:"cost_usd"`
}

func (j *providerTestJournal) recordPaidPermit(
	day, payload string, reserved *[]string, destinations map[string]string,
) {
	var row ledgerRow
	if json.Unmarshal([]byte(payload), &row) != nil {
		return
	}
	if _, seen := destinations[row.CallID]; !seen &&
		row.Billing == l0.PaidBilling && row.BudgetDay == day && row.CallID != "" {
		*reserved = append(*reserved, row.CallID)
		destinations[row.CallID] = row.DestinationID
	}
}

// DailyUsage is a minimal fold for broker admission tests. It reads only rows that the broker writes.
// The journalstore usage tests prove the fold of malformed rows.
func (j *providerTestJournal) DailyUsage(_ context.Context, day string, _, _ time.Time) (l0.DailyUsage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var reserved []string
	destinations := map[string]string{}
	settled := map[string][]ledgerRow{}
	for _, rec := range j.records {
		switch rec.ActionType {
		case daemon.EventEgressAllowed:
			j.recordPaidPermit(day, rec.Payload, &reserved, destinations)
		case daemon.EventProviderCallSettled:
			var row ledgerRow
			if err := json.Unmarshal([]byte(rec.Payload), &row); err != nil {
				return l0.DailyUsage{}, err
			}
			settled[row.CallID] = append(settled[row.CallID], row)
		}
	}
	var usage l0.DailyUsage
	for _, id := range reserved {
		foldTestCall(&usage, id, destinations[id], settled[id])
	}
	return usage, nil
}

// foldTestCall adds one paid reservation to the total and to its destination.
func foldTestCall(usage *l0.DailyUsage, id, destination string, rows []ledgerRow) {
	var call l0.DestinationUsage
	switch {
	case len(rows) == 0:
		call.Unresolved = []string{id}
	case len(rows) > 1:
		call.UnknownCalls = 1
	case rows[0].CostNUSD != nil:
		call.ChargedNUSD = *rows[0].CostNUSD
	}
	usage.ChargedNUSD += call.ChargedNUSD
	usage.UnknownCalls += call.UnknownCalls
	usage.Unresolved = append(usage.Unresolved, call.Unresolved...)
	if destination == "" {
		usage.Unattributed = addTestUsage(usage.Unattributed, call)
		return
	}
	if usage.ByDestination == nil {
		usage.ByDestination = map[string]l0.DestinationUsage{}
	}
	usage.ByDestination[destination] = addTestUsage(usage.ByDestination[destination], call)
}

func addTestUsage(total, call l0.DestinationUsage) l0.DestinationUsage {
	total.ChargedNUSD += call.ChargedNUSD
	total.UnknownCalls += call.UnknownCalls
	total.Unresolved = append(total.Unresolved, call.Unresolved...)
	return total
}

// ledgerRows returns the payloads of the recorded rows with action, in journal order.
func (j *providerTestJournal) ledgerRows(t *testing.T, action string) []ledgerRow {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	var rows []ledgerRow
	for _, rec := range j.records {
		if rec.ActionType != action {
			continue
		}
		var row ledgerRow
		if err := json.Unmarshal([]byte(rec.Payload), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

func budgetProvider(t *testing.T, journal *providerTestJournal, sender *fakeProviderSender) daemon.ProviderBroker {
	t.Helper()
	cfg := admissionProviderConfig(journal, sender, &logBuffer{}, admissionSettings(t, "max_cost_per_day = 0.1\n"))
	cfg.Usage = journal.DailyUsage
	return admittedProvider(t, cfg)
}

// sequenceSender answers each send with the next reply and repeats the last one.
func sequenceSender(replies ...func() (daemon.ProviderHTTPResult, error)) *fakeProviderSender {
	var sent atomic.Int64
	return &fakeProviderSender{onSend: func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		index := min(int(sent.Add(1))-1, len(replies)-1)
		return replies[index]()
	}}
}

func status(code int) func() (daemon.ProviderHTTPResult, error) {
	return func() (daemon.ProviderHTTPResult, error) { return daemon.ProviderHTTPResult{StatusCode: code}, nil }
}

func reply(model string) func() (daemon.ProviderHTTPResult, error) {
	return func() (daemon.ProviderHTTPResult, error) { return admissionReply(model), nil }
}

func sendFailure(reason leaf.ProviderReason, stage daemon.ProviderSendStage) func() (daemon.ProviderHTTPResult, error) {
	return func() (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: reason, Stage: stage}
	}
}

// TestPaidCallCountedOnce checks one reservation, one call ID across retries and one charged settlement.
func TestPaidCallCountedOnce(t *testing.T) {
	journal := &providerTestJournal{}
	sender := sequenceSender(status(statusTooManyRequests), reply("deepseek-flash"))
	provider := budgetProvider(t, journal, sender)
	if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
		t.Fatal(err)
	}
	callID := assertOneReservation(t, journal)
	settled := journal.ledgerRows(t, daemon.EventProviderCallSettled)
	usage := journal.ledgerRows(t, l0.CompatibleUsageRecorded)
	if len(settled) != 1 || len(usage) != 1 || settled[0].CallID != callID ||
		settled[0].BudgetDay != budgetDay || settled[0].Outcome != l0.SettlementCharged || settled[0].CostNUSD == nil ||
		*settled[0].CostNUSD != int64(math.Round(usage[0].CostUSD*1e9)) {
		t.Fatalf("settlement = %+v, usage = %+v, want one charge equal to the usage cost", settled, usage)
	}
	// The cap holds one open estimate. The next call is admitted only when the first left the open set.
	if _, err := provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
		t.Fatalf("the settled call stayed in the open set: %v", err)
	}
}

// assertOneReservation checks a paid ordinal-1 permit and a retry permit with the same call ID.
func assertOneReservation(t *testing.T, journal *providerTestJournal) string {
	t.Helper()
	permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
	if len(permits) != 2 || permits[0].CallID == "" || permits[1].CallID != permits[0].CallID {
		t.Fatalf("permits = %+v, want two ordinals with one call ID", permits)
	}
	first, retry := permits[0], permits[1]
	if first.Ordinal != 1 || first.Billing != l0.PaidBilling || first.Profile != "deepseek" ||
		first.BudgetDay != budgetDay || first.EstimateNUSD == nil || *first.EstimateNUSD <= 0 {
		t.Fatalf("ordinal-1 permit = %+v, want the paid reservation", first)
	}
	if retry.Billing != "" || retry.EstimateNUSD != nil || retry.BudgetDay != "" {
		t.Fatalf("retry permit = %+v, want only the call ID", retry)
	}
	return first.CallID
}

type settlementCase struct {
	name            string
	sender          *fakeProviderSender
	reason          leaf.ProviderReason
	outcome         string
	chargedReserved bool
}

// TestPaidRequestTimeoutIsNotRetried checks that a sent paid call answered with 408 is sent once.
// The first attempt can be billed, so the call fails and keeps the reserved charge.
func TestPaidRequestTimeoutIsNotRetried(t *testing.T) {
	t.Parallel()
	openRouter := func(
		t *testing.T, journal *providerTestJournal, sender *fakeProviderSender,
	) daemon.ProviderBroker {
		t.Helper()
		return openRouterBudgetBroker(t, openRouterBudgetConfig(t, 10, 100), journal, sender)
	}
	complete := func(t *testing.T, provider daemon.ProviderBroker) error {
		t.Helper()
		_, err := provider.Complete(t.Context(), sampleAdmittedCall())
		return err
	}
	round := func(t *testing.T, provider daemon.ProviderBroker) error {
		t.Helper()
		_, err := provider.CompleteRound(t.Context(), openRouterInternalRound(false))
		return err
	}
	for _, tc := range []struct {
		name   string
		broker func(*testing.T, *providerTestJournal, *fakeProviderSender) daemon.ProviderBroker
		call   func(*testing.T, daemon.ProviderBroker) error
	}{
		{name: "openrouter completion", broker: openRouter, call: complete},
		{name: "openrouter tool round", broker: openRouter, call: round},
		{name: "compatible completion", broker: budgetProvider, call: complete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			journal := &providerTestJournal{}
			sender := sequenceSender(status(statusRequestTimeout), reply("deepseek-flash"))
			sender.onSendRound = func(context.Context, broker.EgressPermit) (daemon.ProviderRoundHTTPResult, error) {
				return daemon.ProviderRoundHTTPResult{StatusCode: statusRequestTimeout}, nil
			}
			assertProviderReason(t, tc.call(t, tc.broker(t, journal, sender)), leaf.ProviderErrorReason)
			if sends := sender.count(); sends != 1 {
				t.Fatalf("sends = %d, want 1", sends)
			}
			reserved := openRouterReservationNUSD(t, journal)
			assertOneOpenRouterSettlement(t, journal, reserved, reserved, l0.UsageCostSourceUnknown, "unknown")
		})
	}
}

// TestSettlementOutcomes checks the settlement row of each terminal result and an unresolved reservation.
func TestSettlementOutcomes(t *testing.T) {
	policy := sendFailure(leaf.ProviderCredentialMissing, daemon.ProviderSendStagePolicy)
	dial := sendFailure(leaf.ProviderErrorReason, daemon.ProviderSendStageDial)
	invalid := sendFailure(leaf.ProviderResponseInvalid, daemon.ProviderSendStagePostWrite)
	for _, tc := range []settlementCase{
		{
			name: "pre-send policy failure", sender: sequenceSender(policy),
			reason: leaf.ProviderCredentialMissing, outcome: l0.SettlementReleased,
		},
		{
			name: "dial failure", sender: sequenceSender(dial),
			reason: leaf.ProviderErrorReason, outcome: l0.SettlementReleased,
		},
		{
			name: "provider error", sender: sequenceSender(status(statusBadRequest)),
			reason: leaf.ProviderErrorReason, outcome: l0.SettlementCharged, chargedReserved: true,
		},
		{
			name: "outcome unknown", sender: sequenceSender(status(statusUnavailable)),
			reason: leaf.ProviderOutcomeUnknown, outcome: l0.SettlementCharged, chargedReserved: true,
		},
		{
			name: "response invalid", sender: sequenceSender(invalid),
			reason: leaf.ProviderResponseInvalid, outcome: l0.SettlementCharged, chargedReserved: true,
		},
		{
			name: "unpriced success", sender: sequenceSender(reply("deepseek-flash-2026-12")),
			reason: leaf.ProviderPricingUnavailable, outcome: l0.SettlementCharged, chargedReserved: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) { assertSettlement(t, tc) })
	}
	t.Run("refused terminal append", testRefusedTerminalAppend)
}

//nolint:gocyclo // The settlement assertion checks released, unknown and reserved charge rows together.
func assertSettlement(t *testing.T, tc settlementCase) {
	t.Helper()
	journal := &providerTestJournal{}
	_, err := budgetProvider(t, journal, tc.sender).Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, tc.reason)
	permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
	settled := journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(permits) == 0 || len(settled) != 1 || settled[0].CallID != permits[0].CallID ||
		settled[0].DestinationID != permits[0].DestinationID ||
		settled[0].Outcome != tc.outcome || settled[0].BudgetDay != budgetDay {
		t.Fatalf("permits = %+v, settlements = %+v, want one %s settlement", permits, settled, tc.outcome)
	}
	if tc.outcome == l0.SettlementUnknown && (settled[0].CostStatus != "unknown" || settled[0].CostNUSD != nil) {
		t.Fatalf("unknown settlement = %+v, want cost_status unknown and no cost", settled[0])
	}
	if tc.chargedReserved {
		if settled[0].CostStatus != "unknown" || settled[0].CostSource != l0.UsageCostSourceUnknown ||
			settled[0].CostNUSD == nil || *settled[0].CostNUSD != *permits[0].EstimateNUSD ||
			settled[0].ReservedNUSD == nil || *settled[0].ReservedNUSD != *permits[0].EstimateNUSD {
			t.Fatalf("reserved charge settlement = %+v, want unknown at permit estimate %d",
				settled[0], *permits[0].EstimateNUSD)
		}
	}
	if tc.outcome == l0.SettlementReleased && (settled[0].CostNUSD == nil || *settled[0].CostNUSD != 0) {
		t.Fatalf("released settlement = %+v, want cost 0", settled[0])
	}
	actions := journal.actions()
	if last := actions[len(actions)-1]; last != daemon.EventProviderCallSettled {
		t.Fatalf("journal actions = %v, want the settlement in the terminal batch", actions)
	}
}

func testRefusedTerminalAppend(t *testing.T) {
	journal := &providerTestJournal{}
	journal.intercept = func(_ int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
		if inputs[0].ActionType == l0.CompatibleCallCompleted {
			return l1.JournalAck{}, errJournalDown
		}
		return ack, nil
	}
	sender := sequenceSender(reply("deepseek-flash"))
	provider := budgetProvider(t, journal, sender)
	_, err := provider.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	_, err = provider.Complete(t.Context(), otherwiseSameCall())
	assertProviderReason(t, err, priceUnavailable)
	if sender.count() != 1 {
		t.Fatalf("the unresolved reservation did not block the next paid send: %d sends", sender.count())
	}
	assertMockAdmittedOver(t, journal)
}

// assertMockAdmittedOver checks that a capped mock route answers over a journal with an unresolved paid call.
func assertMockAdmittedOver(t *testing.T, journal *providerTestJournal) {
	t.Helper()
	journal.intercept = nil
	cfg := admissionProviderConfig(journal, &fakeProviderSender{}, &logBuffer{},
		admissionSettings(t, "max_cost_per_day = 0.1\n"))
	cfg.Usage = journal.DailyUsage
	selection, err := l0.ResolveProviderSelection(&schemas.AiConfig{}, l0.SelectionEnv{
		Provider: schemas.Set(string(leaf.ProviderMock)),
	})
	if err != nil {
		t.Fatal(err)
	}
	mock, err := l0.NewMockProvider(selection.Mock, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	route, err := daemon.NewSelectedProviderBroker(selection, mock, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := route.Complete(t.Context(), sampleAdmittedCall()); err != nil {
		t.Fatalf("an unresolved paid call refused the mock route: %v", err)
	}
}

type failingUsage struct{}

func (failingUsage) DailyUsage(context.Context, string, time.Time, time.Time) (l0.DailyUsage, error) {
	return l0.DailyUsage{}, errors.New("journal read failed")
}

// TestUsageReadErrorRefusesBeforeSend checks that a failed journal read refuses a capped paid call.
func TestUsageReadErrorRefusesBeforeSend(t *testing.T) {
	journal := &providerTestJournal{}
	sender := sequenceSender(reply("deepseek-flash"))
	cfg := admissionProviderConfig(journal, sender, &logBuffer{}, admissionSettings(t, "max_cost_per_day = 0.1\n"))
	cfg.Usage = (failingUsage{}).DailyUsage
	_, err := admittedProvider(t, cfg).Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	assertAdmissionJournal(t, journal, leaf.ProviderAuditUnavailable)
	if sender.count() != 0 || slices.Contains(journal.actions(), daemon.EventEgressAllowed) {
		t.Fatalf("a failed usage read reached the permit or the transport: %v", journal.actions())
	}
}

func realBudgetConfig(t *testing.T, destinationCap string) schemas.Config {
	t.Helper()
	raw := `[system]
root = "."
allow_net = ["api.deepseek.com"]

[ai]
provider = "openai-chat"
max_tokens = 50000

[ai.compatible]
profile = "deepseek"

[rate_limiting]
enabled = false

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "internal"
` + destinationCap
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

func realBudgetProviderConfig(
	t *testing.T, journal *providerTestJournal, sender daemon.ProviderSender, destinationCap string,
) daemon.ProviderConfig {
	t.Helper()
	id := 0
	return daemon.ProviderConfig{
		Config:           realBudgetConfig(t, destinationCap),
		ConfigGeneration: "cfg-gen-1",
		Sender:           sender,
		Journal:          journal,
		Clock:            func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
		NewID: func() (string, error) {
			id++
			return fmt.Sprintf("real-budget-call-%d", id), nil
		},
		Logger: slog.New(slog.DiscardHandler),
		Usage:  journal.DailyUsage,
	}
}

// TestDestinationCapFromRealConfigFile checks the real config loader and paid admission path with and without
// a destination cap while rate limiting is disabled.
func TestDestinationCapFromRealConfigFile(t *testing.T) {
	t.Run("configured cap refuses before send", assertRealConfigDestinationCapRefuses)
	t.Run("omitted cap admits the paid call", assertRealConfigOmittedDestinationCapAdmits)
}

func assertRealConfigDestinationCapRefuses(t *testing.T) {
	t.Helper()
	journal := &providerTestJournal{}
	sender := admissionSender("deepseek-flash")
	cfg := realBudgetProviderConfig(t, journal, sender, "max_cost_per_day = 0.01\n")
	if cfg.Config.RateLimiting.Enabled {
		t.Fatal("rate_limiting.enabled = true, want false")
	}
	destinations := cfg.Config.Security.Egress.Destinations
	if len(destinations) != 1 || destinations[0].MaxCostPerDay == nil ||
		*destinations[0].MaxCostPerDay != 0.01 {
		t.Fatalf("decoded destinations = %+v, want deepseek cap 0.01", destinations)
	}
	_, err := admittedProvider(t, cfg).Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderDestinationBudgetExceeded)
	if sender.count() != 0 {
		t.Fatalf("destination cap refusal reached the transport %d times", sender.count())
	}
	if permits := journal.ledgerRows(t, daemon.EventEgressAllowed); len(permits) != 0 {
		t.Fatalf("destination cap refusal wrote permits: %+v", permits)
	}
	assertAdmissionRefusal(t, journal, leaf.ProviderDestinationBudgetExceeded, "deepseek")
}

func assertRealConfigOmittedDestinationCapAdmits(t *testing.T) {
	t.Helper()
	journal := &providerTestJournal{}
	sender := admissionSender("deepseek-flash")
	cfg := realBudgetProviderConfig(t, journal, sender, "")
	if destinations := cfg.Config.Security.Egress.Destinations; len(destinations) != 1 ||
		destinations[0].MaxCostPerDay != nil {
		t.Fatalf("decoded destinations = %+v, want no destination cap", destinations)
	}
	completion, err := admittedProvider(t, cfg).Complete(t.Context(), sampleAdmittedCall())
	if err != nil || completion.Content != "verified completion" {
		t.Fatalf("Complete = (%+v, %v), want an admitted paid call", completion, err)
	}
	if sender.count() != 1 {
		t.Fatalf("transport sends = %d, want 1", sender.count())
	}
}

func openRouterBudgetConfig(t *testing.T, maxCostPerDay float64, maxTokens int) schemas.Config {
	t.Helper()
	return openRouterBudgetConfigForModel(t, "openai/gpt-4o-mini", maxCostPerDay, maxTokens)
}

func openRouterBudgetConfigForModel(
	t *testing.T, model string, maxCostPerDay float64, maxTokens int,
) schemas.Config {
	t.Helper()
	raw := fmt.Sprintf(`[system]
root = "."
allow_net = ["openrouter.ai"]

[ai]
provider = "openrouter"
model = %q
max_tokens = %d

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[rate_limiting]
max_cost_per_day = %g

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "internal"
`, model, maxTokens, maxCostPerDay)
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

func openRouterBudgetBroker(
	t *testing.T, cfg schemas.Config, journal *providerTestJournal, sender *fakeProviderSender,
) daemon.ProviderBroker {
	t.Helper()
	brokerCfg := openRouterTestBrokerConfig(t, cfg, journal, sender, &logBuffer{})
	brokerCfg.Clock = func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) }
	provider, err := daemon.NewProviderBroker(brokerCfg)
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func openRouterCostReply(
	model string, promptTokens, completionTokens int64, reported *l0.ReportedCost,
) daemon.ProviderHTTPResult {
	return daemon.ProviderHTTPResult{
		StatusCode: providerTestStatusOK,
		Result: l0.CompatibleChatResult{
			Model: model, Content: "verified completion", FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{
				PromptTokens: promptTokens, CompletionTokens: completionTokens,
				TotalTokens: promptTokens + completionTokens,
			},
		},
		ReportedCost: reported,
	}
}

type openRouterCostSettledRow struct {
	CallID       string `json:"call_id"`
	Outcome      string `json:"outcome"`
	CostNUSD     *int64 `json:"cost_nusd"`
	CostStatus   string `json:"cost_status"`
	CostSource   string `json:"cost_source"`
	ReservedNUSD *int64 `json:"reserved_nusd"`
}

type openRouterCostCompletedRow struct {
	CostUSD      *float64 `json:"cost_usd"`
	CostStatus   string   `json:"cost_status"`
	CostSource   string   `json:"cost_source"`
	ReservedNUSD *int64   `json:"reserved_nusd"`
}

type openRouterCostUsageRow struct {
	Provider                 string   `json:"provider"`
	Model                    string   `json:"model"`
	CostUSD                  *float64 `json:"cost_usd"`
	CostStatus               string   `json:"cost_status"`
	CostSource               string   `json:"cost_source"`
	ReportedCreditsUSD       *float64 `json:"reported_credits_usd"`
	UpstreamInferenceCostUSD *float64 `json:"upstream_inference_cost_usd"`
	CacheDiscountUSD         *float64 `json:"cache_discount_usd"`
	EstimatedUSD             *float64 `json:"estimated_usd"`
	DeltaUSD                 *float64 `json:"delta_usd"`
}

func journalPayloadsFor(t *testing.T, journal *providerTestJournal, action string) []string {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	var payloads []string
	for _, rec := range journal.records {
		if rec.ActionType == action {
			payloads = append(payloads, rec.Payload)
		}
	}
	return payloads
}

func openRouterReservationNUSD(t *testing.T, journal *providerTestJournal) int64 {
	t.Helper()
	permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
	if len(permits) == 0 || permits[0].EstimateNUSD == nil || *permits[0].EstimateNUSD <= 0 {
		t.Fatalf("paid permit reservation = %+v, want positive estimate", permits)
	}
	return *permits[0].EstimateNUSD
}

func assertOneOpenRouterSettlement(
	t *testing.T, journal *providerTestJournal, reservedNUSD, wantCostNUSD int64,
	wantSource, wantStatus string,
) {
	t.Helper()
	payloads := journalPayloadsFor(t, journal, daemon.EventProviderCallSettled)
	if len(payloads) != 1 {
		t.Fatalf("provider.call.settled rows = %d, want 1", len(payloads))
	}
	var row openRouterCostSettledRow
	if err := json.Unmarshal([]byte(payloads[0]), &row); err != nil {
		t.Fatal(err)
	}
	if row.CallID == "" || row.Outcome != l0.SettlementCharged ||
		row.CostNUSD == nil || *row.CostNUSD != wantCostNUSD ||
		row.CostSource != wantSource || row.CostStatus != wantStatus ||
		row.ReservedNUSD == nil || *row.ReservedNUSD != reservedNUSD {
		t.Fatalf("settlement = %+v, want charged cost %d source %q status %q reserved %d",
			row, wantCostNUSD, wantSource, wantStatus, reservedNUSD)
	}
}

type openRouterExpectedUsage struct {
	Model                    string
	PromptTokens             int64
	CompletionTokens         int64
	CostUSD                  *float64
	CostStatus               string
	CostSource               string
	ReportedCreditsUSD       *float64
	UpstreamInferenceCostUSD *float64
	CacheDiscountUSD         *float64
	EstimatedUSD             float64
	DeltaUSD                 *float64
}

func assertOneOpenRouterUsage(
	t *testing.T, journal *providerTestJournal, want openRouterExpectedUsage,
) {
	t.Helper()
	payloads := journalPayloadsFor(t, journal, l0.CompatibleUsageRecorded)
	if len(payloads) != 1 {
		t.Fatalf("llm.usage rows = %d, want 1", len(payloads))
	}
	var row openRouterCostUsageRow
	if err := json.Unmarshal([]byte(payloads[0]), &row); err != nil {
		t.Fatal(err)
	}
	if want.Model == "" || row.Provider != "openrouter-"+want.Model || row.Model != want.Model ||
		row.CostStatus != want.CostStatus || row.CostSource != want.CostSource {
		t.Fatalf("usage identity/source = %+v, want model %q status %q source %q",
			row, want.Model, want.CostStatus, want.CostSource)
	}
	assertOptionalCostFloat(t, "usage cost_usd", row.CostUSD, want.CostUSD)
	assertOptionalCostFloat(t, "usage reported_credits_usd", row.ReportedCreditsUSD, want.ReportedCreditsUSD)
	assertOptionalCostFloat(t, "usage upstream_inference_cost_usd",
		row.UpstreamInferenceCostUSD, want.UpstreamInferenceCostUSD)
	assertOptionalCostFloat(t, "usage cache_discount_usd", row.CacheDiscountUSD, want.CacheDiscountUSD)
	assertOptionalCostFloat(t, "usage delta_usd", row.DeltaUSD, want.DeltaUSD)
	if row.EstimatedUSD == nil || math.Abs(*row.EstimatedUSD-want.EstimatedUSD) > 1e-12 {
		t.Fatalf("usage estimated_usd = %v, want %v", row.EstimatedUSD, want.EstimatedUSD)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payloads[0]), &fields); err != nil {
		t.Fatal(err)
	}
	if want.CostUSD == nil {
		if _, present := fields["cost_usd"]; present {
			t.Fatalf("usage payload contains cost_usd for absent cost: %s", payloads[0])
		}
	}
	if want.DeltaUSD == nil {
		if _, present := fields["delta_usd"]; present {
			t.Fatalf("usage payload contains delta_usd for absent delta: %s", payloads[0])
		}
	}
}

func assertOptionalCostFloat(t *testing.T, label string, got, want *float64) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("%s = %v, want nil", label, *got)
		}
		return
	}
	if got == nil || math.Abs(*got-*want) > 1e-12 {
		t.Fatalf("%s = %v, want %v", label, got, *want)
	}
}

func assertOneOpenRouterCompleted(
	t *testing.T, journal *providerTestJournal, reservedNUSD int64,
	wantCostUSD *float64, wantSource, wantStatus string,
) {
	t.Helper()
	payloads := journalPayloadsFor(t, journal, l0.CompatibleCallCompleted)
	if len(payloads) != 1 {
		t.Fatalf("llm.call.completed rows = %d, want 1", len(payloads))
	}
	var row openRouterCostCompletedRow
	if err := json.Unmarshal([]byte(payloads[0]), &row); err != nil {
		t.Fatal(err)
	}
	if row.CostSource != wantSource || row.CostStatus != wantStatus ||
		row.ReservedNUSD == nil || *row.ReservedNUSD != reservedNUSD {
		t.Fatalf("completed = %+v, want source %q status %q reserved %d",
			row, wantSource, wantStatus, reservedNUSD)
	}
	assertOptionalCostFloat(t, "completed cost_usd", row.CostUSD, wantCostUSD)
}

func runSingleOpenRouterCostCall(
	t *testing.T, reported *l0.ReportedCost, promptTokens, completionTokens int64,
) (*providerTestJournal, error) {
	t.Helper()
	return runSingleOpenRouterCostCallForModel(
		t, "openai/gpt-4o-mini", reported, promptTokens, completionTokens,
	)
}

func runSingleOpenRouterCostCallForModel(
	t *testing.T, model string, reported *l0.ReportedCost, promptTokens, completionTokens int64,
) (*providerTestJournal, error) {
	t.Helper()
	journal := &providerTestJournal{}
	sender := &fakeProviderSender{onSend: func(
		context.Context, broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		return openRouterCostReply(model, promptTokens, completionTokens, reported), nil
	}}
	provider := openRouterBudgetBroker(
		t, openRouterBudgetConfigForModel(t, model, 10, 100), journal, sender,
	)
	_, err := provider.Complete(t.Context(), sampleAdmittedCall())
	return journal, err
}

func thirdAdmittedCall() daemon.AdmittedCompletion {
	call := otherwiseSameCall()
	call.AttemptID += "-third"
	call.TraceID += "-third"
	return call
}

//nolint:gocognit,gocyclo // The reported cost test checks charging, ledgers and cap refusal together.
func TestReportedCostCountsAgainstCap(t *testing.T) {
	t.Parallel()
	const (
		reportedCredits = 0.0123
		reportedNUSD    = int64(12_300_000)
	)
	reply := func() daemon.ProviderHTTPResult {
		return openRouterCostReply(
			"openai/gpt-4o-mini", 10, 5, &l0.ReportedCost{CreditsUSD: new(reportedCredits)},
		)
	}

	t.Run("charges reported cost updates ledgers and caps next calls", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{onSend: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return reply(), nil
		}}
		provider := openRouterBudgetBroker(t, openRouterBudgetConfig(t, 0.0124, 100), journal, sender)
		if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
			t.Fatalf("first Complete: %v", err)
		}
		if _, err := provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
			t.Fatalf("second Complete within remaining cap: %v", err)
		}
		_, err := provider.Complete(t.Context(), thirdAdmittedCall())
		assertProviderReason(t, err, leaf.ProviderBudgetExceeded)
		if sender.count() != 2 {
			t.Fatalf("sender calls = %d, want 2", sender.count())
		}
		settled := decodeOpenRouterRows[openRouterCostSettledRow](
			t, journal, daemon.EventProviderCallSettled,
		)
		if len(settled) != 2 {
			t.Fatalf("settlement rows = %d, want 2", len(settled))
		}
		for index, row := range settled {
			if row.Outcome != l0.SettlementCharged || row.CostNUSD == nil ||
				*row.CostNUSD != reportedNUSD || row.CostSource != l0.UsageCostSourceProviderReported ||
				row.ReservedNUSD == nil || *row.ReservedNUSD <= 0 || row.CallID == "" {
				t.Fatalf("settlement %d = %+v, want reported charge %d", index, row, reportedNUSD)
			}
		}
		usageRows, err := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if usageRows.ChargedNUSD != 2*reportedNUSD ||
			usageRows.ByDestination["openrouter"].ChargedNUSD != 2*reportedNUSD {
			t.Fatalf("daily usage = %+v, want global and destination charged %d",
				usageRows, 2*reportedNUSD)
		}
		if !strings.Contains(journal.recordFor(t, daemon.EventProviderAdmissionRefused).Payload,
			`"reason":"budget_exceeded"`) {
			t.Fatalf("missing budget refusal row: %s",
				journal.recordFor(t, daemon.EventProviderAdmissionRefused).Payload)
		}
	})

	t.Run("remaining cap below reservation refuses before send", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{onSend: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return reply(), nil
		}}
		provider := openRouterBudgetBroker(t, openRouterBudgetConfig(t, 0.01232, 100), journal, sender)
		if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
			t.Fatalf("first Complete: %v", err)
		}
		_, err := provider.Complete(t.Context(), otherwiseSameCall())
		assertProviderReason(t, err, leaf.ProviderBudgetExceeded)
		if sender.count() != 1 {
			t.Fatalf("sender calls = %d, want 1", sender.count())
		}
		if settled := decodeOpenRouterRows[openRouterCostSettledRow](
			t, journal, daemon.EventProviderCallSettled,
		); len(settled) != 1 {
			t.Fatalf("settlement rows = %d, want 1", len(settled))
		}
	})
}

func decodeOpenRouterRows[T any](t *testing.T, journal *providerTestJournal, action string) []T {
	t.Helper()
	payloads := journalPayloadsFor(t, journal, action)
	rows := make([]T, 0, len(payloads))
	for _, payload := range payloads {
		var row T
		if err := json.Unmarshal([]byte(payload), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

func TestOpenRouterCostSourcesSettleOnce(t *testing.T) {
	t.Parallel()
	t.Run("reported through vendor key", func(t *testing.T) {
		t.Parallel()
		reported := &l0.ReportedCost{
			CreditsUSD: new(0.0123), UpstreamInferenceCostUSD: new(0.02), CacheDiscountUSD: new(0.001),
		}
		journal, err := runSingleOpenRouterCostCall(t, reported, 1000, 500)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		reserved := openRouterReservationNUSD(t, journal)
		reservedUSD := float64(reserved) / 1e9
		assertOneOpenRouterSettlement(t, journal, reserved, 12_300_000,
			l0.UsageCostSourceProviderReported, "")
		assertOneOpenRouterUsage(t, journal, openRouterExpectedUsage{
			Model:        "openai/gpt-4o-mini",
			PromptTokens: 1000, CompletionTokens: 500,
			CostUSD: new(0.0123), CostSource: l0.UsageCostSourceProviderReported,
			ReportedCreditsUSD: new(0.0123), UpstreamInferenceCostUSD: new(0.02),
			CacheDiscountUSD: new(0.001), EstimatedUSD: reservedUSD,
			DeltaUSD: new(0.0123 - reservedUSD),
		})
		assertOneOpenRouterCompleted(t, journal, reserved, new(0.0123),
			l0.UsageCostSourceProviderReported, "")
	})

	t.Run("estimated without reported cost", func(t *testing.T) {
		t.Parallel()
		journal, err := runSingleOpenRouterCostCall(t, nil, 1000, 500)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		reserved := openRouterReservationNUSD(t, journal)
		reservedUSD := float64(reserved) / 1e9
		assertOneOpenRouterSettlement(t, journal, reserved, 450_000,
			l0.UsageCostSourceEstimated, "")
		assertOneOpenRouterUsage(t, journal, openRouterExpectedUsage{
			Model:        "openai/gpt-4o-mini",
			PromptTokens: 1000, CompletionTokens: 500,
			CostUSD: new(0.00045), CostSource: l0.UsageCostSourceEstimated,
			EstimatedUSD: reservedUSD, DeltaUSD: new(0.00045 - reservedUSD),
		})
		assertOneOpenRouterCompleted(t, journal, reserved, new(0.00045),
			l0.UsageCostSourceEstimated, "")
	})

	t.Run("own-key same model stays partial", func(t *testing.T) {
		t.Parallel()
		reported := &l0.ReportedCost{
			CreditsUSD: new(0.0002), IsBYOK: true,
			UpstreamInferenceCostUSD: new(0.00021), CacheDiscountUSD: new(0.00003),
		}
		journal, err := runSingleOpenRouterCostCall(t, reported, 1000, 500)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		reserved := openRouterReservationNUSD(t, journal)
		reservedUSD := float64(reserved) / 1e9
		assertOneOpenRouterSettlement(t, journal, reserved, reserved,
			l0.UsageCostSourcePartial, l0.UsageCostSourcePartial)
		assertOneOpenRouterUsage(t, journal, openRouterExpectedUsage{
			Model:        "openai/gpt-4o-mini",
			PromptTokens: 1000, CompletionTokens: 500,
			CostSource: l0.UsageCostSourcePartial, CostStatus: l0.UsageCostSourcePartial,
			ReportedCreditsUSD: new(0.0002), UpstreamInferenceCostUSD: new(0.00021),
			CacheDiscountUSD: new(0.00003), EstimatedUSD: reservedUSD,
		})
		assertOneOpenRouterCompleted(t, journal, reserved, nil,
			l0.UsageCostSourcePartial, l0.UsageCostSourcePartial)
	})

	t.Run("invalid reported cost fails closed with consistent unknown rows", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name     string
			reported *l0.ReportedCost
		}{
			{"overflowing credits", &l0.ReportedCost{CreditsUSD: new(1e300)}},
			{"negative credits", &l0.ReportedCost{CreditsUSD: new(-0.01)}},
			{"NaN credits", &l0.ReportedCost{CreditsUSD: new(math.NaN())}},
			{"infinite credits", &l0.ReportedCost{CreditsUSD: new(math.Inf(1))}},
			{"BYOK overflowing credits", &l0.ReportedCost{CreditsUSD: new(1e300), IsBYOK: true}},
			{"invalid upstream inference cost", &l0.ReportedCost{
				CreditsUSD: new(0.0123), UpstreamInferenceCostUSD: new(math.Inf(1)),
			}},
			{"invalid cache discount", &l0.ReportedCost{
				CreditsUSD: new(0.0123), CacheDiscountUSD: new(-0.01),
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				journal, err := runSingleOpenRouterCostCall(t, tc.reported, 1000, 500)
				assertProviderReason(t, err, leaf.ProviderPricingUnavailable)
				reserved := openRouterReservationNUSD(t, journal)
				reservedUSD := float64(reserved) / 1e9
				assertOneOpenRouterSettlement(t, journal, reserved, reserved,
					l0.UsageCostSourceUnknown, l0.UsageCostSourceUnknown)
				assertOneOpenRouterUsage(t, journal, openRouterExpectedUsage{
					Model:        "openai/gpt-4o-mini",
					PromptTokens: 1000, CompletionTokens: 500,
					CostSource: l0.UsageCostSourceUnknown, CostStatus: l0.UsageCostSourceUnknown,
					EstimatedUSD: reservedUSD,
				})
				assertOneOpenRouterCompleted(t, journal, reserved, nil,
					l0.UsageCostSourceUnknown, l0.UsageCostSourceUnknown)
			})
		}
	})

	t.Run("unknown source settles reserved bound defensively", func(t *testing.T) {
		t.Parallel()
		const unsafeTokens = int64(1<<53) + 1
		journal, err := runSingleOpenRouterCostCall(t, nil, unsafeTokens, 5)
		assertProviderReason(t, err, leaf.ProviderPricingUnavailable)
		reserved := openRouterReservationNUSD(t, journal)
		reservedUSD := float64(reserved) / 1e9
		assertOneOpenRouterSettlement(t, journal, reserved, reserved,
			l0.UsageCostSourceUnknown, l0.UsageCostSourceUnknown)
		assertOneOpenRouterUsage(t, journal, openRouterExpectedUsage{
			Model:        "openai/gpt-4o-mini",
			PromptTokens: unsafeTokens, CompletionTokens: 5,
			CostSource: l0.UsageCostSourceUnknown, CostStatus: l0.UsageCostSourceUnknown,
			EstimatedUSD: reservedUSD,
		})
		assertOneOpenRouterCompleted(t, journal, reserved, nil,
			l0.UsageCostSourceUnknown, l0.UsageCostSourceUnknown)
	})

	t.Run("estimated max-safe completion overflow fails closed as unknown", func(t *testing.T) {
		t.Parallel()
		const (
			model             = "~deepseek/deepseek-flash-latest"
			maxSafeCompletion = int64(1<<53 - 1)
		)
		journal, err := runSingleOpenRouterCostCallForModel(t, model, nil, 0, maxSafeCompletion)
		assertProviderReason(t, err, leaf.ProviderPricingUnavailable)
		reserved := openRouterReservationNUSD(t, journal)
		reservedUSD := float64(reserved) / 1e9
		assertOneOpenRouterSettlement(t, journal, reserved, reserved,
			l0.UsageCostSourceUnknown, l0.UsageCostSourceUnknown)
		assertOneOpenRouterUsage(t, journal, openRouterExpectedUsage{
			Model:        model,
			PromptTokens: 0, CompletionTokens: maxSafeCompletion,
			CostSource: l0.UsageCostSourceUnknown, CostStatus: l0.UsageCostSourceUnknown,
			EstimatedUSD: reservedUSD,
		})
		assertOneOpenRouterCompleted(t, journal, reserved, nil,
			l0.UsageCostSourceUnknown, l0.UsageCostSourceUnknown)
	})
}

//nolint:gocognit,gocyclo // The BYOK test checks two-call upper-bound charging and reported-only settlement together.
func TestBYOKReceiptStaysPartialWithUpperBoundReservation(t *testing.T) {
	t.Parallel()
	t.Run("two own-key calls reserve and settle at upper bound", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		reported := &l0.ReportedCost{
			CreditsUSD: new(0.0002), IsBYOK: true,
			UpstreamInferenceCostUSD: new(0.00021), CacheDiscountUSD: new(0.00003),
		}
		sender := &fakeProviderSender{onSend: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return openRouterCostReply("openai/gpt-4o-mini", 10, 5, reported), nil
		}}
		provider := openRouterBudgetBroker(t, openRouterBudgetConfig(t, 0.01, 6000), journal, sender)
		if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
			t.Fatalf("first Complete: %v", err)
		}
		if _, err := provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
			t.Fatalf("second Complete: %v", err)
		}
		_, err := provider.Complete(t.Context(), thirdAdmittedCall())
		assertProviderReason(t, err, leaf.ProviderBudgetExceeded)
		if sender.count() != 2 {
			t.Fatalf("sender calls = %d, want 2", sender.count())
		}
		reserved := openRouterReservationNUSD(t, journal)
		settled := decodeOpenRouterRows[openRouterCostSettledRow](t, journal, daemon.EventProviderCallSettled)
		if len(settled) != 2 {
			t.Fatalf("settlement rows = %d, want 2", len(settled))
		}
		for index, row := range settled {
			if row.Outcome != l0.SettlementCharged || row.CostNUSD == nil ||
				*row.CostNUSD != reserved || row.CostSource != l0.UsageCostSourcePartial ||
				row.CostStatus != l0.UsageCostSourcePartial || row.ReservedNUSD == nil ||
				*row.ReservedNUSD != reserved {
				t.Fatalf("own-key settlement %d = %+v, want reserved %d partial", index, row, reserved)
			}
		}
		usageRows := decodeOpenRouterRows[openRouterCostUsageRow](t, journal, l0.CompatibleUsageRecorded)
		if len(usageRows) != 2 {
			t.Fatalf("usage rows = %d, want 2", len(usageRows))
		}
		for index, row := range usageRows {
			if row.CostUSD != nil || row.CostSource != l0.UsageCostSourcePartial ||
				row.CostStatus != l0.UsageCostSourcePartial {
				t.Fatalf("own-key usage %d = %+v, want partial without cost_usd", index, row)
			}
			assertOptionalCostFloat(t, "own-key reported credits", row.ReportedCreditsUSD, new(0.0002))
			assertOptionalCostFloat(t, "own-key upstream", row.UpstreamInferenceCostUSD, new(0.00021))
			assertOptionalCostFloat(t, "own-key cache discount", row.CacheDiscountUSD, new(0.00003))
		}
		usage, err := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if usage.ChargedNUSD != 2*reserved ||
			usage.ByDestination["openrouter"].ChargedNUSD != 2*reserved {
			t.Fatalf("daily usage = %+v, want two upper bounds %d", usage, 2*reserved)
		}
		if reserved == 200_000 {
			t.Fatalf("unexpected reservation equals reported credits charge %d", reserved)
		}
	})

	t.Run("reported credits only still stay partial", func(t *testing.T) {
		t.Parallel()
		reported := &l0.ReportedCost{CreditsUSD: new(0.0002), IsBYOK: true}
		journal, err := runSingleOpenRouterCostCall(t, reported, 10, 5)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		reserved := openRouterReservationNUSD(t, journal)
		assertOneOpenRouterSettlement(t, journal, reserved, reserved,
			l0.UsageCostSourcePartial, l0.UsageCostSourcePartial)
		if settled := decodeOpenRouterRows[openRouterCostSettledRow](
			t, journal, daemon.EventProviderCallSettled,
		); len(settled) != 1 || settled[0].CostNUSD == nil || *settled[0].CostNUSD == 200_000 {
			t.Fatalf("reported-only BYOK exact settlement = %+v, want reserved only", settled)
		}
		assertOneOpenRouterUsage(t, journal, openRouterExpectedUsage{
			Model:        "openai/gpt-4o-mini",
			PromptTokens: 10, CompletionTokens: 5,
			CostSource: l0.UsageCostSourcePartial, CostStatus: l0.UsageCostSourcePartial,
			ReportedCreditsUSD: new(0.0002), EstimatedUSD: float64(reserved) / 1e9,
		})
	})
}

func assertReservedChargedSettlement(t *testing.T, journal *providerTestJournal, wantEstimate int64) {
	t.Helper()
	settled := journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != 1 {
		t.Fatalf("settlement rows = %d, want 1", len(settled))
	}
	row := settled[0]
	if row.Outcome != l0.SettlementCharged || row.CostStatus != "unknown" ||
		row.CostSource != l0.UsageCostSourceUnknown || row.CostNUSD == nil ||
		*row.CostNUSD != wantEstimate || row.ReservedNUSD == nil || *row.ReservedNUSD != wantEstimate {
		t.Fatalf("settlement = %+v, want charged unknown at reserved %d", row, wantEstimate)
	}
}

func assertPreSendRelease(t *testing.T, stage daemon.ProviderSendStage, reason leaf.ProviderReason) {
	t.Helper()
	journal := &providerTestJournal{}
	failOnce := true
	sender := &fakeProviderSender{onSend: func(
		context.Context, broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		if failOnce {
			return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: reason, Stage: stage}
		}
		return admissionReply("deepseek-flash"), nil
	}}
	cfg := admissionProviderConfig(
		journal, sender, &logBuffer{},
		admissionSettings(t, "max_calls_per_minute = 1\nmax_cost_per_day = 0.08\n"),
	)
	cfg.Config.AIRetry.MaxAttempts = 1
	provider := admittedProvider(t, cfg)
	_, err := provider.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, reason)
	settled := journal.ledgerRows(t, daemon.EventProviderCallSettled)
	if len(settled) != 1 || settled[0].Outcome != l0.SettlementReleased ||
		settled[0].CostNUSD == nil || *settled[0].CostNUSD != 0 {
		t.Fatalf("settlement = %+v, want one released row with cost 0", settled)
	}
	usage, err := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
	if err != nil || usage.ChargedNUSD != 0 || usage.UnknownCalls != 0 || len(usage.Unresolved) != 0 {
		t.Fatalf("DailyUsage = %+v (%v), want zero charged and resolved", usage, err)
	}
	failOnce = false
	if _, err = provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
		t.Fatalf("released reservation blocked follow-up call: %v", err)
	}
}

// TestFailedCallReleasesReservation checks confirmed pre-send dial and policy failures release cost 0.
func TestFailedCallReleasesReservation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		stage  daemon.ProviderSendStage
		reason leaf.ProviderReason
	}{
		{"pre-send dial refusal", daemon.ProviderSendStageDial, leaf.ProviderErrorReason},
		{"pre-send policy refusal", daemon.ProviderSendStagePolicy, leaf.ProviderCredentialMissing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertPreSendRelease(t, tc.stage, tc.reason)
		})
	}
}

// TestPostSendExplicitRejectionKeepsReservation checks post-send 400 and 429 rejections charge reserved spend.
func TestPostSendExplicitRejectionKeepsReservation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status int
	}{
		{"post-send 400 rejection", statusBadRequest},
		{"post-send 429 rejection", statusTooManyRequests},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			journal := &providerTestJournal{}
			now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
			sender := sequenceSender(func() (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{
					StatusCode: tc.status, Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			})
			cfg := admissionProviderConfig(
				journal, sender, &logBuffer{}, admissionSettings(t, "max_cost_per_day = 0.08\n"),
			)
			cfg.Clock = func() time.Time { return now }
			cfg.Config.AIRetry.MaxAttempts = 1
			provider := admittedProvider(t, cfg)
			_, err := provider.Complete(t.Context(), sampleAdmittedCall())
			assertProviderReason(t, err, leaf.ProviderErrorReason)
			permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
			if len(permits) != 1 || permits[0].EstimateNUSD == nil || *permits[0].EstimateNUSD <= 0 {
				t.Fatalf("permits = %+v, want one paid reservation", permits)
			}
			reserved := *permits[0].EstimateNUSD
			assertReservedChargedSettlement(t, journal, reserved)
			usage, err := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
			if err != nil || usage.ChargedNUSD != reserved || usage.UnknownCalls != 0 || len(usage.Unresolved) != 0 {
				t.Fatalf("DailyUsage = %+v (%v), want charged %d", usage, err, reserved)
			}
			now = now.Add(l0.CircuitDefaultPlain429Cooldown + time.Second)
			_, err = provider.Complete(t.Context(), otherwiseSameCall())
			assertProviderReason(t, err, leaf.ProviderBudgetExceeded)
			if sender.count() != 1 {
				t.Fatalf("post-send rejection failed to hold cap: sends = %d, want 1", sender.count())
			}
		})
	}
}

// TestUnknownOutcomeKeepsReservation checks outcome_unknown charges reserved spend with one settlement row.
func TestUnknownOutcomeKeepsReservation(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	sender := sequenceSender(func() (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason: leaf.ProviderOutcomeUnknown, Stage: daemon.ProviderSendStagePostWrite,
			WriteMayHaveBegun: true,
		}
	})
	provider := budgetProvider(t, journal, sender)
	_, err := provider.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderOutcomeUnknown)
	permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
	if len(permits) != 1 || permits[0].EstimateNUSD == nil || *permits[0].EstimateNUSD <= 0 {
		t.Fatalf("permits = %+v, want one paid reservation", permits)
	}
	reserved := *permits[0].EstimateNUSD
	assertReservedChargedSettlement(t, journal, reserved)
	usage, err := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
	if err != nil || usage.ChargedNUSD != reserved || usage.UnknownCalls != 0 || len(usage.Unresolved) != 0 {
		t.Fatalf("DailyUsage = %+v (%v), want charged %d", usage, err, reserved)
	}
}

// TestUnknownOutcomeStaysChargedAcrossRestart checks that an unknown outcome stays charged across restart.
func TestUnknownOutcomeStaysChargedAcrossRestart(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	unknownSender := sequenceSender(func() (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{
			StatusCode: statusUnavailable, Stage: daemon.ProviderSendStagePostWrite,
		}, nil
	})
	// DeepSeek reservation for 50k max tokens is ~$0.0600; cap $0.13 allows two reservations, not three.
	capLimits := admissionSettings(t, "max_cost_per_day = 0.13\n")
	firstBroker := admittedProvider(t, admissionProviderConfig(journal, unknownSender, &logBuffer{}, capLimits))
	_, err := firstBroker.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderOutcomeUnknown)
	reserved := *journal.ledgerRows(t, daemon.EventEgressAllowed)[0].EstimateNUSD
	assertReservedChargedSettlement(t, journal, reserved)

	// Restart a fresh broker over the same journal: one call within remaining cap succeeds, next exceeds cap.
	restartedSender := &fakeProviderSender{onSend: func(
		context.Context, broker.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		return admissionReplyWithUsage("deepseek-flash", 10, 50_000), nil
	}}
	restartedCfg := admissionProviderConfig(journal, restartedSender, &logBuffer{}, capLimits)
	var restartedIDs atomic.Int64
	restartedCfg.NewID = func() (string, error) {
		return fmt.Sprintf("restarted-%d", restartedIDs.Add(1)), nil
	}
	restarted := admittedProvider(t, restartedCfg)
	if _, err = restarted.Complete(t.Context(), otherwiseSameCall()); err != nil {
		t.Fatalf("second call within remaining cap after restart: %v", err)
	}
	_, err = restarted.Complete(t.Context(), thirdAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderBudgetExceeded)
	if restartedSender.count() != 1 {
		t.Fatalf("restarted sender calls = %d, want 1", restartedSender.count())
	}
}

func assertDuplicateReceiptBlocked(t *testing.T, duplicateFmt string) {
	t.Helper()
	journal := &providerTestJournal{}
	sender := admissionSender("deepseek-flash")
	provider := budgetProvider(t, journal, sender)
	if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
		t.Fatalf("first Complete: %v", err)
	}
	callID := journal.ledgerRows(t, daemon.EventEgressAllowed)[0].CallID
	dup := l1.JournalInput{
		ID: "dup-settlement", TraceID: "dup-trace", Actor: "test",
		ActionType: daemon.EventProviderCallSettled,
		Payload:    []byte(fmt.Sprintf(duplicateFmt, callID, budgetDay)),
		Timestamp:  time.Date(2026, 12, 8, 12, 1, 0, 0, time.UTC),
	}
	if _, err := journal.AppendInputs(t.Context(), []l1.JournalInput{dup}); err != nil {
		t.Fatal(err)
	}
	usage, err := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if usage.UnknownCalls != 1 || usage.ChargedNUSD != 0 {
		t.Fatalf("DailyUsage = %+v, want 1 unknown call and no doubled charge", usage)
	}
	_, err = provider.Complete(t.Context(), otherwiseSameCall())
	assertProviderReason(t, err, priceUnavailable)
	if sender.count() != 1 {
		t.Fatalf("duplicate receipt allowed another send: %d", sender.count())
	}
}

// TestDuplicateReceiptDoesNotFreeOrDoubleCharge checks duplicate settlement rows fail closed without freeing spend.
func TestDuplicateReceiptDoesNotFreeOrDoubleCharge(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		duplicate string
	}{
		{
			"duplicate release cannot free charge",
			`{"call_id":%q,"budget_day":%q,"outcome":"released","cost_nusd":0}`,
		},
		{
			"duplicate charge cannot double charge",
			`{"call_id":%q,"budget_day":%q,"outcome":"charged","cost_nusd":100,"reserved_nusd":100}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertDuplicateReceiptBlocked(t, tc.duplicate)
		})
	}
}

// TestInitialPermitAuditFailureReleasesWithoutCharge checks an initial permit failure releases cleanly.
func TestInitialPermitAuditFailureReleasesWithoutCharge(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	journal.intercept = func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
		if call == 1 {
			return l1.JournalAck{}, errJournalDown
		}
		return ack, nil
	}
	sender := admissionSender("deepseek-flash")
	cfg := admissionProviderConfig(
		journal, sender, &logBuffer{},
		admissionSettings(t, "max_calls_per_minute = 1\nmax_cost_per_day = 0.08\n"),
	)
	provider := admittedProvider(t, cfg)
	_, err := provider.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	if sender.count() != 0 {
		t.Fatalf("initial permit audit failure reached transport %d times", sender.count())
	}
	if permits := journal.ledgerRows(t, daemon.EventEgressAllowed); len(permits) != 0 {
		t.Fatalf("initial permit audit failure wrote permits: %+v", permits)
	}
	if settled := journal.ledgerRows(t, daemon.EventProviderCallSettled); len(settled) != 0 {
		t.Fatalf("initial permit audit failure wrote settlements: %+v", settled)
	}
	if _, err = provider.Complete(t.Context(), otherwiseSameCall()); err != nil {
		t.Fatalf("released initial audit failure blocked follow-up call: %v", err)
	}
}

func assertInvalidSettlementWriteRejected(t *testing.T) {
	t.Helper()
	zero, neg, pos, overflow := int64(0), int64(-1), int64(100), int64(math.MaxInt64)
	cases := []struct {
		name     string
		outcome  string
		cost     *int64
		reserved *int64
		source   string
		status   string
	}{
		{"negative cost", l0.SettlementCharged, &neg, &pos, l0.UsageCostSourceEstimated, ""},
		{"overflow cost", l0.SettlementCharged, &overflow, &pos, l0.UsageCostSourceEstimated, ""},
		{"missing cost on charged", l0.SettlementCharged, nil, &pos, l0.UsageCostSourceEstimated, ""},
		{"zero reserved on charged", l0.SettlementCharged, &pos, &zero, l0.UsageCostSourceEstimated, ""},
		{"negative reserved on charged", l0.SettlementCharged, &pos, &neg, l0.UsageCostSourceEstimated, ""},
		{"missing reserved on charged", l0.SettlementCharged, &pos, nil, l0.UsageCostSourceEstimated, ""},
		{"overflow reserved on charged", l0.SettlementCharged, &pos, &overflow, l0.UsageCostSourceEstimated, ""},
		{"missing cost on released", l0.SettlementReleased, nil, nil, "", ""},
		{"non-zero cost on released", l0.SettlementReleased, &pos, nil, "", ""},
		{"negative cost on released", l0.SettlementReleased, &neg, nil, "", ""},
		{"unknown outcome", l0.SettlementUnknown, nil, nil, "", "unknown"},
		{"empty outcome", "", &zero, nil, "", ""},
		{"invalid cost source", l0.SettlementCharged, &pos, &pos, "bogus", ""},
		{"invalid cost status", l0.SettlementCharged, &pos, &pos, l0.UsageCostSourceEstimated, "bogus"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := daemon.ValidateSettlementWrite(
				tc.outcome, tc.cost, tc.reserved, tc.source, tc.status,
			); err == nil {
				t.Fatalf("ValidateSettlementWrite(%s) = nil, want error", tc.name)
			}
		})
	}
}

// TestSettlementRejectsMalformedAndNegativeAmounts checks that the write path refuses invalid amounts.
// The journalstore usage tests prove that the fold fails closed on such rows.
func TestSettlementRejectsMalformedAndNegativeAmounts(t *testing.T) {
	t.Parallel()
	t.Run("write path rejects invalid settlement payloads", func(t *testing.T) {
		t.Parallel()
		assertInvalidSettlementWriteRejected(t)
	})
}

const openRouterNoUsageReply = `{"model":"openai/gpt-4o-mini",` +
	`"choices":[{"message":{"role":"assistant","content":"verified completion"},"finish_reason":"stop"}]%s}`

const openRouterZeroUsage = `,"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}`

// decodedOpenRouterReply decodes one wire reply with the given usage member, as the transport does.
func decodedOpenRouterReply(t *testing.T, usage string) daemon.ProviderHTTPResult {
	t.Helper()
	result, reported, err := l0.DecodeOpenRouterResponse(
		fmt.Appendf(nil, openRouterNoUsageReply, usage),
		l0.OpenRouterDefaultResponseBytes, "openai/gpt-4o-mini",
	)
	if err != nil {
		t.Fatalf("DecodeOpenRouterResponse: %v", err)
	}
	return daemon.ProviderHTTPResult{
		StatusCode: providerTestStatusOK, ReportedCost: reported,
		Result: l0.CompatibleChatResult{
			Model: result.Model, Content: result.Content,
			FinishReason: leaf.ProviderFinishStop, Usage: result.Usage,
		},
	}
}

// openRouterReplySender answers completions and tool rounds with the same decoded reply.
func openRouterReplySender(reply daemon.ProviderHTTPResult) *fakeProviderSender {
	return &fakeProviderSender{
		onSend: func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return reply, nil
		},
		onSendRound: func(context.Context, broker.EgressPermit) (daemon.ProviderRoundHTTPResult, error) {
			content := reply.Result.Content
			return daemon.ProviderRoundHTTPResult{
				StatusCode: reply.StatusCode, Stage: daemon.ProviderSendStagePostWrite,
				ReportedCost: reply.ReportedCost,
				Result: l0.CompatibleChatToolRoundResult{
					Model: reply.Result.Model, Content: &content,
					FinishReason: reply.Result.FinishReason, Usage: reply.Result.Usage,
				},
			}, nil
		},
	}
}

type paidCallShape struct {
	name string
	call func(context.Context, daemon.ProviderBroker) error
}

func paidCallShapes(round daemon.AdmittedRound) []paidCallShape {
	return []paidCallShape{
		{"completion", func(ctx context.Context, provider daemon.ProviderBroker) error {
			_, err := provider.Complete(ctx, sampleAdmittedCall())
			return err
		}},
		{"tool round", func(ctx context.Context, provider daemon.ProviderBroker) error {
			_, err := provider.CompleteRound(ctx, round)
			return err
		}},
	}
}

// TestOpenRouterReplyWithoutUsageSettlesReservedBound checks that a paid reply which names no
// tokens and no cost is delivered and charged at the reserved upper bound.
func TestOpenRouterReplyWithoutUsageSettlesReservedBound(t *testing.T) {
	t.Parallel()
	usages := []struct{ name, member string }{
		{"absent", ""},
		{"null", `,"usage":null`},
		{"all zero", openRouterZeroUsage},
	}
	for _, usage := range usages {
		for _, shape := range paidCallShapes(openRouterInternalRound(false)) {
			t.Run(usage.name+" "+shape.name, func(t *testing.T) {
				t.Parallel()
				journal := &providerTestJournal{}
				provider := openRouterBudgetBroker(t, openRouterBudgetConfig(t, 10, 100), journal,
					openRouterReplySender(decodedOpenRouterReply(t, usage.member)))
				if err := shape.call(t.Context(), provider); err != nil {
					t.Fatalf("reply not delivered: %v", err)
				}
				reserved := openRouterReservationNUSD(t, journal)
				reservedUSD := float64(reserved) / 1e9
				assertOneOpenRouterSettlement(t, journal, reserved, reserved,
					l0.UsageCostSourceEstimated, "")
				assertOneOpenRouterUsage(t, journal, openRouterExpectedUsage{
					Model: "openai/gpt-4o-mini", CostUSD: new(reservedUSD),
					CostSource: l0.UsageCostSourceEstimated, EstimatedUSD: reservedUSD, DeltaUSD: new(0.0),
				})
				assertOneOpenRouterCompleted(t, journal, reserved, new(reservedUSD),
					l0.UsageCostSourceEstimated, "")
			})
		}
	}
}

// TestOpenRouterReportedCostWinsWithoutTokens checks that a reported cost, zero included, is charged
// as reported when the reply names no tokens.
func TestOpenRouterReportedCostWinsWithoutTokens(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cost     string
		wantNUSD int64
	}{{"0", 0}, {"0.000002", 2000}}
	for _, tc := range cases {
		t.Run(tc.cost, func(t *testing.T) {
			t.Parallel()
			journal := &providerTestJournal{}
			usage := strings.TrimSuffix(openRouterZeroUsage, "}") + `,"cost":` + tc.cost + `}`
			provider := openRouterBudgetBroker(t, openRouterBudgetConfig(t, 10, 100), journal,
				openRouterReplySender(decodedOpenRouterReply(t, usage)))
			if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
				t.Fatalf("Complete: %v", err)
			}
			assertOneOpenRouterSettlement(t, journal, openRouterReservationNUSD(t, journal), tc.wantNUSD,
				l0.UsageCostSourceProviderReported, "")
		})
	}
}

// TestPaidCompatibleZeroUsageSettlesReservedBound applies the same bound to a priced compatible route.
func TestPaidCompatibleZeroUsageSettlesReservedBound(t *testing.T) {
	t.Parallel()
	round := openRouterInternalRound(false)
	for _, shape := range paidCallShapes(round) {
		t.Run(shape.name, func(t *testing.T) {
			t.Parallel()
			journal := &providerTestJournal{}
			sender := openRouterReplySender(admissionReplyWithUsage("deepseek-flash", 0, 0))
			provider := budgetProvider(t, journal, sender)
			if err := shape.call(t.Context(), provider); err != nil {
				t.Fatalf("reply not delivered: %v", err)
			}
			reserved := openRouterReservationNUSD(t, journal)
			reservedUSD := float64(reserved) / 1e9
			assertOneOpenRouterSettlement(t, journal, reserved, reserved,
				l0.UsageCostSourceEstimated, "")
			for _, action := range []string{l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded} {
				rows := decodeOpenRouterRows[openRouterCostCompletedRow](t, journal, action)
				if len(rows) != 1 || rows[0].CostSource != l0.UsageCostSourceEstimated || rows[0].CostStatus != "" {
					t.Fatalf("%s rows = %+v, want one estimated row", action, rows)
				}
				assertOptionalCostFloat(t, action+" cost_usd", rows[0].CostUSD, new(reservedUSD))
			}
		})
	}
}

func byokReportedCost() *l0.ReportedCost {
	return &l0.ReportedCost{CreditsUSD: new(0.0002), IsBYOK: true, UpstreamInferenceCostUSD: new(0.00021)}
}

// byokChain answers both OpenRouter models of the two-hop chain with an own-key receipt. The call of
// secondModel does not reach the primary model, so it reserves and settles on the second model.
func byokChain(parked chan parkedSend, secondModel daemon.AdmittedCompletion) *fakeProviderSender {
	sender := parkingSender(parked, func(permit broker.EgressPermit) bool {
		return permit.AttemptID() == secondModel.AttemptID && permit.Route().Model == "openai/gpt-4o-mini"
	})
	send := sender.onSend
	sender.onSend = func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		result, err := send(ctx, permit)
		if err == nil {
			result.ReportedCost = byokReportedCost()
		}
		return result, err
	}
	return sender
}

// byokBroker builds a broker over journal with a global cap and an optional OpenRouter destination cap.
func byokBroker(
	t *testing.T, journal *providerTestJournal, sender *fakeProviderSender, idPrefix string,
	global, destination int64,
) daemon.ProviderBroker {
	t.Helper()
	// The attempts budget is shared by the primary and the hop. A large output bound keeps the caps
	// above the configuration minimum.
	twoHop := openRouterTwoHopConfigRaw(3, "[ai_retry.providers.openrouter]\nmax_attempts = 1\nbackoff_base_ms = 100\n")
	twoHop = strings.ReplaceAll(twoHop, "max_tokens = 1000", "max_tokens = 50000")
	raw := strings.Replace(twoHop, "max_cost_per_day = 1000",
		fmt.Sprintf("max_cost_per_day = %.9f", usdOfNUSD(global)), 1)
	if destination != 0 {
		raw = strings.Replace(raw, "id = \"openrouter\"\n",
			fmt.Sprintf("id = \"openrouter\"\nmax_cost_per_day = %.9f\n", usdOfNUSD(destination)), 1)
	}
	cfg := fallbackBrokerConfig(t, decodeFallbackConfig(t, raw), journal, sender, &logBuffer{},
		newCircuitFakeClock(circuitEpoch()))
	var ids atomic.Int64
	cfg.NewID = func() (string, error) { return fmt.Sprintf("%s-%d", idPrefix, ids.Add(1)), nil }
	return admittedProvider(t, cfg)
}

// byokEstimates returns the upper-bound reservations of the two models of the chain.
func byokEstimates(t *testing.T) (first, second int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	journal := &providerTestJournal{}
	parked := make(chan parkedSend, 1)
	call := fallbackCall(2)
	provider := byokBroker(t, journal, byokChain(parked, call), "probe", nanoUSDPerUSD, 0)
	done := startCall(ctx, provider, call)
	await(ctx, t, parked).succeed()
	if err := await(ctx, t, done); err != nil {
		t.Fatal(err)
	}
	estimates := ledgerEstimate(t, journal, call.AttemptID)
	if len(estimates) != 2 || estimates[0] <= 0 || estimates[1] <= 0 || estimates[0] == estimates[1] {
		t.Fatalf("estimates = %v, want two different positive upper bounds", estimates)
	}
	return estimates[0], estimates[1]
}

// runConcurrentBYOKPair holds one own-key call per model and then completes both.
func runConcurrentBYOKPair(
	ctx context.Context, t *testing.T, provider daemon.ProviderBroker, parked chan parkedSend,
) {
	t.Helper()
	first := startCall(ctx, provider, fallbackCall(1))
	firstSend := await(ctx, t, parked)
	second := startCall(ctx, provider, fallbackCall(2))
	secondSend := await(ctx, t, parked)
	if firstSend.permit.Route().Model == secondSend.permit.Route().Model {
		t.Fatalf("both calls used model %s", firstSend.permit.Route().Model)
	}
	firstSend.succeed()
	secondSend.succeed()
	for _, done := range []<-chan error{first, second} {
		if err := await(ctx, t, done); err != nil {
			t.Fatal(err)
		}
	}
}

// assertBYOKPartialRows checks that every charged settlement is partial at its reservation and that
// usage rows keep the reported credits and the upstream cost apart from the unknown charged cost.
func assertBYOKPartialRows(t *testing.T, journal *providerTestJournal, wantCharged int64) {
	t.Helper()
	var charged int64
	count := 0
	for _, row := range journal.ledgerRows(t, daemon.EventProviderCallSettled) {
		if row.Outcome == l0.SettlementReleased {
			continue
		}
		if row.CostSource != l0.UsageCostSourcePartial || row.CostStatus != l0.UsageCostSourcePartial ||
			row.CostNUSD == nil || row.ReservedNUSD == nil || *row.CostNUSD != *row.ReservedNUSD {
			t.Fatalf("own-key settlement = %+v, want partial at the reserved bound", row)
		}
		charged += *row.CostNUSD
		count++
	}
	usageRows := decodeOpenRouterRows[openRouterCostUsageRow](t, journal, l0.CompatibleUsageRecorded)
	if count != 2 || len(usageRows) != 2 || charged != wantCharged {
		t.Fatalf("charged settlements = %d, usage rows = %d, charged = %d, want 2, 2 and %d",
			count, len(usageRows), charged, wantCharged)
	}
	for _, row := range usageRows {
		if row.CostUSD != nil || row.CostSource != l0.UsageCostSourcePartial {
			t.Fatalf("own-key usage = %+v, want partial without an exact cost", row)
		}
		assertOptionalCostFloat(t, "reported credits", row.ReportedCreditsUSD, new(0.0002))
		assertOptionalCostFloat(t, "upstream", row.UpstreamInferenceCostUSD, new(0.00021))
	}
}

func TestBYOKPartialReservationUpperBound(t *testing.T) {
	t.Parallel()
	first, second := byokEstimates(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	journal := &providerTestJournal{}
	parked := make(chan parkedSend, 4)
	sender := byokChain(parked, fallbackCall(2))
	// The third call would fit only if the two settled calls had charged less than their upper bounds.
	provider := byokBroker(t, journal, sender, "byok", 2*first+second-1, 0)
	runConcurrentBYOKPair(ctx, t, provider, parked)
	sends := sender.count()
	_, err := provider.Complete(ctx, fallbackCall(3))
	assertProviderReason(t, err, budgetExceeded)
	if sender.count() != sends {
		t.Fatalf("refused call reached the transport: %d sends, want %d", sender.count(), sends)
	}
	assertBYOKPartialRows(t, journal, first+second)
}

func TestBYOKReceiptStaysPartialAcrossRestart(t *testing.T) {
	t.Parallel()
	first, second := byokEstimates(t)
	cases := []struct {
		name                string
		global, destination int64
		want                leaf.ProviderReason
	}{
		{"global cap", 2*first + second, 0, budgetExceeded},
		{"destination cap", nanoUSDPerUSD, 2*first + second, leaf.ProviderDestinationBudgetExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			journal := &providerTestJournal{}
			parked := make(chan parkedSend, 4)
			before := byokBroker(t, journal, byokChain(parked, fallbackCall(2)), "before", tc.global, tc.destination)
			runConcurrentBYOKPair(ctx, t, before, parked)
			assertBYOKPartialRows(t, journal, first+second)

			sender := byokChain(parked, fallbackCall(2))
			restarted := byokBroker(t, journal, sender, "after", tc.global, tc.destination)
			// Exactly one more primary upper bound fits above the charged total.
			fits := startCall(ctx, restarted, fallbackCall(3))
			await(ctx, t, parked).succeed()
			if err := await(ctx, t, fits); err != nil {
				t.Fatalf("a call within the cap after restart: %v", err)
			}
			_, err := restarted.Complete(ctx, fallbackCall(4))
			assertProviderReason(t, err, tc.want)
			day := journal.ledgerRows(t, daemon.EventEgressAllowed)[0].BudgetDay
			usage, usageErr := journal.DailyUsage(ctx, day, time.Time{}, time.Time{})
			if usageErr != nil || sender.count() != 1 || usage.ChargedNUSD != 2*first+second ||
				usage.ByDestination["openrouter"].ChargedNUSD != 2*first+second {
				t.Fatalf("usage = %+v (%v), sends = %d, want charged %d", usage, usageErr, sender.count(),
					2*first+second)
			}
		})
	}
}

func TestReleaseRetainFailureClassTable(t *testing.T) {
	t.Parallel()
	answer := func(code int) func() (daemon.ProviderHTTPResult, error) {
		return func() (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{StatusCode: code, Stage: daemon.ProviderSendStagePostWrite}, nil
		}
	}
	fail := func(reason leaf.ProviderReason, stage daemon.ProviderSendStage) func() (daemon.ProviderHTTPResult, error) {
		return func() (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
				Reason: reason, Stage: stage, WriteMayHaveBegun: stage == daemon.ProviderSendStagePostWrite,
			}
		}
	}
	const post = daemon.ProviderSendStagePostWrite
	cases := []struct {
		name     string
		send     func() (daemon.ProviderHTTPResult, error)
		want     leaf.ProviderReason
		released bool
	}{
		{
			"pre-send policy", fail(leaf.ProviderCredentialMissing, daemon.ProviderSendStagePolicy),
			leaf.ProviderCredentialMissing, true,
		},
		{
			"pre-send dial", fail(leaf.ProviderErrorReason, daemon.ProviderSendStageDial),
			leaf.ProviderErrorReason, true,
		},
		{
			"cancel before send", fail(leaf.ProviderCancelled, daemon.ProviderSendStageDial),
			leaf.ProviderCancelled, true,
		},
		{"post-send 400", answer(statusBadRequest), leaf.ProviderErrorReason, false},
		{"post-send 429", answer(statusTooManyRequests), leaf.ProviderErrorReason, false},
		{"post-send unknown", fail(leaf.ProviderOutcomeUnknown, post), leaf.ProviderOutcomeUnknown, false},
		{"post-send invalid", fail(leaf.ProviderResponseInvalid, post), leaf.ProviderResponseInvalid, false},
		{"post-send too large", fail(leaf.ProviderResponseTooLarge, post), leaf.ProviderResponseTooLarge, false},
		// A cancellation after the write leaves the outcome unknown.
		{"cancel after send", fail(leaf.ProviderCancelled, post), leaf.ProviderOutcomeUnknown, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			journal := &providerTestJournal{}
			cfg := admissionProviderConfig(journal, sequenceSender(tc.send), &logBuffer{},
				admissionSettings(t, "max_cost_per_day = 0.08\n"))
			cfg.Config.AIRetry.MaxAttempts = 1
			_, err := admittedProvider(t, cfg).Complete(t.Context(), sampleAdmittedCall())
			assertProviderReason(t, err, tc.want)
			reserved := openRouterReservationNUSD(t, journal)
			want := reserved
			if tc.released {
				want = 0
				settled := journal.ledgerRows(t, daemon.EventProviderCallSettled)
				if len(settled) != 1 || settled[0].Outcome != l0.SettlementReleased ||
					settled[0].CostNUSD == nil || *settled[0].CostNUSD != 0 {
					t.Fatalf("settlement = %+v, want one released row with cost 0", settled)
				}
			} else {
				assertReservedChargedSettlement(t, journal, reserved)
			}
			usage, usageErr := journal.DailyUsage(t.Context(), budgetDay, time.Time{}, time.Time{})
			if usageErr != nil || usage.ChargedNUSD != want || usage.UnknownCalls != 0 || len(usage.Unresolved) != 0 {
				t.Fatalf("usage = %+v (%v), want charged %d", usage, usageErr, want)
			}
		})
	}
}

func TestEstimateOverflowAndNegativeRejected(t *testing.T) {
	t.Parallel()
	priced := func(input, output float64) l0.OpenRouterCapability {
		return l0.OpenRouterCapability{InputPerMtok: &input, OutputPerMtok: &output}
	}
	cases := []struct {
		name              string
		capability        l0.OpenRouterCapability
		tokens, maxOutput int64
	}{
		{"negative input tokens", priced(1, 1), -1, 10},
		{"negative output tokens", priced(1, 1), 10, -1},
		{"overflowing input tokens", priced(1e6, 1), math.MaxInt64, 10},
		{"overflowing output tokens", priced(1, 1e6), 10, math.MaxInt64},
		{"negative price", priced(-1, 1), 10, 10},
		{"NaN price", priced(math.NaN(), 1), 10, 10},
		{"infinite price", priced(1, math.Inf(1)), 10, 10},
		{"missing price", l0.OpenRouterCapability{}, 10, 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			nano, ok := l0.EstimateOpenRouterCostForCapability("openai/x", tc.capability, tc.tokens, tc.maxOutput)
			if ok || nano != 0 {
				t.Fatalf("estimate = (%d, %v), want unpriced", nano, ok)
			}
		})
	}
	t.Run("zero input reserves the output bound", func(t *testing.T) {
		t.Parallel()
		nano, ok := l0.EstimateOpenRouterCostForCapability("openai/x", priced(3, 15), 0, 1000)
		if !ok || nano != 15_000_000 {
			t.Fatalf("estimate = (%d, %v), want 15000000", nano, ok)
		}
	})
	t.Run("nano conversion rejects out of range costs", assertNanoConversionRejects)
	t.Run("overflowing estimate is refused before any permit", assertOverflowRefusedBeforePermit)
}

func assertNanoConversionRejects(t *testing.T) {
	t.Parallel()
	for _, cost := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1), 1e19} {
		if nano, ok := daemon.ToNanoUSD(cost); ok || nano != 0 {
			t.Fatalf("ToNanoUSD(%v) = (%d, %v), want refused", cost, nano, ok)
		}
	}
}

func assertOverflowRefusedBeforePermit(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	sender := &fakeProviderSender{}
	call := sampleAdmittedCall()
	call.MaxTokens = new(int64(9e18))
	_, err := openRouterBudgetBroker(t, openRouterBudgetConfig(t, 10, 100), journal, sender).
		Complete(t.Context(), call)
	assertProviderReason(t, err, priceUnavailable)
	if sender.count() != 0 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 0 {
		t.Fatalf("overflowing estimate reached a permit or the transport: %v", journal.actions())
	}
}
