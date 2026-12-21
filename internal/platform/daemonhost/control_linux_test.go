//go:build linux

package daemonhost

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
)

func TestClientStatusAndStopHonorContextCancellation(t *testing.T) {
	t.Run("status cancels promptly", func(t *testing.T) {
		server, clientConn := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = clientConn.Close() }()

		// Drain request so Write succeeds, then leave response silent.
		go func() {
			buf := make([]byte, maxControlLineBytes)
			_, _ = server.Read(buf)
		}()

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(40*time.Millisecond, cancel)

		start := time.Now()
		_, err := (&Client{conn: clientConn}).Status(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Status err=%v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Status took %v after cancel, want < 1s", elapsed)
		}
	})

	t.Run("stop EOF wait cancels promptly", func(t *testing.T) {
		server, clientConn := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = clientConn.Close() }()

		go func() {
			buf := make([]byte, maxControlLineBytes)
			_, _ = server.Read(buf)
			_, _ = server.Write([]byte(`{"v":1,"ok":true}` + "\n"))
		}()

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(40*time.Millisecond, cancel)

		start := time.Now()
		_, err := (&Client{conn: clientConn}).Stop(ctx, "inst-1", 10*time.Second)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Stop err=%v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Stop took %v after cancel, want < 1s", elapsed)
		}
	})
}

type portalControlStub struct {
	uid      uint32
	rejected chan<- struct{}
}

func (h portalControlStub) HandleControl(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	resp := daemon.ControlResponse{Version: daemon.ControlProtocolVersion}
	switch req.Op {
	case daemon.ControlOpUnauthorized:
		resp.Reason = daemon.ControlReasonUnauthorized
		if h.rejected != nil {
			select {
			case h.rejected <- struct{}{}:
			default:
			}
		}
	case daemon.ControlOpStatus:
		resp.OK = true
	case daemon.ControlOpPortalRead:
		deadline, ok := ctx.Deadline()
		resp.OK = req.Peer.UID == h.uid && ok && time.Until(deadline) <= daemon.PortalControlDeadline
		resp.TraceID = "read"
	case daemon.ControlOpRequestSubmit:
		deadline, ok := ctx.Deadline()
		resp.OK = req.Peer.UID == h.uid && ok && time.Until(deadline) <= daemon.PortalControlDeadline
	}
	return resp
}

func (portalControlStub) RejectControl(
	_ context.Context, _ daemon.PeerIdentity, op, reason string,
) daemon.ControlResponse {
	return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, TraceID: op, Reason: reason}
}

func servePortalControlTest(t *testing.T, foreign bool) *RuntimeDir {
	t.Helper()
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	return serveControlTest(t, portalControlStub{uid: uid}, foreign)
}

// servePortalControlTestWithRejection reports when the endpoint refuses a foreign peer.
func servePortalControlTestWithRejection(t *testing.T, foreign bool) (dir *RuntimeDir, rejected <-chan struct{}) {
	t.Helper()
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	channel := make(chan struct{}, 1)
	dir = serveControlTest(t, portalControlStub{uid: uid, rejected: channel}, foreign)
	return dir, channel
}

func serveControlTest(t *testing.T, handler daemon.Handler, foreign bool) *RuntimeDir {
	t.Helper()
	root := t.TempDir()
	rt, err := OpenRuntimeDir(root, ".exa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	owner := uid
	if foreign {
		owner++
	}
	endpoint, err := rt.Listen(owner)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- endpoint.Serve(ctx, handler) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
		_ = endpoint.Close()
	})
	return rt
}

