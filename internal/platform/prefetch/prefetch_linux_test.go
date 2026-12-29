//go:build linux

package prefetch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	prefetchTestTimeout  = 10 * time.Second
	prefetchTestFileMode = 0o755
	prefetchTestDirMode  = 0o700
)

func resolvedDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve %q: %v", dir, err)
	}
	return resolved
}

func writePrefetchFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), prefetchTestDirMode); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func scriptBinary(t *testing.T, dir, name string) string {
	t.Helper()
	script := `#!/bin/sh
pwd > .observed-pwd
printf '%s\n' "$@" > .observed-args
env > .observed-env
`
	path := filepath.Join(dir, name)
	writePrefetchFile(t, path, script, prefetchTestFileMode)
	return path
}

func testAdapter(t *testing.T, trustedDir string) *Adapter {
	t.Helper()
	adapter, err := NewAdapter(
		[]string{trustedDir},
		[]oci.ProcessEnvironment{{Key: "PATH", Value: "/usr/bin:/bin"}},
	)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	return adapter
}

func workWithManifests(t *testing.T, toolchain l0.Toolchain) string {
	t.Helper()
	work := resolvedDir(t, t.TempDir())
	switch toolchain {
	case l0.ToolchainGo:
		writePrefetchFile(t, filepath.Join(work, "go.mod"), "module fixture\n\ngo 1.24\n", 0o644)
	case l0.ToolchainNode:
		writePrefetchFile(t, filepath.Join(work, "package.json"),
			`{"name":"fixture","version":"1.0.0"}`+"\n", 0o644)
		writePrefetchFile(t, filepath.Join(work, "package-lock.json"),
			`{"name":"fixture","lockfileVersion":3,"packages":{}}`+"\n", 0o644)
		writePrefetchFile(t, filepath.Join(work, ".npmrc"), "ignore-scripts=true\n", 0o644)
	case l0.ToolchainPython:
		writePrefetchFile(t, filepath.Join(work, "requirements.txt"),
			"example==1.0.0 --hash=sha256:0123456789abcdef\n", 0o644)
	}
	return work
}

func readObserved(t *testing.T, projectDir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(projectDir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}

func observePrefetch(t *testing.T, toolchain l0.Toolchain, binary string) (result Result, project string) {
	t.Helper()
	trusted := resolvedDir(t, t.TempDir())
	scriptBinary(t, trusted, binary)
	work := workWithManifests(t, toolchain)
	deps := resolvedDir(t, t.TempDir())
	adapter := testAdapter(t, trusted)
	result, err := adapter.Prefetch(t.Context(), Request{
		Toolchain: toolchain, WorkDir: work, DepsDir: deps, Timeout: prefetchTestTimeout,
	})
	if err != nil {
		t.Fatalf("Prefetch(%s): %v", toolchain, err)
	}
	project = filepath.Join(deps, dependencyDir(toolchain), projectDirName)
	entries, readErr := os.ReadDir(work)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".observed-") || entry.Name() == "node_modules" {
			t.Fatalf("prefetch wrote into work dir: %s", entry.Name())
		}
	}
	return result, project
}

func assertStringListContains(t *testing.T, label, got string, wants []string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("%s = %q, missing %q", label, got, want)
		}
	}
}

func assertLineEntries(t *testing.T, label, got string, wants []string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("%s missing line %q", label, want)
		}
	}
}

func TestPrefetchResolvesTrustedBinaryAndDisablesScripts(t *testing.T) {
	t.Run("go offline-safe env and GOWORK off", testPrefetchGoPlan)
	t.Run("npm installs with scripts disabled and explicit contained config", testPrefetchNpmPlan)
	t.Run("pip downloads hashed requirements into contained cache", testPrefetchPipPlan)
}

func testPrefetchGoPlan(t *testing.T) {
	result, project := observePrefetch(t, l0.ToolchainGo, "go")
	deps := filepath.Dir(filepath.Dir(project))
	if result.ExitCode != 0 || result.Toolchain != l0.ToolchainGo {
		t.Fatalf("result = %+v", result)
	}
	if got := strings.TrimSpace(readObserved(t, project, ".observed-pwd")); got != project {
		t.Fatalf("cwd = %q, want %q", got, project)
	}
	if args := readObserved(t, project, ".observed-args"); !strings.Contains(args, "mod\ndownload") {
		t.Fatalf("go args = %q, want mod download", args)
	}
	assertLineEntries(t, "go env", readObserved(t, project, ".observed-env"), []string{
		"GOWORK=off", "GOTOOLCHAIN=local", "GOENV=off", "GOFLAGS=-mod=readonly", "GOVCS=*:off",
		"GOMODCACHE=" + filepath.Join(deps, "go", "modcache"),
		"GOCACHE=" + filepath.Join(deps, "go", "build-cache"),
		"GOPATH=" + filepath.Join(deps, "go"),
	})
}

