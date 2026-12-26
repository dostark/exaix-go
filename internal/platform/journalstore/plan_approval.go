package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planApprovalAction = daemon.EventPlanApproved

	planApprovalByRunQuery = "SELECT payload FROM activity WHERE action_type = ? AND trace_id = ? " +
		"ORDER BY rowid DESC LIMIT 1"
	planApprovalByRequestIDQuery = "SELECT trace_id, payload FROM activity WHERE action_type = ? " +
		"ORDER BY rowid DESC"
)

// PlanApprovalByRequestID returns the latest committed plan approval for one replay request ID.
func (s *Store) PlanApprovalByRequestID(
	ctx context.Context, requestID string,
) (l1.PlanApprovalState, bool, error) {
	return queryPlanApprovalByRequestID(ctx, s.db, requestID, StoreNotJournal, nil)
}

// PlanApprovalByRun returns the latest committed plan approval for one run.
func (s *Store) PlanApprovalByRun(
	ctx context.Context, runID leaf.RunID,
) (l1.PlanApprovalState, bool, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return l1.PlanApprovalState{}, false, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	return queryPlanApprovalByRun(ctx, s.db, runID, StoreNotJournal, nil)
}

// PortalSubmissionByTrace returns the latest committed portal submission for one trace.
func (s *Store) PortalSubmissionByTrace(
	ctx context.Context, trace string,
) (l1.PortalSubmissionState, bool, error) {
	return queryPortalSubmissionByTrace(ctx, s.db, trace, StoreNotJournal, nil)
}

// RunEvents returns the committed Factory transition events of one run in rowid order.
func (s *Store) RunEvents(ctx context.Context, runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return nil, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	return queryRunEvents(ctx, s.db, runID, StoreNotJournal, true, nil)
}

// PlanApprovalByRequestID returns the latest committed plan approval for one replay request ID.
func (v *writeTx) PlanApprovalByRequestID(requestID string) (l1.PlanApprovalState, bool, error) {
	state, found, err := queryPlanApprovalByRequestID(v.ctx, v.tx, requestID, StoreWriteFailed, &v.records)
	return state, found, v.keep(err)
}

// PlanApprovalByRun returns the latest committed plan approval for one run.
func (v *writeTx) PlanApprovalByRun(runID leaf.RunID) (l1.PlanApprovalState, bool, error) {
	if err := v.bindRun(runID); err != nil {
		return l1.PlanApprovalState{}, false, v.keep(err)
	}
	state, found, err := queryPlanApprovalByRun(v.ctx, v.tx, runID, StoreWriteFailed, &v.records)
	return state, found, v.keep(err)
}

// PortalSubmissionByTrace returns the latest committed portal submission for one trace.
func (v *writeTx) PortalSubmissionByTrace(trace string) (l1.PortalSubmissionState, bool, error) {
	state, found, err := queryPortalSubmissionByTrace(v.ctx, v.tx, trace, StoreWriteFailed, &v.records)
	return state, found, v.keep(err)
}

func queryPlanApprovalByRequestID(
	ctx context.Context, q schemaQueryer, requestID string, sqlFallback StoreErrorKind, rec *recorder,
) (l1.PlanApprovalState, bool, error) {
	rows, err := q.QueryContext(ctx, planApprovalByRequestIDQuery, planApprovalAction)
	if err != nil {
		return l1.PlanApprovalState{}, false, failure(ctx, err, sqlFallback)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var traceID, raw string
		if err = rows.Scan(&traceID, &raw); err != nil {
			return l1.PlanApprovalState{}, false, failure(ctx, err, sqlFallback)
		}
		state, decodeErr := decodePlanApprovalState(ctx, raw)
		if decodeErr != nil {
			if rec != nil {
				rec.refused(causeRowMismatch, traceID)
			}
			return l1.PlanApprovalState{}, false, decodeErr
		}
		if state.ReplayRequestID == requestID {
			return state, true, nil
		}
	}
	if err = rows.Err(); err != nil {
		return l1.PlanApprovalState{}, false, failure(ctx, err, sqlFallback)
	}
	return l1.PlanApprovalState{}, false, nil
}

