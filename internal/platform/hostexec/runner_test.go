//go:build linux

package hostexec_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

func shPath(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("look up sh: %v", err)
	}
	return path
}

func newShRunner(t *testing.T) *hostexec.Runner {
	t.Helper()
	runner, err := hostexec.NewRunner(
		l1.ProcessPolicy{Approved: []string{"sh"}},
		map[string]string{"sh": shPath(t)},
	)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	return runner
}

func TestRunnerEnforcesAllowlistAndExplicitEnv(t *testing.T) {
	t.Setenv("EXA_PARENT_SECRET_SENTINEL", "must-not-leak")
	runner := newShRunner(t)

	t.Run("unapproved executable rejected", func(t *testing.T) {
		_, err := runner.Run(context.Background(), l1.ProcessRequest{
			Executable:     "bash",
			Args:           []string{"-c", "echo hi"},
			MaxOutputBytes: 1024,
			Timeout:        5 * time.Second,
		})
		if !errors.Is(err, l1.ErrUnknownExecutable) {
			t.Fatalf("err = %v, want %v", err, l1.ErrUnknownExecutable)
		}
	})

	t.Run("approved but unresolved executable rejected", func(t *testing.T) {
		r, err := hostexec.NewRunner(l1.ProcessPolicy{Approved: []string{"podman"}}, map[string]string{})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		_, err = r.Run(context.Background(), l1.ProcessRequest{
			Executable:     "podman",
			Args:           []string{"version"},
			MaxOutputBytes: 1024,
			Timeout:        5 * time.Second,
		})
		if !errors.Is(err, l1.ErrUnknownExecutable) {
			t.Fatalf("err = %v, want %v", err, l1.ErrUnknownExecutable)
		}
	})

	t.Run("parent env does not leak", func(t *testing.T) {
		out, err := runner.Run(context.Background(), l1.ProcessRequest{
			Executable:     "sh",
			Args:           []string{"-c", "printf '%s|%s' \"$EXA_PARENT_SECRET_SENTINEL\" \"$EXPLICIT_VAR\""},
			Environment:    []l1.ProcessEnvironment{{Key: "EXPLICIT_VAR", Value: "visible"}},
			MaxOutputBytes: 1024,
			Timeout:        5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if out.ExitCode != 0 || out.Stdout != "|visible" {
			t.Fatalf("got exit=%d stdout=%q, want exit=0 stdout=%q", out.ExitCode, out.Stdout, "|visible")
		}
	})
}

func TestRunnerNonZeroExitAndTimeout(t *testing.T) {
	t.Parallel()
	runner := newShRunner(t)

	t.Run("normal non-zero exit returns output and nil error", func(t *testing.T) {
		t.Parallel()
		out, err := runner.Run(context.Background(), l1.ProcessRequest{
			Executable:     "sh",
			Args:           []string{"-c", "printf 'out'; printf 'err' >&2; exit 7"},
			MaxOutputBytes: 1024,
			Timeout:        5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Run() unexpected err: %v", err)
		}
		if out.ExitCode != 7 || out.Stdout != "out" || out.Stderr != "err" {
			t.Fatalf("got %+v, want exit=7 stdout=out stderr=err", out)
		}
	})

	t.Run("expired req.Timeout returns DeadlineExceeded", func(t *testing.T) {
		t.Parallel()
		out, err := runner.Run(context.Background(), l1.ProcessRequest{
			Executable:     "sh",
			Args:           []string{"-c", "sleep 30"},
			MaxOutputBytes: 1024,
			Timeout:        100 * time.Millisecond,
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want %v", err, context.DeadlineExceeded)
		}
		if out.ExitCode != -1 {
			t.Fatalf("ExitCode = %d, want -1", out.ExitCode)
		}
	})
}

func TestRunnerBoundsOutputAndKillsProcessGroup(t *testing.T) {
	t.Parallel()
	runner := newShRunner(t)

	t.Run("caps stdout to MaxOutputBytes", func(t *testing.T) {
		t.Parallel()
		const limit = 256
		out, err := runner.Run(context.Background(), l1.ProcessRequest{
			Executable:     "sh",
			Args:           []string{"-c", "head -c 4096 /dev/zero | tr '\\0' 'x'"},
			MaxOutputBytes: limit,
			Timeout:        5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(out.Stdout) != limit {
			t.Fatalf("len(Stdout) = %d, want %d", len(out.Stdout), limit)
		}
	})

	t.Run("canceled child kills grandchild in process group", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var childPID atomic.Int64
		out, err := runner.RunUntilReady(ctx, l1.ProcessRequest{
			Executable:     "sh",
			Args:           []string{"-c", "sleep 60 & echo $!; echo READY; wait"},
			MaxOutputBytes: 1024,
			Timeout:        5 * time.Second,
		}, "READY", cancel)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want %v", err, context.Canceled)
		}
		firstLine, _, _ := strings.Cut(strings.TrimSpace(out.Stdout), "\n")
		pid, parseErr := strconv.Atoi(strings.TrimSpace(firstLine))
		if parseErr != nil || pid <= 0 {
			t.Fatalf("could not parse grandchild PID from %q: %v", out.Stdout, parseErr)
		}
		childPID.Store(int64(pid))
		// Confirm grandchild process no longer runs (ESRCH or zombie state in un-reaped PID namespaces).
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if isProcessTerminated(int(childPID.Load())) {
				return
			}
			//nolint:forbidigo // Polls /proc for asynchronous grandchild process-group exit.
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("grandchild PID %d still alive after process-group kill", childPID.Load())
	})
}

func isProcessTerminated(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return true
	}
	statusBytes, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return strings.Contains(string(statusBytes), "State:\tZ")
}

func TestRunnerRunUntilReady(t *testing.T) {
	t.Parallel()
	runner := newShRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var readyCount atomic.Int32
	out, err := runner.RunUntilReady(ctx, l1.ProcessRequest{
		Executable:     "sh",
		Args:           []string{"-c", "echo boot; echo EXAIX_READY; echo EXAIX_READY; sleep 30"},
		MaxOutputBytes: 1024,
		Timeout:        5 * time.Second,
	}, "EXAIX_READY", func() {
		readyCount.Add(1)
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want %v", err, context.Canceled)
	}
	if readyCount.Load() != 1 {
		t.Fatalf("readyCount = %d, want 1", readyCount.Load())
	}
	if !strings.Contains(out.Stdout, "EXAIX_READY") {
		t.Fatalf("stdout = %q, want EXAIX_READY", out.Stdout)
	}
}

func TestRunnerRunUntilReadyBoundsLongLine(t *testing.T) {
	t.Parallel()
	runner := newShRunner(t)
	const limit = 1024
	out, err := runner.RunUntilReady(context.Background(), l1.ProcessRequest{
		Executable:     "sh",
		Args:           []string{"-c", "head -c 16384 /dev/zero | tr '\\0' 'a'"},
		MaxOutputBytes: limit,
		Timeout:        5 * time.Second,
	}, "NEVER_SEEN", func() {
		t.Error("onReady should not fire")
	})
	if err != nil {
		t.Fatalf("RunUntilReady: %v", err)
	}
	if out.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", out.ExitCode)
	}
	if len(out.Stdout) > limit {
		t.Fatalf("len(Stdout) = %d, exceeds limit %d", len(out.Stdout), limit)
	}
}
