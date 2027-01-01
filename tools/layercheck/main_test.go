package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testModulePath = "github.com/dostark/exaix-go"
	l1Dir          = "internal/core/l1/"
	seedGo         = "seed.go"
	seedTestGo     = "seed_test.go"
)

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

func copyFixture(t *testing.T, name string) module {
	t.Helper()
	root := t.TempDir()
	goMod := "module " + testModulePath + "\n\ngo 1.27\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyTree(filepath.Join("testdata", name), root); err != nil {
		t.Fatalf("copy fixture %s: %v", name, err)
	}
	return module{root: root, path: testModulePath}
}

func writeModFile(t *testing.T, rel, src string) module {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module " + testModulePath + "\n\ngo 1.27\n",
		rel:      src,
	}
	writeFixtureFiles(t, root, files)
	return module{root: root, path: testModulePath}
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkViolation(t, tt) })
	}
}

func TestLayerOneAllowsTypedTimeAdaptersAndExemptedTests(t *testing.T) {
	for _, fixture := range []string{"allowed_l1", "allowed_adapters", "l1_test_exempt"} {
		t.Run(fixture, func(t *testing.T) {
			mod := copyFixture(t, fixture)
			for _, target := range targets() {
				if items := moduleDiagnostics(mod, target); len(items) != 0 {
					t.Errorf("%s/%s: unexpected diagnostics %v", target.goos, target.goarch, items)
				}
			}
		})
	}
}

func TestLayercheckRejectsMultipleTimeAliases(t *testing.T) {
	src := "package l1\n\nimport (\n\ta \"time\"\n\tb \"time\"\n)\n\n" +
		"var _ = b.Second\n\nfunc bad() any { return a.Now() }\n"
	mod := writeModFile(t, l1Dir+seedGo, src)
	want := diagnostic{l1Dir + seedGo, "l1-clock", "time.Now"}
	for _, target := range targets() {
		if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
			t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
		}
	}
}

func TestPureServiceBoundaries(t *testing.T) {
	cases := []struct {
		name, rel, src, rule, detail string
	}{
		{
			"attempt host", "internal/attempt/seed.go", "package attempt\nimport _ \"os/exec\"\n",
			"attempt-host", "os/exec",
		},
		{
			"attempt platform", "internal/attempt/seed.go",
			"package attempt\nimport _ \"" + testModulePath + "/internal/platform\"\n",
			"attempt-platform", "internal/platform",
		},
		{
			"attempt clock", "internal/attempt/seed.go",
			"package attempt\nimport \"time\"\nfunc f() any { return time.Now() }\n",
			"attempt-clock", "time.Now",
		},
		{
			"broker host", "internal/broker/escape.go", "package broker\nimport _ \"os\"\n",
			"broker-host", "os",
		},
		{
			"broker test clock", "internal/broker/policy_test.go",
			"package broker\nimport clock \"time\"\nvar _ = clock.Now\n",
			"broker-clock", "time.Now",
		},
		{
			"ingress host", "internal/ingress/escape.go", "package ingress\nimport _ \"os\"\n",
			"ingress-host", "os",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod := writeModFile(t, tc.rel, tc.src)
			want := diagnostic{tc.rel, tc.rule, tc.detail}
			for _, target := range targets() {
				if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
					t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
				}
			}
		})
	}
}

func assertDiagnosticOnAllTargets(t *testing.T, mod module, want diagnostic) {
	t.Helper()
	for _, target := range targets() {
		if items := moduleDiagnostics(mod, target); !hasDiagnostic(items, want) {
			t.Errorf("%s/%s: missing %v in %v", target.goos, target.goarch, want, items)
		}
	}
}

func TestDBusAndCgoBoundaries(t *testing.T) {
	const boundary = "allowed only in the Linux internal/platform/credential adapter"
	t.Run("rejects dbus outside credential adapter", func(t *testing.T) {
		rel := "internal/platform/egress/dbus_bad.go"
		mod := writeModFile(t, rel, "package egress\n\nimport _ \"github.com/godbus/dbus/v5\"\n")
		assertDiagnosticOnAllTargets(t, mod, diagnostic{rel, "dbus-keychain", boundary})
	})
	t.Run("rejects untagged dbus in credential adapter on non-linux targets", func(t *testing.T) {
		rel := "internal/platform/credential/dbus_untagged.go"
		mod := writeModFile(t, rel, "package credential\n\nimport _ \"github.com/godbus/dbus/v5\"\n")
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
	})
	t.Run("allows linux-tagged dbus in credential adapter", func(t *testing.T) {
		rel := "internal/platform/credential/secret_service_linux.go"
		src := "//go:build linux\n\npackage credential\n\nimport _ \"github.com/godbus/dbus/v5\"\n"
		mod := writeModFile(t, rel, src)
		for _, target := range targets() {
			if items := moduleDiagnostics(mod, target); len(items) != 0 {
				t.Errorf("%s/%s: unexpected diagnostic %v", target.goos, target.goarch, items)
			}
		}
	})
	t.Run("rejects cgo across all targets", func(t *testing.T) {
		rel := "internal/leaf/cgo_bad.go"
		mod := writeModFile(t, rel, "//go:build cgo\n\npackage leaf\n\nimport \"C\"\n")
		assertDiagnosticOnAllTargets(t, mod, diagnostic{rel, "cgo", "forbidden"})
	})
}

func TestLayercheckRejectsArgs(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "layercheck")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".")
	build.Env = append(os.Environ(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build layercheck: %v\n%s", err, out)
	}
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                   "module " + testModulePath + "\n\ngo 1.27\n",
		"tools/layercheck/main.go": "package main\n",
	}
	writeFixtureFiles(t, root, files)
	cmd := exec.CommandContext(t.Context(), bin, "-unknown")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("unexpected success with extra arg: %q", out)
	}
}
