package l0

import (
	"errors"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const testRunID leaf.RunID = "run-1"

func allRunStates() []leaf.RunState {
	return []leaf.RunState{
		leaf.RunStateQueued, leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
		leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating,
		leaf.RunStateIntegrated, leaf.RunStateParked, leaf.RunStateEscalated, leaf.RunStateFailed,
		leaf.RunStateCancelled,
	}
}

func runStateEvent(runID leaf.RunID, state leaf.RunState) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: string(runID),
		ContentDigest: testDigest, RunState: schemas.Set(state),
	}
}

func eventsFor(runID leaf.RunID, states ...leaf.RunState) []schemas.FactoryEvent {
	events := make([]schemas.FactoryEvent, len(states))
	for i, state := range states {
		events[i] = runStateEvent(runID, state)
	}
	return events
}

// legalPathTo returns the shortest legal state path from queued to target, without queued itself.
func legalPathTo(target leaf.RunState) ([]leaf.RunState, bool) {
	if target == leaf.RunStateQueued {
		return nil, true
	}
	paths := map[leaf.RunState][]leaf.RunState{leaf.RunStateQueued: nil}
	queue := []leaf.RunState{leaf.RunStateQueued}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, move := range schemas.RunStateTransitions() {
			if move.From != current {
				continue
			}
			if _, seen := paths[move.To]; seen {
				continue
			}
			paths[move.To] = append(slices.Clone(paths[current]), move.To)
			queue = append(queue, move.To)
		}
	}
	path, ok := paths[target]
	return path, ok
}

func isLegalMove(from, to leaf.RunState) bool {
	return slices.Contains(schemas.RunStateTransitions(), schemas.RunTransition{From: from, To: to})
}

func TestRunStateFoldAcceptsEveryLegalTransition(t *testing.T) {
	for _, move := range schemas.RunStateTransitions() {
		path, ok := legalPathTo(move.From)
		if !ok {
			t.Fatalf("%s is not reachable from queued", move.From)
		}
		events := eventsFor(testRunID, path...)
		checkFoldState(t, events, move.From)
		event, err := TransitionRunState(testRunID, testDigest, events, move.To)
		if err != nil {
			t.Fatalf("%s -> %s: %v", move.From, move.To, err)
		}
		checkTransitionEvent(t, event, move.To)
		checkFoldState(t, append(events, event), move.To)
	}
}

func checkFoldState(t *testing.T, events []schemas.FactoryEvent, want leaf.RunState) {
	t.Helper()
	got, err := FoldRunState(testRunID, events)
	if err != nil || got != want {
		t.Fatalf("fold: got %s %v, want %s", got, err, want)
	}
}

func checkTransitionEvent(t *testing.T, event schemas.FactoryEvent, target leaf.RunState) {
	t.Helper()
	if event.Type != schemas.FactoryEventRunStateChanged || event.RecordID != string(testRunID) ||
		event.ContentDigest != testDigest || event.Version != 1 || event.RunState.Value != target {
		t.Fatalf("unexpected event %+v", event)
	}
	requireValidFactoryEvent(t, event)
}

func TestRunStateRejectsIllegalAndTerminalTransitions(t *testing.T) {
	for _, from := range allRunStates() {
		path, reachable := legalPathTo(from)
		if !reachable {
			continue
		}
		events := eventsFor(testRunID, path...)
		for _, to := range allRunStates() {
			_, err := TransitionRunState(testRunID, testDigest, events, to)
			if isLegalMove(from, to) != (err == nil) {
				t.Errorf("%s -> %s: got %v", from, to, err)
			}
			if err != nil && !errors.Is(err, ErrIllegalRunTransition) {
				t.Errorf("%s -> %s: got %v, want an illegal transition", from, to, err)
			}
		}
	}
	for _, terminal := range []leaf.RunState{leaf.RunStateIntegrated, leaf.RunStateCancelled} {
		path, _ := legalPathTo(terminal)
		events := eventsFor(testRunID, append(path, leaf.RunStateExecuting)...)
		if _, err := FoldRunState(testRunID, events); !errors.Is(err, ErrIllegalRunTransition) {
			t.Errorf("an event after %s: got %v", terminal, err)
		}
	}
}

func TestRunStateRejectsUnreachableEscalatedAndFailedInV1(t *testing.T) {
	for _, state := range []leaf.RunState{leaf.RunStateEscalated, leaf.RunStateFailed} {
		if _, reachable := legalPathTo(state); reachable {
			t.Fatalf("%s is reachable in the transition table", state)
		}
		for _, from := range allRunStates() {
			path, ok := legalPathTo(from)
			if !ok {
				continue
			}
			if _, err := TransitionRunState(testRunID, testDigest, eventsFor(testRunID, path...), state); err == nil {
				t.Errorf("%s -> %s was accepted", from, state)
			}
		}
		if _, err := FoldRunState(testRunID, eventsFor(testRunID, state)); err == nil {
			t.Errorf("a fold that starts with %s was accepted", state)
		}
	}
}

func TestRunStateFoldIgnoresOtherRunsAndEventTypes(t *testing.T) {
	events := slices.Concat(
		eventsFor("run-2", leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval),
		eventsFor(testRunID, leaf.RunStatePlanning),
		[]schemas.FactoryEvent{{
			Type: schemas.FactoryEventDecisionConsumed, RecordID: "dec-1", ContentDigest: testDigest,
		}},
	)
	got, err := FoldRunState(testRunID, events)
	if err != nil || got != leaf.RunStatePlanning {
		t.Fatalf("got %s %v", got, err)
	}
}

func TestRunStateRejectsMalformedEventsAndArguments(t *testing.T) {
	if _, err := FoldRunState(testRunID, []schemas.FactoryEvent{{
		Type: schemas.FactoryEventRunStateChanged, RecordID: string(testRunID), ContentDigest: testDigest,
	}}); err == nil {
		t.Error("a run state event without a state was accepted")
	}
	if _, err := FoldRunState("", nil); err == nil {
		t.Error("an empty run id was accepted")
	}
	if _, err := TransitionRunState(testRunID, "", nil, leaf.RunStatePlanning); err == nil {
		t.Error("an empty digest was accepted")
	}
	if _, err := TransitionRunState(testRunID, "not-a-digest", nil, leaf.RunStatePlanning); err == nil {
		t.Error("a malformed digest was accepted")
	}
	if got, err := FoldRunState(testRunID, nil); err != nil || got != leaf.RunStateQueued {
		t.Errorf("an empty journal: got %s %v", got, err)
	}
}

func FuzzRunStateEventFold(f *testing.F) {
	f.Add([]byte{1, 2, 3})
	f.Add([]byte{})
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7})
	states := allRunStates()
	f.Fuzz(func(t *testing.T, raw []byte) {
		sequence := make([]leaf.RunState, len(raw))
		for i, b := range raw {
			sequence[i] = states[int(b)%len(states)]
		}
		got, err := FoldRunState(testRunID, eventsFor(testRunID, sequence...))
		if err != nil {
			return
		}
		current := leaf.RunStateQueued
		for _, state := range sequence {
			if !isLegalMove(current, state) {
				t.Fatalf("fold accepted %s -> %s", current, state)
			}
			current = state
		}
		if got != current {
			t.Fatalf("got %s, want %s", got, current)
		}
	})
}
