package main

import (
	"go/ast"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func moduleDiagnostics(mod module, tgt target) []diagnostic {
	return moduleDiagnosticsWithTags(mod, tgt, nil)
}

func astDiagnostics(mod module, relativeDir, relativeFile string, file *ast.File) []diagnostic {
	return astDiagnosticsWithWitness(mod, relativeDir, relativeFile, file, false)
}

const (
	testModulePath = "github.com/dostark/exaix-go"
	l1Dir          = "internal/core/l1/"
	l0Dir          = "internal/core/l0/"
	seedGo         = "seed.go"
	seedTestGo     = "seed_test.go"
)

// copyTree copies the files below source into root, keeping their relative paths.
func copyTree(source, root string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		destination := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0o600)
	})
}

// copyFixture builds a disposable module root that holds the named fixture trees.
func copyFixture(t *testing.T, names ...string) module {
	t.Helper()
	root := t.TempDir()
	goMod := "module " + testModulePath + "\n\ngo 1.27\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := copyTree(filepath.Join("testdata", name), root); err != nil {
			t.Fatalf("copy fixture %s: %v", name, err)
		}
	}
	return module{root: root, path: testModulePath}
}

func hasDiagnostic(items []diagnostic, want diagnostic) bool {
	for _, item := range items {
		if item.file == want.file && item.rule == want.rule && strings.Contains(item.detail, want.detail) {
			return true
		}
	}
	return false
}

type violation struct {
	name     string
	fixture  string
	want     diagnostic
	onlyGOOS string
}

// checkViolation requires the diagnostic in every target, or only in the target that builds the file.
func checkViolation(t *testing.T, tt violation) {
	t.Helper()
	mod := copyFixture(t, tt.fixture)
	for _, target := range targets() {
		items := moduleDiagnostics(mod, target)
		if tt.onlyGOOS != "" && target.goos != tt.onlyGOOS {
			if len(items) != 0 {
				t.Errorf("%s/%s: a file for another system produced %v", target.goos, target.goarch, items)
			}
			continue
		}
		if !hasDiagnostic(items, tt.want) {
			t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, tt.want, items)
		}
	}
}

func TestLayerOneHostAndClockImports(t *testing.T) {
	tests := []violation{
		{name: "os import", fixture: "l1_os", want: diagnostic{l1Dir + seedGo, "l1-host", "os"}},
		{name: "net import", fixture: "l1_net", want: diagnostic{l1Dir + seedGo, "l1-host", "net"}},
		{name: "os/exec import", fixture: "l1_exec", want: diagnostic{l1Dir + seedGo, "l1-host", "os/exec"}},
		{name: "os/signal import", fixture: "l1_signal", want: diagnostic{l1Dir + seedGo, "l1-host", "os/signal"}},
		{
			name: "syscall import in a windows-only file", fixture: "l1_syscall_windows", onlyGOOS: "windows",
			want: diagnostic{l1Dir + "seed_windows.go", "l1-host", "syscall"},
		},
		{name: "wall clock call", fixture: "l1_clock", want: diagnostic{l1Dir + seedGo, "l1-clock", "time.Now"}},
		{
			name: "wall clock call through an alias", fixture: "l1_clock_alias",
			want: diagnostic{l1Dir + seedGo, "l1-clock", "time.Since"},
		},
		{
			name: "wall clock function value", fixture: "l1_clock_value",
			want: diagnostic{l1Dir + seedGo, "l1-clock", "time.Now"},
		},
		{
			name: "dot import of time", fixture: "l1_clock_dot",
			want: diagnostic{l1Dir + seedGo, "l1-clock", "dot import"},
		},
		{name: "sleep", fixture: "l1_clock_sleep", want: diagnostic{l1Dir + seedGo, "l1-clock", "time.Sleep"}},
		{name: "after", fixture: "l1_clock_sleep", want: diagnostic{l1Dir + seedGo, "l1-clock", "time.After"}},
		{
			name: "test file without an exemption", fixture: "l1_test_unexempt",
			want: diagnostic{l1Dir + seedTestGo, "l1-host", "os"},
		},
		{
			name: "test clock without an exemption", fixture: "l1_test_unexempt",
			want: diagnostic{l1Dir + seedTestGo, "l1-clock", "time.Now"},
		},
		{
			name: "exemption without a reason", fixture: "l1_test_empty_reason",
			want: diagnostic{l1Dir + seedTestGo, "l1-exemption", "reason"},
		},
		{
			name: "layer 0 imports the platform", fixture: "l0_platform",
			want: diagnostic{l0Dir + seedGo, "l0-platform", "internal/platform"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkViolation(t, tt) })
	}
}

func TestLayerOneAllowsTypedTimeAdaptersAndExemptedTests(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
	}{
		{name: "typed time and pure packages in layer 1", fixture: "allowed_l1"},
		{name: "host access in the platform and command adapters", fixture: "allowed_adapters"},
		{name: "test file with a stated exemption", fixture: "l1_test_exempt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mod := copyFixture(t, tt.fixture)
			for _, target := range targets() {
				if items := moduleDiagnostics(mod, target); len(items) != 0 {
					t.Errorf("%s/%s: unexpected diagnostics %v", target.goos, target.goarch, items)
				}
			}
		})
	}
}

