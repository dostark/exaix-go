package gitport

import (
	"context"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
)

func ignoreFile(path, content string) l0.TreeEntry {
	return l0.TreeEntry{Path: path, Kind: l0.TreeEntryKindFile, Content: []byte(content)}
}

func checkIgnored(
	t *testing.T, files map[string]string, queries ...l0.IgnoreQuery,
) (map[string]struct{}, error) {
	t.Helper()
	checker, err := NewIgnoreChecker(hostGitRunner(t))
	if err != nil {
		t.Fatalf("NewIgnoreChecker: %v", err)
	}
	entries := make([]l0.TreeEntry, 0, len(files))
	for path, content := range files {
		entries = append(entries, ignoreFile(path, content))
	}
	return checker.Check(t.Context(), entries, queries)
}

func TestIgnoreCheckerFollowsGitSemantics(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		".gitignore": "# comment\n*.log\n!important.log\n/root-only.txt\nbuild/\ntemp/**\n" +
			"docs/**/*.tmp\nliteral\\*.txt\nfile[0-9].txt\n!file5.txt\n*.bak\n!keep.bak\n" +
			"\\#notes.txt\n\\!bang.txt\n",
		"docs/.gitignore": "/local.txt\n*.tmp\n!keep.log\n",
	}
	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"app.log", false, true},
		{"important.log", false, false},
		{"sub/app.log", false, true},
		{"root-only.txt", false, true},
		{"sub/root-only.txt", false, false},
		{"build", true, true},
		{"build", false, false},
		{"build/out.o", false, true},
		{"temp/a/b.txt", false, true},
		{"docs/a/b.tmp", false, true},
		{"src/b.tmp", false, false},
		{"literal*.txt", false, true},
		{"literalX.txt", false, false},
		{"file3.txt", false, true},
		{"file5.txt", false, false},
		{"keep.bak", false, false},
		{"drop.bak", false, true},
		{"docs/local.txt", false, true},
		{"local.txt", false, false},
		{"docs/note.tmp", false, true},
		{"note.tmp", false, false},
		{"docs/keep.log", false, false},
		{"docs/other.log", false, true},
		{"#notes.txt", false, true},
		{"!bang.txt", false, true},
		{"src/main.go", false, false},
	}
	// build is queried once as a directory and once as a file, so run each case on its own.
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			ignored, err := checkIgnored(t, files, l0.IgnoreQuery{Path: tc.path, IsDir: tc.isDir})
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if _, got := ignored[tc.path]; got != tc.want {
				t.Errorf("ignored(%q, dir=%t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
			}
		})
	}
}

func TestIgnoreCheckerIgnoredAncestors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		path  string
		isDir bool
		want  bool
	}{
		{
			"file negation under ignored parent",
			map[string]string{".gitignore": "build/\n!build/keep.txt\n"},
			"build/keep.txt", false, true,
		},
		{
			"parent directory stays ignored",
			map[string]string{".gitignore": "build/\n!build/keep.txt\n"},
			"build", true, true,
		},
		{
			"nested gitignore negation under ignored parent",
			map[string]string{".gitignore": "build/\n", "build/.gitignore": "!keep.txt\n"},
			"build/keep.txt", false, true,
		},
		{
			"reinclude after unignoring parent",
			map[string]string{".gitignore": "build/\n!build/\n!build/keep.txt\n"},
			"build/keep.txt", false, false,
		},
		{
			"trailing double star directory pattern",
			map[string]string{".gitignore": "a/**/\n"},
			"a/dir/file", false, true,
		},
		{
			"trailing double star ignores only directories",
			map[string]string{".gitignore": "a/**/\n"},
			"a/file", false, false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ignored, err := checkIgnored(t, tc.files, l0.IgnoreQuery{Path: tc.path, IsDir: tc.isDir})
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if _, got := ignored[tc.path]; got != tc.want {
				t.Errorf("ignored(%q, dir=%t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
			}
		})
	}
}

func TestIgnoreCheckerWildcardBranches(t *testing.T) {
	t.Parallel()
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"file?.txt", "file1.txt", true},
		{"file?.txt", "file12.txt", false},
		{"**/cache", "a/cache/entry", true},
		{"**/cache", "a/cache2", false},
		{"file[!0-9].txt", "filea.txt", true},
		{"file[^0-9].txt", "file5.txt", false},
		{"/a[.-0]b", "a/b", false},
		{"/a[.-0]b", "a.b", true},
		{"file[[:digit:]].txt", "file5.txt", true},
		{"[a--]", "-", false},
		{"x[a/]y", "x/y", false},
	}
	for _, tc := range cases {
		t.Run(tc.pattern+" "+tc.path, func(t *testing.T) {
			t.Parallel()
			ignored, err := checkIgnored(t, map[string]string{".gitignore": tc.pattern + "\n"},
				l0.IgnoreQuery{Path: tc.path})
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if _, got := ignored[tc.path]; got != tc.want {
				t.Errorf("pattern %q ignored(%q) = %t, want %t", tc.pattern, tc.path, got, tc.want)
			}
		})
	}
}

func TestIgnoreCheckerAnswersManyPathsInOneCall(t *testing.T) {
	t.Parallel()
	queries := make([]l0.IgnoreQuery, 0, 300)
	for i := range 100 {
		suffix := strings.Repeat("x", i%7)
		queries = append(queries,
			l0.IgnoreQuery{Path: "src/file" + suffix + ".go"},
			l0.IgnoreQuery{Path: "-dash/" + suffix + ".tmp"},
			l0.IgnoreQuery{Path: "dir with space/new\nline" + suffix + ".tmp"},
		)
	}
	ignored, err := checkIgnored(t, map[string]string{".gitignore": "*.tmp\n"}, queries...)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	for _, query := range queries {
		_, got := ignored[query.Path]
		if want := strings.HasSuffix(query.Path, ".tmp"); got != want {
			t.Fatalf("ignored(%q) = %t, want %t", query.Path, got, want)
		}
	}
}

func TestIgnoreCheckerRefusesBadInput(t *testing.T) {
	t.Parallel()
	if _, err := NewIgnoreChecker(nil); err == nil {
		t.Error("NewIgnoreChecker accepted a nil runner")
	}
	for _, path := range []string{"../.gitignore", "/abs/.gitignore", ".git/.gitignore", "a/../.gitignore"} {
		if _, err := checkIgnored(t, map[string]string{path: "*.log\n"}, l0.IgnoreQuery{Path: "a.log"}); err == nil {
			t.Errorf("Check accepted the ignore file path %q", path)
		}
	}
}

func TestIgnoreCheckerStopsOnCanceledContext(t *testing.T) {
	t.Parallel()
	checker, err := NewIgnoreChecker(hostGitRunner(t))
	if err != nil {
		t.Fatalf("NewIgnoreChecker: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ignored, err := checker.Check(ctx, []l0.TreeEntry{ignoreFile(".gitignore", "*.log\n")},
		[]l0.IgnoreQuery{{Path: "a.log"}})
	if err == nil || ignored != nil {
		t.Errorf("Check on a canceled context = %v, %v, want an error and no result", ignored, err)
	}
}