func testPrefetchNpmPlan(t *testing.T) {
	result, project := observePrefetch(t, l0.ToolchainNode, "npm")
	deps := filepath.Dir(filepath.Dir(project))
	if result.ExitCode != 0 || result.Toolchain != l0.ToolchainNode {
		t.Fatalf("result = %+v", result)
	}
	assertStringListContains(t, "npm args", readObserved(t, project, ".observed-args"), []string{
		"ci\n", "--ignore-scripts\n", "--cache\n" + filepath.Join(deps, "npm", "cache") + "\n",
		"--userconfig\n" + filepath.Join(deps, "npm", "userconfig") + "\n",
		"--globalconfig\n" + filepath.Join(deps, "npm", "globalconfig") + "\n",
	})
	assertLineEntries(t, "npm env", readObserved(t, project, ".observed-env"), []string{
		"npm_config_ignore_scripts=true", "npm_config_cache=" + filepath.Join(deps, "npm", "cache"),
		"npm_config_userconfig=" + filepath.Join(deps, "npm", "userconfig"),
		"npm_config_globalconfig=" + filepath.Join(deps, "npm", "globalconfig"),
	})
}

func testPrefetchPipPlan(t *testing.T) {
	result, project := observePrefetch(t, l0.ToolchainPython, "pip")
	deps := filepath.Dir(filepath.Dir(project))
	if result.ExitCode != 0 || result.Toolchain != l0.ToolchainPython {
		t.Fatalf("result = %+v", result)
	}
	assertStringListContains(t, "pip args", readObserved(t, project, ".observed-args"), []string{
		"download\n", "--require-hashes\n", "--only-binary=:all:\n",
		"--dest\n" + filepath.Join(deps, "python", "wheels") + "\n",
		"--cache-dir\n" + filepath.Join(deps, "python", "cache") + "\n", "-r\nrequirements.txt\n",
	})
	assertLineEntries(t, "pip env", readObserved(t, project, ".observed-env"), []string{
		"PIP_CACHE_DIR=" + filepath.Join(deps, "python", "cache"),
		"PIP_CONFIG_FILE=" + filepath.Join(deps, "python", "pip.conf"),
	})
}

func TestPrefetchRefusesUntrustedBinary(t *testing.T) {
	work := workWithManifests(t, l0.ToolchainGo)
	deps := resolvedDir(t, t.TempDir())
	empty := resolvedDir(t, t.TempDir())
	adapter := testAdapter(t, empty)
	if _, err := adapter.Prefetch(t.Context(), Request{
		Toolchain: l0.ToolchainGo, WorkDir: work, DepsDir: deps, Timeout: prefetchTestTimeout,
	}); !errors.Is(err, ErrBinaryUnavailable) {
		t.Fatalf("Prefetch missing trusted binary error = %v, want ErrBinaryUnavailable", err)
	}
	writable := resolvedDir(t, t.TempDir())
	path := scriptBinary(t, writable, "go")
	if err := os.Chmod(path, 0o775); err != nil {
		t.Fatal(err)
	}
	if _, err := testAdapter(t, writable).Prefetch(t.Context(), Request{
		Toolchain: l0.ToolchainGo, WorkDir: work, DepsDir: deps, Timeout: prefetchTestTimeout,
	}); !errors.Is(err, ErrBinaryUnavailable) {
		t.Fatalf("Prefetch writable binary error = %v, want ErrBinaryUnavailable", err)
	}
}

func TestPrefetchRefusesManifestEscape(t *testing.T) {
	cases := []struct {
		name      string
		toolchain l0.Toolchain
		file      string
		content   string
		binary    string
	}{
		{
			name: "go mod replace", toolchain: l0.ToolchainGo, file: "go.mod",
			content: "module fixture\n\nreplace example.com/x => ../local\n", binary: "go",
		},
		{
			name: "npm cache redirect", toolchain: l0.ToolchainNode, file: ".npmrc",
			content: "cache=/tmp/escape\n", binary: "npm",
		},
		{
			name: "npm scripts enabled", toolchain: l0.ToolchainNode, file: ".npmrc",
			content: "ignore-scripts=false\n", binary: "npm",
		},
		{
			name: "pyproject vcs url", toolchain: l0.ToolchainPython, file: "pyproject.toml",
			content: "[project]\nname = \"x\"\ndependencies = [\"pkg @ git+https://example.com/p.git\"]\n",
			binary:  "pip",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			trusted := resolvedDir(t, t.TempDir())
			scriptBinary(t, trusted, tc.binary)
			work := resolvedDir(t, t.TempDir())
			writePrefetchFile(t, filepath.Join(work, tc.file), tc.content, 0o644)
			deps := resolvedDir(t, t.TempDir())
			_, err := testAdapter(t, trusted).Prefetch(t.Context(), Request{
				Toolchain: tc.toolchain, WorkDir: work, DepsDir: deps, Timeout: prefetchTestTimeout,
			})
			if !errors.Is(err, ErrManifestEscape) {
				t.Fatalf("Prefetch error = %v, want ErrManifestEscape", err)
			}
			var refusal *l0.RunCommandError
			if !errors.As(err, &refusal) || refusal.Reason != l0.RunCommandReasonManifestEscapeRefused {
				t.Fatalf("Prefetch refusal = %v, want manifest_escape_refused", err)
			}
		})
	}
}

