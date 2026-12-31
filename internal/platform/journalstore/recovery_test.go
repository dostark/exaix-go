package journalstore

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestNonTerminalRunsSelectsSortedRunIDs(t *testing.T) {
	store := createdJournal(t)
	executing := []leaf.RunState{
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
	}
	verifying := append(slices.Clone(executing), leaf.RunStateVerifying)
	awaitingIntegration := append(slices.Clone(verifying), leaf.RunStateAwaitingIntegrationApproval)
	integrating := append(slices.Clone(awaitingIntegration), leaf.RunStateIntegrating)
	integrated := append(slices.Clone(integrating), leaf.RunStateIntegrated)
	sequences := map[string][]leaf.RunState{
		"a-planning":       {leaf.RunStatePlanning},
		"b-awaiting":       {leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval},
		"c-executing":      executing,
		"d-handover":       append(slices.Clone(executing), leaf.RunStateHandover),
		"e-verifying":      verifying,
		"f-integration":    awaitingIntegration,
		"g-integrating":    integrating,
		"h-parked":         {leaf.RunStatePlanning, leaf.RunStateParked},
		"z-integrated":     integrated,
		"y-completed":      {leaf.RunStatePlanning, leaf.RunStateCompleted},
		"x-cancelled":      {leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateCancelled},
		"w-escalated":      {leaf.RunStatePlanning, leaf.RunStateParked, leaf.RunStateEscalated},
		"v-failed":         {leaf.RunStatePlanning, leaf.RunStateFailed},
		"u-awaiting-plan":  {leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval},
		"t-awaiting-plan2": {leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval},
	}
	for runID, states := range sequences {
		appendRunStateEvents(t, store, runID, states...)
	}
	got, err := store.NonTerminalRuns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []leaf.RunID{
		"a-planning", "b-awaiting", "c-executing", "d-handover", "e-verifying",
		"f-integration", "g-integrating", "h-parked", "t-awaiting-plan2", "u-awaiting-plan",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("NonTerminalRuns = %v, want %v", got, want)
	}
	corrupt := createdJournal(t)
	insertRawJournalRow(t, corrupt, "bad-state", "run-bad", string(schemas.FactoryEventRunStateChanged), "{")
	if _, err = corrupt.NonTerminalRuns(t.Context()); KindOf(err) != StoreNotJournal {
		t.Fatalf("corrupt state error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
	illegal := createdJournal(t)
	appendRunStateEvents(t, illegal, "run-illegal", leaf.RunStatePlanning, leaf.RunStatePlanning)
	if _, err = illegal.NonTerminalRuns(t.Context()); err == nil {
		t.Fatal("illegal move was accepted")
	}
}

func TestPlanRevisedByRunReadsLatestStrictRow(t *testing.T) {
	store := createdJournal(t)
	first := l1.PlanRevisedState{
		RunID: "run-1", RequestID: "request-1", ReplayRequestID: "replay-1",
		PlanDigest: testApprovalDigestA, PlanRevision: 1, RevisedBy: "uid:1000",
		RevisedAt: "2026-12-20T10:00:00.000Z", Feedback: "first feedback",
	}
	second := first
	second.PlanRevision = 2
	second.PlanDigest = testApprovalDigestB
	second.Feedback = "second feedback"
	other := first
	other.RunID = "run-2"
	appendDecisionRow(t, store, "revised-1", daemon.EventPlanRevised, first)
	appendDecisionRow(t, store, "revised-2", daemon.EventPlanRevised, second)
	appendDecisionRow(t, store, "revised-other", daemon.EventPlanRevised, other)
	got, found, err := store.PlanRevisedByRun(t.Context(), "run-1")
	if err != nil || !found || got != second {
		t.Fatalf("PlanRevisedByRun = %+v, found=%t, err=%v; want %+v", got, found, err, second)
	}
	if _, found, err = store.PlanRevisedByRun(t.Context(), "run-absent"); err != nil || found {
		t.Fatalf("absent PlanRevisedByRun found=%t err=%v; want false nil", found, err)
	}
	corrupt := createdJournal(t)
	insertRawJournalRow(t, corrupt, "bad-revised", "run-1", daemon.EventPlanRevised, "{")
	if _, _, err = corrupt.PlanRevisedByRun(t.Context(), "run-1"); KindOf(err) != StoreNotJournal {
		t.Fatalf("corrupt revised error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
	mismatch := createdJournal(t)
	payload, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	input := appendInput("mismatch-revised", "run-2")
	input.ActionType = daemon.EventPlanRevised
	input.Payload = payload
	input.Timestamp = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if _, err = mismatch.AppendInputs(t.Context(), []l1.JournalInput{input}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = mismatch.PlanRevisedByRun(t.Context(), "run-2"); KindOf(err) != StoreNotJournal {
		t.Fatalf("mismatched run error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
}

//nolint:gocyclo // The test checks latest, history, request replay, tx replay and corrupt-row refusals.
func TestRunTreeReverifiedByRunAndRequestReadLatestStrictRow(t *testing.T) {
	store := createdJournal(t)
	first := l1.RunTreeReverifiedState{
		RunID: "run-1", RequestID: "reverify-1", BaseSHA: testApprovalDigestA,
		PreviousTreeHash: testApprovalDigestB, NewTreeHash: testApprovalDigestA,
		ReverifiedBy: "uid:1000", ReverifiedAt: "2026-12-20T10:00:00.000Z",
	}
	second := first
	second.RequestID = "reverify-2"
	second.PreviousTreeHash = testApprovalDigestA
	second.NewTreeHash = strings.Repeat("c", 64)
	other := first
	other.RunID = "run-2"
	other.RequestID = "reverify-other"
	appendDecisionRow(t, store, "reverified-1", daemon.EventRunTreeReverified, first)
	appendDecisionRow(t, store, "reverified-2", daemon.EventRunTreeReverified, second)
	appendDecisionRow(t, store, "reverified-other", daemon.EventRunTreeReverified, other)
	got, found, err := store.RunTreeReverifiedByRun(t.Context(), "run-1")
	if err != nil || !found || got != second {
		t.Fatalf("RunTreeReverifiedByRun = %+v, found=%t, err=%v; want %+v", got, found, err, second)
	}
	if _, found, err = store.RunTreeReverifiedByRun(t.Context(), "run-absent"); err != nil || found {
		t.Fatalf("absent RunTreeReverifiedByRun found=%t err=%v; want false nil", found, err)
	}
	if got, found, err = store.RunTreeReverifiedByRequestID(t.Context(), "reverify-1"); err != nil ||
		!found || got != first {
		t.Fatalf("RunTreeReverifiedByRequestID = %+v, found=%t, err=%v; want %+v", got, found, err, first)
	}
	history, err := store.RunTreeReverifiedHistoryByRun(t.Context(), "run-1")
	if err != nil || !slices.Equal(history, []l1.RunTreeReverifiedState{first, second}) {
		t.Fatalf("RunTreeReverifiedHistoryByRun = %+v, err=%v; want [first second]", history, err)
	}
	var inTx l1.RunTreeReverifiedState
	var txFound bool
	if _, err = store.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		reader, ok := tx.(interface {
			RunTreeReverifiedByRequestID(string) (l1.RunTreeReverifiedState, bool, error)
		})
		if !ok {
			return errors.New("write transaction lacks run tree reverified lookup")
		}
		var readErr error
		inTx, txFound, readErr = reader.RunTreeReverifiedByRequestID("reverify-2")
		return readErr
	}); err != nil || !txFound || inTx != second {
		t.Fatalf("tx RunTreeReverifiedByRequestID = %+v, found=%t, err=%v; want %+v",
			inTx, txFound, err, second)
	}
	corrupt := createdJournal(t)
	insertRawJournalRow(t, corrupt, "bad-reverified", "run-1",
		daemon.EventRunTreeReverified, `{"run_id":"run-1"}`)
	if _, _, err = corrupt.RunTreeReverifiedByRun(t.Context(), "run-1"); KindOf(err) != StoreNotJournal {
		t.Fatalf("corrupt reverified error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
}

func TestRunTreeReverifiedHistoryByRunInsideTx(t *testing.T) {
	store := createdJournal(t)
	first := l1.RunTreeReverifiedState{
		RunID: "run-1", RequestID: "reverify-1", BaseSHA: testApprovalDigestA,
		PreviousTreeHash: testApprovalDigestB, NewTreeHash: testApprovalDigestA,
		ReverifiedBy: "uid:1000", ReverifiedAt: "2026-12-20T10:00:00.000Z",
	}
	second := first
	second.RequestID = "reverify-2"
	second.PreviousTreeHash = testApprovalDigestA
	second.NewTreeHash = strings.Repeat("c", 64)
	other := first
	other.RunID = "run-2"
	other.RequestID = "reverify-other"
	appendDecisionRow(t, store, "reverified-hist-1", daemon.EventRunTreeReverified, first)
	appendDecisionRow(t, store, "reverified-hist-2", daemon.EventRunTreeReverified, second)
	appendDecisionRow(t, store, "reverified-hist-other", daemon.EventRunTreeReverified, other)
	var history []l1.RunTreeReverifiedState
	if _, err := store.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		reader, ok := tx.(interface {
			RunTreeReverifiedHistoryByRun(leaf.RunID) ([]l1.RunTreeReverifiedState, error)
		})
		if !ok {
			return errors.New("write transaction lacks run tree reverified history")
		}
		var readErr error
		history, readErr = reader.RunTreeReverifiedHistoryByRun("run-1")
		return readErr
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(history, []l1.RunTreeReverifiedState{first, second}) {
		t.Fatalf("tx RunTreeReverifiedHistoryByRun = %+v, want [first second]", history)
	}
}

func TestPlanRevisionCommittedAtReadsLatestTimestamp(t *testing.T) {
	store := createdJournal(t)
	stamp := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	appendDecisionRow(t, store, "plan-1", daemon.EventPlanCreated, l1.PlanRevisionState{
		RunID: "run-1", PlanDigest: testApprovalDigestA, PlanRevision: 1,
	})
	got, err := store.PlanRevisionCommittedAt(t.Context(), "run-1")
	if err != nil || !got.Equal(stamp) {
		t.Fatalf("PlanRevisionCommittedAt = %v, %v; want %v", got, err, stamp)
	}
	if _, err = store.PlanRevisionCommittedAt(t.Context(), "run-absent"); KindOf(err) != StoreNotJournal {
		t.Fatalf("absent timestamp error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
	corrupt := createdJournal(t)
	insertRawJournalRow(t, corrupt, "bad-plan-time", "run-1", daemon.EventPlanCreated, "{")
	if _, err = corrupt.PlanRevisionCommittedAt(t.Context(), "run-1"); KindOf(err) != StoreNotJournal {
		t.Fatalf("corrupt plan time error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
}
