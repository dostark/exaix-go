//go:build linux

package daemonhost

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

// Endpoint owns the authenticated local Unix socket listener for one daemon instance.
type Endpoint struct {
	listener  *net.UnixListener
	rtDir     *RuntimeDir
	owner     uint32
	sem       chan struct{}
	closeOnce sync.Once
	holdMu    sync.Mutex
	holdConn  net.Conn
}

// Client is a connected local control client over the Unix domain socket.
type Client struct {
	conn net.Conn
}

// EffectiveUID returns the process effective UID as uint32 on Linux.
func EffectiveUID() (uint32, bool) {
	return effectiveUID()
}

// Listen removes any verified stale socket owned by the effective user and binds daemon.sock with mode 0600.
func (d *RuntimeDir) Listen(owner uint32) (*Endpoint, error) {
	if d == nil || d.root == nil {
		return nil, ErrRuntimeDirUnsafe
	}
	sockPath := filepath.Join(d.path, SocketFileName)
	if len(sockPath) > maxSocketPathBytes {
		return nil, ErrEndpointPathTooLong
	}
	uid, ok := effectiveUID()
	if !ok {
		return nil, ErrEndpointUnsafe
	}
	if err := removeStaleSocket(d.root, uid); err != nil {
		return nil, err
	}
	addr := &net.UnixAddr{Name: sockPath, Net: unixNetwork}
	listener, err := net.ListenUnix(unixNetwork, addr)
	if err != nil {
		return nil, ErrEndpointUnsafe
	}
	listener.SetUnlinkOnClose(false)
	if err := os.Chmod(sockPath, socketFileMode); err != nil {
		_ = listener.Close()
		_ = d.root.Remove(SocketFileName)
		return nil, ErrEndpointUnsafe
	}
	return &Endpoint{
		listener: listener,
		rtDir:    d,
		owner:    owner,
		sem:      make(chan struct{}, maxControlConns),
	}, nil
}

func removeStaleSocket(rtRoot *os.Root, uid uint32) error {
	info, err := rtRoot.Lstat(SocketFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrEndpointUnsafe
	}
	if info.Mode()&fs.ModeType != fs.ModeSocket {
		return ErrEndpointUnsafe
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uid {
		return ErrEndpointUnsafe
	}
	if err := rtRoot.Remove(SocketFileName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ErrEndpointUnsafe
	}
	return nil
}

// Serve accepts local control connections until ctx is canceled or Close is called, waiting for active handlers.
func (e *Endpoint) Serve(ctx context.Context, handler daemon.Handler) error {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = e.listener.Close()
		case <-done:
		}
	}()
	var wg sync.WaitGroup
	defer func() {
		close(done)
		wg.Wait()
	}()
	for {
		conn, err := e.listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		select {
		case e.sem <- struct{}{}:
			wg.Add(1)
			go func(c *net.UnixConn) {
				defer wg.Done()
				defer func() { <-e.sem }()
				e.handleConn(ctx, c, handler)
			}(conn)
		default:
			writeBusyAndClose(conn)
		}
	}
}

func (e *Endpoint) handleConn(ctx context.Context, conn *net.UnixConn, handler daemon.Handler) {
	keepOpen := false
	defer func() {
		if !keepOpen {
			_ = conn.Close()
		}
	}()
	peerUID, ok := readPeerUID(conn)
	if !ok || peerUID != e.owner {
		resp := handler.HandleControl(ctx, daemon.ControlRequest{
			Version: daemon.ControlProtocolVersion,
			Op:      daemon.ControlOpUnauthorized,
		})
		writeControlResponse(conn, controlOpContext{Op: daemon.ControlOpUnauthorized}, resp)
		drainRejectedRequest(conn)
		return
	}
	line, ok := readControlLine(conn, maxRequestSubmitBytes)
	if !ok {
		writeControlBadRequest(conn, controlOpContext{})
		return
	}
	req, valid := daemon.DecodeControlRequest(line)
	peer := daemon.PeerIdentity{UID: peerUID}
	if !valid {
		rejectOwnerControlLine(ctx, conn, handler, peer, line)
		return
	}
	req.Peer = peer
	if len(line) > controlRequestLimit(req) {
		writeControlBadRequest(conn, controlOpForRequest(req))
		return
	}
	keepOpen = e.serveRequest(ctx, conn, handler, req)
}

