package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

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
	planDecisionQuery = "SELECT trace_id, action_type, payload FROM activity " +
		"WHERE action_type IN (?, ?, ?) ORDER BY rowid DESC"
	planRevisionQuery = "SELECT payload FROM activity WHERE trace_id = ? AND action_type IN (?, ?) " +
		"ORDER BY rowid"
	planRevisedByRunQuery = "SELECT payload FROM activity WHERE action_type = ? AND trace_id = ? " +
		"ORDER BY rowid DESC LIMIT 1"
	planRevisionTimeQuery = "SELECT CAST(timestamp AS TEXT), payload FROM activity " +
		"WHERE trace_id = ? AND action_type IN (?, ?) ORDER BY rowid DESC LIMIT 1"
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

// PlanDecisionByRequestID returns the latest committed plan decision for one replay request ID.
func (s *Store) PlanDecisionByRequestID(
	ctx context.Context, requestID string,
) (l1.PlanDecision, bool, error) {
	return queryPlanDecisionByRequestID(ctx, s.db, requestID, StoreNotJournal, nil)
}

// PlanRevisions returns the committed plan revision rows of one run in rowid order.
func (s *Store) PlanRevisions(
	ctx context.Context, runID leaf.RunID,
) ([]l1.PlanRevisionState, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return nil, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	return queryPlanRevisions(ctx, s.db, runID, StoreNotJournal, nil)
}

// PlanRevisedByRun returns the latest committed plan.revised row of one run.
func (s *Store) PlanRevisedByRun(
	ctx context.Context, runID leaf.RunID,
) (l1.PlanRevisedState, bool, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return l1.PlanRevisedState{}, false, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	var raw string
	err := s.db.QueryRowContext(ctx, planRevisedByRunQuery, daemon.EventPlanRevised, string(runID)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return l1.PlanRevisedState{}, false, nil
	}
	if err != nil {
		return l1.PlanRevisedState{}, false, failure(ctx, err, StoreNotJournal)
	}
	state, decodeErr := l1.DecodePlanRevisedState([]byte(raw), schemas.DefaultLimits())
	if decodeErr != nil || state.RunID != runID {
		if decodeErr == nil {
			decodeErr = l1.ErrJournalRowMismatch
		}
		return l1.PlanRevisedState{}, false, failure(ctx, decodeErr, StoreNotJournal)
	}
	return state, true, nil
}

// PlanRevisionCommittedAt returns the stored timestamp of the latest plan revision row of one run.
func (s *Store) PlanRevisionCommittedAt(ctx context.Context, runID leaf.RunID) (time.Time, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return time.Time{}, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	var stamp, raw string
	err := s.db.QueryRowContext(ctx, planRevisionTimeQuery, string(runID),
		daemon.EventPlanParsed, daemon.EventPlanCreated).Scan(&stamp, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, storeError(StoreNotJournal)
	}
	if err != nil {
		return time.Time{}, failure(ctx, err, StoreNotJournal)
	}
	state, decodeErr := l1.DecodePlanRevisionState([]byte(raw), schemas.DefaultLimits())
	if decodeErr != nil || state.RunID != runID {
		if decodeErr == nil {
			decodeErr = l1.ErrJournalRowMismatch
		}
		return time.Time{}, failure(ctx, decodeErr, StoreNotJournal)
	}
	parsed, parseErr := time.Parse(time.RFC3339Nano, stamp)
	if parseErr != nil {
		return time.Time{}, failure(ctx, parseErr, StoreNotJournal)
	}
	return parsed.UTC(), nil
}

// PlanDecisionByRequestID returns the latest committed plan decision for one replay request ID.
func (v *writeTx) PlanDecisionByRequestID(requestID string) (l1.PlanDecision, bool, error) {
	decision, found, err := queryPlanDecisionByRequestID(
		v.ctx, v.tx, requestID, StoreNotJournal, &v.records,
	)
	return decision, found, v.keep(err)
}