func exchangePortalControlLine(t *testing.T, rt *RuntimeDir, line string) daemon.ControlResponse {
	t.Helper()
	var dialer net.Dialer
	conn, err := dialer.DialContext(t.Context(), unixNetwork, filepath.Join(rt.path, SocketFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	var resp daemon.ControlResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestPortalControlBoundsInput(t *testing.T) {
	rt := servePortalControlTest(t, false)
	const request = `{"v":1,"op":"portal.file.read","portal":"docs","grant_id":"grant-1","path":"%s"}`
	const status = `{"v":1,"op":"status"}`
	pathLine := func(path string) string { return strings.Replace(request, "%s", path, 1) }
	cases := []struct {
		name, line, reason, trace string
		ok                        bool
	}{
		{"portal path at limit", pathLine(strings.Repeat("a", 1024)), "", "read", true},
		{"path over limit", pathLine(strings.Repeat("a", 1025)), "bad_request", "portal.file.read", false},
		{"control in path", pathLine(`a\n`), "bad_request", "portal.file.read", false},
		{"status at line limit", status + strings.Repeat(" ", 1023-len(status)), "", "", true},
		{"status over line limit", status + strings.Repeat(" ", 1024-len(status)), "bad_request", "", false},
		{"portal over line limit", pathLine("a") + strings.Repeat(" ", 8192), "bad_request", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := exchangePortalControlLine(t, rt, tc.line)
			if resp.OK != tc.ok || resp.Reason != tc.reason || resp.TraceID != tc.trace {
				t.Errorf("got %+v, want ok=%t reason=%q trace=%q", resp, tc.ok, tc.reason, tc.trace)
			}
		})
	}
}

func TestPortalOpFromForeignPeerRefused(t *testing.T) {
	rt := servePortalControlTest(t, true)
	client, err := rt.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	resp, err := client.Portal(t.Context(), daemon.ControlRequest{
		Op: "portal.file.read", Portal: "docs", GrantID: "grant-1", Path: "guide.md",
	})
	if err != nil || resp.OK || resp.Reason != "unauthorized" || resp.TraceID != "" {
		t.Fatalf("got %+v, %v, want unauthorized with no portal trace", resp, err)
	}
}

// The endpoint rejects a foreign peer before the request arrives; the rejection must survive that delay.
func TestForeignPeerRefusalSurvivesDelayedRequest(t *testing.T) {
	rt, rejected := servePortalControlTestWithRejection(t, true)
	var dialer net.Dialer
	raw, err := dialer.DialContext(t.Context(), unixNetwork, filepath.Join(rt.path, SocketFileName))
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	client := &Client{conn: gatedWriteConn{Conn: raw, gate: gate}}
	defer func() { _ = client.Close() }()
	go func() {
		select {
		case <-rejected:
		case <-time.After(time.Second):
		}
		time.AfterFunc(100*time.Millisecond, func() { close(gate) })
	}()
	resp, err := client.Portal(t.Context(), daemon.ControlRequest{
		Op: "portal.file.read", Portal: "docs", GrantID: "grant-1", Path: "guide.md",
	})
	if err != nil || resp.OK || resp.Reason != "unauthorized" || resp.TraceID != "" {
		t.Fatalf("got %+v, %v, want unauthorized with no portal trace", resp, err)
	}
}

// gatedWriteConn holds the request write until the test releases the gate.
type gatedWriteConn struct {
	net.Conn
	gate <-chan struct{}
}

func (c gatedWriteConn) Write(p []byte) (int, error) {
	<-c.gate
	return c.Conn.Write(p)
}

const attemptTestImage = "registry.example/worker@sha256:" +
	"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

// attemptControlStub answers attempt.run like a coordinator and reports the context it was given.
type attemptControlStub struct {
	deadlines chan time.Time
	ended     chan error
	block     bool
}

func newAttemptControlStub(block bool) *attemptControlStub {
	return &attemptControlStub{deadlines: make(chan time.Time, 1), ended: make(chan error, 1), block: block}
}

func (h *attemptControlStub) HandleControl(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	if req.Op != daemon.ControlOpAttemptRun || req.Attempt == nil {
		return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, Reason: daemon.ControlReasonBadRequest}
	}
	deadline, _ := ctx.Deadline()
	h.deadlines <- deadline
	if h.block {
		<-ctx.Done()
	}
	h.ended <- ctx.Err()
	resp := daemon.AttemptRunResponse{AttemptID: "attempt-1", Category: daemon.AttemptCategoryCompleted}
	return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, OK: true, TraceID: "trace-1", Attempt: &resp}
}

func (*attemptControlStub) RejectControl(
	_ context.Context, _ daemon.PeerIdentity, op, reason string,
) daemon.ControlResponse {
	return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, TraceID: op, Reason: reason}
}

