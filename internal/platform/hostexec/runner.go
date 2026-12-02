package hostexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	canceledExitCode  = -1
	waitDelayDuration = 2 * time.Second
	maxReadyLineBytes = 4096
)

// Runner implements l1.ProcessRecorder with explicit env, bounded pipes, and process-group teardown.
type Runner struct {
	approved      []string
	resolvedPaths map[string]string
}

var _ l1.ProcessRecorder = (*Runner)(nil)

// NewRunner returns a Runner restricted to policy.Approved executables and their resolved absolute paths.
func NewRunner(policy l1.ProcessPolicy, resolvedPaths map[string]string) (*Runner, error) {
	clonedPaths := make(map[string]string, len(resolvedPaths))
	maps.Copy(clonedPaths, resolvedPaths)
	return &Runner{
		approved:      slices.Clone(policy.Approved),
		resolvedPaths: clonedPaths,
	}, nil
}

// Run executes one approved host process and returns bounded stdout/stderr and exit status.
func (r *Runner) Run(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
	return r.execute(ctx, req, "", nil)
}

// RunUntilReady executes one approved host process, invoking onReady once when a stdout line equals readyLine.
func (r *Runner) RunUntilReady(
	ctx context.Context, req l1.ProcessRequest, readyLine string, onReady func(),
) (l1.RawProcessOutput, error) {
	return r.execute(ctx, req, readyLine, onReady)
}

func (r *Runner) execute(
	ctx context.Context, req l1.ProcessRequest, readyLine string, onReady func(),
) (l1.RawProcessOutput, error) {
	execPath, err := r.resolveExecutable(req.Executable)
	if err != nil {
		return l1.RawProcessOutput{}, err
	}
	limit := effectiveOutputLimit(req.MaxOutputBytes)
	runCtx := ctx
	var cancel context.CancelFunc
	timeout := req.Timeout
	if timeout <= 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			timeout = l1.MaxProcessTimeout
		}
	}
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	// #nosec G204 -- Executable is allowlisted by l1.ProcessPolicy and resolved to an absolute path.
	cmd := exec.CommandContext(runCtx, execPath, req.Args...)
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = waitDelayDuration
	cmd.Env = buildEnvSlice(req.Environment)
	cmd.ExtraFiles = nil
	cmd.Stdin = nil
	if req.Cwd != "" && req.Cwd != "." {
		cmd.Dir = req.Cwd
	}

	stdoutBuf := &boundedWriter{limit: limit}
	stderrBuf := &boundedWriter{limit: limit}
	if readyLine != "" && onReady != nil {
		cmd.Stdout = &readyLineWriter{
			dst:       stdoutBuf,
			readyLine: readyLine,
			onReady:   onReady,
		}
	} else {
		cmd.Stdout = stdoutBuf
	}
	cmd.Stderr = stderrBuf

	runErr := cmd.Run()
	raw := l1.RawProcessOutput{
		Stdout: stdoutBuf.String(),
		Stderr: stderrBuf.String(),
	}
	return classifyProcessResult(runCtx, raw, runErr)
}

func (r *Runner) resolveExecutable(name string) (string, error) {
	if name == "" || !slices.Contains(r.approved, name) {
		return "", l1.ErrUnknownExecutable
	}
	resolved, ok := r.resolvedPaths[name]
	if !ok || resolved == "" || !filepath.IsAbs(resolved) {
		return "", l1.ErrUnknownExecutable
	}
	return resolved, nil
}

func effectiveOutputLimit(requested int) int {
	if requested <= 0 || requested > l1.MaxProcessOutputBytes {
		return l1.MaxProcessOutputBytes
	}
	return requested
}

func buildEnvSlice(entries []l1.ProcessEnvironment) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Key+"="+entry.Value)
	}
	return out
}

func classifyProcessResult(
	runCtx context.Context, raw l1.RawProcessOutput, runErr error,
) (l1.RawProcessOutput, error) {
	if ctxErr := runCtx.Err(); ctxErr != nil {
		raw.ExitCode = canceledExitCode
		return raw, ctxErr
	}
	if runErr == nil {
		raw.ExitCode = 0
		return raw, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
		raw.ExitCode = exitErr.ExitCode()
		return raw, nil
	}
	raw.ExitCode = canceledExitCode
	return raw, fmt.Errorf("run host process: %w", runErr)
}

// boundedWriter retains at most limit bytes while draining all subsequent writes so pipes never stall.
type boundedWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	remaining := w.limit - w.buf.Len()
	if remaining > 0 {
		if len(p) <= remaining {
			_, _ = w.buf.Write(p)
		} else {
			_, _ = w.buf.Write(p[:remaining])
		}
	}
	return len(p), nil
}

func (w *boundedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// readyLineWriter forwards all bytes to dst and invokes onReady once when a line equals readyLine.
type readyLineWriter struct {
	dst       io.Writer
	readyLine string
	onReady   func()
	once      sync.Once
	line      bytes.Buffer
	overflow  bool
}

func (w *readyLineWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	for _, b := range p {
		if b == '\n' {
			if !w.overflow {
				trimmed := bytes.TrimSuffix(w.line.Bytes(), []byte{'\r'})
				if string(trimmed) == w.readyLine {
					w.once.Do(w.onReady)
				}
			}
			w.line.Reset()
			w.overflow = false
			continue
		}
		if w.overflow {
			continue
		}
		if w.line.Len() >= maxReadyLineBytes {
			w.overflow = true
			continue
		}
		_ = w.line.WriteByte(b)
	}
	return n, err
}
