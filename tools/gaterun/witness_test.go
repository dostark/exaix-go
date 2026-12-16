package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func copyRepoFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}

const gitEnvPrefix = "GIT_"

// clearInheritedGitEnvironment unsets GIT_* variables exported by git hooks (such as GIT_DIR and
// GIT_INDEX_FILE) so fixture repositories never mutate the host or submodule repository.
func clearInheritedGitEnvironment(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, gitEnvPrefix) {
			continue
		}
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(
		os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func runMakeCmd(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "make", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func setupActivationFixture(t *testing.T) string {
	t.Helper()
	clearInheritedGitEnvironment(t)
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copyRepoFile(t, filepath.Join(repo, "Makefile"), filepath.Join(dir, "Makefile"))
	copyRepoFile(t, filepath.Join(repo, ".golangci.yml"), filepath.Join(dir, ".golangci.yml"))
	copyRepoFile(t, filepath.Join(repo, "tools", "lint", "main.go"), filepath.Join(dir, "tools", "lint", "main.go"))
	copyRepoFile(t, filepath.Join(repo, "tools", "lint", "lock.json"), filepath.Join(dir, "tools", "lint", "lock.json"))
	for _, tool := range []string{"layercheck", "gaterun"} {
		entries, readErr := os.ReadDir(filepath.Join(repo, "tools", tool))
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			copyRepoFile(
				t,
				filepath.Join(repo, "tools", tool, entry.Name()),
				filepath.Join(dir, "tools", tool, entry.Name()),
			)
		}
	}
	writeFile(t, dir, "go.mod", "module github.com/dostark/exaix-go\n\ngo 1.27.5\n")
	writeFile(t, dir, "tools/agentsdoc/main.go", "// Command agentsdoc runs a fixture document gate.\n//\n"+
		"// Boundary: tool. It exits without writing files.\npackage main\n\nfunc main() {}\n")
	writeFile(t, dir, "tools/inventory/main.go", "// Command inventory runs a fixture document check.\n//\n"+
		"// Boundary: tool. It exits without writing files.\npackage main\n\nfunc main() {}\n")
	writeFile(t, dir, "docs/guide.md", "# Guide\n")
	writeFile(t, dir, "internal/leaf/leaf.go", "// Package leaf holds fixture values.\n//\n"+
		"// Boundary: leaf. It imports the standard library only.\npackage leaf\n\n"+
		"// Value returns a fixture string.\nfunc Value() string { return \"ok\" }\n")
	writeFile(t, dir, "internal/leaf/leaf_test.go", "package leaf\n\nimport \"testing\"\n\n"+
		"func TestGuideReader(t *testing.T) {\n\tif Value() != \"ok\" {\n\t\tt.Fatal(\"docs/guide.md\")\n\t}\n}\n")
	runGit(t, dir, "init")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init fixture")
	return dir
}

func checkTargetsOf(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(),
		"make", "--no-print-directory",
		"-f", "Makefile",
		"-f", "/dev/stdin",
		"print-check-targets",
	)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("print-check-targets:\n\t@echo \"$(CHECK_TARGETS)\"\n")
	b, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("read CHECK_TARGETS: %v\n%s", runErr, b)
	}
	return strings.TrimSpace(string(b))
}

func checkStampPath(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(runGit(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "exaix-check-pass"))
}

func runFastCheck(t *testing.T, dir string) (string, error) {
	t.Helper()
	// Override CHECK_TARGETS prefix to fast gates while preserving conditional witness activation.
	cmd := exec.CommandContext(
		t.Context(),
		"make", "--no-print-directory",
		"-f", "Makefile",
		"-f", "/dev/stdin",
		"fast-check",
	)
	cmd.Dir = dir
	override := "FAST_TARGETS := check-index layercheck $(filter witness,$(CHECK_TARGETS))\n" +
		"fast-check:\n" +
		"\t@GOWORK=off $(GO) run ./tools/gaterun run -make \"$(MAKE)\" $(FAST_TARGETS)\n" +
		"\t@set -eu; if [ -n \"$(CHECK_STAMP)\" ]; then " +
		"key=\"$$($(CHECK_KEY))\"; printf '%s\\n' \"$$key\" > \"$(CHECK_STAMP)\"; fi\n"
	cmd.Stdin = strings.NewReader(override)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestMakeWitnessActivationIgnoresInheritedGitDir(t *testing.T) {
	decoy := t.TempDir()
	t.Setenv("GIT_DIR", decoy)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(decoy, "index"))

	_ = setupActivationFixture(t)

	entries, err := os.ReadDir(decoy)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("setupActivationFixture wrote %d entries into inherited GIT_DIR %s", len(entries), decoy)
	}
}

