package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func (f *planFixture) rejectRequest(requestID string) daemon.ControlRequest {
	req := f.showRequest()
	req.Op, req.PlanDigest, req.RequestID = daemon.ControlOpPlanReject, f.planDigest, requestID
	return req
}

func (f *planFixture) reviseRequest(requestID, feedback string) daemon.ControlRequest {
	req := f.showRequest()
	req.Op, req.PlanDigest, req.RequestID, req.Feedback =
		daemon.ControlOpPlanRevise, f.planDigest, requestID, feedback
	return req
}

func (f *planFixture) withOnRevised(
	fn func(context.Context, leaf.RunID, int, string) error,
) {
	f.t.Helper()
	cfg := f.controllerConfig()
	cfg.OnRevised = fn
	f.controller = f.newController(cfg)
}

// TestFixPlanReviseSchedulesContinuationDetachedFromControlRequest verifies the control reply returns while the
// continuation is still blocked and that the continuation context does not inherit the request deadline.
func TestFixPlanReviseSchedulesContinuationDetachedFromControlRequest(t *testing.T) {
	f := newPlanFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var startedOnce sync.Once
	var mu sync.Mutex
	hookDeadline := false
	var hookErr error
	f.withOnRevised(func(hookCtx context.Context, _ leaf.RunID, _ int, _ string) error {
		mu.Lock()
		_, hookDeadline = hookCtx.Deadline()
		mu.Unlock()
		startedOnce.Do(func() { close(started) })
		select {
		case <-release:
		case <-hookCtx.Done():
			mu.Lock()
			hookErr = hookCtx.Err()
			mu.Unlock()
		}
		close(finished)
		return hookCtx.Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	resp := f.controller.Revise(ctx, f.reviseRequest("revise-request-1", "split step two"))
	if !resp.OK || resp.Plan == nil || resp.Plan.State != leaf.RunStatePlanning {
		t.Fatalf("revise = %+v, want an accepted planning result", resp)
	}
	select {
	case <-finished:
		t.Fatal("Revise waited for the revision continuation")
	default:
	}
	cancel()
	select {
	case <-started:
	case <-t.Context().Done():
		t.Fatal("the revision continuation did not start")
	}
	select {
	case <-finished:
		t.Fatal("the control request context canceled the revision continuation")
	default:
	}
	mu.Lock()
	if hookDeadline || hookErr != nil {
		t.Errorf("continuation context deadline = %t, err = %v; want a detached live context",
			hookDeadline, hookErr)
	}
	mu.Unlock()
	close(release)
	select {
	case <-finished:
	case <-t.Context().Done():
		t.Fatal("the revision continuation did not finish after release")
	}
	if got := f.logs.String(); !strings.Contains(got, daemon.RecordPlanRevised) {
		t.Fatalf("no plan.revised log record: %s", got)
	}
}

// TestFixPlanReviseReplayDoesNotRepeatContinuation verifies an idempotent revise replay schedules no work.
func TestFixPlanReviseReplayDoesNotRepeatContinuation(t *testing.T) {
	f := newPlanFixture(t)
	calls := make(chan int, 8)
	f.withOnRevised(func(_ context.Context, _ leaf.RunID, revision int, _ string) error {
		calls <- revision
		return nil
	})
	first := f.revise(f.reviseRequest("revise-request-1", "split step two"))
	if !first.OK || first.Plan == nil {
		t.Fatalf("revise = %+v", first)
	}
	select {
	case got := <-calls:
		if got != 2 {
			t.Fatalf("first continuation revision = %d, want 2", got)
		}
	case <-t.Context().Done():
		t.Fatal("the first revision continuation did not run")
	}
	replay := f.revise(f.reviseRequest("revise-request-1", "split step two"))
	if !replay.OK || replay.Plan == nil || !reflect.DeepEqual(*replay.Plan, *first.Plan) {
		t.Fatalf("replay = %+v, want %+v", replay, first)
	}
	digestTwo := f.publishPlanRevision(2, planWithTools("read_file"))
	f.journal.mu.Lock()
	f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateAwaitingPlanApproval, digestTwo))
	f.journal.mu.Unlock()
	secondReq := f.reviseRequest("revise-request-2", "split step three")
	secondReq.PlanDigest = digestTwo
	second := f.revise(secondReq)
	if !second.OK || second.Plan == nil {
		t.Fatalf("second revise = %+v", second)
	}
	select {
	case got := <-calls:
		if got != 3 {
			t.Fatalf("next continuation revision = %d, want 3; the replay scheduled a duplicate", got)
		}
	case <-t.Context().Done():
		t.Fatal("the second revision continuation did not run")
	}
}

