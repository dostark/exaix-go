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
	baseEnv := make([]string, 0, len(os.Environ())+len(envExtra))
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "GIT_") {
			continue
		}
		baseEnv = append(baseEnv, entry)
	}
	baseEnv = append(baseEnv, envExtra...)
	cmd.Env = baseEnv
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

func TestWitnessGateForeignGoListFailure(t *testing.T) {
	dir := setupWitnessMakeFixture(t, map[string]string{
		"internal/leaf/mismatch_planwitness_test.go": "//go:build planwitness && windows && amd64\n\n" +
			"package wrong\n",
	})
	out, err := runMakeWitness(t, dir)
	if err == nil {
		t.Fatalf("expected foreign go list failure, got ok:\n%s", out)
	}
	assertGateOrder(t, out,
		"witness gate: test-compile-host",
		"witness gate: test-compile-foreign",
		"witness gate rejected: test-compile-foreign",
	)
	if strings.Contains(out, "witness gate: vet") || strings.Contains(out, "witness gate: lint") {
		t.Fatalf("later gates ran after foreign go list failure:\n%s", out)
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

func setupReleaseFixture(t *testing.T, extra map[string]string) string {
	t.Helper()
	files := map[string]string{
		"cmd/exaix/main.go": "// Command exaix is a release fixture.\n//\n" +
			"// Boundary: command. It runs fixture builds only.\npackage main\n\nfunc main() {}\n",
		"sdk/sdk.go": "// Package sdk exposes a fixture symbol.\n//\n" +
			"// Boundary: public. It exposes a constant only.\npackage sdk\n\n" +
			"// Greeting returns the stub banner.\nfunc Greeting() string { return \"edition stub ok\" }\n",
		"editionstub/go.mod": "module " + testModulePath + "/editionstub\n\ngo 1.27.5\n\n" +
			"require " + testModulePath + " v0.0.0\n\nreplace " + testModulePath + " => ..\n",
		"editionstub/main.go": "// Command editionstub prints the fixture banner.\n//\n" +
			"// Boundary: edition stub. It imports sdk only.\npackage main\n\n" +
			"import (\n\t\"fmt\"\n\n\t\"" + testModulePath + "/sdk\"\n)\n\n" +
			"func main() { fmt.Println(sdk.Greeting()) }\n",
	}
	maps.Copy(files, extra)
	return setupWitnessMakeFixture(t, files)
}

func runMakeTarget(t *testing.T, dir, target string, envExtra ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "make", target)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), envExtra...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestReleaseBuildRejectsAmbientWitnessTag(t *testing.T) {
	dir := setupReleaseFixture(t, map[string]string{
		"sdk/ok_planwitness_test.go": "//go:build planwitness\n\npackage sdk\n\nvar _ = Greeting()\n",
	})
	t.Run("unrelated GOFLAGS preserved and build succeeds", func(t *testing.T) {
		out, err := runMakeTarget(t, dir, "build", "GOFLAGS=-buildvcs=false")
		if err != nil {
			t.Fatalf("make build with -buildvcs=false failed: %v\n%s", err, out)
		}
		if !strings.Contains(out, "build linux/amd64") {
			t.Fatalf("expected build output, got:\n%s", out)
		}
	})
	for _, target := range []string{"build", "build-all", "stub"} {
		for _, goflags := range []string{
			"-tags=planwitness",
			"--tags=foo,planwitness",
			"-tags planwitness",
		} {
			t.Run(target+" refuses "+goflags, func(t *testing.T) {
				assertReleaseRefusesAmbientTag(t, dir, target, goflags)
			})
		}
	}
	t.Run("non-test witness preflight fails before build output", func(t *testing.T) {
		assertReleasePreflightRejectsNonTestWitness(t)
	})
	t.Run("persistent go env GOFLAGS rejected", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "goenv")
		cmd := exec.CommandContext(t.Context(), "go", "env", "-w", "GOFLAGS=-tags=planwitness")
		cmd.Env = append(os.Environ(), "GOENV="+envFile)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go env -w failed: %v\n%s", err, out)
		}
		for _, target := range []string{"build", "build-all", "stub"} {
			t.Run(target, func(t *testing.T) {
				assertReleaseRefusesEnv(t, dir, target, "GOFLAGS=", "GOENV="+envFile)
			})
		}
	})
}

func assertReleaseRefusesAmbientTag(t *testing.T, dir, target, goflags string) {
	t.Helper()
	assertReleaseRefusesEnv(t, dir, target, "GOFLAGS="+goflags)
}

