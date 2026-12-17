package main

import (
	"os"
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
