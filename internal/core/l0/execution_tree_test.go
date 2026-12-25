package l0

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	testSHA1OID   = "1111111111111111111111111111111111111111"
	testSHA256OID = "1111111111111111111111111111111111111111111111111111111111111111"
)

type treeVector struct {
	format     GitObjectFormat
	emptyBlob  GitOID
	helloOID   GitOID
	runOID     GitOID
	docOID     GitOID
	linkOID    GitOID
	emptyTree  GitOID
	simpleTree GitOID
	fullTree   GitOID
}

func testTreeVectors() []treeVector {
	return []treeVector{
		{
			format:     GitObjectFormatSHA1,
			emptyBlob:  "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391",
			helloOID:   "ce013625030ba8dba906f756967f9e9ca394464a",
			runOID:     "8b2fe5434fec16870a71cd8b272c7fcf6d352536",
			docOID:     "45b983be36b73c0788dc9cbcb76cbb80fc7bb057",
			linkOID:    "bf2baf5b8a8b2e7c21fe1c0ca4e71dc4f4c3ae0d",
			emptyTree:  "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
			simpleTree: "aaa96ced2d9a1c8e72c56b253a0e2fe78393feb7",
			fullTree:   "6857353579479bab8741d1522f6c2c86049b6aaf",
		},
		{
			format:     GitObjectFormatSHA256,
			emptyBlob:  "473a0f4c3be8a93681a267e3b1e9a7dcda1185436fe141f7749120a303721813",
			helloOID:   "2cf8d83d9ee29543b34a87727421fdecb7e3f3a183d337639025de576db9ebb4",
			runOID:     "407cbc1a519b1cfa11787e18851c7ab4f5b2f05f700f44f0b0a176651ab5417d",
			docOID:     "96c18f0297e38d01f4b2dacddea4259aea6b2961eb0822bd2c0c3f6029030045",
			linkOID:    "f157ebec7d2c1d184c01c39f89778fb5e048ef00fe9aa85b2572f1d0b08f9c16",
			emptyTree:  "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b939dd74decc5321",
			simpleTree: "c7187e8fdb691b3a692e5f3f0bbcb6359e5046285225f18f9773d4fe54268c55",
			fullTree:   "2e0a2d476eb18d1e8eb732a63bb0c222d10b9ef88d5a6d7a0a78ba251e0c5b62",
		},
	}
}

