package journalstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"strconv"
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
	// Settlement rows without valid JSON or a text call_id stay visible as unattributed invalid rows.
	// The timestamp ranges use idx_activity_time.
	dailyUsageQuery = `WITH reserved AS (
	SELECT json_extract(payload, '$.call_id') AS call_id,
		min(json_extract(payload, '$.destination_id')) AS destination_id FROM activity
	WHERE timestamp >= ? AND timestamp < ? AND action_type = ?
		AND json_valid(payload)
		AND json_extract(payload, '$.billing') = ?
		AND json_extract(payload, '$.budget_day') = ? AND json_type(payload, '$.call_id') = 'text'
	GROUP BY call_id
), settled AS (
	SELECT
		CASE WHEN json_valid(payload) AND json_type(payload, '$.call_id') = 'text'
			THEN json_extract(payload, '$.call_id')
		END AS call_id,
		payload
	FROM activity
	WHERE timestamp >= ? AND action_type = ?
)
SELECT reserved.call_id, reserved.destination_id, settled.payload FROM reserved
LEFT JOIN settled ON settled.call_id = reserved.call_id
UNION ALL
SELECT '', '', payload FROM settled WHERE call_id IS NULL
ORDER BY 1`
)

// usageSettlement is the settlement state of one reserved paid call.
type usageSettlement struct {
	rows        int
	outcome     string
	cost        int64
	valid       bool
	destination sql.NullString
}

type rawSettlementPayload struct {
	Outcome      json.RawMessage `json:"outcome"`
	CostNUSD     json.RawMessage `json:"cost_nusd"`
	ReservedNUSD json.RawMessage `json:"reserved_nusd"`
}

func parseStrictJSONInt64(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	if trimmed[0] == '"' || bytes.ContainsAny(trimmed, ".eE") {
		return 0, false
	}
	value, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func parseStrictJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func validOptionalJSONInt64(raw json.RawMessage, minValue int64) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	value, ok := parseStrictJSONInt64(trimmed)
	return ok && value >= minValue && value < math.MaxInt64
}

func parseSettlementPayload(raw string) (outcome string, cost int64, valid bool) {
	var parsed rawSettlementPayload
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return "", 0, false
	}
	outcome, ok := parseStrictJSONString(parsed.Outcome)
	if !ok {
		return "", 0, false
	}
	value, hasCost := parseStrictJSONInt64(parsed.CostNUSD)
	switch outcome {
	case l0.SettlementReleased:
		if !hasCost || value != 0 || !validOptionalJSONInt64(parsed.ReservedNUSD, 0) {
			return "", 0, false
		}
		return outcome, 0, true
	case l0.SettlementCharged:
		if !hasCost || value < 0 || value == math.MaxInt64 || !validOptionalJSONInt64(parsed.ReservedNUSD, 1) {
			return "", 0, false
		}
		return outcome, value, true
	default:
		return "", 0, false
	}
}

// DailyUsage reads the paid ledger of one budget day. The from and to instants bound the local day in UTC.
// A reservation is the first paid permit of each call ID at any global permit ordinal.
// A reservation without a settlement is unresolved.
// A malformed, negative, overflowing or duplicate settlement row counts as an unknown call.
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
	var invalidUnattributed int64
	for rows.Next() {
		var id string
		var destination, payload sql.NullString
		if err = rows.Scan(&id, &destination, &payload); err != nil {
			return l0.DailyUsage{}, failure(ctx, err, StoreNotJournal)
		}
		if id == "" {
			invalidUnattributed++
			continue
		}
		call, seen := calls[id]
		if !seen {
			call = &usageSettlement{}
			calls[id] = call
		}
		if destination.Valid && destination.String != "" {
			call.destination = destination
		}
		if payload.Valid {
			call.rows++
			call.outcome, call.cost, call.valid = parseSettlementPayload(payload.String)
		}
	}
	if err = rows.Err(); err != nil {
		return l0.DailyUsage{}, failure(ctx, err, StoreNotJournal)
	}
	return foldDailyUsage(calls, invalidUnattributed), nil
}

func foldDailyUsage(calls map[string]*usageSettlement, invalidUnattributed int64) l0.DailyUsage {
	usage := l0.DailyUsage{
		UnknownCalls: invalidUnattributed,
		Unattributed: l0.DestinationUsage{UnknownCalls: invalidUnattributed},
	}
	for id, call := range calls {
		destination := call.destination.String
		dest := l0.DestinationUsage{}
		switch {
		case call.rows == 0:
			usage.Unresolved = append(usage.Unresolved, id)
			dest.Unresolved = append(dest.Unresolved, id)
		case call.rows > 1 || !call.valid:
			usage.UnknownCalls++
			dest.UnknownCalls++
		case call.outcome == l0.SettlementReleased:
		case call.outcome == l0.SettlementCharged && call.cost <= math.MaxInt64-usage.ChargedNUSD:
			usage.ChargedNUSD += call.cost
			dest.ChargedNUSD += call.cost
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
	slices.Sort(usage.Unattributed.Unresolved)
	for name, current := range usage.ByDestination {
		slices.Sort(current.Unresolved)
		usage.ByDestination[name] = current
	}
	return usage
}