func (f *planFixture) reject(req daemon.ControlRequest) daemon.ControlResponse {
	return f.controller.Reject(f.t.Context(), req)
}

func (f *planFixture) revise(req daemon.ControlRequest) daemon.ControlResponse {
	return f.controller.Revise(f.t.Context(), req)
}

func decisionRowCount(f *planFixture) int {
	return len(f.journal.rowsOf(daemon.EventPlanApproved)) +
		len(f.journal.rowsOf(daemon.EventPlanRejected)) +
		len(f.journal.rowsOf(daemon.EventPlanRevised))
}

//nolint:gocognit // The test builds the decision operation table and checks each pair.
func TestPlanDecisionsRaceToExactlyOneCommittedResult(t *testing.T) {
	type operation struct {
		name string
		run  func(*planFixture, string) daemon.ControlResponse
	}
	approve := operation{"approve", func(f *planFixture, requestID string) daemon.ControlResponse {
		req := f.approveRequest()
		req.RequestID = requestID
		return f.controller.Approve(tContext(f), req)
	}}
	reject := operation{"reject", func(f *planFixture, requestID string) daemon.ControlResponse {
		return f.reject(f.rejectRequest(requestID))
	}}
	revise := operation{"revise", func(f *planFixture, requestID string) daemon.ControlResponse {
		return f.revise(f.reviseRequest(requestID, "split step two"))
	}}
	pairs := []operation{approve, reject, revise}
	for i, first := range pairs {
		for j := i; j < len(pairs); j++ {
			second := pairs[j]
			t.Run(first.name+" vs "+second.name, func(t *testing.T) {
				f := newPlanFixture(t)
				start := make(chan struct{})
				responses := make([]daemon.ControlResponse, 2)
				var group sync.WaitGroup
				for index, op := range []operation{first, second} {
					group.Add(1)
					go func(index int, op operation) {
						defer group.Done()
						<-start
						responses[index] = op.run(f, op.name+"-request-"+string(rune('1'+index)))
					}(index, op)
				}
				close(start)
				group.Wait()
				ok := 0
				conflicts := 0
				for _, resp := range responses {
					if resp.OK {
						ok++
						continue
					}
					if resp.Reason == daemon.PlanReasonStateConflict {
						conflicts++
						continue
					}
					t.Errorf("response = %+v, want ok or STATE_CONFLICT", resp)
				}
				if ok != 1 || conflicts != 1 {
					t.Fatalf("ok=%d conflicts=%d responses=%+v, want one of each", ok, conflicts, responses)
				}
				if got := decisionRowCount(f); got != 1 {
					t.Fatalf("decision rows = %d, want 1", got)
				}
			})
		}
	}
}

// tContext returns the test context without taking a *testing.T through the operation table.
func tContext(f *planFixture) context.Context { return f.t.Context() }

func TestPlanRejectRecordsStrictRowAndCancelsRun(t *testing.T) {
	f := newPlanFixture(t)
	resp := f.reject(f.rejectRequest("reject-request-1"))
	if !resp.OK || resp.Plan == nil {
		t.Fatalf("reject = %+v", resp)
	}
	wantResult := daemon.PlanResult{
		RunID: planRunIDValue, RequestID: planRequestID, State: leaf.RunStateCancelled,
		PlanDigest: f.planDigest, RepositoryID: "portal/app", Outcome: "rejected", Via: "cli",
	}
	if !reflect.DeepEqual(*resp.Plan, wantResult) {
		t.Errorf("result = %+v, want %+v", *resp.Plan, wantResult)
	}
	rows := f.journal.rowsOf(daemon.EventPlanRejected)
	if len(rows) != 1 {
		t.Fatalf("rejected rows = %d, want 1", len(rows))
	}
	row := rows[0]
	want := l1.PlanRejectedState{
		RunID: planRunIDValue, RequestID: planRequestID, ReplayRequestID: "reject-request-1",
		PlanDigest: f.planDigest, PlanRevision: 1, RejectedBy: planSubject,
		RejectedAt: planClockValue().Format(daemon.PlanApprovalTimestampLayout),
	}
	decoded, err := l1.DecodePlanRejectedState(row.Payload, schemas.DefaultLimits())
	if err != nil || decoded != want {
		t.Fatalf("rejected row = %+v, %v; want %+v", decoded, err, want)
	}
	if row.Actor != "system" || row.TraceID != planRunIDValue || row.Target != nil ||
		!row.Timestamp.Equal(planClockValue()) {
		t.Errorf("row envelope = %+v", row)
	}
	events := f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	last := events[len(events)-1]
	if last.RunState.Value != leaf.RunStateCancelled || last.ContentDigest != f.planDigest {
		t.Errorf("last state event = %+v, want cancelled with the plan digest", last)
	}
	f.assertDecisionLog(daemon.RecordPlanRejected, map[string]any{
		"run_id": planRunIDValue, "request_id": planRequestID, "plan_digest": string(f.planDigest),
		"plan_revision": float64(1), "rejected_by": planSubject,
	})
}