func TestLayerZeroRulesStillApply(t *testing.T) {
	tests := []violation{
		{name: "os", fixture: "l0_os", want: diagnostic{l0Dir + seedGo, "l0-io", "os"}},
		{name: "layer 1", fixture: "l0_layer", want: diagnostic{l0Dir + seedGo, "l0-layer", "internal/core/l1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkViolation(t, tt) })
	}
}

func TestLayercheckRejectsMultipleTimeAliases(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("go.mod", "module example.com/test\n\ngo 1.27\n")
	src := "package l1\n\nimport (\n\ta \"time\"\n\tb \"time\"\n)\n\n" +
		"var _ = b.Second\n\nfunc bad() any { return a.Now() }\n"
	mustWrite(l1Dir+seedGo, src)
	mod := module{root: root, path: "example.com/test"}
	for _, target := range targets() {
		items := moduleDiagnostics(mod, target)
		found := false
		for _, item := range items {
			if item.rule == "l1-clock" && strings.Contains(item.detail, "time.Now") {
				found = true
			}
		}
		if !found {
			t.Errorf(
				"%s/%s: expected l1-clock diagnostic for first time alias, got %v",
				target.goos, target.goarch, items,
			)
		}
	}
}

func TestSQLiteDriverBoundary(t *testing.T) {
	const boundary = "allowed only in journalstore, configstore, memorystore, sqlitefile, sqlitequal " +
		"and cmd/exaix tests"
	for _, item := range []violation{
		{
			name: "root platform", fixture: "sqlite_driver_platform",
			want: diagnostic{"internal/platform/driver.go", "sqlite-driver", boundary},
		},
		{
			name: "layer one", fixture: "sqlite_driver_l1",
			want: diagnostic{"internal/core/l1/driver.go", "sqlite-driver", boundary},
		},
		{
			name: "command production", fixture: "sqlite_driver_cmd",
			want: diagnostic{"cmd/exaix/driver.go", "sqlite-driver", boundary},
		},
	} {
		t.Run(item.name, func(t *testing.T) { checkViolation(t, item) })
	}
	allowed := []string{
		"allowed_sqlite_store", "allowed_configstore", "allowed_memorystore", "allowed_sqlitefile",
		"allowed_sqlitequal", "allowed_cmd_test",
	}
	for _, fixture := range allowed {
		t.Run("allowed "+fixture, func(t *testing.T) {
			mod := copyFixture(t, fixture)
			for _, target := range targets() {
				if items := moduleDiagnostics(mod, target); len(items) != 0 {
					t.Errorf("%s/%s: allowed fixture produced %v", target.goos, target.goarch, items)
				}
			}
		})
	}
	t.Run("allowed separate tools/sqlitequal module", testSeparateSQLiteQualModule)
}

func writeAttemptModule(t *testing.T, src string) module {
	t.Helper()
	root := t.TempDir()
	goMod := "module " + testModulePath + "\n\ngo 1.27\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(root, "internal", "attempt", "seed.go")
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return module{root: root, path: testModulePath}
}

func TestAttemptBoundaryRules(t *testing.T) {
	const attemptFile = "internal/attempt/seed.go"
	cases := []struct {
		name     string
		src      string
		wantRule string
		wantText string
	}{
		{
			name:     "os/exec import",
			src:      "package attempt\n\nimport _ \"os/exec\"\n",
			wantRule: "attempt-host",
			wantText: "os/exec",
		},
		{
			name:     "internal/platform import",
			src:      "package attempt\n\nimport _ \"" + testModulePath + "/internal/platform\"\n",
			wantRule: "attempt-platform",
			wantText: "internal/platform",
		},
		{
			name:     "wall clock call",
			src:      "package attempt\n\nimport \"time\"\n\nfunc now() time.Time { return time.Now() }\n",
			wantRule: "attempt-clock",
			wantText: "time.Now",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod := writeAttemptModule(t, tc.src)
			want := diagnostic{attemptFile, tc.wantRule, tc.wantText}
			for _, target := range targets() {
				if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
					t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
				}
			}
		})
	}
	t.Run("allows pure stdlib leaf and l1", func(t *testing.T) {
		src := "package attempt\n\nimport (\n\t\"time\"\n\n" +
			"\t_ \"" + testModulePath + "/internal/leaf\"\n" +
			"\t_ \"" + testModulePath + "/internal/core/l1\"\n)\n\nvar _ = time.Second\n"
		mod := writeAttemptModule(t, src)
		for _, target := range targets() {
			if items := moduleDiagnostics(mod, target); len(items) != 0 {
				t.Errorf("%s/%s: unexpected diagnostics %v", target.goos, target.goarch, items)
			}
		}
	})
}

func TestEgressBoundaryRules(t *testing.T) {
	const boundary = "allowed only in internal/platform/egress"
	for _, item := range []violation{
		{
			name:    "root platform runtime http",
			fixture: "http_egress_platform",
			want:    diagnostic{"internal/platform/http_bad.go", "http-egress", boundary},
		},
		{
			name:    "command production runtime http",
			fixture: "http_egress_cmd",
			want:    diagnostic{"cmd/exaix/http_bad.go", "http-egress", boundary},
		},
	} {
		t.Run(item.name, func(t *testing.T) { checkViolation(t, item) })
	}
	for _, fixture := range []string{"allowed_http_egress", "allowed_http_tool", "allowed_http_test"} {
		t.Run("allowed "+fixture, func(t *testing.T) {
			mod := copyFixture(t, fixture)
			for _, target := range targets() {
				if items := moduleDiagnostics(mod, target); len(items) != 0 {
					t.Errorf("%s/%s: allowed fixture produced %v", target.goos, target.goarch, items)
				}
			}
		})
	}
	testDBusKeychainBoundaryRules(t)
}

func writeDBusFixtureMod(t *testing.T, rel, src string) module {
	t.Helper()
	root := t.TempDir()
	goMod := "module " + testModulePath + "\n\ngo 1.27\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return module{root: root, path: testModulePath}
}

