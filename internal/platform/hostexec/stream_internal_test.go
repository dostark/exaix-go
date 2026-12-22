//go:build linux

package hostexec

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type trackingReadCloser struct {
	closed bool
}

func (c *trackingReadCloser) Read([]byte) (int, error) { return 0, io.EOF }
func (c *trackingReadCloser) Close() error {
	c.closed = true
	return nil
}

type trackingWriteCloser struct {
	closed bool
}

func (c *trackingWriteCloser) Write(data []byte) (int, error) { return len(data), nil }
func (c *trackingWriteCloser) Close() error {
	c.closed = true
	return nil
}

type streamPipeCloseCase struct {
	name          string
	stdinFails    bool
	wantStdinDone bool
}

func TestFixHostexecStartStreamProcessClosesPipesOnError(t *testing.T) {
	t.Parallel()
	cases := []streamPipeCloseCase{
		{"stdin pipe open fails", true, false},
		{"process start fails", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkStartStreamProcessPipeClose(t, tc)
		})
	}
}

func checkStartStreamProcessPipeClose(t *testing.T, tc streamPipeCloseCase) {
	t.Helper()
	stdout := &trackingReadCloser{}
	var stdin *trackingWriteCloser
	openers := streamPipeOpeners{
		stdout: func(*exec.Cmd) (io.ReadCloser, error) { return stdout, nil },
		stdin: func(*exec.Cmd) (io.WriteCloser, error) {
			if tc.stdinFails {
				return nil, errors.New("stdin pipe refused")
			}
			stdin = &trackingWriteCloser{}
			return stdin, nil
		},
	}
	_, err := startStreamProcess(
		context.Background(),
		filepath.Join(t.TempDir(), "missing-process"),
		StreamRequest{Stdin: strings.NewReader("input"), MaxStdinBytes: 5},
		streamLimits{stdout: 1024, stderr: 1024},
		openers,
	)
	if err == nil {
		t.Fatalf("startStreamProcess() error = nil, want error")
	}
	if !stdout.closed {
		t.Fatalf("stdout pipe was not closed after %s", tc.name)
	}
	if tc.wantStdinDone && (stdin == nil || !stdin.closed) {
		t.Fatalf("stdin pipe was not closed after %s", tc.name)
	}
}
