package main

import (
	"slices"
	"testing"
)

func TestStepInternalOnly(t *testing.T) {
	cases := []struct {
		name  string
		paths []string
		want  bool
	}{
		{"single l0 source", []string{"internal/core/l0/provider.go"}, true},
		{"multiple internal packages", []string{"internal/leaf/a.go", "internal/daemon/b_test.go"}, true},
		{"internal testdata fixture", []string{"internal/core/l0/testdata/reference/openrouter.json"}, true},
		{"nothing changed", nil, false},
		{"verified component", []string{"internal/verified/policy/dafny/policy.dfy"}, false},
		{"verified adapter", []string{"internal/core/l0/policy.go"}, false},
		{"cmd change", []string{"internal/daemon/provider.go", "cmd/exaix/main.go"}, false},
		{"tools change", []string{"tools/gaterun/main.go"}, false},
		{"go mod change", []string{"internal/leaf/a.go", "go.mod"}, false},
		{"makefile change", []string{"Makefile"}, false},
		{"docs only", []string{"docs/tooling.md"}, false},
		{"mixed internal and doc", []string{"internal/leaf/a.go", "docs/tooling.md"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stepInternalOnly(tc.paths); got != tc.want {
				t.Fatalf("stepInternalOnly(%v) = %v, want %v", tc.paths, got, tc.want)
			}
		})
	}
}

func TestAffectedInternalPackages(t *testing.T) {
	const mod = "example.test"
	graph := []goListPackage{
		{ImportPath: mod + "/internal/leaf", RelDir: "internal/leaf"},
		{
			ImportPath: mod + "/internal/schemas",
			RelDir:     "internal/schemas",
			Imports:    []string{mod + "/internal/leaf"},
		},
		{
			ImportPath: mod + "/internal/core/l0",
			RelDir:     "internal/core/l0",
			Imports:    []string{mod + "/internal/schemas"},
		},
		{
			ImportPath:  mod + "/internal/daemon",
			RelDir:      "internal/daemon",
			TestImports: []string{mod + "/internal/core/l0"},
		},
		{
			ImportPath: mod + "/internal/unrelated",
			RelDir:     "internal/unrelated",
		},
		{
			ImportPath: mod + "/cmd/exaix",
			RelDir:     "cmd/exaix",
			Imports:    []string{mod + "/internal/daemon", mod + "/internal/core/l0"},
		},
	}

	t.Run("direct and transitive internal importers exclude cmd and unrelated", func(t *testing.T) {
		got := computeAffectedInternalPackages(mod, graph, []string{"internal/schemas/config.go"})
		want := []string{"./internal/core/l0", "./internal/daemon", "./internal/schemas"}
		if !slices.Equal(got, want) {
			t.Fatalf("computeAffectedInternalPackages = %v, want %v", got, want)
		}
	})

	t.Run("testdata change maps to owning internal package and importers", func(t *testing.T) {
		got := computeAffectedInternalPackages(mod, graph, []string{"internal/core/l0/testdata/reference/a.json"})
		want := []string{"./internal/core/l0", "./internal/daemon"}
		if !slices.Equal(got, want) {
			t.Fatalf("computeAffectedInternalPackages = %v, want %v", got, want)
		}
	})

	t.Run("leaf package with no importers", func(t *testing.T) {
		got := computeAffectedInternalPackages(mod, graph, []string{"internal/unrelated/x.go"})
		want := []string{"./internal/unrelated"}
		if !slices.Equal(got, want) {
			t.Fatalf("computeAffectedInternalPackages = %v, want %v", got, want)
		}
	})

	t.Run("unmatched internal path returns empty", func(t *testing.T) {
		got := computeAffectedInternalPackages(mod, graph, []string{"internal/nonexistent/file.txt"})
		if len(got) != 0 {
			t.Fatalf("computeAffectedInternalPackages = %v, want empty", got)
		}
	})
}
