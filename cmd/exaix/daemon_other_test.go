//go:build !linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonUnsupportedProfile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "exa.config.toml")
	if err := os.WriteFile(cfg, []byte("[system]\nroot = \".\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"daemon", "--config", cfg}, &stdout, &stderr)
	if code != exitFailure || !strings.Contains(stderr.String(), "daemon error: unsupported_profile") {
		t.Fatalf("code %d, stderr %q, want exit 1 and unsupported_profile", code, stderr.String())
	}
}
