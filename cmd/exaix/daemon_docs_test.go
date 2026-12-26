//go:build linux

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDaemonDocumentedRecovery(t *testing.T) {
	t.Parallel()
	replayDaemonRecoveryFlow(t)
}

func replayDaemonRecoveryFlow(t *testing.T) {
	t.Helper()

	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	journalPath := filepath.Join(root, ".exa", "journal.db")

	before := runExactl(t, binary, "daemon", "status", "--config", cfgPath)
	if before.code != wantOK || !strings.Contains(before.stdout, "Status: Stopped ✗") {
		t.Fatalf("clean status: code=%d stdout=%q stderr=%q", before.code, before.stdout, before.stderr)
	}

	readyWait, readyOut := startLogWaitEmptyPath(t, binary, journalPath, "daemon.ready", "0")
	first, firstScanner := startDaemonProcess(t, binary, "--config", cfgPath)
	if err := readyWait.Wait(); err != nil || !strings.Contains(readyOut.String(), "daemon.ready") {
		t.Fatalf("documented log wait: err=%v out=%q", err, readyOut.String())
	}

	live := runExactl(t, binary, "daemon", "status", "--config", cfgPath)
	if live.code != wantOK || !strings.Contains(live.stdout, "Status: Running ✓") {
		t.Fatalf("documented status: code=%d stdout=%q", live.code, live.stdout)
	}

	dup := runExaix(t, binary, "daemon", "--config", cfgPath)
	if dup.code != wantAlreadyRunning || !strings.Contains(dup.stderr, "daemon error: already_running") {
		t.Fatalf("documented refusal: code=%d stderr=%q", dup.code, dup.stderr)
	}

	if err := first.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for firstScanner.Scan() {
	}
	_ = first.Wait()

	replayDaemonRestartAndVerify(t, binary, cfgPath, journalPath)
}

func replayDaemonRestartAndVerify(t *testing.T, binary, cfgPath, journalPath string) {
	t.Helper()

	second, secondScanner := startDaemonProcess(t, binary, "--config", cfgPath)
	waitForDaemonReadyLog(t, secondScanner)
	stopRes := runExactl(t, binary, "daemon", "stop", "--config", cfgPath, "-o", "json")
	if stopRes.code != wantOK || !strings.Contains(stopRes.stdout, `"status": "stopped"`) {
		t.Fatalf("documented stop: code=%d stdout=%q stderr=%q", stopRes.code, stopRes.stdout, stopRes.stderr)
	}
	for secondScanner.Scan() {
	}
	if err := second.Wait(); err != nil {
		t.Fatalf("second daemon exit: %v", err)
	}

	verify := runExactl(t, binary, "log", "verify", "--db", journalPath)
	if verify.code != wantOK || !strings.Contains(verify.stdout, "OK: true") ||
		!strings.HasSuffix(verify.stdout, "checkpoints: 0\npin: none\n") || verify.stderr != "" {
		t.Fatalf("documented log verify: code=%d stdout=%q stderr=%q", verify.code, verify.stdout, verify.stderr)
	}
}
