//go:build linux

package oci_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/platform/oci"
)

func shPath(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("look up sh: %v", err)
	}
	return path
}

func newShRunner(t *testing.T) *oci.ProcessRunner {
	t.Helper()
	runner, err := oci.NewProcessRunner(
		oci.ProcessPolicy{Approved: []string{"sh"}},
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
		_, err := runner.Run(context.Background(), oci.ProcessRequest{
			Executable:     "bash",
			Args:           []string{"-c", "echo hi"},
			MaxOutputBytes: 1024,
			Timeout:        5 * time.Second,
		})
		if !errors.Is(err, oci.ErrUnknownExecutable) {
			t.Fatalf("err = %v, want %v", err, oci.ErrUnknownExecutable)
		}
	})

	t.Run("approved but unresolved executable rejected", func(t *testing.T) {
		r, err := oci.NewProcessRunner(oci.ProcessPolicy{Approved: []string{"podman"}}, map[string]string{})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		_, err = r.Run(context.Background(), oci.ProcessRequest{
			Executable:     "podman",
			Args:           []string{"version"},
			MaxOutputBytes: 1024,
			Timeout:        5 * time.Second,
		})
		if !errors.Is(err, oci.ErrUnknownExecutable) {
			t.Fatalf("err = %v, want %v", err, oci.ErrUnknownExecutable)
		}
	})

	t.Run("parent env does not leak", func(t *testing.T) {
		out, err := runner.Run(context.Background(), oci.ProcessRequest{
			Executable:     "sh",
			Args:           []string{"-c", "printf '%s|%s' \"$EXA_PARENT_SECRET_SENTINEL\" \"$EXPLICIT_VAR\""},
			Environment:    []oci.ProcessEnvironment{{Key: "EXPLICIT_VAR", Value: "visible"}},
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
		out, err := runner.Run(context.Background(), oci.ProcessRequest{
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
		out, err := runner.Run(context.Background(), oci.ProcessRequest{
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
		out, err := runner.Run(context.Background(), oci.ProcessRequest{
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
		pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err := runner.Run(ctx, oci.ProcessRequest{
			Executable:     "sh",
			Args:           []string{"-c", `sleep 60 & echo $! > "$1"; wait`, "sh", pidFile},
			MaxOutputBytes: 1024,
			Timeout:        5 * time.Second,
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want %v", err, context.DeadlineExceeded)
		}
		raw, readErr := os.ReadFile(pidFile)
		if readErr != nil {
			t.Fatalf("read grandchild pid: %v", readErr)
		}
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
		if parseErr != nil || pid <= 0 {
			t.Fatalf("could not parse grandchild PID from %q: %v", string(raw), parseErr)
		}
		waitForProcessTermination(t, pid)
	})
}

func waitForProcessTermination(t *testing.T, pid int) {
	t.Helper()
	// Confirm grandchild process no longer runs (ESRCH or zombie state in un-reaped PID namespaces).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if isProcessTerminated(pid) {
			return
		}
		//nolint:forbidigo // Polls /proc for asynchronous grandchild process-group exit.
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("grandchild PID %d still alive after process-group kill", pid)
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

func TestFixRunnerReportsCutStdout(t *testing.T) {
	t.Parallel()
	runner := newShRunner(t)
	for script, want := range map[string]bool{
		"printf 1234": false, "printf 12345": true, "printf 1234; sleep 0.1; printf 5": true,
	} {
		out, err := runner.Run(t.Context(), oci.ProcessRequest{
			Executable: "sh", Args: []string{"-c", script}, MaxOutputBytes: 4, Timeout: 5 * time.Second,
		})
		if err != nil || out.Stdout != "1234" || out.StdoutCut != want {
			t.Fatalf("%q = %+v, %v, want 1234 with cut %t", script, out, err, want)
		}
	}
}
