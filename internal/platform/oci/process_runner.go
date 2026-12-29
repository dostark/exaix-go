package oci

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
)

const (
	canceledExitCode    = -1
	waitDelayDuration   = 2 * time.Second
	headTailHalfDivisor = 2
)

// ProcessRunner executes allowlisted host processes with explicit env, bounded pipes, and process-group teardown.
type ProcessRunner struct {
	approved      []string
	resolvedPaths map[string]string
}

// NewProcessRunner returns a Runner restricted to policy.Approved executables and their resolved absolute paths.
func NewProcessRunner(policy ProcessPolicy, resolvedPaths map[string]string) (*ProcessRunner, error) {
	clonedPaths := make(map[string]string, len(resolvedPaths))
	maps.Copy(clonedPaths, resolvedPaths)
	return &ProcessRunner{
		approved:      slices.Clone(policy.Approved),
		resolvedPaths: clonedPaths,
	}, nil
}

// Run executes one approved host process and returns bounded stdout/stderr and exit status.
func (r *ProcessRunner) Run(ctx context.Context, req ProcessRequest) (RawProcessOutput, error) {
	execPath, err := r.resolveExecutable(req.Executable)
	if err != nil {
		return RawProcessOutput{}, err
	}
	limit := effectiveOutputLimit(req.MaxOutputBytes)
	if req.ExcerptBytes > 0 && req.ExcerptBytes < limit {
		limit = req.ExcerptBytes
	}
	runCtx, cancel := runContext(ctx, req.Timeout)
	defer cancel()

	var watchdog *stallWatchdog
	if req.StallTimeout > 0 {
		var stallCancel context.CancelFunc
		runCtx, stallCancel = context.WithCancel(runCtx)
		watchdog = newStallWatchdog(req.StallTimeout, stallCancel)
		defer func() {
			watchdog.stop()
			stallCancel()
		}()
	}

	// #nosec G204 -- Executable is allowlisted by ProcessPolicy and resolved to an absolute path.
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

	stdoutBuf := newBoundedWriter(limit, req.ExcerptBytes > 0)
	stderrBuf := newBoundedWriter(limit, req.ExcerptBytes > 0)
	cmd.Stdout = touchWriter{inner: stdoutBuf, watchdog: watchdog}
	cmd.Stderr = touchWriter{inner: stderrBuf, watchdog: watchdog}

	runErr := cmd.Run()
	stalled := watchdog != nil && watchdog.didFire()
	raw := RawProcessOutput{
		Stdout:    stdoutBuf.String(),
		Stderr:    stderrBuf.String(),
		StdoutCut: stdoutBuf.wasCut(),
		StderrCut: stderrBuf.wasCut(),
	}
	return classifyProcessResult(runCtx, raw, runErr, stalled)
}

func runContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			timeout = MaxProcessTimeout
		}
	}
	if timeout > 0 {
		runCtx, cancel := context.WithTimeout(ctx, timeout)
		return runCtx, cancel
	}
	return ctx, func() {}
}

func (r *ProcessRunner) resolveExecutable(name string) (string, error) {
	if name == "" || !slices.Contains(r.approved, name) {
		return "", ErrUnknownExecutable
	}
	resolved, ok := r.resolvedPaths[name]
	if !ok || resolved == "" || !filepath.IsAbs(resolved) {
		return "", ErrUnknownExecutable
	}
	return resolved, nil
}

func effectiveOutputLimit(requested int) int {
	if requested <= 0 || requested > MaxProcessOutputBytes {
		return MaxProcessOutputBytes
	}
	return requested
}

func buildEnvSlice(entries []ProcessEnvironment) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Key+"="+entry.Value)
	}
	return out
}

func classifyProcessResult(
	runCtx context.Context, raw RawProcessOutput, runErr error, stalled bool,
) (RawProcessOutput, error) {
	if stalled && errors.Is(runCtx.Err(), context.Canceled) {
		raw.ExitCode = canceledExitCode
		return raw, ErrProcessStalled
	}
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

type touchWriter struct {
	inner    io.Writer
	watchdog *stallWatchdog
}

func (w touchWriter) Write(chunk []byte) (int, error) {
	if w.watchdog != nil {
		w.watchdog.touch()
	}
	return w.inner.Write(chunk)
}

type stallWatchdog struct {
	mu           sync.Mutex
	timeout      time.Duration
	timer        *time.Timer
	cancel       context.CancelFunc
	fired        bool
	lastActivity time.Time
}

func newStallWatchdog(timeout time.Duration, cancel context.CancelFunc) *stallWatchdog {
	watchdog := &stallWatchdog{timeout: timeout, cancel: cancel, lastActivity: time.Now()}
	watchdog.timer = time.AfterFunc(timeout, watchdog.fire)
	return watchdog
}

func (w *stallWatchdog) fire() {
	w.mu.Lock()
	if w.fired {
		w.mu.Unlock()
		return
	}
	if remaining := w.timeout - time.Since(w.lastActivity); remaining > 0 {
		w.timer.Reset(remaining)
		w.mu.Unlock()
		return
	}
	w.fired = true
	w.mu.Unlock()
	w.cancel()
}

func (w *stallWatchdog) touch() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fired {
		return
	}
	w.lastActivity = time.Now()
	w.timer.Reset(w.timeout)
}

func (w *stallWatchdog) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.timer.Stop()
}

func (w *stallWatchdog) didFire() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fired
}

// boundedWriter drains every write into a fixed store and never blocks the child pipe.
// In head-and-tail mode it keeps the first and last bytes of the bounded output.
type boundedWriter struct {
	mu      sync.Mutex
	head    bytes.Buffer
	tail    []byte
	headCap int
	tailCap int
	limit   int64
	total   int64
}

func newBoundedWriter(limit int, headTail bool) *boundedWriter {
	headCap := limit
	tailCap := 0
	if headTail {
		headCap = limit / headTailHalfDivisor
		tailCap = limit - headCap
	}
	return &boundedWriter{headCap: headCap, tailCap: tailCap, limit: int64(limit)}
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	written := len(p)
	w.total += int64(written)
	if room := w.headCap - w.head.Len(); room > 0 {
		keep := min(len(p), room)
		_, _ = w.head.Write(p[:keep])
		p = p[keep:]
	}
	if w.tailCap > 0 && len(p) > 0 {
		w.appendTail(p)
	}
	return written, nil
}

func (w *boundedWriter) appendTail(p []byte) {
	if len(p) >= w.tailCap {
		w.tail = append(w.tail[:0], p[len(p)-w.tailCap:]...)
		return
	}
	if len(w.tail)+len(p) <= w.tailCap {
		w.tail = append(w.tail, p...)
		return
	}
	overflow := len(w.tail) + len(p) - w.tailCap
	copy(w.tail, w.tail[overflow:])
	w.tail = w.tail[:len(w.tail)-overflow]
	w.tail = append(w.tail, p...)
}

func (w *boundedWriter) wasCut() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.total > w.limit
}

func (w *boundedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tailCap == 0 {
		return w.head.String()
	}
	data := make([]byte, 0, w.head.Len()+len(w.tail))
	data = append(data, w.head.Bytes()...)
	data = append(data, w.tail...)
	return string(data)
}