func TestPlanReviseRecordsStrictRowAndInvokesContinuation(t *testing.T) {
	f := newPlanFixture(t)
	type revisionCall struct {
		runID    leaf.RunID
		revision int
		feedback string
	}
	calls := make(chan revisionCall, 1)
	f.withOnRevised(func(_ context.Context, runID leaf.RunID, revision int, feedback string) error {
		calls <- revisionCall{runID, revision, feedback}
		return nil
	})
	resp := f.revise(f.reviseRequest("revise-request-1", "split step two"))
	if !resp.OK || resp.Plan == nil {
		t.Fatalf("revise = %+v", resp)
	}
	wantResult := daemon.PlanResult{
		RunID: planRunIDValue, RequestID: planRequestID, State: leaf.RunStatePlanning,
		PlanDigest: f.planDigest, RepositoryID: "portal/app", Outcome: "revised", Via: "cli",
	}
	if !reflect.DeepEqual(*resp.Plan, wantResult) {
		t.Errorf("result = %+v, want %+v", *resp.Plan, wantResult)
	}
	rows := f.journal.rowsOf(daemon.EventPlanRevised)
	if len(rows) != 1 {
		t.Fatalf("revised rows = %d, want 1", len(rows))
	}
	wantState := l1.PlanRevisedState{
		RunID: planRunIDValue, RequestID: planRequestID, ReplayRequestID: "revise-request-1",
		PlanDigest: f.planDigest, PlanRevision: 1, RevisedBy: planSubject,
		RevisedAt: planClockValue().Format(daemon.PlanApprovalTimestampLayout),
		Feedback:  "split step two",
	}
	decoded, err := l1.DecodePlanRevisedState(rows[0].Payload, schemas.DefaultLimits())
	if err != nil || decoded != wantState {
		t.Fatalf("revised row = %+v, %v; want %+v", decoded, err, wantState)
	}
	select {
	case got := <-calls:
		if want := (revisionCall{planRunIDValue, 2, "split step two"}); got != want {
			t.Errorf("continuation call = %+v, want %+v", got, want)
		}
	case <-t.Context().Done():
		t.Fatal("the revision continuation was not invoked")
	}
	if state := lastPlanRunState(f.journal.events); state != leaf.RunStatePlanning {
		t.Errorf("state = %q, want planning", state)
	}
	f.assertDecisionLog(daemon.RecordPlanRevised, map[string]any{
		"run_id": planRunIDValue, "request_id": planRequestID, "plan_digest": string(f.planDigest),
		"plan_revision": float64(1), "revised_by": planSubject,
	})
}

func lastPlanRunState(events []schemas.FactoryEvent) leaf.RunState {
	var state leaf.RunState
	for _, event := range events {
		if event.Type == schemas.FactoryEventRunStateChanged && event.RecordID == planRunIDValue {
			state = event.RunState.Value
		}
	}
	return state
}

func (f *planFixture) assertDecisionLog(message string, want map[string]any) {
	f.t.Helper()
	records := f.records(message)
	if len(records) != 1 {
		f.t.Fatalf("%s records = %v, want 1", message, records)
	}
	record := records[0]
	delete(record, "time")
	wantWithDefaults := map[string]any{"level": "INFO", "msg": message}
	maps.Copy(wantWithDefaults, want)
	if !reflect.DeepEqual(record, wantWithDefaults) {
		f.t.Errorf("%s record = %v, want %v", message, record, wantWithDefaults)
	}
}

