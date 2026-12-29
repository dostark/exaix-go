package daemon

import (
	"context"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	dispatchOwnerUID   = uint32(1000)
	dispatchRefusalID  = "refusal-trace"
	dispatchShowReason = "shown"
)

// recordingPlanControl answers every plan call with a marker and records the requests it received.
type recordingPlanControl struct {
	mu    sync.Mutex
	owner uint32
	calls []ControlRequest
}

func (c *recordingPlanControl) OwnerUID() uint32 { return c.owner }

func (c *recordingPlanControl) Show(_ context.Context, req ControlRequest) ControlResponse {
	result := &PlanResult{RunID: req.RunID}
	return c.record(req, ControlResponse{Version: ControlProtocolVersion, OK: true, Plan: result})
}

func (c *recordingPlanControl) Approve(_ context.Context, req ControlRequest) ControlResponse {
	return c.record(req, ControlResponse{Version: ControlProtocolVersion, Reason: dispatchShowReason})
}

func (c *recordingPlanControl) record(req ControlRequest, resp ControlResponse) ControlResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, req)
	return resp
}

func (c *recordingPlanControl) received() []ControlRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ControlRequest(nil), c.calls...)
}

func (c *recordingPlanControl) Handle(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Peer.UID != c.owner {
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonUnauthorized}
	}
	if req.Op == ControlOpPlanShow {
		return c.Show(ctx, req)
	}
	return c.Approve(ctx, req)
}

func newDispatchService(
	control func(context.Context, ControlRequest) ControlResponse,
) (*service, *portalRefusalRecorder) {
	journal := &portalRefusalRecorder{}
	return &service{
		startup: Startup{
			InstanceID:  "instance",
			Journal:     journal,
			PlanControl: control,
			Clock:       func() time.Time { return time.Unix(100, 0) },
			NewID:       func() (string, error) { return dispatchRefusalID, nil },
		},
		logger: slog.New(slog.DiscardHandler),
		state:  StateReady,
	}, journal
}

func dispatchRequests() []ControlRequest {
	owner := PeerIdentity{UID: dispatchOwnerUID}
	return []ControlRequest{
		{Version: ControlProtocolVersion, Op: ControlOpPlanShow, RunID: "run-1", Peer: owner},
		{
			Version: ControlProtocolVersion, Op: ControlOpPlanApprove, RunID: "run-1", PlanDigest: "digest",
			RequestID: "approve-1", Peer: owner,
		},
	}
}

func TestServiceHandleControlDispatchesPlanOps(t *testing.T) {
	t.Run("ready service dispatches both operations with the request", assertPlanDispatched)
	t.Run("another peer is refused before the controller", assertPlanPeerRefused)
	t.Run("nil controller is a bad request", func(t *testing.T) {
		s, _ := newDispatchService(nil)
		for _, req := range dispatchRequests() {
			if resp := s.HandleControl(t.Context(), req); resp.OK || resp.Reason != ControlReasonBadRequest {
				t.Errorf("op %s = %+v, want bad_request", req.Op, resp)
			}
		}
	})
	t.Run("lifecycle refusal comes first and is journaled", assertPlanLifecycleRefused)
	t.Run("other operations are unchanged", assertOtherOpsKeepClear)
}

func assertPlanDispatched(t *testing.T) {
	control := &recordingPlanControl{owner: dispatchOwnerUID}
	s, _ := newDispatchService(control.Handle)
	requests := dispatchRequests()
	shown := s.HandleControl(t.Context(), requests[0])
	if !shown.OK || shown.Plan == nil || shown.Plan.RunID != "run-1" {
		t.Errorf("show = %+v, want the controller answer", shown)
	}
	approved := s.HandleControl(t.Context(), requests[1])
	if approved.OK || approved.Reason != dispatchShowReason {
		t.Errorf("approve = %+v, want the controller answer", approved)
	}
	if got := control.received(); !reflect.DeepEqual(got, requests) {
		t.Errorf("controller received %+v, want %+v", got, requests)
	}
}

// UID 0 is the zero value of PeerIdentity, and only the endpoint establishes Peer.
func assertPlanPeerRefused(t *testing.T) {
	for _, uid := range []uint32{dispatchOwnerUID + 1, 0} {
		control := &recordingPlanControl{owner: dispatchOwnerUID}
		s, _ := newDispatchService(control.Handle)
		for _, req := range dispatchRequests() {
			req.Peer = PeerIdentity{UID: uid}
			resp := s.HandleControl(t.Context(), req)
			if resp.OK || resp.Reason != ControlReasonUnauthorized || resp.Plan != nil {
				t.Errorf("peer %d op %s = %+v, want unauthorized", uid, req.Op, resp)
			}
		}
		if got := control.received(); len(got) != 0 {
			t.Errorf("peer %d reached the controller: %+v", uid, got)
		}
	}
}

