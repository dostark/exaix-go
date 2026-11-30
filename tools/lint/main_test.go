package main

import (
	"slices"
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