func testDBusKeychainBoundaryRules(t *testing.T) {
	t.Helper()
	const boundary = "allowed only in the Linux internal/platform/credential adapter"
	t.Run("rejects dbus outside credential adapter", func(t *testing.T) {
		rel := "internal/platform/egress/dbus_bad.go"
		mod := writeDBusFixtureMod(t, rel, "package egress\n\nimport _ \"github.com/godbus/dbus/v5\"\n")
		want := diagnostic{rel, "dbus-keychain", boundary}
		for _, target := range targets() {
			if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
				t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
			}
		}
	})
	t.Run("rejects untagged dbus in credential adapter on non-linux targets", func(t *testing.T) {
		testDBusUntaggedDiagnostic(t, boundary)
	})
	t.Run("allows linux-tagged dbus in credential adapter", func(t *testing.T) {
		rel := "internal/platform/credential/secret_service_linux.go"
		src := "//go:build linux\n\npackage credential\n\nimport _ \"github.com/godbus/dbus/v5\"\n"
		mod := writeDBusFixtureMod(t, rel, src)
		for _, target := range targets() {
			if items := moduleDiagnostics(mod, target); len(items) != 0 {
				t.Errorf("%s/%s: unexpected diagnostic %v", target.goos, target.goarch, items)
			}
		}
	})
}

func testDBusUntaggedDiagnostic(t *testing.T, boundary string) {
	t.Helper()
	rel := "internal/platform/credential/dbus_untagged.go"
	mod := writeDBusFixtureMod(t, rel, "package credential\n\nimport _ \"github.com/godbus/dbus/v5\"\n")
	want := diagnostic{rel, "dbus-keychain", boundary}
	for _, target := range targets() {
		items := moduleDiagnostics(mod, target)
		if target.goos == goosLinux && len(items) != 0 {
			t.Errorf("%s/%s: unexpected linux diagnostic %v", target.goos, target.goarch, items)
		}
		if target.goos != goosLinux && !hasDiagnostic(items, want) {
			t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
		}
	}
}

const (
	tokenizerBoundary = "allowed only in internal/platform/tokenizer"
	tokenizerModule   = "github.com/tiktoken-go/tokenizer"
)

func TestTokenizerBoundaryRules(t *testing.T) {
	for _, rel := range []string{
		"internal/core/l0/count.go", "internal/platform/count.go", "internal/daemon/count.go", "cmd/exaix/count.go",
	} {
		t.Run("rejects "+rel, func(t *testing.T) {
			for _, path := range []string{tokenizerModule, tokenizerModule + "/codec"} {
				assertTokenizerImportRejected(t, rel, path)
			}
		})
	}
	t.Run("allows the tokenizer adapter", func(t *testing.T) {
		mod := writeDBusFixtureMod(t, "internal/platform/tokenizer/o200k.go",
			"package tokenizer\n\nimport _ \""+tokenizerModule+"/codec\"\n")
		for _, target := range targets() {
			if items := moduleDiagnostics(mod, target); len(items) != 0 {
				t.Errorf("%s/%s: unexpected diagnostic %v", target.goos, target.goarch, items)
			}
		}
	})
}

// assertTokenizerImportRejected checks that every target reports an import of path from rel.
func assertTokenizerImportRejected(t *testing.T, rel, path string) {
	t.Helper()
	pkg := filepath.Base(filepath.Dir(rel))
	mod := writeDBusFixtureMod(t, rel, "package "+pkg+"\n\nimport _ \""+path+"\"\n")
	want := diagnostic{rel, "tokenizer-module", tokenizerBoundary}
	for _, target := range targets() {
		if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
			t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
		}
	}
}

const (
	landlockBoundary = "allowed only in internal/platform/workerconfine"
	landlockModule   = "github.com/landlock-lsm/go-landlock"
)

func TestLandlockBoundaryRules(t *testing.T) {
	for _, rel := range []string{
		"internal/core/l0/confine.go", "internal/platform/confine.go", "internal/daemon/confine.go",
		"cmd/exaix/confine.go",
	} {
		t.Run("rejects "+rel, func(t *testing.T) {
			pkg := filepath.Base(filepath.Dir(rel))
			mod := writeDBusFixtureMod(t, rel,
				"package "+pkg+"\n\nimport _ \""+landlockModule+"/landlock\"\n")
			want := diagnostic{rel, "landlock-module", landlockBoundary}
			for _, target := range targets() {
				if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
					t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
				}
			}
		})
	}
	t.Run("allows the worker confiner", func(t *testing.T) {
		rel := "internal/platform/workerconfine/confine_linux.go"
		mod := writeDBusFixtureMod(t, rel,
			"//go:build linux\n\npackage workerconfine\n\nimport _ \""+landlockModule+"/landlock\"\n")
		for _, target := range targets() {
			if items := moduleDiagnostics(mod, target); len(items) != 0 {
				t.Errorf("%s/%s: unexpected diagnostic %v", target.goos, target.goarch, items)
			}
		}
	})
}

func writeFixtureFiles(t *testing.T, root string, files map[string]string) {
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

func writeBaseCLIRepo(t *testing.T, extra map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                   "module " + testModulePath + "\n\ngo 1.27\n",
		"tools/layercheck/main.go": "package main\n",
	}
	maps.Copy(files, extra)
	writeFixtureFiles(t, root, files)
	return root
}

func buildLayercheckBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "layercheck")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build layercheck binary: %v\n%s", err, out)
	}
	return bin
}