//nolint:gocognit,gocyclo // The test checks replay and conflict across all plan decision rows.
func TestPlanDecisionRequestIDReplayAndConflict(t *testing.T) {
	t.Run("revise replay returns stored result without a new row", func(t *testing.T) {
		f := newPlanFixture(t)
		first := f.revise(f.reviseRequest("revise-request-1", "split step two"))
		if !first.OK || first.Plan == nil {
			t.Fatalf("revise = %+v", first)
		}
		rows, txs := len(f.journal.rows), f.journal.txCount
		replay := f.revise(f.reviseRequest("revise-request-1", "split step two"))
		if !replay.OK || replay.Plan == nil || !reflect.DeepEqual(*replay.Plan, *first.Plan) {
			t.Errorf("replay = %+v, want %+v", replay, first)
		}
		if len(f.journal.rows) != rows || f.journal.txCount != txs {
			t.Errorf("replay appended rows or ran a transaction")
		}
		otherDigestReq := f.reviseRequest("revise-request-1", "split step two")
		otherDigestReq.PlanDigest = otherDigest()
		otherRunReq := f.reviseRequest("revise-request-1", "split step two")
		otherRunReq.RunID = otherRunID
		conflicts := map[string]daemon.ControlRequest{
			"other feedback": f.reviseRequest("revise-request-1", "other feedback"),
			"other digest":   otherDigestReq,
			"other run":      otherRunReq,
		}
		for name, req := range conflicts {
			assertRefused(t, f.revise(req), daemon.PlanReasonStateConflict, "")
			_ = name
		}
		if len(f.journal.rows) != rows {
			t.Errorf("conflicts appended rows")
		}
	})
	t.Run("reject replay and conflict", func(t *testing.T) {
		f := newPlanFixture(t)
		first := f.reject(f.rejectRequest("reject-request-1"))
		if !first.OK || first.Plan == nil {
			t.Fatalf("reject = %+v", first)
		}
		rows := len(f.journal.rows)
		replay := f.reject(f.rejectRequest("reject-request-1"))
		if !replay.OK || replay.Plan == nil || !reflect.DeepEqual(*replay.Plan, *first.Plan) {
			t.Errorf("replay = %+v, want %+v", replay, first)
		}
		req := f.rejectRequest("reject-request-1")
		req.PlanDigest = otherDigest()
		assertRefused(t, f.reject(req), daemon.PlanReasonStateConflict, "")
		if len(f.journal.rows) != rows {
			t.Errorf("replay or conflict appended rows")
		}
	})
	t.Run("request id is bound across decision rows", func(t *testing.T) {
		f := newPlanFixture(t)
		if resp := f.reject(f.rejectRequest("shared-request")); !resp.OK {
			t.Fatalf("reject = %+v", resp)
		}
		approveReq := f.approveRequest()
		approveReq.RequestID = "shared-request"
		assertRefused(t, f.controller.Approve(t.Context(), approveReq), daemon.PlanReasonStateConflict, "")
		reviseReq := f.reviseRequest("shared-request", "split step two")
		reviseReq.PlanDigest = f.planDigest
		assertRefused(t, f.revise(reviseReq), daemon.PlanReasonStateConflict, "")
	})
	t.Run("approve request id blocks later reject", func(t *testing.T) {
		f := newPlanFixture(t)
		f.approved()
		req := f.rejectRequest(planReplayID)
		assertRefused(t, f.reject(req), daemon.PlanReasonStateConflict, "")
		if got := len(f.journal.rowsOf(daemon.EventPlanRejected)); got != 0 {
			t.Errorf("rejected rows = %d, want none", got)
		}
	})
}

