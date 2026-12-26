package journalstore

import (
	"context"
	"database/sql"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
)

const costRowsQuery = `SELECT trace_id, actor, target, action_type, payload,
	prompt_tokens, completion_tokens, cost_usd, cache_read_tokens, cache_creation_tokens, CAST(timestamp AS TEXT)
	FROM activity WHERE action_type IN (?, ?, ?) ORDER BY rowid ASC`

// CostRow is one journal row that the cost report reads.
type CostRow struct {
	TraceID             string   `json:"trace_id"`
	Actor               *string  `json:"actor"`
	Target              *string  `json:"target"`
	ActionType          string   `json:"action_type"`
	Payload             string   `json:"payload"`
	PromptTokens        int64    `json:"prompt_tokens"`
	CompletionTokens    int64    `json:"completion_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
	CacheReadTokens     *int64   `json:"cache_read_tokens"`
	CacheCreationTokens *int64   `json:"cache_creation_tokens"`
	Timestamp           string   `json:"timestamp"`
}

// CostRows returns the usage, settlement and portal binding rows of the journal in rowid order.
func (s *QueryStore) CostRows(ctx context.Context) ([]CostRow, error) {
	actions := []any{l0.CompatibleUsageRecorded, daemon.EventProviderCallSettled, daemon.EventRequestPortalBound}
	rows, err := s.handle.Conn().QueryContext(ctx, costRowsQuery, actions...)
	if err != nil {
		return nil, s.readFailure(ctx, err)
	}
	defer func() { _ = rows.Close() }()
	result := make([]CostRow, 0)
	var totalBytes int64
	for rows.Next() {
		row, scanErr := scanCostRow(rows)
		if scanErr != nil {
			return nil, s.readFailure(ctx, scanErr)
		}
		totalBytes += int64(len(row.TraceID)+len(row.ActionType)+len(row.Payload)+len(row.Timestamp)) +
			ptrStringLen(row.Actor) + ptrStringLen(row.Target)
		if totalBytes > MaxListBytes {
			return nil, storeError(StoreResultTooLarge)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, s.readFailure(ctx, err)
	}
	return result, nil
}

func scanCostRow(rows *sql.Rows) (CostRow, error) {
	var row CostRow
	if err := rows.Scan(
		activityText(&row.TraceID), nullableActivityText(&row.Actor), nullableActivityText(&row.Target),
		activityText(&row.ActionType), activityText(&row.Payload),
		activityTokens(&row.PromptTokens), activityTokens(&row.CompletionTokens), activityCost(&row.CostUSD),
		nullableCostInt(&row.CacheReadTokens), nullableCostInt(&row.CacheCreationTokens),
		activityText(&row.Timestamp),
	); err != nil {
		return CostRow{}, err
	}
	return row, nil
}

func nullableCostInt(dest **int64) activityColumn {
	return func(src any) error {
		if src == nil {
			*dest = nil
			return nil
		}
		var value int64
		if err := activityTokens(&value).Scan(src); err != nil {
			return err
		}
		*dest = new(value)
		return nil
	}
}
