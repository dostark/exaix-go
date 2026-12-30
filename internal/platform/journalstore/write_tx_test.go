package journalstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testPlanApprovedAction = "plan.approved"
	testApprovalDigestA    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testApprovalDigestB    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testApprovalBaseRev    = "0123456789abcdef0123456789abcdef01234567"
)

type approvalRequestReader func(
	t *testing.T, store *Store, requestID string,
) (l1.PlanApprovalState, bool, error)

type approvalRunReader func(
	t *testing.T, store *Store, runID leaf.RunID,
) (l1.PlanApprovalState, bool, error)

type portalTraceReader func(
	t *testing.T, store *Store, trace string,
) (l1.PortalSubmissionState, bool, error)

func planApprovalStateForTest(runID, replayID, requestID, grantID string) l1.PlanApprovalState {
	return l1.PlanApprovalState{
		RunID: leaf.RunID(runID), TraceID: runID, ReplayRequestID: replayID,
		RequestID: leaf.RequestID(requestID), PlanDigest: leaf.Digest(testApprovalDigestA),
		ValidationDigest: leaf.Digest(testApprovalDigestB), RepositoryID: "portal/docs",
		PortalGeneration: 2, BaseRevision: testApprovalBaseRev,
		ApprovalGrantID: leaf.GrantID(grantID), ApprovedBy: "uid:1000",
		ApprovedAt: "2026-12-20T10:00:00.000Z", Outcome: "approved", Via: "cli",
	}
}

func portalSubmissionStateForTest(generation uint64, trace string) l1.PortalSubmissionState {
	peerUID := uint32(1000)
	return l1.PortalSubmissionState{
		Alias: "docs", Generation: generation, GrantID: "grant-1",
		ExpiresAt:  time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
		FileSHA256: leaf.Digest(testApprovalDigestA), Created: "2026-12-20T09:00:00Z",
		PeerUID: &peerUID, RequestID: "request-1", TraceID: trace,
	}
}

func appendPlanApprovalRow(t *testing.T, store *Store, rowID string, state l1.PlanApprovalState) {
	t.Helper()
	payload, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	input := appendInput(rowID, state.TraceID)
	input.ActionType = testPlanApprovedAction
	input.Payload = payload
	input.Timestamp = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if _, err = store.AppendInputs(t.Context(), []l1.JournalInput{input}); err != nil {
		t.Fatal(err)
	}
}

func appendPortalSubmissionRow(
	t *testing.T, store *Store, rowID string, submission l1.PortalSubmissionState,
) {
	t.Helper()
	payload, err := json.Marshal(submission)
	if err != nil {
		t.Fatal(err)
	}
	input := appendInput(rowID, submission.TraceID)
	input.ActionType = daemon.EventRequestPortalBound
	input.Payload = payload
	input.Timestamp = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if _, err = store.AppendInputs(t.Context(), []l1.JournalInput{input}); err != nil {
		t.Fatal(err)
	}
}

func insertRawJournalRow(t *testing.T, store *Store, id, trace, action, payload string) {
	t.Helper()
	if _, err := store.db.ExecContext(t.Context(),
		"INSERT INTO activity (id, trace_id, actor, action_type, payload) VALUES (?, ?, 'system', ?, ?)",
		id, trace, action, payload); err != nil {
		t.Fatal(err)
	}
}

func approvalRequestReaders() map[string]approvalRequestReader {
	return map[string]approvalRequestReader{
		"store": func(t *testing.T, store *Store, requestID string) (l1.PlanApprovalState, bool, error) {
			t.Helper()
			return store.PlanApprovalByRequestID(t.Context(), requestID)
		},
		"transaction": func(
			t *testing.T, store *Store, requestID string,
		) (l1.PlanApprovalState, bool, error) {
			t.Helper()
			var state l1.PlanApprovalState
			var found bool
			err := inTx(t, store, func(tx l1.JournalTx) error {
				var readErr error
				state, found, readErr = tx.PlanApprovalByRequestID(requestID)
				return readErr
			})
			return state, found, err
		},
	}
}

func approvalRunReaders() map[string]approvalRunReader {
	return map[string]approvalRunReader{
		"store": func(t *testing.T, store *Store, runID leaf.RunID) (l1.PlanApprovalState, bool, error) {
			t.Helper()
			return store.PlanApprovalByRun(t.Context(), runID)
		},
		"transaction": func(
			t *testing.T, store *Store, runID leaf.RunID,
		) (l1.PlanApprovalState, bool, error) {
			t.Helper()
			var state l1.PlanApprovalState
			var found bool
			err := inTx(t, store, func(tx l1.JournalTx) error {
				var readErr error
				state, found, readErr = tx.PlanApprovalByRun(runID)
				return readErr
			})
			return state, found, err
		},
	}
}

func portalTraceReaders() map[string]portalTraceReader {
	return map[string]portalTraceReader{
		"store": func(
			t *testing.T, store *Store, trace string,
		) (l1.PortalSubmissionState, bool, error) {
			t.Helper()
			return store.PortalSubmissionByTrace(t.Context(), trace)
		},
		"transaction": func(
			t *testing.T, store *Store, trace string,
		) (l1.PortalSubmissionState, bool, error) {
			t.Helper()
			var state l1.PortalSubmissionState
			var found bool
			err := inTx(t, store, func(tx l1.JournalTx) error {
				var readErr error
				state, found, readErr = tx.PortalSubmissionByTrace(trace)
				return readErr
			})
			return state, found, err
		},
	}
}

