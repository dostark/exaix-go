package broker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	pathpkg "path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type exportTestPortalGit struct {
	format        l0.GitObjectFormat
	configErr     error
	formatErr     error
	listErr       error
	treeOIDErr    error
	verifyBlobs   bool
	entries       []l0.GitTreeEntry
	trees         map[l0.GitOID][]l0.GitTreeEntry
	lists         map[l0.GitOID][]l0.GitTreeEntry
	treeOIDs      map[l0.GitOID]l0.GitOID
	blobs         map[l0.GitOID][]byte
	claimedSizes  map[l0.GitOID]int64
	checkConfigIn int
	treeOIDCalls  int
}

func (g *exportTestPortalGit) CheckConfig(context.Context, PortalRef) error {
	g.checkConfigIn++
	return g.configErr
}

func (g *exportTestPortalGit) ObjectFormat(context.Context, PortalRef) (l0.GitObjectFormat, error) {
	if g.formatErr != nil {
		return "", g.formatErr
	}
	if g.format == "" {
		return l0.GitObjectFormatSHA1, nil
	}
	return g.format, nil
}

func (g *exportTestPortalGit) ResolveBase(context.Context, PortalRef, string) (
	l0.GitObjectFormat, l0.GitOID, error,
) {
	return "", "", errors.New("unused ResolveBase")
}

func (g *exportTestPortalGit) ListTree(_ context.Context, _ PortalRef, commit l0.GitOID) (
	[]l0.GitTreeEntry, error,
) {
	if g.listErr != nil {
		return nil, g.listErr
	}
	if entries, ok := g.lists[commit]; ok {
		return slices.Clone(entries), nil
	}
	return slices.Clone(g.treeEntries(commit)), nil
}

func (g *exportTestPortalGit) treeEntries(commit l0.GitOID) []l0.GitTreeEntry {
	if entries, ok := g.trees[commit]; ok {
		return entries
	}
	return g.entries
}

func (g *exportTestPortalGit) ReadRef(context.Context, PortalRef, string) (l0.GitOID, bool, error) {
	return "", false, errors.New("unused ReadRef")
}

func (g *exportTestPortalGit) IsAncestor(
	context.Context, PortalRef, l0.GitOID, l0.GitOID,
) (bool, error) {
	return true, nil
}

func (g *exportTestPortalGit) HashBlob(
	context.Context, PortalRef, int64, io.Reader,
) (l0.GitOID, error) {
	return "", errors.New("unused HashBlob")
}

func (g *exportTestPortalGit) WriteTree(
	context.Context, PortalRef, []l0.GitTreeEntry,
) (l0.GitOID, error) {
	return "", errors.New("unused WriteTree")
}

func (g *exportTestPortalGit) CommitTree(
	context.Context, PortalRef, GitCommitInput,
) (l0.GitOID, error) {
	return "", errors.New("unused CommitTree")
}

func (g *exportTestPortalGit) DiffSummary(
	context.Context, PortalRef, l0.GitOID, l0.GitOID,
) ([]l0.DriftNoticeEntry, error) {
	return nil, errors.New("unused DiffSummary")
}

func (g *exportTestPortalGit) UpdateRef(
	context.Context, PortalRef, string, l0.GitOID, l0.GitOID,
) error {
	return errors.New("unused UpdateRef")
}

func (g *exportTestPortalGit) TreeOIDOfCommit(
	_ context.Context, _ PortalRef, commit l0.GitOID,
) (l0.GitOID, error) {
	g.treeOIDCalls++
	if g.treeOIDErr != nil {
		return "", g.treeOIDErr
	}
	if oid, ok := g.treeOIDs[commit]; ok {
		return oid, nil
	}
	return g.computeTreeOID(commit)
}

