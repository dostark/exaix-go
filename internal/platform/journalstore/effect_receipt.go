package journalstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const effectIntentReceiptQuery = "SELECT rowid, id, trace_id, action_type, payload, row_hash " +
	"FROM activity WHERE trace_id = ? AND action_type = ? ORDER BY rowid"

// EffectIntentReceipt reads the latest committed effect-intent receipt of one effect for recovery.
func (s *Store) EffectIntentReceipt(
	ctx context.Context, runID leaf.RunID, effectID leaf.EffectID,
) (l1.EffectIntentReceipt, bool, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return l1.EffectIntentReceipt{}, false, failure(ctx, err, StoreNotJournal)
	}
	parsedRun, step, round, err := l1.ParseEffectID(effectID)
	if err != nil || parsedRun != runID {
		return l1.EffectIntentReceipt{}, false, failure(ctx, errors.New("invalid effect identity"), StoreNotJournal)
	}
	operationID, err := l1.OperationID(runID, step, round)
	if err != nil {
		return l1.EffectIntentReceipt{}, false, failure(ctx, err, StoreNotJournal)
	}
	rows, err := s.db.QueryContext(ctx, effectIntentReceiptQuery,
		string(runID), string(schemas.FactoryEventEffectIntended))
	if err != nil {
		return l1.EffectIntentReceipt{}, false, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	var receipt l1.EffectIntentReceipt
	found := false
	for rows.Next() {
		candidate, rowErr := scanEffectReceiptRow(ctx, rows)
		if rowErr != nil {
			return l1.EffectIntentReceipt{}, false, rowErr
		}
		next, ok, buildErr := buildEffectReceipt(ctx, runID, effectID, operationID, candidate)
		if buildErr != nil {
			return l1.EffectIntentReceipt{}, false, buildErr
		}
		if ok {
			receipt, found = next, true
		}
	}
	if err := rows.Err(); err != nil {
		return l1.EffectIntentReceipt{}, false, failure(ctx, err, StoreNotJournal)
	}
	return receipt, found, nil
}

type effectReceiptRow struct {
	record   l1.JournalActivity
	sequence int64
	rowHash  string
}

func scanEffectReceiptRow(ctx context.Context, rows *sql.Rows) (effectReceiptRow, error) {
	var row effectReceiptRow
	var rowHash sql.NullString
	if err := rows.Scan(&row.sequence, &row.record.ID, &row.record.TraceID, &row.record.ActionType,
		&row.record.Payload, &rowHash); err != nil {
		return effectReceiptRow{}, failure(ctx, err, StoreNotJournal)
	}
	row.rowHash = rowHash.String
	return row, nil
}

func buildEffectReceipt(
	ctx context.Context, runID leaf.RunID, effectID leaf.EffectID, operationID leaf.OperationID,
	row effectReceiptRow,
) (l1.EffectIntentReceipt, bool, error) {
	record := row.record
	if record.ActionType != string(schemas.FactoryEventEffectIntended) ||
		record.TraceID != string(runID) {
		return l1.EffectIntentReceipt{}, false, nil
	}
	event, decodeErr := schemas.DecodeFactoryEvent([]byte(record.Payload), schemas.DefaultLimits())
	if decodeErr != nil {
		return l1.EffectIntentReceipt{}, false, failure(ctx, decodeErr, StoreNotJournal)
	}
	if event.Type != schemas.FactoryEventEffectIntended || event.RecordID != string(effectID) {
		return l1.EffectIntentReceipt{}, false, nil
	}
	ack := l1.JournalAck{
		Rows: 1, FirstSequence: row.sequence, LastSequence: row.sequence,
		LastRowID: record.ID, HeadHash: row.rowHash,
	}
	receipt, receiptErr := l1.NewEffectIntentReceipt(
		runID, effectID, string(operationID), event, event.ContentDigest, ack,
	)
	if receiptErr != nil {
		return l1.EffectIntentReceipt{}, false, failure(ctx, receiptErr, StoreNotJournal)
	}
	return receipt, true, nil
}
