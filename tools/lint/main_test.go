package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSplitDirTakesALeadingDirectory(t *testing.T) {
	tests := map[string]struct {
		args     []string
		wantDir  string
		wantRest []string
	}{
		"directory":      {args: []string{"-C", "tools/x", "run"}, wantDir: "tools/x", wantRest: []string{"run"}},
		"no directory":   {args: []string{"run"}, wantRest: []string{"run"}},
		"flag alone":     {args: []string{"-C"}, wantRest: []string{"-C"}},
		"later flag":     {args: []string{"run", "-C", "x"}, wantRest: []string{"run", "-C", "x"}},
		"no arguments":   {args: []string{}, wantRest: []string{}},
		"directory only": {args: []string{"-C", "x"}, wantDir: "x", wantRest: []string{}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			dir, rest := splitDir(test.args)
			if dir != test.wantDir || !slices.Equal(rest, test.wantRest) {
				t.Fatalf("got %q %v, want %q %v", dir, rest, test.wantDir, test.wantRest)
			}
		})
	}
}

// Concurrent go test packages run the linter in witness fixtures; without serial runners the
// second instance exits with "parallel golangci-lint is running" instead of waiting for the lock.
func TestLinterConfigSerializesConcurrentRuns(t *testing.T) {
	config, err := os.ReadFile("../../.golangci.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(config), "\n  allow-serial-runners: true\n") {
		t.Fatal(".golangci.yml run section must set allow-serial-runners: true")
	}
}

func TestVerifiedPathKeepsCorrectnessLinters(t *testing.T) {
	_, binary, err := resolve()
	if err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile("../../.golangci.yml")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	files := map[string]string{
		".golangci.yml": string(config),
		"go.mod":        "module github.com/dostark/exaix-go\n\ngo 1.27\n",
		"internal/verified/probe/probe.go": `package probe

import (
	"fmt"
	"net/http"
)

var _ = http.DefaultClient

func gen() (int, error) { return 1, nil }

func reused() (int, error) {
	x, err := gen()
	if err != nil {
		return 0, err
	}
	x, err = gen()
	if x > 0 {
		return x, nil
	}
	return x, err
}

func misuse() {
	fmt.Printf("%d\n", "not a number")
}

func unchecked() {
	gen()
}
`,
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), binary, "run", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		t.Fatalf("seeded verified probe unexpectedly passed lint:\n%s", out)
	}
	for _, want := range []string{"(depguard)", "(ineffassign)", "SA4006", "(govet)", "(errcheck)", "(gosec)"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("verified probe output missing %s:\n%s", want, out)
		}
	}
}