func testContentDigest(content []byte) leaf.Digest {
	sum := sha256.Sum256(content)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func testFileEntryContent(
	t *testing.T, format GitObjectFormat, path string, mode uint32, content []byte,
) TreeEntry {
	t.Helper()
	oid, err := BlobOID(format, content)
	if err != nil {
		t.Fatalf("BlobOID(%q): %v", content, err)
	}
	return TreeEntry{
		Path: path, Kind: TreeEntryKindFile, Mode: mode, Size: int64(len(content)), GitOID: oid,
		SHA256: testContentDigest(content),
	}
}

func testFileEntry(
	t *testing.T, format GitObjectFormat, path string, mode uint32, content string,
) TreeEntry {
	t.Helper()
	return testFileEntryContent(t, format, path, mode, []byte(content))
}

func testGitIgnoreEntry(t *testing.T, path string, content []byte) TreeEntry {
	t.Helper()
	entry := testFileEntryContent(t, GitObjectFormatSHA1, path, 0o100644, content)
	entry.Content = append([]byte(nil), content...)
	if content != nil && len(content) == 0 {
		entry.Content = []byte{}
	}
	return entry
}

func testSymlinkEntry(
	t *testing.T, format GitObjectFormat, path, target string,
) TreeEntry {
	t.Helper()
	oid, err := BlobOID(format, []byte(target))
	if err != nil {
		t.Fatalf("BlobOID(%q): %v", target, err)
	}
	return TreeEntry{
		Path: path, Kind: TreeEntryKindSymlink, Mode: 0o120000, Size: int64(len(target)),
		GitOID: oid, SHA256: testContentDigest([]byte(target)), Target: target,
	}
}

func testDirEntry(path string) TreeEntry {
	return TreeEntry{Path: path, Kind: TreeEntryKindDir, Mode: 0o040000}
}

func testManifest(format GitObjectFormat, entries ...TreeEntry) TreeManifest {
	slices.SortFunc(entries, func(left, right TreeEntry) int {
		return strings.Compare(left.Path, right.Path)
	})
	return TreeManifest{ObjectFormat: format, Entries: entries}
}

func testFullEntries(t *testing.T, vector treeVector, withDirs bool) []TreeEntry {
	t.Helper()
	entries := []TreeEntry{
		testFileEntry(t, vector.format, "bin/run.sh", 0o100755, "echo hi\n"),
		testFileEntry(t, vector.format, "docs/readme.md", 0o100644, "hi\n"),
		testFileEntry(t, vector.format, "hello.txt", 0o100644, "hello\n"),
		testSymlinkEntry(t, vector.format, "link", "docs/readme.md"),
	}
	if withDirs {
		entries = append(entries, testDirEntry("bin"), testDirEntry("docs"))
	}
	return entries
}

func TestTreeObjectOIDMatchesGitBothFormats(t *testing.T) {
	t.Parallel()
	for _, vector := range testTreeVectors() {
		t.Run(string(vector.format), func(t *testing.T) {
			t.Parallel()
			assertTreeBlobVectors(t, vector)
			assertTreeObjectVectors(t, vector)
		})
	}
}

func assertTreeBlobVectors(t *testing.T, vector treeVector) {
	t.Helper()
	blobs := []struct {
		name    string
		content string
		want    GitOID
	}{
		{"empty", "", vector.emptyBlob},
		{"hello", "hello\n", vector.helloOID},
		{"run", "echo hi\n", vector.runOID},
		{"doc", "hi\n", vector.docOID},
	}
	for _, blob := range blobs {
		got, err := BlobOID(vector.format, []byte(blob.content))
		if err != nil || got != blob.want {
			t.Errorf("BlobOID(%s) = %q, %v, want %q", blob.name, got, err, blob.want)
		}
	}
}

func assertTreeObjectVectors(t *testing.T, vector treeVector) {
	t.Helper()
	simple := testManifest(vector.format, testFileEntry(t, vector.format, "hello.txt", 0o100644, "hello\n"))
	gotSimple, err := TreeObjectOID(simple)
	if err != nil || gotSimple != vector.simpleTree {
		t.Errorf("simple tree OID = %q, %v, want %q", gotSimple, err, vector.simpleTree)
	}
	full := testManifest(vector.format, testFullEntries(t, vector, false)...)
	gotFull, err := TreeObjectOID(full)
	if err != nil || gotFull != vector.fullTree {
		t.Errorf("full tree OID = %q, %v, want %q", gotFull, err, vector.fullTree)
	}
}

func TestGitTreeDigestBothFormats(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		format GitObjectFormat
		oid    GitOID
		want   string
	}{
		{
			name: "sha1", format: GitObjectFormatSHA1, oid: "0123456789abcdef0123456789abcdef01234567",
			want: "b74738e93916c4345d9552ae3c1afc44e30ba86ec297a488ea55bbcf88906020",
		},
		{
			name: "sha256", format: GitObjectFormatSHA256,
			oid:  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			want: "9a9402c91c9673fc21e0d3738c56a5ce1fd03b2513e5825de2ec74209bbcd36c",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := GitTreeDigest(tc.format, tc.oid)
			if err != nil || string(got) != tc.want {
				t.Fatalf("GitTreeDigest(%q, %q) = %q, %v, want %q", tc.format, tc.oid, got, err, tc.want)
			}
		})
	}
	refused := []struct {
		name   string
		format GitObjectFormat
		oid    GitOID
	}{
		{"short sha1", GitObjectFormatSHA1, "0123456789abcdef0123456789abcdef0123456"},
		{"long sha1", GitObjectFormatSHA1, "0123456789abcdef0123456789abcdef012345678"},
		{"sha256 with sha1 length", GitObjectFormatSHA256, "0123456789abcdef0123456789abcdef01234567"},
		{"uppercase", GitObjectFormatSHA1, "0123456789ABCDEF0123456789abcdef01234567"},
		{"zero sha1", GitObjectFormatSHA1, ZeroGitOID(GitObjectFormatSHA1)},
		{"zero sha256", GitObjectFormatSHA256, ZeroGitOID(GitObjectFormatSHA256)},
		{"unknown format", "md5", "0123456789abcdef0123456789abcdef01234567"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := GitTreeDigest(tc.format, tc.oid); err == nil {
				t.Errorf("GitTreeDigest(%q, %q) accepted an invalid input", tc.format, tc.oid)
			}
		})
	}
}

