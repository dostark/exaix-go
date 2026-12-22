package l0

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func testIgnoreEntry(t *testing.T, path, content string) TreeEntry {
	t.Helper()
	return testGitIgnoreEntry(t, path, []byte(content))
}

func testIgnoreMatcher(t *testing.T, files map[string]string) *GitIgnoreMatcher {
	t.Helper()
	entries := make([]TreeEntry, 0, len(files))
	for path, content := range files {
		entries = append(entries, testIgnoreEntry(t, path, content))
	}
	matcher, err := NewGitIgnoreMatcher(testManifest(GitObjectFormatSHA1, entries...))
	if err != nil {
		t.Fatalf("NewGitIgnoreMatcher: %v", err)
	}
	return matcher
}

func TestGitIgnoreSemantics(t *testing.T) {
	t.Parallel()
	base := testManifest(
		GitObjectFormatSHA1,
		testIgnoreEntry(t, ".gitignore", `# comment
*.log
!important.log
/root-only.txt
build/
temp/**
docs/**/*.tmp
literal\*.txt
file[0-9].txt
!file5.txt
*.bak
!keep.bak
\#notes.txt
\!bang.txt
`),
		testIgnoreEntry(t, "docs/.gitignore", "/local.txt\n*.tmp\n!keep.log\n"),
	)
	matcher, err := NewGitIgnoreMatcher(base)
	if err != nil {
		t.Fatalf("NewGitIgnoreMatcher: %v", err)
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
		{"docs/b.tmp", false, true},
		{"src/b.tmp", false, false},
		{"literal*.txt", false, true},
		{"literalX.txt", false, false},
		{"file3.txt", false, true},
		{"file5.txt", false, false},
		{"filex.txt", false, false},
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
		{"comment", false, false},
		{"# comment", false, false},
		{"src/main.go", false, false},
	}
	for _, tc := range cases {
		if got := matcher.Match(tc.path, tc.isDir); got != tc.want {
			t.Errorf("Match(%q, %t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
		}
	}
	invalid := testGitIgnoreEntry(t, ".gitignore", []byte{0xff})
	if _, err := NewGitIgnoreMatcher(testManifest(GitObjectFormatSHA1, invalid)); err == nil {
		t.Error("NewGitIgnoreMatcher accepted invalid UTF-8 content")
	}
}

func TestGitIgnoreIgnoredAncestorSemantics(t *testing.T) {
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
			"nested negation under ignored parent",
			map[string]string{
				".gitignore":       "build/\n!build/sub/keep.txt\n",
				"build/.gitignore": "!keep.txt\n",
			},
			"build/sub/keep.txt", false, true,
		},
		{
			"nested gitignore negation under ignored parent",
			map[string]string{
				".gitignore":       "build/\n",
				"build/.gitignore": "!keep.txt\n",
			},
			"build/keep.txt", false, true,
		},
		{
			"reinclude after unignoring parent",
			map[string]string{".gitignore": "build/\n!build/\n!build/keep.txt\n"},
			"build/keep.txt", false, false,
		},
		{
			"other file after unignoring parent",
			map[string]string{".gitignore": "build/\n!build/\n!build/keep.txt\n"},
			"build/other.txt", false, false,
		},
		{
			"trailing double star directory pattern",
			map[string]string{".gitignore": "a/**/\n"},
			"a/dir/file", false, true,
		},
		{
			"trailing double star matches directory",
			map[string]string{".gitignore": "a/**/\n"},
			"a/dir", true, true,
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
			matcher := testIgnoreMatcher(t, tc.files)
			if got := matcher.Match(tc.path, tc.isDir); got != tc.want {
				t.Errorf("Match(%q, %t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
			}
		})
	}
}

func TestGitIgnoreWildcardBranches(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		pattern string
		path    string
		isDir   bool
		want    bool
	}{
		{"question mark matches one character", "file?.txt", "file1.txt", false, true},
		{"question mark does not match two", "file?.txt", "file12.txt", false, false},
		{"leading double star root", "**/cache", "cache", false, true},
		{"leading double star nested", "**/cache", "a/b/cache", false, true},
		{"leading double star prefix", "**/cache", "a/cache/entry", false, true},
		{"leading double star miss", "**/cache", "a/cache2", false, false},
		{"bang negated class match", "file[!0-9].txt", "filea.txt", false, true},
		{"bang negated class miss", "file[!0-9].txt", "file5.txt", false, false},
		{"caret negated class match", "file[^0-9].txt", "filea.txt", false, true},
		{"caret negated class miss", "file[^0-9].txt", "file5.txt", false, false},
		{"malformed class literal", "literal[abc.txt", "literal[abc.txt", false, true},
		{"malformed class no wildcard", "literal[abc.txt", "literala.txt", false, false},
		{"range excludes slash literal", "/a[.-0]b", "a/b", false, false},
		{"range matches dot", "/a[.-0]b", "a.b", false, true},
		{"range matches zero", "/a[.-0]b", "a0b", false, true},
		{"range rejects hyphen", "/a[.-0]b", "a-b", false, false},
		{"posix digit class matches digit", "file[[:digit:]].txt", "file5.txt", false, true},
		{"posix digit class rejects letter", "file[[:digit:]].txt", "filex.txt", false, false},
		{"trailing hyphen range matches prefix", "[a--]", "a", false, true},
		{"trailing hyphen range rejects hyphen", "[a--]", "-", false, false},
		{"trailing hyphen range rejects other", "[a--]", "b", false, false},
		{"positive class matches listed letter", "x[a/]y", "xay", false, true},
		{"positive class excludes slash", "x[a/]y", "x/y", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			matcher := testIgnoreMatcher(t, map[string]string{".gitignore": tc.pattern + "\n"})
			if got := matcher.Match(tc.path, tc.isDir); got != tc.want {
				t.Errorf("Match(%q, %t) = %t, want %t", tc.path, tc.isDir, got, tc.want)
			}
		})
	}
}

