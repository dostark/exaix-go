package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const commandPackage = "github.com/dostark/exaix-go/cmd/exaix"

// buildPrograms builds cmd/exaix as exaix and links exactl beside it. It returns the exaix path.
func buildPrograms(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, runtimeProgramName)
	build := exec.CommandContext(t.Context(), "go", "build", "-tags", "exaix_testgit", "-o", bin, commandPackage)
	build.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", commandPackage, err, output)
	}
	if err := os.Link(bin, filepath.Join(dir, controllerProgramName)); err != nil {
		t.Fatal(err)
	}
	writeTestGitStub(t, dir)
	return bin
}

// shortWorkDir keeps the daemon socket path below the Unix socket limit.
func shortWorkDir(t *testing.T) string {
	t.Helper()
	//nolint:usetesting // t.TempDir embeds the full test name, which can exceed the 107-byte Unix socket limit.
	dir, err := os.MkdirTemp("", "sr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// lockHeld reports whether another process holds the flock on file.
func lockHeld(t *testing.T, file *os.File) bool {
	t.Helper()
	err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true
	}
	if err != nil {
		t.Fatalf("flock: %v", err)
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	return false
}

// stopRefusingBin writes an exactl beside a placeholder exaix that refuses daemon stop and passes every other
// command to the real exactl. It returns the placeholder exaix path.
func stopRefusingBin(t *testing.T, realBin string) string {
	t.Helper()
	dir := t.TempDir()
	writeExecutable(t, dir, runtimeProgramName)
	script := "#!/bin/sh\nif [ \"$1\" = daemon ] && [ \"$2\" = stop ]; then echo 'stop refused' >&2; exit 1; fi\n" +
		"exec '" + filepath.Join(filepath.Dir(realBin), controllerProgramName) + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, controllerProgramName), []byte(script), execMode); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, runtimeProgramName)
}

// teardownRecords returns the scenario.teardown records in a JSON log. Numbers stay json.Number.
func teardownRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.Lines(logs.String()) {
		var record map[string]any
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.UseNumber()
		if err := decoder.Decode(&record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if record[slog.MessageKey] == teardownRecord {
			records = append(records, record)
		}
	}
	return records
}

// startedPID reads the PID from the daemon.started line of exactl daemon start.
func startedPID(t *testing.T, started StepObservation) string {
	t.Helper()
	for field := range strings.FieldsSeq(started.Stdout) {
		if pid, found := strings.CutPrefix(field, "pid="); found && started.ExitCode == 0 {
			return pid
		}
	}
	t.Fatalf("daemon start = %+v", started)
	return ""
}