func TestTreeObjectOIDDirectoryEntries(t *testing.T) {
	t.Parallel()
	for _, vector := range testTreeVectors() {
		t.Run(string(vector.format), func(t *testing.T) {
			t.Parallel()
			assertTreeDirectoryVector(t, vector)
		})
	}
	assertTreeDirectoryRefusals(t)
}

func TestGitEntriesTreeOID(t *testing.T) {
	t.Parallel()
	for _, vector := range testTreeVectors() {
		t.Run(string(vector.format), func(t *testing.T) {
			t.Parallel()
			full := testFullEntries(t, vector, false)
			entries := make([]GitTreeEntry, 0, len(full))
			for _, entry := range full {
				entries = append(entries, GitTreeEntry{
					Path: entry.Path, Kind: entry.Kind, Mode: entry.Mode, GitOID: entry.GitOID,
				})
			}
			if got, err := GitEntriesTreeOID(vector.format, entries); err != nil || got != vector.fullTree {
				t.Errorf("GitEntriesTreeOID = %q, %v, want %q", got, err, vector.fullTree)
			}
			if got, err := GitEntriesTreeOID(vector.format, nil); err != nil || got != vector.emptyTree {
				t.Errorf("empty GitEntriesTreeOID = %q, %v, want %q", got, err, vector.emptyTree)
			}
		})
	}
}

func TestGitEntriesTreeOIDRefusesInvalidEntries(t *testing.T) {
	t.Parallel()
	file := func(path string) GitTreeEntry {
		return GitTreeEntry{Path: path, Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID}
	}
	overCap := make([]GitTreeEntry, TreeEntryCap+1)
	for i := range overCap {
		overCap[i] = file(fmt.Sprintf("f%06d", i))
	}
	refused := map[string][]GitTreeEntry{
		"unsorted":            {file("b"), file("a")},
		"duplicate":           {file("a"), file("a")},
		"file and child file": {file("a"), file("a/b")},
		"escape":              {file("../a")},
		"git component":       {file(".git/config")},
		"zero OID": {{
			Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: ZeroGitOID(GitObjectFormatSHA1),
		}},
		"gitlink mode": {{Path: "a", Kind: TreeEntryKindFile, Mode: 0o160000, GitOID: testSHA1OID}},
		"unknown kind": {{Path: "a", Kind: "other", Mode: 0o100644, GitOID: testSHA1OID}},
		"over the cap": overCap,
	}
	for name, entries := range refused {
		if got, err := GitEntriesTreeOID(GitObjectFormatSHA1, entries); err == nil || got != "" {
			t.Errorf("%s: GitEntriesTreeOID = %q, %v, want a refusal", name, got, err)
		}
	}
	if _, err := GitEntriesTreeOID("other", nil); err == nil {
		t.Error("an unknown object format was accepted")
	}
}