func TestGitIgnoreBounds(t *testing.T) {
	t.Parallel()
	filesMatcher := func(t *testing.T, files map[string]string) (*GitIgnoreMatcher, error) {
		t.Helper()
		entries := make([]TreeEntry, 0, len(files))
		for path, content := range files {
			entries = append(entries, testIgnoreEntry(t, path, content))
		}
		return NewGitIgnoreMatcher(testManifest(GitObjectFormatSHA1, entries...))
	}
	accepted := []struct {
		name  string
		files map[string]string
	}{
		{"4096 comment lines", map[string]string{".gitignore": strings.Repeat("#\n", 4096)}},
		{"4096 patterns", map[string]string{".gitignore": strings.Repeat("*.tmp\n", 4096)}},
		{"10000 total patterns", map[string]string{
			".gitignore":   strings.Repeat("*.tmp\n", 4096),
			"a/.gitignore": strings.Repeat("*.tmp\n", 4096),
			"b/.gitignore": strings.Repeat("*.tmp\n", 10000-4096-4096),
		}},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := filesMatcher(t, tc.files); err != nil {
				t.Errorf("within-bound ignore input refused: %v", err)
			}
		})
	}
	refused := []struct {
		name  string
		files map[string]string
	}{
		{"4097 comment lines", map[string]string{".gitignore": strings.Repeat("#\n", 4097)}},
		{"4097 patterns", map[string]string{".gitignore": strings.Repeat("*.tmp\n", 4097)}},
		{"10001 total patterns", map[string]string{
			".gitignore":   strings.Repeat("*.tmp\n", 4096),
			"a/.gitignore": strings.Repeat("*.tmp\n", 4096),
			"b/.gitignore": strings.Repeat("*.tmp\n", 10001-4096-4096),
		}},
		{"content over 256 KiB", map[string]string{
			".gitignore": strings.Repeat("a", (256<<10)+1),
		}},
		{"invalid UTF-8", map[string]string{".gitignore": string([]byte{0xff})}},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := filesMatcher(t, tc.files); err == nil {
				t.Error("over-bound ignore input accepted")
			}
		})
	}
}

func TestGitIgnoreTotalBytesCap(t *testing.T) {
	t.Parallel()
	perFile := strings.Repeat("#", 256<<10)
	manifest := func(over bool) TreeManifest {
		t.Helper()
		files := map[string]string{
			".gitignore":   perFile,
			"a/.gitignore": perFile,
			"b/.gitignore": perFile,
			"c/.gitignore": perFile,
		}
		if over {
			files["d/.gitignore"] = "#"
		}
		entries := make([]TreeEntry, 0, len(files))
		for path, content := range files {
			entries = append(entries, testIgnoreEntry(t, path, content))
		}
		return testManifest(GitObjectFormatSHA1, entries...)
	}
	atCap := manifest(false)
	if _, err := TreeObjectOID(atCap); err != nil {
		t.Errorf("manifest with 1 MiB total .gitignore bytes refused: %v", err)
	}
	if _, err := NewGitIgnoreMatcher(atCap); err != nil {
		t.Errorf("NewGitIgnoreMatcher with 1 MiB total .gitignore bytes refused: %v", err)
	}
	overCap := manifest(true)
	if _, err := TreeObjectOID(overCap); err == nil {
		t.Error("manifest with .gitignore bytes over 1 MiB accepted")
	}
	if _, err := NewGitIgnoreMatcher(overCap); err == nil {
		t.Error("NewGitIgnoreMatcher accepted .gitignore bytes over 1 MiB")
	}
}

