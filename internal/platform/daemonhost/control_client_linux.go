//go:build linux

package daemonhost

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"net"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

// Client is a connected local control client over the Unix domain socket.
type Client struct {
	conn net.Conn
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
	return min(remaining, limit)
}

// Status sends one status request and decodes the bounded control response.
func (c *Client) Status(ctx context.Context) (daemon.ControlResponse, error) {
	return c.exchangeRequest(
		ctx,
		daemon.ControlRequest{Op: daemon.ControlOpStatus},
		time.Duration(controlMessageDeadline)*time.Second,
	)
}

// ConfigReload asks the daemon to reload its startup config file.
func (c *Client) ConfigReload(ctx context.Context) (daemon.ControlResponse, error) {
	return c.exchangeRequest(
		ctx,
		daemon.ControlRequest{Op: daemon.ControlOpConfigReload},
		time.Duration(controlMessageDeadline)*time.Second,
	)
}

// Stop sends one stop request for instanceID, reads the initial reply under 5s, and waits for EOF under stopLimit.
func (c *Client) Stop(
	ctx context.Context, instanceID string, stopLimit time.Duration,
) (daemon.ControlResponse, error) {
	resp, err := c.exchangeRequest(
		ctx,
		daemon.ControlRequest{Op: daemon.ControlOpStop, InstanceID: instanceID},
		time.Duration(controlMessageDeadline)*time.Second,
	)
	if err != nil || !resp.OK {
		return resp, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()
	return resp, waitConnEOF(ctx, c.conn, stopLimit)
}

// Portal sends one portal request with the portal deadline.
func (c *Client) Portal(ctx context.Context, req daemon.ControlRequest) (daemon.ControlResponse, error) {
	return c.exchangeRequest(ctx, req, daemon.PortalControlDeadline)
}

// RequestSubmit sends one portal-bound request with the portal deadline.
func (c *Client) RequestSubmit(ctx context.Context, req daemon.ControlRequest) (daemon.ControlResponse, error) {
	return c.exchangeRequest(ctx, req, daemon.PortalControlDeadline)
}

// RequestClarify sends one request.clarify operation with the portal deadline.
func (c *Client) RequestClarify(ctx context.Context, req daemon.ControlRequest) (daemon.ControlResponse, error) {
	return c.exchangeRequest(ctx, req, daemon.PortalControlDeadline)
}

// PlanShow asks the daemon for the stored plan of one run.
func (c *Client) PlanShow(ctx context.Context, runID leaf.RunID) (daemon.ControlResponse, error) {
	return c.exchangeRequest(
		ctx, daemon.ControlRequest{Op: daemon.ControlOpPlanShow, RunID: runID}, daemon.PlanControlDeadline,
	)
}

// PlanApprove asks the daemon to approve the plan with this digest. The request ID makes a retry safe.
func (c *Client) PlanApprove(
	ctx context.Context, runID leaf.RunID, planDigest leaf.Digest, requestID string,
) (daemon.ControlResponse, error) {
	return c.exchangeRequest(ctx, daemon.ControlRequest{
		Op: daemon.ControlOpPlanApprove, RunID: runID, PlanDigest: planDigest, RequestID: requestID,
	}, daemon.PlanControlDeadline)
}

// PlanReject asks the daemon to reject the plan with this digest. The request ID makes a retry safe.
func (c *Client) PlanReject(
	ctx context.Context, runID leaf.RunID, planDigest leaf.Digest, requestID string,
) (daemon.ControlResponse, error) {
	return c.exchangeRequest(ctx, daemon.ControlRequest{
		Op: daemon.ControlOpPlanReject, RunID: runID, PlanDigest: planDigest, RequestID: requestID,
	}, daemon.PlanControlDeadline)
}

// PlanRevise asks the daemon to revise the plan with this digest and feedback.
func (c *Client) PlanRevise(
	ctx context.Context, runID leaf.RunID, planDigest leaf.Digest, feedback, requestID string,
) (daemon.ControlResponse, error) {
	return c.exchangeRequest(ctx, daemon.ControlRequest{
		Op: daemon.ControlOpPlanRevise, RunID: runID, PlanDigest: planDigest,
		Feedback: feedback, RequestID: requestID,
	}, daemon.PlanControlDeadline)
}

// RunReverify asks the daemon to re-verify the changed factory branch tree of one run.
func (c *Client) RunReverify(
	ctx context.Context, runID leaf.RunID, requestID string,
) (daemon.ControlResponse, error) {
	return c.exchangeRequest(ctx, daemon.ControlRequest{
		Op: daemon.ControlOpRunReverify, RunID: runID, RequestID: requestID,
	}, daemon.ReverifyControlDeadline)
}

// RunAttempt sends one attempt.run request and waits for the attempt deadline.
func (c *Client) RunAttempt(ctx context.Context, req daemon.AttemptRunRequest) (daemon.ControlResponse, error) {
	return c.exchangeRequest(ctx, daemon.ControlRequest{
		Op:      daemon.ControlOpAttemptRun,
		Attempt: &req,
	}, attemptExchangeLimit(req))
}

func (c *Client) exchangeRequest(
	ctx context.Context, req daemon.ControlRequest, limit time.Duration,
) (daemon.ControlResponse, error) {
	if err := ctx.Err(); err != nil {
		return daemon.ControlResponse{}, err
	}
	if c == nil || c.conn == nil {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stopCancel()

	req.Version = daemon.ControlProtocolVersion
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
	if req.Op == daemon.ControlOpRunReverify {
		return decodeReverifyReply(req, line)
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
	if resp.OK && (resp.Plan.RunID != req.RunID || (isPlanDecisionReply(req.Op) &&
		resp.Plan.PlanDigest != req.PlanDigest)) {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	return resp, nil
}

func isPlanDecisionReply(op string) bool {
	return op == daemon.ControlOpPlanApprove || op == daemon.ControlOpPlanReject ||
		op == daemon.ControlOpPlanRevise
}

// decodeReverifyReply accepts only known members of a run.reverify reply and binds success to the request.
func decodeReverifyReply(req daemon.ControlRequest, line []byte) (daemon.ControlResponse, error) {
	var resp daemon.ControlResponse
	if err := jsonv2.Unmarshal(line, &resp, jsonv2.RejectUnknownMembers(true)); err != nil ||
		resp.Version != daemon.ControlProtocolVersion || !hasReverifyShape(resp) {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	if resp.OK && (resp.Reverify.RunID != req.RunID || resp.Reverify.RequestID != req.RequestID) {
		return daemon.ControlResponse{}, ErrControlUnavailable
	}
	return resp, nil
}

// hasReverifyShape requires the reverify result on success and a reason on refusal,
// with no member of another operation.
func hasReverifyShape(resp daemon.ControlResponse) bool {
	if resp.Status != nil || resp.Result != nil || resp.Attempt != nil || resp.Round != 0 ||
		resp.Questions != nil || resp.Plan != nil || resp.TraceID != "" {
		return false
	}
	if resp.OK {
		return resp.Reverify != nil && resp.Reason == "" && resp.Message == ""
	}
	return resp.Reverify == nil && resp.Reason != ""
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
