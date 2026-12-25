package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestRunRoot(t *testing.T, dir string) *RunRoot {
	t.Helper()
	root, err := OpenRunRoot(dir)
	must(t, err)
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func writeRunTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readErrorKind(err error) FileReadKind {
	if readErr, ok := errors.AsType[*FileReadError](err); ok {
		return readErr.Kind
	}
	return ""
}

func TestRunRootRemoveRunFile(t *testing.T) {
	t.Run("removes a regular file", testRunRootRemoveRegular)
	t.Run("refuses symlink and directory", testRunRootRemoveRefusesSymlinkAndDirectory)
	t.Run("refuses traversal", testRunRootRemoveRefusesTraversal)
	t.Run("maps missing to missing category", testRunRootRemoveMissing)
	t.Run("refuses closed root", testRunRootRefusesClosedRoot)
	t.Run("atomic write refuses unsafe destinations", testRunRootWriteRefusesUnsafe)
}

func testRunRootRemoveRegular(t *testing.T) {
	dir := t.TempDir()
	name := "runs/run-1/slots/grant/grant-11111111-1111-4111-8111-111111111111"
	writeRunTestFile(t, dir, name, "descriptor")
	root := newTestRunRoot(t, dir)
	if err := root.RemoveRunFile(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed file stat error = %v", err)
	}
	if err := root.RemoveRunFile(t.Context(), name); readErrorKind(err) != FileReadMissing {
		t.Fatalf("repeat removal error = %v, want FileReadMissing", err)
	}
}

func testRunRootRemoveRefusesSymlinkAndDirectory(t *testing.T) {
	dir := t.TempDir()
	target := "target.txt"
	writeRunTestFile(t, dir, target, "target bytes")
	link := "runs/run-1/slots/grant/link"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, filepath.FromSlash(link))), 0o700); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, "../../../../"+target, filepath.Join(dir, filepath.FromSlash(link)))
	directory := "runs/run-1/slots/grant/directory"
	if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(directory)), 0o700); err != nil {
		t.Fatal(err)
	}
	root := newTestRunRoot(t, dir)
	if err := root.RemoveRunFile(t.Context(), link); readErrorKind(err) != FileReadSymlink {
		t.Fatalf("symlink error = %v, want FileReadSymlink", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(link))); err != nil {
		t.Fatalf("the symlink was removed: %v", err)
	}
	if got := readText(t, filepath.Join(dir, target)); got != "target bytes" {
		t.Fatalf("symlink target changed to %q", got)
	}
	if err := root.RemoveRunFile(t.Context(), directory); readErrorKind(err) != FileReadNotRegular {
		t.Fatalf("directory error = %v, want FileReadNotRegular", err)
	}
	if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(directory))); err != nil || !info.IsDir() {
		t.Fatalf("directory was removed: %v, %v", info, err)
	}
}

func testRunRootRemoveRefusesTraversal(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "root")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "escape.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := newTestRunRoot(t, dir)
	for _, name := range []string{
		"../escape.txt", "a/../../escape.txt", filepath.ToSlash(outside), `a\b`,
	} {
		if err := root.RemoveRunFile(t.Context(), name); readErrorKind(err) != FileReadInvalidName {
			t.Errorf("RemoveRunFile(%q) = %v, want FileReadInvalidName", name, err)
		}
	}
	if got := readText(t, outside); got != "outside" {
		t.Fatalf("outside file changed to %q", got)
	}
}

func testRunRootRemoveMissing(t *testing.T) {
	dir := t.TempDir()
	root := newTestRunRoot(t, dir)
	err := root.RemoveRunFile(t.Context(), "runs/run-1/slots/grant/absent")
	if readErrorKind(err) != FileReadMissing {
		t.Fatalf("missing error = %v, want FileReadMissing", err)
	}
}

func testRunRootRefusesClosedRoot(t *testing.T) {
	dir := t.TempDir()
	name := "runs/run-1/slots/grant/grant-11111111-1111-4111-8111-111111111111"
	writeRunTestFile(t, dir, name, "descriptor")
	root := newTestRunRoot(t, dir)
	must(t, root.Close())
	if err := root.RemoveRunFile(t.Context(), name); readErrorKind(err) != FileReadClosed {
		t.Fatalf("closed RemoveRunFile error = %v, want FileReadClosed", err)
	}
	if err := root.WriteRunFile(t.Context(), "out.txt", []byte("x")); readErrorKind(err) != FileReadClosed {
		t.Fatalf("closed WriteRunFile error = %v, want FileReadClosed", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); statErr != nil {
		t.Fatalf("closed root removed the file: %v", statErr)
	}
}

func testRunRootWriteRefusesUnsafe(t *testing.T) {
	outside := fixtureTree(t, map[string]string{"secret.txt": "secret"})
	dest := fixtureTree(t, map[string]string{"out/existing.txt": "old"})
	secret := filepath.Join(outside, "secret.txt")
	must(t, os.Mkdir(filepath.Join(dest, "out", "directory.txt"), 0o700))
	mustSymlink(t, secret, filepath.Join(dest, "out", "linked.txt"))
	mustSymlink(t, outside, filepath.Join(dest, "linkdir"))
	mustSymlink(t, "out", filepath.Join(dest, "inner"))

	root := newTestRunRoot(t, dest)
	must(t, root.WriteRunFile(t.Context(), "out/new.txt", []byte("content")))
	if got := readText(t, filepath.Join(dest, "out", "new.txt")); got != "content" {
		t.Fatalf("written = %q, want content", got)
	}
	entries, err := os.ReadDir(filepath.Join(dest, "out"))
	must(t, err)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), publishTempPrefix) {
			t.Errorf("temporary file %q left behind", entry.Name())
		}
	}
	must(t, os.Remove(filepath.Join(dest, "out", "new.txt")))

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := root.WriteRunFile(canceled, "out/canceled.txt", []byte("x")); !errors.Is(err, context.Canceled) {
		t.Errorf("WriteRunFile(canceled) = %v, want context.Canceled", err)
	}
	if err := root.EnsureRunDir(canceled, "sub"); !errors.Is(err, context.Canceled) {
		t.Errorf("EnsureRunDir(canceled) = %v, want context.Canceled", err)
	}
	for _, bad := range []string{
		"../escape.txt", "/tmp/escape.txt", "out/linked.txt", "out/directory.txt",
		"linkdir/new.txt", "inner/new.txt", "absent/new.txt", "", `out\x.txt`, "out/.publish-x",
	} {
		if writeErr := root.WriteRunFile(t.Context(), bad, []byte("x")); writeErr == nil {
			t.Errorf("WriteRunFile(%q) succeeded, want error", bad)
		}
	}
	if got := readText(t, secret); got != "secret" {
		t.Fatalf("outside secret modified: %q", got)
	}
}
