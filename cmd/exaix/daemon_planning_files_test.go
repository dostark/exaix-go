//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestPlanningFilesRetainVerifiedRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var startup l1.StartupConfig
	startup.Config.Paths.Workspace = "Workspace"
	startup.Config.Paths.Requests = "Requests"
	startup.Config.Paths.Plans = "Plans"
	files, err := openPlanningFiles(dir, startup)
	if err != nil {
		t.Fatal(err)
	}

	workspace := filepath.Join(dir, "Workspace")
	const name = "request-12345678.md"
	const body = "Review the docs."
	if writeErr := os.WriteFile(filepath.Join(workspace, "Requests", name), []byte(body), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	retained := filepath.Join(dir, "Retained")
	if renameErr := os.Rename(workspace, retained); renameErr != nil {
		t.Fatal(renameErr)
	}
	data, err := files.ReadRequestFile(t.Context(), name)
	if err != nil || string(data) != body {
		t.Fatalf("scoped read = %q, %v", data, err)
	}
	const view = "request-12345678_plan.md"
	if writeErr := files.WritePlanView(t.Context(), view, []byte(body)); writeErr != nil {
		t.Fatal(writeErr)
	}
	data, err = os.ReadFile(filepath.Join(retained, "Plans", view))
	if err != nil || string(data) != body {
		t.Fatalf("scoped view = %q, %v", data, err)
	}
}
