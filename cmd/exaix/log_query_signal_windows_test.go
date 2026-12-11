package main

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

const controlBreakEvent = 1

func TestLogWaitWindowsInterrupt(t *testing.T) {
	t.Parallel()
	kernel := syscall.NewLazyDLL("kernel32.dll")
	generate := kernel.NewProc("GenerateConsoleCtrlEvent")
	console := kernel.NewProc("GetConsoleWindow")
	if present, _, _ := console.Call(); present == 0 {
		t.Skip("requires a Windows console for Control-Break delivery")
	}
	assertWaitSignalChild(t, func(cmd *exec.Cmd) {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	}, func(process *os.Process) error {
		ok, _, err := generate.Call(controlBreakEvent, uintptr(process.Pid))
		if ok == 0 {
			return err
		}
		return nil
	})
}