func (g *exportTestPortalGit) computeTreeOID(commit l0.GitOID) (l0.GitOID, error) {
	format := g.format
	if format == "" {
		format = l0.GitObjectFormatSHA1
	}
	rawEntries := g.treeEntries(commit)
	entries := make([]l0.TreeEntry, 0, len(rawEntries))
	for _, raw := range rawEntries {
		entry := l0.TreeEntry{Path: raw.Path, Kind: raw.Kind, Mode: raw.Mode, GitOID: raw.GitOID}
		if raw.Kind != l0.TreeEntryKindDir {
			data := g.blobs[raw.GitOID]
			entry.Size = int64(len(data))
			entry.SHA256 = exportTestDigest(data)
			if raw.Kind == l0.TreeEntryKindSymlink {
				entry.Target = string(data)
			}
			if raw.Kind == l0.TreeEntryKindFile && pathpkg.Base(raw.Path) == ".gitignore" {
				entry.Content = append([]byte(nil), data...)
			}
		}
		entries = append(entries, entry)
	}
	return l0.TreeObjectOID(l0.TreeManifest{ObjectFormat: format, Entries: entries})
}

func (g *exportTestPortalGit) ReadBlobs(
	_ context.Context, _ PortalRef, oids []l0.GitOID, visit BlobVisitor,
) error {
	for index, oid := range oids {
		data, ok := g.blobs[oid]
		if !ok {
			return ErrExportFailed
		}
		size, claimed := g.claimedSizes[oid]
		if !claimed {
			size = int64(len(data))
		}
		if err := visit(index, size, func(write func([]byte) error) error {
			return g.readContent(oid, data, write)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (g *exportTestPortalGit) readContent(oid l0.GitOID, data []byte, write func([]byte) error) error {
	for chunk := range slices.Chunk(data, 3) {
		if err := write(chunk); err != nil {
			return err
		}
	}
	if !g.verifyBlobs {
		return nil
	}
	if computed, err := l0.BlobOID(g.format, data); err != nil || computed != oid {
		return ErrExportFailed
	}
	return nil
}

type exportTestResolver struct {
	git PortalGit
	err error
}

func (r exportTestResolver) Git(PortalRef) (PortalGit, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.git, nil
}

type exportTestSink struct {
	entries []l0.TreeEntry
	data    map[string][]byte
}

func (s *exportTestSink) WriteEntry(
	_ context.Context, entry l0.TreeEntry, content func(func([]byte) error) error,
) error {
	var data []byte
	if content != nil {
		if err := content(func(chunk []byte) error {
			data = append(data, chunk...)
			return nil
		}); err != nil {
			return err
		}
	}
	if s.data == nil {
		s.data = map[string][]byte{}
	}
	s.entries = append(s.entries, entry)
	s.data[entry.Path] = data
	return nil
}

func newExportBroker(t *testing.T, git PortalGit, logger *slog.Logger) *Broker {
	t.Helper()
	return newExportBrokerWithResolver(t, exportTestResolver{git: git}, logger)
}

func newExportBrokerWithResolver(
	t *testing.T, resolver PortalGitResolver, logger *slog.Logger,
) *Broker {
	t.Helper()
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	b, err := New(Config{
		InstanceID:     "inst-git-export",
		Portals:        []schemas.PortalPermissions{{Alias: "docs", TargetPath: "/private/target"}},
		Policy:         newReadFixture(t).policy,
		Roots:          &portalRootProbe{},
		Journal:        &refusalJournal{ack: l1.JournalAck{Rows: 1}},
		Git:            resolver,
		IntentVerifier: stubIntentVerifier{},
		Clock:          func() time.Time { return time.Unix(100, 0).UTC() },
		NewID:          func() (string, error) { return "row-id", nil },
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return b
}

func exportTestRef() PortalRef {
	return PortalRef{Alias: "docs", Generation: 7, RepositoryID: "portal/docs"}
}

func exportTestBase(format l0.GitObjectFormat) l0.GitOID {
	length := 40
	if format == l0.GitObjectFormatSHA256 {
		length = 64
	}
	return l0.GitOID(strings.Repeat("a", length))
}

func exportTestDigest(content []byte) leaf.Digest {
	sum := sha256.Sum256(content)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func registerExportBlob(t *testing.T, git *exportTestPortalGit, content []byte) l0.GitOID {
	t.Helper()
	if git.format == "" {
		git.format = l0.GitObjectFormatSHA1
	}
	oid, err := l0.BlobOID(git.format, content)
	if err != nil {
		t.Fatal(err)
	}
	if git.blobs == nil {
		git.blobs = map[l0.GitOID][]byte{}
	}
	git.blobs[oid] = append([]byte(nil), content...)
	return oid
}

func exportTestFile(t *testing.T, git *exportTestPortalGit, path string, mode uint32, content []byte) l0.GitTreeEntry {
	t.Helper()
	return l0.GitTreeEntry{
		Path: path, Mode: mode, Kind: l0.TreeEntryKindFile,
		GitOID: registerExportBlob(t, git, content),
	}
}

func exportTestSymlink(t *testing.T, git *exportTestPortalGit, path, target string) l0.GitTreeEntry {
	t.Helper()
	return l0.GitTreeEntry{
		Path: path, Mode: 0o120000, Kind: l0.TreeEntryKindSymlink,
		GitOID: registerExportBlob(t, git, []byte(target)),
	}
}

func TestExportBaseOmitsGitAndUntracked(t *testing.T) {
	t.Parallel()
	base := l0.GitOID(strings.Repeat("a", 40))
	head := l0.GitOID(strings.Repeat("b", 40))
	git := &exportTestPortalGit{format: l0.GitObjectFormatSHA1}
	tracked := exportTestFile(t, git, "tracked.txt", 0o100644, []byte("base\n"))
	git.trees = map[l0.GitOID][]l0.GitTreeEntry{
		base: {tracked},
		head: {tracked, exportTestFile(t, git, ".env", 0o100644, []byte("secret\n"))},
	}
	sink := &exportTestSink{}
	exported, err := newExportBroker(t, git, nil).ExportBase(t.Context(), exportTestRef(), base, sink)
	if err != nil {
		t.Fatalf("ExportBase: %v", err)
	}
	if len(exported.Manifest.Entries) != 1 || exported.Manifest.Entries[0].Path != "tracked.txt" {
		t.Fatalf("manifest = %+v, want only tracked.txt", exported.Manifest.Entries)
	}
	for path := range sink.data {
		if path == ".env" || strings.Contains(path, ".git") {
			t.Fatalf("sink received %q", path)
		}
	}
	if _, found := sink.data["tracked.txt"]; !found {
		t.Fatal("sink did not receive tracked.txt")
	}
}

//nolint:gocognit // The hostile tree matrix keeps every refusal vector together.
func TestExportRefusesHostileTreeEntries(t *testing.T) {
	t.Parallel()
	format := l0.GitObjectFormatSHA1
	newGit := func() *exportTestPortalGit {
		return &exportTestPortalGit{format: format, blobs: map[l0.GitOID][]byte{}}
	}
	fileEntry := func(t *testing.T, git *exportTestPortalGit, path, content string) l0.GitTreeEntry {
		t.Helper()
		return exportTestFile(t, git, path, 0o100644, []byte(content))
	}

	cases := []struct {
		name  string
		setup func(t *testing.T, git *exportTestPortalGit)
		want  error
	}{
		{
			name: "gitlink",
			setup: func(_ *testing.T, git *exportTestPortalGit) {
				git.entries = []l0.GitTreeEntry{{
					Path: "sub", Mode: 0o160000, Kind: l0.TreeEntryKind("commit"),
					GitOID: l0.GitOID(strings.Repeat("c", 40)),
				}}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "wrong file mode",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				entry := fileEntry(t, git, "f", "x")
				entry.Mode = 0o100664
				git.entries = []l0.GitTreeEntry{entry}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "kind mode mismatch",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				entry := fileEntry(t, git, "f", "x")
				entry.Mode = 0o120000
				git.entries = []l0.GitTreeEntry{entry}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "traversal path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, "../escape", "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "absolute path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, "/etc/passwd", "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "dot component",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, "a/./b", "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "backslash path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, `a\b`, "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "nul path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, "a\x00b", "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "git directory spelling",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, ".GIT/config", "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "git short spelling",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, "git~1/config", "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "duplicate path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				entry := fileEntry(t, git, "a", "x")
				git.entries = []l0.GitTreeEntry{entry, entry}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "unsorted paths",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{
					fileEntry(t, git, "b", "x"), fileEntry(t, git, "a", "x"),
				}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "long component",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, strings.Repeat("a", 4097), "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "overlong total path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				path := strings.Repeat("a", 3000) + "/" + strings.Repeat("b", 3000)
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, path, "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "over-depth path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				path := strings.Repeat("a/", 64) + "b"
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, path, "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "unsafe unicode path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, "bad\u2028name", "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "invalid utf8 path",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{fileEntry(t, git, string([]byte{0xff}), "x")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "symlink escape",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{exportTestSymlink(t, git, "link", "../../outside")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "symlink cycle",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{
					exportTestSymlink(t, git, "a", "b"),
					exportTestSymlink(t, git, "b", "a"),
				}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "symlink over 40 hops",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				entries := make([]l0.GitTreeEntry, 0, 41)
				for i := range 41 {
					target := fmt.Sprintf("l%02d", i+1)
					if i == 40 {
						target = "target"
					}
					entries = append(entries, exportTestSymlink(t, git, fmt.Sprintf("l%02d", i), target))
				}
				git.entries = entries
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "gitignore symlink module",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{exportTestSymlink(t, git, ".gitmodules", "config")}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "overlong symlink target",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{exportTestSymlink(t, git, "link", strings.Repeat("a", 4097))}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "overlong symlink blob is not read",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				link := exportTestSymlink(t, git, "link", "target")
				git.claimedSizes = map[l0.GitOID]int64{link.GitOID: 4097}
				git.entries = []l0.GitTreeEntry{link}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "invalid utf8 symlink target",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{
					exportTestSymlink(t, git, "link", string([]byte{0xff})),
				}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "unsafe unicode symlink target",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{
					exportTestSymlink(t, git, "link", "bad\u0085target"),
				}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "bare repository base",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{
					fileEntry(t, git, "HEAD", "ref: refs/heads/main\n"),
					fileEntry(t, git, "objects/x", "x"), fileEntry(t, git, "refs/heads/main", "x"),
				}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "commondir repository base",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{
					fileEntry(t, git, "HEAD", "ref: refs/heads/main\n"),
					fileEntry(t, git, "commondir", "x\n"), fileEntry(t, git, "config.worktree", "[core]\n"),
					fileEntry(t, git, "x/config", "[core]\n"),
					fileEntry(t, git, "x/objects/k", "k"), fileEntry(t, git, "x/refs/k", "k"),
				}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "gitignore invalid utf8",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				git.entries = []l0.GitTreeEntry{
					exportTestFile(t, git, ".gitignore", 0o100644, []byte{0xff}),
				}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "gitignore over per file cap",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				content := bytes.Repeat([]byte("a"), l0.GitIgnoreBytesCap+1)
				git.entries = []l0.GitTreeEntry{
					exportTestFile(t, git, ".gitignore", 0o100644, content),
				}
			},
			want: ErrTreeEntryLimit,
		},
		{
			name: "gitignore over total cap",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				content := bytes.Repeat([]byte("a"), 250<<10)
				entries := make([]l0.GitTreeEntry, 0, 5)
				for i := range 5 {
					path := fmt.Sprintf("d%d/.gitignore", i)
					entries = append(entries, exportTestFile(t, git, path, 0o100644, content))
				}
				git.entries = entries
			},
			want: ErrTreeEntryLimit,
		},
		{
			name: "gitignore content mismatch",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				listed := registerExportBlob(t, git, []byte("expected\n"))
				git.blobs[listed] = []byte("tampered\n")
				git.entries = []l0.GitTreeEntry{{
					Path: ".gitignore", Mode: 0o100644, Kind: l0.TreeEntryKindFile, GitOID: listed,
				}}
			},
			want: ErrUnsupportedTreeEntry,
		},
		{
			name: "entry cap",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				entries := make([]l0.GitTreeEntry, 0, l0.TreeEntryCap+1)
				for i := range l0.TreeEntryCap + 1 {
					entries = append(entries, l0.GitTreeEntry{
						Path: fmt.Sprintf("f%05d", i), Mode: 0o100644,
						Kind: l0.TreeEntryKindFile, GitOID: l0.GitOID(strings.Repeat("a", 40)),
					})
				}
				git.entries = entries
			},
			want: ErrTreeEntryLimit,
		},
		{
			name: "byte cap",
			setup: func(t *testing.T, git *exportTestPortalGit) {
				t.Helper()
				first, second := fileEntry(t, git, "a", "x"), fileEntry(t, git, "b", "y")
				git.claimedSizes = map[l0.GitOID]int64{first.GitOID: 1, second.GitOID: l0.TreeBytesCap}
				git.entries = []l0.GitTreeEntry{first, second}
			},
			want: ErrTreeBytesExceeded,
		},
		{
			name: "list tree error",
			setup: func(_ *testing.T, git *exportTestPortalGit) {
				git.listErr = errors.New("git failed")
			},
			want: ErrExportFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git := newGit()
			tc.setup(t, git)
			sink := &exportTestSink{}
			exported, err := newExportBroker(t, git, nil).ExportBase(
				t.Context(), exportTestRef(), exportTestBase(git.format), sink)
			if !errors.Is(err, tc.want) || err.Error() != tc.want.Error() {
				t.Fatalf("ExportBase error = %v, want %v", err, tc.want)
			}
			if exported.Commit != "" || exported.TreeOID != "" || exported.ObjectFormat != "" ||
				exported.Manifest.Entries != nil || exported.Bytes != 0 || exported.Entries != 0 {
				t.Fatalf("failed export returned partial result: %+v", exported)
			}
			assertNoSinkWrite(t, sink, tc.want)
		})
	}
}

// assertNoSinkWrite requires a refusal before the first write. Only the byte cap refuses during the writes.
func assertNoSinkWrite(t *testing.T, sink *exportTestSink, refusal error) {
	t.Helper()
	if len(sink.entries) != 0 && !errors.Is(refusal, ErrTreeBytesExceeded) {
		t.Fatalf("refused export wrote %d sink entries, want none", len(sink.entries))
	}
}

func TestExportAcceptsBaseMarkers(t *testing.T) {
	t.Parallel()
	for _, paths := range [][]string{
		{"config/app.yml"},
		{"config"},
		{"HEAD", "objects/x"},
		{"HEAD", "refs/x"},
		{"objects/x", "refs/x"},
		{"HEAD"},
		{"commondir"},
		{"commondir", "objects/x", "refs/x"},
	} {
		t.Run(strings.Join(paths, " "), func(t *testing.T) {
			t.Parallel()
			git := &exportTestPortalGit{format: l0.GitObjectFormatSHA1}
			for _, path := range paths {
				git.entries = append(git.entries, exportTestFile(t, git, path, 0o100644, []byte("x")))
			}
			sink := &exportTestSink{}
			exported, err := newExportBroker(t, git, nil).ExportBase(
				t.Context(), exportTestRef(), exportTestBase(git.format), sink)
			if err != nil || exported.Entries != len(paths) || len(sink.entries) != len(paths) {
				t.Fatalf("ExportBase = %d entries, %d written, %v, want %d entries",
					exported.Entries, len(sink.entries), err, len(paths))
			}
		})
	}
}

func TestExportPopulatesGitIgnoreContent(t *testing.T) {
	t.Parallel()
	git := &exportTestPortalGit{format: l0.GitObjectFormatSHA1}
	ignore := []byte("build/\n!build/keep.txt\n")
	git.entries = []l0.GitTreeEntry{
		exportTestFile(t, git, ".gitignore", 0o100644, ignore),
		exportTestFile(t, git, "src/a.txt", 0o100644, []byte("alpha\n")),
	}
	sink := &exportTestSink{}
	exported, err := newExportBroker(t, git, nil).ExportBase(
		t.Context(), exportTestRef(), l0.GitOID(strings.Repeat("a", 40)), sink)
	if err != nil {
		t.Fatalf("ExportBase: %v", err)
	}
	var ignored l0.TreeEntry
	for _, entry := range exported.Manifest.Entries {
		if entry.Path == ".gitignore" {
			ignored = entry
		}
	}
	if ignored.Path == "" {
		t.Fatal("export omitted .gitignore")
	}
	if !bytes.Equal(ignored.Content, ignore) || ignored.Size != int64(len(ignore)) ||
		ignored.SHA256 != exportTestDigest(ignore) {
		t.Fatalf(".gitignore entry = %+v", ignored)
	}
	blob, blobErr := l0.BlobOID(l0.GitObjectFormatSHA1, ignore)
	if blobErr != nil || ignored.GitOID != blob {
		t.Fatalf(".gitignore GitOID = %q, %v, want %q", ignored.GitOID, blobErr, blob)
	}
	if string(sink.data[".gitignore"]) != string(ignore) {
		t.Fatalf("sink .gitignore = %q, want %q", sink.data[".gitignore"], ignore)
	}
	checkGitIgnoreRefusalCases(t, exportTestRef())
}

func checkGitIgnoreRefusalCases(t *testing.T, ref PortalRef) {
	t.Helper()
	for _, tc := range []struct {
		name    string
		content []byte
		want    error
	}{
		{name: "invalid utf8", content: []byte{0xff}, want: ErrUnsupportedTreeEntry},
		{
			name: "over cap", content: bytes.Repeat([]byte("a"), l0.GitIgnoreBytesCap+1),
			want: ErrTreeEntryLimit,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bad := &exportTestPortalGit{format: l0.GitObjectFormatSHA1}
			bad.entries = []l0.GitTreeEntry{
				exportTestFile(t, bad, ".gitignore", 0o100644, tc.content),
			}
			_, err := newExportBroker(t, bad, nil).ExportBase(
				t.Context(), ref, exportTestBase(bad.format), &exportTestSink{})
			if !errors.Is(err, tc.want) {
				t.Fatalf("ExportBase error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestExportStreamsAndHashesBlobs(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			checkExportStreamsFormat(t, format)
		})
	}
	t.Run("mismatched blob oid refuses", func(t *testing.T) {
		t.Parallel()
		checkExportMismatchedBlob(t)
	})
}

func checkExportStreamsFormat(t *testing.T, format l0.GitObjectFormat) {
	t.Helper()
	git := &exportTestPortalGit{format: format, verifyBlobs: true}
	fileData := []byte("streamed file bytes\n")
	execData := []byte("#!/bin/sh\necho stream\n")
	git.entries = []l0.GitTreeEntry{
		exportTestFile(t, git, "a.txt", 0o100644, fileData),
		exportTestFile(t, git, "bin.sh", 0o100755, execData),
	}
	sink := &exportTestSink{}
	exported, err := newExportBroker(t, git, nil).ExportBase(
		t.Context(), exportTestRef(), exportTestBase(git.format), sink)
	if err != nil {
		t.Fatalf("ExportBase: %v", err)
	}
	if exported.ObjectFormat != format || exported.Entries != 2 ||
		exported.Bytes != int64(len(fileData)+len(execData)) {
		t.Fatalf("export header = %+v", exported)
	}
	wantData := map[string][]byte{"a.txt": fileData, "bin.sh": execData}
	for _, entry := range exported.Manifest.Entries {
		checkStreamedEntry(t, format, entry, wantData[entry.Path], sink.data[entry.Path])
	}
}

func checkStreamedEntry(t *testing.T, format l0.GitObjectFormat, entry l0.TreeEntry, want, got []byte) {
	t.Helper()
	if entry.Size != int64(len(want)) || entry.SHA256 != exportTestDigest(want) {
		t.Errorf("%s metadata = %+v", entry.Path, entry)
	}
	blob, blobErr := l0.BlobOID(format, want)
	if blobErr != nil || entry.GitOID != blob {
		t.Errorf("%s GitOID = %q, %v, want %q", entry.Path, entry.GitOID, blobErr, blob)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s sink content = %q, want %q", entry.Path, got, want)
	}
}

func checkExportMismatchedBlob(t *testing.T) {
	t.Helper()
	git := &exportTestPortalGit{
		format: l0.GitObjectFormatSHA1, verifyBlobs: true, blobs: map[l0.GitOID][]byte{},
	}
	wrongOID, err := l0.BlobOID(l0.GitObjectFormatSHA1, []byte("other\n"))
	if err != nil {
		t.Fatal(err)
	}
	git.blobs[wrongOID] = []byte("actual\n")
	git.entries = []l0.GitTreeEntry{{
		Path: "a.txt", Mode: 0o100644, Kind: l0.TreeEntryKindFile, GitOID: wrongOID,
	}}
	_, err = newExportBroker(t, git, nil).ExportBase(
		t.Context(), exportTestRef(), exportTestBase(git.format), &exportTestSink{})
	if !errors.Is(err, ErrExportFailed) {
		t.Fatalf("ExportBase(mismatched oid) = %v, want %v", err, ErrExportFailed)
	}
}

func TestExportRefusalLogsReasonWithoutPath(t *testing.T) {
	t.Parallel()
	t.Run("config refusal", func(t *testing.T) {
		t.Parallel()
		checkExportConfigRefusalLog(t)
	})
	t.Run("hostile entry refusal", func(t *testing.T) {
		t.Parallel()
		checkExportHostileRefusalLog(t)
	})
	t.Run("inactive portal", func(t *testing.T) {
		t.Parallel()
		checkExportInactivePortal(t)
	})
}

func checkExportConfigRefusalLog(t *testing.T) {
	t.Helper()
	var log bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&log, nil))
	git := &exportTestPortalGit{configErr: l0.ErrPortalGitConfigUnsafe}
	_, err := newExportBroker(t, git, logger).ExportBase(
		t.Context(), exportTestRef(), l0.GitOID(strings.Repeat("a", 40)), &exportTestSink{})
	if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
		t.Fatalf("ExportBase error = %v, want %v", err, l0.ErrPortalGitConfigUnsafe)
	}
	assertExportLog(t, log.String(),
		`"level":"WARN"`, `"msg":"portal.git.export_refused"`, `"reason":"portal_git_config_unsafe"`)
	assertNoExportLogSecrets(t, log.String(), "/private", "target", "docs", "secret")
}