func TestPrefetchRequiresManifest(t *testing.T) {
	cases := []struct {
		toolchain l0.Toolchain
		binary    string
	}{
		{toolchain: l0.ToolchainGo, binary: "go"},
		{toolchain: l0.ToolchainNode, binary: "npm"},
		{toolchain: l0.ToolchainPython, binary: "pip"},
	}
	for _, tc := range cases {
		t.Run(string(tc.toolchain), func(t *testing.T) {
			trusted := resolvedDir(t, t.TempDir())
			scriptBinary(t, trusted, tc.binary)
			work := resolvedDir(t, t.TempDir())
			deps := resolvedDir(t, t.TempDir())
			_, err := testAdapter(t, trusted).Prefetch(t.Context(), Request{
				Toolchain: tc.toolchain, WorkDir: work, DepsDir: deps, Timeout: prefetchTestTimeout,
			})
			if !errors.Is(err, ErrManifestMissing) {
				t.Fatalf("Prefetch error = %v, want ErrManifestMissing", err)
			}
		})
	}
}

func TestPrefetchKeepsDepsWritesInsideRoot(t *testing.T) {
	t.Run("deps symlink refused", testPrefetchDepsSymlinkRefused)
	t.Run("work symlink refused", testPrefetchWorkSymlinkRefused)
	t.Run("cache dir symlink escape refused", testPrefetchCacheSymlinkRefused)
	t.Run("deps regular file refused", testPrefetchDepsFileRefused)
}

func prefetchGoFixture(t *testing.T) (adapter *Adapter, work string) {
	t.Helper()
	trusted := resolvedDir(t, t.TempDir())
	scriptBinary(t, trusted, "go")
	return testAdapter(t, trusted), workWithManifests(t, l0.ToolchainGo)
}

func assertOutsideUnchanged(t *testing.T, outside, label string) {
	t.Helper()
	if entries, readErr := os.ReadDir(outside); readErr != nil || len(entries) != 0 {
		t.Fatalf("%s: entries=%v err=%v", label, entries, readErr)
	}
}

func testPrefetchDepsSymlinkRefused(t *testing.T) {
	adapter, work := prefetchGoFixture(t)
	outside := resolvedDir(t, t.TempDir())
	link := filepath.Join(resolvedDir(t, t.TempDir()), "deps-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	_, err := adapter.Prefetch(t.Context(), Request{
		Toolchain: l0.ToolchainGo, WorkDir: work, DepsDir: link, Timeout: prefetchTestTimeout,
	})
	if !errors.Is(err, ErrRootInvalid) {
		t.Fatalf("Prefetch deps symlink error = %v, want ErrRootInvalid", err)
	}
	assertOutsideUnchanged(t, outside, "outside dir changed")
}

func testPrefetchWorkSymlinkRefused(t *testing.T) {
	adapter, work := prefetchGoFixture(t)
	link := filepath.Join(resolvedDir(t, t.TempDir()), "work-link")
	if err := os.Symlink(work, link); err != nil {
		t.Fatal(err)
	}
	_, err := adapter.Prefetch(t.Context(), Request{
		Toolchain: l0.ToolchainGo, WorkDir: link, DepsDir: resolvedDir(t, t.TempDir()),
		Timeout: prefetchTestTimeout,
	})
	if !errors.Is(err, ErrRootInvalid) {
		t.Fatalf("Prefetch work symlink error = %v, want ErrRootInvalid", err)
	}
}

func testPrefetchCacheSymlinkRefused(t *testing.T) {
	adapter, work := prefetchGoFixture(t)
	deps := resolvedDir(t, t.TempDir())
	outside := resolvedDir(t, t.TempDir())
	if err := os.Symlink(outside, filepath.Join(deps, "go")); err != nil {
		t.Fatal(err)
	}
	_, err := adapter.Prefetch(t.Context(), Request{
		Toolchain: l0.ToolchainGo, WorkDir: work, DepsDir: deps, Timeout: prefetchTestTimeout,
	})
	if !errors.Is(err, ErrRootInvalid) {
		t.Fatalf("Prefetch symlink escape error = %v, want ErrRootInvalid", err)
	}
	assertOutsideUnchanged(t, outside, "symlink escape wrote outside deps")
}

func testPrefetchDepsFileRefused(t *testing.T) {
	adapter, work := prefetchGoFixture(t)
	depsFile := filepath.Join(resolvedDir(t, t.TempDir()), "deps")
	writePrefetchFile(t, depsFile, "not a directory", 0o600)
	_, err := adapter.Prefetch(t.Context(), Request{
		Toolchain: l0.ToolchainGo, WorkDir: work, DepsDir: depsFile, Timeout: prefetchTestTimeout,
	})
	if !errors.Is(err, ErrRootInvalid) {
		t.Fatalf("Prefetch deps file error = %v, want ErrRootInvalid", err)
	}
}