func TestAttemptRunControlRoundTripAndDeadline(t *testing.T) {
	stub := newAttemptControlStub(false)
	rt := serveControlTest(t, stub, false)
	client, err := rt.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	timeout := attempt.MinAttemptTimeout
	req := daemon.AttemptRunRequest{
		Image: attemptTestImage, Task: daemon.AttemptTaskProbe, TimeoutMS: timeout.Milliseconds(),
	}
	start := time.Now()
	resp, err := client.RunAttempt(t.Context(), req)
	if err != nil || !resp.OK || resp.TraceID != "trace-1" || resp.Attempt == nil ||
		resp.Attempt.Category != daemon.AttemptCategoryCompleted || resp.Attempt.AttemptID != "attempt-1" {
		t.Fatalf("RunAttempt = %+v, %v", resp, err)
	}
	deadline := <-stub.deadlines
	if !deadline.After(start.Add(daemon.PortalControlDeadline)) ||
		deadline.After(time.Now().Add(daemon.AttemptControlDeadline(timeout))) {
		t.Fatalf("server deadline %v after start, want past the portal deadline and within %v",
			deadline.Sub(start), daemon.AttemptControlDeadline(timeout))
	}
	if got := attemptExchangeLimit(req); got != daemon.AttemptControlDeadline(timeout) {
		t.Fatalf("client limit = %v, want %v", got, daemon.AttemptControlDeadline(timeout))
	}
	if got := attemptExchangeLimit(daemon.AttemptRunRequest{}); got != daemon.AttemptControlDeadline(
		attempt.DefaultAttemptTimeout) {
		t.Fatalf("default client limit = %v", got)
	}
}

func TestAttemptRunClientDisconnectCancelsAttempt(t *testing.T) {
	stub := newAttemptControlStub(true)
	rt := serveControlTest(t, stub, false)
	client, err := rt.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, runErr := client.RunAttempt(t.Context(), daemon.AttemptRunRequest{
			Image: attemptTestImage, Task: daemon.AttemptTaskProbe,
		})
		done <- runErr
	}()
	<-stub.deadlines
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if ended := <-stub.ended; !errors.Is(ended, context.Canceled) {
		t.Fatalf("coordinator context ended with %v, want context.Canceled", ended)
	}
	if runErr := <-done; runErr == nil {
		t.Fatal("RunAttempt returned no error after the client closed")
	}
}

func TestRequestSubmitFrameLimit(t *testing.T) {
	submit := daemon.ControlRequest{Op: daemon.ControlOpRequestSubmit}
	complete := daemon.ControlRequest{
		Op: daemon.ControlOpAttemptRun, Attempt: &daemon.AttemptRunRequest{Task: daemon.AttemptTaskComplete},
	}
	probe := daemon.ControlRequest{
		Op: daemon.ControlOpAttemptRun, Attempt: &daemon.AttemptRunRequest{Task: daemon.AttemptTaskProbe},
	}
	if controlRequestLimit(submit) != maxRequestSubmitBytes {
		t.Fatalf("request.submit limit = %d, want %d", controlRequestLimit(submit), maxRequestSubmitBytes)
	}
	if controlRequestLimit(complete) != maxPortalRequestBytes || controlRequestLimit(probe) != maxControlLineBytes {
		t.Fatal("request.submit changed another operation limit")
	}

	submit.Version, submit.Portal = daemon.ControlProtocolVersion, "docs"
	submit.RequestName, submit.TraceID = "request-aaaaaaaa.md", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	submit.Request = []byte("Review the docs.")
	submit.FileSHA256 = string(daemon.PlanReplyDigest(submit.Request))
	raw, err := json.Marshal(submit)
	if err != nil {
		t.Fatal(err)
	}
	line := string(raw) + strings.Repeat(" ", maxRequestSubmitBytes-1-len(raw))
	owner := servePortalControlTest(t, false)
	if resp := exchangePortalControlLine(t, owner, line); !resp.OK {
		t.Fatalf("owner frame at the limit = %+v", resp)
	}
	if resp := exchangePortalControlLine(t, owner, line+" "); resp.OK || resp.Reason != daemon.ControlReasonBadRequest {
		t.Fatalf("frame above the limit = %+v", resp)
	}
	foreign := servePortalControlTest(t, true)
	if resp := exchangePortalControlLine(t, foreign, string(raw)); resp.OK ||
		resp.Reason != daemon.ControlReasonUnauthorized {
		t.Fatalf("foreign peer response = %+v", resp)
	}
}

