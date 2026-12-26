//go:build linux

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const (
	wantAlreadyRunning = 4
	daemonConfigName   = "exa.config.toml"
)

type daemonLogLine struct {
	Level          string `json:"level"`
	Msg            string `json:"msg"`
	State          string `json:"state"`
	Generation     string `json:"generation"`
	InstanceID     string `json:"instance_id"`
	Category       string `json:"category"`
	Reason         string `json:"reason"`
	ProviderEgress string `json:"provider_egress"`
	raw            string
}

func writeDaemonConfig(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, daemonConfigName)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func startDaemonProcess(t *testing.T, binary string, args ...string) (*exec.Cmd, *bufio.Scanner) {
	t.Helper()
	return startDaemonProcessEnv(t, nil, binary, args...)
}

// startDaemonProcessEnv starts the daemon with env, or with the environment of the test when env is nil.
func startDaemonProcessEnv(
	t *testing.T, env []string, binary string, args ...string,
) (*exec.Cmd, *bufio.Scanner) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"daemon"}, args...)...)
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return cmd, bufio.NewScanner(stderrPipe)
}

func waitForDaemonStarting(t *testing.T, scanner *bufio.Scanner) []daemonLogLine {
	t.Helper()
	var lines []daemonLogLine
	for scanner.Scan() {
		var entry daemonLogLine
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		entry.raw = scanner.Text()
		lines = append(lines, entry)
		if entry.Msg == "daemon.state" && entry.State == "starting" {
			return lines
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read daemon stderr: %v", err)
	}
	t.Fatalf("daemon exited before state starting (records=%+v)", lines)
	return nil
}

func stopDaemonProcess(t *testing.T, proc *exec.Cmd, scanner *bufio.Scanner) {
	t.Helper()
	stopDaemonProcessInto(t, proc, scanner, io.Discard)
}

// stopDaemonProcessInto stops the daemon and copies its remaining log lines to logs.
func stopDaemonProcessInto(t *testing.T, proc *exec.Cmd, scanner *bufio.Scanner, logs io.Writer) {
	t.Helper()
	if err := proc.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal daemon: %v", err)
	}
	for scanner.Scan() {
		_, _ = fmt.Fprintln(logs, scanner.Text())
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("daemon exit: %v", err)
	}
}

func parseDaemonLogLines(raw string) []daemonLogLine {
	var records []daemonLogLine
	for line := range strings.SplitSeq(raw, "\n") {
		var rec daemonLogLine
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		records = append(records, rec)
	}
	return records
}

func hasDaemonRecord(records []daemonLogLine, msg string, requireGen bool) bool {
	for _, rec := range records {
		if rec.Msg == msg && (!requireGen || rec.Generation != "") {
			return true
		}
	}
	return false
}

func TestDaemonOwnsOneWorkspace(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	workspace := t.TempDir()
	configPath := writeDaemonConfig(t, workspace, "[system]\nroot = \".\"\n")

	first, firstScanner := startDaemonProcess(t, binary, "--config", configPath)
	waitForDaemonStarting(t, firstScanner)

	second := runExaix(t, binary, "daemon", "--config", configPath)
	if second.code != wantAlreadyRunning || !strings.Contains(second.stderr, "daemon error: already_running") {
		t.Fatalf("second daemon: code %d, stderr %q, want exit %d and already_running",
			second.code, second.stderr, wantAlreadyRunning)
	}

	linkRoot := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(workspace, linkRoot); err != nil {
		t.Fatal(err)
	}
	linkConfig := writeDaemonConfig(t, t.TempDir(), "[system]\nroot = \""+filepath.ToSlash(linkRoot)+"\"\n")
	viaLink := runExaix(t, binary, "daemon", "--config", linkConfig)
	if viaLink.code != wantAlreadyRunning || !strings.Contains(viaLink.stderr, "daemon error: already_running") {
		t.Fatalf("symlink root daemon: code %d, stderr %q, want exit %d and already_running",
			viaLink.code, viaLink.stderr, wantAlreadyRunning)
	}

	stopDaemonProcess(t, first, firstScanner)

	third, thirdScanner := startDaemonProcess(t, binary, "--config", configPath)
	waitForDaemonStarting(t, thirdScanner)
	stopDaemonProcess(t, third, thirdScanner)
}

