package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newTestRunRoot(t *testing.T, dir string) (*ScopedRoots, *RunRoot) {
	t.Helper()
	roots := newRoots(t)
	activate(t, roots, testGrant(1, OperationRead, OperationList, OperationPublish), dir)
	request := testRequest(1)
	reader, err := roots.Reader(request)
	must(t, err)
	lister, err := roots.Lister(request)
	must(t, err)
	publisher, err := roots.Publisher(request)
	must(t, err)
	root, err := NewRunRoot(reader, lister, publisher)
	must(t, err)
	return roots, root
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
	t.Run("refuses inactive generation", testRunRootRemoveInactiveGeneration)
	t.Run("holds writer lock and lease", func(t *testing.T) {
		t.Run("lease", testRunRootRemoveHoldsLease)
		t.Run("writer lock", testRunRootRemoveHoldsWriterLock)
	})
}

func testRunRootRemoveRegular(t *testing.T) {
	dir := t.TempDir()
	name := "runs/run-1/slots/grant/grant-11111111-1111-4111-8111-111111111111"
	writeRunTestFile(t, dir, name, "descriptor")
	_, root := newTestRunRoot(t, dir)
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
	_, root := newTestRunRoot(t, dir)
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
	_, root := newTestRunRoot(t, dir)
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
	_, root := newTestRunRoot(t, dir)
	err := root.RemoveRunFile(t.Context(), "runs/run-1/slots/grant/absent")
	if readErrorKind(err) != FileReadMissing {
		t.Fatalf("missing error = %v, want FileReadMissing", err)
	}
}

func testRunRootRemoveInactiveGeneration(t *testing.T) {
	dir := t.TempDir()
	name := "runs/run-1/slots/grant/grant-11111111-1111-4111-8111-111111111111"
	writeRunTestFile(t, dir, name, "descriptor")
	roots, root := newTestRunRoot(t, dir)
	activate(t, roots, testGrant(2, OperationRead, OperationList, OperationPublish), dir)
	err := root.RemoveRunFile(t.Context(), name)
	if denialReason(err) != DenialStaleGeneration {
		t.Fatalf("inactive generation error = %v, want DenialStaleGeneration", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); statErr != nil {
		t.Fatalf("inactive generation removed the file: %v", statErr)
	}
}

func testRunRootRemoveHoldsLease(t *testing.T) {
	dir := t.TempDir()
	name := "runs/run-1/slots/grant/grant-11111111-1111-4111-8111-111111111111"
	writeRunTestFile(t, dir, name, "descriptor")
	roots, root := newTestRunRoot(t, dir)
	observed := make(chan Operation, 1)
	leaseErr := make(chan error, 1)
	roots.hooks.insideLease = func(operation Operation) {
		if root.publisher.entry.mu.TryLock() {
			root.publisher.entry.mu.Unlock()
			leaseErr <- errors.New("generation lease was not held")
		}
		observed <- operation
	}
	if err := root.RemoveRunFile(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if got := <-observed; got != OperationPublish {
		t.Errorf("lease operation = %q, want %q", got, OperationPublish)
	}
	select {
	case err := <-leaseErr:
		t.Error(err)
	default:
	}
}

func testRunRootRemoveHoldsWriterLock(t *testing.T) {
	dir := t.TempDir()
	name := "runs/run-1/slots/grant/grant-11111111-1111-4111-8111-111111111111"
	writeRunTestFile(t, dir, name, "descriptor")
	roots, root := newTestRunRoot(t, dir)
	locked := make(chan struct{})
	release := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- root.publisher.WithWriterLock(t.Context(), func() error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	attempted := make(chan struct{})
	roots.hooks.beforeWriter = func() {
		select {
		case <-attempted:
		default:
			close(attempted)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	removalDone := make(chan error, 1)
	go func() { removalDone <- root.RemoveRunFile(ctx, name) }()
	<-attempted
	cancel()
	if err := <-removalDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("blocked removal error = %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); statErr != nil {
		t.Fatalf("blocked removal changed the file: %v", statErr)
	}
	close(release)
	must(t, <-holderDone)
	roots.hooks.beforeWriter = nil
	if err := root.RemoveRunFile(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released removal left the file: %v", err)
	}
}
