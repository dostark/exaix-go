//go:build linux

package daemonhost

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const (
	spawnRuntime = ".exa"
	spawnConfig  = "/workspace/exa.config.toml"
	// A child that prints its argv, its PID and its session ID, then exits with status 3.
	earlyExitStub = "#!/bin/sh\n" +
		"echo \"argv=$*\"\n" +
		"read -r stat < /proc/$$/stat\n" +
		"set -- $stat\n" +
		"echo \"pid=$1 sid=$6\"\n" +
		"echo \"stderr line\" >&2\n" +
		"exit 3\n"
	// A child that stays alive until a signal ends it.
	blockingStub = "#!/bin/sh\nexec sleep infinity\n"
	stubMode     = 0o700
)

func writeStub(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "exaix")
	if err := os.WriteFile(path, []byte(body), stubMode); err != nil {
		t.Fatal(err)
	}
	return path
}

func spawnStub(t *testing.T, root, body string) *SpawnedDaemon {
	t.Helper()
	spawned, err := SpawnDetached(t.Context(), SpawnOptions{
		Executable: writeStub(t, body),
		ConfigPath: spawnConfig,
		Root:       root,
		RuntimeDir: spawnRuntime,
		Env:        []string{"PATH=" + os.Getenv("PATH")},
	})
	if err != nil {
		t.Fatalf("SpawnDetached: %v", err)
	}
	t.Cleanup(func() { _ = spawned.Stop(t.Context()) })
	return spawned
}

// TestSpawnDetachedReportsEarlyExitAndLogFile checks the argv, the new session, the 0600 log and the early exit.
func TestSpawnDetachedReportsEarlyExitAndLogFile(t *testing.T) {
	root := t.TempDir()
	spawned := spawnStub(t, root, earlyExitStub)
	<-spawned.Exited
	exitErr, ok := errors.AsType[*exec.ExitError](spawned.ExitError())
	if !ok || exitErr.ExitCode() != 3 {
		t.Fatalf("Exited delivered %v, want exit status 3", exitErr)
	}
	if want := filepath.Join(root, spawnRuntime, "daemon.log"); spawned.LogPath != want {
		t.Fatalf("LogPath = %q, want %q", spawned.LogPath, want)
	}
	info, err := os.Lstat(spawned.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != lockFileMode || !info.Mode().IsRegular() {
		t.Fatalf("daemon.log mode = %v, want regular 0600", info.Mode())
	}
	data, err := os.ReadFile(spawned.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	pid := strconv.Itoa(spawned.PID)
	for _, want := range []string{
		"argv=daemon --config " + spawnConfig, "pid=" + pid + " sid=" + pid, "stderr line",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("daemon.log %q lacks %q", log, want)
		}
	}
}

// TestSpawnedDaemonStopEndsTheChild checks that Stop ends a child that is still running and reaps it.
func TestSpawnedDaemonStopEndsTheChild(t *testing.T) {
	spawned := spawnStub(t, t.TempDir(), blockingStub)
	if err := spawned.Stop(t.Context()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	<-spawned.Exited
	if err := syscall.Kill(spawned.PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("child %d still exists after Stop: %v", spawned.PID, err)
	}
	if err := spawned.Stop(t.Context()); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

// TestSpawnDetachedRefusesUnsafeInputs checks the log, runtime and path refusals before any child starts.
func TestSpawnDetachedRefusesUnsafeInputs(t *testing.T) {
	stub := writeStub(t, earlyExitStub)
	symlinkedLog := t.TempDir()
	runtimeDir := filepath.Join(symlinkedLog, spawnRuntime)
	if err := os.Mkdir(runtimeDir, runtimeDirMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), filepath.Join(runtimeDir, "daemon.log")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		opts SpawnOptions
		want error
	}{
		"symlinked log": {SpawnOptions{
			Executable: stub, ConfigPath: spawnConfig, Root: symlinkedLog,
			RuntimeDir: spawnRuntime,
		}, ErrRuntimeDirUnsafe},
		"escaping runtime": {SpawnOptions{
			Executable: stub, ConfigPath: spawnConfig, Root: t.TempDir(),
			RuntimeDir: "../outside",
		}, ErrRuntimeDirUnsafe},
		"relative executable": {SpawnOptions{
			Executable: "exaix", ConfigPath: spawnConfig, Root: t.TempDir(),
			RuntimeDir: spawnRuntime,
		}, ErrSpawnFailed},
		"relative config": {SpawnOptions{
			Executable: stub, ConfigPath: "exa.config.toml", Root: t.TempDir(),
			RuntimeDir: spawnRuntime,
		}, ErrSpawnFailed},
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := SpawnDetached(t.Context(), entry.opts); !errors.Is(err, entry.want) {
				t.Fatalf("SpawnDetached err = %v, want %v", err, entry.want)
			}
		})
	}
}

// TestSpawnDetachedReplacesAWiderLog checks that a log left with wider permissions is narrowed and truncated.
func TestSpawnDetachedReplacesAWiderLog(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, spawnRuntime)
	if err := os.Mkdir(runtimeDir, runtimeDirMode); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(runtimeDir, "daemon.log")
	if err := os.WriteFile(old, []byte("previous instance\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(old, 0o644); err != nil {
		t.Fatal(err)
	}
	spawned := spawnStub(t, root, earlyExitStub)
	<-spawned.Exited
	data, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "previous instance") {
		t.Fatalf("daemon.log kept the previous instance: %q", data)
	}
	if info, statErr := os.Stat(old); statErr != nil || info.Mode().Perm() != lockFileMode {
		t.Fatalf("daemon.log mode = %v (%v), want 0600", info.Mode(), statErr)
	}
}
