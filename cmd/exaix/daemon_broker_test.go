//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/gitport"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

type slowToolRoots struct{ broker.PortalRoots }

func (s slowToolRoots) Hold(
	ctx context.Context, alias string, generation uint64, fn func(broker.PortalFS) error,
) error {
	return s.PortalRoots.Hold(ctx, alias, generation, func(fsys broker.PortalFS) error {
		return fn(slowToolFS{PortalFS: fsys})
	})
}

type slowToolFS struct{ broker.PortalFS }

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
	results, err := f.execute(ctx, broker.ToolLimits{MaxResultBytes: 1024},
		brokerToolCall(t, "slow", string(leaf.ToolReadFile), "guide.md"))
	if results != nil || err == nil || !strings.Contains(err.Error(), broker.DeadlineExceededMessage) {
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
	results, err := f.execute(t.Context(), broker.ToolLimits{MaxResultBytes: 64},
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
	first, err := f.execute(t.Context(), broker.ToolLimits{MaxResultBytes: 1024},
		brokerToolCall(t, "r1", string(leaf.ToolReadFile), "guide.md"))
	if err != nil || len(first) != 1 || decodeReadContent(t, first[0]) != "first" {
		t.Fatalf("first round = %v, %v", first, err)
	}
	if writeErr := os.WriteFile(path, []byte("second"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	second, err := f.execute(t.Context(), broker.ToolLimits{MaxResultBytes: 1024},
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
	results, err := f.execute(t.Context(), broker.ToolLimits{MaxResultBytes: 1024},
		brokerToolCall(t, "list-root", string(leaf.ToolListDirectory), "."))
	if err != nil || len(results) != 1 || !results[0].Success {
		t.Fatalf("root listing = %v, %v", results, err)
	}
	if strings.Contains(string(results[0].Data), `"mounted"`) {
		t.Fatalf("root listing included the mounted directory: %s", results[0].Data)
	}
	listed, err := f.execute(t.Context(), broker.ToolLimits{MaxResultBytes: 1024},
		brokerToolCall(t, "list-mount", string(leaf.ToolListDirectory), "mounted"))
	if err != nil || len(listed) != 1 || listed[0].Success || listed[0].Error == nil ||
		*listed[0].Error != broker.PathDeniedMessage {
		t.Fatalf("mounted listing = %v, %v, want path denied", listed, err)
	}
}

func assertToolPathDenied(t *testing.T, f *toolBrokerFixture, path, id string) {
	t.Helper()
	results, err := f.execute(t.Context(), broker.ToolLimits{MaxResultBytes: 1024},
		brokerToolCall(t, id, string(leaf.ToolReadFile), path))
	if err != nil || len(results) != 1 || results[0].Success || results[0].Error == nil ||
		*results[0].Error != broker.PathDeniedMessage {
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
	assertActivePortalGit(t, git, ref)
	assertPortalGitRefusals(t, f, repo, ref)
	assertPortalGitInactiveCall(t, git, broker.PortalRef{
		Alias: "docs", Generation: f.generation, RepositoryID: "portal/other",
	})
	if reply := f.broker.Deactivate(t.Context(), 42, "docs"); reply.Reason != "" {
		t.Fatalf("Deactivate = %+v", reply)
	}
	assertPortalGitInactive(t, f, git, ref, "old port after deactivate")
	reactivated := f.broker.Activate(t.Context(), 42, "docs")
	if reactivated.Reason != "" || reactivated.Generation <= f.generation {
		t.Fatalf("Reactivate = %+v, want a newer generation", reactivated)
	}
	assertPortalGitInactive(t, f, git, ref, "old port after new generation")
	newRef := broker.PortalRef{
		Alias: "docs", Generation: reactivated.Generation, RepositoryID: "portal/docs",
	}
	assertPortalGitInactiveCall(t, git, newRef)
	fresh, freshErr := f.portalRoots.Git(newRef)
	if freshErr != nil {
		t.Fatalf("Git(new generation): %v", freshErr)
	}
	assertActivePortalGit(t, fresh, newRef)
}

func assertActivePortalGit(t *testing.T, git broker.PortalGit, ref broker.PortalRef) {
	t.Helper()
	format, err := git.ObjectFormat(t.Context(), ref)
	if err != nil || format != "sha1" {
		t.Fatalf("ObjectFormat = %q, %v, want sha1", format, err)
	}
	commit, found, err := git.ReadRef(t.Context(), ref, "HEAD")
	if err != nil || !found || commit == "" {
		t.Fatalf("ReadRef(HEAD) = %q, %t, %v", commit, found, err)
	}
}

func assertPortalGitRefusals(
	t *testing.T, f *toolBrokerFixture, repo string, ref broker.PortalRef,
) {
	t.Helper()
	refusals := map[string]broker.PortalRef{
		"stale generation": {Alias: "docs", Generation: ref.Generation + 1, RepositoryID: "portal/docs"},
		"wrong repository": {Alias: "docs", Generation: ref.Generation, RepositoryID: "portal/other"},
		"mismatched alias": {Alias: "other", Generation: ref.Generation, RepositoryID: "portal/docs"},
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
}

func assertPortalGitInactive(
	t *testing.T, f *toolBrokerFixture, git broker.PortalGit, ref broker.PortalRef, label string,
) {
	t.Helper()
	if _, gitErr := f.portalRoots.Git(ref); !errors.Is(gitErr, broker.ErrPortalGitNotActive) {
		t.Fatalf("%s: Git = %v, want %v", label, gitErr, broker.ErrPortalGitNotActive)
	}
	if _, methodErr := git.ObjectFormat(t.Context(), ref); !errors.Is(methodErr, broker.ErrPortalGitNotActive) {
		t.Fatalf("%s: ObjectFormat = %v, want %v", label, methodErr, broker.ErrPortalGitNotActive)
	}
}

func assertPortalGitInactiveCall(t *testing.T, git broker.PortalGit, ref broker.PortalRef) {
	t.Helper()
	if _, methodErr := git.ObjectFormat(t.Context(), ref); !errors.Is(methodErr, broker.ErrPortalGitNotActive) {
		t.Fatalf("ObjectFormat(%+v) = %v, want %v", ref, methodErr, broker.ErrPortalGitNotActive)
	}
}

func TestPortalGitRefusesSymlinkedGitDir(t *testing.T) {
	t.Parallel()
	realGitDir := filepath.Join(t.TempDir(), ".git")
	if err := os.MkdirAll(realGitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symlinkTarget := t.TempDir()
	if err := os.Symlink(realGitDir, filepath.Join(symlinkTarget, ".git")); err != nil {
		t.Fatal(err)
	}
	fileTarget := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(fileTarget, ".git"), []byte("gitdir: /tmp/outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"symlinked .git":     symlinkTarget,
		"non-directory .git": fileTarget,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newToolBrokerFixture(t, target, nil)
			f.portalRoots.gitRunner = newTestGitRunner(t, testGitTrustedDirs(t))
			ref := broker.PortalRef{
				Alias: "docs", Generation: f.generation, RepositoryID: "portal/docs",
			}
			git, err := f.portalRoots.Git(ref)
			if !errors.Is(err, broker.ErrPortalGitNotActive) || git != nil {
				t.Fatalf("Git(%s) = %v, %v, want %v", name, git, err, broker.ErrPortalGitNotActive)
			}
			if strings.Contains(err.Error(), target) {
				t.Fatalf("Git refusal leaked the target path: %v", err)
			}
		})
	}
}

func TestPortalGitDeactivateFencesInFlight(t *testing.T) {
	t.Parallel()
	repo := newTestGitRepo(t)
	commit := l0.GitOID(testGitOutput(t, repo, "rev-parse", "HEAD"))
	f := newToolBrokerFixture(t, repo, nil)
	trustedDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ls-tree-started")
	writeTestGitBlockingWrapper(t, trustedDir, marker)
	f.portalRoots.gitRunner = newTestGitRunner(t, []string{trustedDir})
	endEntered := make(chan struct{})
	releaseEnd := make(chan struct{})
	var once sync.Once
	f.portalRoots.endOpHook = func() {
		once.Do(func() { close(endEntered) })
		<-releaseEnd
	}
	ref := broker.PortalRef{Alias: "docs", Generation: f.generation, RepositoryID: "portal/docs"}
	git, err := f.portalRoots.Git(ref)
	if err != nil {
		t.Fatalf("Git(active ref): %v", err)
	}
	result := make(chan error, 1)
	go func() {
		_, listErr := git.ListTree(t.Context(), ref, commit)
		result <- listErr
	}()
	waitForTestMarker(t, marker)
	deactivateDone := make(chan broker.Reply, 1)
	go func() {
		deactivateDone <- f.broker.Deactivate(t.Context(), 42, "docs")
	}()
	select {
	case <-endEntered:
	case <-time.After(5 * time.Second):
		close(releaseEnd)
		t.Fatal("in-flight Git operation did not reach endGitOp after Deactivate")
	}
	select {
	case reply := <-deactivateDone:
		close(releaseEnd)
		t.Fatalf("Deactivate returned before the in-flight Git operation finished: %+v", reply)
	case <-time.After(200 * time.Millisecond):
	}
	close(releaseEnd)
	reply := <-deactivateDone
	if reply.Reason != "" {
		t.Fatalf("Deactivate = %+v", reply)
	}
	listErr := <-result
	if !errors.Is(listErr, broker.ErrPortalGitNotActive) {
		t.Fatalf("in-flight ListTree = %v, want %v", listErr, broker.ErrPortalGitNotActive)
	}
}

func TestFixPortalGitDeactivateUpdateRefPreservesCancel(t *testing.T) {
	t.Parallel()
	repo := newTestGitRepo(t)
	commit := l0.GitOID(testGitOutput(t, repo, "rev-parse", "HEAD"))
	f := newToolBrokerFixture(t, repo, nil)
	trustedDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "update-ref-started")
	writeTestGitBlockingUpdateRefWrapper(t, trustedDir, marker)
	f.portalRoots.gitRunner = newTestGitRunner(t, []string{trustedDir})
	ref := broker.PortalRef{Alias: "docs", Generation: f.generation, RepositoryID: "portal/docs"}
	git, err := f.portalRoots.Git(ref)
	if err != nil {
		t.Fatalf("Git(active ref): %v", err)
	}
	result := make(chan error, 1)
	go func() {
		result <- git.UpdateRef(
			t.Context(), ref, "refs/heads/factory-test", commit, l0.ZeroGitOID("sha1"),
		)
	}()
	waitForTestMarker(t, marker)
	deactivateDone := make(chan broker.Reply, 1)
	go func() {
		deactivateDone <- f.broker.Deactivate(t.Context(), 42, "docs")
	}()
	reply := <-deactivateDone
	if reply.Reason != "" {
		t.Fatalf("Deactivate = %+v", reply)
	}
	updateErr := <-result
	if !errors.Is(updateErr, broker.ErrPortalGitNotActive) ||
		!errors.Is(updateErr, context.Canceled) {
		t.Fatalf("in-flight UpdateRef = %v, want ErrPortalGitNotActive and context.Canceled", updateErr)
	}
}

func TestOpenDaemonPortalRefusesOldGitWithoutPortals(t *testing.T) {
	t.Parallel()
	trustedDir := t.TempDir()
	writeTestGitWrapper(t, trustedDir, testGitOldVersion)
	_, err := openDaemonPortalWithGitTrustedDirs(
		l1.StartupConfig{}, "instance", &toolBrokerJournal{}, nil,
		func() time.Time { return time.Unix(100, 0).UTC() }, []string{trustedDir})
	if !errors.Is(err, gitport.ErrGitVersionUnsupported) ||
		err.Error() != "git_version_unsupported" {
		t.Fatalf("openDaemonPortalWithGitTrustedDirs(old git, no portals) = %v, want %v",
			err, gitport.ErrGitVersionUnsupported)
	}
}

func TestDaemonStartRefusesOldGit(t *testing.T) {
	t.Parallel()
	binary := buildFakeOCIBinary(t)
	writeTestGitWrapper(t, filepath.Dir(binary), testGitOldVersion)
	for name, withPortal := range map[string]bool{
		"with portal":     true,
		"without portals": false,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertDaemonStartRefusesOldGit(t, binary, withPortal)
		})
	}
}

func assertDaemonStartRefusesOldGit(t *testing.T, binary string, withPortal bool) {
	t.Helper()
	root := shortTempDir(t)
	body := "[system]\nroot = \".\"\n"
	if withPortal {
		target := filepath.Join(root, "target")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
		body += fmt.Sprintf("[[portals]]\nalias = \"docs\"\ntarget_path = %q\n", target)
	}
	config := writeDaemonConfig(t, root, body)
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

type countingIntentVerifierJournal struct {
	*journalstore.Store
	mu       sync.Mutex
	verified int
}

func (j *countingIntentVerifierJournal) VerifyEffectIntent(
	ctx context.Context, receipt l1.EffectIntentReceipt,
) error {
	j.mu.Lock()
	j.verified++
	j.mu.Unlock()
	return j.Store.VerifyEffectIntent(ctx, receipt)
}

func (j *countingIntentVerifierJournal) verifiedCalls() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.verified
}

type journalWithoutVerifier struct{ broker.Journal }

func TestOpenDaemonPortalUsesStoreIntentVerifier(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, err := journalstore.Open(filepath.Join(root, "journal.db"), journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if schemaErr := store.EnsureSchema(t.Context()); schemaErr != nil {
		t.Fatal(schemaErr)
	}
	startup := l1.StartupConfig{Config: schemas.Config{
		Portals: []schemas.PortalPermissions{{Alias: "docs", TargetPath: root}},
	}}
	if _, openErr := openDaemonPortalWithGitTrustedDirs(
		startup, "instance", &journalWithoutVerifier{Journal: store}, nil,
		func() time.Time { return time.Unix(100, 0).UTC() }, testGitTrustedDirs(t),
	); !errors.Is(openErr, broker.ErrInvalidConfig) {
		t.Fatalf("open portal without intent verifier = %v, want %v", openErr, broker.ErrInvalidConfig)
	}
	journal := &countingIntentVerifierJournal{Store: store}
	portal, err := openDaemonPortalWithGitTrustedDirs(
		startup, "instance", journal, nil,
		func() time.Time { return time.Unix(100, 0).UTC() }, testGitTrustedDirs(t),
	)
	if err != nil {
		t.Fatalf("open portal: %v", err)
	}
	t.Cleanup(func() { _ = portal.Close() })
	runID := leaf.RunID("11111111-2222-4333-8444-555555555555")
	effectID, err := l1.EffectID(runID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	operationID, err := l1.OperationID(runID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	receipts := []l1.EffectIntentReceipt{
		{},
		{
			RowID: "missing-row", Sequence: 1, HeadHash: strings.Repeat("b", 64),
			RunID: runID, EffectID: effectID, OperationID: string(operationID),
			IntentDigest: leaf.Digest(strings.Repeat("a", 64)),
		},
	}
	for index, receipt := range receipts {
		if _, commitErr := portal.broker.CommitStep(t.Context(), broker.CommitRequest{
			IntentReceipt: receipt,
		}); !errors.Is(commitErr, broker.ErrEffectPreconditionsMismatch) {
			t.Fatalf("missing/mismatched receipt %d error = %v, want %v",
				index, commitErr, broker.ErrEffectPreconditionsMismatch)
		}
	}
	if got := journal.verifiedCalls(); got != len(receipts) {
		t.Fatalf("verifier calls = %d, want %d through the journal seam", got, len(receipts))
	}
}

func TestDaemonPortalRootsActivateRefreshesKnowledgeCard(t *testing.T) {
	portalDir := t.TempDir()
	goModPath := filepath.Join(portalDir, "go.mod")
	if err := os.WriteFile(goModPath, []byte("module example.com/activated\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(portalDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(portalDir, 0o700)
		_ = os.Chmod(filepath.Join(portalDir, "go.mod"), 0o600)
	})

	workspace := t.TempDir()
	portalsMeta := filepath.Join(workspace, "Portals")
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	scoped := platform.NewScopedRoots()
	t.Cleanup(func() { _ = scoped.Close() })

	roots := &daemonPortalRoots{
		roots:          scoped,
		tenant:         "solo",
		workspaceRoot:  workspace,
		portalsRelPath: "Portals",
		logger:         logger,
		clock:          func() time.Time { return time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC) },
		active:         map[portalGitKey]string{},
	}
	if err := roots.Activate("docs", 1, "repo-1", portalDir); err != nil {
		t.Fatalf("Activate: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(portalsMeta, "docs", schemas.KnowledgeCardFileName))
	if err != nil {
		t.Fatalf("read knowledge.json: %v", err)
	}
	var card schemas.KnowledgeCard
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatalf("unmarshal knowledge.json: %v", err)
	}
	if card.Portal != "docs" || card.Commands.Test != "go test ./..." {
		t.Fatalf("unexpected card: %+v", card)
	}
	if !strings.Contains(logBuf.String(), platform.EventKnowledgeCardRefreshed) {
		t.Fatalf("expected %q in log output, got %q", platform.EventKnowledgeCardRefreshed, logBuf.String())
	}

	logBuf.Reset()
	if err := roots.Activate("docs", 2, "repo-1", portalDir); err != nil {
		t.Fatalf("second Activate: %v", err)
	}
	if logBuf.Len() != 0 {
		t.Fatalf("second Activate with unchanged configFilesHash emitted unexpected refresh log: %s", logBuf.String())
	}
}

func TestFixDaemonPortalRootsActivateFailClosed(t *testing.T) {
	portalDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(portalDir, "go.mod")); err != nil {
		t.Fatal(err)
	}

	scoped := platform.NewScopedRoots()
	t.Cleanup(func() { _ = scoped.Close() })
	roots := &daemonPortalRoots{
		roots:          scoped,
		tenant:         "solo",
		workspaceRoot:  t.TempDir(),
		portalsRelPath: "Portals",
		clock:          func() time.Time { return time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC) },
		active:         map[portalGitKey]string{},
	}

	err := roots.Activate("docs", 1, "repo-1", portalDir)
	if err == nil {
		t.Fatalf("Activate with symlink go.mod = nil, want error")
	}
	if roots.gitRefActive(broker.PortalRef{Alias: "docs", Generation: 1, RepositoryID: "repo-1"}) {
		t.Fatalf("failed Activate published portal in r.active")
	}
	if holdErr := roots.Hold(t.Context(), "docs", 1, func(broker.PortalFS) error { return nil }); holdErr == nil {
		t.Fatalf("failed Activate left root active in r.roots")
	}
}
