package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// consumedQuery counts the consumed rows that are not JSON and those that hold the record id.
const consumedQuery = "SELECT count(*) FILTER (WHERE NOT json_valid(payload)), " +
	"count(*) FILTER (WHERE CASE WHEN json_valid(payload) THEN json_extract(payload, '$.record_id') = ? END) " +
	"FROM activity WHERE action_type = ?"

// writeTx is the JournalTx of one immediate transaction. It holds the context because the JournalTx
// methods take none and the view lives for one transaction only.
type writeTx struct {
	records recorder
	failed  error
	ctx     context.Context
	tx      *sql.Tx
	head    string
	rows    int
	first   int64
	last    int64
	lastID  string
	traceID string
	run     leaf.RunID
}

// WithWriteTx runs fn inside one immediate transaction and returns the ack after COMMIT.
// An error from fn or from any JournalTx call, a panic or runtime.Goexit leaves no row and no lock.
func (s *Store) WithWriteTx(ctx context.Context, fn func(l1.JournalTx) error) (l1.JournalAck, error) {
	return s.withWriteTx(ctx, "", fn)
}

func (s *Store) withWriteTx(ctx context.Context, traceID string, fn func(l1.JournalTx) error) (l1.JournalAck, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	view := &writeTx{ctx: ctx, tx: tx, records: s.records, traceID: traceID}
	returned := false
	defer func() {
		_ = tx.Rollback() // no effect after COMMIT
		if !returned {
			s.records.rolledBack(causeCallbackError, view.trace(), view.rows)
		}
	}()
	if err = checkSchema(ctx, tx); err != nil {
		returned = true
		s.records.refusedSchema(err, traceID)
		return l1.JournalAck{}, err
	}
	head, err := chainHead(ctx, tx)
	if err != nil {
		returned = true
		return l1.JournalAck{}, s.records.headFailure(ctx, err, traceID)
	}
	view.head = head
	err = fn(view)
	returned = true
	if err == nil {
		err = view.failed
	}
	if err != nil {
		s.records.rolledBack(causeFor(err), view.trace(), view.rows)
		return l1.JournalAck{}, err
	}
	if err = tx.Commit(); err != nil {
		s.records.rolledBack(causeCommitFailed, view.trace(), view.rows)
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	ack := l1.JournalAck{
		Rows: view.rows, FirstSequence: view.first, LastSequence: view.last,
		LastRowID: view.lastID, HeadHash: view.head,
	}
	if view.rows > 0 {
		s.records.appended(ack, view.traceID)
	}
	return ack, nil
}

func causeFor(err error) string {
	switch {
	case errors.Is(err, l0.ErrDecisionAlreadyConsumed):
		return causeAlreadyConsumed
	case KindOf(err) == StoreWriteFailed:
		return causeWriteFailed
	default:
		return causeCallbackError
	}
}

// trace is the run the transaction is bound to, or the trace of its last row.
func (v *writeTx) trace() string {
	if v.run != "" {
		return string(v.run)
	}
	return v.traceID
}

// keep records the first failure of a JournalTx call, so a callback that ignores it cannot commit.
func (v *writeTx) keep(err error) error {
	if err != nil && v.failed == nil {
		v.failed = err
	}
	return err
}

// AppendInputs encodes and appends the inputs inside the transaction.
func (v *writeTx) AppendInputs(inputs []l1.JournalInput) error {
	return v.keep(v.appendInputs(inputs))
}

func (v *writeTx) appendInputs(inputs []l1.JournalInput) error {
	if err := v.records.refuseFactoryInputs(inputs); err != nil {
		return err
	}
	for _, input := range inputs {
		record, err := l1.EncodeJournalRecord(input, v.head)
		if err != nil {
			v.records.refused(causeInvalidRecord, input.TraceID)
			return err
		}
		if insertErr := v.insert(record, input.TraceID); insertErr != nil {
			return insertErr
		}
	}
	return nil
}

// AppendFactoryEvents encodes the entries with the envelope trace bound to the run.
func (v *writeTx) AppendFactoryEvents(runID leaf.RunID, entries []l1.FactoryJournalEntry) error {
	return v.keep(v.appendFactoryEvents(runID, entries))
}

func (v *writeTx) appendFactoryEvents(runID leaf.RunID, entries []l1.FactoryJournalEntry) error {
	if err := v.bindRun(runID); err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Envelope.TraceID != "" && entry.Envelope.TraceID != string(runID) {
			v.records.refused(causeRunTraceMismatch, string(runID))
			return l1.ErrRunTraceMismatch
		}
		if err := v.refuseConsumedDecision(entry.Event); err != nil {
			return err
		}
		envelope := entry.Envelope
		envelope.TraceID = string(runID)
		record, err := l1.EncodeFactoryJournalEvent(entry.Event, envelope, v.head)
		if err != nil {
			v.records.refused(causeInvalidRecord, string(runID))
			return err
		}
		if insertErr := v.insert(record, string(runID)); insertErr != nil {
			return insertErr
		}
	}
	return nil
}