func assertTreeDirectoryVector(t *testing.T, vector treeVector) {
	t.Helper()
	withDirs := testManifest(vector.format, testFullEntries(t, vector, true)...)
	gotWithDirs, err := TreeObjectOID(withDirs)
	if err != nil || gotWithDirs != vector.fullTree {
		t.Errorf("explicit directory manifest OID = %q, %v, want %q", gotWithDirs, err, vector.fullTree)
	}
	explicitOnly := testManifest(vector.format, testDirEntry("empty"))
	gotExplicitOnly, err := TreeObjectOID(explicitOnly)
	if err != nil || gotExplicitOnly != vector.emptyTree {
		t.Errorf("explicit-only manifest OID = %q, %v, want %q", gotExplicitOnly, err, vector.emptyTree)
	}
	empty := TreeManifest{ObjectFormat: vector.format}
	gotEmpty, err := TreeObjectOID(empty)
	if err != nil || gotEmpty != vector.emptyTree {
		t.Errorf("empty manifest OID = %q, %v, want %q", gotEmpty, err, vector.emptyTree)
	}
}

func assertTreeDirectoryRefusals(t *testing.T) {
	t.Helper()
	conflicts := []struct {
		name    string
		entries []TreeEntry
	}{
		{
			"file and child file",
			[]TreeEntry{
				{Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID},
				{Path: "a/b", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID},
			},
		},
		{
			"file and explicit child directory",
			[]TreeEntry{
				{Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID},
				testDirEntry("a/b"),
			},
		},
	}
	for _, tc := range conflicts {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			manifest := testManifest(GitObjectFormatSHA1, tc.entries...)
			if _, err := TreeObjectOID(manifest); err == nil {
				t.Error("conflicting implicit directory accepted")
			}
		})
	}
	badDir := testManifest(GitObjectFormatSHA1, TreeEntry{
		Path: "dir", Kind: TreeEntryKindDir, Mode: 0o100644,
	})
	if _, err := TreeObjectOID(badDir); err == nil {
		t.Error("directory with file mode was accepted")
	}
	badDirOID := testManifest(GitObjectFormatSHA1, TreeEntry{
		Path: "dir", Kind: TreeEntryKindDir, Mode: 0o040000, GitOID: testSHA1OID,
	})
	if _, err := TreeObjectOID(badDirOID); err == nil {
		t.Error("directory with Git OID was accepted")
	}
}

