package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	guideStart = "<!-- BEGIN inventory flags -->\n"
	guideEnd   = "<!-- END inventory flags -->"
)

type runner func(directory string, args ...string) (string, error)

func buildInventory(t *testing.T) (string, runner) {
	t.Helper()
	root := repoRoot(t)
	binary := filepath.Join(t.TempDir(), "inventory")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./tools/inventory")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	return root, func(directory string, args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), binary, args...)
		cmd.Dir = directory
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
}

func TestReferenceThroughCLI(t *testing.T) {
	root, run := buildInventory(t)
	if out, err := run(root); err != nil || !strings.Contains(out, "inventory classify: ok") {
		t.Fatalf("default mode: %v: %s", err, out)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	guide := filepath.Join(dir, "docs", "tooling.md")
	const before = "Keep this paragraph.\n" + guideStart
	const after = guideEnd + "\nKeep this ending."
	testDriftIsReadOnly(t, dir, guide, before+"stale row\n"+after, run)
	got := testUpdateKeepsSurroundingText(t, dir, guide, before, after, run)
	help, err := run(dir, "-h")
	if err != nil {
		t.Fatal(err)
	}
	checkHelpTable(t, help, got)
	for _, mode := range []string{"docs-check", "docs-update"} {
		if out, err := run(dir, "-mode="+mode); err != nil || readGuideFixture(t, guide) != got {
			t.Fatalf("%s: %v: %s", mode, err, out)
		}
	}
	testInvalidMarkers(t, dir, guide, run)
}

func testDriftIsReadOnly(t *testing.T, dir, guide, stale string, run runner) {
	t.Helper()
	writeGuideFixture(t, guide, stale)
	out, err := run(dir, "-mode=docs-check")
	if err == nil || !strings.Contains(out, "-stale row") {
		t.Fatalf("drift check must fail with a readable diff: %v: %s", err, out)
	}
	if readGuideFixture(t, guide) != stale {
		t.Fatal("the drift check modified the guide")
	}
}

func testUpdateKeepsSurroundingText(t *testing.T, dir, guide, before, after string, run runner) string {
	t.Helper()
	if out, err := run(dir, "-mode=docs-update", "-inventory=elsewhere"); err != nil {
		t.Fatalf("update: %v: %s", err, out)
	}
	got := readGuideFixture(t, guide)
	if !strings.HasPrefix(got, before) || !strings.HasSuffix(got, after) || strings.Contains(got, "elsewhere") {
		t.Fatalf("unexpected generated guide: %s", got)
	}
	return got
}

func testInvalidMarkers(t *testing.T, dir, guide string, run runner) {
	t.Helper()
	for _, invalid := range []string{guideStart, guideEnd + "\n" + guideStart, guideStart + guideStart + guideEnd} {
		writeGuideFixture(t, guide, invalid)
		if _, err := run(dir, "-mode=docs-update"); err == nil || readGuideFixture(t, guide) != invalid {
			t.Fatal("invalid markers must fail without modifying the guide")
		}
	}
}

func writeGuideFixture(t *testing.T, guide, body string) {
	t.Helper()
	if err := os.WriteFile(guide, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readGuideFixture(t *testing.T, guide string) string {
	t.Helper()
	data, err := os.ReadFile(guide)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func checkHelpTable(t *testing.T, help, guide string) {
	t.Helper()
	entry := regexp.MustCompile(`(?m)^ {2}(-[^ ]+) string\n\s+([^\n]+?)(?: \(default "([^"]+)"\))?$`)
	rows := entry.FindAllStringSubmatch(help, -1)
	if len(rows) == 0 || len(rows) != strings.Count(guide, "| `-") {
		t.Fatalf("help and table flag counts differ: %s, %s", help, guide)
	}
	for _, row := range rows {
		cell := "<code></code>"
		if row[3] != "" {
			cell = "`" + row[3] + "`"
			if strings.Contains(row[3], "/") {
				cell = "[" + row[3] + "](../" + row[3] + ")"
			}
		}
		want := "| `" + row[1] + "` | " + cell + " | " + row[2] + " |"
		if !strings.Contains(guide, want) {
			t.Errorf("reference missing help row %q", want)
		}
	}
}