func TestPlanDigestStaleAuditRow(t *testing.T) {
	operations := map[string]func(*planFixture, string) daemon.ControlResponse{
		"approve": func(f *planFixture, digest string) daemon.ControlResponse {
			req := f.approveRequest()
			req.PlanDigest = leaf.Digest(digest)
			return f.controller.Approve(f.t.Context(), req)
		},
		"reject": func(f *planFixture, digest string) daemon.ControlResponse {
			req := f.rejectRequest("stale-request")
			req.PlanDigest = leaf.Digest(digest)
			return f.reject(req)
		},
		"revise": func(f *planFixture, digest string) daemon.ControlResponse {
			req := f.reviseRequest("stale-request", "split step two")
			req.PlanDigest = leaf.Digest(digest)
			return f.revise(req)
		},
	}
	for name, call := range operations {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			presented := string(otherDigest())
			assertRefused(t, call(f, presented), daemon.PlanReasonStaleDigest, "")
			if got := decisionRowCount(f); got != 0 {
				t.Fatalf("decision rows = %d, want none", got)
			}
			if state := lastPlanRunState(f.journal.events); state != leaf.RunStateAwaitingPlanApproval {
				t.Errorf("state = %q, want awaiting_plan_approval", state)
			}
			assertStaleRow(t, f, "plan."+name, presented, string(f.planDigest), 1)
		})
	}
	t.Run("stale against later revision", func(t *testing.T) {
		f := newPlanFixture(t)
		old := f.planDigest
		digest := f.publishPlanRevision(2, planWithTools("read_file"))
		f.setAwaitingDigest(digest)
		req := f.reviseRequest("stale-request", "split step two")
		req.PlanDigest = old
		assertRefused(t, f.revise(req), daemon.PlanReasonStaleDigest, "")
		assertStaleRow(t, f, "plan.revise", string(old), string(digest), 2)
	})
}

func assertStaleRow(
	t *testing.T, f *planFixture, operation, presented, current string, revision int,
) {
	t.Helper()
	rows := f.journal.rowsOf(daemon.EventPlanDigestStale)
	if len(rows) != 1 {
		t.Fatalf("stale rows = %d, want 1", len(rows))
	}
	row := rows[0]
	want := l1.PlanDigestStaleState{
		RunID: planRunIDValue, RequestID: planRequestID, ReplayRequestID: "stale-request",
		Operation: operation, PresentedPlanDigest: leaf.Digest(presented),
		CurrentPlanDigest: leaf.Digest(current), CurrentPlanRevision: revision,
		RefusedAt: planClockValue().Format(daemon.PlanApprovalTimestampLayout),
	}
	if operation == "plan.approve" {
		want.ReplayRequestID = planReplayID
	}
	decoded, err := l1.DecodePlanDigestStaleState(row.Payload, schemas.DefaultLimits())
	if err != nil || decoded != want {
		t.Fatalf("stale row = %+v, %v; want %+v", decoded, err, want)
	}
	if row.Actor != "system" || row.TraceID != planRunIDValue || row.Target != nil ||
		!row.Timestamp.Equal(planClockValue()) {
		t.Errorf("stale envelope = %+v", row)
	}
}

func TestPlanRejectAndReviseRefuseForeignOwner(t *testing.T) {
	for name, call := range map[string]func(*planFixture, daemon.ControlRequest) daemon.ControlResponse{
		"reject": func(f *planFixture, req daemon.ControlRequest) daemon.ControlResponse { return f.reject(req) },
		"revise": func(f *planFixture, req daemon.ControlRequest) daemon.ControlResponse { return f.revise(req) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.journal.resetReads()
			req := f.rejectRequest("foreign-request")
			if name == "revise" {
				req = f.reviseRequest("foreign-request", "split step two")
			}
			req.Peer.UID++
			assertRefused(t, call(f, req), daemon.PlanReasonUnauthorized, "")
			if len(f.journal.readNames())+len(f.store.operations())+f.config.reads != 0 {
				t.Errorf("foreign owner read state: %v %v %d",
					f.journal.readNames(), f.store.operations(), f.config.reads)
			}
			if got := decisionRowCount(f); got != 0 {
				t.Errorf("decision rows = %d, want none", got)
			}
		})
	}
}

func TestPlanDecisionMapsJournalBusy(t *testing.T) {
	f := newPlanFixture(t)
	busy := errors.New("busy")
	cfg := f.controllerConfig()
	cfg.IsBusy = func(err error) bool { return errors.Is(err, busy) }
	f.controller = f.newController(cfg)
	f.journal.failCommit = busy
	assertRefused(t, f.reject(f.rejectRequest("busy-request")), daemon.PlanReasonJournalBusy, "")
	if got := decisionRowCount(f); got != 0 {
		t.Errorf("decision rows = %d, want none", got)
	}
	assertRefused(t, f.revise(f.reviseRequest("busy-request", "split step two")),
		daemon.PlanReasonJournalBusy, "")
}

