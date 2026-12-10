//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
)

var (
	errDaemonPIDUnknown   = errors.New("the daemon holds daemon.lock but exactl daemon status reported no PID")
	errDaemonOutlivedKill = errors.New("daemon.lock is still held after SIGKILL")
)

// forceStop kills the sandbox daemon with SIGKILL and waits until daemon.lock is free. It signals pid only when
// that process works in the sandbox workspace, so a reused PID or a foreign process is never signalled.
func (sb *Sandbox) forceStop(ctx context.Context, pid int) (outcome string, err error) {
	free, err := sb.lockFree()
	switch {
	case err != nil:
		return teardownKillFailed, err
	case free:
		return teardownAlreadyGone, nil
	case pid <= 0:
		return teardownKillFailed, errDaemonPIDUnknown
	}
	if ownErr := sb.ownsProcess(pid); ownErr != nil {
		return teardownKillFailed, ownErr
	}
	if killErr := syscall.Kill(pid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
		return teardownKillFailed, fmt.Errorf("kill %d: %w", pid, killErr)
	}
	gone, err := poll(ctx, sb.lockFree)
	switch {
	case err != nil:
		return teardownKillFailed, err
	case !gone:
		return teardownKillFailed, errDaemonOutlivedKill
	}
	return teardownKilled, nil
}

// ownsProcess checks that the working directory of pid is the sandbox workspace, where exactl daemon start runs
// the daemon.
func (sb *Sandbox) ownsProcess(pid int) error {
	cwd, err := os.Stat("/proc/" + strconv.Itoa(pid) + "/cwd")
	if err != nil {
		return fmt.Errorf("process %d: %w", pid, err)
	}
	workspace, err := os.Stat(sb.workspaceRoot)
	if err != nil {
		return err
	}
	if !os.SameFile(cwd, workspace) {
		return fmt.Errorf("process %d does not run in the sandbox workspace", pid)
	}
	return nil
}

// lockUnheld reports whether no other process holds the flock on lock.
func lockUnheld(lock *os.File) (bool, error) {
	err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
}
