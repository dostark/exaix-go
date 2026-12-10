package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, commandPackage)
	build.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", commandPackage, err, output)
	}
	if err := os.Link(bin, filepath.Join(dir, controllerProgramName)); err != nil {
		t.Fatal(err)
	}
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
		daemonLog, _ := os.ReadFile(filepath.Join(sb.WorkspaceRoot(), defaultRuntimeDir, "daemon.log"))
		t.Fatalf("daemon start = %+v\ndaemon.log:\n%s", started, daemonLog)
	}
	lock, err := os.Open(filepath.Join(sb.WorkspaceRoot(), defaultRuntimeDir, "daemon.lock"))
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
	if _, statErr := os.Stat(sb.Root()); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("Cleanup left the sandbox: %v", statErr)
	}
}