func runLayercheckCLI(t *testing.T, bin, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func testSeparateSQLiteQualModule(t *testing.T) {
	root := writeBaseCLIRepo(t, map[string]string{
		"tools/sqlitequal/go.mod":              "module " + testModulePath + "/tools/sqlitequal\n\ngo 1.27\n",
		"tools/sqlitequal/drivers.go":          "package sqlitequal\n\nimport _ \"modernc.org/sqlite\"\n",
		"tools/sqlitequal/cmd/modernc/main.go": "package main\n\nimport _ \"modernc.org/sqlite\"\n",
	})
	mods, err := loadModules(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) != 2 {
		t.Fatalf("loaded %d modules, want 2 (root + tools/sqlitequal): %+v", len(mods), mods)
	}
	for _, target := range targets() {
		for _, mod := range mods {
			if items := moduleDiagnostics(mod, target); len(items) != 0 {
				t.Errorf("%s/%s (%s): unexpected diagnostics %v", target.goos, target.goarch, mod.path, items)
			}
		}
	}
}

func TestLayercheckBuildTagsWitness(t *testing.T) {
	bin := buildLayercheckBinary(t)
	t.Run("default skips valid witness while -tags planwitness reports daemon-host", func(t *testing.T) {
		dir := writeBaseCLIRepo(t, map[string]string{
			"internal/daemon/bad_planwitness_test.go": "//go:build planwitness\n\npackage daemon\n\nimport _ \"os\"\n",
		})
		out, err := runLayercheckCLI(t, bin, dir)
		if err != nil || !strings.Contains(out, "layercheck: ok") {
			t.Fatalf("default run = (%v, %q), want ok", err, out)
		}
		out, err = runLayercheckCLI(t, bin, dir, "-tags", "planwitness")
		if err == nil {
			t.Fatalf("-tags planwitness succeeded unexpectedly:\n%s", out)
		}
		want := "internal/daemon/bad_planwitness_test.go: daemon-host:"
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	})
	t.Run("valid OS-neutral and target-conjunction witnesses pass", func(t *testing.T) {
		dir := writeBaseCLIRepo(t, map[string]string{
			"internal/leaf/ok_planwitness_test.go": "//go:build planwitness\n\npackage leaf\n\n" +
				"import _ \"strings\"\n",
			"internal/leaf/linux_planwitness_test.go": "//go:build planwitness && linux\n\npackage leaf\n\n" +
				"import _ \"strings\"\n",
		})
		out, err := runLayercheckCLI(t, bin, dir, "-tags", "planwitness")
		if err != nil || !strings.Contains(out, "layercheck: ok") {
			t.Fatalf("valid witnesses = (%v, %q), want ok", err, out)
		}
	})
	t.Run("rejects malformed CLI arguments", func(t *testing.T) {
		testLayercheckMalformedArgs(t, bin)
	})
	t.Run("rejects invalid witness forms constraints and nested modules", func(t *testing.T) {
		testLayercheckInvalidWitnessCases(t, bin)
	})
}

func TestLayercheckPrePackageCommentParity(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantTags   bool
		wantNumber int
	}{
		{
			name:       "chained block comments",
			body:       "/* a */ /* b\ncopyright\n*/\n//go:build planwitness\n\npackage leaf\n",
			wantTags:   true,
			wantNumber: 1,
		},
		{
			name:       "closed chained block comments",
			body:       "/* a */ /* b */\n//go:build planwitness\n\npackage leaf\n",
			wantTags:   true,
			wantNumber: 1,
		},
		{
			name:       "copyright block comment",
			body:       "/* Copyright */\n//go:build planwitness\n\npackage leaf\n",
			wantTags:   true,
			wantNumber: 1,
		},
		{
			name:       "leading whitespace constraint",
			body:       " //go:build planwitness\n\npackage leaf\n",
			wantTags:   true,
			wantNumber: 1,
		},
		{
			name:       "indented comment before constraint",
			body:       "  // note\n//go:build planwitness\n\npackage leaf\n",
			wantTags:   true,
			wantNumber: 1,
		},
		{
			name:       "constraint inside block comment",
			body:       "/*\n//go:build planwitness\n*/\npackage leaf\n",
			wantTags:   false,
			wantNumber: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scanned := scanPrePackageConstraints([]byte(tc.body))
			if scanned.hasWitness != tc.wantTags || len(scanned.constraints) != tc.wantNumber {
				t.Fatalf("scan = %+v, want hasWitness=%v constraints=%d", scanned, tc.wantTags, tc.wantNumber)
			}
		})
	}

	if lineMentionsPlanwitness("//go:build ( foo.planwitness") {
		t.Fatal("foo.planwitness must not be classified as the planwitness build tag")
	}
	if !lineMentionsPlanwitness("//go:build ( planwitness") {
		t.Fatal("planwitness token must be recognized in malformed fallback scanning")
	}

	bin := buildLayercheckBinary(t)
	dir := writeBaseCLIRepo(t, map[string]string{
		"internal/leaf/chained.go":   "/* a */ /* b\n*/\n//go:build planwitness\n\npackage leaf\n",
		"internal/leaf/leading.go":   " //go:build planwitness\n\npackage leaf\n",
		"internal/leaf/commented.go": "/*\n//go:build planwitness\n*/\npackage leaf\n",
	})
	out, err := runLayercheckCLI(t, bin, dir, "-tags", "planwitness")
	if err == nil {
		t.Fatalf("malformed headers unexpectedly passed:\n%s", out)
	}
	for _, want := range []string{
		"internal/leaf/chained.go: planwitness-form:",
		"internal/leaf/chained.go: planwitness-constraint:",
		"internal/leaf/leading.go: planwitness-form:",
		"internal/leaf/leading.go: planwitness-constraint:",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "internal/leaf/commented.go:") {
		t.Fatalf("block-comment text was misclassified as a witness:\n%s", out)
	}

	for _, args := range [][]string{
		{"-tags", "bad!tag", "-tags", "planwitness"},
		{"-tags", "planwitness", "-tags", "planwitness"},
	} {
		if out, err := runLayercheckCLI(t, bin, dir, args...); err == nil {
			t.Errorf("args %v unexpectedly succeeded:\n%s", args, out)
		}
	}
}

