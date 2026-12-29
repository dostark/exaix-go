//go:build linux

package workeripc

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/leaf"
)

type channel struct {
	attemptID string
	token     string
	logger    *slog.Logger
	path      string
	root      *os.Root
	listener  *net.UnixListener
	sem       chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// NewChannel binds worker.sock with mode 0666 in an existing 0711 owner-owned directory.
func NewChannel(cfg ChannelConfig) (AttemptChannel, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	path := filepath.Join(cfg.Dir, SocketName)
	if len(path) > maxSocketPathBytes {
		return nil, ErrChannelUnsafe
	}
	root, err := openOwnerDir(cfg.Dir)
	if err != nil {
		return nil, err
	}
	listener, err := listen(root, path)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &channel{
		attemptID: cfg.AttemptID,
		token:     cfg.Token,
		logger:    logger,
		path:      path,
		root:      root,
		listener:  listener,
		sem:       make(chan struct{}, MaxConns),
	}, nil
}

func openOwnerDir(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil || !ownerOnlyDir(info) {
		return nil, ErrChannelUnsafe
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrChannelUnsafe
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) || !ownerOnlyDir(opened) {
		_ = root.Close()
		return nil, ErrChannelUnsafe
	}
	return root, nil
}

func ownerOnlyDir(info fs.FileInfo) bool {
	if !info.IsDir() || info.Mode().Perm() != dirMode {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	euid := os.Geteuid()
	return ok && euid >= 0 && uint64(stat.Uid) == uint64(euid)
}

func listen(root *os.Root, path string) (*net.UnixListener, error) {
	if _, err := root.Lstat(SocketName); !errors.Is(err, fs.ErrNotExist) {
		return nil, ErrChannelUnsafe
	}
	listener, err := net.ListenUnix(unixNetwork, &net.UnixAddr{Name: path, Net: unixNetwork})
	if err != nil {
		return nil, ErrChannelUnsafe
	}
	listener.SetUnlinkOnClose(false)
	if err := root.Chmod(SocketName, socketMode); err != nil {
		_ = listener.Close()
		_ = root.Remove(SocketName)
		return nil, ErrChannelUnsafe
	}
	return listener, nil
}

// SocketPath returns the host path of worker.sock.
func (c *channel) SocketPath() string {
	return c.path
}

// Serve answers worker requests until ctx is canceled or Close is called, then waits for open connections.
func (c *channel) Serve(ctx context.Context, handler Handler) error {
	if handler == nil {
		return ErrChannelConfig
	}
	stopListener := context.AfterFunc(ctx, func() { _ = c.listener.Close() })
	defer stopListener()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := c.listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		select {
		case c.sem <- struct{}{}:
			wg.Go(func() { c.handleConn(ctx, conn, handler) })
		default:
			writeResponse(conn, Response{Version: ProtocolVersion, Error: ReasonBusy}, busyWriteDeadline)
			_ = conn.Close()
		}
	}
}

func (c *channel) handleConn(ctx context.Context, conn *net.UnixConn, handler Handler) {
	defer func() { _ = conn.Close() }()
	// The slot is released before the close, so a peer that sees EOF can reconnect at once.
	defer func() { <-c.sem }()
	stopConn := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopConn()

	reader := bufio.NewReader(io.LimitReader(conn, MaxExecutionRequestBytes+1))
	line, received, ok := readLine(conn, reader)
	if !ok {
		if received {
			c.refuse(ctx, conn, handler, refusal(attempt.IPCOpUnknown, attempt.IPCReasonBadRequest))
		}
		return
	}
	req, refused, ok := decodeRequest(line, c.token)
	if !ok {
		c.refuse(ctx, conn, handler, refused)
		return
	}
	if req.Op == attempt.IPCOpExecutionComplete {
		if reader.Buffered() > 0 {
			c.refuse(ctx, conn, handler, refusal(req.Op, attempt.IPCReasonBadRequest))
			return
		}
		c.serveExecution(ctx, conn, handler, req)
		return
	}
	if req.Op == attempt.IPCOpRunCommand {
		if reader.Buffered() > 0 {
			c.refuse(ctx, conn, handler, refusal(req.Op, attempt.IPCReasonBadRequest))
			return
		}
		c.serveRunCommand(ctx, conn, handler, req)
		return
	}
	if err := dispatch(ctx, handler, req); err != nil {
		c.refuse(ctx, conn, handler, refusal(req.Op, attempt.IPCReasonScopeDenied))
		return
	}
	writeResponse(conn, Response{Version: ProtocolVersion, OK: true}, IODeadline)
}

func (c *channel) refuse(ctx context.Context, conn net.Conn, handler Handler, r attempt.IPCRefusal) {
	handler.Refused(ctx, r)
	c.logger.Warn(RecordDenied, fieldAttemptID, c.attemptID, fieldOp, r.Op, fieldReason, r.Reason)
	writeResponse(conn, Response{Version: ProtocolVersion, Error: r.Reason}, IODeadline)
}

func (c *channel) serveExecution(
	ctx context.Context, conn net.Conn, handler Handler, req Request,
) {
	callCtx, finish, started := watchLongRequest(ctx, conn)
	if !started {
		return
	}
	result, err := handler.ExecutionTurn(callCtx, req.executionCall, req.ParseErrors, req.ToolResults)
	if !finish() {
		return
	}
	if err != nil {
		reason := leaf.ProviderErrorReason
		if refused, ok := errors.AsType[*attempt.ProviderError](err); ok {
			reason = refused.Reason()
		}
		if reason == leaf.ProviderScopeDenied {
			c.refuse(ctx, conn, handler, refusal(attempt.IPCOpExecutionComplete, string(reason)))
			return
		}
		writeResponseLimit(conn, Response{Version: ProtocolVersion, Error: string(reason)},
			MaxExecutionResponseBytes, attempt.MaxAttemptTimeout)
		return
	}
	encoded, encodeErr := EncodeExecutionResponse(result)
	if encodeErr != nil {
		writeResponseLimit(conn, Response{Version: ProtocolVersion, Error: string(leaf.ProviderResponseTooLarge)},
			MaxExecutionResponseBytes, attempt.MaxAttemptTimeout)
		return
	}
	writeResponseLimit(conn, Response{Version: ProtocolVersion, OK: true, Execution: &encoded},
		MaxExecutionResponseBytes, attempt.MaxAttemptTimeout)
}

func (c *channel) serveRunCommand(
	ctx context.Context, conn net.Conn, handler Handler, req Request,
) {
	commandHandler, ok := handler.(CommandHandler)
	if !ok || req.RunCommand == nil {
		c.refuse(ctx, conn, handler, refusal(attempt.IPCOpRunCommand, attempt.IPCReasonScopeDenied))
		return
	}
	callCtx, finish, started := watchLongRequest(ctx, conn)
	if !started {
		return
	}
	result, err := commandHandler.RunCommand(callCtx, *req.RunCommand)
	if !finish() {
		return
	}
	if err != nil {
		c.refuse(ctx, conn, handler, refusal(attempt.IPCOpRunCommand, attempt.IPCReasonScopeDenied))
		return
	}
	encoded, encodeErr := EncodeRunCommandResult(result)
	if encodeErr != nil {
		writeResponseLimit(conn, Response{Version: ProtocolVersion, Error: attempt.IPCReasonBadRequest},
			MaxRunCommandResponseBytes, runCommandResponseTimeout)
		return
	}
	writeResponseLimit(conn, Response{Version: ProtocolVersion, OK: true, RunCommand: &encoded},
		MaxRunCommandResponseBytes, runCommandResponseTimeout)
}

func watchLongRequest(ctx context.Context, conn net.Conn) (context.Context, func() bool, bool) {
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return ctx, func() bool { return false }, false
	}
	callCtx, cancel := context.WithCancel(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		var extra [1]byte
		if _, err := conn.Read(extra[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
			cancel()
		}
	}()
	finish := func() bool {
		defer cancel()
		if deadlineErr := conn.SetReadDeadline(time.Now()); deadlineErr != nil {
			_ = conn.Close()
		}
		<-watched
		return callCtx.Err() == nil
	}
	return callCtx, finish, true
}

// readLine reports whether any byte arrived, so an idle connection closes without a refusal.
func readLine(conn net.Conn, reader *bufio.Reader) (line []byte, received, ok bool) {
	if err := conn.SetReadDeadline(time.Now().Add(IODeadline)); err != nil {
		return nil, false, false
	}
	line, err := reader.ReadBytes('\n')
	if err != nil || len(line) > MaxExecutionRequestBytes {
		return nil, len(line) > 0, false
	}
	return line, true, true
}

// Close stops the listener and removes worker.sock through the verified directory handle.
func (c *channel) Close() error {
	c.closeOnce.Do(func() {
		if err := c.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.closeErr = err
		}
		if err := c.root.Remove(SocketName); err != nil && !errors.Is(err, fs.ErrNotExist) && c.closeErr == nil {
			c.closeErr = err
		}
		_ = c.root.Close()
	})
	return c.closeErr
}

// writeResponseLimit writes one response line. It replaces a line over limitBytes with the refusal response_too_large.
func writeResponseLimit(conn net.Conn, resp Response, limitBytes int, limit time.Duration) {
	line, err := encodeLine(resp)
	if err == nil && len(line) > limitBytes {
		line, err = encodeLine(Response{Version: ProtocolVersion, Error: string(leaf.ProviderResponseTooLarge)})
	}
	if err != nil {
		return
	}
	if err := conn.SetWriteDeadline(time.Now().Add(limit)); err != nil {
		return
	}
	_, _ = conn.Write(line)
}

func writeResponse(conn net.Conn, resp Response, limit time.Duration) {
	writeResponseLimit(conn, resp, MaxLineBytes, limit)
}
