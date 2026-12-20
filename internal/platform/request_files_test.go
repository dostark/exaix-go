package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestRequestFileIOEnforcesContainment(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.md")
	if err := os.WriteFile(input, []byte("body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertBoundedReads(t, dir, input)
	requests := filepath.Join(dir, "Requests")
	if err := os.Mkdir(requests, 0o700); err != nil {
		t.Fatal(err)
	}
	assertNoReplace(t, requests)
}

func assertBoundedReads(t *testing.T, dir, input string) {
	t.Helper()
	data, err := ReadBoundedInputFile(input, 64)
	if err != nil || string(data) != "body\n" {
		t.Fatalf("read = %q, %v", data, err)
	}
	if _, err = ReadBoundedInputFile(input, 2); !errors.Is(err, ErrRequestFileTooLarge) {
		t.Fatalf("oversized read error = %v", err)
	}
	link := filepath.Join(dir, "link.md")
	if err = os.Symlink(input, link); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadBoundedInputFile(link, 64); !errors.Is(err, ErrRequestInputInvalid) {
		t.Fatalf("symlink read error = %v", err)
	}
	if _, err = ReadBoundedInputFile(filepath.Join(dir, "absent.md"), 64); !errors.Is(err, ErrRequestInputInvalid) {
		t.Fatalf("missing read error = %v", err)
	}
}

func assertNoReplace(t *testing.T, requests string) {
	t.Helper()
	root, err := os.OpenRoot(requests)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	name := "request-12345678.md"
	if writeErr := WriteRequestFileNoReplace(root, name, []byte("first")); writeErr != nil {
		t.Fatalf("first write: %v", writeErr)
	}
	writeErr := WriteRequestFileNoReplace(root, name, []byte("second"))
	if !errors.Is(writeErr, ErrRequestNameOccupied) {
		t.Fatalf("occupied write error = %v", writeErr)
	}
	content, readErr := os.ReadFile(filepath.Join(requests, name))
	if readErr != nil || string(content) != "first" {
		t.Fatalf("preserved content = %q, %v", content, readErr)
	}
	entries, err := os.ReadDir(requests)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		t.Fatalf("leftover entries = %v", entries)
	}
}

func TestWriteRequestFileNoReplaceRefusesSymlinkedDirectory(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(dir, "Requests")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenLocalDir(dir, "Requests"); err == nil {
		t.Fatal("a symlinked request directory was accepted")
	}
}

func requestDigest(data []byte) leaf.Digest {
	sum := sha256.Sum256(data)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func TestReplaceRequestFileComparesDigest(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	name := "request-12345678.md"
	held := []byte("held body\n")
	if err = os.WriteFile(filepath.Join(dir, name), held, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err = ReplaceRequestFile(ctx, root, name, []byte("answered\n"), requestDigest([]byte("other"))); !errors.Is(
		err, ErrRequestChanged) {
		t.Fatalf("changed file error = %v", err)
	}
	oversized := []byte(strings.Repeat("x", schemas.MaxDocumentBytes+1))
	if err = ReplaceRequestFile(ctx, root, name, oversized, requestDigest(held)); !errors.Is(
		err, ErrRequestFileTooLarge) {
		t.Fatalf("oversized result error = %v", err)
	}
	assertFileContent(t, filepath.Join(dir, name), held)
	if err = ReplaceRequestFile(ctx, root, name, []byte("answered\n"), requestDigest(held)); err != nil {
		t.Fatalf("replace: %v", err)
	}
	assertFileContent(t, filepath.Join(dir, name), []byte("answered\n"))
	link := "request-87654321.md"
	if err = os.Symlink(filepath.Join(dir, name), filepath.Join(dir, link)); err != nil {
		t.Fatal(err)
	}
	if err = ReplaceRequestFile(ctx, root, link, []byte("x"), requestDigest([]byte("answered\n"))); !errors.Is(err,
		ErrRequestInputInvalid) {
		t.Fatalf("symlink error = %v", err)
	}
	if err = ReplaceRequestFile(ctx, root, "../"+name, []byte("x"), requestDigest(held)); !errors.Is(err,
		ErrRequestInputInvalid) {
		t.Fatalf("traversal error = %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("leftover entries = %v, %v", entries, err)
	}
	assertFileContent(t, filepath.Join(dir, name), []byte("answered\n"))
	t.Run("write failure", func(t *testing.T) { checkReplaceWriteFailure(t, root, dir, name) })
}

// checkReplaceWriteFailure replaces a file in a read-only directory: the temporary file cannot be created.
func checkReplaceWriteFailure(t *testing.T, root *os.Root, dir, name string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not refuse this user")
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	err := ReplaceRequestFile(t.Context(), root, name, []byte("x"), requestDigest([]byte("answered\n")))
	if !errors.Is(err, ErrRequestWriteFailed) {
		t.Fatalf("read-only directory error = %v", err)
	}
	assertFileContent(t, filepath.Join(dir, name), []byte("answered\n"))
}

func TestBoundedRequestFileReadRefusesFIFOSwapWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	filePath, fifoPath := filepath.Join(dir, "file"), filepath.Join(dir, "fifo")
	if err := os.WriteFile(filePath, []byte("regular"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !createTestFIFO(t, fifoPath) {
		t.Skip("fifo creation is unavailable")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	// ReadBoundedRequestFile reads through rootFiles.readFile. The hook swaps the entry after the path check.
	files := rootFiles{root: root}
	var swapErr error
	files.beforeReadOpen = func() { swapErr = os.Rename(fifoPath, filePath) }
	// A blocking open never returns, so a regression fails through the go test timeout.
	data, _, err := files.readFile(t.Context(), "file", 64)
	if swapErr != nil {
		t.Fatalf("swap: %v", swapErr)
	}
	failed, ok := errors.AsType[*FileReadError](err)
	if data != nil || !ok || failed.Kind != FileReadNotRegular {
		t.Fatalf("swapped read = %q, %v, want FileReadNotRegular", data, err)
	}
}

func assertFileContent(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(want) {
		t.Fatalf("content = %q, %v; want %q", got, err, want)
	}
}
