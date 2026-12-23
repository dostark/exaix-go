package main

import "testing"

func TestTestutilLayerBoundaries(t *testing.T) {
	mod := module{path: testModulePath}
	hostilePkg := testModulePath + "/internal/testutil/hostile"

	t.Run("production file importing internal/testutil is rejected", func(t *testing.T) {
		got := importDiagnostics(mod, goosLinux, "internal/daemon", "internal/daemon/provider.go", hostilePkg, false)
		want := diagnostic{
			file:   "internal/daemon/provider.go",
			rule:   "testutil-production",
			detail: "production code must not import internal/testutil: " + hostilePkg,
		}
		if !hasDiagnostic(got, want) {
			t.Fatalf("missing %v in %v", want, got)
		}
	})

	t.Run("schemas test file importing internal/testutil is allowed", func(t *testing.T) {
		got := importDiagnostics(
			mod, goosLinux, "internal/schemas", "internal/schemas/config_test.go", hostilePkg, false,
		)
		if len(got) != 0 {
			t.Fatalf("unexpected diagnostics for schemas test import: %v", got)
		}
	})

	t.Run("testutil importing internal package or os is rejected", func(t *testing.T) {
		gotOS := importDiagnostics(
			mod, goosLinux, "internal/testutil/hostile", "internal/testutil/hostile/bad.go", "os", false,
		)
		if !hasDiagnostic(gotOS, diagnostic{
			file:   "internal/testutil/hostile/bad.go",
			rule:   "testutil",
			detail: "internal/testutil imports only non-I/O stdlib packages: os",
		}) {
			t.Fatalf("missing testutil os diagnostic in %v", gotOS)
		}
		leafPkg := testModulePath + "/internal/leaf"
		gotInt := importDiagnostics(
			mod, goosLinux, "internal/testutil/hostile", "internal/testutil/hostile/bad.go", leafPkg, false,
		)
		if !hasDiagnostic(gotInt, diagnostic{
			file:   "internal/testutil/hostile/bad.go",
			rule:   "testutil",
			detail: "internal/testutil imports only non-I/O stdlib packages: " + leafPkg,
		}) {
			t.Fatalf("missing testutil internal diagnostic in %v", gotInt)
		}
	})
}
