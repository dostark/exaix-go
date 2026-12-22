package l0

import (
	"slices"
	"testing"
)

func testIgnoreEntry(t *testing.T, path, content string) TreeEntry {
	t.Helper()
	entry := testFileEntry(t, GitObjectFormatSHA1, path, 0o100644, content)
	entry.Content = []byte(content)
	return entry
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
	if _, err := NewGitIgnoreMatcher(TreeManifest{
		ObjectFormat: GitObjectFormatSHA1,
		Entries: []TreeEntry{{
			Path: ".gitignore", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID,
			Content: []byte{0xff},
		}},
	}); err == nil {
		t.Error("NewGitIgnoreMatcher accepted invalid UTF-8 content")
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
	kept, dropped := FilterIgnoredNew(base, after, changes)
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
