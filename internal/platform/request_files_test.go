package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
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
