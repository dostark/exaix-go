package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// The trace index bounds each run query. The activation queries walk the row ID key: backward from the
// binding row to its activation, and forward from that activation to the first row that ends it.
const (
	runRowBeforeQuery = "SELECT rowid, payload FROM activity WHERE trace_id = ? AND action_type = ? " +
		"AND rowid < ? ORDER BY rowid DESC LIMIT 1"
	activationsBeforeQuery = "SELECT rowid, coalesce(target, ''), payload FROM activity " +
		"WHERE rowid < ? AND action_type = ? ORDER BY rowid DESC"
	activationEndsQuery = "SELECT action_type, payload FROM activity " +
		"WHERE rowid > ? AND action_type IN (?, ?, ?) ORDER BY rowid"
)

// The errPortalRowsInvalid error reports rows that give no authority. It never leaves this file.
var errPortalRowsInvalid = errors.New("portal rows invalid")

type portalActivationRow struct {
	rowID      int64
	activation broker.PortalActivation
}

// RunPortalBinding returns the activation that gives the run its portal generation now.
func (s *Store) RunPortalBinding(
	ctx context.Context, runID leaf.RunID,
) (l1.RunPortalBinding, bool, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return l1.RunPortalBinding{}, false, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	row, err := s.runActivationBefore(ctx, runID, math.MaxInt64)
	if err != nil {
		return l1.RunPortalBinding{}, false, portalReadError(err)
	}
	retired, err := s.activationEnded(ctx, row)
	if err != nil {
		return l1.RunPortalBinding{}, false, portalReadError(err)
	}
	return l1.RunPortalBinding{
		Alias: row.activation.Alias, RepositoryID: row.activation.RepositoryID,
		Generation: row.activation.Generation, InstanceID: row.activation.InstanceID,
		TargetDigest: row.activation.TargetDigest, PolicyRevision: row.activation.PolicyRevision,
		Retired: retired,
	}, true, nil
}

// EffectPortalGeneration returns the generation that the run held at the intended row of the effect.
func (s *Store) EffectPortalGeneration(
	ctx context.Context, runID leaf.RunID, effectID leaf.EffectID,
) (generation uint64, found bool, err error) {
	parsedRun, _, _, err := l1.ParseEffectID(effectID)
	if err != nil || parsedRun != runID {
		return 0, false, fmt.Errorf("%w: effect id", l1.ErrInvalidJournalInput)
	}
	intended, err := s.intendedRowID(ctx, runID, effectID)
	if err != nil {
		return 0, false, portalReadError(err)
	}
	row, err := s.runActivationBefore(ctx, runID, intended)
	if err != nil {
		return 0, false, portalReadError(err)
	}
	return row.activation.Generation, true, nil
}

func portalReadError(err error) error {
	if errors.Is(err, errPortalRowsInvalid) {
		return nil
	}
	return err
}

// runActivationBefore resolves the binding that was in force before one row.
func (s *Store) runActivationBefore(
	ctx context.Context, runID leaf.RunID, before int64,
) (portalActivationRow, error) {
	rowID, raw, err := s.runRowBefore(ctx, runID, daemon.EventExecutionPortalRebound, before)
	if errors.Is(err, errPortalRowsInvalid) {
		return s.firstActivation(ctx, runID)
	}
	if err != nil {
		return portalActivationRow{}, err
	}
	state, decodeErr := daemon.DecodePortalReboundState(raw, schemas.DefaultLimits())
	if decodeErr != nil || state.RunID != runID {
		return portalActivationRow{}, errPortalRowsInvalid
	}
	row, err := s.latestActivation(ctx, state.Portal, state.PortalGeneration, rowID)
	if err != nil {
		return portalActivationRow{}, err
	}
	if row.activation != (broker.PortalActivation{
		InstanceID: state.InstanceID, Alias: state.Portal, RepositoryID: state.RepositoryID,
		Generation: state.PortalGeneration, TargetDigest: state.TargetDigest,
		PolicyRevision: state.PolicyRevision,
	}) {
		return portalActivationRow{}, errPortalRowsInvalid
	}
	return row, nil
}