func testLayercheckMalformedArgs(t *testing.T, bin string) {
	t.Helper()
	dir := writeBaseCLIRepo(t, nil)
	badArgs := [][]string{
		{"-tags"},
		{"-tags="},
		{"-tags", ""},
		{"-tags", "planwitness,,linux"},
		{"-tags", "bad!tag"},
		{"-tags", "bad!tag", "-tags", "planwitness"},
		{"-tags", "planwitness", "-tags", "linux"},
		{"-unknown"},
		{"positional"},
	}
	for _, args := range badArgs {
		out, err := runLayercheckCLI(t, bin, dir, args...)
		if err == nil {
			t.Errorf("args %v unexpectedly succeeded: %q", args, out)
			continue
		}
		if !strings.Contains(out, "layercheck:") || strings.Contains(out, "layercheck: ok") {
			t.Errorf("args %v unexpected output: %q", args, out)
		}
	}
}

func testLayercheckInvalidWitnessCases(t *testing.T, bin string) {
	t.Helper()
	cases := []struct {
		name     string
		files    map[string]string
		wantFile string
		wantRule string
	}{
		{
			name: "non-test planwitness file",
			files: map[string]string{
				"internal/leaf/bad_planwitness.go": "//go:build planwitness\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/bad_planwitness.go",
			wantRule: "planwitness-form",
		},
		{
			name: "non-witness filename with planwitness tag",
			files: map[string]string{
				"internal/leaf/bad.go": "//go:build planwitness\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/bad.go",
			wantRule: "planwitness-form",
		},
		{
			name: "wrong suffix before test",
			files: map[string]string{
				"internal/leaf/bad_planwitness_windows_test.go": "//go:build planwitness\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/bad_planwitness_windows_test.go",
			wantRule: "planwitness-form",
		},
		{
			name: "missing build constraint",
			files: map[string]string{
				"internal/leaf/missing_planwitness_test.go": "package leaf\n",
			},
			wantFile: "internal/leaf/missing_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "line 2 constraint",
			files: map[string]string{
				"internal/leaf/line2_planwitness_test.go": "// header\n//go:build planwitness\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/line2_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "logical OR constraint",
			files: map[string]string{
				"internal/leaf/or_planwitness_test.go": "//go:build planwitness || linux\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/or_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "negated constraint",
			files: map[string]string{
				"internal/leaf/not_planwitness_test.go": "//go:build planwitness && !windows\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/not_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "non-target extra tag",
			files: map[string]string{
				"internal/leaf/extra_planwitness_test.go": "//go:build planwitness && exaix_fakeoci\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/extra_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "duplicate target token",
			files: map[string]string{
				"internal/leaf/dup_planwitness_test.go": "//go:build planwitness && linux && linux\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/dup_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "legacy-only plus-build constraint",
			files: map[string]string{
				"internal/leaf/legacy_planwitness_test.go": "// +build planwitness\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/legacy_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "extra pre-package build constraint line",
			files: map[string]string{
				"internal/leaf/two_planwitness_test.go": "//go:build planwitness\n" +
					"// +build planwitness\n\npackage leaf\n",
			},
			wantFile: "internal/leaf/two_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "vacuous OS pair",
			files: map[string]string{
				"internal/leaf/vacuous_planwitness_test.go": "//go:build planwitness && linux && windows\n\n" +
					"package leaf\n",
			},
			wantFile: "internal/leaf/vacuous_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "unsupported target pair darwin amd64",
			files: map[string]string{
				"internal/leaf/unsup_planwitness_test.go": "//go:build planwitness && darwin && amd64\n\n" +
					"package leaf\n",
			},
			wantFile: "internal/leaf/unsup_planwitness_test.go",
			wantRule: "planwitness-constraint",
		},
		{
			name: "nested editionstub placement",
			files: map[string]string{
				"editionstub/go.mod":                  "module " + testModulePath + "/editionstub\n\ngo 1.27\n",
				"editionstub/bad_planwitness_test.go": "//go:build planwitness\n\npackage main\n",
			},
			wantFile: "editionstub/bad_planwitness_test.go",
			wantRule: "planwitness-module",
		},
		{
			name: "nested sqlitequal placement",
			files: map[string]string{
				"tools/sqlitequal/go.mod": "module " + testModulePath +
					"/tools/sqlitequal\n\ngo 1.27\n",
				"tools/sqlitequal/bad_planwitness_test.go": "//go:build planwitness\n\npackage sqlitequal\n",
			},
			wantFile: "tools/sqlitequal/bad_planwitness_test.go",
			wantRule: "planwitness-module",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeBaseCLIRepo(t, tc.files)
			out, err := runLayercheckCLI(t, bin, dir, "-tags", "planwitness")
			if err == nil {
				t.Fatalf("expected failure for %s, got ok:\n%s", tc.name, out)
			}
			want := tc.wantFile + ": " + tc.wantRule + ":"
			if !strings.Contains(out, want) {
				t.Fatalf("output missing %q:\n%s", want, out)
			}
		})
	}
}

func TestLayercheckWitnessTargetMatrix(t *testing.T) {
	t.Run("target-specific negative witnesses fire only on matching context", func(t *testing.T) {
		testTargetMatrixWitnessSelection(t)
	})
	t.Run("nested modules keep repo-relative paths and prune root walk", func(t *testing.T) {
		testNestedModuleRepoRelativePaths(t)
	})
	t.Run("cgo-on context preserved across all four targets", func(t *testing.T) {
		dir := writeBaseCLIRepo(t, map[string]string{
			"internal/leaf/cgo_bad.go": "//go:build cgo\n\npackage leaf\n\nimport \"C\"\n",
		})
		mods, err := loadModules(dir)
		if err != nil {
			t.Fatal(err)
		}
		want := diagnostic{"internal/leaf/cgo_bad.go", "cgo", "cmd/exaix_native"}
		for _, target := range targets() {
			items := moduleDiagnosticsWithTags(mods[0], target, []string{"planwitness"})
			if !hasDiagnostic(items, want) {
				t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
			}
		}
	})
}

func testTargetMatrixWitnessSelection(t *testing.T) {
	t.Helper()
	files := map[string]string{
		"internal/daemon/linux_amd64_planwitness_test.go": "//go:build planwitness && linux && amd64\n\n" +
			"package daemon\n\nimport _ \"os\"\n",
		"internal/daemon/linux_arm64_planwitness_test.go": "//go:build planwitness && linux && arm64\n\n" +
			"package daemon\n\nimport _ \"os\"\n",
		"internal/daemon/darwin_arm64_planwitness_test.go": "//go:build planwitness && darwin && arm64\n\n" +
			"package daemon\n\nimport _ \"os\"\n",
		"internal/daemon/windows_amd64_planwitness_test.go": "//go:build planwitness && windows && amd64\n\n" +
			"package daemon\n\nimport _ \"os\"\n",
	}
	dir := writeBaseCLIRepo(t, files)
	mods, err := loadModules(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets() {
		items := moduleDiagnosticsWithTags(mods[0], target, []string{"planwitness"})
		wantFile := "internal/daemon/" + target.goos + "_" + target.goarch + "_planwitness_test.go"
		if len(items) != 1 || !hasDiagnostic(items, diagnostic{wantFile, "daemon-host", "os"}) {
			t.Errorf("%s/%s: got %v, want single daemon-host on %s", target.goos, target.goarch, items, wantFile)
		}
	}
}

func testNestedModuleRepoRelativePaths(t *testing.T) {
	t.Helper()
	dir := writeBaseCLIRepo(t, map[string]string{
		"editionstub/go.mod":             "module " + testModulePath + "/editionstub\n\ngo 1.27\n",
		"editionstub/bad_cgo.go":         "package main\n\nimport \"C\"\n",
		"tools/sqlitequal/go.mod":        "module " + testModulePath + "/tools/sqlitequal\n\ngo 1.27\n",
		"tools/sqlitequal/drivers.go":    "package sqlitequal\n\nimport _ \"modernc.org/sqlite\"\n",
		"tools/sqlitequal/cmd/m/main.go": "package main\n\nimport _ \"modernc.org/sqlite\"\n",
		"tools/sqlitequal/bad_cgo.go":    "package sqlitequal\n\nimport \"C\"\n",
	})
	mods, err := loadModules(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) != 3 {
		t.Fatalf("loaded %d modules, want 3: %+v", len(mods), mods)
	}
	var all []diagnostic
	for _, mod := range mods {
		items := moduleDiagnosticsWithTags(mod, targets()[0], nil)
		if mod.prefix == "" && len(items) != 0 {
			t.Errorf("root walk leaked nested diagnostics: %v", items)
		}
		all = append(all, items...)
	}
	for _, want := range []diagnostic{
		{"editionstub/bad_cgo.go", "cgo", "cmd/exaix_native"},
		{"tools/sqlitequal/bad_cgo.go", "cgo", "cmd/exaix_native"},
	} {
		if !hasDiagnostic(all, want) {
			t.Errorf("missing %v in %v", want, all)
		}
	}
	for _, item := range all {
		if item.rule == "sqlite-driver" {
			t.Errorf("unexpected sqlite-driver diagnostic for tools/sqlitequal: %v", item)
		}
	}
}

func TestLayercheckWitnessPolicyEnforcement(t *testing.T) {
	dir := writeBaseCLIRepo(t, map[string]string{
		"internal/daemon/bad_planwitness_test.go": "//go:build planwitness\n\npackage daemon\n\n" +
			"import (\n\t_ \"os\"\n\t\"time\"\n)\n\nvar _ = time.Now\n",
		"internal/platform/bad_planwitness_test.go": "//go:build planwitness\n\npackage platform\n\n" +
			"import _ \"net/http\"\n",
		"internal/platform/ok_test.go": "package platform\n\nimport _ \"net/http\"\n",
		"cmd/exaix/bad_planwitness_test.go": "//go:build planwitness\n\npackage main\n\n" +
			"import _ \"modernc.org/sqlite\"\n",
		"cmd/exaix/ok_test.go": "package main\n\nimport _ \"modernc.org/sqlite\"\n",
		"internal/core/l1/bad_planwitness_test.go": "//go:build planwitness\n\n" +
			"//layercheck:host-test attempted bypass\npackage l1\n\n" +
			"import (\n\t_ \"os\"\n\t\"time\"\n)\n\nvar _ = time.Now\n",
		"internal/core/l1/ok_test.go": "//layercheck:host-test ordinary test exemption\n" +
			"package l1\n\nimport _ \"os\"\n",
	})
	mods, err := loadModules(dir)
	if err != nil {
		t.Fatal(err)
	}
	defaultItems := moduleDiagnosticsWithTags(mods[0], targets()[0], nil)
	if len(defaultItems) != 0 {
		t.Fatalf("default run had unexpected diagnostics: %v", defaultItems)
	}
	items := moduleDiagnosticsWithTags(mods[0], targets()[0], []string{"planwitness"})
	wants := []diagnostic{
		{"internal/daemon/bad_planwitness_test.go", "daemon-host", "os"},
		{"internal/daemon/bad_planwitness_test.go", "daemon-clock", "time.Now"},
		{"internal/platform/bad_planwitness_test.go", "http-egress", "net/http"},
		{"cmd/exaix/bad_planwitness_test.go", "sqlite-driver", "modernc.org/sqlite"},
		{"internal/core/l1/bad_planwitness_test.go", "planwitness-exemption", "host-test"},
		{"internal/core/l1/bad_planwitness_test.go", "l1-host", "os"},
		{"internal/core/l1/bad_planwitness_test.go", "l1-clock", "time.Now"},
	}
	for _, want := range wants {
		if !hasDiagnostic(items, want) {
			t.Errorf("missing %v in %v", want, items)
		}
	}
	for _, item := range items {
		if strings.HasSuffix(item.file, "/ok_test.go") {
			t.Errorf("ordinary test exemption broken: %v", item)
		}
	}
}

func TestBrokerReadtoolsIsPureService(t *testing.T) {
	rel := "internal/broker/readtools/escape.go"
	mod := writeDBusFixtureMod(t, rel, "package readtools\n\nimport _ \"os\"\n")
	want := diagnostic{rel, "broker-host", "broker imports host package: os"}
	for _, target := range targets() {
		if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
			t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
		}
	}
}

func verifiedFixtureModule(t *testing.T, files map[string]string) module {
	t.Helper()
	root := t.TempDir()
	all := map[string]string{"go.mod": "module " + testModulePath + "\n\ngo 1.27\n"}
	maps.Copy(all, files)
	writeFixtureFiles(t, root, all)
	return module{root: root, path: testModulePath}
}

func assertVerifiedPasses(t *testing.T, files map[string]string) {
	t.Helper()
	mod := verifiedFixtureModule(t, files)
	for _, target := range targets() {
		if items := moduleDiagnostics(mod, target); len(items) != 0 {
			t.Errorf("%s/%s: unexpected diagnostics %v", target.goos, target.goarch, items)
		}
	}
}

func assertVerifiedDiagnostic(t *testing.T, files map[string]string, want diagnostic) {
	t.Helper()
	mod := verifiedFixtureModule(t, files)
	for _, target := range targets() {
		if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
			t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
		}
	}
}

func TestLayercheckVerifiedBoundary(t *testing.T) {
	const (
		verifiedDafny = "internal/verified/reachability/dafny/reachability.dfy"
		runtimeDafny  = "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
		modelFile     = "internal/verified/reachability/ReachabilityModel/ReachabilityModel.go"
	)
	dafnyMarker := "module ReachabilityModel {}\n"
	t.Run("allowlisted adapters pass", func(t *testing.T) {
		assertVerifiedPasses(t, map[string]string{
			"internal/core/l0/reachability.go": "package l0\n\nimport (\n\t_ \"" + runtimeDafny + "\"\n\t_ \"" +
				testModulePath + "/internal/verified/reachability/ReachabilityImpl\"\n)\n",
			"internal/core/l0/decision.go": "package l0\n\nimport _ \"" +
				testModulePath + "/internal/verified/decision/DecisionImpl\"\n",
			"internal/core/l0/run_state.go": "package l0\n\nimport _ \"" +
				testModulePath + "/internal/verified/lifecycle/LifecycleImpl\"\n",
			"internal/core/l0/policy.go": "package l0\n\nimport _ \"" +
				testModulePath + "/internal/verified/policy/PolicyImpl\"\n",
			"internal/core/l0/dispatch.go": "package l0\n\nimport _ \"" +
				testModulePath + "/internal/verified/dispatch/DispatchImpl\"\n",
			"internal/core/l0/planning_tools.go": "package l0\n\nimport _ \"" +
				testModulePath + "/internal/verified/tooloffer/ToolOfferImpl\"\n",
			"internal/core/l0/tool_confinement.go": "package l0\n\nimport _ \"" +
				testModulePath + "/internal/verified/confinement/ConfinementImpl\"\n",
			"internal/core/l0/verified_generated_test.go": "package l0\n\nimport _ \"" +
				testModulePath + "/internal/verified/reachability/ReachabilityModel\"\n",
		})
	})
	t.Run("generated file with os stub and sibling imports passes", func(t *testing.T) {
		assertVerifiedPasses(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile:     "package ReachabilityModel\n\nimport os \"os\"\n\nvar _ = os.Args\n",
			"internal/verified/reachability/ReachabilityImpl/ReachabilityImpl.go": "package ReachabilityImpl\n\n" +
				"import (\n\tos \"os\"\n\t_ \"" + runtimeDafny + "\"\n\t_ \"" + testModulePath +
				"/internal/verified/reachability/ReachabilityModel\"\n)\n\nvar _ = os.Args\n",
		})
	})
	t.Run("unlisted l0 file importing internal verified fails", func(t *testing.T) {
		rel := "internal/core/l0/other.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package l0\n\nimport _ \"" + testModulePath + "/internal/verified/reachability/ReachabilityModel\"\n",
		}, diagnostic{rel, "verified-adapter", "internal/verified"})
	})
	t.Run("unlisted l0 file importing lifecycle core fails", func(t *testing.T) {
		rel := "internal/core/l0/other.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package l0\n\nimport _ \"" + testModulePath + "/internal/verified/lifecycle/LifecycleImpl\"\n",
		}, diagnostic{rel, "verified-adapter", "internal/verified"})
	})
	t.Run("unlisted l0 file importing policy core fails", func(t *testing.T) {
		rel := "internal/core/l0/other.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package l0\n\nimport _ \"" + testModulePath + "/internal/verified/policy/PolicyImpl\"\n",
		}, diagnostic{rel, "verified-adapter", "internal/verified"})
	})
	t.Run("unlisted l0 file importing dispatch core fails", func(t *testing.T) {
		rel := "internal/core/l0/other.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package l0\n\nimport _ \"" + testModulePath + "/internal/verified/dispatch/DispatchImpl\"\n",
		}, diagnostic{rel, "verified-adapter", "internal/verified"})
	})
	t.Run("unlisted l0 file importing tooloffer core fails", func(t *testing.T) {
		rel := "internal/core/l0/other.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package l0\n\nimport _ \"" + testModulePath + "/internal/verified/tooloffer/ToolOfferImpl\"\n",
		}, diagnostic{rel, "verified-adapter", "internal/verified"})
	})
	t.Run("unlisted l0 file importing confinement core fails", func(t *testing.T) {
		rel := "internal/core/l0/other.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package l0\n\nimport _ \"" + testModulePath + "/internal/verified/confinement/ConfinementImpl\"\n",
		}, diagnostic{rel, "verified-adapter", "internal/verified"})
	})
	t.Run("unlisted file importing Dafny runtime fails", func(t *testing.T) {
		rel := "internal/core/l0/unlisted.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package l0\n\nimport _ \"" + runtimeDafny + "\"\n",
		}, diagnostic{rel, "verified-adapter", "DafnyRuntimeGo"})
	})
	t.Run("generated file with os.WriteFile fails verified-os", func(t *testing.T) {
		assertVerifiedDiagnostic(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile: "package ReachabilityModel\n\nimport os \"os\"\n\nvar _ = os.Args\n\n" +
				"func write() error { return os.WriteFile(\"x\", nil, 0o600) }\n",
		}, diagnostic{modelFile, "verified-os", "os.WriteFile"})
	})
	t.Run("generated file importing net fails", func(t *testing.T) {
		assertVerifiedDiagnostic(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile: "package ReachabilityModel\n\nimport (\n\tos \"os\"\n\t_ \"net\"\n)\n\n" +
				"var _ = os.Args\n",
		}, diagnostic{modelFile, "verified-host", "net"})
	})
	t.Run("generated file importing net/smtp fails", func(t *testing.T) {
		assertVerifiedDiagnostic(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile: "package ReachabilityModel\n\nimport (\n\tos \"os\"\n\t_ \"net/smtp\"\n)\n\n" +
				"var _ = os.Args\n",
		}, diagnostic{modelFile, "verified-host", "net/smtp"})
	})
	t.Run("generated file importing unrelated package fails", func(t *testing.T) {
		assertVerifiedDiagnostic(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile: "package ReachabilityModel\n\nimport (\n\tos \"os\"\n\t_ \"example.com/other\"\n)\n\n" +
				"var _ = os.Args\n",
		}, diagnostic{modelFile, "verified-import", "example.com/other"})
	})
	t.Run("import-free go file directly in internal/verified fails", func(t *testing.T) {
		rel := "internal/verified/stray.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package verified\n",
		}, diagnostic{rel, "verified-unchecked", "internal/verified"})
	})
	t.Run("import-free go file without dafny folder fails", func(t *testing.T) {
		rel := "internal/verified/loose/loose.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "package loose\n",
		}, diagnostic{rel, "verified-unchecked", "dafny"})
	})
	t.Run("build-constrained go file directly in internal/verified fails", func(t *testing.T) {
		rel := "internal/verified/ignored.go"
		assertVerifiedDiagnostic(t, map[string]string{
			rel: "//go:build ignore\n\npackage verified\n",
		}, diagnostic{rel, "verified-unchecked", "internal/verified"})
	})
	t.Run("go file in dot-prefixed component fails", func(t *testing.T) {
		rel := "internal/verified/.hidden/H/hidden.go"
		assertVerifiedDiagnostic(t, map[string]string{
			"internal/verified/.hidden/dafny/hidden.dfy": "module HiddenModel {}\n",
			rel: "package H\n",
		}, diagnostic{rel, "verified-unchecked", ".hidden"})
	})
	t.Run("build-constrained generated file with os.WriteFile fails verified-os", func(t *testing.T) {
		rel := "internal/verified/reachability/ReachabilityModel/buildtag.go"
		assertVerifiedDiagnostic(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile:     "package ReachabilityModel\n\nimport os \"os\"\n\nvar _ = os.Args\n",
			rel: "//go:build customtag\n\npackage ReachabilityModel\n\nimport os \"os\"\n\n" +
				"func write() error { return os.WriteFile(\"x\", nil, 0o600) }\n",
		}, diagnostic{rel, "verified-os", "os.WriteFile"})
	})
	t.Run("build-constrained generated file importing host package fails verified-host", func(t *testing.T) {
		rel := "internal/verified/reachability/ReachabilityModel/buildtagnet.go"
		assertVerifiedDiagnostic(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile:     "package ReachabilityModel\n\nimport os \"os\"\n\nvar _ = os.Args\n",
			rel:           "//go:build customtag\n\npackage ReachabilityModel\n\nimport _ \"net\"\n",
		}, diagnostic{rel, "verified-host", "net"})
	})
	t.Run("generated file importing plugin fails verified-host", func(t *testing.T) {
		assertVerifiedDiagnostic(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile: "package ReachabilityModel\n\nimport (\n\tos \"os\"\n\t_ \"plugin\"\n)\n\n" +
				"var _ = os.Args\n",
		}, diagnostic{modelFile, "verified-host", "plugin"})
	})
	t.Run("generated file importing syscall subpackage fails verified-host", func(t *testing.T) {
		assertVerifiedDiagnostic(t, map[string]string{
			verifiedDafny: dafnyMarker,
			modelFile: "package ReachabilityModel\n\nimport (\n\tos \"os\"\n\t_ \"syscall/js\"\n)\n\n" +
				"var _ = os.Args\n",
		}, diagnostic{modelFile, "verified-host", "syscall/js"})
	})
}
