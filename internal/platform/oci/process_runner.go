package oci

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
)

// ProcessRunner implements l1.ProcessRecorder with explicit env, bounded pipes, and process-group teardown.
type ProcessRunner struct {
	approved      []string
	resolvedPaths map[string]string
}

var _ l1.ProcessRecorder = (*ProcessRunner)(nil)

// NewProcessRunner returns a Runner restricted to policy.Approved executables and their resolved absolute paths.
func NewProcessRunner(policy l1.ProcessPolicy, resolvedPaths map[string]string) (*ProcessRunner, error) {
	clonedPaths := make(map[string]string, len(resolvedPaths))
	maps.Copy(clonedPaths, resolvedPaths)
	return &ProcessRunner{
		approved:      slices.Clone(policy.Approved),
		resolvedPaths: clonedPaths,
	}, nil
}

// Run executes one approved host process and returns bounded stdout/stderr and exit status.
func (r *ProcessRunner) Run(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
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
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	runErr := cmd.Run()
	raw := l1.RawProcessOutput{
		Stdout: stdoutBuf.String(),
		Stderr: stderrBuf.String(),
	}
	return classifyProcessResult(runCtx, raw, runErr)
}

func (r *ProcessRunner) resolveExecutable(name string) (string, error) {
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