// bindRun ties the transaction to the first run it reads or appends.
func (v *writeTx) bindRun(runID leaf.RunID) error {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		v.records.refused(causeInvalidRecord, "")
		return fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	if v.run == "" {
		v.run = runID
		return nil
	}
	if v.run != runID {
		v.records.refused(causeRunTraceMismatch, string(v.run))
		return l1.ErrRunTraceMismatch
	}
	return nil
}

// refuseConsumedDecision refuses a second consumption of one decision anywhere in the journal. Rows that
// this transaction already inserted count, so a repeated entry of one batch is refused too.
func (v *writeTx) refuseConsumedDecision(event schemas.FactoryEvent) error {
	if event.Type != schemas.FactoryEventDecisionConsumed {
		return nil
	}
	var damaged, count int64
	row := v.tx.QueryRowContext(v.ctx, consumedQuery, event.RecordID, string(event.Type))
	if err := row.Scan(&damaged, &count); err != nil {
		return failure(v.ctx, err, StoreWriteFailed)
	}
	if damaged > 0 {
		// A row that cannot be read might be this consumption, so the store refuses and says why.
		v.records.refused(causeRowMismatch, v.trace())
		return l1.ErrJournalRowMismatch
	}
	if count > 0 {
		return l0.ErrDecisionAlreadyConsumed
	}
	return nil
}

// RunEvents returns the run transition events in rowid order.
func (v *writeTx) RunEvents(runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	if err := v.bindRun(runID); err != nil {
		return nil, v.keep(err)
	}
	events, err := queryRunEvents(v.ctx, v.tx, runID, StoreWriteFailed, false, &v.records)
	return events, v.keep(err)
}

// RunTreeReverifiedByRequestID reads one committed re-verify row inside the same write transaction.
func (v *writeTx) RunTreeReverifiedByRequestID(
	requestID string,
) (l1.RunTreeReverifiedState, bool, error) {
	history, err := queryRunTreeReverified(v.ctx, v.tx, func(state l1.RunTreeReverifiedState) bool {
		return state.RequestID == requestID
	})
	if err != nil {
		return l1.RunTreeReverifiedState{}, false, v.keep(err)
	}
	if len(history) == 0 {
		return l1.RunTreeReverifiedState{}, false, nil
	}
	return history[len(history)-1], true, nil
}

// RunTreeReverifiedHistoryByRun returns the committed re-verify rows of one run inside the same write transaction.
func (v *writeTx) RunTreeReverifiedHistoryByRun(
	runID leaf.RunID,
) ([]l1.RunTreeReverifiedState, error) {
	history, err := queryRunTreeReverified(v.ctx, v.tx, func(state l1.RunTreeReverifiedState) bool {
		return state.RunID == runID
	})
	if err != nil {
		return nil, v.keep(err)
	}
	return history, nil
}

// runEventsQuery builds the indexed transition-event query and its arguments.
func runEventsQuery(runID leaf.RunID) (query string, args []any) {
	types := schemas.FactoryEventTypes()
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(types)), ",")
	query = "SELECT action_type, payload FROM activity WHERE trace_id = ? AND " +
		"action_type IN (" + placeholders + ") ORDER BY rowid"
	args = make([]any, 0, len(types)+1)
	args = append(args, string(runID))
	for _, eventType := range types {
		args = append(args, string(eventType))
	}
	return query, args
}

func (v *writeTx) insert(record l1.JournalActivity, traceID string) error {
	sequence, err := insertRecord(v.ctx, v.tx, record)
	if err != nil {
		return failure(v.ctx, err, StoreWriteFailed)
	}
	if v.rows == 0 {
		v.first = sequence
	}
	v.last = sequence
	v.lastID = record.ID
	v.rows++
	v.head = record.RowHash
	v.traceID = traceID
	return nil
}