func checkExportHostileRefusalLog(t *testing.T) {
	t.Helper()
	var log bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&log, nil))
	git := &exportTestPortalGit{format: l0.GitObjectFormatSHA1}
	git.entries = []l0.GitTreeEntry{exportTestFile(t, git, "secret-entry-name", 0o100644,
		[]byte("secret-blob-content"))}
	git.entries[0].Path = "../secret-entry-name"
	_, err := newExportBroker(t, git, logger).ExportBase(
		t.Context(), exportTestRef(), l0.GitOID(strings.Repeat("a", 40)), &exportTestSink{})
	if !errors.Is(err, ErrUnsupportedTreeEntry) {
		t.Fatalf("ExportBase error = %v, want %v", err, ErrUnsupportedTreeEntry)
	}
	assertExportLog(t, log.String(),
		`"level":"WARN"`, `"msg":"portal.git.export_refused"`, `"reason":"unsupported_tree_entry"`)
	assertNoExportLogSecrets(t, log.String(), "secret-entry-name", "secret-blob-content", "/private")
}

func assertNoExportLogSecrets(t *testing.T, log string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(log, secret) {
			t.Errorf("log leaked %q: %s", secret, log)
		}
	}
}

func checkExportInactivePortal(t *testing.T) {
	t.Helper()
	for name, resolver := range map[string]PortalGitResolver{
		"resolver error": exportTestResolver{err: ErrPortalGitNotActive},
		"nil git port":   exportTestResolver{},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var log bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&log, nil))
			_, err := newExportBrokerWithResolver(t, resolver, logger).ExportBase(
				t.Context(), exportTestRef(), l0.GitOID(strings.Repeat("a", 40)), &exportTestSink{})
			if !errors.Is(err, ErrPortalGitNotActive) || err.Error() != ErrPortalGitNotActive.Error() {
				t.Fatalf("ExportBase(inactive) = %v, want %v", err, ErrPortalGitNotActive)
			}
			assertExportLog(t, log.String(),
				`"level":"WARN"`, `"msg":"portal.git.export_refused"`,
				`"reason":"portal_git_not_active"`)
			assertNoExportLogSecrets(t, log.String(), "/private", "target", "docs", "secret")
		})
	}
}