// serveRequest dispatches one request of the owner under the deadline of its operation.
// It reports whether the connection stays open.
func (e *Endpoint) serveRequest(
	ctx context.Context, conn *net.UnixConn, handler daemon.Handler, req daemon.ControlRequest,
) bool {
	op := controlOpForRequest(req)
	switch {
	case daemon.IsPlanControlOp(req.Op):
		planCtx, cancel := context.WithTimeout(ctx, daemon.PlanControlDeadline)
		defer cancel()
		writePlanControlResponse(planCtx, conn, op, handler.HandleControl(planCtx, req))
	case daemon.IsPortalControlOp(req.Op) || req.Op == daemon.ControlOpRequestSubmit ||
		req.Op == daemon.ControlOpRequestClarify:
		portalCtx, cancel := context.WithTimeout(ctx, daemon.PortalControlDeadline)
		defer cancel()
		writePortalControlResponse(portalCtx, conn, op, handler.HandleControl(portalCtx, req))
	case req.Op == daemon.ControlOpAttemptRun:
		serveAttemptRun(ctx, conn, handler, req)
	default:
		resp := handler.HandleControl(ctx, req)
		writeControlResponse(conn, op, resp)
		if req.Op == daemon.ControlOpStop && resp.OK {
			e.holdStopConn(conn)
			return true
		}
	}
	return false
}

// serveAttemptRun applies the attempt deadline and cancels the attempt when the peer closes the connection.
func serveAttemptRun(ctx context.Context, conn net.Conn, handler daemon.Handler, req daemon.ControlRequest) {
	limit := attemptExchangeLimit(*req.Attempt)
	attemptCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return
	}
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		var probe [1]byte
		_, _ = conn.Read(probe[:])
		cancel()
	}()
	resp := handler.HandleControl(attemptCtx, req)
	_ = conn.SetReadDeadline(time.Now())
	<-watched
	writeControlFrameAt(conn, resp, effectiveDeadline(attemptCtx, limit), controlResponseLimit(req))
}

// attemptExchangeLimit is the attempt.run exchange deadline for the request's timeout.
func attemptExchangeLimit(req daemon.AttemptRunRequest) time.Duration {
	return daemon.AttemptControlDeadline(req.EffectiveTimeout())
}

func rejectOwnerControlLine(
	ctx context.Context, conn net.Conn, handler daemon.Handler, peer daemon.PeerIdentity, line []byte,
) {
	op, ok := daemon.RejectedPortalOp(line)
	if !ok {
		writeControlBadRequest(conn, controlOpContext{})
		return
	}
	reason := daemon.ControlReasonBadRequest
	if op == daemon.ControlOpUnknownPortal {
		reason = daemon.ControlReasonUnregisteredAction
	}
	portalCtx, cancel := context.WithTimeout(ctx, daemon.PortalControlDeadline)
	defer cancel()
	resp := handler.RejectControl(portalCtx, peer, op, reason)
	writePortalControlResponse(portalCtx, conn, controlOpContext{Op: op}, resp)
}

func writeControlBadRequest(conn net.Conn, op controlOpContext) {
	writeControlResponse(conn, op, daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion, Reason: daemon.ControlReasonBadRequest,
	})
}

func (e *Endpoint) holdStopConn(conn net.Conn) {
	e.holdMu.Lock()
	prev := e.holdConn
	e.holdConn = conn
	e.holdMu.Unlock()
	if prev != nil {
		_ = prev.Close()
	}
}

// ReleaseStopHold closes any accepted stop connection after the workspace lock has been released.
func (e *Endpoint) ReleaseStopHold() {
	if e == nil {
		return
	}
	e.holdMu.Lock()
	conn := e.holdConn
	e.holdConn = nil
	e.holdMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func writeBusyAndClose(conn *net.UnixConn) {
	defer func() { _ = conn.Close() }()
	writeControlResponseWithLimit(conn, controlOpContext{}, daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion,
		OK:      false,
		Reason:  daemon.ControlReasonBusy,
	}, time.Duration(busyWriteDeadlineMs)*time.Millisecond)
}

func readPeerUID(conn *net.UnixConn) (uint32, bool) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, false
	}
	var (
		uid   uint32
		valid bool
	)
	ctrlErr := raw.Control(func(fd uintptr) {
		// #nosec G115 -- File descriptors returned by net.UnixConn fit in int on Linux.
		cred, optErr := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if optErr == nil {
			uid = cred.Uid
			valid = true
		}
	})
	if ctrlErr != nil || !valid {
		return 0, false
	}
	return uid, true
}

func readControlLine(conn net.Conn, maxBytes int) ([]byte, bool) {
	deadline := time.Now().Add(time.Duration(controlMessageDeadline) * time.Second)
	return readControlLineWithDeadline(conn, maxBytes, deadline)
}

