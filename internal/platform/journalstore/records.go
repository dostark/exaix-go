package journalstore

import (
	"log/slog"

	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	recordAppend          = "journal.append"
	recordAppendRefused   = "journal.append.refused"
	recordTxRolledBack    = "journal.tx.rolled_back"
	causeInvalidRecord    = "invalid_record"
	causeSchemaRefused    = "schema_refused"
	causeRowMismatch      = "row_mismatch"
	causeRunTraceMismatch = "run_trace_mismatch"
	causeAlreadyConsumed  = "already_consumed"
	causeCallbackError    = "callback_error"
	causeCommitFailed     = "commit_failed"
	causeWriteFailed      = "write_failed"
	fieldCause            = "cause"
	fieldRows             = "rows"
	fieldTraceID          = "trace_id"
)

// recorder writes the store records. A record never holds payload content.
type recorder struct {
	log *slog.Logger
}

func newRecorder(logger *slog.Logger) recorder {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return recorder{log: logger}
}

func (r recorder) appended(ack l1.JournalAck, traceID string) {
	r.log.Debug(recordAppend,
		"sequence", ack.LastSequence, "head_hash", ack.HeadHash,
		fieldRows, ack.Rows, fieldTraceID, traceID,
	)
}

func (r recorder) refused(cause, traceID string) {
	r.log.Warn(recordAppendRefused, fieldCause, cause, fieldTraceID, traceID)
}

// refusedSchema records a refused schema only. Another store failure is not a schema refusal.
func (r recorder) refusedSchema(err error, traceID string) {
	if KindOf(err) == StoreSchemaRefused {
		r.refused(causeSchemaRefused, traceID)
	}
}

func (r recorder) rolledBack(cause, traceID string, rows int) {
	r.log.Info(recordTxRolledBack, fieldCause, cause, "rows_discarded", rows, fieldTraceID, traceID)
}
