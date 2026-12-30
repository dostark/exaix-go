//go:build linux

package oci_test

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	commandOfflineModule  = "exaix.invalid/dep"
	commandOfflineVersion = "v1.0.0"
)

func writeOfflineGoModuleProxy(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	versionDir := filepath.Join(root, filepath.FromSlash(commandOfflineModule), "@v")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mod := "module " + commandOfflineModule + "\n\ngo 1.27\n"
	source := "package dep\n\nfunc Add(a, b int) int { return a + b }\n"
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(versionDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(commandOfflineVersion+".mod", mod)
	write(commandOfflineVersion+".info", `{"Version":"`+commandOfflineVersion+`","Time":"2026-01-01T00:00:00Z"}`)
	write("list", commandOfflineVersion+"\n")
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	prefix := commandOfflineModule + "@" + commandOfflineVersion + "/"
	for name, body := range map[string]string{"go.mod": mod, "dep.go": source} {
		entry, err := zw.Create(prefix + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(versionDir, commandOfflineVersion+".zip"), archive.Bytes(), 0o644,
	); err != nil {
		t.Fatal(err)
	}
	return "file://" + filepath.ToSlash(root)
}

func prepareOfflineGoModuleCache(t *testing.T, depsDir, workDir string) {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.WalkDir(depsDir, func(path string, entry fs.DirEntry, err error) error {
			if err == nil {
				if entry.IsDir() {
					_ = os.Chmod(path, 0o700)
				} else {
					_ = os.Chmod(path, 0o600)
				}
			}
			return nil
		})
	})
	proxy := writeOfflineGoModuleProxy(t)
	goDir := filepath.Join(depsDir, "go")
	if err := os.MkdirAll(filepath.Join(goDir, "modcache"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mod := "module example.com/fixture\n\ngo 1.27\n\nrequire " + commandOfflineModule + " " +
		commandOfflineVersion + "\n"
	testSource := "package fixture\n\nimport (\n\t\"testing\"\n\n\t\"exaix.invalid/dep\"\n)\n\n" +
		"func TestAdd(t *testing.T) {\n\tif dep.Add(2, 2) != 4 {\n\t\tt.Fatal(\"bad sum\")\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(workDir, "go.mod"), []byte(mod), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "fixture_test.go"), []byte(testSource), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"TMPDIR=" + t.TempDir(),
		"GOPATH=" + goDir,
		"GOMODCACHE=" + filepath.Join(goDir, "modcache"),
		"GOCACHE=" + t.TempDir(),
		"GOPROXY=" + proxy,
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		"GOWORK=off",
	}
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = workDir
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(workDir, "go.sum")); err != nil {
		t.Fatalf("go.sum missing after tidy: %v", err)
	}
}

func commandContainerHostEnv(t *testing.T, args []string, depsDir, workDir string) []string {
	t.Helper()
	tmp := t.TempDir()
	replace := func(value string) string {
		for prefix, target := range map[string]string{
			"/deps": depsDir,
			"/work": workDir,
			"/tmp":  tmp,
		} {
			if value == prefix {
				return target
			}
			if rest, ok := strings.CutPrefix(value, prefix+"/"); ok {
				return filepath.Join(target, rest)
			}
		}
		return value
	}
	env := []string{"PATH=" + os.Getenv("PATH")}
	for _, value := range flagArgValues(args, "--env") {
		key, raw, ok := strings.Cut(value, "=")
		if !ok {
			continue
		}
		env = append(env, key+"="+replace(raw))
	}
	return env
}

func TestFixRunCommandDependencyBearingGoTestUsesDepsCacheOffline(t *testing.T) {
	workDir := resolvedTempDir(t)
	depsDir := resolvedTempDir(t)
	prepareOfflineGoModuleCache(t, depsDir, workDir)
	spec := newCommandSpec(t)
	spec.WorkRoot, spec.WorkDir = workDir, workDir
	spec.DepsRoot, spec.DepsDir = depsDir, depsDir
	runner, adapter := newCommandRunner(t, nil)
	if _, err := adapter.RunCommand(t.Context(), spec); err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	args := runCall(t, runner).Args
	cmd := exec.CommandContext(t.Context(), "go", "test", "./...")
	cmd.Dir = workDir
	cmd.Env = commandContainerHostEnv(t, args, depsDir, workDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("offline go test with command-container env: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ok") {
		t.Fatalf("offline go test output = %q, want ok", out)
	}
}
