//go:build unix

package main

import (
	"os"
	"syscall"
)

func logWaitSignals() []os.Signal { return []os.Signal{os.Interrupt, syscall.SIGTERM} }
