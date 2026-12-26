package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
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
	CostUSD       float64 `json:"cost_usd"`
}

// DailyUsage folds the recorded paid permits and settlements of day, as the journal store does.
func (j *providerTestJournal) DailyUsage(_ context.Context, day string, _, _ time.Time) (l0.DailyUsage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var reserved []string
	destinations := map[string]string{}
	settled := map[string]ledgerRow{}
	for _, rec := range j.records {
		var row ledgerRow
		if json.Unmarshal([]byte(rec.Payload), &row) != nil {
			continue
		}
		switch rec.ActionType {
		case daemon.EventEgressAllowed:
			if _, seen := destinations[row.CallID]; !seen && row.Ordinal == 1 &&
				row.Billing == l0.PaidBilling && row.BudgetDay == day && row.CallID != "" {
				reserved = append(reserved, row.CallID)
				destinations[row.CallID] = row.DestinationID
			}
		case daemon.EventProviderCallSettled:
			settled[row.CallID] = row
		}
	}
	var usage l0.DailyUsage
	foldProviderDayUsage(&usage, reserved, destinations, settled)
	slices.Sort(usage.Unresolved)
	return usage, nil
}

func foldProviderDayUsage(
	usage *l0.DailyUsage, reserved []string, destinations map[string]string, settled map[string]ledgerRow,
) {
	for _, id := range reserved {
		row, ok := settled[id]
		destination := destinations[id]
		dest := l0.DestinationUsage{}
		switch {
		case !ok:
			usage.Unresolved = append(usage.Unresolved, id)
			dest.Unresolved = append(dest.Unresolved, id)
		case row.Outcome == l0.SettlementCharged && row.CostNUSD != nil && *row.CostNUSD >= 0:
			usage.ChargedNUSD += *row.CostNUSD
			dest.ChargedNUSD += *row.CostNUSD
		case row.Outcome == l0.SettlementReleased:
		default:
			usage.UnknownCalls++
			dest.UnknownCalls++
		}
		if destination == "" {
			usage.Unattributed.ChargedNUSD += dest.ChargedNUSD
			usage.Unattributed.UnknownCalls += dest.UnknownCalls
			usage.Unattributed.Unresolved = append(usage.Unattributed.Unresolved, dest.Unresolved...)
			continue
		}
		if usage.ByDestination == nil {
			usage.ByDestination = map[string]l0.DestinationUsage{}
		}
		current := usage.ByDestination[destination]
		current.ChargedNUSD += dest.ChargedNUSD
		current.UnknownCalls += dest.UnknownCalls
		current.Unresolved = append(current.Unresolved, dest.Unresolved...)
		usage.ByDestination[destination] = current
	}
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
	name    string
	sender  *fakeProviderSender
	reason  leaf.ProviderReason
	outcome string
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
			reason: leaf.ProviderErrorReason, outcome: l0.SettlementReleased,
		},
		{
			name: "outcome unknown", sender: sequenceSender(status(statusUnavailable)),
			reason: leaf.ProviderOutcomeUnknown, outcome: l0.SettlementUnknown,
		},
		{
			name: "response invalid", sender: sequenceSender(invalid),
			reason: leaf.ProviderResponseInvalid, outcome: l0.SettlementUnknown,
		},
		{
			name: "unpriced success", sender: sequenceSender(reply("deepseek-flash-2026-12")),
			reason: leaf.ProviderPricingUnavailable, outcome: l0.SettlementUnknown,
		},
	} {
		t.Run(tc.name, func(t *testing.T) { assertSettlement(t, tc) })
	}
	t.Run("refused terminal append", testRefusedTerminalAppend)
}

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
