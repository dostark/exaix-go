package journalstore

import (
	"context"
	"database/sql"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const runTreeReverifiedAction = "run.tree_reverified"

type runTreeReverifiedQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryRunTreeReverified(
	ctx context.Context, queryer runTreeReverifiedQueryer, match func(l1.RunTreeReverifiedState) bool,
) ([]l1.RunTreeReverifiedState, error) {
	rows, err := queryer.QueryContext(ctx,
		"SELECT payload FROM activity WHERE action_type = ? ORDER BY rowid ASC", runTreeReverifiedAction)
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	matched := make([]l1.RunTreeReverifiedState, 0)
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, failure(ctx, err, StoreNotJournal)
		}
		state, decodeErr := l1.DecodeRunTreeReverifiedState([]byte(raw), schemas.DefaultLimits())
		if decodeErr != nil {
			return nil, failure(ctx, decodeErr, StoreNotJournal)
		}
		if match(state) {
			matched = append(matched, state)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	return matched, nil
}

// RunTreeReverifiedByRequestID reads the committed run.tree_reverified row of one replay request ID.
func (s *Store) RunTreeReverifiedByRequestID(
	ctx context.Context, requestID string,
) (l1.RunTreeReverifiedState, bool, error) {
	return s.latestRunTreeReverified(ctx, func(state l1.RunTreeReverifiedState) bool {
		return state.RequestID == requestID
	})
}

// RunTreeReverifiedByRun reads the newest committed run.tree_reverified row of one run.
func (s *Store) RunTreeReverifiedByRun(
	ctx context.Context, runID leaf.RunID,
) (l1.RunTreeReverifiedState, bool, error) {
	return s.latestRunTreeReverified(ctx, func(state l1.RunTreeReverifiedState) bool {
		return state.RunID == runID
	})
}

// RunTreeReverifiedHistoryByRun returns the committed run.tree_reverified rows of one run in commit order.
func (s *Store) RunTreeReverifiedHistoryByRun(
	ctx context.Context, runID leaf.RunID,
) ([]l1.RunTreeReverifiedState, error) {
	return queryRunTreeReverified(ctx, s.db, func(state l1.RunTreeReverifiedState) bool {
		return state.RunID == runID
	})
}

func (s *Store) latestRunTreeReverified(
	ctx context.Context, match func(l1.RunTreeReverifiedState) bool,
) (l1.RunTreeReverifiedState, bool, error) {
	history, err := queryRunTreeReverified(ctx, s.db, match)
	if err != nil || len(history) == 0 {
		return l1.RunTreeReverifiedState{}, false, err
	}
	return history[len(history)-1], true, nil
}