func TestManifestRefusesEntries(t *testing.T) {
	t.Parallel()
	validDigest := leaf.Digest(testSHA256OID)
	file := func(path string) TreeEntry {
		return TreeEntry{
			Path: path, Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID, SHA256: validDigest,
		}
	}
	symlink := func(path, target string) TreeEntry {
		return TreeEntry{
			Path: path, Kind: TreeEntryKindSymlink, Mode: 0o120000, GitOID: testSHA1OID,
			SHA256: validDigest, Target: target,
		}
	}
	cases := []struct {
		name     string
		manifest TreeManifest
	}{
		{"unknown format", TreeManifest{ObjectFormat: "md5"}},
		{
			"sha1 with sha256 OID",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA256OID,
				SHA256: validDigest,
			}}},
		},
		{
			"sha256 with sha1 OID",
			TreeManifest{ObjectFormat: GitObjectFormatSHA256, Entries: []TreeEntry{file("a")}},
		},
		{
			"uppercase OID",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644,
				GitOID: GitOID(strings.ToUpper("abcdef" + testSHA1OID[6:])), SHA256: validDigest,
			}}},
		},
		{
			"invalid OID character",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644,
				GitOID: GitOID(strings.Repeat("g", 40)), SHA256: validDigest,
			}}},
		},
		{
			"zero OID",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644,
				GitOID: ZeroGitOID(GitObjectFormatSHA1), SHA256: validDigest,
			}}},
		},
		{"duplicate path", testManifest(GitObjectFormatSHA1, file("a"), file("a"))},
		{
			"unsorted paths",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{file("b"), file("a")}},
		},
		{
			"wrong file mode",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100664, GitOID: testSHA1OID, SHA256: validDigest,
			}}},
		},
		{
			"gitlink mode",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "sub", Kind: TreeEntryKindFile, Mode: 0o160000, GitOID: testSHA1OID, SHA256: validDigest,
			}}},
		},
		{
			"file kind with symlink mode",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o120000, GitOID: testSHA1OID, SHA256: validDigest,
			}}},
		},
		{
			"symlink kind with file mode",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindSymlink, Mode: 0o100644, GitOID: testSHA1OID,
				SHA256: validDigest, Target: "b",
			}}},
		},
		{
			"unknown kind",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: "fifo", Mode: 0o100644, GitOID: testSHA1OID, SHA256: validDigest,
			}}},
		},
		{
			"file carries target",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID, SHA256: validDigest,
				Target: "b",
			}}},
		},
		{
			"negative size",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, Size: -1, GitOID: testSHA1OID,
				SHA256: validDigest,
			}}},
		},
		{
			"missing SHA-256 digest",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID,
			}}},
		},
		{
			"bad SHA-256 digest",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, GitOID: testSHA1OID, SHA256: "short",
			}}},
		},
		{"empty path", testManifest(GitObjectFormatSHA1, file(""))},
		{"leading slash", testManifest(GitObjectFormatSHA1, file("/a"))},
		{"trailing slash", testManifest(GitObjectFormatSHA1, file("a/"))},
		{"double slash", testManifest(GitObjectFormatSHA1, file("a//b"))},
		{"dot path", testManifest(GitObjectFormatSHA1, file("."))},
		{"dot component", testManifest(GitObjectFormatSHA1, file("a/./b"))},
		{"dotdot component", testManifest(GitObjectFormatSHA1, file("a/../b"))},
		{"backslash", testManifest(GitObjectFormatSHA1, file(`a\b`))},
		{"nul byte", testManifest(GitObjectFormatSHA1, file("a\x00b"))},
		{"invalid UTF-8", testManifest(GitObjectFormatSHA1, file("a"+string([]byte{0xff})))},
		{"git component", testManifest(GitObjectFormatSHA1, file(".git/config"))},
		{"uppercase git component", testManifest(GitObjectFormatSHA1, file("sub/.GIT/config"))},
		{"short git component", testManifest(GitObjectFormatSHA1, file("git~1/config"))},
		{"overlong component", testManifest(GitObjectFormatSHA1, file(strings.Repeat("a", 4097)))},
		{"escaping symlink root", testManifest(GitObjectFormatSHA1, symlink("link", "../outside"))},
		{"escaping symlink nested", testManifest(GitObjectFormatSHA1, symlink("a/link", "../../outside"))},
		{"absolute symlink", testManifest(GitObjectFormatSHA1, symlink("link", "/etc/passwd"))},
		{"empty symlink target", testManifest(GitObjectFormatSHA1, symlink("link", ""))},
		{"invalid UTF-8 symlink", testManifest(GitObjectFormatSHA1, symlink("link", string([]byte{0xff})))},
		{"symlink targets git", testManifest(GitObjectFormatSHA1, symlink("a/link", "../.git/config"))},
		{
			"over entry cap",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: makeTestEntries(TreeEntryCap + 1)},
		},
		{
			"over byte cap",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, Size: TreeBytesCap + 1,
				GitOID: testSHA1OID, SHA256: validDigest,
			}}},
		},
		{
			"summed byte cap",
			TreeManifest{ObjectFormat: GitObjectFormatSHA1, Entries: []TreeEntry{
				{
					Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644,
					Size: TreeBytesCap, GitOID: testSHA1OID, SHA256: validDigest,
				},
				{
					Path: "b", Kind: TreeEntryKindFile, Mode: 0o100644,
					Size: 1, GitOID: testSHA1OID, SHA256: validDigest,
				},
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := TreeObjectOID(tc.manifest); err == nil {
				t.Error("invalid manifest accepted")
			}
		})
	}
	accepted := []TreeManifest{
		testManifest(GitObjectFormatSHA1, file(strings.Repeat("a", 4096))),
		testManifest(GitObjectFormatSHA1, symlink("a/link", "../docs/readme.md")),
		{
			ObjectFormat: GitObjectFormatSHA1,
			Entries: []TreeEntry{{
				Path: "a", Kind: TreeEntryKindFile, Mode: 0o100644, Size: TreeBytesCap,
				GitOID: testSHA1OID, SHA256: validDigest,
			}},
		},
	}
	for _, manifest := range accepted {
		if _, err := TreeObjectOID(manifest); err != nil {
			t.Errorf("valid boundary manifest refused: %v", err)
		}
	}
}

