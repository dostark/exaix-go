package platform_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/platform"
)

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentsSourceReadsAndListsBlueprintFiles(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"code-reviewer.md": "reviewer", "default.md": "default", "README.md": "docs", "notes.txt": "x",
	})
	if err := os.Mkdir(filepath.Join(dir, "nested.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "default.md"), filepath.Join(dir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	source, err := platform.OpenAgentsSource(dir, "tenant-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	got, err := source.ReadBlueprint(t.Context(), "code-reviewer")
	if err != nil || !bytes.Equal(got, []byte("reviewer")) {
		t.Fatalf("read = %q, %v, want the file bytes", got, err)
	}
	roles, err := source.ListBlueprints(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"README", "code-reviewer", "default"}
	if !slices.Equal(roles, want) {
		t.Errorf("roles = %v, want %v: only regular .md files, sorted, without links or directories", roles, want)
	}
}

func TestAgentsSourceRejectsHostileRoleNamesAndFiles(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeTree(t, filepath.Dir(outside), map[string]string{"outside.md": "secret"})
	writeTree(t, dir, map[string]string{"real.md": "ok"})
	if err := os.Symlink(outside, filepath.Join(dir, "escape.md")); err != nil {
		t.Fatal(err)
	}
	source, err := platform.OpenAgentsSource(dir, "t", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	tests := map[string]struct {
		role string
		kind platform.FileReadKind
	}{
		"parent traversal": {"../outside", platform.FileReadInvalidName},
		"nested role":      {"sub/real", platform.FileReadInvalidName},
		"empty role":       {"", platform.FileReadInvalidName},
		"absolute role":    {outside, platform.FileReadInvalidName},
		"symlink escape":   {"escape", platform.FileReadSymlink},
		"missing":          {"absent", platform.FileReadMissing},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := source.ReadBlueprint(t.Context(), tt.role)
			readErr, ok := errors.AsType[*platform.FileReadError](err)
			if !ok || readErr.Kind != tt.kind || got != nil {
				t.Fatalf("read = %q, %v, want kind %q and no data", got, err, tt.kind)
			}
		})
	}
	if _, err := source.ReadBlueprint(t.Context(), "absent"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing blueprint must satisfy fs.ErrNotExist: %v", err)
	}
}

func TestAgentsSourceScopeKeyBindsTenantRootAndGeneration(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(first, alias); err != nil {
		t.Fatal(err)
	}
	open := func(dir, tenant string, generation uint64) string {
		t.Helper()
		source, err := platform.OpenAgentsSource(dir, tenant, generation)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = source.Close() })
		return source.ScopeKey()
	}
	base := open(first, "a", 1)
	if open(alias, "a", 1) != base {
		t.Error("a symlinked path to the same directory must give the same key")
	}
	for name, other := range map[string]string{
		"another directory":  open(second, "a", 1),
		"another tenant":     open(first, "b", 1),
		"another generation": open(first, "a", 2),
	} {
		if other == base {
			t.Errorf("%s gave the same scope key", name)
		}
	}
}

func TestAgentsSourceRejectsOversizedDirectory(t *testing.T) {
	dir := t.TempDir()
	for idx := range platform.MaxListEntries + 1 {
		leaf := "agent-" + string(rune('a'+idx%26)) + "-" +
			string(rune('a'+(idx/26)%26)) + "-" + string(rune('a'+(idx/676)%26)) + ".md"
		name := filepath.Join(dir, leaf)
		if err := os.WriteFile(name, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	source, err := platform.OpenAgentsSource(dir, "tenant-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	if _, err := source.ListBlueprints(t.Context()); !errors.Is(err, platform.ErrListTooLarge) {
		t.Fatalf("ListBlueprints() error = %v; want %v", err, platform.ErrListTooLarge)
	}
}
