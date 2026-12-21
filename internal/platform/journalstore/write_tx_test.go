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
