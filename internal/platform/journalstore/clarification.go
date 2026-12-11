package journalstore

import (
	"context"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const requestClarificationQuery = "SELECT action_type, payload FROM activity WHERE action_type IN " +
	"('request.clarification.requested', 'request.clarification.answered', 'request.clarification.exhausted', " +
	"'request.quality.rejected') AND trace_id = ? " +
	"AND CASE WHEN json_valid(payload) THEN coalesce(json_extract(payload, '$.request_id') = ?, 1) ELSE 1 END " +
	"ORDER BY rowid"

// RequestClarification folds the clarification rows of one request trace in this transaction scope.
func (v *writeTx) RequestClarification(
	requestID leaf.RequestID, traceID leaf.RunID,
) (l1.RequestClarificationState, error) {
	state, err := v.requestClarification(requestID, traceID)
	return state, v.keep(err)
}

func (v *writeTx) requestClarification(
	requestID leaf.RequestID, traceID leaf.RunID,
) (l1.RequestClarificationState, error) {
	if requestID == "" || traceID == "" {
		return l1.RequestClarificationState{}, failure(v.ctx, context.Canceled, StoreWriteFailed)
	}
	rows, err := v.tx.QueryContext(v.ctx, requestClarificationQuery, string(traceID), string(requestID))
	if err != nil {
		return l1.RequestClarificationState{}, failure(v.ctx, err, StoreWriteFailed)
	}
	defer func() { _ = rows.Close() }()
	var stored []l1.ClarificationRow
	for rows.Next() {
		var row l1.ClarificationRow
		var payload string
		if scanErr := rows.Scan(&row.ActionType, &payload); scanErr != nil {
			return l1.RequestClarificationState{}, failure(v.ctx, scanErr, StoreWriteFailed)
		}
		row.Payload = []byte(payload)
		stored = append(stored, row)
	}
	if err = rows.Err(); err != nil {
		return l1.RequestClarificationState{}, failure(v.ctx, err, StoreWriteFailed)
	}
	return l1.FoldRequestClarification(stored)
}