func TestExportRefusesTreeOIDMismatch(t *testing.T) {
	t.Parallel()
	t.Run("subset tree refuses before sink writes", func(t *testing.T) {
		t.Parallel()
		git := &exportTestPortalGit{format: l0.GitObjectFormatSHA1}
		base := exportTestBase(git.format)
		first := exportTestFile(t, git, "a.txt", 0o100644, []byte("alpha\n"))
		second := exportTestFile(t, git, "b.txt", 0o100644, []byte("beta\n"))
		git.trees = map[l0.GitOID][]l0.GitTreeEntry{base: {first, second}}
		git.lists = map[l0.GitOID][]l0.GitTreeEntry{base: {first}}
		sink := &exportTestSink{}
		exported, err := newExportBroker(t, git, nil).ExportBase(
			t.Context(), exportTestRef(), base, sink)
		if !errors.Is(err, ErrExportFailed) || err.Error() != ErrExportFailed.Error() {
			t.Fatalf("ExportBase(subset tree) = %v, want %v", err, ErrExportFailed)
		}
		if exported.Commit != "" || exported.TreeOID != "" || exported.Entries != 0 ||
			exported.Bytes != 0 || exported.Manifest.Entries != nil {
			t.Fatalf("failed export returned partial result: %+v", exported)
		}
		if len(sink.entries) != 0 || len(sink.data) != 0 {
			t.Fatalf("failed export wrote sink entries: %+v", sink)
		}
		if git.treeOIDCalls != 1 {
			t.Fatalf("TreeOIDOfCommit calls = %d, want 1", git.treeOIDCalls)
		}
	})
	t.Run("tree oid read failure refuses export", func(t *testing.T) {
		t.Parallel()
		git := &exportTestPortalGit{
			format:     l0.GitObjectFormatSHA1,
			treeOIDErr: errors.New("tree lookup failed"),
		}
		git.entries = []l0.GitTreeEntry{
			exportTestFile(t, git, "a.txt", 0o100644, []byte("alpha\n")),
		}
		sink := &exportTestSink{}
		_, err := newExportBroker(t, git, nil).ExportBase(
			t.Context(), exportTestRef(), exportTestBase(git.format), sink)
		if !errors.Is(err, ErrExportFailed) {
			t.Fatalf("ExportBase(tree oid error) = %v, want %v", err, ErrExportFailed)
		}
		if len(sink.entries) != 0 {
			t.Fatalf("failed export wrote sink entries: %+v", sink.entries)
		}
	})
}