func makeTestEntries(count int) []TreeEntry {
	entries := make([]TreeEntry, count)
	for i := range entries {
		entries[i] = TreeEntry{
			Path: "f" + strings.Repeat("0", 5-len(itoa(i))), Kind: TreeEntryKindFile, Mode: 0o100644,
			GitOID: testSHA1OID, SHA256: leaf.Digest(testSHA256OID),
		}
	}
	return entries
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 6)
	for value > 0 {
		digits = append(digits, byte('0'+value%10))
		value /= 10
	}
	slices.Reverse(digits)
	return string(digits)
}

func TestTreeEntryContentValidation(t *testing.T) {
	t.Parallel()
	format := GitObjectFormatSHA1
	valid := []TreeManifest{
		testManifest(format, testGitIgnoreEntry(t, ".gitignore", []byte("*.log\n"))),
		testManifest(format, testGitIgnoreEntry(t, "docs/.gitignore", []byte("!keep.tmp\n"))),
		testManifest(format, testGitIgnoreEntry(t, ".gitignore", nil)),
	}
	for _, manifest := range valid {
		if _, err := TreeObjectOID(manifest); err != nil {
			t.Errorf("valid .gitignore content manifest refused: %v", err)
		}
	}
	content := []byte("*.log\n")
	nonIgnore := testFileEntryContent(t, format, "readme.md", 0o100644, content)
	nonIgnore.Content = append([]byte(nil), content...)
	lengthMismatch := testGitIgnoreEntry(t, ".gitignore", content)
	lengthMismatch.Size++
	oidMismatch := testGitIgnoreEntry(t, ".gitignore", content)
	oidMismatch.GitOID = testSHA1OID
	overCap := testGitIgnoreEntry(t, ".gitignore", []byte(strings.Repeat("a", (256<<10)+1)))
	symlink := testSymlinkEntry(t, format, "link", "b")
	symlink.Content = []byte("b")
	cases := []struct {
		name     string
		manifest TreeManifest
	}{
		{"non-gitignore file carries content", testManifest(format, nonIgnore)},
		{"directory carries content", testManifest(format, TreeEntry{
			Path: "dir", Kind: TreeEntryKindDir, Mode: 0o040000, Content: []byte("x"),
		})},
		{"symlink carries content", testManifest(format, symlink)},
		{"content length mismatch", testManifest(format, lengthMismatch)},
		{"content OID mismatch", testManifest(format, oidMismatch)},
		{"content over 256 KiB", testManifest(format, overCap)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := TreeObjectOID(tc.manifest); err == nil {
				t.Error("invalid TreeEntry.Content accepted")
			}
		})
	}
}