func assertPlanLifecycleRefused(t *testing.T) {
	for _, tc := range []struct {
		state  State
		reason string
	}{{StateStarting, ControlReasonNotReady}, {StateStopping, ControlReasonStopping}} {
		control := &recordingPlanControl{owner: dispatchOwnerUID}
		s, journal := newDispatchService(control.Handle)
		s.setState(tc.state)
		for _, req := range dispatchRequests() {
			assertPortalStateRefusal(t, s.HandleControl(t.Context(), req), tc.reason)
			journal.assertNext(t, req.Op, tc.reason)
		}
		if got := control.received(); len(got) != 0 {
			t.Errorf("state %s reached the controller: %+v", tc.state, got)
		}
	}
}

func TestServiceHandleControlDispatchesDependencyApprove(t *testing.T) {
	journal := &portalRefusalRecorder{}
	called := false
	var received ControlRequest
	control := func(_ context.Context, req ControlRequest) ControlResponse {
		called = true
		received = req
		return ControlResponse{Version: ControlProtocolVersion, OK: true, Reason: dispatchShowReason}
	}
	s := &service{
		startup: Startup{
			InstanceID:        "instance",
			Journal:           journal,
			DependencyControl: control,
			Clock:             func() time.Time { return time.Unix(100, 0) },
			NewID:             func() (string, error) { return dispatchRefusalID, nil },
		},
		logger: slog.New(slog.DiscardHandler),
		state:  StateReady,
	}
	req := ControlRequest{
		Version: ControlProtocolVersion, Op: ControlOpDependencyApprove,
		RunID: "run-1", Toolchain: "go", Peer: PeerIdentity{UID: dispatchOwnerUID},
	}
	resp := s.HandleControl(t.Context(), req)
	if !called || !resp.OK || resp.Reason != dispatchShowReason || received.Op != ControlOpDependencyApprove ||
		received.RunID != "run-1" || received.Toolchain != "go" {
		t.Fatalf("dependency dispatch = %+v, called=%t, received=%+v", resp, called, received)
	}
	called = false
	s.setState(StateStarting)
	resp = s.HandleControl(t.Context(), req)
	if resp.Reason != ControlReasonNotReady || called {
		t.Fatalf("starting dependency dispatch = %+v, called=%t, want not_ready", resp, called)
	}
	noService := &service{
		startup: Startup{
			InstanceID: "instance", Journal: &portalRefusalRecorder{},
			Clock: func() time.Time { return time.Unix(100, 0) },
			NewID: func() (string, error) { return dispatchRefusalID, nil },
		},
		logger: slog.New(slog.DiscardHandler),
		state:  StateReady,
	}
	if resp := noService.HandleControl(t.Context(), req); resp.OK || resp.Reason != ControlReasonBadRequest {
		t.Fatalf("nil dependency service = %+v, want bad_request", resp)
	}
	t.Run("decode dependency approval frame", func(t *testing.T) {
		const runID = "11111111-2222-4333-8444-555555555555"
		line := []byte(`{"v":1,"op":"dependency.approve","run_id":"` + runID + `","toolchain":"go"}`)
		decoded, ok := DecodeControlRequest(line)
		if !ok || decoded.Op != ControlOpDependencyApprove || decoded.RunID != leaf.RunID(runID) ||
			decoded.Toolchain != string(l0.ToolchainGo) {
			t.Fatalf("decoded = %+v, %v", decoded, ok)
		}
	})
}

func assertOtherOpsKeepClear(t *testing.T) {
	control := &recordingPlanControl{owner: dispatchOwnerUID}
	s, _ := newDispatchService(control.Handle)
	if resp := s.HandleControl(t.Context(), ControlRequest{Op: ControlOpStatus}); !resp.OK || resp.Status == nil {
		t.Errorf("status = %+v, want a snapshot", resp)
	}
	for _, op := range []string{ControlOpRequestSubmit, ControlOpRequestClarify, "plan.list"} {
		if resp := s.HandleControl(t.Context(), ControlRequest{Op: op}); resp.Reason != ControlReasonBadRequest {
			t.Errorf("%s without a service = %+v, want bad_request", op, resp)
		}
	}
	if got := control.received(); len(got) != 0 {
		t.Errorf("unrelated operations reached the controller: %+v", got)
	}
}