func TestExportSymlinkHopBoundary(t *testing.T) {
	t.Parallel()
	chainEntries := func(t *testing.T, git *exportTestPortalGit, count int) []l0.GitTreeEntry {
		t.Helper()
		entries := make([]l0.GitTreeEntry, 0, count)
		for index := range count {
			target := fmt.Sprintf("l%02d", index+1)
			if index+1 == count {
				target = "target.txt"
			}
			entries = append(entries, exportTestSymlink(
				t, git, fmt.Sprintf("l%02d", index), target))
		}
		return entries
	}
	t.Run("40 hops accepted", func(t *testing.T) {
		t.Parallel()
		git := &exportTestPortalGit{format: l0.GitObjectFormatSHA1}
		git.entries = chainEntries(t, git, 40)
		sink := &exportTestSink{}
		exported, err := newExportBroker(t, git, nil).ExportBase(
			t.Context(), exportTestRef(), exportTestBase(git.format), sink)
		if err != nil {
			t.Fatalf("ExportBase(40 hops) = %v, want nil", err)
		}
		if exported.Entries != 40 || len(exported.Manifest.Entries) != 40 || len(sink.entries) != 40 {
			t.Fatalf("ExportBase(40 hops) entries=%d manifest=%d sink=%d, want 40",
				exported.Entries, len(exported.Manifest.Entries), len(sink.entries))
		}
	})
	t.Run("41 hops refused", func(t *testing.T) {
		t.Parallel()
		git := &exportTestPortalGit{format: l0.GitObjectFormatSHA1}
		git.entries = chainEntries(t, git, 41)
		sink := &exportTestSink{}
		exported, err := newExportBroker(t, git, nil).ExportBase(
			t.Context(), exportTestRef(), exportTestBase(git.format), sink)
		if !errors.Is(err, ErrUnsupportedTreeEntry) {
			t.Fatalf("ExportBase(41 hops) = %v, want %v", err, ErrUnsupportedTreeEntry)
		}
		if exported.Entries != 0 || len(sink.entries) != 0 {
			t.Fatalf("failed export wrote entries: exported=%+v sink=%d", exported, len(sink.entries))
		}
	})
}

func assertExportLog(t *testing.T, log string, fields ...string) {
	t.Helper()
	for _, field := range fields {
		if !strings.Contains(log, field) {
			t.Errorf("missing %s in %s", field, log)
		}
	}
}
