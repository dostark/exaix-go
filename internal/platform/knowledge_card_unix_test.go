//go:build unix

package platform

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestFixKnowledgeCardRefusesUnixFIFOConfigFile(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	portalDir := t.TempDir()
	fifoPath := filepath.Join(portalDir, "go.mod")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	workspace := t.TempDir()

	_, err := RefreshKnowledgeCard("fifo-config", portalDir, workspace, "Portals", now, nil)
	var readErr *FileReadError
	if !errors.As(err, &readErr) || readErr.Kind != FileReadNotRegular {
		t.Fatalf("RefreshKnowledgeCard(FIFO go.mod) = %v, want FileReadNotRegular", err)
	}
}
