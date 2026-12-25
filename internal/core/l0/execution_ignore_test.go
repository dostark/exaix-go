package l0

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func testIgnoreEntry(t *testing.T, path, content string) TreeEntry {
	t.Helper()
	return testGitIgnoreEntry(t, path, []byte(content))
}

// fakeIgnoreCheck ignores every queried path with the suffix .log or the prefix build/ and records its input.
type fakeIgnoreCheck struct {
	calls   int
	files   []string
	queries []IgnoreQuery
	err     error
}

func (f *fakeIgnoreCheck) check(
	_ context.Context, files []TreeEntry, queries []IgnoreQuery,
) (map[string]struct{}, error) {
	f.calls++
	for _, file := range files {
		f.files = append(f.files, file.Path)
	}
	f.queries = queries
	if f.err != nil {
		return nil, f.err
	}
	ignored := make(map[string]struct{})
	for _, query := range queries {
		if strings.HasSuffix(query.Path, ".log") || strings.HasPrefix(query.Path, "build/") {
			ignored[query.Path] = struct{}{}
		}
	}
	return ignored, nil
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
	if _, err := TreeObjectOID(manifest(false)); err != nil {
		t.Errorf("manifest with 1 MiB total .gitignore bytes refused: %v", err)
	}
	if _, err := TreeObjectOID(manifest(true)); err == nil {
		t.Error("manifest with .gitignore bytes over 1 MiB accepted")
	}
	after := testManifest(GitObjectFormatSHA1)
	fake := &fakeIgnoreCheck{}
	if _, _, err := FilterIgnoredNew(t.Context(), manifest(true), after, nil, fake.check); err == nil {
		t.Error("FilterIgnoredNew accepted .gitignore bytes over 1 MiB")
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
	fake := &fakeIgnoreCheck{}
	kept, dropped, err := FilterIgnoredNew(t.Context(), base, after, changes, fake.check)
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
	wantQueries := []IgnoreQuery{
		{Path: "new.log"},
		{Path: "build/out.o"},
		{Path: "docs/.gitignore"},
		{Path: "docs/note.tmp"},
		{Path: "src/new.go"},
	}
	if !slices.Equal(fake.queries, wantQueries) || !slices.Equal(fake.files, []string{".gitignore"}) {
		t.Errorf("check saw files %v and queries %+v, want [.gitignore] and %+v",
			fake.files, fake.queries, wantQueries)
	}
}

func TestFilterIgnoredNewSkipsTheCheckWhenNothingCanBeIgnored(t *testing.T) {
	t.Parallel()
	create := []TreeChange{{Path: "new.log", Op: TreeChangeCreate, Mode: 0o100644}}
	after := testManifest(GitObjectFormatSHA1, testFileEntry(t, GitObjectFormatSHA1, "new.log", 0o100644, "log\n"))
	withIgnore := testManifest(GitObjectFormatSHA1, testIgnoreEntry(t, ".gitignore", "*.log\n"))
	noIgnore := testManifest(GitObjectFormatSHA1)
	modify := []TreeChange{{Path: ".gitignore", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644}}
	for name, tc := range map[string]struct {
		base    TreeManifest
		changes []TreeChange
	}{
		"no ignore files":   {noIgnore, create},
		"no created paths":  {withIgnore, modify},
		"no changes at all": {withIgnore, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeIgnoreCheck{}
			kept, dropped, err := FilterIgnoredNew(t.Context(), tc.base, after, tc.changes, fake.check)
			if err != nil || fake.calls != 0 || len(dropped) != 0 || !slices.Equal(kept, tc.changes) &&
				len(kept)+len(tc.changes) != 0 {
				t.Errorf("kept=%+v dropped=%v err=%v calls=%d, want the changes unchanged and no check",
					kept, dropped, err, fake.calls)
			}
		})
	}
}

func TestFilterIgnoredNewMarksDirectoriesAndFailsClosed(t *testing.T) {
	t.Parallel()
	base := testManifest(GitObjectFormatSHA1, testIgnoreEntry(t, ".gitignore", "build/\n"))
	after := testManifest(GitObjectFormatSHA1, testDirEntry("build"))
	changes := []TreeChange{{Path: "build", Op: TreeChangeCreate, Mode: 0o040000}}
	fake := &fakeIgnoreCheck{}
	if _, _, err := FilterIgnoredNew(t.Context(), base, after, changes, fake.check); err != nil ||
		!slices.Equal(fake.queries, []IgnoreQuery{{Path: "build", IsDir: true}}) {
		t.Errorf("queries = %+v, err = %v, want one directory query", fake.queries, err)
	}
	failing := &fakeIgnoreCheck{err: errors.New("git failed")}
	kept, dropped, err := FilterIgnoredNew(t.Context(), base, after, changes, failing.check)
	if err == nil || kept != nil || dropped != nil {
		t.Errorf("failed check gave kept=%+v dropped=%v err=%v, want an error and no result", kept, dropped, err)
	}
	if _, _, err = FilterIgnoredNew(t.Context(), base, after, changes, nil); err == nil {
		t.Error("FilterIgnoredNew accepted a missing check")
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
			fake := &fakeIgnoreCheck{}
			kept, dropped, err := FilterIgnoredNew(t.Context(), tc.base, tc.after, changes, fake.check)
			if err == nil {
				t.Error("FilterIgnoredNew accepted invalid input")
			}
			if kept != nil || dropped != nil {
				t.Errorf("FilterIgnoredNew returned partial results on error: kept=%+v dropped=%+v", kept, dropped)
			}
		})
	}
}

func TestWithoutIgnoredRemovesOnlyDroppedPaths(t *testing.T) {
	t.Parallel()
	after := testManifest(GitObjectFormatSHA1,
		testIgnoreEntry(t, "build/out.o", "x"), testIgnoreEntry(t, "src/a.txt", "x"),
		testIgnoreEntry(t, "src/app.log", "x"),
	)
	before := slices.Clone(after.Entries)
	got := WithoutIgnored(after, []string{"build/out.o", "src/app.log"})
	paths := make([]string, 0, len(got.Entries))
	for _, entry := range got.Entries {
		paths = append(paths, entry.Path)
	}
	if got.ObjectFormat != after.ObjectFormat || !slices.Equal(paths, []string{"src/a.txt"}) {
		t.Errorf("WithoutIgnored = %q %v, want only src/a.txt", got.ObjectFormat, paths)
	}
	if !reflect.DeepEqual(after.Entries, before) {
		t.Error("WithoutIgnored changed its input manifest")
	}
}
