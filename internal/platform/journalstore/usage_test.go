package journalstore

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
	_ "time/tzdata" // The local-day cases need a zone with a daylight saving change on every host.

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
)

// usageDay is 2026-03-29 in Europe/Berlin, a 23-hour day. Clocks move from 02:00 to 03:00.
const usageDay = "2026-03-29"

type usageRows struct {
	t      *testing.T
	inputs []l1.JournalInput
}

func localDayBounds(t *testing.T, day string) (from, to time.Time) {
	t.Helper()
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	start, err := time.ParseInLocation(time.DateOnly, day, zone)
	if err != nil {
		t.Fatal(err)
	}
	end := time.Date(start.Year(), start.Month(), start.Day()+1, 0, 0, 0, 0, zone)
	if hours := end.Sub(start).Hours(); hours != 23 {
		t.Fatalf("%s lasts %v hours, want the 23-hour change day", day, hours)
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
	r.add(daemon.EventEgressAllowed, at, map[string]any{
		"ordinal": 1, "call_id": id, "billing": l0.PaidBilling, "profile": profile,
		"estimate_nusd": 1000, "budget_day": day, "outcome": "allowed",
	})
}

func (r *usageRows) settle(id, day, outcome string, cost any, at time.Time) {
	r.t.Helper()
	payload := map[string]any{"call_id": id, "budget_day": day, "outcome": outcome}
	if cost != nil {
		payload["cost_nusd"] = cost
	}
	r.add(daemon.EventProviderCallSettled, at, payload)
}

func (r *usageRows) usage(day string, from, to time.Time) l0.DailyUsage {
	r.t.Helper()
	store := createdJournal(r.t)
	if _, err := store.AppendInputs(r.t.Context(), r.inputs); err != nil {
		r.t.Fatal(err)
	}
	got, err := store.DailyUsage(r.t.Context(), day, from, to)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

// TestDailyUsageSumsLocalDay checks the day attribution of paid reservations and their charged settlements.
func TestDailyUsageSumsLocalDay(t *testing.T) {
	from, to := localDayBounds(t, usageDay)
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
	if got := rows.usage(usageDay, from, to); got.ChargedNUSD != want.ChargedNUSD || got.UnknownCalls != 0 ||
		len(got.Unresolved) != 0 {
		t.Fatalf("DailyUsage = %+v, want %+v", got, want)
	}
}

// TestDailyUsageCountsUnknownAndUnresolved checks unknown settlements, unsettled reservations
// and permits without billing.
func TestDailyUsageCountsUnknownAndUnresolved(t *testing.T) {
	from, to := localDayBounds(t, usageDay)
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

	got := rows.usage(usageDay, from, to)
	wantUnresolved := []string{"unsettled-a", "unsettled-b"}
	if got.ChargedNUSD != 42 || got.UnknownCalls != 2 || !slices.Equal(got.Unresolved, wantUnresolved) {
		t.Fatalf("DailyUsage = %+v, want 42 nUSD charged, 2 unknown and unsettled-a, unsettled-b unresolved", got)
	}
}