func TestMakeWitnessActivationAndCacheInvalidation(t *testing.T) {
	dir := setupActivationFixture(t)
	stamp := checkStampPath(t, dir)

	t.Run("zero witnesses omits witness from CHECK_TARGETS and explicit make witness exits 0", func(t *testing.T) {
		if targets := checkTargetsOf(t, dir); strings.Contains(targets, "witness") {
			t.Fatalf("CHECK_TARGETS unexpectedly contains witness: %q", targets)
		}
		out, err := runMakeCmd(t, dir, "witness")
		if err != nil {
			t.Fatalf("explicit make witness with zero files failed: %v\n%s", err, out)
		}
		if !strings.Contains(out, "witness: no planwitness files selected") {
			t.Fatalf("expected zero-file message, got:\n%s", out)
		}
		if strings.Contains(out, "witness gate:") {
			t.Fatalf("tagged gates ran on zero witnesses:\n%s", out)
		}
	})

	t.Run("nested build and vendor witness files are excluded from discovery", func(t *testing.T) {
		testNestedExcludedDirectories(t, dir)
	})

	t.Run("malformed and comment-header witnesses rejected by make witness", func(t *testing.T) {
		testMalformedDiscoveryRejection(t, dir)
	})

	t.Run("witness activation and stamp invalidation across edit rename delete stale retry", func(t *testing.T) {
		testActivationCacheAndRetry(t, dir, stamp)
	})

	t.Run("docs-only precommit skips witness tests and writes no stamp", func(t *testing.T) {
		testDocsOnlyNoStamp(t, dir, stamp)
	})
}

func testNestedExcludedDirectories(t *testing.T, dir string) {
	t.Helper()
	for _, rel := range []string{
		"internal/leaf/.build/hidden_planwitness_test.go",
		"internal/leaf/vendor/hidden_planwitness_test.go",
	} {
		writeFile(t, dir, rel, "//go:build planwitness\n\npackage leaf\n")
		excludedDir := filepath.Dir(filepath.Join(dir, filepath.FromSlash(rel)))
		t.Cleanup(func() { _ = os.RemoveAll(excludedDir) })
	}
	if targets := checkTargetsOf(t, dir); strings.Contains(targets, "witness") {
		t.Fatalf("CHECK_TARGETS included nested excluded witness files: %q", targets)
	}
}

type malformedDiscoveryCase struct {
	name        string
	rel         string
	body        string
	wantWitness bool
}

func testMalformedDiscoveryRejection(t *testing.T, dir string) {
	t.Helper()
	cases := []malformedDiscoveryCase{
		{
			name:        "line-2 go:build planwitness",
			rel:         "internal/leaf/line2.go",
			body:        "// header comment\n//go:build planwitness\n\npackage leaf\n",
			wantWitness: true,
		},
		{
			name:        "legacy plus-build planwitness",
			rel:         "internal/leaf/legacy.go",
			body:        "// +build planwitness\n\npackage leaf\n",
			wantWitness: true,
		},
		{
			name:        "chained block comments before constraint",
			rel:         "internal/leaf/chained.go",
			body:        "/* a */ /* b\n*/\n//go:build planwitness\n\npackage leaf\n",
			wantWitness: true,
		},
		{
			name:        "copyright block comment before constraint",
			rel:         "internal/leaf/copyright.go",
			body:        "/* Copyright */\n//go:build planwitness\n\npackage leaf\n",
			wantWitness: true,
		},
		{
			name:        "leading whitespace constraint",
			rel:         "internal/leaf/leading.go",
			body:        " //go:build planwitness\n\npackage leaf\n",
			wantWitness: true,
		},
		{
			name:        "indented comment before constraint",
			rel:         "internal/leaf/indented.go",
			body:        "  // note\n//go:build planwitness\n\npackage leaf\n",
			wantWitness: true,
		},
		{
			name:        "constraint inside block comment",
			rel:         "internal/leaf/commented.go",
			body:        "/*\n//go:build planwitness\n*/\npackage leaf\n",
			wantWitness: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runMalformedDiscoveryCase(t, dir, tc)
		})
	}
}