func TestPlanRevisionLimitReachedAtThirdRevision(t *testing.T) {
	f := newPlanFixture(t)
	revisionTwo := f.publishPlanRevision(2, planWithTools("read_file"))
	revisionThree := f.publishPlanRevision(3, planWithTools("patch_file"))
	if revisionTwo == revisionThree {
		t.Fatal("revisions share a digest")
	}
	f.setAwaitingDigest(revisionThree)
	called := false
	f.withOnRevised(func(context.Context, leaf.RunID, int, string) error {
		called = true
		return nil
	})
	rows, txs, events := len(f.journal.rows), f.journal.txCount, len(f.journal.events)
	resp := f.revise(f.reviseRequest("revise-request-1", "split step four"))
	assertRefused(t, resp, daemon.PlanReasonRevisionLimitReached, "")
	if called || len(f.journal.rows) != rows || f.journal.txCount != txs ||
		len(f.journal.events) != events {
		t.Errorf("revision limit refusal changed state: called=%t rows=%d tx=%d events=%d",
			called, len(f.journal.rows), f.journal.txCount, len(f.journal.events))
	}
	slots, err := f.directory().ListRunContent(t.Context(), l1.RunSlotPlan)
	if err != nil {
		t.Fatal(err)
	}
	items := make([]string, 0, len(slots))
	for _, slot := range slots {
		items = append(items, slot.Item)
	}
	if !slices.Equal(items, []string{"plan-v1", "plan-v2", "plan-v3"}) {
		t.Errorf("plan slots = %v, want only revisions one to three", items)
	}
}

//nolint:gocognit // The test checks each plan reader against a higher revision.
func TestPlanReadersResolveHighestRevisionWithoutInitialSlot(t *testing.T) {
	t.Run("show and approve", func(t *testing.T) {
		f := newPlanFixture(t)
		digest := f.publishPlanRevision(2, planWithTools("read_file"))
		f.setAwaitingDigest(digest)
		f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
		shown := f.show()
		if !shown.OK || shown.Plan == nil || shown.Plan.PlanDigest != digest {
			t.Fatalf("show = %+v, want digest %s", shown, digest)
		}
		req := f.approveRequest()
		req.PlanDigest = digest
		approved := f.controller.Approve(t.Context(), req)
		if !approved.OK || approved.Plan == nil || approved.Plan.PlanDigest != digest {
			t.Fatalf("approve = %+v, want digest %s", approved, digest)
		}
	})
	t.Run("reject and revise", func(t *testing.T) {
		for name, call := range map[string]func(*planFixture) daemon.ControlResponse{
			"reject": func(f *planFixture) daemon.ControlResponse {
				return f.reject(f.rejectRequest("reject-request-1"))
			},
			"revise": func(f *planFixture) daemon.ControlResponse {
				return f.revise(f.reviseRequest("revise-request-1", "split step two"))
			},
		} {
			t.Run(name, func(t *testing.T) {
				f := newPlanFixture(t)
				digest := f.publishPlanRevision(2, planWithTools("read_file"))
				f.setAwaitingDigest(digest)
				f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
				resp := call(f)
				if !resp.OK || resp.Plan == nil || resp.Plan.PlanDigest != digest {
					t.Fatalf("%s = %+v, want digest %s", name, resp, digest)
				}
			})
		}
	})
	t.Run("handoff", func(t *testing.T) {
		f := corePlanFixture(t)
		f.approved()
		swapApprovedPlan(t, f, planWithTools("read_file", "write_file"))
		handoff := newTestHandoff(t, f, nil, nil)
		if err := handoff.StartApprovedRun(t.Context(), planRunIDValue); err != nil {
			t.Fatalf("StartApprovedRun = %v", err)
		}
		if state := lastPlanRunState(f.journal.events); state != leaf.RunStateExecuting {
			t.Fatalf("state = %q, want executing", state)
		}
	})
	t.Run("step executor", func(t *testing.T) {
		f := newExecutorFixture(t)
		swapApprovedPlan(t, f.f, planWithTools("read_file", "write_file"))
		f.grant = f.f.grant(f.f.grantSlots()[0])
		if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
			t.Fatalf("ExecuteStep = %v", err)
		}
	})
}

