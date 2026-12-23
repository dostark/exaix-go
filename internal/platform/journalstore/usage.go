package journalstore

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
)

const (
	// The stored text form of an activity timestamp.
	usageTimeLayout = "2006-01-02T15:04:05.000Z"
	// The permit range is wider than the day, so a permit stamped after midnight counts on its reservation day.
	usageStampSlack = 24 * time.Hour
	// The query reads each paid reservation of a budget day and its settlement rows.
	// A reservation is the first paid permit of its call ID, at any global permit ordinal.
	// The timestamp ranges use idx_activity_time.
	dailyUsageQuery = `WITH reserved AS (
	SELECT json_extract(payload, '$.call_id') AS call_id,
		min(json_extract(payload, '$.destination_id')) AS destination_id FROM activity
	WHERE timestamp >= ? AND timestamp < ? AND action_type = ?
		AND json_extract(payload, '$.billing') = ?
		AND json_extract(payload, '$.budget_day') = ? AND json_type(payload, '$.call_id') = 'text'
	GROUP BY call_id
), settled AS (
	SELECT json_extract(payload, '$.call_id') AS call_id, json_extract(payload, '$.outcome') AS outcome,
		json_extract(payload, '$.cost_nusd') AS cost FROM activity
	WHERE timestamp >= ? AND action_type = ?
)
SELECT reserved.call_id, reserved.destination_id, settled.outcome, settled.cost FROM reserved
LEFT JOIN settled ON settled.call_id = reserved.call_id ORDER BY reserved.call_id`
)

// usageSettlement is the settlement state of one reserved paid call.
type usageSettlement struct {
	rows        int
	outcome     sql.NullString
	cost        sql.NullInt64
	destination sql.NullString
}

// DailyUsage reads the paid ledger of one budget day. The from and to instants bound the local day in UTC.
// A reservation is the first paid permit of each call ID at any global permit ordinal.
// A reservation without a settlement is unresolved.
// A charged settlement without a valid cost, a duplicate settlement and an unknown outcome count as unknown calls.
func (s *Store) DailyUsage(ctx context.Context, day string, from, to time.Time) (l0.DailyUsage, error) {
	rows, err := s.db.QueryContext(ctx, dailyUsageQuery,
		from.UTC().Add(-usageStampSlack).Format(usageTimeLayout), to.UTC().Add(usageStampSlack).Format(usageTimeLayout),
		daemon.EventEgressAllowed, l0.PaidBilling, day,
		from.UTC().Format(usageTimeLayout), daemon.EventProviderCallSettled,
	)
	if err != nil {
		return l0.DailyUsage{}, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	calls := map[string]*usageSettlement{}
	for rows.Next() {
		var id string
		var row usageSettlement
		if err = rows.Scan(&id, &row.destination, &row.outcome, &row.cost); err != nil {
			return l0.DailyUsage{}, failure(ctx, err, StoreNotJournal)
		}
		call, seen := calls[id]
		if !seen {
			call = &usageSettlement{}
			calls[id] = call
		}
		if row.destination.Valid && row.destination.String != "" {
			call.destination = row.destination
		}
		if row.outcome.Valid {
			call.rows++
			call.outcome, call.cost = row.outcome, row.cost
		}
	}
	if err = rows.Err(); err != nil {
		return l0.DailyUsage{}, failure(ctx, err, StoreNotJournal)
	}
	return foldDailyUsage(calls), nil
}

func foldDailyUsage(calls map[string]*usageSettlement) l0.DailyUsage {
	var usage l0.DailyUsage
	for id, call := range calls {
		destination := call.destination.String
		dest := l0.DestinationUsage{}
		switch {
		case call.rows == 0:
			usage.Unresolved = append(usage.Unresolved, id)
			dest.Unresolved = append(dest.Unresolved, id)
		case call.rows > 1:
			usage.UnknownCalls++
			dest.UnknownCalls++
		case call.outcome.String == l0.SettlementReleased:
		case call.outcome.String == l0.SettlementCharged && call.cost.Valid && call.cost.Int64 >= 0 &&
			call.cost.Int64 <= math.MaxInt64-usage.ChargedNUSD:
			usage.ChargedNUSD += call.cost.Int64
			dest.ChargedNUSD += call.cost.Int64
		default:
			usage.UnknownCalls++
			dest.UnknownCalls++
		}
		if destination == "" {
			usage.Unattributed.ChargedNUSD += dest.ChargedNUSD
			usage.Unattributed.UnknownCalls += dest.UnknownCalls
			usage.Unattributed.Unresolved = append(usage.Unattributed.Unresolved, dest.Unresolved...)
		} else {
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
	slices.Sort(usage.Unresolved)
	return usage
}
