package gitport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

func treeEntryForTest(
	t *testing.T, path string, kind l0.TreeEntryKind, mode uint32, blob l0.GitOID,
) l0.GitTreeEntry {
	t.Helper()
	return l0.GitTreeEntry{Path: path, Kind: kind, Mode: mode, GitOID: blob}
}

//nolint:gocognit // The mktree test checks nested, executable and symlink entries together.
func TestMktreeMatchesGoTreeOID(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			repo := newRealRepo(t, format)
			port := realPort(t, repo)
			files := []struct {
				path string
				kind l0.TreeEntryKind
				mode uint32
				body []byte
			}{
				{"a.txt", l0.TreeEntryKindFile, 0o100644, []byte("alpha\n")},
				{"bin/run.sh", l0.TreeEntryKindFile, 0o100755, []byte("#!/bin/sh\n")},
				{"dir/link", l0.TreeEntryKindSymlink, 0o120000, []byte("a.txt")},
				{"dir/sub/file.txt", l0.TreeEntryKindFile, 0o100644, []byte("nested\n")},
			}
			entries := make([]l0.GitTreeEntry, 0, len(files))
			manifestEntries := make([]l0.TreeEntry, 0, len(files))
			for _, file := range files {
				oid, err := port.HashBlob(t.Context(), int64(len(file.body)), bytes.NewReader(file.body))
				if err != nil {
					t.Fatalf("HashBlob(%s): %v", file.path, err)
				}
				want, err := l0.BlobOID(format, file.body)
				if err != nil || oid != want {
					t.Fatalf("HashBlob(%s) = %q, %v; want %q", file.path, oid, err, want)
				}
				entries = append(entries, treeEntryForTest(t, file.path, file.kind, file.mode, oid))
				manifestEntry := l0.TreeEntry{
					Path: file.path, Kind: file.kind, Mode: file.mode,
					Size: int64(len(file.body)), GitOID: oid, SHA256: digestOf(file.body),
				}
				if file.kind == l0.TreeEntryKindSymlink {
					manifestEntry.Target = string(file.body)
				}
				manifestEntries = append(manifestEntries, manifestEntry)
			}
			slices.SortFunc(entries, func(left, right l0.GitTreeEntry) int {
				return strings.Compare(left.Path, right.Path)
			})
			got, err := port.WriteTree(t.Context(), entries)
			if err != nil {
				t.Fatalf("WriteTree: %v", err)
			}
			want, err := l0.TreeObjectOID(l0.TreeManifest{ObjectFormat: format, Entries: manifestEntries})
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("WriteTree = %q, want %q", got, want)
			}
			if ref := gitIn(t, repo, nil, "rev-parse", string(got)+"^{tree}"); ref != string(got) {
				t.Fatalf("git resolved tree to %q, want %q", ref, got)
			}
		})
	}

	t.Run("rejects invalid tree entry sets", func(t *testing.T) {
		t.Parallel()
		repo := newRealRepo(t, l0.GitObjectFormatSHA1)
		port := realPort(t, repo)
		blob := gitIn(t, repo, []byte("x"), "hash-object", "-w", "--stdin")
		cases := map[string][]l0.GitTreeEntry{
			"unsorted": {
				treeEntryForTest(t, "b.txt", l0.TreeEntryKindFile, 0o100644, l0.GitOID(blob)),
				treeEntryForTest(t, "a.txt", l0.TreeEntryKindFile, 0o100644, l0.GitOID(blob)),
			},
			"gitlink": {
				treeEntryForTest(t, "sub", l0.TreeEntryKindFile, 0o160000, l0.GitOID(blob)),
			},
			"bad mode": {
				treeEntryForTest(t, "a.txt", l0.TreeEntryKindFile, 0o100600, l0.GitOID(blob)),
			},
			"dot segment": {
				treeEntryForTest(t, "../escape", l0.TreeEntryKindFile, 0o100644, l0.GitOID(blob)),
			},
		}
		for name, entries := range cases {
			if _, err := port.WriteTree(t.Context(), entries); err == nil {
				t.Errorf("%s accepted", name)
			}
		}
	})
}

// wrongMktreeRunner runs real Git and replaces the output of the numbered mktree calls.
// Git creates subtrees before the root tree.
type wrongMktreeRunner struct {
	gitRunner
	replies map[int]l0.GitOID
	calls   int
}

func (r *wrongMktreeRunner) RunStream(
	ctx context.Context, req hostexec.StreamRequest,
) (l1.RawProcessOutput, error) {
	if !slices.Contains(req.Args, "mktree") {
		return r.gitRunner.RunStream(ctx, req)
	}
	r.calls++
	reply, replaced := r.replies[r.calls]
	if !replaced {
		return r.gitRunner.RunStream(ctx, req)
	}
	return l1.RawProcessOutput{}, req.OnStdout([]byte(string(reply) + "\n"))
}