func TestManifestRejectsUnsafeUnicode(t *testing.T) {
	t.Parallel()
	format := GitObjectFormatSHA1
	for _, tc := range []struct{ name, value string }{
		{"NEL", "\u0085"},
		{"right-to-left override", "\u202e"},
		{"line separator", "\u2028"},
		{"paragraph separator", "\u2029"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := "a" + tc.value + "b"
			if _, err := TreeObjectOID(testManifest(
				format, testFileEntry(t, format, path, 0o100644, "x"),
			)); err == nil {
				t.Errorf("tree path with U+%04X accepted", []rune(tc.value)[0])
			}
			target := "docs" + tc.value + "x"
			if _, err := TreeObjectOID(testManifest(
				format, testSymlinkEntry(t, format, "link", target),
			)); err == nil {
				t.Errorf("symlink target with U+%04X accepted", []rune(tc.value)[0])
			}
		})
	}
}

func TestManifestEnforcesPathAndTargetBounds(t *testing.T) {
	t.Parallel()
	format := GitObjectFormatSHA1
	parts := make([]string, 64)
	for i := range parts {
		parts[i] = "a"
	}
	prefix := strings.Join(parts, "/")
	parts[63] = "a" + strings.Repeat("b", 4096-len(prefix))
	path4096 := strings.Join(parts, "/")
	if len(path4096) != 4096 {
		t.Fatalf("test path length = %d, want 4096", len(path4096))
	}
	if _, err := TreeObjectOID(testManifest(
		format, testFileEntry(t, format, path4096, 0o100644, "x"),
	)); err != nil {
		t.Errorf("path at 4096 bytes and depth 64 refused: %v", err)
	}
	path4097 := path4096 + "b"
	if _, err := TreeObjectOID(testManifest(
		format, testFileEntry(t, format, path4097, 0o100644, "x"),
	)); err == nil {
		t.Error("path of 4097 bytes accepted")
	}
	depth65 := strings.TrimSuffix(strings.Repeat("a/", 65), "/")
	if _, err := TreeObjectOID(testManifest(
		format, testFileEntry(t, format, depth65, 0o100644, "x"),
	)); err == nil {
		t.Error("path of depth 65 accepted")
	}
	target4096 := strings.Repeat("a", 4096)
	if _, err := TreeObjectOID(testManifest(
		format, testSymlinkEntry(t, format, "link", target4096),
	)); err != nil {
		t.Errorf("symlink target at 4096 bytes refused: %v", err)
	}
	target4097 := target4096 + "a"
	if _, err := TreeObjectOID(testManifest(
		format, testSymlinkEntry(t, format, "link", target4097),
	)); err == nil {
		t.Error("symlink target of 4097 bytes accepted")
	}
}

func TestManifestResolvesSymlinkChains(t *testing.T) {
	t.Parallel()
	format := GitObjectFormatSHA1
	makeChain := func(count int) []TreeEntry {
		entries := make([]TreeEntry, 0, count)
		for i := range count {
			target := "target.txt"
			if i+1 < count {
				target = fmt.Sprintf("s%02d", i+1)
			}
			entries = append(entries, testSymlinkEntry(t, format, fmt.Sprintf("s%02d", i), target))
		}
		return entries
	}
	accepted := []struct {
		name    string
		entries []TreeEntry
	}{
		{"valid parent link", []TreeEntry{testSymlinkEntry(t, format, "a/link", "../docs/readme.md")}},
		{"valid chain", []TreeEntry{
			testSymlinkEntry(t, format, "a/b/link2", "../docs/readme.md"),
			testSymlinkEntry(t, format, "a/link", "b/link2"),
		}},
		{"chain at 40 hops", makeChain(40)},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := TreeObjectOID(testManifest(format, tc.entries...)); err != nil {
				t.Errorf("valid symlink chain refused: %v", err)
			}
		})
	}
	refused := []struct {
		name    string
		entries []TreeEntry
	}{
		{"two-node cycle", []TreeEntry{
			testSymlinkEntry(t, format, "a", "b"),
			testSymlinkEntry(t, format, "b", "a"),
		}},
		{"self cycle", []TreeEntry{testSymlinkEntry(t, format, "a", "a")}},
		{"escape chain", []TreeEntry{
			testSymlinkEntry(t, format, "link", "sub/link2"),
			testSymlinkEntry(t, format, "sub/link2", "../../outside"),
		}},
		{"git chain", []TreeEntry{
			testSymlinkEntry(t, format, "a/b", "../.git/config"),
			testSymlinkEntry(t, format, "a/link", "b"),
		}},
		{"chain over 40 hops", makeChain(41)},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := TreeObjectOID(testManifest(format, tc.entries...)); err == nil {
				t.Error("invalid symlink chain accepted")
			}
		})
	}
}

