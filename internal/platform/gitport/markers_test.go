package gitport

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
)

// TestMarkerRuleMatchesGit compares CheckBaseMarkers with real Git for each subset of the marker names.
// Each tree also has a directory x with the parts that commondir can point to.
func TestMarkerRuleMatchesGit(t *testing.T) {
	t.Parallel()
	common := map[string]string{"x/config": "[core]\n", "x/objects/k": "k", "x/refs/k": "k"}
	markers := []struct{ path, content string }{
		{"HEAD", "ref: refs/heads/main\n"},
		{"objects/k", "k"},
		{"refs/k", "k"},
		{"config", "[core]\n\trepositoryformatversion = 0\n"},
		{"commondir", "x\n"},
	}
	for subset := range 1 << len(markers) {
		files := maps.Clone(common)
		names := []string{"markers"}
		for index, marker := range markers {
			if subset&(1<<index) != 0 {
				files[marker.path] = marker.content
				names = append(names, marker.path)
			}
		}
		t.Run(strings.Join(names, " "), func(t *testing.T) {
			t.Parallel()
			var tree l0.TreeManifest
			for path := range files {
				tree.Entries = append(tree.Entries, l0.TreeEntry{Path: path, Kind: l0.TreeEntryKindFile})
			}
			refused, opened := l0.CheckBaseMarkers(tree) != nil, gitOpensTopLevel(t, files)
			if refused != opened {
				t.Fatalf("CheckBaseMarkers refuses = %t, Git opens the tree = %t", refused, opened)
			}
		})
	}
}

// gitOpensTopLevel reports whether Git finds a repository at the top level of a tree with files.
func gitOpensTopLevel(t *testing.T, files map[string]string) bool {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(root, "work")
	for path, content := range files {
		writeRepoFile(t, work, path, content, 0o600)
	}
	cmd := exec.CommandContext(t.Context(), hostGitPath(t), "rev-parse", "--absolute-git-dir")
	cmd.Dir = work
	// The ceiling stops the search for a repository above the tree.
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "GIT_")
	}), "GIT_CEILING_DIRECTORIES="+root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"HOME=/dev/null", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if err == nil {
		if found := strings.TrimSpace(stdout.String()); found != work {
			t.Fatalf("Git opened %q, want %q", found, work)
		}
		return true
	}
	if _, exited := errors.AsType[*exec.ExitError](err); !exited ||
		!strings.Contains(stderr.String(), "not a git repository") {
		t.Fatalf("git rev-parse: %v: %s", err, stderr.String())
	}
	return false
}
