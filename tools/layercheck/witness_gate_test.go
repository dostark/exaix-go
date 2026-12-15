package main

import (
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func copyFileTo(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}

func setupWitnessMakeFixture(t *testing.T, extra map[string]string) string {
	t.Helper()
	repo, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copyFileTo(t, filepath.Join(repo, "Makefile"), filepath.Join(dir, "Makefile"))
	copyFileTo(t, filepath.Join(repo, ".golangci.yml"), filepath.Join(dir, ".golangci.yml"))
	copyFileTo(t, filepath.Join(repo, "tools", "lint", "main.go"), filepath.Join(dir, "tools", "lint", "main.go"))
	copyFileTo(t, filepath.Join(repo, "tools", "lint", "lock.json"), filepath.Join(dir, "tools", "lint", "lock.json"))

	entries, err := os.ReadDir(filepath.Join(repo, "tools", "layercheck"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		copyFileTo(
			t,
			filepath.Join(repo, "tools", "layercheck", entry.Name()),
			filepath.Join(dir, "tools", "layercheck", entry.Name()),
		)
	}

	files := map[string]string{
		"go.mod": "module " + testModulePath + "\n\ngo 1.27.5\n",
		"internal/leaf/leaf.go": "// Package leaf holds pure helper values.\n//\n" +
			"// Boundary: leaf. It imports the standard library only.\npackage leaf\n\n" +
			"// Value returns a constant greeting.\nfunc Value() string { return \"ok\" }\n",
		"internal/leaf/leaf_test.go": "package leaf\n\nimport \"testing\"\n\n" +
			"func TestLeafValue(t *testing.T) {\n\tif Value() != \"ok\" {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
		"internal/daemon/daemon.go": "// Package daemon holds pure daemon logic.\n//\n" +
			"// Boundary: daemon. It imports leaf only.\npackage daemon\n\n" +
			"import \"" + testModulePath + "/internal/leaf\"\n\n" +
			"// Label returns a leaf-backed label.\nfunc Label() string { return leaf.Value() }\n",
	}
	maps.Copy(files, extra)
	writeFixtureFiles(t, dir, files)
	return dir
}

func runMakeWitness(t *testing.T, dir string, envExtra ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "make", "witness")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), envExtra...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func assertNoTestBinaryArtifacts(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".test") {
			t.Errorf("leftover compiled test artifact in repo: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertGateOrder(t *testing.T, out string, banners ...string) {
	t.Helper()
	prev := -1
	for _, banner := range banners {
		idx := strings.Index(out, banner)
		if idx < 0 {
			t.Fatalf("output missing banner %q:\n%s", banner, out)
		}
		if idx <= prev {
			t.Fatalf("banner %q appeared out of order:\n%s", banner, out)
		}
		prev = idx
	}
}

func TestWitnessGateMakeFixture(t *testing.T) {
	t.Run("valid OS-neutral and target-specific witnesses pass all six gates in order", testWitnessGatePass)
	t.Run("illegal daemon import fails at layercheck before build", testWitnessGateIllegalDaemonImport)
	t.Run("missing test symbol fails compile-only host test gate after build", testWitnessGateMissingSymbol)
	t.Run("foreign-only missing symbol passes host compile and fails foreign compile", testWitnessGateForeignMissing)
	t.Run("import cycle fails at compiler before vet and lint", testWitnessGateImportCycle)
}

func testWitnessGatePass(t *testing.T) {
	dir := setupWitnessMakeFixture(t, map[string]string{
		"internal/leaf/ok_planwitness_test.go": "//go:build planwitness\n\npackage leaf\n\n" +
			"var _ = Value()\n",
		"internal/leaf/win_planwitness_test.go": "//go:build planwitness && windows && amd64\n\npackage leaf\n\n" +
			"var _ = Value()\n",
	})
	out, err := runMakeWitness(t, dir)
	if err != nil {
		t.Fatalf("make witness failed: %v\n%s", err, out)
	}
	assertGateOrder(t, out,
		"witness gate: layercheck",
		"witness gate: build",
		"witness gate: test-compile-host",
		"witness gate: test-compile-foreign",
		"witness gate: vet",
		"witness gate: lint",
	)
	assertNoTestBinaryArtifacts(t, dir)
	cmd := exec.CommandContext(t.Context(), "go", "test", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if testOut, testErr := cmd.CombinedOutput(); testErr != nil {
		t.Fatalf("untagged go test failed: %v\n%s", testErr, testOut)
	}
}

func testWitnessGateIllegalDaemonImport(t *testing.T) {
	dir := setupWitnessMakeFixture(t, map[string]string{
		"internal/daemon/bad_planwitness_test.go": "//go:build planwitness\n\npackage daemon\n\n" +
			"import _ \"os\"\n",
	})
	out, err := runMakeWitness(t, dir)
	if err == nil {
		t.Fatalf("expected failure, got ok:\n%s", out)
	}
	for _, want := range []string{
		"internal/daemon/bad_planwitness_test.go: daemon-host:",
		"witness gate rejected: layercheck",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "witness gate: build") {
		t.Fatalf("build gate ran after layercheck failure:\n%s", out)
	}
	assertNoTestBinaryArtifacts(t, dir)
}

func testWitnessGateMissingSymbol(t *testing.T) {
	dir := setupWitnessMakeFixture(t, map[string]string{
		"internal/leaf/missing_planwitness_test.go": "//go:build planwitness\n\npackage leaf\n\n" +
			"var _ = MissingSymbol()\n",
	})
	out, err := runMakeWitness(t, dir)
	if err == nil {
		t.Fatalf("expected failure, got ok:\n%s", out)
	}
	assertGateOrder(t, out,
		"witness gate: layercheck",
		"witness gate: build",
		"witness gate: test-compile-host",
		"witness gate rejected: test-compile-host",
	)
	if strings.Contains(out, "witness gate: vet") {
		t.Fatalf("vet gate ran after test-compile-host failure:\n%s", out)
	}
	assertNoTestBinaryArtifacts(t, dir)
}

func testWitnessGateForeignMissing(t *testing.T) {
	dir := setupWitnessMakeFixture(t, map[string]string{
		"internal/leaf/win_bad_planwitness_test.go": "//go:build planwitness && windows && amd64\n\n" +
			"package leaf\n\nvar _ = WindowsOnlyMissing()\n",
	})
	out, err := runMakeWitness(t, dir)
	if err == nil {
		t.Fatalf("expected failure, got ok:\n%s", out)
	}
	assertGateOrder(t, out,
		"witness gate: test-compile-host",
		"witness gate: test-compile-foreign",
		"witness gate rejected: test-compile-foreign",
	)
	if strings.Contains(out, "witness gate: vet") {
		t.Fatalf("vet gate ran after test-compile-foreign failure:\n%s", out)
	}
	assertNoTestBinaryArtifacts(t, dir)
}

func testWitnessGateImportCycle(t *testing.T) {
	dir := setupWitnessMakeFixture(t, map[string]string{
		"internal/platform/cyclea/a.go": "// Package cyclea is a cycle fixture.\n//\n" +
			"// Boundary: platform. It exposes a value only.\npackage cyclea\n\n" +
			"// Name returns a constant.\nfunc Name() string { return \"a\" }\n",
		"internal/platform/cycleb/b.go": "// Package cycleb is a cycle fixture.\n//\n" +
			"// Boundary: platform. It reads cyclea.\npackage cycleb\n\n" +
			"import \"" + testModulePath + "/internal/platform/cyclea\"\n\n" +
			"// Combined returns cyclea's name.\nfunc Combined() string { return cyclea.Name() }\n",
		"internal/platform/cyclea/cycle_planwitness_test.go": "//go:build planwitness\n\npackage cyclea\n\n" +
			"import \"" + testModulePath + "/internal/platform/cycleb\"\n\nvar _ = cycleb.Combined()\n",
	})
	out, err := runMakeWitness(t, dir)
	if err == nil {
		t.Fatalf("expected failure, got ok:\n%s", out)
	}
	assertGateOrder(t, out,
		"witness gate: layercheck",
		"witness gate: build",
		"witness gate: test-compile-host",
		"witness gate rejected: test-compile-host",
	)
	if !strings.Contains(out, "import cycle") {
		t.Fatalf("output missing compiler import cycle diagnostic:\n%s", out)
	}
	if strings.Contains(out, "witness gate: vet") || strings.Contains(out, "witness gate: lint") {
		t.Fatalf("later gates ran after import cycle:\n%s", out)
	}
	assertNoTestBinaryArtifacts(t, dir)
}

func TestWitnessGateCompileOnlyNoExecution(t *testing.T) {
	markerPath := filepath.Join(t.TempDir(), "executed.marker")
	witnessSrc := `//go:build planwitness

package leaf

import (
	"os"
	"testing"
)

//nolint:gochecknoinits // Fixture sentinel verifies compile-only builds never execute init.
func init() {
	if path := os.Getenv("EXAIX_WITNESS_MARKER"); path != "" {
		_ = os.WriteFile(path, []byte("init"), 0o600)
	}
}

func TestMain(m *testing.M) {
	if path := os.Getenv("EXAIX_WITNESS_MARKER"); path != "" {
		_ = os.WriteFile(path, []byte("testmain"), 0o600)
	}
	os.Exit(m.Run())
}
`
	// Put sentinel in cmd/exaix where os is allowed by layercheck and depguard.
	dir := setupWitnessMakeFixture(t, map[string]string{
		"cmd/exaix/main.go": "// Command exaix is a fixture command.\n//\n" +
			"// Boundary: command. It runs fixture tests only.\npackage main\n\nfunc main() {}\n",
		"cmd/exaix/sentinel_planwitness_test.go": strings.ReplaceAll(witnessSrc, "package leaf", "package main"),
	})
	out, err := runMakeWitness(t, dir, "EXAIX_WITNESS_MARKER="+markerPath)
	if err != nil {
		t.Fatalf("make witness failed: %v\n%s", err, out)
	}
	if _, statErr := os.Stat(markerPath); !os.IsNotExist(statErr) {
		t.Fatalf("make witness executed init/TestMain and created marker %s", markerPath)
	}
	assertNoTestBinaryArtifacts(t, dir)

	// Control: go test -tags planwitness -run '^$' executes TestMain/init and creates the marker.
	cmd := exec.CommandContext(t.Context(), "go", "test", "-tags", "planwitness", "-run", "^$", "./cmd/exaix")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "EXAIX_WITNESS_MARKER="+markerPath)
	if ctrlOut, ctrlErr := cmd.CombinedOutput(); ctrlErr != nil {
		t.Fatalf("control go test failed: %v\n%s", ctrlErr, ctrlOut)
	}
	if _, statErr := os.Stat(markerPath); statErr != nil {
		t.Fatalf("control go test -run '^$' did not create marker %s: %v", markerPath, statErr)
	}
}

func TestWitnessGateFailureDiagnostics(t *testing.T) {
	t.Run("lint rejection names lint gate and leaves no artifact", func(t *testing.T) {
		dir := setupWitnessMakeFixture(t, map[string]string{
			"internal/leaf/lint_planwitness_test.go": "//go:build planwitness\n\npackage leaf\n\n" +
				"import \"testing\"\n\nfunc TestWitnessLintFail(t *testing.T) {\n" +
				"\tx := Value()\n\tx = \"other\"\n\t_ = x\n}\n",
		})
		out, err := runMakeWitness(t, dir)
		if err == nil {
			t.Fatalf("expected lint rejection, got ok:\n%s", out)
		}
		assertGateOrder(t, out,
			"witness gate: layercheck",
			"witness gate: build",
			"witness gate: test-compile-host",
			"witness gate: test-compile-foreign",
			"witness gate: vet",
			"witness gate: lint",
			"witness gate rejected: lint",
		)
		assertNoTestBinaryArtifacts(t, dir)
	})
	t.Run("malformed layercheck tag arg exits nonzero with bounded stderr", func(t *testing.T) {
		bin := buildLayercheckBinary(t)
		dir := writeBaseCLIRepo(t, nil)
		out, err := runLayercheckCLI(t, bin, dir, "-tags", "bad!tag")
		if err == nil {
			t.Fatalf("expected failure for malformed tag arg, got ok:\n%s", out)
		}
		if !strings.Contains(out, "layercheck:") {
			t.Fatalf("missing layercheck stderr prefix: %q", out)
		}
	})
}
