package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRequestCreateCLISmoke(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	for _, invocation := range [][]string{
		{"request", "create", "--file", "request.md", "--agent", "default"},
		{"request", "create", "--file", "request.md", "--agent", "default", "--analyze", "--engine", "llm"},
	} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "exa.config.toml"),
			[]byte("[system]\nroot = \".\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "request.md"),
			[]byte("Implement the login page with tests.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		command := exec.CommandContext(t.Context(), controllerBinary(binary), invocation...)
		command.Dir = root
		output, runErr := command.CombinedOutput()
		if runErr != nil || !strings.Contains(string(output), "request.created") {
			t.Fatalf("invocation %v failed: %v\n%s", invocation, runErr, output)
		}
	}
}