// firstActivation resolves the activation of the submission that the approval of the run bound. A later
// submission of the same request does not change the binding.
func (s *Store) firstActivation(ctx context.Context, runID leaf.RunID) (portalActivationRow, error) {
	approvalRow, raw, err := s.runRowBefore(ctx, runID, daemon.EventPlanApproved, math.MaxInt64)
	if err != nil {
		return portalActivationRow{}, err
	}
	approval, approvalErr := l1.DecodePlanApprovalState(raw, schemas.DefaultLimits())
	submissionRow, raw, err := s.runRowBefore(ctx, runID, daemon.EventRequestPortalBound, approvalRow)
	if err != nil {
		return portalActivationRow{}, err
	}
	submission, submissionErr := l1.DecodePortalSubmissionState(raw, schemas.DefaultLimits())
	if approvalErr != nil || submissionErr != nil || approval.RunID != runID ||
		submission.TraceID != string(runID) || submission.Generation != approval.PortalGeneration {
		return portalActivationRow{}, errPortalRowsInvalid
	}
	row, err := s.latestActivation(ctx, submission.Alias, submission.Generation, submissionRow)
	if err != nil {
		return portalActivationRow{}, err
	}
	if row.activation.RepositoryID != approval.RepositoryID {
		return portalActivationRow{}, errPortalRowsInvalid
	}
	return row, nil
}

func (s *Store) runRowBefore(
	ctx context.Context, runID leaf.RunID, action string, before int64,
) (rowID int64, raw []byte, err error) {
	err = s.db.QueryRowContext(ctx, runRowBeforeQuery, string(runID), action, before).Scan(&rowID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errPortalRowsInvalid
	}
	if err != nil {
		return 0, nil, failure(ctx, err, StoreNotJournal)
	}
	return rowID, raw, nil
}

// latestActivation returns the nearest earlier activation of the alias with this generation. Generation
// numbers repeat in each daemon instance, so only the row order identifies the activation.
func (s *Store) latestActivation(
	ctx context.Context, alias string, generation uint64, before int64,
) (portalActivationRow, error) {
	rows, err := s.db.QueryContext(ctx, activationsBeforeQuery, before, broker.EventPortalActivated)
	if err != nil {
		return portalActivationRow{}, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row portalActivationRow
		var target string
		var raw []byte
		if err = rows.Scan(&row.rowID, &target, &raw); err != nil {
			return portalActivationRow{}, failure(ctx, err, StoreNotJournal)
		}
		if row.activation, err = broker.DecodePortalActivation(target, raw); err != nil {
			return portalActivationRow{}, errPortalRowsInvalid
		}
		if row.activation.Alias == alias && row.activation.Generation == generation {
			return row, nil
		}
	}
	if err = rows.Err(); err != nil {
		return portalActivationRow{}, failure(ctx, err, StoreNotJournal)
	}
	return portalActivationRow{}, errPortalRowsInvalid
}

// activationEnded reads from the activation row and not from the binding row, so that it also finds an
// end that was committed between the two.
func (s *Store) activationEnded(ctx context.Context, row portalActivationRow) (bool, error) {
	actions := broker.ActivationEndActions()
	rows, err := s.db.QueryContext(ctx, activationEndsQuery, row.rowID, actions[0], actions[1], actions[2])
	if err != nil {
		return false, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var action string
		var raw []byte
		if err = rows.Scan(&action, &raw); err != nil {
			return false, failure(ctx, err, StoreNotJournal)
		}
		ended, decodeErr := row.activation.EndedBy(action, raw)
		if decodeErr != nil {
			return false, errPortalRowsInvalid
		}
		if ended {
			return true, nil
		}
	}
	if err = rows.Err(); err != nil {
		return false, failure(ctx, err, StoreNotJournal)
	}
	return false, nil
}

func (s *Store) intendedRowID(
	ctx context.Context, runID leaf.RunID, effectID leaf.EffectID,
) (int64, error) {
	rows, err := s.db.QueryContext(ctx, executionTraceQueryRowID,
		string(runID), string(schemas.FactoryEventEffectIntended))
	if err != nil {
		return 0, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	var found int64
	for rows.Next() {
		var rowID int64
		var raw []byte
		if err = rows.Scan(&rowID, &raw); err != nil {
			return 0, failure(ctx, err, StoreNotJournal)
		}
		event, decodeErr := schemas.DecodeFactoryEvent(raw, schemas.DefaultLimits())
		if decodeErr != nil || (event.RecordID == string(effectID) && found != 0) {
			return 0, errPortalRowsInvalid
		}
		if event.RecordID == string(effectID) {
			found = rowID
		}
	}
	if err = rows.Err(); err != nil {
		return 0, failure(ctx, err, StoreNotJournal)
	}
	if found == 0 {
		return 0, errPortalRowsInvalid
	}
	return found, nil
}
