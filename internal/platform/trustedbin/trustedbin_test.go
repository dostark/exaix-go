package trustedbin_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/platform/trustedbin"
)

func writeExecutable(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestResolveTrustedBinaryRejectsUntrustedPaths(t *testing.T) {
	t.Parallel()
	t.Run("trusted git resolves while the OCI helper refuses it", checkTrustedGitAllowed)
	t.Run("symlink escape refuses", checkSymlinkEscape)
	t.Run("prefix escape refuses", checkPrefixEscape)
	t.Run("writable file refuses", checkWritableExecutable)
	t.Run("missing file and non-absolute directory refuse", checkMissingAndRelative)
}

func checkTrustedGitAllowed(t *testing.T) {
	t.Helper()
	t.Parallel()
	dir := t.TempDir()
	gitPath := filepath.Join(dir, "git")
	writeExecutable(t, gitPath, 0o700)
	got, ok := trustedbin.Resolve("git", []string{dir})
	if !ok || got != gitPath {
		t.Fatalf("trustedbin.Resolve(git) = %q, %t, want %q", got, ok, gitPath)
	}
	if path, ok := oci.ResolveTrustedBinary("git", []string{dir}); ok || path != "" {
		t.Fatalf("oci.ResolveTrustedBinary(git) = %q, %t, want refusal", path, ok)
	}
	if found := oci.DiscoverTrustedBinaries([]string{dir}); len(found) != 0 {
		t.Fatalf("oci.DiscoverTrustedBinaries = %v, want no git entry", found)
	}
}

func checkSymlinkEscape(t *testing.T) {
	t.Helper()
	t.Parallel()
	trustedDir, outsideDir := t.TempDir(), t.TempDir()
	outside := filepath.Join(outsideDir, "git")
	writeExecutable(t, outside, 0o700)
	if err := os.Symlink(outside, filepath.Join(trustedDir, "git")); err != nil {
		t.Fatal(err)
	}
	if path, ok := trustedbin.Resolve("git", []string{trustedDir}); ok || path != "" {
		t.Fatalf("symlink escape resolved to %q", path)
	}
}

func checkPrefixEscape(t *testing.T) {
	t.Helper()
	t.Parallel()
	trustedDir := t.TempDir()
	prefixDir := trustedDir + "-evil"
	if err := os.MkdirAll(prefixDir, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(prefixDir) })
	outside := filepath.Join(prefixDir, "git")
	writeExecutable(t, outside, 0o700)
	if err := os.Symlink(outside, filepath.Join(trustedDir, "git")); err != nil {
		t.Fatal(err)
	}
	if path, ok := trustedbin.Resolve("git", []string{trustedDir}); ok || path != "" {
		t.Fatalf("prefix escape resolved to %q", path)
	}
}

func checkWritableExecutable(t *testing.T) {
	t.Helper()
	t.Parallel()
	dir := t.TempDir()
	writeExecutable(t, filepath.Join(dir, "git"), 0o722)
	if path, ok := trustedbin.Resolve("git", []string{dir}); ok || path != "" {
		t.Fatalf("group-writable executable resolved to %q", path)
	}
}

func checkMissingAndRelative(t *testing.T) {
	t.Helper()
	t.Parallel()
	dir := t.TempDir()
	if path, ok := trustedbin.Resolve("git", []string{dir}); ok || path != "" {
		t.Fatalf("missing file resolved to %q", path)
	}
	writeExecutable(t, filepath.Join(dir, "git"), 0o700)
	if path, ok := trustedbin.Resolve("git", []string{"relative"}); ok || path != "" {
		t.Fatalf("relative trusted directory resolved to %q", path)
	}
	if path, ok := trustedbin.Resolve("../git", []string{dir}); ok || path != "" {
		t.Fatalf("separator name resolved to %q", path)
	}
	if path, ok := trustedbin.Resolve("", []string{dir}); ok || path != "" {
		t.Fatalf("empty name resolved to %q", path)
	}
}
