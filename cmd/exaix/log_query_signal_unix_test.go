//go:build unix

package main

import (
	"os"
	"syscall"
	"testing"
)

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestLogWaitUnixSignals(t *testing.T) {
	t.Parallel()
	for _, value := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(value.String(), func(t *testing.T) {
			assertWaitSignalChild(t, nil, func(process *os.Process) error {
				return process.Signal(value)
			})
		})
	}
}
