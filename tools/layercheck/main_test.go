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
	const boundary = "allowed only in journalstore, configstore, memorystore, sqlitefile " +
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
		"allowed_cmd_test",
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

func TestLayercheckRejectsArgs(t *testing.T) {
	bin := buildLayercheckBinary(t)
	dir := writeBaseCLIRepo(t, nil)
	if out, err := runLayercheckCLI(t, bin, dir, "-unknown"); err == nil {
		t.Fatalf("unexpected success with extra arg: %q", out)
	}
}

func TestLayercheckCgoOnContextPreserved(t *testing.T) {
	dir := writeBaseCLIRepo(t, map[string]string{
		"internal/leaf/cgo_bad.go": "//go:build cgo\n\npackage leaf\n\nimport \"C\"\n",
	})
	mods, err := loadModules(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := diagnostic{"internal/leaf/cgo_bad.go", "cgo", "cmd/exaix_native"}
	for _, target := range targets() {
		items := moduleDiagnostics(mods[0], target)
		if !hasDiagnostic(items, want) {
			t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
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