// drainRejectedRequest consumes the peer request so the close does not reset the sent refusal.
func drainRejectedRequest(conn net.Conn) {
	deadline := time.Now().Add(time.Duration(foreignDrainMs) * time.Millisecond)
	_, _ = readControlLineWithDeadline(conn, maxPortalRequestBytes, deadline)
}

func writeControlResponse(conn net.Conn, op controlOpContext, resp daemon.ControlResponse) {
	writeControlResponseWithLimit(conn, op, resp, time.Duration(controlMessageDeadline)*time.Second)
}

func writeControlResponseWithLimit(
	conn net.Conn, op controlOpContext, resp daemon.ControlResponse, timeout time.Duration,
) {
	writeControlResponseAt(conn, op, resp, time.Now().Add(timeout))
}

func writePortalControlResponse(
	ctx context.Context, conn net.Conn, op controlOpContext, resp daemon.ControlResponse,
) {
	writeControlResponseAt(conn, op, resp, effectiveDeadline(ctx, daemon.PortalControlDeadline))
}

func writePlanControlResponse(
	ctx context.Context, conn net.Conn, op controlOpContext, resp daemon.ControlResponse,
) {
	writeControlResponseAt(conn, op, resp, effectiveDeadline(ctx, daemon.PlanControlDeadline))
}

func writeControlResponseAt(
	conn net.Conn, op controlOpContext, resp daemon.ControlResponse, deadline time.Time,
) {
	writeControlFrameAt(conn, resp, deadline, controlResponseLimitForOp(op))
}

// writeControlFrameAt writes one response of at most maxBytes. It writes nothing for a limit that is not
// positive.
func writeControlFrameAt(conn net.Conn, resp daemon.ControlResponse, deadline time.Time, maxBytes int) {
	if maxBytes <= 0 {
		return
	}
	encoded, err := daemon.EncodeControlResponse(resp)
	if err != nil || len(encoded) > maxBytes {
		return
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return
	}
	_, _ = conn.Write(encoded)
}

// Close closes the listener and removes daemon.sock through the verified runtime directory handle.
func (e *Endpoint) Close() error {
	if e == nil {
		return nil
	}
	var closeErr error
	e.closeOnce.Do(func() {
		if e.listener != nil {
			closeErr = e.listener.Close()
		}
		if e.rtDir != nil && e.rtDir.root != nil {
			_ = e.rtDir.root.Remove(SocketFileName)
		}
	})
	return closeErr
}

// Dial connects to daemon.sock inside the verified runtime directory.
func (d *RuntimeDir) Dial(ctx context.Context) (*Client, error) {
	if d == nil || d.root == nil {
		return nil, ErrRuntimeDirUnsafe
	}
	sockPath := filepath.Join(d.path, SocketFileName)
	if len(sockPath) > maxSocketPathBytes {
		return nil, ErrEndpointPathTooLong
	}
	info, err := d.root.Lstat(SocketFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotRunning
	}
	if err != nil || info.Mode()&fs.ModeType != fs.ModeSocket {
		return nil, ErrEndpointUnsafe
	}
	uid, uidOK := effectiveUID()
	stat, statOK := info.Sys().(*syscall.Stat_t)
	if !uidOK || !statOK || stat.Uid != uid {
		return nil, ErrEndpointUnsafe
	}
	dialer := net.Dialer{Timeout: dialTimeout(ctx, time.Now())}
	conn, err := dialer.DialContext(ctx, unixNetwork, sockPath)
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotRunning
		}
		return nil, ErrEndpointUnsafe
	}
	return &Client{conn: conn}, nil
}

// dialTimeout bounds a dial by the message deadline and any shorter context deadline.
func dialTimeout(ctx context.Context, now time.Time) time.Duration {
	limit := time.Duration(controlMessageDeadline) * time.Second
	deadline, ok := ctx.Deadline()
	if !ok {
		return limit
	}
	remaining := deadline.Sub(now)
	if remaining <= 0 {
		return 0
	}
	if remaining < limit {
		return remaining
	}
	return limit
}

// Status sends one status request and decodes the bounded control response.
func (c *Client) Status(ctx context.Context) (daemon.ControlResponse, error) {
	if err := ctx.Err(); err != nil {
		return daemon.ControlResponse{}, err
	}
	if c == nil || c.conn == nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()

	return c.exchangeRequest(ctx, daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion,
		Op:      daemon.ControlOpStatus,
	}, time.Duration(controlMessageDeadline)*time.Second)
}

// ConfigReload asks the daemon to reload its startup config file.
func (c *Client) ConfigReload(ctx context.Context) (daemon.ControlResponse, error) {
	if err := ctx.Err(); err != nil {
		return daemon.ControlResponse{}, err
	}
	if c == nil || c.conn == nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()
	return c.exchangeRequest(ctx, daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion,
		Op:      daemon.ControlOpConfigReload,
	}, time.Duration(controlMessageDeadline)*time.Second)
}

