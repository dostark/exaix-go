//go:build unix

package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestFixMemoryImportRejectsUnixFIFO(t *testing.T) {
	t.Parallel()

	t.Run("fifo file path", func(t *testing.T) {
		t.Parallel()
		root, explicit := setupImportWorkspace(t)
		fifoPath := filepath.Join(t.TempDir(), "input.md")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Fatal(err)
		}

		code, _, stderr := runMemoryImportInProcess([]string{
			"--from", "markdown", fifoPath, "--portal", "fifo-portal", "--config", explicit,
		}, slog.New(slog.DiscardHandler))
		if code != exitFailure || !strings.Contains(stderr, memoryCategoryPath) {
			t.Fatalf("fifo import: code=%d stderr=%q, want failure with %q",
				code, stderr, memoryCategoryPath)
		}
		if _, err := os.Stat(filepath.Join(root, "Memory", "OKF")); !os.IsNotExist(err) {
			t.Fatalf("Memory/OKF should not have been created after FIFO refusal")
		}
	})

	t.Run("directory with fifo entry", func(t *testing.T) {
		t.Parallel()
		root, explicit := setupImportWorkspace(t)
		dir := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(dir, "pipe.md"), 0o600); err != nil {
			t.Fatal(err)
		}

		code, _, stderr := runMemoryImportInProcess([]string{
			"--from", "markdown", dir, "--portal", "fifo-portal", "--config", explicit,
		}, slog.New(slog.DiscardHandler))
		if code != exitFailure || !strings.Contains(stderr, memoryCategoryPath) {
			t.Fatalf("dir with fifo import: code=%d stderr=%q, want failure with %q",
				code, stderr, memoryCategoryPath)
		}
		if _, err := os.Stat(filepath.Join(root, "Memory", "OKF")); !os.IsNotExist(err) {
			t.Fatalf("Memory/OKF should not have been created after directory FIFO refusal")
		}
	})
}