//nolint:gocognit // The test checks the control, subtree and root replies in both object formats.
func TestWriteTreeRefusesWrongMktreeOID(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			repo := newRealRepo(t, format)
			blob := mustBlob(t, repo, "x")
			entries := []l0.GitTreeEntry{
				treeEntryForTest(t, "a.txt", l0.TreeEntryKindFile, 0o100644, blob),
				treeEntryForTest(t, "dir/b.txt", l0.TreeEntryKindFile, 0o100644, blob),
			}
			root, err := l0.GitEntriesTreeOID(format, entries)
			if err != nil {
				t.Fatal(err)
			}
			wrong, err := l0.GitEntriesTreeOID(format, entries[:1])
			if err != nil {
				t.Fatal(err)
			}
			write := func(replies map[int]l0.GitOID) (l0.GitOID, error) {
				port := realPort(t, repo)
				runner := &wrongMktreeRunner{gitRunner: port.runner, replies: replies}
				port.runner = runner
				got, writeErr := port.WriteTree(t.Context(), entries)
				if len(replies) == 0 && runner.calls != 2 {
					t.Fatalf("mktree calls = %d, want the subtree and the root", runner.calls)
				}
				return got, writeErr
			}
			if got, err := write(nil); err != nil || got != root {
				t.Fatalf("WriteTree = %q, %v, want %q", got, err, root)
			}
			// The second reply hides the wrong subtree from the root check.
			for name, replies := range map[string]map[int]l0.GitOID{
				"subtree": {1: wrong, 2: root},
				"root":    {2: wrong},
			} {
				if got, err := write(replies); !errors.Is(err, errGitOperation) || got != "" {
					t.Errorf("wrong %s: WriteTree = %q, %v, want a refusal", name, got, err)
				}
			}
		})
	}
}

func TestFixWriteTreeAcceptsTrackedGitIgnore(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			repo := newRealRepo(t, format)
			port := realPort(t, repo)
			files := map[string]string{
				".gitignore": "/build/\n", "docs/.gitignore": "*.tmp\n", "docs/a.md": "text\n",
			}
			entries := make([]l0.GitTreeEntry, 0, len(files))
			for _, path := range slices.Sorted(maps.Keys(files)) {
				writeRepoFile(t, repo, path, files[path], 0o644)
				oid, err := l0.BlobOID(format, []byte(files[path]))
				if err != nil {
					t.Fatal(err)
				}
				entries = append(entries, treeEntryForTest(t, path, l0.TreeEntryKindFile, 0o100644, oid))
			}
			commit := commitRepo(t, repo, "base")
			got, err := port.WriteTree(t.Context(), entries)
			if err != nil {
				t.Fatalf("WriteTree: %v", err)
			}
			if want := gitIn(t, repo, nil, "rev-parse", commit+"^{tree}"); string(got) != want {
				t.Fatalf("WriteTree = %q, want %q", got, want)
			}
		})
	}
}

func TestCommitStreamsAndRejectsShortRead(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	port := realPort(t, repo)
	content := []byte("streamed content\n")
	got, err := port.HashBlob(t.Context(), int64(len(content)), bytes.NewReader(content))
	if err != nil {
		t.Fatalf("HashBlob: %v", err)
	}
	want, err := l0.BlobOID(l0.GitObjectFormatSHA1, content)
	if err != nil || got != want {
		t.Fatalf("HashBlob = %q, %v; want %q", got, err, want)
	}
	if exist := gitIn(t, repo, nil, "cat-file", "-e", string(got)); exist != "" {
		t.Fatalf("cat-file -e output = %q", exist)
	}

	empty, err := port.HashBlob(t.Context(), 0, strings.NewReader(""))
	if err != nil {
		t.Fatalf("HashBlob(empty): %v", err)
	}
	wantEmpty, _ := l0.BlobOID(l0.GitObjectFormatSHA1, nil)
	if empty != wantEmpty {
		t.Fatalf("HashBlob(empty) = %q, want %q", empty, wantEmpty)
	}

	if _, err := port.HashBlob(t.Context(), int64(len(content))+4, bytes.NewReader(content)); err == nil {
		t.Fatal("short read accepted")
	}
	if _, err := port.HashBlob(t.Context(), int64(len(content)), io.MultiReader(
		bytes.NewReader(content), bytes.NewReader([]byte("extra")))); err == nil {
		t.Fatal("over-cap content accepted")
	}
	if _, err := port.HashBlob(t.Context(), -1, bytes.NewReader(content)); err == nil {
		t.Fatal("negative size accepted")
	}
}

