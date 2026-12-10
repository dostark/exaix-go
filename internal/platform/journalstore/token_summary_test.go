package journalstore

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

func usageRow(t *testing.T, id, trace string, cost any) l1.JournalInput {
	t.Helper()
	payload := map[string]any{
		"provider": "mock", "model": "mock-model",
		"input_tokens": 3, "output_tokens": 2, "total_tokens": 5,
	}
	if cost != nil {
		payload["cost_usd"] = cost
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return l1.JournalInput{
		ID: id, TraceID: trace, Actor: "system", ActionType: l0.CompatibleUsageRecorded,
		Payload: encoded, Timestamp: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
	}
}

func appendUsageRows(t *testing.T, inputs []l1.JournalInput) *Store {
	t.Helper()
	store := createdJournal(t)
	if _, err := store.AppendInputs(t.Context(), inputs); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestRunTokenSummaryAggregatesOneTrace(t *testing.T) {
	store := appendUsageRows(t, []l1.JournalInput{
		usageRow(t, "usage-1", "run-trace", 0.5),
		usageRow(t, "usage-2", "run-trace", nil),
		usageRow(t, "usage-3", "other-trace", 99.0),
	})
	summary, err := store.RunTokenSummary(context.Background(), "run-trace")
	if err != nil {
		t.Fatal(err)
	}
	assertSummary(t, summary, 6, 4, 10, 0.5)
	other, err := store.RunTokenSummary(context.Background(), "other-trace")
	if err != nil {
		t.Fatal(err)
	}
	assertSummary(t, other, 3, 2, 5, 99)
}

func TestRunTokenSummaryReportsAbsentCostAndMissingTrace(t *testing.T) {
	store := appendUsageRows(t, []l1.JournalInput{usageRow(t, "usage-1", "unpriced", nil)})
	summary, err := store.RunTokenSummary(context.Background(), "unpriced")
	if err != nil {
		t.Fatal(err)
	}
	if summary == nil || summary.CostUSD.IsSet() {
		t.Fatalf("unpriced summary = %+v, want absent cost", summary)
	}
	none, err := store.RunTokenSummary(context.Background(), "missing-trace")
	if err != nil || none != nil {
		t.Fatalf("missing trace = %+v, %v", none, err)
	}
}

func assertSummary(
	t *testing.T, summary *l0.PlanTokenSummary, input, output, total int64, cost float64,
) {
	t.Helper()
	if summary == nil || summary.InputTokens != input || summary.OutputTokens != output ||
		summary.TotalTokens != total {
		t.Fatalf("summary = %+v", summary)
	}
	if !summary.CostUSD.IsSet() || summary.CostUSD.Value != cost {
		t.Fatalf("cost = %+v, want %v", summary.CostUSD, cost)
	}
	if summary.Provider != "mock" || summary.Model != "mock-model" {
		t.Fatalf("route = %q/%q", summary.Provider, summary.Model)
	}
}
