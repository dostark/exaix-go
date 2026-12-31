package l0

import (
	"errors"
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrIllegalRunTransition reports a run state move that the operation cannot make.
var ErrIllegalRunTransition = errors.New("illegal run state transition")

// ErrInvalidFactoryEventInput reports an argument or an event that has no valid form.
var ErrInvalidFactoryEventInput = errors.New("invalid Factory event input")

// RunTransitionError names a refused run state move.
type RunTransitionError struct {
	From leaf.RunState
	To   leaf.RunState
}

// Error names both states.
func (e *RunTransitionError) Error() string {
	return fmt.Sprintf("illegal run state transition %q to %q", e.From, e.To)
}

// Is makes errors.Is(err, ErrIllegalRunTransition) true.
func (*RunTransitionError) Is(target error) bool { return target == ErrIllegalRunTransition }

func invalidInput(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidFactoryEventInput, fmt.Sprintf(format, args...))
}

func validateEventArguments(runID leaf.RunID, contentDigest leaf.Digest) error {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return invalidInput("%v", err)
	}
	if _, err := leaf.ParseDigest(string(contentDigest)); err != nil {
		return invalidInput("content digest: %v", err)
	}
	return nil
}

func stateIn(target leaf.RunState, allowed ...leaf.RunState) bool {
	return slices.Contains(allowed, target)
}

func isLegalRunTransition(from, to leaf.RunState) bool {
	switch from {
	case leaf.RunStateQueued:
		return to == leaf.RunStatePlanning
	case leaf.RunStatePlanning:
		return stateIn(to, leaf.RunStateAwaitingPlanApproval, leaf.RunStateParked,
			leaf.RunStateFailed, leaf.RunStateCompleted)
	case leaf.RunStateAwaitingPlanApproval:
		return stateIn(to, leaf.RunStateExecuting, leaf.RunStateCancelled,
			leaf.RunStatePlanning, leaf.RunStateCompleted)
	case leaf.RunStateExecuting:
		return stateIn(to, leaf.RunStateVerifying, leaf.RunStateParked, leaf.RunStateFailed,
			leaf.RunStateHandover)
	case leaf.RunStateHandover:
		return stateIn(to, leaf.RunStateExecuting, leaf.RunStateParked)
	case leaf.RunStateVerifying:
		return stateIn(to, leaf.RunStateExecuting, leaf.RunStateAwaitingIntegrationApproval,
			leaf.RunStateParked)
	case leaf.RunStateAwaitingIntegrationApproval:
		return stateIn(to, leaf.RunStateIntegrating, leaf.RunStateExecuting, leaf.RunStateVerifying)
	case leaf.RunStateIntegrating:
		return stateIn(to, leaf.RunStateIntegrated, leaf.RunStateExecuting)
	case leaf.RunStateParked:
		return stateIn(to, leaf.RunStateExecuting, leaf.RunStateCancelled,
			leaf.RunStatePlanning, leaf.RunStateEscalated)
	default:
		return false
	}
}

// FoldRunState returns the state of a run after its run state changed events. A run starts in queued.
// Events of other runs and other event types are ignored. A move that the transition table does not list
// is an error, and so is any move after a terminal state.
func FoldRunState(runID leaf.RunID, events []schemas.FactoryEvent) (leaf.RunState, error) {
	tip, err := foldRunTip(runID, events)
	return tip.state, err
}

type runTip struct {
	state leaf.RunState
	from  leaf.RunState
	event schemas.FactoryEvent
}

// foldRunTip retains the origin and reference of the latest transition for this run.
func foldRunTip(runID leaf.RunID, events []schemas.FactoryEvent) (runTip, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return runTip{}, invalidInput("%v", err)
	}
	if err := checkUTF8("run ID", string(runID)); err != nil {
		return runTip{}, err
	}
	tip := runTip{state: leaf.RunStateQueued}
	for _, event := range events {
		if event.Type != schemas.FactoryEventRunStateChanged || event.RecordID != string(runID) {
			continue
		}
		if !event.RunState.IsSet() {
			return runTip{}, invalidInput("run state event of run %q has no state", runID)
		}
		next := event.RunState.Value
		if !isLegalRunTransition(tip.state, next) {
			return runTip{}, &RunTransitionError{From: tip.state, To: next}
		}
		tip.from = tip.state
		tip.state = next
		tip.event = event
	}
	return tip, nil
}

// TransitionRunState checks a move of the run to target against the transition table and returns the
// run state changed event that records it. The caller supplies the digest of the content file.
func TransitionRunState(
	runID leaf.RunID, contentDigest leaf.Digest, events []schemas.FactoryEvent, target leaf.RunState,
) (schemas.FactoryEvent, error) {
	if err := validateEventArguments(runID, contentDigest); err != nil {
		return schemas.FactoryEvent{}, err
	}
	current, err := FoldRunState(runID, events)
	if err != nil {
		return schemas.FactoryEvent{}, err
	}
	return transitionFrom(runID, contentDigest, current, target)
}

func transitionFrom(
	runID leaf.RunID, contentDigest leaf.Digest, current, target leaf.RunState,
) (schemas.FactoryEvent, error) {
	if !isLegalRunTransition(current, target) {
		return schemas.FactoryEvent{}, &RunTransitionError{From: current, To: target}
	}
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: string(runID),
		ContentDigest: contentDigest, RunState: schemas.Set(target),
	}, nil
}
