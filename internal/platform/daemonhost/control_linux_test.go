//go:build linux

package daemonhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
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

// planServerStub answers plan operations with one prepared response and records what it was given.
type planServerStub struct {
	portalControlStub
	reply     daemon.ControlResponse
	mu        sync.Mutex
	remaining []time.Duration
	planOps   []string
}

func (h *planServerStub) HandleControl(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	if !daemon.IsPlanControlOp(req.Op) {
		return h.portalControlStub.HandleControl(ctx, req)
	}
	left := time.Duration(-1)
	if deadline, ok := ctx.Deadline(); ok {
		left = time.Until(deadline)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.planOps = append(h.planOps, req.Op)
	h.remaining = append(h.remaining, left)
	return h.reply
}

func (h *planServerStub) observed() (ops []string, remaining []time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.planOps), slices.Clone(h.remaining)
}

const (
	planTestDigest  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	planPeerApprove = `{"v":1,"op":"plan.approve","run_id":"` + planPeerRunID + `","plan_digest":"` +
		planTestDigest + `","request_id":"approve-1"}`
)

func testPlanResult() daemon.PlanResult {
	return daemon.PlanResult{
		RunID: planPeerRunID, RequestID: "request-11111111", State: leaf.RunStateAwaitingPlanApproval,
		PlanDigest: planTestDigest, RepositoryID: "workspace",
	}
}

// sizedResponse returns a refusal whose encoded line, with its newline, is exactly size bytes long.
func sizedResponse(t *testing.T, size int) daemon.ControlResponse {
	t.Helper()
	resp := daemon.ControlResponse{Version: daemon.ControlProtocolVersion, Reason: "sized", Message: "x"}
	encoded, err := daemon.EncodeControlResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	resp.Message = strings.Repeat("x", size-len(encoded)+1)
	if encoded, err = daemon.EncodeControlResponse(resp); err != nil || len(encoded) != size {
		t.Fatalf("sized response is %d bytes, want %d: %v", len(encoded), size, err)
	}
	return resp
}

