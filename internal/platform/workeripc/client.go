package workeripc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
)

// ErrExchange reports a worker request that could not be sent or answered.
var ErrExchange = errors.New("workeripc_exchange_failed")

// Send writes one request line to a worker socket and reads one response line within IODeadline.
func Send(ctx context.Context, socketPath string, req Request) (Response, error) {
	req.Version = ProtocolVersion
	line, err := json.Marshal(req)
	if err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	line = append(line, '\n')
	if len(line) > MaxLineBytes {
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
	if err = conn.SetDeadline(time.Now().Add(IODeadline)); err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	if _, err = conn.Write(line); err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	raw, err := bufio.NewReader(io.LimitReader(conn, MaxLineBytes+1)).ReadBytes('\n')
	if err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	var resp Response
	if err = json.Unmarshal(raw, &resp); err != nil || resp.Version != ProtocolVersion {
		return Response{}, ErrExchange
	}
	return resp, nil
}
