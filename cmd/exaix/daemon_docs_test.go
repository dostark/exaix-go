//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDaemonDocumentedRecovery(t *testing.T) {
	t.Parallel()
	assertDaemonGuideContent(t)
	replayDaemonRecoveryFlow(t)
}

func assertDaemonGuideContent(t *testing.T) {
	t.Helper()

	docBytes, err := os.ReadFile("../../docs/daemon.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(docBytes)

	reasons := []string{
		"runtime_dir_unsafe",
		"already_running",
		"endpoint_unsafe",
		"endpoint_path_too_long",
		"journal_<kind>",
		"watch_failed",
		"unsupported_profile",
		"unauthorized",
		"bad_request",
		"stale_instance",
		"stopping",
		"busy",
		"unavailable",
		"stop_timeout",
		"drain_timeout",
		"daemon.audit.degraded",
		"daemon.starting",
		"daemon.ready",
		"file.detected",
		"daemon.control.refused",
		"daemon.start_failed",
		"daemon.stopping",
		"daemon.stopped",
		"stop_reason",
		"journal_failed",
		"A successful `stop` shows that the workspace is free",
	}
	for _, reason := range reasons {
		if !strings.Contains(doc, reason) {
			t.Errorf("docs/daemon.md missing documented reason %q", reason)
		}
	}
	for _, forbidden := range []string{"Phase 255", "D-255-", "TypeScript"} {
		if strings.Contains(doc, forbidden) {
			t.Errorf("docs/daemon.md must not mention %q", forbidden)
		}
	}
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
