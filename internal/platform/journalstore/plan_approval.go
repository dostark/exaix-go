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
	rows, err := s.db.QueryContext(ctx, planApprovalByRequestIDQuery, planApprovalAction)
	if err != nil {
		return l1.PlanApprovalState{}, false, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var traceID, raw string
		if err = rows.Scan(&traceID, &raw); err != nil {
			return l1.PlanApprovalState{}, false, failure(ctx, err, StoreNotJournal)
		}
		state, decodeErr := decodePlanApprovalState(ctx, raw)
		if decodeErr != nil {
			return l1.PlanApprovalState{}, false, decodeErr
		}
		if state.ReplayRequestID == requestID {
			return state, true, nil
		}
	}
	if err = rows.Err(); err != nil {
		return l1.PlanApprovalState{}, false, failure(ctx, err, StoreNotJournal)
	}
	return l1.PlanApprovalState{}, false, nil
}

// PlanApprovalByRun returns the latest committed plan approval for one run.
func (s *Store) PlanApprovalByRun(
	ctx context.Context, runID leaf.RunID,
) (l1.PlanApprovalState, bool, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return l1.PlanApprovalState{}, false, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	row := s.db.QueryRowContext(ctx, planApprovalByRunQuery, planApprovalAction, string(runID))
	state, found, err := readPlanApprovalRow(ctx, row, StoreNotJournal)
	if err != nil || !found {
		return state, found, err
	}
	if state.RunID != runID {
		return l1.PlanApprovalState{}, false, storeError(StoreNotJournal)
	}
	return state, true, nil
}

// PortalSubmissionByTrace returns the latest committed portal submission for one trace.
func (s *Store) PortalSubmissionByTrace(
	ctx context.Context, trace string,
) (l1.PortalSubmissionState, bool, error) {
	row := s.db.QueryRowContext(ctx, portalSubmissionQuery, trace, daemon.EventRequestPortalBound)
	return readPortalSubmissionStateRow(ctx, row, StoreNotJournal)
}

// RunEvents returns the committed Factory transition events of one run in rowid order.
func (s *Store) RunEvents(ctx context.Context, runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return nil, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	query, args := runEventsQuery(runID)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	events := make([]schemas.FactoryEvent, 0)
	for rows.Next() {
		var action, payload string
		if err = rows.Scan(&action, &payload); err != nil {
			return nil, failure(ctx, err, StoreNotJournal)
		}
		event, decodeErr := schemas.DecodeFactoryEvent([]byte(payload), schemas.DefaultLimits())
		if decodeErr != nil {
			return nil, failure(ctx, decodeErr, StoreNotJournal)
		}
		if string(event.Type) != action {
			return nil, l1.ErrJournalRowMismatch
		}
		events = append(events, event)
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	return events, nil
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

// PlanApprovalByRequestID returns the latest committed plan approval for one replay request ID.
func (v *writeTx) PlanApprovalByRequestID(
	requestID string,
) (l1.PlanApprovalState, bool, error) {
	state, found, err := v.planApprovalByRequestID(requestID)
	return state, found, v.keep(err)
}

func (v *writeTx) planApprovalByRequestID(requestID string) (l1.PlanApprovalState, bool, error) {
	rows, err := v.tx.QueryContext(v.ctx, planApprovalByRequestIDQuery, planApprovalAction)
	if err != nil {
		return l1.PlanApprovalState{}, false, failure(v.ctx, err, StoreWriteFailed)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var traceID, raw string
		if err = rows.Scan(&traceID, &raw); err != nil {
			return l1.PlanApprovalState{}, false, failure(v.ctx, err, StoreWriteFailed)
		}
		state, decodeErr := decodePlanApprovalState(v.ctx, raw)
		if decodeErr != nil {
			v.records.refused(causeRowMismatch, traceID)
			return l1.PlanApprovalState{}, false, decodeErr
		}
		if state.ReplayRequestID == requestID {
			return state, true, nil
		}
	}
	if err = rows.Err(); err != nil {
		return l1.PlanApprovalState{}, false, failure(v.ctx, err, StoreWriteFailed)
	}
	return l1.PlanApprovalState{}, false, nil
}

// PlanApprovalByRun returns the latest committed plan approval for one run.
func (v *writeTx) PlanApprovalByRun(runID leaf.RunID) (l1.PlanApprovalState, bool, error) {
	state, found, err := v.planApprovalByRun(runID)
	return state, found, v.keep(err)
}

func (v *writeTx) planApprovalByRun(runID leaf.RunID) (l1.PlanApprovalState, bool, error) {
	if err := v.bindRun(runID); err != nil {
		return l1.PlanApprovalState{}, false, err
	}
	row := v.tx.QueryRowContext(v.ctx, planApprovalByRunQuery, planApprovalAction, string(runID))
	state, found, err := readPlanApprovalRow(v.ctx, row, StoreWriteFailed)
	if err != nil {
		if KindOf(err) == StoreNotJournal {
			v.records.refused(causeRowMismatch, string(runID))
		}
		return l1.PlanApprovalState{}, false, err
	}
	if !found {
		return l1.PlanApprovalState{}, false, nil
	}
	if state.RunID != runID {
		v.records.refused(causeRowMismatch, string(runID))
		return l1.PlanApprovalState{}, false, storeError(StoreNotJournal)
	}
	return state, true, nil
}

// PortalSubmissionByTrace returns the latest committed portal submission for one trace.
func (v *writeTx) PortalSubmissionByTrace(trace string) (l1.PortalSubmissionState, bool, error) {
	state, found, err := v.portalSubmissionByTrace(trace)
	return state, found, v.keep(err)
}

func (v *writeTx) portalSubmissionByTrace(trace string) (l1.PortalSubmissionState, bool, error) {
	row := v.tx.QueryRowContext(v.ctx, portalSubmissionQuery, trace, daemon.EventRequestPortalBound)
	state, found, err := readPortalSubmissionStateRow(v.ctx, row, StoreWriteFailed)
	if err != nil && KindOf(err) == StoreNotJournal {
		v.records.refused(causeRowMismatch, trace)
	}
	return state, found, err
}