// rawControlReply sends one line and returns every byte that the endpoint writes before it closes.
func rawControlReply(t *testing.T, rt *RuntimeDir, line string) []byte {
	t.Helper()
	var dialer net.Dialer
	conn, err := dialer.DialContext(t.Context(), unixNetwork, filepath.Join(rt.path, SocketFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err = conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// frameRecorder records the writes and the deadlines of one connection.
type frameRecorder struct {
	net.Conn
	written       bytes.Buffer
	readDeadline  time.Time
	writeDeadline time.Time
}

func (r *frameRecorder) Write(p []byte) (int, error)        { return r.written.Write(p) }
func (r *frameRecorder) SetWriteDeadline(d time.Time) error { r.writeDeadline = d; return nil }
func (r *frameRecorder) SetReadDeadline(d time.Time) error  { r.readDeadline = d; return nil }

func TestPlanControlServerBoundsAndDeadline(t *testing.T) {
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	stub := &planServerStub{uid: uid, reply: daemon.ControlResponse{Version: daemon.ControlProtocolVersion, OK: true}}
	rt := serveControlTest(t, stub, false)

	t.Run("the request line has the plan limit", func(t *testing.T) { assertPlanRequestLimit(t, rt, stub) })
	t.Run("each plan operation has the plan deadline", func(t *testing.T) { assertPlanDeadline(t, rt, stub) })
	t.Run("a zero or negative limit writes nothing", assertNoWriteWithoutLimit)
}

func assertPlanRequestLimit(t *testing.T, rt *RuntimeDir, stub *planServerStub) {
	t.Helper()
	padding := daemon.MaxPlanControlRequestBytes - len(planPeerShow) - 1
	atLimit := planPeerShow + strings.Repeat(" ", padding)
	if resp := exchangePortalControlLine(t, rt, atLimit); !resp.OK {
		t.Fatalf("line at the limit = %+v", resp)
	}
	before, _ := stub.observed()
	resp := exchangePortalControlLine(t, rt, atLimit+" ")
	if after, _ := stub.observed(); resp.OK || resp.Reason != daemon.ControlReasonBadRequest ||
		len(after) != len(before) {
		t.Fatalf("line over the limit = %+v, handler calls %d to %d", resp, len(before), len(after))
	}
	req := daemon.ControlRequest{Op: daemon.ControlOpPlanApprove}
	if got := controlRequestLimit(req); got != daemon.MaxPlanControlRequestBytes {
		t.Fatalf("plan request limit = %d", got)
	}
}

func assertPlanDeadline(t *testing.T, rt *RuntimeDir, stub *planServerStub) {
	t.Helper()
	for _, line := range []string{planPeerShow, planPeerApprove} {
		exchangePortalControlLine(t, rt, line)
		_, remaining := stub.observed()
		if left := remaining[len(remaining)-1]; left <= 0 || left > daemon.PlanControlDeadline {
			t.Fatalf("%s: the handler context has %v left, want a deadline within %v",
				line, left, daemon.PlanControlDeadline)
		}
	}
}

func assertNoWriteWithoutLimit(t *testing.T) {
	t.Helper()
	resp := daemon.ControlResponse{Version: daemon.ControlProtocolVersion, OK: true}
	for _, limit := range []int{0, -1} {
		recorder := &frameRecorder{}
		writeControlFrameAt(recorder, resp, time.Now(), limit)
		if recorder.written.Len() != 0 || !recorder.writeDeadline.IsZero() {
			t.Fatalf("limit %d wrote %q", limit, recorder.written.String())
		}
	}
	recorder := &frameRecorder{}
	writeControlFrameAt(recorder, resp, time.Now(), daemon.MaxPlanControlResponseBytes)
	if recorder.written.Len() == 0 {
		t.Fatal("a positive limit wrote nothing")
	}
}

func TestPlanControlServerBoundsTheResponse(t *testing.T) {
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	for _, line := range []string{planPeerShow, planPeerApprove} {
		for _, size := range []int{daemon.MaxPlanControlResponseBytes, daemon.MaxPlanControlResponseBytes + 1} {
			stub := &planServerStub{uid: uid, reply: sizedResponse(t, size)}
			reply := rawControlReply(t, serveControlTest(t, stub, false), line)
			want := size
			if size > daemon.MaxPlanControlResponseBytes {
				want = 0
			}
			if ops, _ := stub.observed(); len(ops) != 1 || len(reply) != want {
				t.Fatalf("%s: a %d-byte response gave %d bytes after %d calls, want %d",
					line, size, len(reply), len(ops), want)
			}
		}
	}
}

func TestPlanControlServerOpContextLimitsAndWriters(t *testing.T) {
	t.Run("operation context and limits", assertOpContextLimits)
	t.Run("every writer uses the operation limit", assertWritersUseOpLimit)
	t.Run("endpoint paths use the operation limit", assertPathsUseOpLimit)
	t.Run("a busy endpoint answers", assertBusyAnswer)
}

func assertOpContextLimits(t *testing.T) {
	t.Helper()
	attemptRequest := func(task string) daemon.ControlRequest {
		return daemon.ControlRequest{Op: daemon.ControlOpAttemptRun, Attempt: &daemon.AttemptRunRequest{Task: task}}
	}
	op := func(name string) daemon.ControlRequest { return daemon.ControlRequest{Op: name} }
	portalRead := maxControlRespBytes + base64.StdEncoding.EncodedLen(leaf.MaxPortalReadBytes)
	cases := []struct {
		name  string
		req   daemon.ControlRequest
		limit int
	}{
		{"completion", attemptRequest(daemon.AttemptTaskComplete), attempt.MaxCompletionFrameBytes},
		{"probe", attemptRequest(daemon.AttemptTaskProbe), maxControlRespBytes},
		{"attempt without a body", op(daemon.ControlOpAttemptRun), maxControlRespBytes},
		{"plan show", op(daemon.ControlOpPlanShow), daemon.MaxPlanControlResponseBytes},
		{"plan approve", op(daemon.ControlOpPlanApprove), daemon.MaxPlanControlResponseBytes},
		{"portal read", op(daemon.ControlOpPortalRead), portalRead},
		{"clarify", op(daemon.ControlOpRequestClarify), daemon.MaxClarifyResponseBytes},
		{"status", op(daemon.ControlOpStatus), maxControlRespBytes},
		{"submit", op(daemon.ControlOpRequestSubmit), maxControlRespBytes},
		{"no operation", op(""), maxControlRespBytes},
	}
	for _, tc := range cases {
		opCtx := controlOpForRequest(tc.req)
		completion := tc.name == "completion"
		if opCtx != (controlOpContext{Op: tc.req.Op, Completion: completion}) {
			t.Errorf("%s: operation context = %+v", tc.name, opCtx)
		}
		if got := controlResponseLimitForOp(opCtx); got != tc.limit || controlResponseLimit(tc.req) != tc.limit {
			t.Errorf("%s: response limit = %d, want %d", tc.name, got, tc.limit)
		}
	}
}

func assertWritersUseOpLimit(t *testing.T) {
	t.Helper()
	writers := map[string]func(net.Conn, controlOpContext, daemon.ControlResponse){
		"default": writeControlResponse,
		"deadline": func(conn net.Conn, op controlOpContext, resp daemon.ControlResponse) {
			writeControlFrameAt(conn, resp, time.Now(), controlResponseLimitForOp(op))
		},
	}
	over := sizedResponse(t, maxControlRespBytes+1)
	atLimit := sizedResponse(t, maxControlRespBytes)
	for name, write := range writers {
		cases := []struct {
			op      controlOpContext
			resp    daemon.ControlResponse
			written int
		}{
			{controlOpContext{Op: daemon.ControlOpPlanShow}, atLimit, maxControlRespBytes},
			{controlOpContext{Op: daemon.ControlOpPlanShow}, over, 0},
			{controlOpContext{Op: daemon.ControlOpStatus}, over, 0},
			{controlOpContext{Op: daemon.ControlOpRequestClarify}, over, maxControlRespBytes + 1},
		}
		for _, tc := range cases {
			recorder := &frameRecorder{}
			write(recorder, tc.op, tc.resp)
			if recorder.written.Len() != tc.written {
				t.Errorf("%s writer for %q wrote %d bytes, want %d",
					name, tc.op.Op, recorder.written.Len(), tc.written)
			}
		}
	}
	recorder := &frameRecorder{}
	writeControlBadRequest(recorder, controlOpContext{})
	if !strings.Contains(recorder.written.String(), daemon.ControlReasonBadRequest) {
		t.Errorf("bad request writer wrote %q", recorder.written.String())
	}
}

// oversizedStub answers every operation and rejection with one prepared response.
type oversizedStub struct{ reply daemon.ControlResponse }

func (h oversizedStub) HandleControl(context.Context, daemon.ControlRequest) daemon.ControlResponse {
	return h.reply
}

func (h oversizedStub) RejectControl(context.Context, daemon.PeerIdentity, string, string) daemon.ControlResponse {
	return h.reply
}

func assertPathsUseOpLimit(t *testing.T) {
	t.Helper()
	const read = `{"v":1,"op":"portal.file.read","portal":"docs","grant_id":"grant-1","path":"guide.md"}`
	over := oversizedStub{sizedResponse(t, maxControlRespBytes+1)}
	cases := []struct {
		name, line string
		foreign    bool
		written    int
	}{
		{"default path", `{"v":1,"op":"status"}`, false, 0},
		{"foreign path", `{"v":1,"op":"status"}`, true, 0},
		{"rejected portal line", `{"v":1,"op":"portal.activate"}`, false, 0},
		{"portal read path", read, false, maxControlRespBytes + 1},
	}
	for _, tc := range cases {
		reply := rawControlReply(t, serveControlTest(t, over, tc.foreign), tc.line)
		if len(reply) != tc.written {
			t.Errorf("%s gave %d bytes, want %d", tc.name, len(reply), tc.written)
		}
	}
}

func assertBusyAnswer(t *testing.T) {
	t.Helper()
	rt := servePortalControlTest(t, false)
	var dialer net.Dialer
	socket := filepath.Join(rt.path, SocketFileName)
	// These connections send nothing, so each one holds a handler until the test closes it.
	for range maxControlConns {
		conn, err := dialer.DialContext(t.Context(), unixNetwork, socket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
	}
	conn, err := dialer.DialContext(t.Context(), unixNetwork, socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var resp daemon.ControlResponse
	if err = json.NewDecoder(conn).Decode(&resp); err != nil || resp.Reason != daemon.ControlReasonBusy {
		t.Fatalf("over the connection limit = %+v, %v", resp, err)
	}
}

func TestPlanControlServerForeignPeerRefused(t *testing.T) {
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	stub := &planServerStub{uid: uid}
	rt := serveControlTest(t, stub, true)
	for _, line := range []string{planPeerShow, planPeerApprove} {
		resp := exchangePortalControlLine(t, rt, line)
		if resp.OK || resp.Reason != daemon.ControlReasonUnauthorized || resp.TraceID != "" || resp.Plan != nil {
			t.Errorf("foreign peer %s = %+v", line, resp)
		}
	}
	if ops, _ := stub.observed(); len(ops) != 0 {
		t.Fatalf("a foreign peer reached the plan handler: %q", ops)
	}
}

// planExchangeResult is what one client call sent, set on its connection and returned.
type planExchangeResult struct {
	line []byte
	seen frameRecorder
	resp daemon.ControlResponse
	err  error
}

// planExchange runs one client call against a peer that reads one line and answers with reply.
func planExchange(t *testing.T, reply []byte, call planCall) planExchangeResult {
	t.Helper()
	server, clientConn := net.Pipe()
	received := make(chan []byte, 1)
	go func() {
		got, _ := bufio.NewReader(server).ReadBytes('\n')
		received <- got
		// A write fails when the client stops reading at its limit.
		_, _ = server.Write(reply)
		_ = server.Close()
	}()
	recorder := &deadlineRecorder{Conn: clientConn}
	resp, err := call(&Client{conn: recorder})
	_ = clientConn.Close()
	return planExchangeResult{line: <-received, seen: recorder.seen, resp: resp, err: err}
}

// deadlineRecorder passes every operation through and records the deadlines.
type deadlineRecorder struct {
	net.Conn
	seen frameRecorder
}

func (r *deadlineRecorder) SetReadDeadline(d time.Time) error {
	r.seen.readDeadline = d
	return r.Conn.SetReadDeadline(d)
}

func (r *deadlineRecorder) SetWriteDeadline(d time.Time) error {
	r.seen.writeDeadline = d
	return r.Conn.SetWriteDeadline(d)
}

func planReplyLine(t *testing.T, resp daemon.ControlResponse) []byte {
	t.Helper()
	encoded, err := daemon.EncodeControlResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestPlanClientPlanShowAndApprove(t *testing.T) {
	result := testPlanResult()
	success := daemon.ControlResponse{Version: daemon.ControlProtocolVersion, OK: true, Plan: &result}
	show := func(c *Client) (daemon.ControlResponse, error) { return c.PlanShow(t.Context(), planPeerRunID) }
	approve := func(c *Client) (daemon.ControlResponse, error) {
		return c.PlanApprove(t.Context(), planPeerRunID, planTestDigest, "approve-1")
	}

	t.Run("frames and deadline", func(t *testing.T) {
		assertPlanClientFrames(t, planReplyLine(t, success), show, approve)
	})
	t.Run("strict replies", func(t *testing.T) { assertPlanClientReplies(t, success, show) })
	t.Run("an oversized request is not sent", func(t *testing.T) {
		recorder := &frameRecorder{}
		long := strings.Repeat("r", daemon.MaxPlanControlRequestBytes)
		_, err := (&Client{conn: recorder}).PlanApprove(t.Context(), planPeerRunID, planTestDigest, long)
		if !errors.Is(err, ErrControlUnavailable) || recorder.written.Len() != 0 {
			t.Fatalf("got %v after %d bytes", err, recorder.written.Len())
		}
	})
	t.Run("a missing client and a canceled context", func(t *testing.T) {
		if _, err := (*Client)(nil).PlanShow(t.Context(), planPeerRunID); !errors.Is(err, ErrControlUnavailable) {
			t.Errorf("nil client show = %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		server, clientConn := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = clientConn.Close() }()
		go func() {
			_, _ = bufio.NewReader(server).ReadBytes('\n')
			cancel()
		}()
		if _, err := (&Client{conn: clientConn}).PlanShow(ctx, planPeerRunID); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled show = %v", err)
		}
		if _, err := (&Client{conn: clientConn}).PlanApprove(
			ctx, planPeerRunID, planTestDigest, "approve-1"); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled approve = %v", err)
		}
	})
	t.Run("through the endpoint", func(t *testing.T) { assertPlanClientEndpoint(t, success, show, approve) })
}

type planCall = func(*Client) (daemon.ControlResponse, error)

func assertPlanClientFrames(t *testing.T, reply []byte, show, approve planCall) {
	t.Helper()
	cases := []struct {
		call    planCall
		members []string
		want    daemon.ControlRequest
	}{
		{show, []string{"op", "run_id", "v"}, daemon.ControlRequest{
			Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanShow, RunID: planPeerRunID,
		}},
		{approve, []string{"op", "plan_digest", "request_id", "run_id", "v"}, daemon.ControlRequest{
			Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanApprove, RunID: planPeerRunID,
			PlanDigest: planTestDigest, RequestID: "approve-1",
		}},
	}
	for _, tc := range cases {
		start := time.Now()
		got := planExchange(t, reply, tc.call)
		end := time.Now()
		if got.err != nil || !got.resp.OK || got.resp.Plan == nil || *got.resp.Plan != testPlanResult() {
			t.Fatalf("%s = %+v, %v", tc.want.Op, got.resp, got.err)
		}
		var members map[string]any
		if err := json.Unmarshal(got.line, &members); err != nil {
			t.Fatal(err)
		}
		if sent := slices.Sorted(maps.Keys(members)); !slices.Equal(sent, tc.members) {
			t.Errorf("%s sent members %q, want %q", tc.want.Op, sent, tc.members)
		}
		if decoded, ok := daemon.DecodeControlRequest(got.line); !ok || !reflect.DeepEqual(decoded, tc.want) {
			t.Errorf("%s frame decodes to %+v, %t", tc.want.Op, decoded, ok)
		}
		assertPlanDeadlines(t, tc.want.Op, got.seen, start, end)
	}
}

// assertPlanDeadlines checks that both connection deadlines are the plan deadline from the time of the call.
func assertPlanDeadlines(t *testing.T, op string, seen frameRecorder, start, end time.Time) {
	t.Helper()
	for name, deadline := range map[string]time.Time{"read": seen.readDeadline, "write": seen.writeDeadline} {
		early, late := start.Add(daemon.PlanControlDeadline), end.Add(daemon.PlanControlDeadline)
		if deadline.Before(early) || deadline.After(late) {
			t.Errorf("%s %s deadline is %v after the start", op, name, deadline.Sub(start))
		}
	}
}

func assertPlanClientReplies(t *testing.T, success daemon.ControlResponse, show planCall) {
	t.Helper()
	line := strings.TrimSuffix(string(planReplyLine(t, success)), "\n")
	open := strings.TrimSuffix(line, "}")
	refusal := daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion, Reason: daemon.PlanReasonStateConflict, Message: "conflict",
		TraceID: "trace-1",
	}
	accepted := map[string]string{
		"success":           line,
		"refusal":           strings.TrimSuffix(string(planReplyLine(t, refusal)), "\n"),
		"at the line limit": line + strings.Repeat(" ", daemon.MaxPlanControlResponseBytes-len(line)-1),
	}
	for name, reply := range accepted {
		if got := planExchange(t, []byte(reply+"\n"), show); got.err != nil || got.resp.OK == (got.resp.Reason != "") {
			t.Errorf("%s = %+v, %v", name, got.resp, got.err)
		}
	}
	refused := map[string]string{
		"unknown member":          open + `,"extra":1}`,
		"unknown plan member":     strings.Replace(line, `"plan":{`, `"plan":{"extra":1,`, 1),
		"duplicate member":        open + `,"ok":true}`,
		"wrong version":           strings.Replace(line, `"v":1`, `"v":2`, 1),
		"missing version":         strings.Replace(line, `"v":1,`, ``, 1),
		"success without a plan":  `{"v":1,"ok":true}`,
		"success with a reason":   open + `,"reason":"store_error"}`,
		"success with a message":  open + `,"message":"note"}`,
		"success with status":     open + `,"status":{}}`,
		"success with a result":   open + `,"result":{}}`,
		"success with an attempt": open + `,"attempt":{}}`,
		"success with questions":  open + `,"questions":[]}`,
		"success with a round":    open + `,"round":1}`,
		"refusal without reason":  `{"v":1,"ok":false}`,
		"refusal with a plan":     strings.Replace(line, `"ok":true`, `"ok":false,"reason":"store_error"`, 1),
		"not an object":           `[]`,
		"malformed":               `{"v":1`,
		"over the line limit":     line + strings.Repeat(" ", daemon.MaxPlanControlResponseBytes-len(line)),
		"second value":            line + `{}`,
	}
	for name, reply := range refused {
		if got := planExchange(t, []byte(reply+"\n"), show); !errors.Is(got.err, ErrControlUnavailable) {
			t.Errorf("%s = %+v, %v, want unavailable", name, got.resp, got.err)
		}
	}
	if got := planExchange(t, []byte(line), show); !errors.Is(got.err, ErrControlUnavailable) {
		t.Errorf("a reply without a newline = %+v, %v", got.resp, got.err)
	}
}

func assertPlanClientEndpoint(t *testing.T, success daemon.ControlResponse, show, approve planCall) {
	t.Helper()
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	stub := &planServerStub{uid: uid, reply: success}
	rt := serveControlTest(t, stub, false)
	for _, call := range []planCall{show, approve} {
		client, err := rt.Dial(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		resp, err := call(client)
		_ = client.Close()
		if err != nil || resp.Plan == nil || *resp.Plan != testPlanResult() {
			t.Fatalf("exchange = %+v, %v", resp, err)
		}
	}
	if ops, _ := stub.observed(); !slices.Equal(ops, []string{daemon.ControlOpPlanShow, daemon.ControlOpPlanApprove}) {
		t.Fatalf("the handler received %q", ops)
	}
}

func TestRunReverifyClientStrictReplies(t *testing.T) {
	const requestID = "reverify-1"
	result := daemon.RunReverifyResult{
		RunID: planPeerRunID, RequestID: requestID, State: leaf.RunStateVerifying,
		BaseSHA: strings.Repeat("1", 40), PreviousTreeHash: strings.Repeat("a", 40),
		NewTreeHash: strings.Repeat("b", 40), ReverifiedBy: "uid:1000",
		ReverifiedAt: "2026-12-20T10:00:00.000Z",
	}
	success := daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion, OK: true, Reverify: &result,
	}
	call := func(c *Client) (daemon.ControlResponse, error) {
		return c.RunReverify(t.Context(), leaf.RunID(planPeerRunID), requestID)
	}
	line := strings.TrimSuffix(string(planReplyLine(t, success)), "\n")
	open := strings.TrimSuffix(line, "}")
	refusal := daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion, Reason: daemon.PlanReasonStateConflict,
	}
	for name, reply := range map[string]string{
		"success": line,
		"refusal": strings.TrimSuffix(string(planReplyLine(t, refusal)), "\n"),
	} {
		got := planExchange(t, []byte(reply+"\n"), call)
		if got.err != nil || got.resp.OK == (got.resp.Reason != "") {
			t.Errorf("%s = %+v, %v", name, got.resp, got.err)
		}
		if got.resp.OK && (got.resp.Reverify == nil || got.resp.Reverify.RunID != planPeerRunID ||
			got.resp.Reverify.RequestID != requestID) {
			t.Errorf("%s reverify binding = %+v", name, got.resp.Reverify)
		}
	}
	refused := map[string]string{
		"unknown member":          open + `,"extra":1}`,
		"unknown reverify member": strings.Replace(line, `"reverify":{`, `"reverify":{"extra":1,`, 1),
		"duplicate member":        open + `,"ok":true}`,
		"wrong version":           strings.Replace(line, `"v":1`, `"v":2`, 1),
		"success without object":  `{"v":1,"ok":true}`,
		"success with a reason":   open + `,"reason":"store_error"}`,
		"success with a message":  open + `,"message":"note"}`,
		"success with status":     open + `,"status":{}}`,
		"success with plan":       open + `,"plan":{}}`,
		"refusal without reason":  `{"v":1,"ok":false}`,
		"refusal with an object":  strings.Replace(line, `"ok":true`, `"ok":false,"reason":"store_error"`, 1),
		"wrong run id": strings.Replace(line, `"run_id":"`+planPeerRunID+`"`,
			`"run_id":"11111111-2222-4333-8444-555555555556"`, 1),
		"wrong request id": strings.Replace(line, `"request_id":"`+requestID+`"`,
			`"request_id":"reverify-2"`, 1),
		"not an object": `[]`,
		"malformed":     `{"v":1`,
	}
	for name, reply := range refused {
		if got := planExchange(t, []byte(reply+"\n"), call); !errors.Is(got.err, ErrControlUnavailable) {
			t.Errorf("%s = %+v, %v, want unavailable", name, got.resp, got.err)
		}
	}
}

func TestPlanClientRejectAndRevise(t *testing.T) {
	result := testPlanResult()
	success := daemon.ControlResponse{Version: daemon.ControlProtocolVersion, OK: true, Plan: &result}
	reject := func(c *Client) (daemon.ControlResponse, error) {
		return c.PlanReject(t.Context(), planPeerRunID, planTestDigest, "reject-1")
	}
	revise := func(c *Client) (daemon.ControlResponse, error) {
		return c.PlanRevise(t.Context(), planPeerRunID, planTestDigest, "split step two", "revise-1")
	}
	t.Run("frames and deadline", func(t *testing.T) {
		assertPlanClientRejectReviseFrames(t, success, reject, revise)
	})
	t.Run("strict replies", func(t *testing.T) {
		assertPlanClientReplies(t, success, reject)
		assertPlanClientReplies(t, success, revise)
	})
	t.Run("reply binding", func(t *testing.T) {
		assertPlanClientRejectReviseBinding(t, reject, revise)
	})
	t.Run("oversized request is not sent", func(t *testing.T) {
		assertPlanClientRejectReviseOversized(t)
	})
	t.Run("through the endpoint", func(t *testing.T) {
		assertPlanClientRejectReviseEndpoint(t, success, reject, revise)
	})
}

func assertPlanClientRejectReviseFrames(
	t *testing.T, success daemon.ControlResponse, reject, revise planCall,
) {
	t.Helper()
	cases := []struct {
		call    planCall
		members []string
		want    daemon.ControlRequest
	}{
		{
			reject,
			[]string{"op", "plan_digest", "request_id", "run_id", "v"},
			daemon.ControlRequest{
				Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanReject,
				RunID: planPeerRunID, PlanDigest: planTestDigest, RequestID: "reject-1",
			},
		},
		{
			revise,
			[]string{"feedback", "op", "plan_digest", "request_id", "run_id", "v"},
			daemon.ControlRequest{
				Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanRevise,
				RunID: planPeerRunID, PlanDigest: planTestDigest, RequestID: "revise-1",
				Feedback: "split step two",
			},
		},
	}
	for _, tc := range cases {
		start := time.Now()
		got := planExchange(t, planReplyLine(t, success), tc.call)
		end := time.Now()
		if got.err != nil || !got.resp.OK || got.resp.Plan == nil || *got.resp.Plan != testPlanResult() {
			t.Fatalf("%s = %+v, %v", tc.want.Op, got.resp, got.err)
		}
		var members map[string]any
		if err := json.Unmarshal(got.line, &members); err != nil {
			t.Fatal(err)
		}
		if sent := slices.Sorted(maps.Keys(members)); !slices.Equal(sent, tc.members) {
			t.Errorf("%s sent members %q, want %q", tc.want.Op, sent, tc.members)
		}
		if decoded, ok := daemon.DecodeControlRequest(got.line); !ok || !reflect.DeepEqual(decoded, tc.want) {
			t.Errorf("%s frame decodes to %+v, %t", tc.want.Op, decoded, ok)
		}
		assertPlanDeadlines(t, tc.want.Op, got.seen, start, end)
	}
}

func assertPlanClientRejectReviseBinding(t *testing.T, reject, revise planCall) {
	t.Helper()
	otherRun := testPlanResult()
	otherRun.RunID = leaf.RunID("99999999-2222-4333-8444-555555555555")
	otherDigest := testPlanResult()
	otherDigest.PlanDigest = leaf.Digest(strings.Repeat("b", 64))
	reply := func(result daemon.PlanResult) []byte {
		return planReplyLine(t, daemon.ControlResponse{
			Version: daemon.ControlProtocolVersion, OK: true, Plan: &result,
		})
	}
	mismatched := []struct {
		name string
		call planCall
		line []byte
	}{
		{"reject: another run ID", reject, reply(otherRun)},
		{"reject: another plan digest", reject, reply(otherDigest)},
		{"revise: another run ID", revise, reply(otherRun)},
		{"revise: another plan digest", revise, reply(otherDigest)},
	}
	for _, tc := range mismatched {
		t.Run(tc.name, func(t *testing.T) {
			got := planExchange(t, tc.line, tc.call)
			if !errors.Is(got.err, ErrControlUnavailable) || got.resp.OK || got.resp.Plan != nil {
				t.Fatalf("mismatched reply = %+v, %v, want unavailable", got.resp, got.err)
			}
		})
	}
}

func assertPlanClientRejectReviseOversized(t *testing.T) {
	t.Helper()
	long := strings.Repeat("r", daemon.MaxPlanControlRequestBytes)
	recorder := &frameRecorder{}
	client := &Client{conn: recorder}
	if _, err := client.PlanReject(t.Context(), planPeerRunID, planTestDigest, long); !errors.Is(
		err, ErrControlUnavailable,
	) {
		t.Errorf("oversized reject = %v, want unavailable", err)
	}
	if _, err := client.PlanRevise(
		t.Context(), planPeerRunID, planTestDigest, long, "revise-1",
	); !errors.Is(err, ErrControlUnavailable) {
		t.Errorf("oversized revise = %v, want unavailable", err)
	}
	if recorder.written.Len() != 0 {
		t.Fatalf("wrote %d bytes for oversized requests", recorder.written.Len())
	}
}

func assertPlanClientRejectReviseEndpoint(
	t *testing.T, success daemon.ControlResponse, reject, revise planCall,
) {
	t.Helper()
	uid, ok := EffectiveUID()
	if !ok {
		t.Fatal("cannot read peer UID")
	}
	stub := &planServerStub{uid: uid, reply: success}
	rt := serveControlTest(t, stub, false)
	for _, call := range []planCall{reject, revise} {
		client, err := rt.Dial(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		resp, err := call(client)
		_ = client.Close()
		if err != nil || resp.Plan == nil || *resp.Plan != testPlanResult() {
			t.Fatalf("exchange = %+v, %v", resp, err)
		}
	}
	if ops, _ := stub.observed(); !slices.Equal(
		ops, []string{daemon.ControlOpPlanReject, daemon.ControlOpPlanRevise},
	) {
		t.Fatalf("the handler received %q", ops)
	}
}

func TestDialDeadlineFollowsContext(t *testing.T) {
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	bound := time.Duration(controlMessageDeadline) * time.Second
	shorter := 1500 * time.Millisecond
	ctxFor := func(deadline time.Time) context.Context {
		ctx, cancel := context.WithDeadline(t.Context(), deadline)
		t.Cleanup(cancel)
		return ctx
	}
	cases := []struct {
		name string
		ctx  context.Context
		want time.Duration
	}{
		{"no deadline uses the named bound", t.Context(), bound},
		{"shorter deadline wins", ctxFor(now.Add(shorter)), shorter},
		{"longer deadline uses the named bound", ctxFor(now.Add(bound + time.Second)), bound},
		{"expired deadline gives no timeout", ctxFor(now), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := dialTimeout(tc.ctx, now); got != tc.want {
				t.Fatalf("dialTimeout = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlanClientRejectsMismatchedPlanReply(t *testing.T) {
	otherRun := testPlanResult()
	otherRun.RunID = leaf.RunID("99999999-2222-4333-8444-555555555555")
	otherDigest := testPlanResult()
	otherDigest.PlanDigest = leaf.Digest(strings.Repeat("b", 64))
	reply := func(result daemon.PlanResult) []byte {
		return planReplyLine(t, daemon.ControlResponse{
			Version: daemon.ControlProtocolVersion, OK: true, Plan: &result,
		})
	}
	show := func(c *Client) (daemon.ControlResponse, error) {
		return c.PlanShow(t.Context(), planPeerRunID)
	}
	approve := func(c *Client) (daemon.ControlResponse, error) {
		return c.PlanApprove(t.Context(), planPeerRunID, planTestDigest, "approve-1")
	}
	for name, call := range map[string]planCall{"show": show, "approve": approve} {
		got := planExchange(t, reply(testPlanResult()), call)
		if got.err != nil || got.resp.Plan == nil || *got.resp.Plan != testPlanResult() {
			t.Errorf("%s matching reply = %+v, %v", name, got.resp, got.err)
		}
	}
	mismatched := []struct {
		name string
		call planCall
		line []byte
	}{
		{"show: another run ID", show, reply(otherRun)},
		{"approve: another run ID", approve, reply(otherRun)},
		{"approve: another plan digest", approve, reply(otherDigest)},
	}
	for _, tc := range mismatched {
		t.Run(tc.name, func(t *testing.T) {
			got := planExchange(t, tc.line, tc.call)
			if !errors.Is(got.err, ErrControlUnavailable) || got.resp.OK || got.resp.Plan != nil {
				t.Fatalf("mismatched reply = %+v, %v, want unavailable", got.resp, got.err)
			}
		})
	}
}
