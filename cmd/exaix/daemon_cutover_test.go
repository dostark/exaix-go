//go:build linux

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// runExactlEmptyPath runs the exactl program beside binary with an empty PATH.
func runExactlEmptyPath(t *testing.T, binary string, args ...string) result {
	t.Helper()
	return runExaixEmptyPath(t, controllerBinary(binary), args...)
}

func runExaixEmptyPath(t *testing.T, binary string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), binary, args...)
	cmd.Env = []string{"PATH="}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := wantOK
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func startDaemonEmptyPath(t *testing.T, binary string, args ...string) (*exec.Cmd, *syncLogBuffer) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"daemon"}, args...)...)
	cmd.Env = privateTempEnv(t, []string{"PATH="})
	// A failed wait reads the output while the daemon still writes it.
	stderr := &syncLogBuffer{started: make(chan struct{})}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return cmd, stderr
}

func startLogWaitEmptyPath(t *testing.T, binary, journalPath, event, sinceRowID string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(), controllerBinary(binary), "log", "wait",
		"--db", journalPath,
		"--event", event,
		"--since-rowid", sinceRowID,
		"--timeout", "10",
	)
	cmd.Env = []string{"PATH="}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, &stdout
}

func runStandaloneRestartLeg(t *testing.T, binary, cfgPath, journalPath string) {
	t.Helper()
	cursor := journalHeadRowID(t, journalPath)
	readyWait, readyOut := startLogWaitEmptyPath(
		t, binary, journalPath, "daemon.ready", strconv.FormatInt(cursor, 10),
	)
	proc, procErr := startDaemonEmptyPath(t, binary, "--config", cfgPath)
	if err := readyWait.Wait(); err != nil || !strings.Contains(readyOut.String(), "daemon.ready") {
		t.Fatalf("second ready wait: err=%v out=%q daemonStderr=%q", err, readyOut.String(), procErr.String())
	}
	stopRes := runExactlEmptyPath(t, binary, "daemon", "stop", "--config", cfgPath)
	if stopRes.code != wantOK {
		t.Fatalf("stop2: code=%d stderr=%q", stopRes.code, stopRes.stderr)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("secondProc exit: %v stderr=%q", err, procErr.String())
	}
}

func TestStandaloneDaemonLifecycle(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)

	root := shortTempDir(t)
	runtimeRel := "cutover-rt"
	cfgPath := writeDaemonConfig(t, root,
		"[system]\nroot = \".\"\n"+
			"[paths]\nruntime = \""+runtimeRel+"\"\nworkspace = \"Workspace\"\nrequests = \"Requests\"\n"+
			"[watcher]\ndebounce_ms = 50\nstability_check = true\n",
	)
	journalPath := filepath.Join(root, runtimeRel, "journal.db")
	defaultJournal := filepath.Join(root, ".exa", "journal.db")

	readyWait, readyOut := startLogWaitEmptyPath(t, binary, journalPath, "daemon.ready", "0")
	firstProc, firstErr := startDaemonEmptyPath(t, binary, "--config", cfgPath)
	if err := readyWait.Wait(); err != nil || !strings.Contains(readyOut.String(), "daemon.ready") {
		t.Fatalf("first ready wait: err=%v out=%q daemonStderr=%q", err, readyOut.String(), firstErr.String())
	}

	status := runExactlEmptyPath(t, binary, "daemon", "status", "--config", cfgPath)
	if status.code != wantOK || !strings.Contains(status.stdout, "Status: Running ✓") {
		t.Fatalf("status: code=%d stdout=%q stderr=%q", status.code, status.stdout, status.stderr)
	}

	cursor := journalHeadRowID(t, journalPath)
	reqFile := filepath.Join(root, "Workspace", "Requests", "cutover-001.md")
	if err := os.WriteFile(reqFile, []byte("standalone-request"), 0o600); err != nil {
		t.Fatal(err)
	}
	detectRes := runExactlEmptyPath(
		t, binary, "log", "wait",
		"--db", journalPath,
		"--event", "file.detected",
		"--since-rowid", strconv.FormatInt(cursor, 10),
		"--timeout", "10",
	)
	if detectRes.code != wantOK || !strings.Contains(detectRes.stdout, "file.detected") {
		t.Fatalf("file.detected wait: code=%d stdout=%q stderr=%q", detectRes.code, detectRes.stdout, detectRes.stderr)
	}

	stop1 := runExactlEmptyPath(t, binary, "daemon", "stop", "--config", cfgPath, "-o", "json")
	if stop1.code != wantOK || !strings.Contains(stop1.stdout, `"status": "stopped"`) {
		t.Fatalf("stop1: code=%d stdout=%q stderr=%q", stop1.code, stop1.stdout, stop1.stderr)
	}
	if err := firstProc.Wait(); err != nil {
		t.Fatalf("firstProc exit: %v stderr=%q", err, firstErr.String())
	}

	runStandaloneRestartLeg(t, binary, cfgPath, journalPath)

	verify := runExactlEmptyPath(t, binary, "log", "verify", "--db", journalPath)
	if verify.code != wantOK || !strings.Contains(verify.stdout, "OK: true") {
		t.Fatalf("log verify: code=%d stdout=%q stderr=%q", verify.code, verify.stdout, verify.stderr)
	}
	if _, err := os.Stat(defaultJournal); !os.IsNotExist(err) {
		t.Fatalf("default journal path should stay absent: %v", err)
	}
}
