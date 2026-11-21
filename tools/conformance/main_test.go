package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAcceptance(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"absent", "## Other\n\n- ignored\n", ""},
		{"dash", "## Acceptance\n\n- one\n- two\n", "one\ntwo"},
		{"star", "## Success Criteria\n\n* one\n* two\n", "one\ntwo"},
		{"next", "## Acceptance\n\n- one\n\n## Next\n\n- ignored\n", "one"},
	}
	for _, item := range cases {
		got := strings.Join(ParseAcceptance(item.content), "\n")
		if got != item.want {
			t.Fatalf("%s: got %q want %q", item.name, got, item.want)
		}
	}
}

func TestReplayCommittedSuite(t *testing.T) {
	loaded, err := LoadSuite(filepath.Join(repoRoot(t), "testdata", "conformance", "acceptance-bullets"))
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Cases) != 4 {
		t.Fatalf("got %d cases", len(loaded.Cases))
	}
	if err := Replay(loaded); err != nil {
		t.Fatal(err)
	}
}

func TestTamperingIsRejected(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, directory string)
	}{
		{"changed byte", func(t *testing.T, directory string) {
			t.Helper()
			write(t, filepath.Join(casesDir(t, directory), "dash-bullets.json"), "{}\n")
		}},
		{"wrong revision", func(t *testing.T, directory string) {
			t.Helper()
			rewriteManifest(t, directory, func(manifest map[string]any) {
				t.Helper()
				object(t, manifest["reference"])["parent"] = strings.Repeat("0", 40)
			})
		}},
		{"duplicate case", func(t *testing.T, directory string) {
			t.Helper()
			rewriteManifest(t, directory, func(manifest map[string]any) {
				t.Helper()
				cases := list(t, manifest["cases"])
				manifest["cases"] = append(cases, cases[0])
			})
		}},
		{"missing case", func(t *testing.T, directory string) {
			t.Helper()
			_ = os.Remove(filepath.Join(casesDir(t, directory), "star-bullets.json"))
		}},
		{"unexpected file", func(t *testing.T, directory string) {
			t.Helper()
			write(t, filepath.Join(casesDir(t, directory), "extra.json"), "{}\n")
		}},
		{"escaping path", func(t *testing.T, directory string) {
			t.Helper()
			rewriteManifest(t, directory, func(manifest map[string]any) {
				t.Helper()
				object(t, list(t, manifest["cases"])[0])["file"] = "../escape.json"
			})
		}},
		{"symlink", func(t *testing.T, directory string) {
			t.Helper()
			path := filepath.Join(casesDir(t, directory), "star-bullets.json")
			_ = os.Remove(path)
			if err := os.Symlink("dash-bullets.json", path); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			directory := copySuite(t)
			item.mutate(t, directory)
			if _, err := LoadSuite(directory); err == nil {
				t.Fatal("tampered suite accepted")
			}
		})
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func copySuite(t *testing.T) string {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "acceptance-bullets")
	// #nosec G204 -- The test copies its own fixture with fixed arguments.
	source := filepath.Join(repoRoot(t), "testdata", "conformance", "acceptance-bullets")
	command := exec.CommandContext(context.Background(), "cp", "-a", source, dest)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("copy: %v: %s", err, output)
	}
	return dest
}

func generation(t *testing.T, directory string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, "suite.json"))
	if err != nil {
		t.Fatal(err)
	}
	var selection suiteSelection
	if err := json.Unmarshal(data, &selection); err != nil {
		t.Fatal(err)
	}
	return selection.Generation
}

func rewriteManifest(t *testing.T, directory string, mutate func(map[string]any)) {
	t.Helper()
	gen := generation(t, directory)
	path := filepath.Join(directory, "generations", gen, "manifest.json")
	// #nosec G304 -- The test reads its own fixture.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err = json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	mutate(manifest)
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	content := string(body) + "\n"
	write(t, path, content)
	digest := sha256.Sum256([]byte(content))
	selection := map[string]any{
		"schema_version":    1,
		"suite":             "acceptance-bullets",
		"generation":        hex.EncodeToString(digest[:]),
		"generator_version": "1",
	}
	bytes, err := json.Marshal(selection)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(directory, "suite.json"), string(bytes)+"\n")
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func casesDir(t *testing.T, directory string) string {
	t.Helper()
	return filepath.Join(directory, "generations", generation(t, directory), "cases")
}

func object(t *testing.T, value any) map[string]any {
	t.Helper()
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected an object, got %T", value)
	}
	return result
}

func list(t *testing.T, value any) []any {
	t.Helper()
	result, ok := value.([]any)
	if !ok {
		t.Fatalf("expected a list, got %T", value)
	}
	return result
}
