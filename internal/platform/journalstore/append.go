package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	headQuery      = "SELECT row_hash FROM activity WHERE row_hash IS NOT NULL ORDER BY rowid DESC LIMIT 1"
	storedQuery    = "SELECT prev_hash, row_hash FROM activity WHERE rowid = ?"
	insertActivity = "INSERT INTO activity (id, trace_id, actor, actor_type, agent_role, " +
		"runner_kind, action_type, target, payload, prompt_tokens, completion_tokens, cost_usd, " +
		"cache_read_tokens, cache_creation_tokens, timestamp, prev_hash, row_hash) " +
		"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
)

// AppendInputs encodes and appends the inputs inside one immediate transaction, linked to the head.
func (s *Store) AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	if len(inputs) == 0 {
		return l1.JournalAck{}, nil
	}
	traceID := inputs[len(inputs)-1].TraceID
	if err := s.records.refuseFactoryInputs(inputs); err != nil {
		return l1.JournalAck{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkSchema(ctx, tx); err != nil {
		s.records.refusedSchema(err, traceID)
		return l1.JournalAck{}, err
	}
	head, err := chainHead(ctx, tx)
	if err != nil {
		return l1.JournalAck{}, s.records.headFailure(ctx, err, traceID)
	}
	ack := l1.JournalAck{Rows: len(inputs)}
	for index, input := range inputs {
		ack.LastRowID = input.ID
		record, encodeErr := l1.EncodeJournalRecord(input, head)
		if encodeErr != nil {
			s.records.refused(causeInvalidRecord, input.TraceID)
			return l1.JournalAck{}, encodeErr
		}
		sequence, insertErr := insertRecord(ctx, tx, record)
		if insertErr != nil {
			s.records.rolledBack(causeWriteFailed, input.TraceID, index)
			return l1.JournalAck{}, failure(ctx, insertErr, StoreWriteFailed)
		}
		if index == 0 {
			ack.FirstSequence = sequence
		}
		ack.LastSequence = sequence
		head = record.RowHash
	}
	if err = tx.Commit(); err != nil {
		s.records.rolledBack(causeCommitFailed, traceID, ack.Rows)
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	ack.HeadHash = head
	s.records.appended(ack, traceID)
	return ack, nil
}

// Append links one record to the head inside one immediate transaction and returns its receipt.
func (s *Store) Append(
	ctx context.Context, record l1.JournalActivity, operationRef string,
) (l1.AuditReceipt, error) {
	if err := l1.ValidateJournalActivity(record); err != nil {
		s.records.refused(causeInvalidRecord, record.TraceID)
		return l1.AuditReceipt{}, err
	}
	if err := s.records.refuseFactoryAction(record.ActionType, record.TraceID); err != nil {
		return l1.AuditReceipt{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return l1.AuditReceipt{}, failure(ctx, err, StoreWriteFailed)
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkSchema(ctx, tx); err != nil {
		s.records.refusedSchema(err, record.TraceID)
		return l1.AuditReceipt{}, err
	}
	head, err := chainHead(ctx, tx)
	if err != nil {
		return l1.AuditReceipt{}, s.records.headFailure(ctx, err, record.TraceID)
	}
	linked := record
	linked.PrevHash = head
	linked.RowHash = l1.HashJournalRecord(head, linked)
	sequence, err := insertRecord(ctx, tx, linked)
	if err != nil {
		s.records.rolledBack(causeWriteFailed, record.TraceID, 0)
		return l1.AuditReceipt{}, failure(ctx, err, StoreWriteFailed)
	}
	if err = tx.Commit(); err != nil {
		s.records.rolledBack(causeCommitFailed, record.TraceID, 1)
		return l1.AuditReceipt{}, failure(ctx, err, StoreWriteFailed)
	}
	ack := l1.JournalAck{
		Rows: 1, FirstSequence: sequence, LastSequence: sequence, LastRowID: linked.ID,
		HeadHash: linked.RowHash,
	}
	s.records.appended(ack, record.TraceID)
	return l1.AuditReceipt{
		RecordID: record.ID, PrevHash: head, Digest: linked.RowHash,
		OperationRef: operationRef, Sequence: sequence,
	}, nil
}

func (r recorder) refuseFactoryInputs(inputs []l1.JournalInput) error {
	for _, input := range inputs {
		if err := r.refuseFactoryAction(input.ActionType, input.TraceID); err != nil {
			return err
		}
	}
	return nil
}

// refuseFactoryAction keeps Factory events on JournalTx.AppendFactoryEvents, which binds the run and
// guards single use.
func (r recorder) refuseFactoryAction(action, traceID string) error {
	if !slices.Contains(schemas.FactoryEventTypes(), schemas.FactoryEventType(action)) {
		return nil
	}
	r.refused(causeInvalidRecord, traceID)
	return fmt.Errorf("%w: a Factory event needs AppendFactoryEvents", l1.ErrInvalidJournalInput)
}

// chainHead returns the last stored row hash, or genesis. A stored value that is no digest is refused,
// because no new row may link to it.
func chainHead(ctx context.Context, queryer schemaQueryer) (string, error) {
	var head string
	err := queryer.QueryRowContext(ctx, headQuery).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) {
		return l1.JournalChainGenesis, nil
	}
	if err != nil {
		return "", err
	}
	if _, err = leaf.ParseDigest(head); err != nil {
		return "", fmt.Errorf("%w: the chain head is not a lowercase SHA-256", l1.ErrInvalidJournalInput)
	}
	return head, nil
}

func (r recorder) headFailure(ctx context.Context, err error, traceID string) error {
	if errors.Is(err, l1.ErrInvalidJournalInput) {
		r.refused(causeInvalidRecord, traceID)
		return err
	}
	return failure(ctx, err, StoreWriteFailed)
}

// insertRecord writes one row and returns its rowid only after it reads the same links back.
func insertRecord(ctx context.Context, tx *sql.Tx, record l1.JournalActivity) (int64, error) {
	result, err := tx.ExecContext(ctx, insertActivity,
		record.ID, record.TraceID, record.Actor, record.ActorType, record.AgentRole, record.RunnerKind,
		record.ActionType, record.Target, record.Payload, record.PromptTokens, record.CompletionTokens,
		record.CostUSD, record.CacheReadTokens, record.CacheCreationTokens, record.Timestamp,
		record.PrevHash, record.RowHash,
	)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != 1 {
		return 0, storeError(StoreWriteFailed)
	}
	sequence, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	var prevHash, rowHash string
	if err := tx.QueryRowContext(ctx, storedQuery, sequence).Scan(&prevHash, &rowHash); err != nil {
		return 0, err
	}
	if prevHash != record.PrevHash || rowHash != record.RowHash {
		return 0, storeError(StoreWriteFailed)
	}
	return sequence, nil
}
