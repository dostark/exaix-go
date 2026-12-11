package l1

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Action types of the request clarification rows. Each payload is a RequestClarificationRecord.
const (
	ActionRequestClarificationRequested = "request.clarification.requested"
	ActionRequestClarificationAnswered  = "request.clarification.answered"
	ActionRequestClarificationExhausted = "request.clarification.exhausted"
	ActionRequestQualityRejected        = "request.quality.rejected"
)

// RequestClarificationState outcomes of the latest held, rejected or exhausted revision.
const (
	ClarificationHeld      = "held"
	ClarificationRejected  = "rejected"
	ClarificationExhausted = "exhausted"
)

// ErrClarificationRecord refuses a stored clarification row that does not decode.
var ErrClarificationRecord = errors.New("request clarification row is malformed")

// RequestClarificationState is the intake state of one request, read inside a write transaction.
type RequestClarificationState struct {
	// Digest is the latest held, rejected or exhausted revision; empty when there is none.
	Digest leaf.Digest
	// Outcome is ClarificationHeld, ClarificationRejected, ClarificationExhausted or empty.
	Outcome string
	// Questions are the open questions when Outcome is ClarificationHeld.
	Questions []l0.ClarificationQuestion
	// Round is the round of the latest revision.
	Round int
	// AnsweredRounds counts the request.clarification.answered rows.
	AnsweredRounds int
}

// RequestClarificationRecord is the payload of every request clarification row.
type RequestClarificationRecord struct {
	RequestID  leaf.RequestID             `json:"request_id"`
	FileSHA256 leaf.Digest                `json:"file_sha256"`
	Round      int                        `json:"round"`
	Questions  []l0.ClarificationQuestion `json:"questions,omitempty"`
}

// ClarificationRow is one stored clarification row of a request, in journal order.
type ClarificationRow struct {
	ActionType string
	Payload    []byte
}

// FoldRequestClarification returns the state that the rows of one request give. The latest requested,
// rejected or exhausted row decides the outcome; answered rows only count rounds.
func FoldRequestClarification(rows []ClarificationRow) (RequestClarificationState, error) {
	var state RequestClarificationState
	for _, row := range rows {
		record, err := decodeClarificationRecord(row)
		if err != nil {
			return RequestClarificationState{}, err
		}
		switch row.ActionType {
		case ActionRequestClarificationAnswered:
			state.AnsweredRounds++
			continue
		case ActionRequestClarificationRequested:
			state.Outcome = ClarificationHeld
		case ActionRequestQualityRejected:
			state.Outcome = ClarificationRejected
		case ActionRequestClarificationExhausted:
			state.Outcome = ClarificationExhausted
		default:
			return RequestClarificationState{}, fmt.Errorf("%w: action %q", ErrClarificationRecord, row.ActionType)
		}
		state.Digest, state.Round, state.Questions = record.FileSHA256, record.Round, record.Questions
	}
	return state, nil
}

func decodeClarificationRecord(row ClarificationRow) (RequestClarificationRecord, error) {
	var record RequestClarificationRecord
	if err := json.Unmarshal(row.Payload, &record); err != nil {
		return RequestClarificationRecord{}, fmt.Errorf("%w: %w", ErrClarificationRecord, err)
	}
	if _, err := leaf.ParseRequestID(string(record.RequestID)); err != nil {
		return RequestClarificationRecord{}, fmt.Errorf("%w: %w", ErrClarificationRecord, err)
	}
	if _, err := leaf.ParseDigest(string(record.FileSHA256)); err != nil {
		return RequestClarificationRecord{}, fmt.Errorf("%w: %w", ErrClarificationRecord, err)
	}
	if record.Round < 1 {
		return RequestClarificationRecord{}, fmt.Errorf("%w: round %d", ErrClarificationRecord, record.Round)
	}
	if row.ActionType != ActionRequestClarificationRequested {
		return record, nil
	}
	if len(record.Questions) == 0 || len(record.Questions) > l0.MaxClarificationQuestions {
		return RequestClarificationRecord{}, fmt.Errorf("%w: %d questions", ErrClarificationRecord,
			len(record.Questions))
	}
	for _, question := range record.Questions {
		if question.ID == "" || question.Text == "" {
			return RequestClarificationRecord{}, fmt.Errorf("%w: empty question", ErrClarificationRecord)
		}
		if _, err := schemas.ParseRequestQualityIssueSeverity(string(question.Severity)); err != nil {
			return RequestClarificationRecord{}, fmt.Errorf("%w: %w", ErrClarificationRecord, err)
		}
	}
	return record, nil
}
