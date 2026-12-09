package journalstore

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// The token summary query reads the usage rows of one run trace.
	tokenSummaryQuery = "SELECT payload FROM activity WHERE trace_id = ? AND action_type = ? ORDER BY rowid"
)

// tokenUsageRow is the stored shape of one llm.usage payload.
type tokenUsageRow struct {
	Provider     string   `json:"provider"`
	Model        string   `json:"model"`
	InputTokens  int64    `json:"input_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	TotalTokens  int64    `json:"total_tokens"`
	CostUSD      *float64 `json:"cost_usd"`
}

// RunTokenSummary sums the usage rows of one run trace.
// It reports absent cost when no row priced the call, and no summary for a trace without usage.
func (s *Store) RunTokenSummary(ctx context.Context, traceID string) (*l0.PlanTokenSummary, error) {
	rows, err := s.db.QueryContext(ctx, tokenSummaryQuery, traceID, l0.CompatibleUsageRecorded)
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	summary, found, err := scanTokenUsage(rows)
	if err != nil {
		return nil, err
	}
	if !found {
		//nolint:nilnil // a trace without usage rows has no summary.
		return nil, nil
	}
	return &summary, nil
}

func scanTokenUsage(rows *sql.Rows) (l0.PlanTokenSummary, bool, error) {
	var summary l0.PlanTokenSummary
	found := false
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return l0.PlanTokenSummary{}, false, err
		}
		var row tokenUsageRow
		if err := json.Unmarshal([]byte(raw), &row); err != nil {
			return l0.PlanTokenSummary{}, false, err
		}
		found = true
		foldTokenUsage(&summary, row)
	}
	if err := rows.Err(); err != nil {
		return l0.PlanTokenSummary{}, false, err
	}
	return summary, found, nil
}

func foldTokenUsage(summary *l0.PlanTokenSummary, row tokenUsageRow) {
	summary.InputTokens += row.InputTokens
	summary.OutputTokens += row.OutputTokens
	summary.TotalTokens += row.TotalTokens
	if row.Provider != "" && summary.Provider == "" {
		summary.Provider = row.Provider
	}
	if row.Model != "" && summary.Model == "" {
		summary.Model = row.Model
	}
	if row.CostUSD == nil {
		return
	}
	if summary.CostUSD.IsSet() {
		summary.CostUSD = schemas.Set(summary.CostUSD.Value + *row.CostUSD)
		return
	}
	summary.CostUSD = schemas.Set(*row.CostUSD)
}
