//go:build !linux

package main

import (
	"context"
	"errors"
	"os"
)

var errForcedStopUnsupported = errors.New("a forced daemon stop needs Linux")

// forceStop does not signal on non-Linux targets, which never start a daemon.
func (sb *Sandbox) forceStop(_ context.Context, _ int) (outcome string, err error) {
	return teardownKillFailed, errForcedStopUnsupported
}

// lockUnheld reports false on non-Linux targets, which have no daemon lock.
func lockUnheld(_ *os.File) (bool, error) { return false, errForcedStopUnsupported }
