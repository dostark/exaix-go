package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const verifyEffectRowQuery = "SELECT rowid, id, trace_id, actor, action_type, " +
	"CAST(timestamp AS TEXT), payload, prev_hash, row_hash FROM activity WHERE id = ?"

// VerifyEffectIntent checks one intent receipt against its committed effect-intent journal row.
//
//nolint:gocognit,gocyclo // Receipt verification checks row, hash and event together.
func (s *Store) VerifyEffectIntent(ctx context.Context, receipt l1.EffectIntentReceipt) error {
	if _, err := leaf.ParseRunID(string(receipt.RunID)); err != nil {
		return fmt.Errorf("%w: %w", l1.ErrInvalidEffectIntentReceipt, err)
	}
	parsedRun, step, round, err := l1.ParseEffectID(receipt.EffectID)
	if err != nil {
		return fmt.Errorf("%w: %w", l1.ErrInvalidEffectIntentReceipt, err)
	}
	if parsedRun != receipt.RunID {
		return fmt.Errorf("%w: effect run mismatch", l1.ErrInvalidEffectIntentReceipt)
	}
	expectedOperation, err := l1.OperationID(parsedRun, step, round)
	if err != nil {
		return fmt.Errorf("%w: %w", l1.ErrInvalidEffectIntentReceipt, err)
	}
	if receipt.OperationID == "" || receipt.OperationID != string(expectedOperation) {
		return fmt.Errorf("%w: operation id mismatch", l1.ErrInvalidEffectIntentReceipt)
	}
	if _, digestErr := leaf.ParseDigest(string(receipt.IntentDigest)); digestErr != nil {
		return fmt.Errorf("%w: %w", l1.ErrInvalidEffectIntentReceipt, digestErr)
	}
	row := s.db.QueryRowContext(ctx, verifyEffectRowQuery, receipt.RowID)
	record, sequence, prevHash, storedHash, err := scanEffectIntentRow(ctx, row)
	if err != nil {
		return err
	}
	if sequence != receipt.Sequence {
		return fmt.Errorf("%w: sequence mismatch", l1.ErrInvalidEffectIntentReceipt)
	}
	if record.TraceID != string(receipt.RunID) {
		return fmt.Errorf("%w: trace mismatch", l1.ErrInvalidEffectIntentReceipt)
	}
	if storedHash != "" && storedHash != receipt.HeadHash {
		return fmt.Errorf("%w: stored head mismatch", l1.ErrInvalidEffectIntentReceipt)
	}
	audit := l1.AuditReceipt{
		RecordID: receipt.RowID, PrevHash: prevHash, Digest: receipt.HeadHash,
		OperationRef: receipt.OperationID, Sequence: receipt.Sequence,
	}
	if validateErr := l1.ValidateAuditReceipt(audit, record, receipt.OperationID); validateErr != nil {
		return fmt.Errorf("%w: %w", l1.ErrInvalidEffectIntentReceipt, validateErr)
	}
	if record.ActionType != string(schemas.FactoryEventEffectIntended) {
		return fmt.Errorf("%w: action mismatch", l1.ErrInvalidEffectIntentReceipt)
	}
	event, err := schemas.DecodeFactoryEvent([]byte(record.Payload), schemas.DefaultLimits())
	if err != nil {
		return fmt.Errorf("%w: %w", l1.ErrInvalidEffectIntentReceipt, err)
	}
	if event.Type != schemas.FactoryEventEffectIntended || event.RecordID != string(receipt.EffectID) ||
		event.ContentDigest != receipt.IntentDigest {
		return fmt.Errorf("%w: event mismatch", l1.ErrInvalidEffectIntentReceipt)
	}
	return nil
}

//nolint:gocritic,revive // Row scan returns record, sequence, hashes and error.
func scanEffectIntentRow(
	ctx context.Context, row *sql.Row,
) (l1.JournalActivity, int64, string, string, error) {
	var sequence int64
	var record l1.JournalActivity
	var timestamp, prevHash, rowHash sql.NullString
	err := row.Scan(&sequence, &record.ID, &record.TraceID, &record.Actor, &record.ActionType,
		&timestamp, &record.Payload, &prevHash, &rowHash)
	if errors.Is(err, sql.ErrNoRows) {
		return l1.JournalActivity{}, 0, "", "", fmt.Errorf(
			"%w: row missing", l1.ErrInvalidEffectIntentReceipt)
	}
	if err != nil {
		return l1.JournalActivity{}, 0, "", "", failure(ctx, err, StoreNotJournal)
	}
	record.Timestamp = timestamp.String
	record.PrevHash = prevHash.String
	record.RowHash = rowHash.String
	return record, sequence, prevHash.String, rowHash.String, nil
}
