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
)

// ErrExchange reports a worker request that could not be sent or answered.
var ErrExchange = errors.New("workeripc_exchange_failed")

// Send exchanges one bounded line over the worker socket.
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
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	ioLimit := time.Now().Add(IODeadline)
	if err = conn.SetWriteDeadline(ioLimit); err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	if _, err = conn.Write(line); err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	return readResponse(ctx, conn, ioLimit)
}

func readResponse(ctx context.Context, conn net.Conn, ioLimit time.Time) (Response, error) {
	limit := ioLimit
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(limit) {
		limit = deadline
	}
	if err := conn.SetReadDeadline(limit); err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	raw, err := bufio.NewReader(io.LimitReader(conn, MaxLineBytes+1)).ReadBytes('\n')
	if err != nil {
		return Response{}, errors.Join(ErrExchange, err)
	}
	var resp Response
	if len(raw) > MaxLineBytes || jsonv2.Unmarshal(raw, &resp, jsonv2.RejectUnknownMembers(true)) != nil ||
		resp.Version != ProtocolVersion {
		return Response{}, ErrExchange
	}
	return resp, nil
}
