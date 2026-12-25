package gitport

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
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
		path string
		want bool
	}{
		{"app.log", true},
		{"important.log", false},
		{"sub/app.log", true},
		{"root-only.txt", true},
		{"sub/root-only.txt", false},
		{"build", false},
		{"build/out.o", true},
		{"temp/a/b.txt", true},
		{"docs/a/b.tmp", true},
		{"src/b.tmp", false},
		{"literal*.txt", true},
		{"literalX.txt", false},
		{"file3.txt", true},
		{"file5.txt", false},
		{"keep.bak", false},
		{"drop.bak", true},
		{"docs/local.txt", true},
		{"local.txt", false},
		{"docs/note.tmp", true},
		{"note.tmp", false},
		{"docs/keep.log", false},
		{"docs/other.log", true},
		{"#notes.txt", true},
		{"!bang.txt", true},
		{"src/main.go", false},
	}
	t.Run("case-sensitive match", func(t *testing.T) {
		t.Parallel()
		checkIgnoreMatchesCase(t)
	})
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			ignored, err := checkIgnored(t, files, l0.IgnoreQuery{Path: tc.path})
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if _, got := ignored[tc.path]; got != tc.want {
				t.Errorf("ignored(%q) = %t, want %t", tc.path, got, tc.want)
			}
		})
	}
}

// ignoreCaseRunner sets core.ignorecase in the scratch repository after each git init.
type ignoreCaseRunner struct{ *hostexec.Runner }

func (r ignoreCaseRunner) Run(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
	raw, err := r.Runner.Run(ctx, req)
	if err != nil || raw.ExitCode != 0 || !slices.Contains(req.Args, "init") {
		return raw, err
	}
	setCase := req
	setCase.Args = []string{"-C", req.Cwd, "config", "core.ignorecase", "true"}
	return r.Runner.Run(ctx, setCase)
}

func checkIgnoreMatchesCase(t *testing.T) {
	t.Helper()
	checker := &IgnoreChecker{runner: ignoreCaseRunner{hostGitRunner(t)}}
	ignored, err := checker.Check(t.Context(), []l0.TreeEntry{ignoreFile(".gitignore", "*.log\n")},
		[]l0.IgnoreQuery{{Path: "a.log"}, {Path: "A.LOG"}})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if want := map[string]struct{}{"a.log": {}}; !maps.Equal(ignored, want) {
		t.Errorf("ignored = %v, want %v", ignored, want)
	}
}

