package workeripc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrExchange reports a worker request that could not be sent or answered.
var ErrExchange = errors.New("workeripc_exchange_failed")

const runCommandResponseTimeout = time.Duration(schemas.MaxRunCommandTimeoutMS) * time.Millisecond

// Send exchanges one bounded line over the worker socket.
func Send(ctx context.Context, socketPath string, req Request) (Response, error) {
	req.Version = ProtocolVersion
	line, err := encodeLine(req)
	if err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	limitBytes := MaxLineBytes
	if req.Op == attempt.IPCOpExecutionComplete {
		limitBytes = MaxExecutionRequestBytes
	}
	if req.Op == attempt.IPCOpRunCommand {
		limitBytes = MaxRunCommandRequestBytes
	}
	if len(line) > limitBytes {
		switch req.Op {
		case attempt.IPCOpExecutionComplete:
			return Response{}, errors.Join(ErrExchange, ErrExecutionFrame)
		case attempt.IPCOpRunCommand:
			return Response{}, errors.Join(ErrExchange, ErrRunCommandFrame)
		default:
			return Response{}, ErrExchange
		}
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

// encodeLine encodes one line with its newline. It writes <, > and & as one byte, because an HTML escape of six
// bytes can put a valid line over its limit.
func encodeLine(value any) ([]byte, error) {
	var line bytes.Buffer
	encoder := json.NewEncoder(&line)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(value)
	return line.Bytes(), err
}

func readResponse(ctx context.Context, conn net.Conn, op string, ioLimit time.Time) (Response, error) {
	limit, limitBytes := responseLimit(op, ioLimit)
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
	if op == attempt.IPCOpExecutionComplete || op == attempt.IPCOpRunCommand {
		var resp Response
		var handled bool
		if op == attempt.IPCOpExecutionComplete {
			resp, handled = decodeExecutionResponseLine(raw)
		} else {
			resp, handled = decodeRunCommandResponseLine(raw)
		}
		if !handled {
			return Response{}, ErrExchange
		}
		return resp, nil
	}
	var resp Response
	if len(raw) > MaxLineBytes || jsonv2.Unmarshal(raw, &resp, jsonv2.RejectUnknownMembers(true)) != nil ||
		resp.Version != ProtocolVersion {
		return Response{}, ErrExchange
	}
	return resp, nil
}

func responseLimit(op string, ioLimit time.Time) (deadline time.Time, limitBytes int) {
	switch op {
	case attempt.IPCOpExecutionComplete:
		return time.Now().Add(attempt.MaxAttemptTimeout), MaxExecutionResponseBytes
	case attempt.IPCOpRunCommand:
		return time.Now().Add(runCommandResponseTimeout), MaxRunCommandResponseBytes
	default:
		return ioLimit, MaxLineBytes
	}
}