// Stop sends one stop request for instanceID, reads the initial reply under 5s, and waits for EOF under stopLimit.
func (c *Client) Stop(
	ctx context.Context, instanceID string, stopLimit time.Duration,
) (daemon.ControlResponse, error) {
	if err := ctx.Err(); err != nil {
		return daemon.ControlResponse{}, err
	}
	if c == nil || c.conn == nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()

	resp, err := c.exchangeRequest(ctx, daemon.ControlRequest{
		Version:    daemon.ControlProtocolVersion,
		Op:         daemon.ControlOpStop,
		InstanceID: instanceID,
	}, time.Duration(controlMessageDeadline)*time.Second)
	if err != nil || !resp.OK {
		return resp, err
	}
	return resp, waitConnEOF(ctx, c.conn, stopLimit)
}

// Portal sends one portal request with the portal deadline.
func (c *Client) Portal(ctx context.Context, req daemon.ControlRequest) (daemon.ControlResponse, error) {
	if err := ctx.Err(); err != nil {
		return daemon.ControlResponse{}, err
	}
	if c == nil || c.conn == nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()

	req.Version = daemon.ControlProtocolVersion
	return c.exchangeRequest(ctx, req, daemon.PortalControlDeadline)
}

// RequestSubmit sends one portal-bound request with the portal deadline.
func (c *Client) RequestSubmit(ctx context.Context, req daemon.ControlRequest) (daemon.ControlResponse, error) {
	if err := ctx.Err(); err != nil {
		return daemon.ControlResponse{}, err
	}
	if c == nil || c.conn == nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()
	req.Version = daemon.ControlProtocolVersion
	return c.exchangeRequest(ctx, req, daemon.PortalControlDeadline)
}

// RequestClarify sends one request.clarify operation with the portal deadline.
func (c *Client) RequestClarify(ctx context.Context, req daemon.ControlRequest) (daemon.ControlResponse, error) {
	return c.RequestSubmit(ctx, req)
}

// PlanShow asks the daemon for the stored plan of one run.
func (c *Client) PlanShow(ctx context.Context, runID leaf.RunID) (daemon.ControlResponse, error) {
	return c.planRequest(ctx, daemon.ControlRequest{Op: daemon.ControlOpPlanShow, RunID: runID})
}

// PlanApprove asks the daemon to approve the plan with this digest. The request ID makes a retry safe.
func (c *Client) PlanApprove(
	ctx context.Context, runID leaf.RunID, planDigest leaf.Digest, requestID string,
) (daemon.ControlResponse, error) {
	return c.planRequest(ctx, daemon.ControlRequest{
		Op: daemon.ControlOpPlanApprove, RunID: runID, PlanDigest: planDigest, RequestID: requestID,
	})
}

func (c *Client) planRequest(ctx context.Context, req daemon.ControlRequest) (daemon.ControlResponse, error) {
	if err := ctx.Err(); err != nil {
		return daemon.ControlResponse{}, err
	}
	if c == nil || c.conn == nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()
	req.Version = daemon.ControlProtocolVersion
	return c.exchangeRequest(ctx, req, daemon.PlanControlDeadline)
}

// RunAttempt sends one attempt.run request and waits for the attempt deadline.
func (c *Client) RunAttempt(ctx context.Context, req daemon.AttemptRunRequest) (daemon.ControlResponse, error) {
	if err := ctx.Err(); err != nil {
		return daemon.ControlResponse{}, err
	}
	if c == nil || c.conn == nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()

	return c.exchangeRequest(ctx, daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion,
		Op:      daemon.ControlOpAttemptRun,
		Attempt: &req,
	}, attemptExchangeLimit(req))
}

func (c *Client) exchangeRequest(
	ctx context.Context, req daemon.ControlRequest, limit time.Duration,
) (daemon.ControlResponse, error) {
	reqBytes, err := json.Marshal(req)
	if err != nil {
		return daemon.ControlResponse{}, err
	}
	reqBytes = append(reqBytes, '\n')
	if len(reqBytes) > controlRequestLimit(req) {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	deadline := effectiveDeadline(ctx, limit)
	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	if _, err := c.conn.Write(reqBytes); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return daemon.ControlResponse{}, ctxErr
		}
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	line, ok := readControlLineWithDeadline(c.conn, controlResponseLimit(req), deadline)
	if !ok {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return daemon.ControlResponse{}, ctxErr
		}
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	return decodeControlReply(req, line)
}