func runMalformedDiscoveryCase(t *testing.T, dir string, tc malformedDiscoveryCase) {
	t.Helper()
	writeFile(t, dir, tc.rel, tc.body)
	t.Cleanup(func() { _ = os.Remove(filepath.Join(dir, filepath.FromSlash(tc.rel))) })
	targets := checkTargetsOf(t, dir)
	if tc.wantWitness {
		assertDiscoveredWitnessRejected(t, dir, tc.name, targets)
		return
	}
	assertNonWitnessNotDiscovered(t, dir, tc.name, targets)
}

func assertDiscoveredWitnessRejected(t *testing.T, dir, name, targets string) {
	t.Helper()
	if !strings.Contains(targets, "witness") {
		t.Fatalf("CHECK_TARGETS missed %s: %q", name, targets)
	}
	out, err := runMakeCmd(t, dir, "witness")
	if err == nil {
		t.Fatalf("standalone make witness unexpectedly succeeded on %s:\n%s", name, out)
	}
	if strings.Contains(out, "witness: no planwitness files selected") {
		t.Fatalf("standalone make witness printed zero-selected on %s:\n%s", name, out)
	}
	if !strings.Contains(out, "witness gate rejected: layercheck") {
		t.Fatalf("expected layercheck rejection on %s:\n%s", name, out)
	}
}

func assertNonWitnessNotDiscovered(t *testing.T, dir, name, targets string) {
	t.Helper()
	if strings.Contains(targets, "witness") {
		t.Fatalf("CHECK_TARGETS falsely selected %s: %q", name, targets)
	}
	out, err := runMakeCmd(t, dir, "witness")
	if err != nil || !strings.Contains(out, "witness: no planwitness files selected") {
		t.Fatalf("false-positive witness run = (%v, %q)", err, out)
	}
	if strings.Contains(out, "witness gate:") {
		t.Fatalf("witness gates ran on a non-witness file:\n%s", out)
	}
}

func readNonEmptyStamp(t *testing.T, stamp string) string {
	t.Helper()
	data, err := os.ReadFile(stamp)
	if err != nil || strings.TrimSpace(string(data)) == "" {
		t.Fatalf("passing check did not write stamp: %v", err)
	}
	return string(data)
}

func assertStampEmpty(t *testing.T, stamp string) {
	t.Helper()
	if data, err := os.ReadFile(stamp); err == nil && strings.TrimSpace(string(data)) != "" {
		t.Fatalf("failed witness gate left non-empty stamp: %q", string(data))
	}
}

func testActivationCacheAndRetry(t *testing.T, dir, stamp string) {
	t.Helper()
	firstStamp := testBrokenThenFixedWitness(t, dir, stamp)
	renamedStamp := testRenameAndStaleStamp(t, dir, stamp, firstStamp)
	testDeleteWitnessInvalidates(t, dir, stamp, renamedStamp)
}

func testBrokenThenFixedWitness(t *testing.T, dir, stamp string) string {
	t.Helper()
	writeFile(t, dir, "internal/leaf/bad_planwitness_test.go",
		"//go:build planwitness\n\npackage leaf\n\nvar _ = MissingWitness()\n")
	runGit(t, dir, "add", "internal/leaf/bad_planwitness_test.go")
	if targets := checkTargetsOf(t, dir); !strings.Contains(targets, "witness") {
		t.Fatalf("CHECK_TARGETS did not activate witness: %q", targets)
	}
	if out, err := runFastCheck(t, dir); err == nil {
		t.Fatalf("expected broken witness check to fail:\n%s", out)
	}
	assertStampEmpty(t, stamp)

	writeFile(t, dir, "internal/leaf/bad_planwitness_test.go",
		"//go:build planwitness\n\npackage leaf\n\nvar _ = Value()\n")
	runGit(t, dir, "add", "internal/leaf/bad_planwitness_test.go")
	if out, err := runFastCheck(t, dir); err != nil || !strings.Contains(out, "gate witness: ok") {
		t.Fatalf("fixed witness check failed: %v\n%s", err, out)
	}
	firstStamp := readNonEmptyStamp(t, stamp)
	cachedOut, err := runMakeCmd(t, dir, "check-cached")
	if err != nil || !strings.Contains(cachedOut, "Skipping the rerun.") {
		t.Fatalf("check-cached did not reuse same-tree stamp: %v\n%s", err, cachedOut)
	}
	return firstStamp
}

