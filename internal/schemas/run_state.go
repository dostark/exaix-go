package schemas

import (
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

// RunTransition is one allowed move of the run state machine.
type RunTransition struct {
	From leaf.RunState
	To   leaf.RunState
}

// RunStateTransitions lists the structurally valid Factory lifecycle moves.
// A run starts in the queued state. Each move is one run state changed event.
// The caller checks the authority required for the move before it records the event.
func RunStateTransitions() []RunTransition {
	return []RunTransition{
		{leaf.RunStateQueued, leaf.RunStatePlanning},
		{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval},
		{leaf.RunStatePlanning, leaf.RunStateParked},
		{leaf.RunStatePlanning, leaf.RunStateFailed},
		{leaf.RunStatePlanning, leaf.RunStateCompleted},
		{leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting},
		{leaf.RunStateAwaitingPlanApproval, leaf.RunStateCancelled},
		{leaf.RunStateAwaitingPlanApproval, leaf.RunStatePlanning},
		{leaf.RunStateAwaitingPlanApproval, leaf.RunStateCompleted},
		{leaf.RunStateExecuting, leaf.RunStateVerifying},
		{leaf.RunStateExecuting, leaf.RunStateParked},
		{leaf.RunStateExecuting, leaf.RunStateFailed},
		{leaf.RunStateVerifying, leaf.RunStateExecuting},
		{leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval},
		{leaf.RunStateVerifying, leaf.RunStateParked},
		{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating},
		{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateExecuting},
		{leaf.RunStateIntegrating, leaf.RunStateIntegrated},
		{leaf.RunStateIntegrating, leaf.RunStateExecuting},
		{leaf.RunStateParked, leaf.RunStateExecuting},
		{leaf.RunStateParked, leaf.RunStateCancelled},
		{leaf.RunStateParked, leaf.RunStatePlanning},
		{leaf.RunStateParked, leaf.RunStateEscalated},
	}
}

// TerminalRunStates returns the Factory run states with no outgoing move.
func TerminalRunStates() []leaf.RunState {
	hasOutgoing := make(map[leaf.RunState]bool)
	for _, move := range RunStateTransitions() {
		hasOutgoing[move.From] = true
	}
	return slices.DeleteFunc(leaf.RunStates(), func(state leaf.RunState) bool {
		return hasOutgoing[state]
	})
}

// ApprovalGrantTransition is one allowed move of the approval grant state machine.
type ApprovalGrantTransition struct {
	From leaf.ApprovalGrantState
	To   leaf.ApprovalGrantState
}

// ApprovalGrantStateTransitions lists the allowed moves for an approval grant as data. A grant
// becomes consumed only after approval, and terminal states have no outgoing moves.
func ApprovalGrantStateTransitions() []ApprovalGrantTransition {
	return []ApprovalGrantTransition{
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantApproved},
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantRevoked},
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantExpired},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantConsumed},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantRevoked},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantExpired},
	}
}

// EffectTransition is one allowed move of the effect status state machine, tagged with its event.
type EffectTransition struct {
	From  leaf.EffectStatus
	To    leaf.EffectStatus
	Event FactoryEventType
}

// EffectStatusTransitions lists the allowed moves for an effect as data. An effect with an unknown
// outcome leaves that state only through reconciliation.
func EffectStatusTransitions() []EffectTransition {
	return []EffectTransition{
		{leaf.EffectStatusIntended, leaf.EffectStatusSucceeded, FactoryEventEffectFinished},
		{leaf.EffectStatusIntended, leaf.EffectStatusFailed, FactoryEventEffectFinished},
		{leaf.EffectStatusIntended, leaf.EffectStatusOutcomeUnknown, FactoryEventEffectOutcomeUnknown},
		{leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusSucceeded, FactoryEventEffectReconciled},
		{leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusFailed, FactoryEventEffectReconciled},
	}
}