func TestPlanApprovalByRequestID(t *testing.T) {
	store := createdJournal(t)
	for index, state := range []l1.PlanApprovalState{
		planApprovalStateForTest("run-1", "replay-1", "request-1", "grant-1"),
		planApprovalStateForTest("run-2", "replay-2", "replay-1", "grant-2"),
		planApprovalStateForTest("run-1", "replay-1", "request-1", "grant-3"),
	} {
		appendPlanApprovalRow(t, store, fmt.Sprintf("approval-row-%d", index+1), state)
	}
	for name, read := range approvalRequestReaders() {
		t.Run(name, func(t *testing.T) { assertApprovalRequestLookups(t, read, store) })
	}
	t.Run("canceled context", testCanceledApprovalRequestLookup)
	t.Run("malformed payload fails closed", func(t *testing.T) {
		assertApprovalRequestStrictFailure(t, "not json")
	})
	t.Run("unknown key fails closed", func(t *testing.T) {
		encoded, err := json.Marshal(planApprovalStateForTest("run-1", "replay-1", "request-1", "grant-1"))
		if err != nil {
			t.Fatal(err)
		}
		assertApprovalRequestStrictFailure(t, strings.TrimSuffix(string(encoded), "}")+`,"unknown":true}`)
	})
}

//nolint:gocognit,gocyclo // The test checks stored and transaction readers over three decision actions.
func TestPlanDecisionByRequestIDAcrossActions(t *testing.T) {
	store := createdJournal(t)
	approval := planApprovalStateForTest("run-1", "replay-approve", "request-1", "grant-1")
	rejected := l1.PlanRejectedState{
		RunID: "run-2", RequestID: "request-2", ReplayRequestID: "replay-reject",
		PlanDigest: testApprovalDigestA, PlanRevision: 1, RejectedBy: "uid:1000",
		RejectedAt: "2026-12-20T10:00:00.000Z",
	}
	revised := l1.PlanRevisedState{
		RunID: "run-3", RequestID: "request-3", ReplayRequestID: "replay-revise",
		PlanDigest: testApprovalDigestA, PlanRevision: 1, RevisedBy: "uid:1000",
		RevisedAt: "2026-12-20T10:00:00.000Z", Feedback: "split step two",
	}
	appendPlanApprovalRow(t, store, "decision-approve", approval)
	appendDecisionRow(t, store, "decision-reject", daemon.EventPlanRejected, rejected)
	appendDecisionRow(t, store, "decision-revise", daemon.EventPlanRevised, revised)
	readers := map[string]func(t *testing.T, requestID string) (l1.PlanDecision, bool, error){
		"store": func(t *testing.T, requestID string) (l1.PlanDecision, bool, error) {
			t.Helper()
			return store.PlanDecisionByRequestID(t.Context(), requestID)
		},
		"transaction": func(t *testing.T, requestID string) (l1.PlanDecision, bool, error) {
			t.Helper()
			var decision l1.PlanDecision
			var found bool
			err := inTx(t, store, func(tx l1.JournalTx) error {
				var readErr error
				decision, found, readErr = tx.PlanDecisionByRequestID(requestID)
				return readErr
			})
			return decision, found, err
		},
	}
	for name, read := range readers {
		t.Run(name, func(t *testing.T) {
			approved, found, err := read(t, "replay-approve")
			if err != nil || !found || approved.Action != daemon.EventPlanApproved ||
				approved.Approval != approval {
				t.Fatalf("approve decision = %+v, found=%t, err=%v", approved, found, err)
			}
			rejectedGot, found, err := read(t, "replay-reject")
			if err != nil || !found || rejectedGot.Action != daemon.EventPlanRejected ||
				rejectedGot.Rejected != rejected {
				t.Fatalf("reject decision = %+v, found=%t, err=%v", rejectedGot, found, err)
			}
			revisedGot, found, err := read(t, "replay-revise")
			if err != nil || !found || revisedGot.Action != daemon.EventPlanRevised ||
				revisedGot.Revised != revised {
				t.Fatalf("revise decision = %+v, found=%t, err=%v", revisedGot, found, err)
			}
			if _, found, err = read(t, "replay-absent"); err != nil || found {
				t.Fatalf("absent decision found=%t, err=%v", found, err)
			}
		})
	}
	t.Run("malformed row fails closed", func(t *testing.T) {
		bad := createdJournal(t)
		insertRawJournalRow(t, bad, "bad-decision", "run-1", daemon.EventPlanRevised, "not json")
		if _, _, err := bad.PlanDecisionByRequestID(t.Context(), "replay-revise"); KindOf(err) != StoreNotJournal {
			t.Fatalf("malformed decision error = %v, kind %q", err, KindOf(err))
		}
	})
	t.Run("unknown key fails closed", func(t *testing.T) {
		bad := createdJournal(t)
		payload, err := json.Marshal(revised)
		if err != nil {
			t.Fatal(err)
		}
		insertRawJournalRow(t, bad, "unknown-decision", "run-3", daemon.EventPlanRevised,
			strings.TrimSuffix(string(payload), "}")+`,"unknown":true}`)
		if _, _, err := bad.PlanDecisionByRequestID(t.Context(), "replay-revise"); KindOf(err) != StoreNotJournal {
			t.Fatalf("unknown-key decision error = %v, kind %q", err, KindOf(err))
		}
	})
}

