//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

type slowToolRoots struct{ broker.PortalRoots }

func (s slowToolRoots) Reader(alias string, generation uint64) (broker.PortalReader, error) {
	reader, err := s.PortalRoots.Reader(alias, generation)
	if err != nil {
		return nil, err
	}
	return slowToolReader{PortalReader: reader}, nil
}

type slowToolReader struct{ broker.PortalReader }

func (s slowToolReader) HoldTools(ctx context.Context, fn func(readtools.FS) error) error {
	return s.PortalReader.HoldTools(ctx, func(fsys readtools.FS) error {
		return fn(slowToolFS{FS: fsys})
	})
}

type slowToolFS struct{ readtools.FS }

func (slowToolFS) Read(ctx context.Context, _ string, _ int) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestReadToolsStopAtDeadlineAndBudget(t *testing.T) {
	t.Run("deadline exceeds the call limit", checkToolDeadline)
	t.Run("result over the budget is truncated to the cap", checkToolBudget)
}

func checkToolDeadline(t *testing.T) {
	t.Helper()
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "guide.md"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newToolBrokerFixture(t, target, func(base broker.PortalRoots) broker.PortalRoots {
		return slowToolRoots{PortalRoots: base}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	results, err := f.execute(ctx, readtools.Limits{MaxResultBytes: 1024},
		brokerToolCall(t, "slow", string(leaf.ToolReadFile), "guide.md"))
	if results != nil || err == nil || !strings.Contains(err.Error(), readtools.DeadlineExceededMessage) {
		t.Fatalf("results=%v error=%v, want deadline_exceeded and no results", results, err)
	}
	payload := f.journal.lastPayload(t, broker.EventBrokerPortalToolsFailed)
	if payload["reason"] != "deadline_exceeded" {
		t.Fatalf("failed row reason = %v, want deadline_exceeded", payload["reason"])
	}
}

func checkToolBudget(t *testing.T) {
	t.Helper()
	target := t.TempDir()
	content := strings.Repeat("x", 400)
	if err := os.WriteFile(filepath.Join(target, "big.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newToolBrokerFixture(t, target, nil)
	results, err := f.execute(t.Context(), readtools.Limits{MaxResultBytes: 64},
		brokerToolCall(t, "big", string(leaf.ToolReadFile), "big.md"))
	if err != nil || len(results) != 1 {
		t.Fatalf("results=%v error=%v", results, err)
	}
	if len(results[0].Data) > 64 {
		t.Fatalf("result bytes = %d, want at most 64", len(results[0].Data))
	}
	read := decodeReadContent(t, results[0])
	if read == "" || len(read) >= len(content) || !strings.HasPrefix(content, read) {
		t.Fatalf("content was not truncated to a prefix: %q", read)
	}
	payload := f.journal.lastPayload(t, broker.EventBrokerPortalToolsCompleted)
	if payload["calls"] != 1.0 || payload["bytes"] == nil {
		t.Fatalf("completed payload = %v", payload)
	}
}

func TestReadToolsReadCurrentContentEachRound(t *testing.T) {
	target := t.TempDir()
	path := filepath.Join(target, "guide.md")
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newToolBrokerFixture(t, target, nil)
	first, err := f.execute(t.Context(), readtools.Limits{MaxResultBytes: 1024},
		brokerToolCall(t, "r1", string(leaf.ToolReadFile), "guide.md"))
	if err != nil || len(first) != 1 || decodeReadContent(t, first[0]) != "first" {
		t.Fatalf("first round = %v, %v", first, err)
	}
	if writeErr := os.WriteFile(path, []byte("second"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	second, err := f.execute(t.Context(), readtools.Limits{MaxResultBytes: 1024},
		brokerToolCall(t, "r2", string(leaf.ToolReadFile), "guide.md"))
	if err != nil || len(second) != 1 || decodeReadContent(t, second[0]) != "second" {
		t.Fatalf("second round = %v, %v", second, err)
	}
	if f.journal.permitCount() != 2 {
		t.Fatalf("permits = %d, want one per round", f.journal.permitCount())
	}
}

func TestBrokerReadsRefuseHardLinksAndMounts(t *testing.T) {
	target := t.TempDir()
	path := filepath.Join(target, "guide.md")
	if writeErr := os.WriteFile(path, []byte("secret"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	f := newToolBrokerFixture(t, target, nil)
	t.Run("hard link", func(t *testing.T) {
		checkBrokerHardLink(t, f, target, path)
	})
	t.Run("mount crossing", func(t *testing.T) {
		checkBrokerMountCrossing(t, f, target)
	})
}

func checkBrokerHardLink(t *testing.T, f *toolBrokerFixture, target, path string) {
	t.Helper()
	if err := os.Link(path, filepath.Join(target, "hard.md")); err != nil {
		t.Skipf("hard link creation unavailable: %v", err)
	}
	readReply := f.broker.Read(t.Context(), 42, broker.ReadRequest{
		Alias: "docs", GrantID: f.grantID, Path: "hard.md", Action: leaf.ActionKindRead,
	})
	if readReply.Reason != broker.ReasonNotRegular || readReply.Content != nil {
		t.Fatalf("Broker.Read hard link = %+v, want not_regular and no content", readReply)
	}
	assertToolPathDenied(t, f, "hard.md", "hard")
}

func checkBrokerMountCrossing(t *testing.T, f *toolBrokerFixture, target string) {
	t.Helper()
	mounted := filepath.Join(target, "mounted")
	if err := os.MkdirAll(mounted, 0o700); err != nil {
		t.Fatal(err)
	}
	cleanup, mountedOK := mountBrokerCrossing(t, mounted)
	if !mountedOK {
		return
	}
	defer cleanup()
	if err := os.WriteFile(filepath.Join(mounted, "secret.txt"), []byte("mounted"), 0o600); err != nil {
		t.Fatal(err)
	}
	readReply := f.broker.Read(t.Context(), 42, broker.ReadRequest{
		Alias: "docs", GrantID: f.grantID, Path: "mounted/secret.txt", Action: leaf.ActionKindRead,
	})
	if readReply.Reason != broker.ReasonNotRegular || readReply.Content != nil {
		t.Fatalf("Broker.Read mount = %+v, want not_regular and no content", readReply)
	}
	assertToolPathDenied(t, f, "mounted/secret.txt", "mount-read")
	results, err := f.execute(t.Context(), readtools.Limits{MaxResultBytes: 1024},
		brokerToolCall(t, "list-root", string(leaf.ToolListDirectory), "."))
	if err != nil || len(results) != 1 || !results[0].Success {
		t.Fatalf("root listing = %v, %v", results, err)
	}
	if strings.Contains(string(results[0].Data), `"mounted"`) {
		t.Fatalf("root listing included the mounted directory: %s", results[0].Data)
	}
	listed, err := f.execute(t.Context(), readtools.Limits{MaxResultBytes: 1024},
		brokerToolCall(t, "list-mount", string(leaf.ToolListDirectory), "mounted"))
	if err != nil || len(listed) != 1 || listed[0].Success || listed[0].Error == nil ||
		*listed[0].Error != readtools.PathDeniedMessage {
		t.Fatalf("mounted listing = %v, %v, want path denied", listed, err)
	}
}

func assertToolPathDenied(t *testing.T, f *toolBrokerFixture, path, id string) {
	t.Helper()
	results, err := f.execute(t.Context(), readtools.Limits{MaxResultBytes: 1024},
		brokerToolCall(t, id, string(leaf.ToolReadFile), path))
	if err != nil || len(results) != 1 || results[0].Success || results[0].Error == nil ||
		*results[0].Error != readtools.PathDeniedMessage {
		t.Fatalf("read tool %s = %v, %v, want path denied", path, results, err)
	}
}

func TestPortalGitResolvesActiveGeneration(t *testing.T) {
	t.Parallel()
	repo := newTestGitRepo(t)
	f := newToolBrokerFixture(t, repo, nil)
	f.portalRoots.gitRunner = newTestGitRunner(t, testGitTrustedDirs(t))
	ref := broker.PortalRef{Alias: "docs", Generation: f.generation, RepositoryID: "portal/docs"}
	git, err := f.portalRoots.Git(ref)
	if err != nil {
		t.Fatalf("Git(active ref): %v", err)
	}
	format, err := git.ObjectFormat(t.Context(), ref)
	if err != nil || format != "sha1" {
		t.Fatalf("ObjectFormat = %q, %v, want sha1", format, err)
	}
	commit, found, err := git.ReadRef(t.Context(), ref, "HEAD")
	if err != nil || !found || commit == "" {
		t.Fatalf("ReadRef(HEAD) = %q, %t, %v", commit, found, err)
	}
	refusals := map[string]broker.PortalRef{
		"stale generation": {Alias: "docs", Generation: f.generation + 1, RepositoryID: "portal/docs"},
		"wrong repository": {Alias: "docs", Generation: f.generation, RepositoryID: "portal/other"},
		"mismatched alias": {Alias: "other", Generation: f.generation, RepositoryID: "portal/docs"},
	}
	for name, bad := range refusals {
		_, gitErr := f.portalRoots.Git(bad)
		if !errors.Is(gitErr, broker.ErrPortalGitNotActive) || gitErr.Error() != "portal_git_not_active" {
			t.Fatalf("Git(%s) = %v, want %v", name, gitErr, broker.ErrPortalGitNotActive)
		}
		if strings.Contains(gitErr.Error(), repo) {
			t.Fatalf("Git refusal leaked the target path: %v", gitErr)
		}
	}
	if reply := f.broker.Deactivate(t.Context(), 42, "docs"); reply.Reason != "" {
		t.Fatalf("Deactivate = %+v", reply)
	}
	if _, gitErr := f.portalRoots.Git(ref); !errors.Is(gitErr, broker.ErrPortalGitNotActive) {
		t.Fatalf("Git(deactivated) = %v, want %v", gitErr, broker.ErrPortalGitNotActive)
	}
}

func TestDaemonStartRefusesOldGit(t *testing.T) {
	t.Parallel()
	binary := buildFakeOCIBinary(t)
	writeTestGitWrapper(t, filepath.Dir(binary), testGitOldVersion)
	root := shortTempDir(t)
	target := filepath.Join(root, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	config := writeDaemonConfig(t, root, fmt.Sprintf(
		"[system]\nroot = \".\"\n[[portals]]\nalias = \"docs\"\ntarget_path = %q\n", target))
	got := runExaix(t, binary, "daemon", "--config", config)
	if got.code != exitFailure || got.stdout != "" ||
		!strings.Contains(got.stderr, "daemon error: git_version_unsupported") {
		t.Fatalf("daemon start with old git = %+v, want exit 1 and git_version_unsupported", got)
	}
	journalPath := filepath.Join(root, ".exa", "journal.db")
	if rows, exists := journalHasAction(t, journalPath, daemon.EventDaemonReady); exists && rows != 0 {
		t.Fatalf("daemon.ready rows = %d, want none", rows)
	}
}
