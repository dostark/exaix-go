package l0

import (
	"errors"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const testRunID leaf.RunID = "run-1"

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

type runStateTransition struct {
	From leaf.RunState
	To   leaf.RunState
}

func expectedRunStateTransitions() []runStateTransition {
	return []runStateTransition{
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
		{leaf.RunStateExecuting, leaf.RunStateHandover},
		{leaf.RunStateHandover, leaf.RunStateExecuting},
		{leaf.RunStateHandover, leaf.RunStateParked},
		{leaf.RunStateVerifying, leaf.RunStateExecuting},
		{leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval},
		{leaf.RunStateVerifying, leaf.RunStateParked},
		{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating},
		{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateExecuting},
		{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateVerifying},
		{leaf.RunStateIntegrating, leaf.RunStateIntegrated},
		{leaf.RunStateIntegrating, leaf.RunStateExecuting},
		{leaf.RunStateParked, leaf.RunStateExecuting},
		{leaf.RunStateParked, leaf.RunStateCancelled},
		{leaf.RunStateParked, leaf.RunStatePlanning},
		{leaf.RunStateParked, leaf.RunStateEscalated},
	}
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
		for _, move := range expectedRunStateTransitions() {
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
	return slices.Contains(expectedRunStateTransitions(), runStateTransition{From: from, To: to})
}

func TestRunStateFoldAcceptsEveryLegalTransition(t *testing.T) {
	for _, move := range expectedRunStateTransitions() {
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
	for _, from := range leaf.RunStates() {
		path, reachable := legalPathTo(from)
		if !reachable {
			continue
		}
		events := eventsFor(testRunID, path...)
		for _, to := range leaf.RunStates() {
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

func TestNewTerminalStatesRequireLegalPredecessors(t *testing.T) {
	for _, tc := range []struct {
		terminal leaf.RunState
		from     []leaf.RunState
	}{
		{leaf.RunStateCompleted, []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}},
		{leaf.RunStateEscalated, []leaf.RunState{leaf.RunStateParked}},
		{leaf.RunStateFailed, []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateExecuting}},
	} {
		t.Run(string(tc.terminal), func(t *testing.T) {
			checkTerminalPredecessors(t, tc.terminal, tc.from)
			path, ok := legalPathTo(tc.terminal)
			if !ok {
				t.Fatalf("%s must be reachable", tc.terminal)
			}
			for _, next := range leaf.RunStates() {
				events := append(eventsFor(testRunID, path...), runStateEvent(testRunID, next))
				if _, err := FoldRunState(testRunID, events); !errors.Is(err, ErrIllegalRunTransition) {
					t.Errorf("fold accepted %s -> %s: %v", tc.terminal, next, err)
				}
			}
		})
	}
}

func checkTerminalPredecessors(t *testing.T, terminal leaf.RunState, allowed []leaf.RunState) {
	t.Helper()
	for _, from := range leaf.RunStates() {
		path, ok := legalPathTo(from)
		if !ok {
			continue
		}
		events := eventsFor(testRunID, path...)
		event, err := TransitionRunState(testRunID, testDigest, events, terminal)
		if slices.Contains(allowed, from) {
			if err != nil {
				t.Errorf("%s -> %s: %v", from, terminal, err)
				continue
			}
			checkTransitionEvent(t, event, terminal)
			checkFoldState(t, append(events, event), terminal)
		} else if !errors.Is(err, ErrIllegalRunTransition) {
			t.Errorf("transition accepted %s -> %s: %v", from, terminal, err)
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
	states := leaf.RunStates()
	addRunStateFoldSeeds(f, states)
	f.Fuzz(func(t *testing.T, raw []byte) {
		sequence := make([]leaf.RunState, len(raw))
		for i, b := range raw {
			sequence[i] = states[int(b)%len(states)]
		}
		got, err := FoldRunState(testRunID, eventsFor(testRunID, sequence...))
		current := leaf.RunStateQueued
		for _, state := range sequence {
			if !isLegalMove(current, state) {
				if !errors.Is(err, ErrIllegalRunTransition) {
					t.Fatalf("fold accepted %s -> %s: %v", current, state, err)
				}
				return
			}
			current = state
		}
		if err != nil || got != current {
			t.Fatalf("got %s %v, want %s", got, err, current)
		}
	})
}

func addRunStateFoldSeeds(f *testing.F, states []leaf.RunState) {
	f.Helper()

	f.Add([]byte{1, 2, 3})
	f.Add([]byte{})
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7})
	for _, sequence := range [][]leaf.RunState{
		{leaf.RunStatePlanning, leaf.RunStateParked},
		{leaf.RunStatePlanning, leaf.RunStateCompleted},
		{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStatePlanning},
		{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateCompleted},
		{leaf.RunStatePlanning, leaf.RunStateParked, leaf.RunStatePlanning},
		{leaf.RunStatePlanning, leaf.RunStateParked, leaf.RunStateEscalated},
		{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting, leaf.RunStateFailed},
	} {
		raw := make([]byte, len(sequence))
		for i, state := range sequence {
			raw[i] = byte(slices.Index(states, state))
		}
		f.Add(raw)
	}
}