func TestControlCompletionFrameLimits(t *testing.T) {
	complete := daemon.ControlRequest{
		Op: daemon.ControlOpAttemptRun, Attempt: &daemon.AttemptRunRequest{Task: daemon.AttemptTaskComplete},
	}
	probe := daemon.ControlRequest{
		Op: daemon.ControlOpAttemptRun, Attempt: &daemon.AttemptRunRequest{Task: daemon.AttemptTaskProbe},
	}
	if controlRequestLimit(complete) != maxPortalRequestBytes ||
		controlResponseLimit(complete) != attempt.MaxCompletionFrameBytes {
		t.Fatal("completion frame limits do not fit bounded escaped fields")
	}
	if controlRequestLimit(probe) != maxControlLineBytes || controlResponseLimit(probe) != maxControlRespBytes {
		t.Fatal("probe received expanded completion limits")
	}
}

// clarifyStub answers request.clarify with a listing of five maximal escaped questions.
type clarifyStub struct {
	portalControlStub
	got chan daemon.ControlRequest
}

func (h clarifyStub) HandleControl(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	if req.Op != daemon.ControlOpRequestClarify {
		return h.portalControlStub.HandleControl(ctx, req)
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > daemon.PortalControlDeadline || req.Peer.UID != h.uid {
		return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, Reason: "deadline"}
	}
	h.got <- req
	text := strings.Repeat(" ", 170) + `""`
	questions := make([]daemon.ClarifyQuestion, 0, 5)
	for range 5 {
		questions = append(questions, daemon.ClarifyQuestion{ID: "q1-1", Text: text, Severity: "blocker"})
	}
	return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, OK: true, Round: 1, Questions: questions}
}

func TestClarifyFrameFitsMaxAnswers(t *testing.T) {
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	got := make(chan daemon.ControlRequest, 2)
	rt := serveControlTest(t, clarifyStub{uid: uid, got: got}, false)
	answers := make([]daemon.ClarifyAnswer, 0, 5)
	for range 5 {
		answers = append(answers, daemon.ClarifyAnswer{
			QuestionID: strings.Repeat("<", 16), Text: strings.Repeat("\x01", daemon.MaxClarificationAnswerBytes),
		})
	}
	client, err := rt.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	req := daemon.ControlRequest{Op: daemon.ControlOpRequestClarify, RequestID: "request-12345678", Answers: answers}
	resp, err := client.RequestClarify(t.Context(), req)
	if err != nil || !resp.OK || resp.Round != 1 || len(resp.Questions) != 5 {
		t.Fatalf("clarify = %+v, %v", resp, err)
	}
	if decoded := <-got; len(decoded.Answers) != 5 || decoded.Answers[4] != answers[4] {
		t.Fatalf("decoded answers %+v", decoded.Answers)
	}
	assertClarifyFrameBounds(t, rt, req, resp)
}

// assertClarifyFrameBounds checks the listing size and refuses a frame one byte past the bound.
func assertClarifyFrameBounds(
	t *testing.T, rt *RuntimeDir, req daemon.ControlRequest, resp daemon.ControlResponse,
) {
	t.Helper()
	encoded, err := daemon.EncodeControlResponse(resp)
	if err != nil || len(encoded) > daemon.MaxClarifyResponseBytes || len(encoded) < daemon.MaxClarifyResponseBytes/2 {
		t.Fatalf("listing response is %d bytes, bound %d: %v", len(encoded), daemon.MaxClarifyResponseBytes, err)
	}
	req.Version = daemon.ControlProtocolVersion
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw)+1 > daemon.MaxClarifyFrameBytes || len(raw) < daemon.MaxClarifyFrameBytes-2048 {
		t.Fatalf("maximal frame is %d bytes, bound %d", len(raw)+1, daemon.MaxClarifyFrameBytes)
	}
	line := string(raw) + strings.Repeat(" ", daemon.MaxClarifyFrameBytes-len(raw))
	if resp := exchangePortalControlLine(t, rt, line); resp.OK || resp.Reason != daemon.ControlReasonBadRequest {
		t.Fatalf("frame one byte past the bound = %+v", resp)
	}
	if controlRequestLimit(req) != daemon.MaxClarifyFrameBytes ||
		controlResponseLimit(req) != daemon.MaxClarifyResponseBytes {
		t.Fatal("request.clarify frame limits not applied")
	}
}

