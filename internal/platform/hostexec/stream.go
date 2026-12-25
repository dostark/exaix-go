package hostexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	streamChunkBytes     = 32 << 10
	maxStreamStdinBytes  = 1 << 31
	maxStreamOutputBytes = 1<<31 + 64<<20
)

var (
	// ErrStreamBounds reports an invalid or missing stream bound.
	ErrStreamBounds = errors.New("invalid_stream_request")
	// ErrStreamStdinLimit reports stdin over MaxStdinBytes.
	ErrStreamStdinLimit = errors.New("stream_stdin_limit")
	// ErrStreamOutputLimit reports stdout over MaxOutputBytes.
	ErrStreamOutputLimit = errors.New("stream_output_limit")
)

// StreamRequest runs one bounded process with explicit stdin, callback stdout and bounded stderr.
type StreamRequest struct {
	l1.ProcessRequest
	Stdin         io.Reader
	OnStdout      func([]byte) error
	MaxStdinBytes int64
}

type streamLimits struct {
	stdout int
	stderr int
}

type streamProcess struct {
	cmd        *exec.Cmd
	stdoutPipe io.ReadCloser
	stdinPipe  io.WriteCloser
	stderrBuf  *boundedWriter
	runCtx     context.Context
	cancel     context.CancelFunc
	stdinMu    sync.Mutex
	stdinErr   error
}

// RunStream executes one approved host process and streams callback stdout while bounding stdin and stderr.
// A callback error, stdin cap or stdout cap stops the process group.
func (r *Runner) RunStream(ctx context.Context, req StreamRequest) (l1.RawProcessOutput, error) {
	execPath, err := r.resolveExecutable(req.Executable)
	if err != nil {
		return l1.RawProcessOutput{}, err
	}
	limits, err := streamLimitsOf(req)
	if err != nil {
		return l1.RawProcessOutput{}, err
	}
	proc, err := startStreamProcess(ctx, execPath, req, limits, defaultStreamPipeOpeners())
	if err != nil {
		return l1.RawProcessOutput{}, err
	}
	defer proc.cancel()
	startStreamStdin(proc, req)
	streamErr := streamStdout(proc.stdoutPipe, req.OnStdout, limits.stdout, proc.cancel)
	return proc.finish(ctx, streamErr)
}

func streamLimitsOf(req StreamRequest) (streamLimits, error) {
	if req.Stdin != nil && (req.MaxStdinBytes <= 0 || req.MaxStdinBytes > maxStreamStdinBytes) {
		return streamLimits{}, ErrStreamBounds
	}
	stdout, err := streamOutputLimit(req.MaxOutputBytes)
	if err != nil {
		return streamLimits{}, err
	}
	return streamLimits{stdout: stdout, stderr: effectiveOutputLimit(req.MaxOutputBytes)}, nil
}

type streamPipeOpeners struct {
	stdout func(*exec.Cmd) (io.ReadCloser, error)
	stdin  func(*exec.Cmd) (io.WriteCloser, error)
}

func defaultStreamPipeOpeners() streamPipeOpeners {
	return streamPipeOpeners{
		stdout: func(cmd *exec.Cmd) (io.ReadCloser, error) { return cmd.StdoutPipe() },
		stdin:  func(cmd *exec.Cmd) (io.WriteCloser, error) { return cmd.StdinPipe() },
	}
}

