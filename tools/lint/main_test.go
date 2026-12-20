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
	writeLintFixture(t, root, map[string]string{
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
		"internal/verified/probe/excluded.go": `package probe

func ExcludedComplex(n int) int {
	if n == 0 {
		return 0
	}
	if n == 1 {
		return 1
	}
	if n == 2 {
		return 2
	}
	if n == 3 {
		return 3
	}
	if n == 4 {
		return 4
	}
	if n == 5 {
		return 5
	}
	if n == 6 {
		return 6
	}
	if n == 7 {
		return 7
	}
	if n == 8 {
		return 8
	}
	if n == 9 {
		return 9
	}
	if n == 10 {
		return 10
	}
	if n == 11 {
		return 11
	}
	if n == 12 {
		return 12
	}
	if n == 13 {
		return 13
	}
	if n == 14 {
		return 14
	}
	if n == 15 {
		return 15
	}
	return n
}

func ExcludedUnconvert(x int) int {
	return int(x)
}

func ExcludedMerge() int {
	var x int
	x = 1
	return x
}
`,
		"internal/verified/tooloffer/ToolOfferImpl/stub.go":     "package ToolOfferImpl\n",
		"internal/verified/confinement/ConfinementImpl/stub.go": "package ConfinementImpl\n",
		"internal/core/l1/stub.go":                              "package l1\n",
		"internal/platform/stub.go":                             "package platform\n",
		"internal/core/l0/planning_tools.go": `package l0

import (
	"fmt"

	_ "github.com/dostark/exaix-go/internal/core/l1"
	_ "github.com/dostark/exaix-go/internal/verified/tooloffer/ToolOfferImpl"
)

func adapterGen() (int, error) { return 1, nil }

func adapterReused() (int, error) {
	x, err := adapterGen()
	if err != nil {
		return 0, err
	}
	x, err = adapterGen()
	if x > 0 {
		return x, nil
	}
	return x, err
}

func adapterMisuse() {
	fmt.Printf("%d\n", "not a number")
}

func adapterUnchecked() {
	adapterGen()
}

func AdapterComplex(n int) int {
	if n == 0 {
		return 0
	}
	if n == 1 {
		return 1
	}
	if n == 2 {
		return 2
	}
	if n == 3 {
		return 3
	}
	if n == 4 {
		return 4
	}
	if n == 5 {
		return 5
	}
	if n == 6 {
		return 6
	}
	if n == 7 {
		return 7
	}
	if n == 8 {
		return 8
	}
	if n == 9 {
		return 9
	}
	if n == 10 {
		return 10
	}
	if n == 11 {
		return 11
	}
	if n == 12 {
		return 12
	}
	if n == 13 {
		return 13
	}
	if n == 14 {
		return 14
	}
	if n == 15 {
		return 15
	}
	return n
}
`,
		"internal/core/l0/tool_confinement.go": `package l0

import (
	_ "github.com/dostark/exaix-go/internal/platform"
	_ "github.com/dostark/exaix-go/internal/verified/confinement/ConfinementImpl"
)

func AdapterUnconvert(value int) int {
	return int(value)
}

func AdapterMerge() int {
	var total int
	total = 3
	return total
}

func ConfinementComplex(n int) int {
	if n == 0 {
		return 0
	}
	if n == 1 {
		return 1
	}
	if n == 2 {
		return 2
	}
	if n == 3 {
		return 3
	}
	if n == 4 {
		return 4
	}
	if n == 5 {
		return 5
	}
	if n == 6 {
		return 6
	}
	if n == 7 {
		return 7
	}
	if n == 8 {
		return 8
	}
	if n == 9 {
		return 9
	}
	if n == 10 {
		return 10
	}
	if n == 11 {
		return 11
	}
	if n == 12 {
		return 12
	}
	if n == 13 {
		return 13
	}
	if n == 14 {
		return 14
	}
	if n == 15 {
		return 15
	}
	return n
}
`,
	})
	out := runLintFixture(t, binary, root)
	assertVerifiedCoverageFindings(t, out)
}

func writeLintFixture(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func runLintFixture(t *testing.T, binary, root string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, "run", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("seeded verified probe unexpectedly passed lint:\n%s", out)
	}
	return out
}

func hasLintFinding(out []byte, file, token string) bool {
	for line := range strings.SplitSeq(string(out), "\n") {
		if strings.Contains(line, file) && strings.Contains(line, token) {
			return true
		}
	}
	return false
}

func assertVerifiedCoverageFindings(t *testing.T, out []byte) {
	t.Helper()
	for _, want := range []string{"(depguard)", "(ineffassign)", "SA4006", "(govet)", "(errcheck)", "(gosec)"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("verified probe output missing %s:\n%s", want, out)
		}
	}
	for _, want := range []struct{ file, token string }{
		{"internal/core/l0/planning_tools.go", "(depguard)"},
		{"internal/core/l0/planning_tools.go", "(ineffassign)"},
		{"internal/core/l0/planning_tools.go", "SA4006"},
		{"internal/core/l0/planning_tools.go", "(govet)"},
		{"internal/core/l0/planning_tools.go", "(errcheck)"},
		{"internal/core/l0/planning_tools.go", "(gosec)"},
		{"internal/core/l0/planning_tools.go", "(gocyclo)"},
		{"internal/core/l0/tool_confinement.go", "(depguard)"},
		{"internal/core/l0/tool_confinement.go", "(unconvert)"},
		{"internal/core/l0/tool_confinement.go", "S1021"},
		{"internal/core/l0/tool_confinement.go", "(gocyclo)"},
	} {
		if !hasLintFinding(out, want.file, want.token) {
			t.Fatalf("adapter probe output missing %s in %s:\n%s", want.token, want.file, out)
		}
	}
	for _, allowed := range []struct{ file, importPath string }{
		{"internal/core/l0/planning_tools.go", "internal/verified/tooloffer/ToolOfferImpl"},
		{"internal/core/l0/tool_confinement.go", "internal/verified/confinement/ConfinementImpl"},
	} {
		if hasLintFinding(out, allowed.file, allowed.importPath) {
			t.Fatalf("allowlisted verified import reported for %s:\n%s", allowed.file, out)
		}
	}
	for _, denied := range []struct{ file, importPath string }{
		{"internal/core/l0/planning_tools.go", "internal/core/l1"},
		{"internal/core/l0/tool_confinement.go", "internal/platform"},
	} {
		if !hasLintFinding(out, denied.file, denied.importPath) {
			t.Fatalf("adapter probe output missing denial for %s in %s:\n%s",
				denied.importPath, denied.file, out)
		}
	}
	if hasLintFinding(out, "internal/verified/probe/excluded.go", "") {
		t.Fatalf("generated-code exclusions did not suppress the excluded probe:\n%s", out)
	}
}
