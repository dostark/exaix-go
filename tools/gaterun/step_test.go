package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSplitFastStepPaths(t *testing.T) {
	cases := []struct {
		name         string
		paths        []string
		wantInternal []string
		wantDocs     []string
		wantOK       bool
	}{
		{
			name:         "single l0 source",
			paths:        []string{"internal/core/l0/provider.go"},
			wantInternal: []string{"internal/core/l0/provider.go"},
			wantOK:       true,
		},
		{
			name:         "multiple internal packages",
			paths:        []string{"internal/leaf/a.go", "internal/daemon/b_test.go"},
			wantInternal: []string{"internal/leaf/a.go", "internal/daemon/b_test.go"},
			wantOK:       true,
		},
		{
			name:         "internal testdata fixture",
			paths:        []string{"internal/core/l0/testdata/reference/openrouter.json"},
			wantInternal: []string{"internal/core/l0/testdata/reference/openrouter.json"},
			wantOK:       true,
		},
		{
			name:         "internal plus guide doc",
			paths:        []string{"internal/broker/policy.go", "docs/tooling.md", "AGENTS.md"},
			wantInternal: []string{"internal/broker/policy.go"},
			wantDocs:     []string{"docs/tooling.md", "AGENTS.md"},
			wantOK:       true,
		},
		{name: "nothing changed", paths: nil, wantOK: false},
		{name: "docs only uses doc gate not fast step", paths: []string{"docs/tooling.md"}, wantOK: false},
		{name: "verified component", paths: []string{"internal/verified/policy/dafny/policy.dfy"}, wantOK: false},
		{name: "verified adapter", paths: []string{"internal/core/l0/policy.go"}, wantOK: false},
		{
			name:   "internal plus verified adapter falls back to full check",
			paths:  []string{"internal/broker/policy.go", "internal/core/l0/policy.go"},
			wantOK: false,
		},
		{name: "cmd change", paths: []string{"internal/daemon/provider.go", "cmd/exaix/main.go"}, wantOK: false},
		{name: "tools change", paths: []string{"tools/gaterun/main.go"}, wantOK: false},
		{name: "go mod change", paths: []string{"internal/leaf/a.go", "go.mod"}, wantOK: false},
		{name: "makefile change", paths: []string{"internal/broker/policy.go", "Makefile"}, wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotInternal, gotDocs, gotOK := splitFastStepPaths(tc.paths)
			sameInternal := slices.Equal(gotInternal, tc.wantInternal)
			sameDocs := slices.Equal(gotDocs, tc.wantDocs)
			if gotOK != tc.wantOK || !sameInternal || !sameDocs {
				t.Fatalf("splitFastStepPaths(%v) = (%v, %v, %v), want (%v, %v, %v)",
					tc.paths, gotInternal, gotDocs, gotOK, tc.wantInternal, tc.wantDocs, tc.wantOK)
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

func TestStepInventoryCloseNeeded(t *testing.T) {
	cases := []struct {
		name  string
		paths []string
		want  bool
	}{
		{"daemon only skips inventory-close", []string{"internal/daemon/provider.go"}, false},
		{"broker only skips inventory-close", []string{"internal/broker/egress.go"}, false},
		{"testutil only skips inventory-close", []string{"internal/testutil/hostile/hostile.go"}, false},
		{"l0 needs inventory-close", []string{"internal/core/l0/provider.go"}, true},
		{"l1 needs inventory-close", []string{"internal/core/l1/approval.go"}, true},
		{"schemas needs inventory-close", []string{"internal/schemas/config.go"}, true},
		{"leaf needs inventory-close", []string{"internal/leaf/provider.go"}, true},
		{"configstore needs inventory-close", []string{"internal/platform/configstore/store.go"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stepNeedsInventoryClose(tc.paths); got != tc.want {
				t.Fatalf("stepNeedsInventoryClose(%v) = %v, want %v", tc.paths, got, tc.want)
			}
		})
	}
}

func TestFilterFastStepStaticTargets(t *testing.T) {
	all := []string{
		"check-index", "fmt", "agentsdoc", "layercheck", "docs-check", "pkgdoc",
		"conformance", "inventory", "inventory-close", "parsers", "vet", "tidy", "lint",
	}

	t.Run("daemon-only drops tidy, lint, and inventory-close", func(t *testing.T) {
		got := filterFastStepStaticTargets(all, []string{"internal/daemon/provider.go"})
		want := []string{
			"check-index", "fmt", "agentsdoc", "layercheck", "docs-check", "pkgdoc",
			"conformance", "inventory", "parsers", "vet",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("filterFastStepStaticTargets = %v, want %v", got, want)
		}
	})

	t.Run("l0 change keeps inventory-close and drops tidy and full lint", func(t *testing.T) {
		got := filterFastStepStaticTargets(all, []string{"internal/core/l0/provider.go"})
		want := []string{
			"check-index", "fmt", "agentsdoc", "layercheck", "docs-check", "pkgdoc",
			"conformance", "inventory", "inventory-close", "parsers", "vet",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("filterFastStepStaticTargets = %v, want %v", got, want)
		}
	})
}

func TestRunParallelStepsDeterministicReporting(t *testing.T) {
	t.Run("passing batch reports in deterministic input order", func(t *testing.T) {
		steps := []step{
			{name: "alpha", run: func() error { return nil }},
			{name: "beta", run: func() error { return nil }},
		}
		var out bytes.Buffer
		if err := runParallelSteps(steps, 2, time.Now, &out); err != nil {
			t.Fatalf("runParallelSteps error = %v", err)
		}
		text := out.String()
		alphaIdx := strings.Index(text, "gate alpha: ok")
		betaIdx := strings.Index(text, "gate beta: ok")
		if alphaIdx < 0 || betaIdx < 0 || alphaIdx > betaIdx {
			t.Fatalf("unexpected deterministic order in %q", text)
		}
	})

	t.Run("failing gate returns error", func(t *testing.T) {
		boom := errors.New("boom")
		steps := []step{
			{name: "ok-gate", run: func() error { return nil }},
			{name: "bad-gate", run: func() error { return boom }},
		}
		var out bytes.Buffer
		err := runParallelSteps(steps, 2, time.Now, &out)
		if !errors.Is(err, boom) {
			t.Fatalf("runParallelSteps error = %v, want %v", err, boom)
		}
		if !strings.Contains(out.String(), "gate bad-gate: failed") {
			t.Fatalf("output missing failure line: %q", out.String())
		}
	})
}
