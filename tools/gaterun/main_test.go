package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDocsOnly(t *testing.T) {
	cases := []struct {
		name  string
		paths []string
		want  bool
	}{
		{"root readme", []string{"README.md"}, true},
		{"agent contract", []string{"AGENTS.md"}, true},
		{"guide", []string{"docs/tooling.md"}, true},
		{"nested guide", []string{"docs/sub/guide.md"}, true},
		{"skill", []string{".agents/skills/doc/SKILL.md"}, true},
		{"several documents", []string{"README.md", "docs/a.md", ".agents/skills/x/SKILL.md"}, true},
		{"nothing staged", nil, false},
		{"document and Makefile", []string{"docs/a.md", "Makefile"}, false},
		{"go source", []string{"cmd/exaix/main.go"}, false},
		{"scenario fixture", []string{"testdata/scenarios/fixtures/request-enrich.md"}, false},
		{"package test data", []string{"internal/core/l0/testdata/gate_controls/a.md"}, false},
		{"package readme", []string{"port/inventory/README.md"}, false},
		{"image in docs", []string{"docs/diagram.png"}, false},
		{"skill helper script", []string{".agents/skills/x/run.sh"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := docsOnly(tc.paths); got != tc.want {
				t.Fatalf("docsOnly(%v) = %v, want %v", tc.paths, got, tc.want)
			}
		})
	}
}

func writeFile(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// docModule builds a module whose tests read documents in every way the selector must follow.
func docModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.test\n\ngo 1.27\n")
	writeFile(t, root, "cmd/app/direct_test.go", `package main

import (
	"path/filepath"
	"testing"
)

func TestDirect(t *testing.T) { _ = filepath.Join("..", "..", "docs", "guide.md") }

func TestUnrelated(t *testing.T) { _ = "other.md" }
`)
	writeFile(t, root, "cmd/app/helper_test.go", `package main

import "testing"

func readGuide() string { return "../../docs/guide.md" }

func loadGuide() string { return readGuide() }

func TestThroughHelper(t *testing.T) { _ = loadGuide() }
`)
	writeFile(t, root, "cmd/app/table_test.go", `package main

import "testing"

var guideFiles = map[string]string{"../../docs/guide.md": "## Heading"}

func TestThroughTable(t *testing.T) { _ = guideFiles }
`)
	writeFile(t, root, "cmd/app/main.go", "package main\n\nfunc main() {}\n")
	writeFile(t, root, "tools/other/other_test.go", `package other

import "testing"

func TestOther(t *testing.T) { _ = "README.md" }
`)
	writeFile(t, root, "tools/example/example_test.go", `package example

import "testing"

func ExampleGuide() { _ = "docs/guide.md" }

func TestPlain(t *testing.T) {}
`)
	writeFile(t, root, "nested/go.mod", "module example.test/nested\n\ngo 1.27\n")
	writeFile(t, root, "nested/pkg/pkg_test.go", `package pkg

import "testing"

func TestNested(t *testing.T) { _ = "guide.md" }
`)
	writeFile(t, root, "cmd/app/testdata/ignored_test.go", `package ignored

import "testing"

func TestIgnored(t *testing.T) { _ = "guide.md" }
`)
	return root
}

func TestSelectDocTests(t *testing.T) {
	root := docModule(t)
	got, err := selectDocTests(root, []string{"docs/guide.md"})
	if err != nil {
		t.Fatal(err)
	}
	want := []packageTests{
		{Module: ".", Dir: "./cmd/app", Tests: []string{"TestDirect", "TestThroughHelper", "TestThroughTable"}},
		{Module: "nested", Dir: "./pkg", Tests: []string{"TestNested"}},
		{Module: ".", Dir: "./tools/example", Whole: true},
	}
	if !slices.EqualFunc(got, want, equalPackageTests) {
		t.Fatalf("selectDocTests = %+v, want %+v", got, want)
	}
}

func TestSelectDocTestsWithNoReader(t *testing.T) {
	root := docModule(t)
	got, err := selectDocTests(root, []string{"docs/unread.md"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("selectDocTests for an unread document = %+v, want none", got)
	}
}

func equalPackageTests(a, b packageTests) bool {
	return a.Module == b.Module && a.Dir == b.Dir && a.Whole == b.Whole && slices.Equal(a.Tests, b.Tests)
}

func TestTestCommands(t *testing.T) {
	got := testCommands([]packageTests{
		{Module: ".", Dir: "./cmd/app", Tests: []string{"TestA", "TestB"}},
		{Module: "nested", Dir: "./pkg", Whole: true},
	})
	want := [][]string{
		{"test", "-count=1", "-run", "^(TestA|TestB)$", "./cmd/app"},
		{"-C", "nested", "test", "-count=1", "./pkg"},
	}
	if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Fatalf("testCommands = %q, want %q", got, want)
	}
}