const (
	planPeerRunID    = "11111111-2222-4333-8444-555555555555"
	planPeerShow     = `{"v":1,"op":"plan.show","run_id":"` + planPeerRunID + `"}`
	planPeerAccepted = "peer_verified"
)

// planPeerStub answers a plan request only when the endpoint set the peer from the socket credentials.
type planPeerStub struct {
	portalControlStub
	mu       sync.Mutex
	received []daemon.ControlRequest
}

func (h *planPeerStub) HandleControl(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	if !daemon.IsPlanControlOp(req.Op) {
		return h.portalControlStub.HandleControl(ctx, req)
	}
	h.mu.Lock()
	h.received = append(h.received, req)
	h.mu.Unlock()
	resp := daemon.ControlResponse{Version: daemon.ControlProtocolVersion}
	if req.Peer.UID == h.uid && req.RunID == planPeerRunID {
		resp.OK, resp.Reason = true, planPeerAccepted
	}
	return resp
}

func (h *planPeerStub) planRequests() []daemon.ControlRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]daemon.ControlRequest(nil), h.received...)
}

func TestPlanControlPeerComesFromSocketCredentials(t *testing.T) {
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	t.Run("owner frame carries the credential UID", func(t *testing.T) {
		stub := &planPeerStub{uid: uid}
		resp := exchangePortalControlLine(t, serveControlTest(t, stub, false), planPeerShow)
		if !resp.OK || resp.Reason != planPeerAccepted {
			t.Fatalf("got %+v, want the owner peer to reach the handler", resp)
		}
		if got := stub.planRequests(); len(got) != 1 || got[0].Peer.UID != uid {
			t.Fatalf("handler received %+v, want one request with peer %d", got, uid)
		}
	})
	refused := []struct {
		name, line, reason string
		foreign            bool
	}{
		{
			"a peer member in the frame", strings.TrimSuffix(planPeerShow, "}") + `,"peer":{"UID":0}}`,
			daemon.ControlReasonBadRequest, false,
		},
		{
			"a frame over the plan limit", planPeerShow + strings.Repeat(" ", daemon.MaxPlanControlRequestBytes),
			daemon.ControlReasonBadRequest, false,
		},
		{"another peer", planPeerShow, daemon.ControlReasonUnauthorized, true},
	}
	for _, tc := range refused {
		t.Run(tc.name+" never reaches a plan handler", func(t *testing.T) {
			stub := &planPeerStub{uid: uid}
			resp := exchangePortalControlLine(t, serveControlTest(t, stub, tc.foreign), tc.line)
			if resp.OK || resp.Reason != tc.reason || len(stub.planRequests()) != 0 {
				t.Fatalf("got %+v with %d plan requests, want %s", resp, len(stub.planRequests()), tc.reason)
			}
		})
	}
}

func TestReadPeerUIDFailsClosedWithoutCredentials(t *testing.T) {
	address := &net.UnixAddr{Name: filepath.Join(t.TempDir(), "s"), Net: unixNetwork}
	listener, err := net.ListenUnix(unixNetwork, address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	raw, err := net.DialUnix(unixNetwork, nil, address)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := readPeerUID(raw); !ok {
		t.Fatal("open connection gave no credentials")
	}
	if err = raw.Close(); err != nil {
		t.Fatal(err)
	}
	if uid, ok := readPeerUID(raw); ok {
		t.Fatalf("closed connection gave uid %d, want no credentials", uid)
	}
}