func appendDecisionRow(t *testing.T, store *Store, rowID, action string, state any) {
	t.Helper()
	payload, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	input := appendInput(rowID, "run-1")
	switch state := state.(type) {
	case l1.PlanRejectedState:
		input.TraceID = string(state.RunID)
	case l1.PlanRevisedState:
		input.TraceID = string(state.RunID)
	case l1.PlanRevisionState:
		input.TraceID = string(state.RunID)
	}
	input.ActionType = action
	input.Payload = payload
	input.Timestamp = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if _, err = store.AppendInputs(t.Context(), []l1.JournalInput{input}); err != nil {
		t.Fatal(err)
	}
}

//nolint:gocognit // The test checks stored and transaction readers over plan revision rows.
func TestPlanRevisionsQuery(t *testing.T) {
	store := createdJournal(t)
	states := []l1.PlanRevisionState{
		{RunID: "run-1", PlanDigest: testApprovalDigestA, PlanRevision: 1},
		{RunID: "run-1", PlanDigest: testApprovalDigestA, PlanRevision: 1},
		{RunID: "run-1", PlanDigest: testApprovalDigestB, PlanRevision: 2},
	}
	for index, state := range states {
		appendDecisionRow(t, store, fmt.Sprintf("revision-%d", index+1), daemon.EventPlanCreated, state)
	}
	appendDecisionRow(t, store, "revision-other", daemon.EventPlanCreated,
		l1.PlanRevisionState{RunID: "run-2", PlanDigest: testApprovalDigestA, PlanRevision: 1})
	readers := map[string]func(t *testing.T, runID leaf.RunID) ([]l1.PlanRevisionState, error){
		"store": func(t *testing.T, runID leaf.RunID) ([]l1.PlanRevisionState, error) {
			t.Helper()
			return store.PlanRevisions(t.Context(), runID)
		},
		"transaction": func(t *testing.T, runID leaf.RunID) ([]l1.PlanRevisionState, error) {
			t.Helper()
			var got []l1.PlanRevisionState
			err := inTx(t, store, func(tx l1.JournalTx) error {
				var readErr error
				got, readErr = tx.PlanRevisions(runID)
				return readErr
			})
			return got, err
		},
	}
	for name, read := range readers {
		t.Run(name, func(t *testing.T) {
			got, err := read(t, "run-1")
			if err != nil || len(got) != len(states) {
				t.Fatalf("revisions = %+v, %v; want %d rows", got, err, len(states))
			}
			for index := range states {
				if got[index] != states[index] {
					t.Errorf("revision %d = %+v, want %+v", index, got[index], states[index])
				}
			}
			empty, err := read(t, "run-absent")
			if err != nil || len(empty) != 0 {
				t.Fatalf("absent revisions = %+v, %v", empty, err)
			}
		})
	}
	t.Run("malformed row fails closed", func(t *testing.T) {
		bad := createdJournal(t)
		insertRawJournalRow(t, bad, "bad-revision", "run-1", daemon.EventPlanParsed, "not json")
		if _, err := bad.PlanRevisions(t.Context(), "run-1"); KindOf(err) != StoreNotJournal {
			t.Fatalf("malformed revision error = %v, kind %q", err, KindOf(err))
		}
	})
	t.Run("unknown key fails closed", func(t *testing.T) {
		bad := createdJournal(t)
		payload, err := json.Marshal(l1.PlanRevisionState{
			RunID: "run-1", PlanDigest: testApprovalDigestA, PlanRevision: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		insertRawJournalRow(t, bad, "unknown-revision", "run-1", daemon.EventPlanCreated,
			strings.TrimSuffix(string(payload), "}")+`,"unknown":true}`)
		if _, err := bad.PlanRevisions(t.Context(), "run-1"); KindOf(err) != StoreNotJournal {
			t.Fatalf("unknown-key revision error = %v, kind %q", err, KindOf(err))
		}
	})
}

func TestPlanApprovalByRequestIDMalformedRowLogsRowTrace(t *testing.T) {
	store, buffer := loggedStore(t, true)
	const rowTrace = "approval-row-trace"
	insertRawJournalRow(t, store, "bad-approval-row", rowTrace, testPlanApprovedAction, "not json")
	buffer.Reset()
	err := inTx(t, store, func(tx l1.JournalTx) error {
		_, _, readErr := tx.PlanApprovalByRequestID("replay-1")
		return readErr
	})
	if KindOf(err) != StoreNotJournal {
		t.Fatalf("malformed row error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
	record := findRecord(parseLogRecords(t, buffer.String()), recordAppendRefused)
	if record == nil {
		t.Fatalf("records = %q, want %s", buffer.String(), recordAppendRefused)
	}
	if record["cause"] != causeRowMismatch || record[fieldTraceID] != rowTrace {
		t.Errorf("record = %v, want cause %s and trace %q", record, causeRowMismatch, rowTrace)
	}
}

func assertApprovalRequestLookups(t *testing.T, read approvalRequestReader, store *Store) {
	t.Helper()
	got, found, err := read(t, store, "replay-1")
	if err != nil || !found {
		t.Fatalf("lookup replay-1 = %+v, found=%t, err=%v", got, found, err)
	}
	if got.ApprovalGrantID != "grant-3" {
		t.Errorf("replay-1 grant = %q, want grant-3", got.ApprovalGrantID)
	}
	if got.RequestID != "request-1" || got.ReplayRequestID != "replay-1" {
		t.Errorf("replay-1 request/replay = %q/%q", got.RequestID, got.ReplayRequestID)
	}
	got, found, err = read(t, store, "replay-2")
	if err != nil || !found {
		t.Fatalf("lookup replay-2 = %+v, found=%t, err=%v", got, found, err)
	}
	if got.ApprovalGrantID != "grant-2" || got.RequestID != "replay-1" {
		t.Errorf("replay-2 state = %+v, want grant-2 with stored request_id replay-1", got)
	}
	_, found, err = read(t, store, "replay-absent")
	if err != nil || found {
		t.Fatalf("absent lookup found=%t, err=%v", found, err)
	}
}

func testCanceledApprovalRequestLookup(t *testing.T) {
	store := createdJournal(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := store.PlanApprovalByRequestID(ctx, "replay-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lookup error = %v, want context.Canceled", err)
	}
}

func assertApprovalRequestStrictFailure(t *testing.T, payload string) {
	t.Helper()
	bad := createdJournal(t)
	insertRawJournalRow(t, bad, "bad-row", "run-1", testPlanApprovedAction, payload)
	for name, read := range approvalRequestReaders() {
		if _, _, err := read(t, bad, "replay-1"); KindOf(err) != StoreNotJournal {
			t.Errorf("%s strict row error = %v, kind %q; want %q", name, err, KindOf(err), StoreNotJournal)
		}
	}
}

func TestPlanApprovalByRunAndPortalSubmissionQuery(t *testing.T) {
	t.Run("plan approval by run", testPlanApprovalByRunQueries)
	t.Run("portal submission by trace", testPortalSubmissionByTraceQueries)
	t.Run("store run events", testStoreRunEvents)
}

func testPlanApprovalByRunQueries(t *testing.T) {
	store := createdJournal(t)
	for index, state := range []l1.PlanApprovalState{
		planApprovalStateForTest("run-1", "replay-1", "request-1", "grant-1"),
		planApprovalStateForTest("run-2", "replay-2", "request-2", "grant-2"),
		planApprovalStateForTest("run-1", "replay-3", "request-1", "grant-3"),
	} {
		appendPlanApprovalRow(t, store, fmt.Sprintf("run-row-%d", index+1), state)
	}
	for name, read := range approvalRunReaders() {
		t.Run(name, func(t *testing.T) { assertApprovalRunLookups(t, read, store) })
	}
	assertMalformedPlanApprovalRun(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := store.PlanApprovalByRun(ctx, "run-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled run lookup error = %v, want context.Canceled", err)
	}
}

func assertApprovalRunLookups(t *testing.T, read approvalRunReader, store *Store) {
	t.Helper()
	got, found, err := read(t, store, "run-1")
	if err != nil || !found {
		t.Fatalf("run-1 = %+v, found=%t, err=%v", got, found, err)
	}
	if got.ApprovalGrantID != "grant-3" {
		t.Errorf("run-1 grant = %q, want the latest grant-3", got.ApprovalGrantID)
	}
	got, found, err = read(t, store, "run-2")
	if err != nil || !found {
		t.Fatalf("run-2 = %+v, found=%t, err=%v", got, found, err)
	}
	if got.ApprovalGrantID != "grant-2" {
		t.Errorf("run-2 grant = %q, want grant-2", got.ApprovalGrantID)
	}
	_, found, err = read(t, store, "run-absent")
	if err != nil || found {
		t.Fatalf("absent run found=%t, err=%v", found, err)
	}
}

func assertMalformedPlanApprovalRun(t *testing.T) {
	t.Helper()
	bad := createdJournal(t)
	encoded, err := json.Marshal(planApprovalStateForTest("run-1", "replay-1", "request-1", "grant-1"))
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.TrimSuffix(string(encoded), "}") + `,"unknown":true}`
	insertRawJournalRow(t, bad, "bad-run-row", "run-1", testPlanApprovedAction, payload)
	for name, read := range approvalRunReaders() {
		_, found, readErr := read(t, bad, "run-1")
		if readErr == nil || found || KindOf(readErr) != StoreNotJournal {
			t.Errorf("%s malformed run approval found=%t, err=%v; want a bounded refusal", name, found, readErr)
		}
	}
}

func testPortalSubmissionByTraceQueries(t *testing.T) {
	store := createdJournal(t)
	for index, submission := range []l1.PortalSubmissionState{
		portalSubmissionStateForTest(1, "run-1"),
		portalSubmissionStateForTest(2, "trace-2"),
		portalSubmissionStateForTest(3, "run-1"),
	} {
		appendPortalSubmissionRow(t, store, fmt.Sprintf("portal-row-%d", index+1), submission)
	}
	for name, read := range portalTraceReaders() {
		t.Run(name, func(t *testing.T) { assertPortalTraceLookups(t, read, store) })
	}
	assertMalformedPortalSubmission(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := store.PortalSubmissionByTrace(ctx, "run-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled portal lookup error = %v, want context.Canceled", err)
	}
}

func assertPortalTraceLookups(t *testing.T, read portalTraceReader, store *Store) {
	t.Helper()
	got, found, err := read(t, store, "run-1")
	if err != nil || !found {
		t.Fatalf("run-1 submission = %+v, found=%t, err=%v", got, found, err)
	}
	if got.Generation != 3 {
		t.Errorf("run-1 generation = %d, want the latest generation 3", got.Generation)
	}
	if got.TraceID != "run-1" || got.Alias != "docs" {
		t.Errorf("run-1 trace/alias = %q/%q", got.TraceID, got.Alias)
	}
	if got.PeerUID == nil || *got.PeerUID != 1000 {
		t.Errorf("run-1 peer_uid = %v, want 1000", got.PeerUID)
	}
	got, found, err = read(t, store, "trace-2")
	if err != nil || !found {
		t.Fatalf("trace-2 submission = %+v, found=%t, err=%v", got, found, err)
	}
	if got.Generation != 2 {
		t.Errorf("trace-2 generation = %d, want 2", got.Generation)
	}
	_, found, err = read(t, store, "trace-absent")
	if err != nil || found {
		t.Fatalf("absent submission found=%t, err=%v", found, err)
	}
}

func assertMalformedPortalSubmission(t *testing.T) {
	t.Helper()
	bad := createdJournal(t)
	encoded, err := json.Marshal(portalSubmissionStateForTest(2, "trace-bad"))
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.TrimSuffix(string(encoded), "}") + `,"unknown":true}`
	insertRawJournalRow(t, bad, "bad-portal-row", "trace-bad", daemon.EventRequestPortalBound, payload)
	for name, read := range portalTraceReaders() {
		_, found, readErr := read(t, bad, "trace-bad")
		if readErr == nil || found || KindOf(readErr) != StoreNotJournal {
			t.Errorf("%s malformed submission found=%t, err=%v; want a bounded refusal", name, found, readErr)
		}
	}
}

func testStoreRunEvents(t *testing.T) {
	t.Run("ordered transitions", testRunEventsOrdered)
	t.Run("action payload mismatch", testRunEventsActionMismatch)
	t.Run("malformed event", testRunEventsMalformed)
	t.Run("canceled context", testRunEventsCanceled)
}

func factoryRunStateEvent(runID string, state leaf.RunState) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: runID,
		ContentDigest: factoryDigest(), RunState: schemas.Set(state),
	}
}

func testRunEventsOrdered(t *testing.T) {
	store := createdJournal(t)
	events := []schemas.FactoryEvent{
		factoryRunStateEvent("run-1", leaf.RunStatePlanning),
		factoryRunStateEvent("run-1", leaf.RunStateAwaitingPlanApproval),
	}
	entries := []l1.FactoryJournalEntry{
		{Envelope: factoryEnvelope("run-row-1"), Event: events[0]},
		{Envelope: factoryEnvelope("run-row-2"), Event: events[1]},
	}
	appendEntries(t, store, "run-1", entries)
	appendEntries(t, store, "run-2", []l1.FactoryJournalEntry{{
		Envelope: factoryEnvelope("other-run-row"), Event: factoryRunStateEvent("run-2", leaf.RunStateQueued),
	}})
	got, err := store.RunEvents(t.Context(), "run-1")
	if err != nil || len(got) != len(events) {
		t.Fatalf("RunEvents = %+v, err=%v; want %d events", got, err, len(events))
	}
	for i := range events {
		if got[i].Type != events[i].Type || got[i].RunState != events[i].RunState {
			t.Errorf("event %d = %+v, want %+v", i, got[i], events[i])
		}
	}
}

func testRunEventsActionMismatch(t *testing.T) {
	store := createdJournal(t)
	insertRawJournalRow(t, store, "mismatch-row", "run-1",
		string(schemas.FactoryEventRunStateChanged),
		`{"version":1,"type":"factory.decision.recorded","record_id":"dec-1",`+
			`"content_digest":"`+testApprovalDigestA+`"}`)
	if _, err := store.RunEvents(t.Context(), "run-1"); !errors.Is(err, l1.ErrJournalRowMismatch) {
		t.Fatalf("action/payload mismatch error = %v, want ErrJournalRowMismatch", err)
	}
}

func testRunEventsMalformed(t *testing.T) {
	store := createdJournal(t)
	insertRawJournalRow(t, store, "malformed-row", "run-1",
		string(schemas.FactoryEventRunStateChanged), `{}`)
	if _, err := store.RunEvents(t.Context(), "run-1"); KindOf(err) != StoreNotJournal {
		t.Fatalf("malformed event error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
}

func testRunEventsCanceled(t *testing.T) {
	store := createdJournal(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.RunEvents(ctx, "run-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled RunEvents error = %v, want context.Canceled", err)
	}
}

const (
	execTestCommitA  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	execTestCommitB  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	execTestCommitC  = "cccccccccccccccccccccccccccccccccccccccc"
	execTestTreeA    = "1111111111111111111111111111111111111111"
	execTestTreeB    = "2222222222222222222222222222222222222222"
	execTestTreeC    = "3333333333333333333333333333333333333333"
	execTestRunID    = "11111111-2222-4333-8444-555555555555"
	execTestAttemptA = "aaaaaaaa-0000-4000-8000-000000000001"
	execTestAttemptB = "bbbbbbbb-0000-4000-8000-000000000002"
)

func appendRunStateEvents(t *testing.T, store *Store, runID string, states ...leaf.RunState) {
	t.Helper()
	entries := make([]l1.FactoryJournalEntry, 0, len(states))
	for index, state := range states {
		entries = append(entries, l1.FactoryJournalEntry{
			Envelope: factoryEnvelope(fmt.Sprintf("state-%s-%d", runID, index+1)),
			Event:    factoryRunStateEvent(runID, state),
		})
	}
	if len(entries) > 0 {
		appendEntries(t, store, leaf.RunID(runID), entries)
	}
}

func appendRawPayloadRow(t *testing.T, store *Store, id, action string, body any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	insertRawJournalRow(t, store, id, execTestRunID, action, string(raw))
}

func TestExecutingRunsFoldsState(t *testing.T) {
	store := createdJournal(t)
	sequences := map[string][]leaf.RunState{
		"run-queued":    nil,
		"run-planning":  {leaf.RunStatePlanning},
		"run-awaiting":  {leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval},
		"run-executing": {leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting},
		"run-parked":    {leaf.RunStatePlanning, leaf.RunStateParked},
		"run-failed": {
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
			leaf.RunStateExecuting, leaf.RunStateFailed,
		},
	}
	for runID, states := range sequences {
		appendRunStateEvents(t, store, runID, states...)
	}
	got, err := store.ExecutingRuns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "run-executing" {
		t.Fatalf("ExecutingRuns = %v, want [run-executing]", got)
	}
	corrupt := createdJournal(t)
	insertRawJournalRow(t, corrupt, "bad-state", "run-bad", string(schemas.FactoryEventRunStateChanged), "{")
	if _, err = corrupt.ExecutingRuns(t.Context()); KindOf(err) != StoreNotJournal {
		t.Fatalf("corrupt state error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
	badMove := createdJournal(t)
	appendRunStateEvents(t, badMove, "run-illegal", leaf.RunStatePlanning, leaf.RunStatePlanning)
	if _, err = badMove.ExecutingRuns(t.Context()); err == nil {
		t.Fatal("illegal move was accepted")
	}
}

func TestApprovedUnexecutedRunsSelectsAwaitingRuns(t *testing.T) {
	store := createdJournal(t)
	awaiting := planApprovalStateForTest("run-awaiting", "replay-a", "request-a", "grant-a")
	awaiting.TraceID = "run-awaiting"
	executed := planApprovalStateForTest("run-executed", "replay-b", "request-b", "grant-b")
	executed.TraceID = "run-executed"
	appendRunStateEvents(t, store, "run-awaiting", leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval)
	appendRunStateEvents(t, store, "run-executed",
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting)
	appendRunStateEvents(t, store, "run-no-approval", leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval)
	appendPlanApprovalRow(t, store, "approval-a", awaiting)
	appendPlanApprovalRow(t, store, "approval-b", executed)
	got, err := store.ApprovedUnexecutedRuns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "run-awaiting" {
		t.Fatalf("ApprovedUnexecutedRuns = %v, want [run-awaiting]", got)
	}
	corrupt := createdJournal(t)
	insertRawJournalRow(t, corrupt, "bad-approval", "run-bad", testPlanApprovedAction, "{")
	if _, err = corrupt.ApprovedUnexecutedRuns(t.Context()); KindOf(err) != StoreNotJournal {
		t.Fatalf("corrupt approval error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
	}
}

//nolint:gocognit,gocyclo // The test checks commit progress and malformed rows.
func TestRunStepProgressReadsCommits(t *testing.T) {
	store := createdJournal(t)
	progress, err := store.RunStepProgress(t.Context(), execTestRunID)
	if err != nil || progress.Committed != 0 || progress.PendingStep != 1 || progress.PendingRound != 1 {
		t.Fatalf("empty progress = %+v, err=%v", progress, err)
	}
	appendRawPayloadRow(t, store, "commit-1", "git.commit.created", map[string]any{
		"run_id": execTestRunID, "step": 1, "round": 1, "commit": execTestCommitA, "tree": execTestTreeA,
	})
	progress, err = store.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Committed != 1 || progress.Round != 1 ||
		progress.Head != execTestCommitA || progress.Tree != execTestTreeA {
		t.Fatalf("step 1 progress = %+v", progress)
	}
	if next, nextErr := l1.NextRound(progress, 2); nextErr != nil || next != 1 {
		t.Fatalf("NextRound(2) = %d, %v; want 1", next, nextErr)
	}
	if repair, repairErr := l1.NextRound(progress, 1); repairErr != nil || repair != 2 {
		t.Fatalf("NextRound(1) = %d, %v; want 2", repair, repairErr)
	}
	if _, nextErr := l1.NextRound(progress, 3); nextErr == nil {
		t.Fatal("NextRound(3) succeeded for committed step 1")
	}
	appendRawPayloadRow(t, store, "commit-2", "git.commit.created", map[string]any{
		"run_id": execTestRunID, "step": 2, "round": 1, "commit": execTestCommitB, "tree": execTestTreeB,
	})
	appendRawPayloadRow(t, store, "commit-3", "git.commit.created", map[string]any{
		"run_id": execTestRunID, "step": 2, "round": 2, "commit": execTestCommitC, "tree": execTestTreeC,
	})
	progress, err = store.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Committed != 2 || progress.Round != 2 ||
		progress.Head != execTestCommitC || progress.Tree != execTestTreeC {
		t.Fatalf("step 2 repair progress = %+v", progress)
	}
	if next, nextErr := l1.NextRound(progress, 3); nextErr != nil || next != 1 {
		t.Fatalf("NextRound(3) = %d, %v; want 1", next, nextErr)
	}
	if repair, repairErr := l1.NextRound(progress, 2); repairErr != nil || repair != 3 {
		t.Fatalf("NextRound(2) = %d, %v; want 3", repair, repairErr)
	}
	if _, nextErr := l1.NextRound(progress, 1); nextErr == nil {
		t.Fatal("NextRound(1) succeeded after step 2 committed")
	}
	baseJSON := `{"run_id":"` + execTestRunID + `","step":1,"round":1,"commit":"` +
		execTestCommitA + `","tree":"` + execTestTreeA + `"}`
	for name, payload := range map[string]string{
		"malformed":  "{",
		"unknown":    strings.TrimSuffix(baseJSON, "}") + `,"extra":1}`,
		"wrong run":  strings.Replace(baseJSON, execTestRunID, "other", 1),
		"bad step":   strings.Replace(baseJSON, `"step":1`, `"step":0`, 1),
		"bad commit": strings.Replace(baseJSON, execTestCommitA, "xyz", 1),
	} {
		t.Run(name, func(t *testing.T) {
			bad := createdJournal(t)
			insertRawJournalRow(t, bad, "bad-commit", execTestRunID, "git.commit.created", payload)
			if _, err := bad.RunStepProgress(t.Context(), execTestRunID); KindOf(err) != StoreNotJournal {
				t.Fatalf("malformed commit error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
			}
		})
	}
}

func appendExecutionStarted(t *testing.T, store *Store, id, attemptID string, step int) {
	t.Helper()
	appendRawPayloadRow(t, store, id, "execution.step.started", map[string]any{
		"run_id": execTestRunID, "step": step, "round": 1, "attempt_id": attemptID,
		"base_commit": execTestCommitA,
	})
}

func appendAttemptTerminal(t *testing.T, store *Store, id, action, attemptID, reason string) {
	t.Helper()
	if action == "attempt.quarantined" {
		appendRawPayloadRow(t, store, id, action, map[string]any{
			"attempt_id": attemptID, "reason": reason, "violations": []string{}, "ipc_denied": 0,
		})
		return
	}
	appendRawPayloadRow(t, store, id, action, map[string]any{
		"attempt_id": attemptID, "category": "failed", "exit_code": 1, "staged_files": 0,
		"staged_bytes": 0, "ipc_denied": 0, "seccomp_profile_sha256": "",
	})
}

//nolint:gocognit,gocyclo // The test checks pending, terminal and malformed attempt rows.
func TestRunStepProgressReportsPendingAttempt(t *testing.T) {
	store := createdJournal(t)
	appendExecutionStarted(t, store, "started-1", execTestAttemptA, 1)
	progress, err := store.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.AttemptID != execTestAttemptA || progress.AttemptStep != 1 || progress.AttemptRound != 1 ||
		progress.PendingStep != 1 || progress.PendingRound != 1 || progress.TerminalAttemptID != "" {
		t.Fatalf("pending progress = %+v", progress)
	}
	appendAttemptTerminal(t, store, "finished-1", "attempt.finished", execTestAttemptA, "")
	progress, err = store.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.AttemptID != "" || progress.AttemptStep != 0 || progress.AttemptRound != 0 ||
		progress.TerminalAttemptID != execTestAttemptA || progress.TerminalAttemptAction != "attempt.finished" ||
		progress.TerminalAttemptReason != "" || progress.PendingStep != 1 || progress.PendingRound != 1 {
		t.Fatalf("finished progress = %+v", progress)
	}
	appendExecutionStarted(t, store, "started-2", execTestAttemptB, 2)
	progress, err = store.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.AttemptID != execTestAttemptB || progress.AttemptStep != 2 || progress.AttemptRound != 1 ||
		progress.PendingStep != 2 || progress.PendingRound != 1 || progress.TerminalAttemptID != "" {
		t.Fatalf("second pending progress = %+v", progress)
	}
	appendAttemptTerminal(t, store, "quarantined-2", "attempt.quarantined", execTestAttemptB, "step_result_mismatch")
	progress, err = store.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.AttemptID != "" || progress.TerminalAttemptID != execTestAttemptB ||
		progress.TerminalAttemptAction != "attempt.quarantined" ||
		progress.TerminalAttemptReason != "step_result_mismatch" {
		t.Fatalf("quarantined progress = %+v", progress)
	}

	older := createdJournal(t)
	appendExecutionStarted(t, older, "started-older", execTestAttemptA, 1)
	appendExecutionStarted(t, older, "started-newer", execTestAttemptB, 2)
	appendAttemptTerminal(t, older, "finished-newer", "attempt.finished", execTestAttemptB, "")
	progress, err = older.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.AttemptID != "" || progress.TerminalAttemptID != execTestAttemptB ||
		progress.TerminalAttemptAction != "attempt.finished" {
		t.Fatalf("older unmatched started row leaked: %+v", progress)
	}
	for name, row := range map[string]struct {
		action, payload string
	}{
		"malformed started": {"execution.step.started", "{"},
		"bad started id": {
			"execution.step.started", `{"run_id":"` + execTestRunID +
				`","step":1,"round":1,"attempt_id":"bad","base_commit":"` + execTestCommitA + `"}`,
		},
		"malformed terminal": {"attempt.finished", "{"},
		"bad terminal action": {
			"attempt.quarantined", `{"attempt_id":"` + execTestAttemptA +
				`","reason":"","violations":[],"ipc_denied":0}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := createdJournal(t)
			insertRawJournalRow(t, bad, "bad-row", execTestRunID, row.action, row.payload)
			if _, err := bad.RunStepProgress(t.Context(), execTestRunID); KindOf(err) != StoreNotJournal {
				t.Fatalf("malformed row error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
			}
		})
	}
}

//nolint:gocyclo // The test checks terminal, held and malformed quarantine rows.
func TestRunStepProgressReportsTerminalAndHeldAttempt(t *testing.T) {
	store := createdJournal(t)
	appendExecutionStarted(t, store, "started-held-1", execTestAttemptA, 1)
	appendAttemptTerminal(t, store, "finished-held-1", "attempt.finished", execTestAttemptA, "")
	appendRawPayloadRow(t, store, "quarantined-scope-1", "execution.step.quarantined", map[string]any{
		"run_id": execTestRunID, "step": 1, "round": 1, "attempt_id": execTestAttemptA,
		"reason": "out_of_scope_change", "paths": []string{"outside/extra.txt"},
	})
	progress, err := store.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.AttemptID != "" || progress.TerminalAttemptID != execTestAttemptA ||
		progress.TerminalAttemptAction != "attempt.finished" || progress.TerminalAttemptReason != "" ||
		progress.HeldAttemptID != execTestAttemptA || progress.HeldAttemptReason != "out_of_scope_change" ||
		progress.HeldAttemptStep != 1 || progress.HeldAttemptRound != 1 {
		t.Fatalf("held progress = %+v", progress)
	}

	emptyPaths := createdJournal(t)
	appendExecutionStarted(t, emptyPaths, "started-held-empty", execTestAttemptA, 1)
	appendAttemptTerminal(t, emptyPaths, "finished-held-empty", "attempt.finished", execTestAttemptA, "")
	appendRawPayloadRow(t, emptyPaths, "quarantined-scope-empty", "execution.step.quarantined", map[string]any{
		"run_id": execTestRunID, "step": 1, "round": 1, "attempt_id": execTestAttemptA,
		"reason": "out_of_scope_change", "paths": []string{},
	})
	if emptyProg, emptyErr := emptyPaths.RunStepProgress(t.Context(), execTestRunID); emptyErr != nil ||
		emptyProg.HeldAttemptID != execTestAttemptA {
		t.Fatalf("empty-paths held progress = %+v, %v", emptyProg, emptyErr)
	}

	quarantined := createdJournal(t)
	appendExecutionStarted(t, quarantined, "started-q-1", execTestAttemptB, 1)
	appendAttemptTerminal(
		t, quarantined, "quarantined-q-1", "attempt.quarantined", execTestAttemptB, "step_result_mismatch",
	)
	progress, err = quarantined.RunStepProgress(t.Context(), execTestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.AttemptID != "" || progress.TerminalAttemptID != execTestAttemptB ||
		progress.TerminalAttemptAction != "attempt.quarantined" ||
		progress.TerminalAttemptReason != "step_result_mismatch" ||
		progress.HeldAttemptID != "" || progress.HeldAttemptStep != 0 || progress.HeldAttemptRound != 0 {
		t.Fatalf("attempt quarantined progress = %+v", progress)
	}

	for name, payload := range map[string]string{
		"malformed json": "{",
		"wrong run": `{"run_id":"other","step":1,"round":1,"attempt_id":"` + execTestAttemptA +
			`","reason":"out_of_scope_change","paths":["a.txt"]}`,
		"bad step": `{"run_id":"` + execTestRunID + `","step":0,"round":1,"attempt_id":"` + execTestAttemptA +
			`","reason":"out_of_scope_change","paths":["a.txt"]}`,
		"bad round": `{"run_id":"` + execTestRunID + `","step":1,"round":0,"attempt_id":"` + execTestAttemptA +
			`","reason":"out_of_scope_change","paths":["a.txt"]}`,
		"bad attempt id": `{"run_id":"` + execTestRunID + `","step":1,"round":1,"attempt_id":"bad",` +
			`"reason":"out_of_scope_change","paths":["a.txt"]}`,
		"empty reason": `{"run_id":"` + execTestRunID + `","step":1,"round":1,"attempt_id":"` + execTestAttemptA +
			`","reason":"","paths":["a.txt"]}`,
		"hostile path": `{"run_id":"` + execTestRunID + `","step":1,"round":1,"attempt_id":"` + execTestAttemptA +
			`","reason":"out_of_scope_change","paths":["/etc/passwd"]}`,
		"unknown field": `{"run_id":"` + execTestRunID + `","step":1,"round":1,"attempt_id":"` + execTestAttemptA +
			`","reason":"out_of_scope_change","paths":["a.txt"],"extra":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			bad := createdJournal(t)
			insertRawJournalRow(t, bad, "bad-held", execTestRunID, "execution.step.quarantined", payload)
			if _, err := bad.RunStepProgress(t.Context(), execTestRunID); KindOf(err) != StoreNotJournal {
				t.Fatalf("malformed quarantine row error = %v, kind %q; want %q", err, KindOf(err), StoreNotJournal)
			}
		})
	}
}