func startStreamProcess(
	ctx context.Context, execPath string, req StreamRequest, limits streamLimits,
	openers streamPipeOpeners,
) (*streamProcess, error) {
	runCtx, cancel := streamContext(ctx, req.Timeout)
	// #nosec G204 -- Executable is allowlisted by l1.ProcessPolicy and resolved to an absolute path.
	cmd := exec.CommandContext(runCtx, execPath, req.Args...)
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = waitDelayDuration
	cmd.Env = buildEnvSlice(req.Environment)
	cmd.ExtraFiles = nil
	if req.Cwd != "" && req.Cwd != "." {
		cmd.Dir = req.Cwd
	}
	stdoutPipe, err := openers.stdout(cmd)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("open host stdout: %w", err)
	}
	stderrBuf := &boundedWriter{limit: limits.stderr}
	cmd.Stderr = stderrBuf
	var stdinPipe io.WriteCloser
	if req.Stdin != nil {
		stdinPipe, err = openers.stdin(cmd)
		if err != nil {
			_ = stdoutPipe.Close()
			cancel()
			return nil, fmt.Errorf("open host stdin: %w", err)
		}
	}
	if err := cmd.Start(); err != nil {
		_ = stdoutPipe.Close()
		if stdinPipe != nil {
			_ = stdinPipe.Close()
		}
		cancel()
		return nil, fmt.Errorf("start host process: %w", err)
	}
	return &streamProcess{
		cmd: cmd, stdoutPipe: stdoutPipe, stdinPipe: stdinPipe, stderrBuf: stderrBuf,
		runCtx: runCtx, cancel: cancel,
	}, nil
}

func startStreamStdin(proc *streamProcess, req StreamRequest) {
	if proc.stdinPipe == nil {
		return
	}
	go func() {
		copyErr := copyBoundedStdin(proc.stdinPipe, req.Stdin, req.MaxStdinBytes)
		if copyErr != nil {
			proc.recordStdinError(copyErr)
			proc.cancel()
		}
		_ = proc.stdinPipe.Close()
	}()
}

func (p *streamProcess) recordStdinError(err error) {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	if p.stdinErr == nil {
		p.stdinErr = err
	}
}

func (p *streamProcess) getStdinError() error {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	return p.stdinErr
}

func (p *streamProcess) finish(
	parentCtx context.Context, streamErr error,
) (l1.RawProcessOutput, error) {
	_ = p.stdoutPipe.Close()
	if p.stdinPipe != nil {
		_ = p.stdinPipe.Close()
	}
	waitErr := p.cmd.Wait()
	raw := l1.RawProcessOutput{Stderr: p.stderrBuf.String()}
	stdinErr := p.getStdinError()
	if streamErr != nil {
		raw.ExitCode = canceledExitCode
		return raw, streamErr
	}
	if errors.Is(stdinErr, ErrStreamStdinLimit) {
		raw.ExitCode = canceledExitCode
		return raw, ErrStreamStdinLimit
	}
	if stdinErr != nil && parentCtx.Err() == nil && p.runCtx.Err() != context.DeadlineExceeded {
		raw.ExitCode = canceledExitCode
		return raw, stdinErr
	}
	if err := p.runCtx.Err(); err != nil {
		raw.ExitCode = canceledExitCode
		return raw, err
	}
	return classifyProcessResult(parentCtx, raw, waitErr)
}

func streamContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(ctx, timeout)
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, l1.MaxProcessTimeout)
}

func streamOutputLimit(requested int) (int, error) {
	if requested > maxStreamOutputBytes {
		return 0, ErrStreamBounds
	}
	if requested <= 0 {
		return l1.MaxProcessOutputBytes, nil
	}
	return requested, nil
}

func streamStdout(
	reader io.Reader, onStdout func([]byte) error, limit int, cancel context.CancelFunc,
) error {
	buf := make([]byte, streamChunkBytes)
	var total int64
	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			total += int64(n)
			if err := deliverStdout(onStdout, buf[:n], total, limit, cancel); err != nil {
				return err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func deliverStdout(
	onStdout func([]byte) error, chunk []byte, total int64, limit int, cancel context.CancelFunc,
) error {
	if total > int64(limit) {
		cancel()
		return ErrStreamOutputLimit
	}
	if onStdout == nil {
		return nil
	}
	if err := onStdout(chunk); err != nil {
		cancel()
		return err
	}
	return nil
}

func copyBoundedStdin(dst io.Writer, src io.Reader, limit int64) error {
	buf := make([]byte, streamChunkBytes)
	var total int64
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > limit {
				return ErrStreamStdinLimit
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				//nolint:nilerr // A closed child stdin pipe ends the pump without a stream failure.
				return nil
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}
