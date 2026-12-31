package l1

import (
	"context"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const maxRunTreeReverifiedRowBytes = 2048

// RunTreeReverifiedState is the strict payload of one run.tree_reverified journal row.
type RunTreeReverifiedState struct {
	RunID            leaf.RunID     `json:"run_id"`
	RequestID        string         `json:"request_id"`
	BaseSHA          string         `json:"base_sha"`
	PreviousTreeHash string         `json:"previous_tree_hash"`
	NewTreeHash      string         `json:"new_tree_hash"`
	ReverifiedBy     leaf.SubjectID `json:"reverified_by"`
	ReverifiedAt     string         `json:"reverified_at"`
}

// DecodeRunTreeReverifiedState decodes one run.tree_reverified payload under strict keys.
func DecodeRunTreeReverifiedState(raw []byte, limits schemas.Limits) (RunTreeReverifiedState, error) {
	if len(raw) > maxRunTreeReverifiedRowBytes {
		return RunTreeReverifiedState{}, invalidDecodedField("run.tree_reverified")
	}
	var state RunTreeReverifiedState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return RunTreeReverifiedState{}, err
	}
	if _, err := leaf.ParseRunID(string(state.RunID)); err != nil {
		return RunTreeReverifiedState{}, invalidDecodedField("run_id")
	}
	if _, err := leaf.ParseRequestID(state.RequestID); err != nil {
		return RunTreeReverifiedState{}, invalidDecodedField("request_id")
	}
	if !validReverifyHash(state.BaseSHA, true) {
		return RunTreeReverifiedState{}, invalidDecodedField("base_sha")
	}
	if !validReverifyHash(state.PreviousTreeHash, false) || !validReverifyHash(state.NewTreeHash, false) {
		return RunTreeReverifiedState{}, invalidDecodedField("tree_hash")
	}
	if state.PreviousTreeHash == state.NewTreeHash {
		return RunTreeReverifiedState{}, invalidDecodedField("tree_hash")
	}
	if _, err := leaf.ParseSubjectID(string(state.ReverifiedBy)); err != nil {
		return RunTreeReverifiedState{}, invalidDecodedField("reverified_by")
	}
	if !validPlanApprovalTimestamp(state.ReverifiedAt) {
		return RunTreeReverifiedState{}, invalidDecodedField("reverified_at")
	}
	return state, nil
}

func validReverifyHash(raw string, allowZero bool) bool {
	if len(raw) != 40 && len(raw) != 64 {
		return false
	}
	zero := strings.Repeat("0", len(raw))
	if raw == zero && !allowZero {
		return false
	}
	for index := range len(raw) {
		c := raw[index]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// RunTreeReverifiedReader reads one committed run.tree_reverified row by its replay request ID.
type RunTreeReverifiedReader interface {
	RunTreeReverifiedByRequestID(ctx context.Context, requestID string) (RunTreeReverifiedState, bool, error)
}

// RunTreeReverifiedRunReader reads the committed run.tree_reverified rows of one run.
type RunTreeReverifiedRunReader interface {
	RunTreeReverifiedByRun(ctx context.Context, runID leaf.RunID) (RunTreeReverifiedState, bool, error)
	// RunTreeReverifiedHistoryByRun returns the rows of one run in commit order.
	RunTreeReverifiedHistoryByRun(ctx context.Context, runID leaf.RunID) ([]RunTreeReverifiedState, error)
}