func TestCommitTreeAndUpdateRef(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	writeRepoFile(t, repo, "base.txt", "base\n", 0o644)
	base := commitRepo(t, repo, "base")
	port := realPort(t, repo)
	blob, err := port.HashBlob(t.Context(), 6, strings.NewReader("change"))
	if err != nil {
		t.Fatal(err)
	}
	tree, err := port.WriteTree(t.Context(), []l0.GitTreeEntry{
		treeEntryForTest(t, "base.txt", l0.TreeEntryKindFile, 0o100644, mustBlob(t, repo, "base\n")),
		treeEntryForTest(t, "new.txt", l0.TreeEntryKindFile, 0o100644, blob),
	})
	if err != nil {
		t.Fatal(err)
	}
	message := broker.CommitMessage("Plan", 1, "Step title", "run-1", "request-1",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	commit, err := port.CommitTree(t.Context(), broker.GitCommitInput{
		TreeOID: tree, Parent: l0.GitOID(base), Message: message,
		AuthorName: "Exaix", AuthorEmail: "exaix@localhost",
		CommitterName: "Exaix", CommitterEmail: "exaix@localhost",
		AuthorDate: "2026-03-04T05:06:07Z", CommitterDate: "2026-03-04T05:06:07Z",
	})
	if err != nil {
		t.Fatalf("CommitTree: %v", err)
	}
	parents := gitIn(t, repo, nil, "rev-list", "--parents", "-n", "1", string(commit))
	if !strings.HasSuffix(parents, " "+base) {
		t.Fatalf("parents = %q, want parent %s", parents, base)
	}
	if got := gitIn(t, repo, nil, "cat-file", "-p", string(commit)); !strings.Contains(got, "Exaix-Run: run-1/1") ||
		!strings.Contains(got, "Exaix-Request: request-1") {
		t.Fatalf("commit body = %q", got)
	}
	ref := "refs/heads/factory/run-1"
	if err := port.UpdateRef(t.Context(), ref, commit, l0.ZeroGitOID(l0.GitObjectFormatSHA1)); err != nil {
		t.Fatalf("UpdateRef: %v", err)
	}
	if got := gitIn(t, repo, nil, "rev-parse", ref); got != string(commit) {
		t.Fatalf("ref = %q, want %q", got, commit)
	}
	if err := port.UpdateRef(
		t.Context(), ref, commit, l0.ZeroGitOID(l0.GitObjectFormatSHA1),
	); !errors.Is(err, errGitOperation) {
		t.Fatalf("moved ref error = %v, want git operation refusal", err)
	}
}

//nolint:tparallel // Subtests share the real Git repository fixture.
func TestCommitTreeRejectsMalformedMessageLineCount(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	writeRepoFile(t, repo, "base.txt", "base\n", 0o644)
	base := commitRepo(t, repo, "base")
	port := realPort(t, repo)
	tree, err := port.WriteTree(t.Context(), []l0.GitTreeEntry{
		treeEntryForTest(t, "base.txt", l0.TreeEntryKindFile, 0o100644,
			mustBlob(t, repo, "base\n")),
	})
	if err != nil {
		t.Fatal(err)
	}
	valid := broker.CommitMessage("Plan", 1, "Step title", "run-1", "request-1",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	validLines := strings.Split(strings.TrimSuffix(valid, "\n"), "\n")
	if len(validLines) != 5 {
		t.Fatalf("valid message lines = %d, want 5", len(validLines))
	}
	cases := map[string]string{
		"two lines":   strings.Join(validLines[:2], "\n") + "\n",
		"three lines": strings.Join(validLines[:3], "\n") + "\n",
		"four lines":  strings.Join(validLines[:4], "\n") + "\n",
		"six lines":   "extra\n" + valid,
	}
	for name, message := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := port.CommitTree(t.Context(), broker.GitCommitInput{
				TreeOID: tree, Parent: l0.GitOID(base), Message: message,
				AuthorName: "Exaix", AuthorEmail: "exaix@localhost",
				CommitterName: "Exaix", CommitterEmail: "exaix@localhost",
				AuthorDate: "2026-03-04T05:06:07Z", CommitterDate: "2026-03-04T05:06:07Z",
			}); !errors.Is(err, ErrCommitMessageInvalid) {
				t.Fatalf("CommitTree error = %v, want ErrCommitMessageInvalid", err)
			}
		})
	}
}

func mustBlob(t *testing.T, repo, content string) l0.GitOID {
	t.Helper()
	return l0.GitOID(gitIn(t, repo, []byte(content), "hash-object", "-w", "--stdin"))
}