// fakeClock advances by one step on every read, so each step's duration is predictable.
func fakeClock(step time.Duration) func() time.Time {
	current := time.Unix(0, 0)
	return func() time.Time {
		current = current.Add(step)
		return current
	}
}

func TestRunStepsReportsEachDuration(t *testing.T) {
	var ran []string
	passing := func(name string) step {
		return step{name: name, run: func() error { ran = append(ran, name); return nil }}
	}
	var out bytes.Buffer
	err := runSteps([]step{passing("fmt"), passing("lint")}, fakeClock(1500*time.Millisecond), &out)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ran, []string{"fmt", "lint"}) {
		t.Fatalf("ran %v, want fmt then lint", ran)
	}
	want := "gate fmt: ok (1.5s)\ngate lint: ok (1.5s)\ngates: ok, 2 in 3s\n"
	if out.String() != want {
		t.Fatalf("output:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestRunStepsStopsAtFirstFailure(t *testing.T) {
	failure := errors.New("exit status 2")
	var ran []string
	steps := []step{
		{name: "fmt", run: func() error { ran = append(ran, "fmt"); return failure }},
		{name: "lint", run: func() error { ran = append(ran, "lint"); return nil }},
	}
	var out bytes.Buffer
	err := runSteps(steps, fakeClock(time.Second), &out)
	if !errors.Is(err, failure) {
		t.Fatalf("runSteps error = %v, want the step failure", err)
	}
	if !slices.Equal(ran, []string{"fmt"}) {
		t.Fatalf("ran %v, want only fmt", ran)
	}
	if got := out.String(); !strings.Contains(got, "gate fmt: failed (1s)") || strings.Contains(got, "lint") {
		t.Fatalf("output %q does not name only the failed gate", got)
	}
}

func TestGaterunDocSelectionSkipsPlanwitnessTests(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.test\n\ngo 1.27\n")
	writeFile(t, root, "cmd/app/ordinary_test.go", `package main

import "testing"

func TestOrdinaryGuide(t *testing.T) { _ = "docs/guide.md" }
`)
	writeFile(t, root, "cmd/app/reader_planwitness_test.go", `//go:build planwitness

package main

import "testing"

func TestWitnessGuide(t *testing.T) { _ = "docs/guide.md" }
`)
	writeFile(t, root, "tools/onlywitness/only_planwitness_test.go", `//go:build planwitness

package onlywitness

import "testing"

func TestOnlyWitnessGuide(t *testing.T) { _ = "docs/guide.md" }
`)
	writeFile(t, root, "tools/tagged/custom_test.go", `// header comment
//go:build planwitness

package tagged

import "testing"

func TestLineTwoWitnessGuide(t *testing.T) { _ = "docs/guide.md" }
`)
	writeFile(t, root, "tools/copyright/copyright_test.go", `/* Copyright */
//go:build planwitness

package copyright

import "testing"

func TestCopyrightWitnessGuide(t *testing.T) { _ = "docs/guide.md" }
`)
	writeFile(t, root, "tools/leading/leading_test.go", ` //go:build planwitness

package leading

import "testing"

func TestLeadingWitnessGuide(t *testing.T) { _ = "docs/guide.md" }
`)
	writeFile(t, root, "tools/chained/chained_test.go", `/* a */ /* b
*/
//go:build planwitness

package chained

import "testing"

func TestChainedWitnessGuide(t *testing.T) { _ = "docs/guide.md" }
`)
	writeFile(t, root, "cmd/app/commented_test.go", `/*
//go:build planwitness
*/

package main

import "testing"

func TestCommentedGuide(t *testing.T) { _ = "docs/guide.md" }
`)
	got, err := selectDocTests(root, []string{"docs/guide.md"})
	if err != nil {
		t.Fatal(err)
	}
	want := []packageTests{
		{Module: ".", Dir: "./cmd/app", Tests: []string{"TestCommentedGuide", "TestOrdinaryGuide"}},
	}
	if !slices.EqualFunc(got, want, equalPackageTests) {
		t.Fatalf("selectDocTests = %+v, want %+v", got, want)
	}
	cmds := testCommands(got)
	for _, cmd := range cmds {
		joined := strings.Join(cmd, " ")
		if strings.Contains(joined, "Witness") {
			t.Fatalf("generated command selected witness test without tag: %s", joined)
		}
	}
}

func TestVerifiedPathsSelectVerify(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"internal/verified/reachability/ReachabilityModel/ReachabilityModel.go", true},
		{"internal/verified/reachability/dafny/reachability.dfy", true},
		{"internal/verified/reachability.lock.json", true},
		{"internal/core/l0/reachability.go", true},
		{"internal/core/l0/decision.go", true},
		{"internal/core/l0/run_state.go", true},
		{"internal/core/l0/policy.go", true},
		{"internal/core/l0/dispatch.go", true},
		{"internal/core/l0/planning_tools.go", true},
		{"internal/core/l0/tool_confinement.go", true},
		{"internal/core/l0/verified_generated_test.go", false},
		{"internal/core/l0/other.go", false},
		{"docs/tooling.md", false},
		{"go.mod", false},
		{"internal/verifiedx/probe.go", false},
		{"internal/verified", false},
	}
	for _, tt := range tests {
		if got := isVerifiedPath(tt.path); got != tt.want {
			t.Errorf("isVerifiedPath(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestVerifiedComponentsForPaths(t *testing.T) {
	cases := []struct {
		name     string
		paths    []string
		want     []string
		wantFull bool
	}{
		{"no verified paths", []string{"internal/daemon/provider.go", "docs/tooling.md"}, nil, false},
		{"single adapter policy", []string{"internal/core/l0/policy.go"}, []string{"policy"}, false},
		{"run_state maps to lifecycle", []string{"internal/core/l0/run_state.go"}, []string{"lifecycle"}, false},
		{"single dafny file and lock", []string{
			"internal/verified/tooloffer/dafny/tooloffer.dfy",
			"internal/verified/tooloffer.lock.json",
		}, []string{"tooloffer"}, false},
		{"two components sorted deduplicated", []string{
			"internal/core/l0/tool_confinement.go",
			"internal/core/l0/decision.go",
			"internal/verified/decision.approved.json",
		}, []string{"confinement", "decision"}, false},
		{"stray file directly under internal/verified falls back to full verify", []string{
			"internal/verified/stray.go",
		}, nil, true},
		{"dot-prefixed component folder falls back to full verify", []string{
			"internal/verified/.hidden/dafny/x.dfy",
		}, nil, true},
		{"dot-prefixed lock file falls back to full verify", []string{
			"internal/verified/.lock.json",
		}, nil, true},
		{"remaining adapters map to their components", []string{
			"internal/core/l0/reachability.go",
			"internal/core/l0/dispatch.go",
			"internal/core/l0/planning_tools.go",
		}, []string{"dispatch", "reachability", "tooloffer"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, full := verifiedComponentsForPaths(tc.paths)
			if full != tc.wantFull || !slices.Equal(got, tc.want) {
				t.Fatalf("verifiedComponentsForPaths(%v) = (%v, %v), want (%v, %v)",
					tc.paths, got, full, tc.want, tc.wantFull)
			}
		})
	}
}

func verifyTargetFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copyRepoFile(t, filepath.Join(repo, "Makefile"), filepath.Join(dir, "Makefile"))
	for rel, body := range files {
		writeFile(t, dir, rel, body)
	}
	return dir
}

func TestVerifyTargetFailsClosed(t *testing.T) {
	const fakeDafny = "/nonexistent/dafny"
	t.Run("DAFNY unset fails", func(t *testing.T) {
		dir := verifyTargetFixture(t, nil)
		out, err := runMakeCmd(t, dir, "verify", "DAFNY=")
		if err == nil || !strings.Contains(out, "Set DAFNY to the pinned Dafny 4.11.0 binary.") {
			t.Fatalf("make verify without DAFNY = (%v, %q), want the DAFNY error", err, out)
		}
	})
	t.Run("zero components passes with the message", func(t *testing.T) {
		dir := verifyTargetFixture(t, nil)
		out, err := runMakeCmd(t, dir, "verify", "DAFNY="+fakeDafny)
		if err != nil || !strings.Contains(out, "make verify: no components") {
			t.Fatalf("make verify on zero components = (%v, %q)", err, out)
		}
	})
	t.Run("component without lock fails before Dafny runs", func(t *testing.T) {
		dir := verifyTargetFixture(t, map[string]string{
			"internal/verified/reachability/dafny/reachability.dfy": "module ReachabilityModel {}\n",
		})
		out, err := runMakeCmd(t, dir, "verify", "DAFNY="+fakeDafny)
		if err == nil || !strings.Contains(out, "internal/verified/reachability.lock.json") {
			t.Fatalf("missing lock = (%v, %q), want lock error", err, out)
		}
	})
	layoutCases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "go file directly under internal/verified",
			files: map[string]string{"internal/verified/stray.go": "package verified\n"},
			want:  "internal/verified/stray.go",
		},
		{
			name:  "folder without dafny",
			files: map[string]string{"internal/verified/broken/readme.txt": "x\n"},
			want:  "internal/verified/broken has no dafny folder",
		},
		{
			name:  "orphan lock",
			files: map[string]string{"internal/verified/reachability.lock.json": "{}\n"},
			want:  "internal/verified/reachability.lock.json has no matching component folder",
		},
		{
			name:  "dot-prefixed lock file",
			files: map[string]string{"internal/verified/.lock.json": "{}\n"},
			want:  "internal/verified/.lock.json",
		},
		{
			name:  "dot-prefixed approved file",
			files: map[string]string{"internal/verified/.approved.json": "{}\n"},
			want:  "internal/verified/.approved.json",
		},
		{
			name: "dot-prefixed component folder",
			files: map[string]string{
				"internal/verified/.hidden/dafny/reachability.dfy": "module ReachabilityModel {}\n",
			},
			want: "internal/verified/.hidden",
		},
		{
			name:  "double-dot go file",
			files: map[string]string{"internal/verified/..stray.go": "package verified\n"},
			want:  "internal/verified/..stray.go",
		},
	}
	for _, tc := range layoutCases {
		t.Run("layout rejects "+tc.name, func(t *testing.T) {
			dir := verifyTargetFixture(t, tc.files)
			out, err := runMakeCmd(t, dir, "verify", "DAFNY="+fakeDafny)
			if err == nil || !strings.Contains(out, "make verify: layout:") || !strings.Contains(out, tc.want) {
				t.Fatalf("layout case %s = (%v, %q), want layout error containing %q", tc.name, err, out, tc.want)
			}
		})
	}
}

