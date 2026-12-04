//go:build linux

package platform_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/dostark/exaix-go/internal/platform"
)

func openSkillFixture(t *testing.T) *platform.SkillSource {
	t.Helper()
	dir := t.TempDir()
	outside := t.TempDir()
	writeTree(t, dir, map[string]string{
		"code-review/SKILL.md":   "---\nname: code-review\n---\n",
		"code-review/exaix.yaml": "triggers: {}\n",
		"code-review/notes.txt":  "x",
		"linked-file/exaix.yaml": "triggers: {}\n",
		"fifo-skill/exaix.yaml":  "triggers: {}\n",
		"Bad_Name/SKILL.md":      "x",
		"README.md":              "docs",
	})
	writeTree(t, outside, map[string]string{"escape/SKILL.md": "secret"})
	if err := os.Symlink(filepath.Join(outside, "escape"), filepath.Join(dir, "linked-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "escape", "SKILL.md"),
		filepath.Join(dir, "linked-file", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo-skill", "SKILL.md"), 0o600); err != nil {
		t.Fatal(err)
	}
	source, err := platform.OpenSkillSource(dir, "tenant-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	return source
}

func assertSkillListAndReads(t *testing.T, source *platform.SkillSource) {
	t.Helper()
	names, err := source.ListSkills(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"code-review", "fifo-skill", "linked-file"}; !slices.Equal(names, want) {
		t.Fatalf("skills = %q, want %q: valid directory names only, without links", names, want)
	}
	sidecar, err := source.ReadSkillFile(t.Context(), "code-review", platform.SkillSidecarFileName)
	if err != nil || !bytes.Equal(sidecar, []byte("triggers: {}\n")) {
		t.Fatalf("exaix.yaml = %q, %v", sidecar, err)
	}
	skill, err := source.ReadSkillFile(t.Context(), "code-review", platform.SkillFileName)
	if err != nil || !bytes.HasPrefix(skill, []byte("---\nname: code-review")) {
		t.Fatalf("SKILL.md = %q, %v", skill, err)
	}
}

func TestSkillSourceRefusesLinksAndBadNames(t *testing.T) {
	source := openSkillFixture(t)
	assertSkillListAndReads(t, source)

	refused := map[string]struct {
		name, file string
		kind       platform.FileReadKind
	}{
		"linked folder": {"linked-dir", platform.SkillFileName, platform.FileReadSymlink},
		"linked file":   {"linked-file", platform.SkillFileName, platform.FileReadSymlink},
		"fifo":          {"fifo-skill", platform.SkillFileName, platform.FileReadNotRegular},
		"traversal":     {"../x", platform.SkillFileName, platform.FileReadInvalidName},
		"invalid name":  {"Bad_Name", platform.SkillFileName, platform.FileReadInvalidName},
		"empty name":    {"", platform.SkillFileName, platform.FileReadInvalidName},
		"other file":    {"code-review", "notes.txt", platform.FileReadInvalidName},
		"nested file":   {"code-review", "sub/SKILL.md", platform.FileReadInvalidName},
		"missing skill": {"absent", platform.SkillFileName, platform.FileReadMissing},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			data, err := source.ReadSkillFile(t.Context(), tc.name, tc.file)
			readErr, ok := errors.AsType[*platform.FileReadError](err)
			if !ok || readErr.Kind != tc.kind || data != nil {
				t.Fatalf("read = %q, %v, want kind %q and no data", data, err, tc.kind)
			}
		})
	}
}