func decodeControlReply(req daemon.ControlRequest, line []byte) (daemon.ControlResponse, error) {
	if isCompletionControlRequest(req) {
		if resp, valid := daemon.DecodeCompletionControlResponse(line); valid {
			return resp, nil
		}
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	if daemon.IsPlanControlOp(req.Op) {
		return decodePlanReply(req, line)
	}
	var resp daemon.ControlResponse
	if err := json.Unmarshal(line, &resp); err != nil || resp.Version != daemon.ControlProtocolVersion {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	return resp, nil
}

// decodePlanReply accepts only known members in the shape of a plan reply and binds a success to the request.
func decodePlanReply(req daemon.ControlRequest, line []byte) (daemon.ControlResponse, error) {
	var resp daemon.ControlResponse
	if err := jsonv2.Unmarshal(line, &resp, jsonv2.RejectUnknownMembers(true)); err != nil ||
		resp.Version != daemon.ControlProtocolVersion || !hasPlanShape(resp) {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	if resp.OK && (resp.Plan.RunID != req.RunID ||
		(req.Op == daemon.ControlOpPlanApprove && resp.Plan.PlanDigest != req.PlanDigest)) {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	return resp, nil
}

// hasPlanShape requires a plan on success and a reason on refusal, with no member of another operation.
func hasPlanShape(resp daemon.ControlResponse) bool {
	if resp.Status != nil || resp.Result != nil || resp.Attempt != nil || resp.Round != 0 || resp.Questions != nil {
		return false
	}
	if resp.OK {
		return resp.Plan != nil && resp.Reason == "" && resp.Message == ""
	}
	return resp.Plan == nil && resp.Reason != ""
}

func controlOpForRequest(req daemon.ControlRequest) controlOpContext {
	return controlOpContext{Op: req.Op, Completion: isCompletionControlRequest(req)}
}

func controlResponseLimit(req daemon.ControlRequest) int {
	return controlResponseLimitForOp(controlOpForRequest(req))
}

func controlResponseLimitForOp(op controlOpContext) int {
	switch {
	case op.Completion:
		return attempt.MaxCompletionFrameBytes
	case daemon.IsPlanControlOp(op.Op):
		return daemon.MaxPlanControlResponseBytes
	case op.Op == daemon.ControlOpPortalRead:
		return maxControlRespBytes + base64.StdEncoding.EncodedLen(leaf.MaxPortalReadBytes)
	case op.Op == daemon.ControlOpRequestClarify:
		return daemon.MaxClarifyResponseBytes
	default:
		return maxControlRespBytes
	}
}

func isCompletionControlRequest(req daemon.ControlRequest) bool {
	return req.Op == daemon.ControlOpAttemptRun && req.Attempt != nil && req.Attempt.Task == daemon.AttemptTaskComplete
}

func controlRequestLimit(req daemon.ControlRequest) int {
	if req.Op == daemon.ControlOpRequestSubmit {
		return maxRequestSubmitBytes
	}
	if req.Op == daemon.ControlOpRequestClarify {
		return daemon.MaxClarifyFrameBytes
	}
	if daemon.IsPlanControlOp(req.Op) {
		return daemon.MaxPlanControlRequestBytes
	}
	if isCompletionControlRequest(req) || daemon.IsPortalControlOp(req.Op) {
		return maxPortalRequestBytes
	}
	return maxControlLineBytes
}

func effectiveDeadline(ctx context.Context, limit time.Duration) time.Time {
	deadline := time.Now().Add(limit)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		return ctxDeadline
	}
	return deadline
}

func readControlLineWithDeadline(conn net.Conn, maxBytes int, deadline time.Time) ([]byte, bool) {
	if err := conn.SetReadDeadline(deadline); err != nil {
		return nil, false
	}
	limited := io.LimitReader(conn, int64(maxBytes)+1)
	reader := bufio.NewReader(limited)
	line, err := reader.ReadBytes('\n')
	if err != nil || len(line) == 0 || len(line) > maxBytes || line[len(line)-1] != '\n' {
		return nil, false
	}
	return line, true
}

func waitConnEOF(ctx context.Context, conn net.Conn, limit time.Duration) error {
	if err := conn.SetReadDeadline(effectiveDeadline(ctx, limit)); err != nil {
		return ErrStopTimeout
	}
	buf := make([]byte, maxControlLineBytes)
	for {
		_, readErr := conn.Read(buf)
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			var netErr net.Error
			if errors.As(readErr, &netErr) && netErr.Timeout() {
				return ErrStopTimeout
			}
			return nil
		}
	}
}

// Close closes the underlying client socket connection.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}