func TestVerifyTargetComponentsFilter(t *testing.T) {
	const fakeDafny = "/nonexistent/dafny"
	t.Run("unknown component fails closed with zero components", func(t *testing.T) {
		dir := verifyTargetFixture(t, nil)
		out, err := runMakeCmd(t, dir, "verify", "DAFNY="+fakeDafny, "VERIFY_COMPONENTS=missing")
		if err == nil || !strings.Contains(out, "make verify: unknown component missing") {
			t.Fatalf("VERIFY_COMPONENTS=missing with zero components = (%v, %q)", err, out)
		}
	})
	t.Run("unknown component fails closed with existing component", func(t *testing.T) {
		dir := verifyTargetFixture(t, map[string]string{
			"internal/verified/reachability/dafny/reachability.dfy": "module ReachabilityModel {}\n",
			"internal/verified/reachability.lock.json":              "{}\n",
		})
		out, err := runMakeCmd(t, dir, "verify", "DAFNY="+fakeDafny, "VERIFY_COMPONENTS=missing")
		if err == nil || !strings.Contains(out, "make verify: unknown component missing") {
			t.Fatalf("VERIFY_COMPONENTS=missing = (%v, %q)", err, out)
		}
	})
	t.Run("path traversal component fails closed", func(t *testing.T) {
		dir := verifyTargetFixture(t, map[string]string{
			"internal/verified/reachability/dafny/reachability.dfy": "module ReachabilityModel {}\n",
			"internal/verified/reachability.lock.json":              "{}\n",
		})
		out, err := runMakeCmd(t, dir, "verify", "DAFNY="+fakeDafny, "VERIFY_COMPONENTS=../escape")
		if err == nil || !strings.Contains(out, "make verify: unknown component ../escape") {
			t.Fatalf("VERIFY_COMPONENTS=../escape = (%v, %q)", err, out)
		}
	})
	t.Run("layout check still fails closed when VERIFY_COMPONENTS selects a valid component", func(t *testing.T) {
		dir := verifyTargetFixture(t, map[string]string{
			"internal/verified/reachability/dafny/reachability.dfy": "module ReachabilityModel {}\n",
			"internal/verified/reachability.lock.json":              "{}\n",
			"internal/verified/stray.go":                            "package verified\n",
		})
		out, err := runMakeCmd(t, dir, "verify", "DAFNY="+fakeDafny, "VERIFY_COMPONENTS=reachability")
		if err == nil || !strings.Contains(out, "make verify: layout:") || !strings.Contains(out, "stray.go") {
			t.Fatalf("scoped verify with layout error = (%v, %q)", err, out)
		}
	})
}
