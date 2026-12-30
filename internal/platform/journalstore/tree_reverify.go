package journalstore

import (
	"context"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const runTreeReverifiedAction = "run.tree_reverified"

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

func (s *Store) latestRunTreeReverified(
	ctx context.Context, match func(l1.RunTreeReverifiedState) bool,
) (l1.RunTreeReverifiedState, bool, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT payload FROM activity WHERE action_type = ? ORDER BY rowid DESC", runTreeReverifiedAction)
	if err != nil {
		return l1.RunTreeReverifiedState{}, false, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return l1.RunTreeReverifiedState{}, false, failure(ctx, err, StoreNotJournal)
		}
		state, decodeErr := l1.DecodeRunTreeReverifiedState([]byte(raw), schemas.DefaultLimits())
		if decodeErr != nil {
			return l1.RunTreeReverifiedState{}, false, failure(ctx, decodeErr, StoreNotJournal)
		}
		if match(state) {
			return state, true, nil
		}
	}
	if err = rows.Err(); err != nil {
		return l1.RunTreeReverifiedState{}, false, failure(ctx, err, StoreNotJournal)
	}
	return l1.RunTreeReverifiedState{}, false, nil
}