func TestManifestRefusesSymlinkResolutionStepsOverCap(t *testing.T) {
	t.Parallel()
	format := GitObjectFormatSHA1
	chainLen := maxSymlinkHops - 1
	originCount := 400
	entries := make([]TreeEntry, 0, chainLen+originCount)
	expensive := strings.Repeat("d/../", 40)
	for i := range chainLen {
		target := "target.txt"
		if i+1 < chainLen {
			target = fmt.Sprintf("s%02d", i+1)
		}
		entries = append(entries, testSymlinkEntry(
			t, format, fmt.Sprintf("s%02d", i), expensive+target,
		))
	}
	for i := range originCount {
		entries = append(entries, testSymlinkEntry(
			t, format, fmt.Sprintf("o%04d", i), "s00",
		))
	}
	if _, err := TreeObjectOID(testManifest(format, entries...)); err == nil {
		t.Error("manifest over the symlink resolution step cap accepted")
	}
}

func TestDiffTreesReportsEveryChangeKind(t *testing.T) {
	t.Parallel()
	for _, vector := range testTreeVectors() {
		t.Run(string(vector.format), func(t *testing.T) {
			t.Parallel()
			base := testManifest(
				vector.format,
				testDirEntry("base-only-dir"),
				testFileEntry(t, vector.format, "b-modify.txt", 0o100644, "before\n"),
				testFileEntry(t, vector.format, "c-mode.sh", 0o100644, "#!/bin/sh\n"),
				testFileEntry(t, vector.format, "d-delete.txt", 0o100644, "bye\n"),
				testFileEntry(t, vector.format, "e-unchanged.txt", 0o100644, "same\n"),
			)
			after := testManifest(
				vector.format,
				testDirEntry("after-only-dir"),
				testFileEntry(t, vector.format, "a-create.txt", 0o100644, "new\n"),
				testFileEntry(t, vector.format, "b-modify.txt", 0o100644, "after\n"),
				testFileEntry(t, vector.format, "c-mode.sh", 0o100755, "#!/bin/sh\n"),
				testFileEntry(t, vector.format, "e-unchanged.txt", 0o100644, "same\n"),
			)
			got, err := DiffTrees(base, after)
			if err != nil {
				t.Fatalf("DiffTrees: %v", err)
			}
			want := []TreeChange{
				{Path: "a-create.txt", Op: TreeChangeCreate, Mode: 0o100644},
				{Path: "b-modify.txt", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
				{Path: "c-mode.sh", Op: TreeChangeModify, Mode: 0o100755, OldMode: 0o100644},
				{Path: "d-delete.txt", Op: TreeChangeDelete, OldMode: 0o100644},
			}
			if !slices.Equal(got, want) {
				t.Errorf("DiffTrees = %+v, want %+v", got, want)
			}
		})
	}
	if _, err := DiffTrees(
		testManifest(GitObjectFormatSHA1, testFileEntry(t, GitObjectFormatSHA1, "a", 0o100644, "a")),
		testManifest(GitObjectFormatSHA256, testFileEntry(t, GitObjectFormatSHA256, "a", 0o100644, "a")),
	); err == nil {
		t.Error("DiffTrees accepted mismatched object formats")
	}
}