// PlanRevisions returns the committed plan revision rows of one run in rowid order.
func (v *writeTx) PlanRevisions(runID leaf.RunID) ([]l1.PlanRevisionState, error) {
	if err := v.bindRun(runID); err != nil {
		return nil, v.keep(err)
	}
	states, err := queryPlanRevisions(v.ctx, v.tx, runID, StoreNotJournal, &v.records)
	return states, v.keep(err)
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

func queryPlanDecisionByRequestID(
	ctx context.Context, q schemaQueryer, requestID string, sqlFallback StoreErrorKind, rec *recorder,
) (l1.PlanDecision, bool, error) {
	rows, err := q.QueryContext(ctx, planDecisionQuery,
		daemon.EventPlanApproved, daemon.EventPlanRejected, daemon.EventPlanRevised)
	if err != nil {
		return l1.PlanDecision{}, false, failure(ctx, err, sqlFallback)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var traceID, action, raw string
		if err = rows.Scan(&traceID, &action, &raw); err != nil {
			return l1.PlanDecision{}, false, failure(ctx, err, sqlFallback)
		}
		decision, decodeErr := decodePlanDecisionRow(ctx, traceID, action, raw, rec)
		if decodeErr != nil {
			return l1.PlanDecision{}, false, decodeErr
		}
		replayID := decisionReplayRequestID(decision)
		if replayID == requestID {
			return decision, true, nil
		}
	}
	if err = rows.Err(); err != nil {
		return l1.PlanDecision{}, false, failure(ctx, err, sqlFallback)
	}
	return l1.PlanDecision{}, false, nil
}

func decodePlanDecisionRow(
	ctx context.Context, traceID, action, raw string, rec *recorder,
) (l1.PlanDecision, error) {
	decision := l1.PlanDecision{Action: action}
	var err error
	switch action {
	case daemon.EventPlanApproved:
		decision.Approval, err = l1.DecodePlanApprovalState([]byte(raw), schemas.DefaultLimits())
		if err == nil && string(decision.Approval.RunID) != traceID {
			err = l1.ErrJournalRowMismatch
		}
	case daemon.EventPlanRejected:
		decision.Rejected, err = l1.DecodePlanRejectedState([]byte(raw), schemas.DefaultLimits())
		if err == nil && string(decision.Rejected.RunID) != traceID {
			err = l1.ErrJournalRowMismatch
		}
	case daemon.EventPlanRevised:
		decision.Revised, err = l1.DecodePlanRevisedState([]byte(raw), schemas.DefaultLimits())
		if err == nil && string(decision.Revised.RunID) != traceID {
			err = l1.ErrJournalRowMismatch
		}
	default:
		err = l1.ErrJournalRowMismatch
	}
	if err != nil {
		if rec != nil {
			rec.refused(causeRowMismatch, traceID)
		}
		return l1.PlanDecision{}, failure(ctx, err, StoreNotJournal)
	}
	return decision, nil
}

func decisionReplayRequestID(decision l1.PlanDecision) string {
	switch decision.Action {
	case daemon.EventPlanApproved:
		return decision.Approval.ReplayRequestID
	case daemon.EventPlanRejected:
		return decision.Rejected.ReplayRequestID
	case daemon.EventPlanRevised:
		return decision.Revised.ReplayRequestID
	default:
		return ""
	}
}

func queryPlanRevisions(
	ctx context.Context, q schemaQueryer, runID leaf.RunID, sqlFallback StoreErrorKind, rec *recorder,
) ([]l1.PlanRevisionState, error) {
	rows, err := q.QueryContext(ctx, planRevisionQuery, string(runID),
		daemon.EventPlanParsed, daemon.EventPlanCreated)
	if err != nil {
		return nil, failure(ctx, err, sqlFallback)
	}
	defer func() { _ = rows.Close() }()
	states := make([]l1.PlanRevisionState, 0)
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, failure(ctx, err, sqlFallback)
		}
		state, decodeErr := l1.DecodePlanRevisionState([]byte(raw), schemas.DefaultLimits())
		if decodeErr != nil || state.RunID != runID {
			if rec != nil {
				rec.refused(causeRowMismatch, string(runID))
			}
			if decodeErr == nil {
				decodeErr = l1.ErrJournalRowMismatch
			}
			return nil, failure(ctx, decodeErr, StoreNotJournal)
		}
		states = append(states, state)
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, sqlFallback)
	}
	return states, nil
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
