package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyEnteredAt = "entered_at"
)

// RunTransition is one allowed move of the run state machine.
type RunTransition struct {
	From leaf.RunState
	To   leaf.RunState
}

// RunStateRecord is the persisted form of one run state entry. Only the orchestrator writes it.
type RunStateRecord struct {
	RunID     leaf.RunID
	State     leaf.RunState
	EnteredAt string
}

// RunStateTransitions lists the moves of the lifecycle diagram in the Factory design. It is data:
// the orchestrator of a later phase applies it, and nothing in this package enforces it.
func RunStateTransitions() []RunTransition {
	return []RunTransition{
		{leaf.RunStateQueued, leaf.RunStatePlanning},
		{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval},
		{leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting},
		{leaf.RunStateAwaitingPlanApproval, leaf.RunStateCancelled},
		{leaf.RunStateExecuting, leaf.RunStateVerifying},
		{leaf.RunStateExecuting, leaf.RunStateParked},
		{leaf.RunStateVerifying, leaf.RunStateExecuting},
		{leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval},
		{leaf.RunStateVerifying, leaf.RunStateParked},
		{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating},
		{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateExecuting},
		{leaf.RunStateIntegrating, leaf.RunStateIntegrated},
		{leaf.RunStateIntegrating, leaf.RunStateExecuting},
		{leaf.RunStateParked, leaf.RunStateExecuting},
		{leaf.RunStateParked, leaf.RunStateCancelled},
	}
}

// isTerminalRunState reports whether a run in state never leaves it.
func isTerminalRunState(state leaf.RunState) bool {
	return state == leaf.RunStateIntegrated || state == leaf.RunStateCancelled || state == leaf.RunStateFailed
}

// DecodeRunStateRecord decodes a persisted run state record under limits.
func DecodeRunStateRecord(raw []byte, limits Limits) (RunStateRecord, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return RunStateRecord{}, err
	}
	return decodeRunStateRecordValue(val, nil)
}

func decodeRunStateRecordValue(val Value, base Path) (RunStateRecord, error) {
	known := []string{keySchemaVersion, keyRunID, keyState, keyEnteredAt}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return RunStateRecord{}, &ValidationError{Issues: issues}
	}
	var out RunStateRecord
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.RunID, issues = requireEnum(kept, keyRunID, leaf.ParseRunID, base, issues)
	out.State, issues = requireEnum(kept, keyState, leaf.ParseRunState, base, issues)
	out.EnteredAt, issues = requireDateTime(kept, keyEnteredAt, base, issues)
	if len(issues) > 0 {
		return RunStateRecord{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
