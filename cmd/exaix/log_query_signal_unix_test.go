//go:build unix

package main

import (
	"os"
	"syscall"
	"testing"
)

func TestLogWaitUnixSignals(t *testing.T) {
	for _, value := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(value.String(), func(t *testing.T) {
			assertWaitSignalChild(t, nil, func(process *os.Process) error {
				return process.Signal(value)
			})
		})
	}
}