func queryPlanApprovalByRun(
	ctx context.Context, q schemaQueryer, runID leaf.RunID, sqlFallback StoreErrorKind, rec *recorder,
) (l1.PlanApprovalState, bool, error) {
	row := q.QueryRowContext(ctx, planApprovalByRunQuery, planApprovalAction, string(runID))
	state, found, err := readPlanApprovalRow(ctx, row, sqlFallback)
	if err != nil {
		if rec != nil && KindOf(err) == StoreNotJournal {
			rec.refused(causeRowMismatch, string(runID))
		}
		return l1.PlanApprovalState{}, false, err
	}
	if !found {
		return l1.PlanApprovalState{}, false, nil
	}
	if state.RunID != runID {
		if rec != nil {
			rec.refused(causeRowMismatch, string(runID))
		}
		return l1.PlanApprovalState{}, false, storeError(StoreNotJournal)
	}
	return state, true, nil
}

func queryPortalSubmissionByTrace(
	ctx context.Context, q schemaQueryer, trace string, sqlFallback StoreErrorKind, rec *recorder,
) (l1.PortalSubmissionState, bool, error) {
	row := q.QueryRowContext(ctx, portalSubmissionQuery, trace, daemon.EventRequestPortalBound)
	state, found, err := readPortalSubmissionStateRow(ctx, row, sqlFallback)
	if err != nil && rec != nil && KindOf(err) == StoreNotJournal {
		rec.refused(causeRowMismatch, trace)
	}
	return state, found, err
}

func queryRunEvents(
	ctx context.Context, q schemaQueryer, runID leaf.RunID,
	sqlFallback StoreErrorKind, wrapDecode bool, rec *recorder,
) ([]schemas.FactoryEvent, error) {
	query, args := runEventsQuery(runID)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, failure(ctx, err, sqlFallback)
	}
	defer func() { _ = rows.Close() }()
	events := make([]schemas.FactoryEvent, 0)
	for rows.Next() {
		event, rowErr := decodeRunEventRow(ctx, rows, runID, sqlFallback, wrapDecode, rec)
		if rowErr != nil {
			return nil, rowErr
		}
		events = append(events, event)
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, sqlFallback)
	}
	return events, nil
}

func decodeRunEventRow(
	ctx context.Context, rows *sql.Rows, runID leaf.RunID,
	sqlFallback StoreErrorKind, wrapDecode bool, rec *recorder,
) (schemas.FactoryEvent, error) {
	var action, payload string
	if err := rows.Scan(&action, &payload); err != nil {
		return schemas.FactoryEvent{}, failure(ctx, err, sqlFallback)
	}
	event, err := schemas.DecodeFactoryEvent([]byte(payload), schemas.DefaultLimits())
	if err != nil {
		if rec != nil {
			rec.refused(causeRowMismatch, string(runID))
		}
		if wrapDecode {
			return schemas.FactoryEvent{}, failure(ctx, err, sqlFallback)
		}
		return schemas.FactoryEvent{}, err
	}
	if string(event.Type) != action {
		if rec != nil {
			rec.refused(causeRowMismatch, string(runID))
		}
		return schemas.FactoryEvent{}, l1.ErrJournalRowMismatch
	}
	return event, nil
}

func decodePlanApprovalState(ctx context.Context, raw string) (l1.PlanApprovalState, error) {
	state, err := l1.DecodePlanApprovalState([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		return l1.PlanApprovalState{}, failure(ctx, err, StoreNotJournal)
	}
	return state, nil
}

func readPlanApprovalRow(
	ctx context.Context, row *sql.Row, sqlFallback StoreErrorKind,
) (l1.PlanApprovalState, bool, error) {
	var raw string
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return l1.PlanApprovalState{}, false, nil
		}
		return l1.PlanApprovalState{}, false, failure(ctx, err, sqlFallback)
	}
	state, err := decodePlanApprovalState(ctx, raw)
	if err != nil {
		return l1.PlanApprovalState{}, false, err
	}
	return state, true, nil
}

func readPortalSubmissionStateRow(
	ctx context.Context, row *sql.Row, sqlFallback StoreErrorKind,
) (l1.PortalSubmissionState, bool, error) {
	var raw string
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return l1.PortalSubmissionState{}, false, nil
		}
		return l1.PortalSubmissionState{}, false, failure(ctx, err, sqlFallback)
	}
	state, err := l1.DecodePortalSubmissionState([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		return l1.PortalSubmissionState{}, false, failure(ctx, err, StoreNotJournal)
	}
	return state, true, nil
}