func testRenameAndStaleStamp(t *testing.T, dir, stamp, firstStamp string) string {
	t.Helper()
	runGit(t, dir, "mv", "internal/leaf/bad_planwitness_test.go", "internal/leaf/renamed_planwitness_test.go")
	if out, err := runFastCheck(t, dir); err != nil || !strings.Contains(out, "gate witness: ok") {
		t.Fatalf("renamed witness check failed: %v\n%s", err, out)
	}
	renamedStamp := readNonEmptyStamp(t, stamp)
	if renamedStamp == firstStamp {
		t.Fatalf("rename did not change stamp key (%q)", renamedStamp)
	}
	if writeErr := os.WriteFile(stamp, []byte("stale-key\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	staleOut, staleErr := runMakeCmd(t, dir, "check-cached", "CHECK_TARGETS=check-index")
	if staleErr != nil {
		t.Fatalf("stale stamp check-cached failed: %v\n%s", staleErr, staleOut)
	}
	if strings.Contains(staleOut, "Skipping the rerun.") {
		t.Fatalf("stale stamp unexpectedly skipped rerun:\n%s", staleOut)
	}
	if restored := readNonEmptyStamp(t, stamp); restored != renamedStamp {
		t.Fatalf("stale stamp rerun did not restore the current key: %q want %q", restored, renamedStamp)
	}
	return renamedStamp
}

func testDeleteWitnessInvalidates(t *testing.T, dir, stamp, renamedStamp string) {
	t.Helper()
	runGit(t, dir, "rm", "-f", "internal/leaf/renamed_planwitness_test.go")
	if targets := checkTargetsOf(t, dir); strings.Contains(targets, "witness") {
		t.Fatalf("CHECK_TARGETS still had witness after deletion: %q", targets)
	}
	if out, err := runFastCheck(t, dir); err != nil || strings.Contains(out, "gate witness:") {
		t.Fatalf("check after deletion failed or ran witness: %v\n%s", err, out)
	}
	if deletedStamp := readNonEmptyStamp(t, stamp); deletedStamp == renamedStamp {
		t.Fatalf("delete did not change stamp key")
	}
	runGit(t, dir, "commit", "--allow-empty", "-m", "clean state")
}

func testDocsOnlyNoStamp(t *testing.T, dir, stamp string) {
	t.Helper()
	// Commit a valid witness that reads docs/guide.md, then stage a docs-only edit.
	writeFile(t, dir, "internal/leaf/doc_planwitness_test.go",
		"//go:build planwitness\n\npackage leaf\n\nimport \"testing\"\n\n"+
			"func TestWitnessDocReader(t *testing.T) { _ = \"docs/guide.md\" }\n")
	runGit(t, dir, "add", "internal/leaf/doc_planwitness_test.go")
	runGit(t, dir, "commit", "-m", "add doc witness")
	_ = os.Remove(stamp)

	writeFile(t, dir, "docs/guide.md", "# Guide\n\nUpdated.\n")
	runGit(t, dir, "add", "docs/guide.md")

	// Verify docs-only selection skips TestWitnessDocReader and selects TestGuideReader only.
	selected, err := selectDocTests(dir, []string{"docs/guide.md"})
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || len(selected[0].Tests) != 1 || selected[0].Tests[0] != "TestGuideReader" {
		t.Fatalf("docs-only selection = %+v, want only TestGuideReader", selected)
	}
	out, err := runMakeCmd(t, dir, "check-cached")
	if err != nil {
		t.Fatalf("docs-only check-cached failed: %v\n%s", err, out)
	}
	for _, want := range []string{
		"gaterun: only documents are staged; running the document gates and the tests of 1 packages",
		"gate check-index: ok",
		"gate agentsdoc: ok",
		"gate docs-check: ok",
		"gate go test -count=1 -run ^(TestGuideReader)$ ./internal/leaf: ok",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("docs-only check-cached output missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"Skipping the rerun.", "witness gate:", "gate witness"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("docs-only check-cached unexpectedly contained %q:\n%s", forbidden, out)
		}
	}
	assertStampEmpty(t, stamp)
}
