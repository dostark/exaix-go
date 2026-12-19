package l0

import (
	"errors"
	"fmt"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
	"github.com/dostark/exaix-go/internal/verified/lifecycle/LifecycleImpl"
	"github.com/dostark/exaix-go/internal/verified/lifecycle/LifecycleModel"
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

func dafnyRunState(state leaf.RunState) (LifecycleModel.RunState, bool) {
	switch state {
	case leaf.RunStateQueued:
		return LifecycleModel.Companion_RunState_.Create_Queued_(), true
	case leaf.RunStatePlanning:
		return LifecycleModel.Companion_RunState_.Create_Planning_(), true
	case leaf.RunStateAwaitingPlanApproval:
		return LifecycleModel.Companion_RunState_.Create_AwaitingPlanApproval_(), true
	case leaf.RunStateExecuting:
		return LifecycleModel.Companion_RunState_.Create_Executing_(), true
	case leaf.RunStateVerifying:
		return LifecycleModel.Companion_RunState_.Create_Verifying_(), true
	case leaf.RunStateAwaitingIntegrationApproval:
		return LifecycleModel.Companion_RunState_.Create_AwaitingIntegrationApproval_(), true
	case leaf.RunStateIntegrating:
		return LifecycleModel.Companion_RunState_.Create_Integrating_(), true
	case leaf.RunStateIntegrated:
		return LifecycleModel.Companion_RunState_.Create_Integrated_(), true
	case leaf.RunStateParked:
		return LifecycleModel.Companion_RunState_.Create_Parked_(), true
	case leaf.RunStateEscalated:
		return LifecycleModel.Companion_RunState_.Create_Escalated_(), true
	case leaf.RunStateFailed:
		return LifecycleModel.Companion_RunState_.Create_Failed_(), true
	case leaf.RunStateCancelled:
		return LifecycleModel.Companion_RunState_.Create_Cancelled_(), true
	case leaf.RunStateCompleted:
		return LifecycleModel.Companion_RunState_.Create_Completed_(), true
	}
	return LifecycleModel.RunState{}, false
}

func goRunState(state LifecycleModel.RunState) (leaf.RunState, bool) {
	switch {
	case state.Is_Queued():
		return leaf.RunStateQueued, true
	case state.Is_Planning():
		return leaf.RunStatePlanning, true
	case state.Is_AwaitingPlanApproval():
		return leaf.RunStateAwaitingPlanApproval, true
	case state.Is_Executing():
		return leaf.RunStateExecuting, true
	case state.Is_Verifying():
		return leaf.RunStateVerifying, true
	case state.Is_AwaitingIntegrationApproval():
		return leaf.RunStateAwaitingIntegrationApproval, true
	case state.Is_Integrating():
		return leaf.RunStateIntegrating, true
	case state.Is_Integrated():
		return leaf.RunStateIntegrated, true
	case state.Is_Parked():
		return leaf.RunStateParked, true
	case state.Is_Escalated():
		return leaf.RunStateEscalated, true
	case state.Is_Failed():
		return leaf.RunStateFailed, true
	case state.Is_Cancelled():
		return leaf.RunStateCancelled, true
	case state.Is_Completed():
		return leaf.RunStateCompleted, true
	}
	return "", false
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
	dafnyRunID, err := dafnyText("run ID", string(runID))
	if err != nil {
		return runTip{}, err
	}
	encoded := make([]any, 0, len(events))
	var unknown leaf.RunState
	unknownFound := false
	var lastEvent schemas.FactoryEvent
	for _, event := range events {
		if event.Type != schemas.FactoryEventRunStateChanged || event.RecordID != string(runID) {
			continue
		}
		if !event.RunState.IsSet() {
			encoded = append(encoded, LifecycleModel.Companion_Event_.Create_StateChanged_(
				dafnyRunID, LifecycleModel.Companion_OptState_.Create_Absent_(),
			))
			lastEvent = event
			continue
		}
		next := event.RunState.Value
		dafnyNext, ok := dafnyRunState(next)
		if !ok {
			unknown = next
			unknownFound = true
			break
		}
		encoded = append(encoded, LifecycleModel.Companion_Event_.Create_StateChanged_(
			dafnyRunID, LifecycleModel.Companion_OptState_.Create_Present_(dafnyNext),
		))
		lastEvent = event
	}
	result := LifecycleImpl.Companion_Default___.FoldRun(dafnyRunID, _dafny.SeqOf(encoded...))
	state, err := decodeRunFoldResult(result, runID)
	if err != nil {
		return runTip{}, err
	}
	if unknownFound {
		return runTip{}, &RunTransitionError{From: state, To: unknown}
	}
	tip := runTip{state: state}
	if len(encoded) == 0 {
		return tip, nil
	}
	prefix := LifecycleImpl.Companion_Default___.FoldRun(dafnyRunID, _dafny.SeqOf(encoded[:len(encoded)-1]...))
	from, err := decodeRunFoldResult(prefix, runID)
	if err != nil {
		return runTip{}, err
	}
	tip.from = from
	tip.event = lastEvent
	return tip, nil
}

func decodeRunFoldResult(result LifecycleModel.FoldResult, runID leaf.RunID) (leaf.RunState, error) {
	switch {
	case result.Is_FoldOk():
		state, ok := goRunState(result.Dtor_state())
		if !ok {
			return "", invalidInput("unexpected run state representation")
		}
		return state, nil
	case result.Is_FoldInvalidState():
		return "", invalidInput("run state event of run %q has no state", runID)
	case result.Is_FoldIllegalMove():
		from, fromOK := goRunState(result.Dtor_from())
		to, toOK := goRunState(result.Dtor_to())
		if !fromOK || !toOK {
			return "", invalidInput("unexpected run state representation")
		}
		return "", &RunTransitionError{From: from, To: to}
	}
	return "", invalidInput("unexpected run state fold result")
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
	from, fromOK := dafnyRunState(current)
	to, toOK := dafnyRunState(target)
	if !fromOK || !toOK {
		return schemas.FactoryEvent{}, &RunTransitionError{From: current, To: target}
	}
	result := LifecycleImpl.Companion_Default___.CheckTransition(from, to)
	if !result.Is_TransitionLegal() {
		return schemas.FactoryEvent{}, &RunTransitionError{From: current, To: target}
	}
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: string(runID),
		ContentDigest: contentDigest, RunState: schemas.Set(target),
	}, nil
}
