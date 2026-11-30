package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	recordAppend        = "journal.append"
	recordAppendRefused = "journal.append.refused"
	causeInvalidRecord  = "invalid_record"
	causeSchemaRefused  = "schema_refused"
	fieldRows           = "rows"
	fieldTraceID        = "trace_id"

	headQuery      = "SELECT row_hash FROM activity WHERE row_hash IS NOT NULL ORDER BY rowid DESC LIMIT 1"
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkSchema(ctx, tx); err != nil {
		refuseAppend(causeSchemaRefused, traceID)
		return l1.JournalAck{}, err
	}
	head, err := chainHead(ctx, tx)
	if err != nil {
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	ack := l1.JournalAck{Rows: len(inputs)}
	for index, input := range inputs {
		record, encodeErr := l1.EncodeJournalRecord(input, head)
		if encodeErr != nil {
			refuseAppend(causeInvalidRecord, input.TraceID)
			return l1.JournalAck{}, encodeErr
		}
		sequence, insertErr := insertRecord(ctx, tx, record)
		if insertErr != nil {
			return l1.JournalAck{}, failure(ctx, insertErr, StoreWriteFailed)
		}
		if index == 0 {
			ack.FirstSequence = sequence
		}
		ack.LastSequence = sequence
		head = record.RowHash
	}
	if err = tx.Commit(); err != nil {
		return l1.JournalAck{}, failure(ctx, err, StoreWriteFailed)
	}
	ack.HeadHash = head
	logAppend(ack, traceID)
	return ack, nil
}

// Append links one record to the head inside one immediate transaction and returns its receipt.
func (s *Store) Append(
	ctx context.Context, record l1.JournalActivity, operationRef string,
) (l1.AuditReceipt, error) {
	if err := l1.ValidateJournalActivity(record); err != nil {
		refuseAppend(causeInvalidRecord, record.TraceID)
		return l1.AuditReceipt{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return l1.AuditReceipt{}, failure(ctx, err, StoreWriteFailed)
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkSchema(ctx, tx); err != nil {
		refuseAppend(causeSchemaRefused, record.TraceID)
		return l1.AuditReceipt{}, err
	}
	head, err := chainHead(ctx, tx)
	if err != nil {
		return l1.AuditReceipt{}, failure(ctx, err, StoreWriteFailed)
	}
	linked := record
	linked.PrevHash = head
	linked.RowHash = l1.HashJournalRecord(head, linked)
	sequence, err := insertRecord(ctx, tx, linked)
	if err != nil {
		return l1.AuditReceipt{}, failure(ctx, err, StoreWriteFailed)
	}
	if err = tx.Commit(); err != nil {
		return l1.AuditReceipt{}, failure(ctx, err, StoreWriteFailed)
	}
	ack := l1.JournalAck{Rows: 1, FirstSequence: sequence, LastSequence: sequence, HeadHash: linked.RowHash}
	logAppend(ack, record.TraceID)
	return l1.AuditReceipt{
		RecordID: record.ID, PrevHash: head, Digest: linked.RowHash,
		OperationRef: operationRef, Sequence: sequence,
	}, nil
}

func chainHead(ctx context.Context, queryer schemaQueryer) (string, error) {
	var head string
	err := queryer.QueryRowContext(ctx, headQuery).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) {
		return l1.JournalChainGenesis, nil
	}
	return head, err
}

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
	return result.LastInsertId()
}

func logAppend(ack l1.JournalAck, traceID string) {
	slog.Debug(recordAppend,
		"sequence", ack.LastSequence, "head_hash", ack.HeadHash,
		fieldRows, ack.Rows, fieldTraceID, traceID,
	)
}

func refuseAppend(cause, traceID string) {
	slog.Warn(recordAppendRefused, "cause", cause, fieldTraceID, traceID)
}