func assertReleaseRefusesEnv(t *testing.T, dir, target string, envExtra ...string) {
	t.Helper()
	out, err := runMakeTarget(t, dir, target, envExtra...)
	if err == nil {
		t.Fatalf("make %s with env %v succeeded:\n%s", target, envExtra, out)
	}
	const want = "release build refuses GOFLAGS tag planwitness"
	if !strings.Contains(out, want) {
		t.Fatalf("missing %q in output:\n%s", want, out)
	}
	if strings.Contains(out, "build linux/amd64") || strings.Contains(out, "edition stub ok") {
		t.Fatalf("release target produced build output despite refusal:\n%s", out)
	}
}

func assertReleasePreflightRejectsNonTestWitness(t *testing.T) {
	t.Helper()
	badDir := setupReleaseFixture(t, map[string]string{
		"sdk/bad_planwitness.go": "//go:build planwitness\n\npackage sdk\n\nvar _ = UndefinedSymbol\n",
	})
	out, err := runMakeTarget(t, badDir, "build")
	if err == nil {
		t.Fatalf("make build with non-test witness succeeded:\n%s", out)
	}
	if !strings.Contains(out, "sdk/bad_planwitness.go: planwitness-form:") {
		t.Fatalf("expected planwitness-form preflight failure:\n%s", out)
	}
	if strings.Contains(out, "build linux/amd64") {
		t.Fatalf("build ran after layercheck preflight failure:\n%s", out)
	}
}

func TestReleaseBuildSelectionExcludesPlanwitness(t *testing.T) {
	dir := setupReleaseFixture(t, map[string]string{
		"sdk/ok_planwitness_test.go": "//go:build planwitness\n\npackage sdk\n\n" +
			"var _ = UndefinedInProduction\n",
	})
	for _, target := range []string{"build", "build-all", "stub"} {
		out, err := runMakeTarget(t, dir, target)
		if err != nil {
			t.Fatalf("untagged make %s failed with valid witness present: %v\n%s", target, err, out)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "-f", "{{join .GoFiles \" \"}}", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	listOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list failed: %v\n%s", err, listOut)
	}
	if strings.Contains(string(listOut), "_planwitness") {
		t.Fatalf("release GoFiles selected witness file: %s", listOut)
	}
}

func TestWitnessNonTestPolicyProbe(t *testing.T) {
	repo, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	lintCfg, err := os.ReadFile(filepath.Join(repo, ".golangci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(lintCfg), "planwitness") {
		t.Fatal(".golangci.yml must not add planwitness exclusions")
	}
	dir := setupWitnessMakeFixture(t, map[string]string{
		"internal/platform/probe.go": "// Package platform is a policy probe.\n//\n" +
			"// Boundary: platform. It avoids direct net/http imports.\npackage platform\n\n" +
			"import \"net/http\"\n\n// Client returns a default HTTP client.\n" +
			"func Client() *http.Client { return http.DefaultClient }\n",
		"internal/platform/bad_planwitness_test.go": "//go:build planwitness\n\npackage platform\n\n" +
			"import \"net/http\"\n\nvar _ = http.DefaultClient\n",
	})
	lcCmd := exec.CommandContext(t.Context(), "go", "run", "./tools/layercheck", "-tags", "planwitness")
	lcCmd.Dir = dir
	lcCmd.Env = append(os.Environ(), "GOWORK=off")
	lcOut, lcErr := lcCmd.CombinedOutput()
	if lcErr == nil {
		t.Fatalf("layercheck unexpectedly passed:\n%s", lcOut)
	}
	for _, want := range []string{
		"internal/platform/probe.go: http-egress:",
		"internal/platform/bad_planwitness_test.go: http-egress:",
	} {
		if !strings.Contains(string(lcOut), want) {
			t.Fatalf("layercheck missing %q:\n%s", want, lcOut)
		}
	}
	lintCmd := exec.CommandContext(t.Context(), "go", "run", "./tools/lint", "run", "./internal/platform/...")
	lintCmd.Dir = dir
	lintCmd.Env = append(os.Environ(), "GOWORK=off")
	lintOut, lintErr := lintCmd.CombinedOutput()
	if lintErr == nil {
		t.Fatalf("non-test policy probe unexpectedly passed lint:\n%s", lintOut)
	}
	if !strings.Contains(string(lintOut), "depguard") {
		t.Fatalf("non-test policy probe missing depguard rejection:\n%s", lintOut)
	}
}
