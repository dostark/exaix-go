package l0

import (
	"errors"
	"fmt"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestRunStateRefusesInvalidUTF8(t *testing.T) {
	t.Parallel()
	invalidRunID := leaf.RunID(string([]byte{'r', 'u', 'n', '-', 0xff}))
	wantInvalid := fmt.Sprintf("%s: invalid run ID %q", ErrInvalidFactoryEventInput, string(invalidRunID))
	if _, err := FoldRunState(invalidRunID, nil); !errors.Is(err, ErrInvalidFactoryEventInput) ||
		err.Error() != wantInvalid {
		t.Fatalf("invalid UTF-8 run ID error = %v, want %q", err, wantInvalid)
	}
	other := leaf.RunID(string([]byte{'o', 't', 'h', 'e', 'r', '-', 0xff}))
	events := []schemas.FactoryEvent{
		{
			Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: string(other),
			ContentDigest: testDigest, RunID: schemas.Set(other),
		},
		runStateEvent(testRunID, leaf.RunStatePlanning),
	}
	got, err := FoldRunState(testRunID, events)
	if err != nil || got != leaf.RunStatePlanning {
		t.Fatalf("ignored invalid other-run event fold = %s, %v", got, err)
	}
}

func TestRunStateRefusesUnknownState(t *testing.T) {
	t.Parallel()
	t.Run("missing target state", testRunStateMissingState)
	t.Run("missing target state after legal prefix", testRunStateMissingStateAfterPrefix)
	t.Run("unknown event state", testRunStateUnknownEventState)
	t.Run("unknown target and error order", testRunStateUnknownTargetOrder)
	t.Run("other-run missing and unknown states ignored", testRunStateUnknownOtherRun)
}

func testRunStateMissingState(t *testing.T) {
	t.Helper()
	t.Parallel()
	missing := []schemas.FactoryEvent{{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: string(testRunID),
		ContentDigest: testDigest,
	}}
	_, err := FoldRunState(testRunID, missing)
	wantMissing := fmt.Sprintf("%s: run state event of run %q has no state", ErrInvalidFactoryEventInput, testRunID)
	if !errors.Is(err, ErrInvalidFactoryEventInput) || err.Error() != wantMissing {
		t.Fatalf("missing state error = %v, want %q", err, wantMissing)
	}
}

func testRunStateMissingStateAfterPrefix(t *testing.T) {
	t.Helper()
	t.Parallel()
	missing := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: string(testRunID),
		ContentDigest: testDigest,
	}
	_, err := FoldRunState(testRunID, append(eventsFor(testRunID, leaf.RunStatePlanning), missing))
	wantMissing := fmt.Sprintf("%s: run state event of run %q has no state", ErrInvalidFactoryEventInput, testRunID)
	if !errors.Is(err, ErrInvalidFactoryEventInput) || err.Error() != wantMissing {
		t.Fatalf("missing state after legal prefix error = %v, want %q", err, wantMissing)
	}
}

func testRunStateUnknownEventState(t *testing.T) {
	t.Helper()
	t.Parallel()
	unknown := leaf.RunState("vanished")
	events := append(eventsFor(testRunID, leaf.RunStatePlanning), runStateEvent(testRunID, unknown))
	_, err := FoldRunState(testRunID, events)
	var moveErr *RunTransitionError
	if !errors.As(err, &moveErr) || moveErr.From != leaf.RunStatePlanning || moveErr.To != unknown ||
		!errors.Is(err, ErrIllegalRunTransition) ||
		err.Error() != `illegal run state transition "planning" to "vanished"` {
		t.Fatalf("unknown state error = %#v, %v", moveErr, err)
	}
}

func testRunStateUnknownTargetOrder(t *testing.T) {
	t.Helper()
	t.Parallel()
	unknown := leaf.RunState("vanished")
	var moveErr *RunTransitionError
	if _, transErr := TransitionRunState(testRunID, testDigest, nil, unknown); !errors.As(
		transErr, &moveErr,
	) || moveErr.From != leaf.RunStateQueued || moveErr.To != unknown ||
		!errors.Is(transErr, ErrIllegalRunTransition) {
		t.Fatalf("unknown target error = %#v, %v", moveErr, transErr)
	}
	illegal := runStateEvent(testRunID, leaf.RunStateExecuting)
	_, err := TransitionRunState(testRunID, testDigest, []schemas.FactoryEvent{illegal}, unknown)
	if !errors.As(err, &moveErr) || moveErr.From != leaf.RunStateQueued || moveErr.To != leaf.RunStateExecuting {
		t.Fatalf("fold error before target error = %#v, %v", moveErr, err)
	}
	missing := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: string(testRunID),
		ContentDigest: testDigest,
	}
	_, err = FoldRunState(testRunID, []schemas.FactoryEvent{missing, runStateEvent(testRunID, unknown)})
	if !errors.Is(err, ErrInvalidFactoryEventInput) {
		t.Fatalf("earlier missing state must win: %v", err)
	}
	events := []schemas.FactoryEvent{illegal, runStateEvent(testRunID, unknown)}
	if _, err := FoldRunState(testRunID, events); !errors.As(err, &moveErr) ||
		moveErr.From != leaf.RunStateQueued || moveErr.To != leaf.RunStateExecuting {
		t.Fatalf("earlier illegal move must win: %#v, %v", moveErr, err)
	}
}

func testRunStateUnknownOtherRun(t *testing.T) {
	t.Helper()
	t.Parallel()
	unknown := leaf.RunState("vanished")
	otherMissing := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: "run-2", ContentDigest: testDigest,
	}
	otherUnknown := runStateEvent("run-2", unknown)
	got, err := FoldRunState(testRunID, []schemas.FactoryEvent{
		otherMissing, otherUnknown, runStateEvent(testRunID, leaf.RunStatePlanning),
	})
	if err != nil || got != leaf.RunStatePlanning {
		t.Fatalf("ignored other-run missing/unknown events = %s, %v", got, err)
	}
}

func TestRunStateTransitionReturnsBoundEvent(t *testing.T) {
	t.Parallel()
	event, err := TransitionRunState(testRunID, testDigest, nil, leaf.RunStatePlanning)
	if err != nil {
		t.Fatalf("legal transition: %v", err)
	}
	if event.Version != 1 || event.Type != schemas.FactoryEventRunStateChanged ||
		event.RecordID != string(testRunID) || event.ContentDigest != testDigest ||
		event.RunState != schemas.Set(leaf.RunStatePlanning) {
		t.Fatalf("bound event = %+v", event)
	}
}