// TestPlanDecisionAndApprovalRefuseTamperedRunDefinition refuses a run definition changed after admission.
//
//nolint:gocognit,gocyclo // The test checks every tamper and plan operation pair.
func TestPlanDecisionAndApprovalRefuseTamperedRunDefinition(t *testing.T) {
	tampers := map[string]func(*schemas.Run){
		"non-code deliverable": func(run *schemas.Run) { run.Deliverable = leaf.DeliverableInvestigation },
		"changed base sha":     func(run *schemas.Run) { run.Repository.BaseSHA = strings.Repeat("2", 40) },
		"zeroed base sha":      func(run *schemas.Run) { run.Repository.BaseSHA = strings.Repeat("0", 40) },
	}
	operations := map[string]func(*planFixture) daemon.ControlResponse{
		"approve": func(f *planFixture) daemon.ControlResponse { return f.approve() },
		"reject": func(f *planFixture) daemon.ControlResponse {
			return f.reject(f.rejectRequest("reject-tamper"))
		},
		"revise": func(f *planFixture) daemon.ControlResponse {
			return f.revise(f.reviseRequest("revise-tamper", "split step two"))
		},
	}
	for tamperName, tamper := range tampers {
		for operationName, operation := range operations {
			for _, inside := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s %s inside=%t", tamperName, operationName, inside), func(t *testing.T) {
					f := newPlanFixture(t)
					if inside {
						f.journal.beforeTx = func() { f.tamperRunDefinition(tamper) }
					} else {
						f.tamperRunDefinition(tamper)
					}
					stateEvents := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
					rows := len(f.journal.rows)
					resp := operation(f)
					if resp.OK || resp.Plan != nil || resp.Reason != daemon.PlanReasonApprovalBindingMissing ||
						resp.Message != "" {
						t.Fatalf("response = %+v, want reason %q", resp,
							daemon.PlanReasonApprovalBindingMissing)
					}
					if got := decisionRowCount(f); got != 0 {
						t.Errorf("decision rows = %d, want none", got)
					}
					if got := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)); got != stateEvents {
						t.Errorf("state events = %d, want %d", got, stateEvents)
					}
					if state := lastPlanRunState(f.journal.events); state != leaf.RunStateAwaitingPlanApproval {
						t.Errorf("state = %q, want awaiting_plan_approval", state)
					}
					for _, event := range f.journal.eventsOf(schemas.FactoryEventRunStateChanged) {
						if event.RunState.Value == leaf.RunStateCompleted {
							t.Errorf("tampered run definition completed the run: %+v", event)
						}
					}
					if len(f.journal.rows) != rows {
						t.Errorf("rows = %d, want %d", len(f.journal.rows), rows)
					}
					f.assertNoApproval()
				})
			}
		}
	}
	t.Run("workspace non-code completion refused", func(t *testing.T) {
		f := newPlanFixture(t, func(s *planFixtureSpec) {
			s.repository = workspaceRepository()
			s.deliverable = leaf.DeliverableInvestigation
			s.plan = lifecycleReportPlan()
		})
		f.tamperRunDefinition(func(run *schemas.Run) { run.Repository.BaseSHA = strings.Repeat("0", 40) })
		events := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
		assertRefused(t, f.approve(), daemon.PlanReasonApprovalBindingMissing, "")
		if got := decisionRowCount(f); got != 0 {
			t.Errorf("decision rows = %d, want none", got)
		}
		if got := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)); got != events {
			t.Errorf("state events = %d, want %d", got, events)
		}
		for _, event := range f.journal.eventsOf(schemas.FactoryEventRunStateChanged) {
			if event.RunState.Value == leaf.RunStateCompleted {
				t.Errorf("tampered run definition completed the run: %+v", event)
			}
		}
		f.assertNoApproval()
	})
}

func TestPlanRevisionRowPayloadIsStrict(t *testing.T) {
	state := l1.PlanRevisionState{
		RunID: planRunIDValue, PlanDigest: leaf.Digest(strings.Repeat("a", 64)), PlanRevision: 1,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = l1.DecodePlanRevisionState(raw, schemas.DefaultLimits()); err != nil {
		t.Fatalf("strict revision payload refused: %v", err)
	}
}
