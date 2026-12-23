package workeripc

import (
	"bufio"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
)

// ErrExchange reports a worker request that could not be sent or answered.
var ErrExchange = errors.New("workeripc_exchange_failed")

// Send exchanges one bounded line. A completion reply uses the remaining attempt budget.
func Send(ctx context.Context, socketPath string, req Request) (Response, error) {
	req.Version = ProtocolVersion
	line, err := json.Marshal(req)
	if err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	line = append(line, '\n')
	limitBytes := MaxLineBytes
	if req.Op == attempt.IPCOpExecutionComplete {
		limitBytes = MaxExecutionRequestBytes
	}
	if len(line) > limitBytes {
		return Response{}, ErrExchange
	}
	dialCtx, cancel := context.WithTimeout(ctx, IODeadline)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(dialCtx, unixNetwork, socketPath)
	if err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	ioLimit := time.Now().Add(IODeadline)
	if err = conn.SetWriteDeadline(ioLimit); err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	if _, err = conn.Write(line); err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	return readResponse(ctx, conn, req.Op, ioLimit)
}

func readResponse(ctx context.Context, conn net.Conn, op string, ioLimit time.Time) (Response, error) {
	limit, limitBytes := responseReadLimits(op, ioLimit)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(limit) {
		limit = deadline
	}
	if err := conn.SetReadDeadline(limit); err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	raw, err := bufio.NewReader(io.LimitReader(conn, int64(limitBytes)+1)).ReadBytes('\n')
	if err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	if isLongReadOp(op) {
		resp, handled := decodeLongResponse(op, raw)
		if !handled {
			return Response{}, ErrExchange
		}
		return resp, nil
	}
	var resp Response
	if len(raw) > MaxLineBytes || jsonv2.Unmarshal(raw, &resp, jsonv2.RejectUnknownMembers(true)) != nil ||
		resp.Version != ProtocolVersion || resp.Completion != nil {
		return Response{}, ErrExchange
	}
	return resp, nil
}

func isLongReadOp(op string) bool {
	switch op {
	case attempt.IPCOpProviderComplete, attempt.IPCOpPlanComplete, attempt.IPCOpExecutionComplete:
		return true
	default:
		return false
	}
}

func responseReadLimits(op string, ioLimit time.Time) (limit time.Time, limitBytes int) {
	switch op {
	case attempt.IPCOpProviderComplete:
		return time.Now().Add(attempt.MaxAttemptTimeout), MaxLineBytes
	case attempt.IPCOpPlanComplete:
		return time.Now().Add(attempt.MaxAttemptTimeout), attempt.MaxPlanningFrameBytes
	case attempt.IPCOpExecutionComplete:
		return time.Now().Add(attempt.MaxAttemptTimeout), MaxExecutionResponseBytes
	default:
		return ioLimit, MaxLineBytes
	}
}