func TestIgnoreCheckerIgnoredAncestors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		path  string
		want  bool
	}{
		{
			"file negation under ignored parent",
			map[string]string{".gitignore": "build/\n!build/keep.txt\n"},
			"build/keep.txt", true,
		},
		{
			"nested gitignore negation under ignored parent",
			map[string]string{".gitignore": "build/\n", "build/.gitignore": "!keep.txt\n"},
			"build/keep.txt", true,
		},
		{
			"reinclude after unignoring parent",
			map[string]string{".gitignore": "build/\n!build/\n!build/keep.txt\n"},
			"build/keep.txt", false,
		},
		{
			"trailing double star directory pattern",
			map[string]string{".gitignore": "a/**/\n"},
			"a/dir/file", true,
		},
		{
			"trailing double star ignores only directories",
			map[string]string{".gitignore": "a/**/\n"},
			"a/file", false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ignored, err := checkIgnored(t, tc.files, l0.IgnoreQuery{Path: tc.path})
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if _, got := ignored[tc.path]; got != tc.want {
				t.Errorf("ignored(%q) = %t, want %t", tc.path, got, tc.want)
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

// colonPaths are legal file names that Git reads as pathspec magic when they start the input.
func colonPaths() []string {
	return []string{
		":dist/evil.sh", ":secret.txt", ":/secret.txt", "::secret.txt", ":(top)secret.txt",
		":!secret.txt", ":^secret.txt", ":(bad)secret.txt", ":(glob)*.txt", ":(exclude)secret.txt", ":",
	}
}

func TestFixIgnoreCheckerReadsColonPathsLiterally(t *testing.T) {
	t.Parallel()
	for _, path := range colonPaths() {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			ignored, err := checkIgnored(t, map[string]string{".gitignore": "/dist/\n/secret.txt\n"},
				l0.IgnoreQuery{Path: path}, l0.IgnoreQuery{Path: "secret.txt"})
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if _, got := ignored["secret.txt"]; !got || len(ignored) != 1 {
				t.Errorf("ignored = %v, want only secret.txt", ignored)
			}
		})
	}
}

func TestFixIgnoreCheckerMatchesLiteralColonPatterns(t *testing.T) {
	t.Parallel()
	files := map[string]string{".gitignore": ":name\n/:(top)x\n:dir/\n"}
	ignored, err := checkIgnored(t, files, l0.IgnoreQuery{Path: ":name"}, l0.IgnoreQuery{Path: "sub/:name"},
		l0.IgnoreQuery{Path: ":(top)x"}, l0.IgnoreQuery{Path: ":dir/x"},
		l0.IgnoreQuery{Path: "name"}, l0.IgnoreQuery{Path: "x"})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	want := map[string]struct{}{":name": {}, "sub/:name": {}, ":(top)x": {}, ":dir/x": {}}
	if !maps.Equal(ignored, want) {
		t.Errorf("ignored = %v, want %v", ignored, want)
	}
}

func blobEntry(t *testing.T, path, content string) l0.TreeEntry {
	t.Helper()
	oid, err := l0.BlobOID(l0.GitObjectFormatSHA1, []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	entry := l0.TreeEntry{
		Path: path, Mode: 0o100644, Kind: l0.TreeEntryKindFile, GitOID: oid,
		Size: int64(len(content)), SHA256: digestOf([]byte(content)),
	}
	if path == ignoreFileName {
		entry.Content = []byte(content)
	}
	return entry
}

// filterNewPaths runs the real ignore check over new files in a tree that tracks one .gitignore file.
func filterNewPaths(t *testing.T, rules string, paths ...string) (kept []l0.TreeChange, dropped []string) {
	t.Helper()
	tracked := blobEntry(t, ignoreFileName, rules)
	base := l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1, Entries: []l0.TreeEntry{tracked}}
	after := l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1, Entries: []l0.TreeEntry{tracked}}
	for _, path := range paths {
		after.Entries = append(after.Entries, blobEntry(t, path, "x"))
	}
	changes, err := l0.DiffTrees(base, after)
	if err != nil {
		t.Fatalf("DiffTrees: %v", err)
	}
	checker, err := NewIgnoreChecker(hostGitRunner(t))
	if err != nil {
		t.Fatalf("NewIgnoreChecker: %v", err)
	}
	kept, dropped, err = l0.FilterIgnoredNew(t.Context(), base, after, changes, checker.Check)
	if err != nil {
		t.Fatalf("FilterIgnoredNew: %v", err)
	}
	return kept, dropped
}

func TestFixColonPathsStayInStepScope(t *testing.T) {
	t.Parallel()
	for name, colon := range map[string][]string{
		"valid magic":   {":/secret.txt", ":dist/evil.sh", ":secret.txt"},
		"invalid magic": {":!x", ":(bad)x"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			kept, dropped := filterNewPaths(t, "/dist/\n/secret.txt\n", append(slices.Clone(colon), "secret.txt")...)
			if !slices.Equal(dropped, []string{"secret.txt"}) {
				t.Errorf("dropped = %v, want only secret.txt", dropped)
			}
			outside := make([]string, 0, len(kept))
			for _, change := range l0.CheckStepScope(l0.StepScope{}, kept).Outside {
				outside = append(outside, change.Path)
			}
			if !slices.Equal(outside, colon) {
				t.Errorf("outside = %v, want %v", outside, colon)
			}
		})
	}
}

func TestFixIgnoreCheckerAcceptsOverOneMiBOfIgnoredPaths(t *testing.T) {
	t.Parallel()
	const count = 20_000
	pad := strings.Repeat("p", 60)
	queries := make([]l0.IgnoreQuery, 0, count)
	total := 0
	for i := range count {
		path := fmt.Sprintf("node_modules/%s/%05d.js", pad, i)
		total += len(path) + 1
		queries = append(queries, l0.IgnoreQuery{Path: path})
	}
	if total <= l1.MaxProcessOutputBytes {
		t.Fatalf("query bytes = %d, want over %d", total, l1.MaxProcessOutputBytes)
	}
	ignored, err := checkIgnored(t, map[string]string{".gitignore": "node_modules/\n"}, queries...)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if len(ignored) != count {
		t.Errorf("ignored paths = %d, want %d", len(ignored), count)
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