func setupUnsafeRuntimeDir(t *testing.T, kind, root string) string {
	t.Helper()
	switch kind {
	case "symlink":
		if err := os.Symlink(t.TempDir(), filepath.Join(root, ".exa")); err != nil {
			t.Fatal(err)
		}
	case "file":
		if err := os.WriteFile(filepath.Join(root, ".exa"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	case "mode0755":
		mkdirChmod(t, filepath.Join(root, ".exa"), 0o755)
	case "groupWritable":
		mkdirChmod(t, filepath.Join(root, ".exa"), 0o770)
	case "symlinkJournal":
		dir := filepath.Join(root, ".exa")
		mkdirChmod(t, dir, 0o700)
		target := filepath.Join(t.TempDir(), "other.db")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "journal.db")); err != nil {
			t.Fatal(err)
		}
	case "dot":
		return "[system]\nroot = \".\"\n[paths]\nruntime = \".\"\n"
	case "escape":
		return "[system]\nroot = \".\"\n[paths]\nruntime = \"../escape\"\n"
	}
	return "[system]\nroot = \".\"\n"
}

func mkdirChmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Mkdir(path, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestDaemonRefusesUnsafeRuntimeDir(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	cases := map[string]struct {
		kind string
		want string
	}{
		"symlink runtime dir":        {"symlink", "symlink"},
		"file runtime dir":           {"file", "not_regular"},
		"0755 runtime dir":           {"mode0755", "runtime_dir_unsafe"},
		"group-writable runtime dir": {"groupWritable", "runtime_dir_unsafe"},
		"symlinked journal.db":       {"symlinkJournal", "runtime_dir_unsafe"},
		"dot runtime dir":            {"dot", "runtime_dir_unsafe"},
		"escaping runtime dir":       {"escape", "runtime_dir_unsafe"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			cfgPath := writeDaemonConfig(t, root, setupUnsafeRuntimeDir(t, tc.kind, root))
			got := runExaix(t, binary, "daemon", "--config", cfgPath)
			if got.code != wantInvalid || !strings.Contains(got.stderr, "daemon error: "+tc.want) {
				t.Fatalf("got code %d, stderr %q, want exit 1 and %s", got.code, got.stderr, tc.want)
			}
		})
	}
}

func TestDaemonEmitsConfigLifecycle(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)

	validRoot := t.TempDir()
	validCfg := writeDaemonConfig(t, validRoot, "[system]\nroot = \".\"\nlog_level = \"info\"\n")
	proc, scanner := startDaemonProcess(t, binary, "--config", validCfg)
	records := waitForDaemonStarting(t, scanner)
	stopDaemonProcess(t, proc, scanner)
	if !hasDaemonRecord(records, "config.loaded", true) {
		t.Fatalf("missing config.loaded with generation in %+v", records)
	}

	invalidRoot := t.TempDir()
	secretValue := "super-secret-invalid-level"
	invalidCfg := writeDaemonConfig(t, invalidRoot, "[system]\nlog_level = \""+secretValue+"\"\n")
	got := runExaix(t, binary, "daemon", "--config", invalidCfg)
	if got.code != wantInvalid {
		t.Fatalf("invalid config: code %d, stderr %q, want exit 1", got.code, got.stderr)
	}
	if strings.Contains(got.stderr, secretValue) || strings.Contains(got.stderr, invalidRoot) {
		t.Fatalf("stderr leaked authored value or path: %q", got.stderr)
	}
	if !hasDaemonRecord(parseDaemonLogLines(got.stderr), "config.load_failed", false) {
		t.Fatalf("missing config.load_failed JSON record in stderr: %q", got.stderr)
	}
}
