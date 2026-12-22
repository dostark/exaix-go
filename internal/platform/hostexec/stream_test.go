//go:build linux

package hostexec_test

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

func TestRunStreamBoundsAndCancel(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		check func(t *testing.T)
	}{
		{"unapproved executable refuses", checkUnapprovedStream},
		{"stdin streams within the cap", checkStreamStdin},
		{"stdin cap stops the process", checkStreamStdinCap},
		{"callback error kills the process group", checkStreamCallbackError},
		{"output cap stops the process", checkStreamOutputCap},
		{"timeout returns DeadlineExceeded", checkStreamTimeout},
		{"blocking stdin timeout returns promptly", checkStreamBlockingStdinTimeout},
		{"early exit with large stdin returns child exit", checkStreamEarlyExitLargeStdin},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.check(t)
		})
	}
}

func checkUnapprovedStream(t *testing.T) {
	t.Helper()
	runner := newShRunner(t)
	_, err := runner.RunStream(context.Background(), hostexec.StreamRequest{
		Executable: "bash", Args: []string{"-c", "echo hi"}, MaxOutputBytes: 1024,
		Timeout: 5 * time.Second,
	})
	if !errors.Is(err, l1.ErrUnknownExecutable) {
		t.Fatalf("err = %v, want %v", err, l1.ErrUnknownExecutable)
	}
}

func checkStreamStdin(t *testing.T) {
	t.Helper()
	runner := newShRunner(t)
	input := "streamed input"
	var got []byte
	out, err := runner.RunStream(context.Background(), hostexec.StreamRequest{
		Executable: "sh", Args: []string{"-c", "cat"}, MaxOutputBytes: 1024,
		Timeout: 5 * time.Second, Stdin: strings.NewReader(input),
		MaxStdinBytes: int64(len(input)),
		OnStdout: func(data []byte) error {
			got = append(got, data...)
			return nil
		},
	})
	if err != nil || out.ExitCode != 0 || string(got) != input {
		t.Fatalf("RunStream = exit=%d stdout=%q err=%v, want exit 0 and %q", out.ExitCode, got, err, input)
	}
}

func checkStreamStdinCap(t *testing.T) {
	t.Helper()
	runner := newShRunner(t)
	_, err := runner.RunStream(context.Background(), hostexec.StreamRequest{
		Executable: "sh", Args: []string{"-c", "cat >/dev/null"}, MaxOutputBytes: 1024,
		Timeout: 5 * time.Second, Stdin: strings.NewReader("four"),
		MaxStdinBytes: 3,
		OnStdout:      func([]byte) error { return nil },
	})
	if !errors.Is(err, hostexec.ErrStreamStdinLimit) {
		t.Fatalf("err = %v, want %v", err, hostexec.ErrStreamStdinLimit)
	}
}

func checkStreamCallbackError(t *testing.T) {
	t.Helper()
	runner := newShRunner(t)
	callbackErr := errors.New("callback refused")
	var childPID atomic.Int64
	var firstLine atomic.Bool
	_, err := runner.RunStream(context.Background(), hostexec.StreamRequest{
		Executable:     "sh",
		Args:           []string{"-c", "sleep 60 & echo $!; echo READY; wait"},
		MaxOutputBytes: 1024,
		Timeout:        5 * time.Second,
		OnStdout: func(data []byte) error {
			if firstLine.CompareAndSwap(false, true) {
				line, _, _ := strings.Cut(strings.TrimSpace(string(data)), "\n")
				pid, parseErr := strconv.Atoi(strings.TrimSpace(line))
				if parseErr == nil && pid > 0 {
					childPID.Store(int64(pid))
				}
			}
			return callbackErr
		},
	})
	if !errors.Is(err, callbackErr) {
		t.Fatalf("err = %v, want callback error", err)
	}
	pid := int(childPID.Load())
	if pid <= 0 {
		t.Fatalf("did not observe grandchild PID")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if isProcessTerminated(pid) {
			return
		}
		//nolint:forbidigo // Polls /proc for asynchronous process-group exit.
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("grandchild PID %d still alive after callback refusal", pid)
}

func checkStreamOutputCap(t *testing.T) {
	t.Helper()
	runner := newShRunner(t)
	const limit = 64
	var total atomic.Int64
	_, err := runner.RunStream(context.Background(), hostexec.StreamRequest{
		Executable:     "sh",
		Args:           []string{"-c", "head -c 4096 /dev/zero | tr '\\0' 'x'"},
		MaxOutputBytes: limit,
		Timeout:        5 * time.Second,
		OnStdout: func(data []byte) error {
			total.Add(int64(len(data)))
			return nil
		},
	})
	if !errors.Is(err, hostexec.ErrStreamOutputLimit) {
		t.Fatalf("err = %v, want %v", err, hostexec.ErrStreamOutputLimit)
	}
	if total.Load() > limit {
		t.Fatalf("callback received %d bytes, want at most %d", total.Load(), limit)
	}
}

func checkStreamTimeout(t *testing.T) {
	t.Helper()
	runner := newShRunner(t)
	_, err := runner.RunStream(context.Background(), hostexec.StreamRequest{
		Executable: "sh", Args: []string{"-c", "sleep 30"}, MaxOutputBytes: 1024,
		Timeout:  100 * time.Millisecond,
		OnStdout: func([]byte) error { return nil },
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want %v", err, context.DeadlineExceeded)
	}
}

type blockingStdin struct {
	release chan struct{}
}

func (r blockingStdin) Read([]byte) (int, error) {
	<-r.release
	return 0, io.EOF
}

func checkStreamBlockingStdinTimeout(t *testing.T) {
	t.Helper()
	runner := newShRunner(t)
	blocking := blockingStdin{release: make(chan struct{})}
	type streamResult struct {
		err error
	}
	done := make(chan streamResult, 1)
	go func() {
		_, err := runner.RunStream(context.Background(), hostexec.StreamRequest{
			Executable: "sh", Args: []string{"-c", "sleep 30"}, MaxOutputBytes: 1024,
			Timeout: 100 * time.Millisecond, Stdin: blocking, MaxStdinBytes: 1024,
			OnStdout: func([]byte) error { return nil },
		})
		done <- streamResult{err: err}
	}()
	var result streamResult
	select {
	case result = <-done:
	case <-time.After(2 * time.Second):
		close(blocking.release)
		<-done
		t.Fatal("RunStream did not return after timeout with blocking stdin")
	}
	close(blocking.release)
	if !errors.Is(result.err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want %v", result.err, context.DeadlineExceeded)
	}
}

func checkStreamEarlyExitLargeStdin(t *testing.T) {
	t.Helper()
	runner := newShRunner(t)
	input := strings.Repeat("x", 1<<20)
	out, err := runner.RunStream(context.Background(), hostexec.StreamRequest{
		Executable: "sh", Args: []string{"-c", "exit 0"}, MaxOutputBytes: 1024,
		Timeout: 5 * time.Second, Stdin: strings.NewReader(input),
		MaxStdinBytes: int64(len(input)),
		OnStdout:      func([]byte) error { return nil },
	})
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("RunStream exit=%d err=%v, want exit 0 and nil error", out.ExitCode, err)
	}
}
