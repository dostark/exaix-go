package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

// RunTransition is one allowed move of the run state machine.
type RunTransition struct {
	From leaf.RunState
	To   leaf.RunState
}

// RunStateTransitions lists the moves of the lifecycle diagram in the Factory design. It is data:
// the orchestrator of a later phase applies it, and nothing in this package enforces it. A run
// starts in the queued state. Each move is one run state changed event.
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