func TestCleanupKillsDaemonWhenStopFails(t *testing.T) {
	realBin := buildPrograms(t)
	scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()))
	pack := basePack()
	pack["Blueprints/Skills/README.md"] = "# Skills\n"
	var logs bytes.Buffer
	opts := sandboxOptions(t, writePack(t, pack), scenario, &logs)
	opts.WorkDir = shortWorkDir(t)
	opts.BaseEnv = os.Environ()
	sb, err := PrepareSandbox(t.Context(), opts)
	if err != nil {
		t.Fatalf("PrepareSandbox: %v", err)
	}
	t.Cleanup(func() {
		stop := exec.CommandContext(context.Background(), filepath.Join(filepath.Dir(realBin), controllerProgramName),
			daemonCommand, daemonStopAction)
		stop.Dir, stop.Env = sb.workspaceRoot, sb.env
		_ = stop.Run()
	})
	executor, err := NewStepExecutor(t.Context(), sb, stopRefusingBin(t, realBin), scenario.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := fakeExactlStep("start-daemon", daemonCommand, []string{daemonStartAction}, nil)
	pid := startedPID(t, executor.Execute(t.Context(), start))
	lock, err := os.Open(filepath.Join(sb.workspaceRoot, defaultRuntimeDir, "daemon.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err = sb.Cleanup(t.Context()); err == nil || !strings.Contains(err.Error(), "stop refused") {
		t.Errorf("Cleanup error = %v, want the refused stop", err)
	}
	if lockHeld(t, lock) {
		t.Error("daemon.lock is still held: the daemon outlived Cleanup")
	}
	if _, statErr := os.Stat(sb.rootDir); statErr != nil {
		t.Errorf("Cleanup removed the sandbox after a failed stop: %v", statErr)
	}
	records := teardownRecords(t, &logs)
	if len(records) != 1 {
		t.Fatalf("scenario.teardown records = %v, want one", records)
	}
	got := records[0]
	if got[slog.LevelKey] != slog.LevelWarn.String() || got["pid"] != json.Number(pid) ||
		got["reason"] != teardownStopFailed || got["outcome"] != teardownKilled || got[logScenarioID] != scenario.ID {
		t.Errorf("scenario.teardown record = %v, want Warn, pid %s, %s, %s", got, pid, teardownStopFailed,
			teardownKilled)
	}
}

func TestCleanupNeverKillsAForeignProcess(t *testing.T) {
	sb, opts := newTestSandbox(t)
	var logs bytes.Buffer
	sb.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	foreign := exec.CommandContext(context.Background(), "cat")
	stdin, err := foreign.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = foreign.Start(); err != nil {
		t.Fatal(err)
	}
	holdLock(t, filepath.Join(sb.workspaceRoot, defaultRuntimeDir))
	dir := t.TempDir()
	writeExecutable(t, dir, runtimeProgramName)
	script := "#!/bin/sh\nif [ \"$2\" = status ]; then echo '{\"status\":\"running\",\"pid\":" +
		strconv.Itoa(foreign.Process.Pid) + "}'; exit 0; fi\nexit 1\n"
	if err = os.WriteFile(filepath.Join(dir, controllerProgramName), []byte(script), execMode); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, runtimeProgramName)
	if _, err = NewStepExecutor(t.Context(), sb, bin, opts.Scenario.ID, nil); err != nil {
		t.Fatal(err)
	}
	sb.daemonStarted = true
	if err = sb.Cleanup(t.Context()); err == nil {
		t.Fatal("Cleanup succeeded although the stop failed")
	}
	// cat ends with exit 0 when its input closes; a SIGKILL from Cleanup would end it first.
	if closeErr := stdin.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if waitErr := foreign.Wait(); waitErr != nil {
		t.Errorf("Cleanup killed a process outside the sandbox: %v", waitErr)
	}
	if records := teardownRecords(t, &logs); len(records) != 1 || records[0]["outcome"] != teardownKillFailed {
		t.Errorf("scenario.teardown records = %v, want one with outcome kill_failed", records)
	}
}

// holdLock takes the daemon.lock flock in runtimeDir for the rest of the test, as a running daemon does.
func holdLock(t *testing.T, runtimeDir string) {
	t.Helper()
	if err := os.MkdirAll(runtimeDir, dirMode); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(runtimeDir, "daemon.lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
}

func TestCleanupStopsDaemonAfterMidScenarioFailure(t *testing.T) {
	bin := buildPrograms(t)
	scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()))
	pack := basePack()
	pack["Blueprints/Skills/README.md"] = "# Skills\n"
	opts := sandboxOptions(t, writePack(t, pack), scenario, &bytes.Buffer{})
	opts.WorkDir = shortWorkDir(t)
	opts.BaseEnv = os.Environ()
	sb, err := PrepareSandbox(t.Context(), opts)
	if err != nil {
		t.Fatalf("PrepareSandbox: %v", err)
	}
	executor, err := NewStepExecutor(t.Context(), sb, bin, scenario.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sb.Cleanup(context.Background()) })
	started := executor.Execute(t.Context(), fakeExactlStep("start-daemon", "daemon", []string{"start"}, nil))
	if started.ExitCode != 0 || !strings.Contains(started.Stdout, "daemon.started") {
		daemonLog, _ := os.ReadFile(filepath.Join(sb.workspaceRoot, defaultRuntimeDir, "daemon.log"))
		t.Fatalf("daemon start = %+v\ndaemon.log:\n%s", started, daemonLog)
	}
	lock, err := os.Open(filepath.Join(sb.workspaceRoot, defaultRuntimeDir, "daemon.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if !lockHeld(t, lock) {
		t.Fatal("the started daemon does not hold daemon.lock")
	}
	escape := ScenarioStep{ID: "escape", Type: "write-file", Path: "../escape.md", Content: new("x")}
	assertObservation(t, executor.Execute(t.Context(), escape), 1, InfraSandboxPathRejected)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err = sb.Cleanup(cancelled); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if lockHeld(t, lock) {
		t.Error("daemon.lock is still held after Cleanup")
	}
	if _, statErr := os.Stat(sb.rootDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("Cleanup left the sandbox: %v", statErr)
	}
}
