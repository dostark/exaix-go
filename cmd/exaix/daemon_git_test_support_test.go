//go:build unix

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/platform/trustedbin"
)

const (
	testGitAcceptedVersion = "2.43.0"
	testGitOldVersion      = "2.29.9"
)

func writeTestGitWrapper(t *testing.T, dir, version string) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up host git: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(gitPath)
	if err != nil {
		t.Fatalf("resolve host git: %v", err)
	}
	script := fmt.Sprintf("#!/bin/sh\nif [ \"${1:-}\" = \"--version\" ]; then\n"+
		"  printf 'git version %s\\n'\n  exit 0\nfi\nexec %q \"$@\"\n", version, resolved)
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatalf("write test git wrapper: %v", err)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatalf("chmod test git wrapper: %v", err)
	}
}

func testGitTrustedDirs(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	writeTestGitWrapper(t, dir, testGitAcceptedVersion)
	return []string{dir}
}

func writeTestGitBlockingWrapper(t *testing.T, dir, marker string) {
	t.Helper()
	writeTestGitBlockingWrapperFor(t, dir, marker, "ls-tree")
}

func writeTestGitBlockingUpdateRefWrapper(t *testing.T, dir, marker string) {
	t.Helper()
	writeTestGitBlockingWrapperFor(t, dir, marker, "update-ref")
}

func writeTestGitBlockingWrapperFor(t *testing.T, dir, marker, command string) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up host git: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(gitPath)
	if err != nil {
		t.Fatalf("resolve host git: %v", err)
	}
	script := fmt.Sprintf("#!/bin/sh\nif [ \"${1:-}\" = \"--version\" ]; then\n"+
		"  printf 'git version %s\\n'\n  exit 0\nfi\n"+
		"case \" $* \" in\n  *\" %s \"*)\n    printf 'started\\n' > %q\n    sleep 30\n    ;;\nesac\n"+
		"exec %q \"$@\"\n", testGitAcceptedVersion, command, marker, resolved)
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatalf("write blocking test git wrapper: %v", err)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatalf("chmod blocking test git wrapper: %v", err)
	}
}

func testGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up host git: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), gitPath, args...)
	cmd.Dir = dir
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v\nstderr=%s", args, dir, err, stderr.String())
	}
	return strings.TrimSuffix(stdout.String(), "\n")
}

func waitForTestMarker(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		//nolint:forbidigo // Polls for the blocking Git wrapper start marker.
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("marker file %s did not appear", path)
}

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up host git: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), gitPath, args...)
	cmd.Dir = dir
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v\nstderr=%s", args, dir, err, stderr.String())
	}
}

func newTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runTestGit(t, dir, "init", "-q")
	runTestGit(t, dir, "config", "user.name", "Exaix Test")
	runTestGit(t, dir, "config", "user.email", "exaix@example.invalid")
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", "-A")
	runTestGit(t, dir, "commit", "-q", "-m", "base")
	return dir
}

func newTestGitRunner(t *testing.T, trustedDirs []string) *hostexec.Runner {
	t.Helper()
	resolved, ok := trustedbin.Resolve("git", trustedDirs)
	if !ok {
		t.Fatal("test git wrapper did not resolve")
	}
	runner, err := hostexec.NewRunner(
		l1.ProcessPolicy{Approved: []string{"git"}},
		map[string]string{"git": resolved},
	)
	if err != nil {
		t.Fatalf("new test git runner: %v", err)
	}
	return runner
}

func journalHasAction(t *testing.T, path, action string) (int, bool) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		return 0, false
	}
	store, err := journalstore.Open(path, journalstore.Options{})
	if err != nil {
		return 0, false
	}
	defer func() { _ = store.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = store.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	reader, err := journalstore.OpenQuery(ctx, path, journalstore.QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	rows, err := reader.List(ctx, journalstore.ActivityFilter{
		ActionType: action, Limit: journalstore.MaxListLimit,
	}, journalstore.ListOptions{DisplayOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	return len(rows), true
}

// testPortalAdapter returns a portal adapter whose Git runner is the host git, so planning wiring can build
// the ignore check that production derives from the same runner.
func testPortalAdapter(t *testing.T) *daemonPortalAdapter {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up host git: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(gitPath)
	if err != nil {
		t.Fatalf("resolve host git: %v", err)
	}
	runner, err := hostexec.NewRunner(
		l1.ProcessPolicy{Approved: []string{"git"}}, map[string]string{"git": resolved},
	)
	if err != nil {
		t.Fatalf("new git runner: %v", err)
	}
	return &daemonPortalAdapter{portalRoots: &daemonPortalRoots{gitRunner: runner}}
}