func TestGitIgnoreMatchWorstCasePerformance(t *testing.T) {
	t.Parallel()
	files := make(map[string]string)
	root := strings.Builder{}
	for i := range 100 {
		fmt.Fprintf(&root, "*.root%d\n", i)
	}
	files[".gitignore"] = root.String()
	for dir := range 100 {
		content := strings.Builder{}
		for i := range 99 {
			fmt.Fprintf(&content, "*.tmp%d\n", i)
		}
		files[fmt.Sprintf("d%03d/.gitignore", dir)] = content.String()
	}
	matcher := testIgnoreMatcher(t, files)
	pathPrefix := "shared/" + strings.Repeat("s/", 62)
	paths := make([]string, 200)
	for i := range paths {
		paths[i] = fmt.Sprintf("%sleaf%03d.txt", pathPrefix, i)
	}
	start := time.Now()
	for _, path := range paths {
		if matcher.Match(path, false) {
			t.Fatalf("Match(%q, false) = true, want false", path)
		}
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("worst-case ignore matching took %v, want at most 1s", elapsed)
	}
}

func TestFilterIgnoredNewDropsOnlyUntracked(t *testing.T) {
	t.Parallel()
	rootIgnore := "*.log\nbuild/\n"
	base := testManifest(
		GitObjectFormatSHA1,
		testIgnoreEntry(t, ".gitignore", rootIgnore),
		testFileEntry(t, GitObjectFormatSHA1, "app.log", 0o100644, "tracked\n"),
		testFileEntry(t, GitObjectFormatSHA1, "keep.go", 0o100644, "package main\n"),
	)
	after := testManifest(
		GitObjectFormatSHA1,
		testIgnoreEntry(t, ".gitignore", rootIgnore),
		testIgnoreEntry(t, "docs/.gitignore", "*.tmp\n"),
		testFileEntry(t, GitObjectFormatSHA1, "app.log", 0o100644, "modified\n"),
		testFileEntry(t, GitObjectFormatSHA1, "build/out.o", 0o100644, "binary\n"),
		testFileEntry(t, GitObjectFormatSHA1, "docs/note.tmp", 0o100644, "temp\n"),
		testFileEntry(t, GitObjectFormatSHA1, "keep.go", 0o100644, "package main\n"),
		testFileEntry(t, GitObjectFormatSHA1, "new.log", 0o100644, "log\n"),
		testFileEntry(t, GitObjectFormatSHA1, "src/new.go", 0o100644, "package src\n"),
	)
	changes := []TreeChange{
		{Path: "new.log", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "app.log", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: "build/out.o", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "docs/.gitignore", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "docs/note.tmp", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "src/new.go", Op: TreeChangeCreate, Mode: 0o100644},
	}
	kept, dropped, err := FilterIgnoredNew(base, after, changes)
	if err != nil {
		t.Fatalf("FilterIgnoredNew: %v", err)
	}
	wantKept := []TreeChange{
		{Path: "app.log", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: "docs/.gitignore", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "docs/note.tmp", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "src/new.go", Op: TreeChangeCreate, Mode: 0o100644},
	}
	wantDropped := []string{"build/out.o", "new.log"}
	if !slices.Equal(kept, wantKept) {
		t.Errorf("kept = %+v, want %+v", kept, wantKept)
	}
	if !slices.Equal(dropped, wantDropped) {
		t.Errorf("dropped = %+v, want %+v", dropped, wantDropped)
	}
}

func TestFilterIgnoredNewRefusesInvalidInput(t *testing.T) {
	t.Parallel()
	changes := []TreeChange{{Path: "new.log", Op: TreeChangeCreate, Mode: 0o100644}}
	validAfter := testManifest(
		GitObjectFormatSHA1,
		testFileEntry(t, GitObjectFormatSHA1, "new.log", 0o100644, "log\n"),
	)
	invalidBase := testManifest(
		GitObjectFormatSHA1,
		testGitIgnoreEntry(t, ".gitignore", []byte{0xff}),
	)
	base := testManifest(
		GitObjectFormatSHA1,
		testGitIgnoreEntry(t, ".gitignore", []byte("*.log\n")),
	)
	invalidAfter := TreeManifest{
		ObjectFormat: GitObjectFormatSHA1,
		Entries: []TreeEntry{
			testFileEntry(t, GitObjectFormatSHA1, "b", 0o100644, "b"),
			testFileEntry(t, GitObjectFormatSHA1, "a", 0o100644, "a"),
		},
	}
	cases := []struct {
		name  string
		base  TreeManifest
		after TreeManifest
	}{
		{"invalid UTF-8 gitignore", invalidBase, validAfter},
		{"invalid after manifest", base, invalidAfter},
		{"invalid base manifest", TreeManifest{ObjectFormat: "md5"}, validAfter},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kept, dropped, err := FilterIgnoredNew(tc.base, tc.after, changes)
			if err == nil {
				t.Error("FilterIgnoredNew accepted invalid input")
			}
			if kept != nil || dropped != nil {
				t.Errorf("FilterIgnoredNew returned partial results on error: kept=%+v dropped=%+v", kept, dropped)
			}
		})
	}
}
