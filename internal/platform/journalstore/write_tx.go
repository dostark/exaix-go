package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	recordTxRolledBack    = "journal.tx.rolled_back"
	causeAlreadyConsumed  = "already_consumed"
	causeCallbackError    = "callback_error"
	causeCommitFailed     = "commit_failed"
	causeRowMismatch      = "row_mismatch"
	causeRunTraceMismatch = "run_trace_mismatch"
	columnActionType      = "action_type"
	columnPayload         = "payload"

	consumedQuery = "SELECT count(*) FROM activity WHERE action_type = ? AND json_extract(payload, '$.record_id') = ?"
)

// writeTx is the JournalTx of one immediate transaction. It holds the context because the JournalTx
// methods take none and the view lives for one transaction only.
type writeTx struct {
	failed  error
	ctx     context.Context
	tx      *sql.Tx
	head    string
	rows    int
	first   int64
	last    int64
	traceID string
	run     leaf.RunID
}

// WithWriteTx runs fn inside one immediate transaction and returns the ack after COMMIT.
// An error from fn or from any JournalTx call, a panic or runtime.Goexit leaves no row and no lock.
func (s *Store) WithWriteTx(ctx context.Context, fn func(l1.JournalTx) error) (l1.JournalAck, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	view := &writeTx{ctx: ctx, tx: tx}
	returned := false
	defer func() {
		_ = tx.Rollback() // no effect after COMMIT
		if !returned {
			rolledBack(causeCallbackError, view.rows)
		}
	}()
	if err = checkSchema(ctx, tx); err != nil {
		returned = true
		return l1.JournalAck{}, err
	}
	head, err := chainHead(ctx, tx)
	if err != nil {
		returned = true
		return l1.JournalAck{}, headFailure(ctx, err, "")
	}
	view.head = head
	err = fn(view)
	returned = true
	if err == nil {
		err = view.failed
	}
	if err != nil {
		rolledBack(causeFor(err), view.rows)
		return l1.JournalAck{}, err
	}
	if err = tx.Commit(); err != nil {
		rolledBack(causeCommitFailed, view.rows)
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	ack := l1.JournalAck{
		Rows: view.rows, FirstSequence: view.first, LastSequence: view.last, HeadHash: view.head,
	}
	if view.rows > 0 {
		logAppend(ack, view.traceID)
	}
	return ack, nil
}

func causeFor(err error) string {
	if errors.Is(err, l0.ErrDecisionAlreadyConsumed) {
		return causeAlreadyConsumed
	}
	return causeCallbackError
}

func rolledBack(cause string, rows int) {
	slog.Warn(recordTxRolledBack, "cause", cause, "rows_discarded", rows)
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
	if err := refuseFactoryInputs(inputs); err != nil {
		return err
	}
	for _, input := range inputs {
		record, err := l1.EncodeJournalRecord(input, v.head)
		if err != nil {
			refuseAppend(causeInvalidRecord, input.TraceID)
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
			refuseAppend(causeRunTraceMismatch, string(runID))
			return l1.ErrRunTraceMismatch
		}
		if err := v.refuseConsumedDecision(entry.Event); err != nil {
			return err
		}
		envelope := entry.Envelope
		envelope.TraceID = string(runID)
		record, err := l1.EncodeFactoryJournalEvent(entry.Event, envelope, v.head)
		if err != nil {
			refuseAppend(causeInvalidRecord, string(runID))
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
		refuseAppend(causeInvalidRecord, "")
		return fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	if v.run == "" {
		v.run = runID
		return nil
	}
	if v.run != runID {
		refuseAppend(causeRunTraceMismatch, string(v.run))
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
	var count int64
	if err := v.tx.QueryRowContext(v.ctx, consumedQuery, string(event.Type), event.RecordID).Scan(&count); err != nil {
		return failure(v.ctx, err, StoreWriteFailed)
	}
	if count > 0 {
		return l0.ErrDecisionAlreadyConsumed
	}
	return nil
}

// RunEvents returns the run transition events in rowid order.
func (v *writeTx) RunEvents(runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	events, err := v.runEvents(runID)
	return events, v.keep(err)
}

func (v *writeTx) runEvents(runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	if err := v.bindRun(runID); err != nil {
		return nil, err
	}
	query, args := runEventsQuery(runID)
	rows, err := v.tx.QueryContext(v.ctx, query, args...)
	if err != nil {
		return nil, failure(v.ctx, err, StoreWriteFailed)
	}
	defer func() { _ = rows.Close() }()
	events := make([]schemas.FactoryEvent, 0)
	for rows.Next() {
		var action, payload string
		if err = rows.Scan(&action, &payload); err != nil {
			return nil, failure(v.ctx, err, StoreWriteFailed)
		}
		event, decodeErr := schemas.DecodeFactoryEvent([]byte(payload), schemas.DefaultLimits())
		if decodeErr != nil {
			return nil, decodeErr
		}
		if string(event.Type) != action {
			refuseAppend(causeRowMismatch, string(runID))
			return nil, l1.ErrJournalRowMismatch
		}
		events = append(events, event)
	}
	if err = rows.Err(); err != nil {
		return nil, failure(v.ctx, err, StoreWriteFailed)
	}
	return events, nil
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
	v.rows++
	v.head = record.RowHash
	v.traceID = traceID
	return nil
}
