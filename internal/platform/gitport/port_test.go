package gitport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestMain(m *testing.M) {
	if err := clearInheritedGitEnvironment(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// clearInheritedGitEnvironment unsets the GIT_* variables that a git hook exports, such as GIT_DIR,
// so that git in a test acts on the fixture repository and not on the repository that runs the hook.
func clearInheritedGitEnvironment() error {
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, "GIT_") {
			continue
		}
		if err := os.Unsetenv(key); err != nil {
			return err
		}
	}
	return nil
}

func hostGitPath(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up git: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve git: %v", err)
	}
	return resolved
}

func hostGitRunner(t *testing.T) *oci.ProcessRunner {
	t.Helper()
	runner, err := oci.NewProcessRunner(
		oci.ProcessPolicy{Approved: []string{"git"}},
		map[string]string{"git": hostGitPath(t)},
	)
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	return runner
}

func gitIn(t *testing.T, dir string, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), hostGitPath(t), args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s: %v\nstderr=%s", args, dir, err, stderr.String())
	}
	return strings.TrimSuffix(stdout.String(), "\n")
}

func newRealRepo(t *testing.T, format l0.GitObjectFormat) string {
	t.Helper()
	dir := t.TempDir()
	args := []string{"init", "-q"}
	if format == l0.GitObjectFormatSHA256 {
		args = append(args, "--object-format=sha256")
	}
	gitIn(t, dir, nil, args...)
	gitIn(t, dir, nil, "config", "user.name", "Exaix Test")
	gitIn(t, dir, nil, "config", "user.email", "exaix@example.invalid")
	return dir
}

func writeRepoFile(t *testing.T, dir, relative, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func writeRepoSymlink(t *testing.T, dir, relative, target string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func commitRepo(t *testing.T, dir, message string) string {
	t.Helper()
	gitIn(t, dir, nil, "add", "-A")
	gitIn(t, dir, nil, "commit", "-q", "-m", message)
	return gitIn(t, dir, nil, "rev-parse", "HEAD")
}

func realPort(t *testing.T, dir string) *Port {
	t.Helper()
	port, err := NewPort(filepath.Join(dir, ".git"), hostGitRunner(t))
	if err != nil {
		t.Fatalf("NewPort: %v", err)
	}
	return port
}

func digestOf(content []byte) leaf.Digest {
	sum := sha256.Sum256(content)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

type portPortalGit struct{ port *Port }

func (g portPortalGit) ObjectFormat(ctx context.Context, _ broker.PortalRef) (l0.GitObjectFormat, error) {
	return g.port.ObjectFormat(ctx)
}

func (g portPortalGit) CheckConfig(ctx context.Context, _ broker.PortalRef) error {
	return g.port.CheckConfig(ctx)
}

func (g portPortalGit) ResolveBase(ctx context.Context, _ broker.PortalRef, baseRef string) (
	l0.GitObjectFormat, l0.GitOID, error,
) {
	return g.port.ResolveBase(ctx, baseRef)
}

func (g portPortalGit) ListTree(ctx context.Context, _ broker.PortalRef, commit l0.GitOID) (
	[]l0.GitTreeEntry, error,
) {
	return g.port.ListTree(ctx, commit)
}

func (g portPortalGit) ReadBlobs(
	ctx context.Context, _ broker.PortalRef, oids []l0.GitOID, visit broker.BlobVisitor,
) error {
	return g.port.ReadBlobs(ctx, oids, visit)
}

func (g portPortalGit) ReadRef(ctx context.Context, _ broker.PortalRef, name string) (
	l0.GitOID, bool, error,
) {
	return g.port.ReadRef(ctx, name)
}

func (g portPortalGit) TreeOIDOfCommit(ctx context.Context, _ broker.PortalRef, commit l0.GitOID) (
	l0.GitOID, error,
) {
	return g.port.TreeOIDOfCommit(ctx, commit)
}

func (g portPortalGit) IsAncestor(
	ctx context.Context, _ broker.PortalRef, ancestor, descendant l0.GitOID,
) (bool, error) {
	return g.port.IsAncestor(ctx, ancestor, descendant)
}

func (g portPortalGit) HashBlob(
	ctx context.Context, _ broker.PortalRef, size int64, r io.Reader,
) (l0.GitOID, error) {
	return g.port.HashBlob(ctx, size, r)
}

func (g portPortalGit) WriteTree(
	ctx context.Context, _ broker.PortalRef, entries []l0.GitTreeEntry,
) (l0.GitOID, error) {
	return g.port.WriteTree(ctx, entries)
}

func (g portPortalGit) CommitTree(
	ctx context.Context, _ broker.PortalRef, req broker.GitCommitInput,
) (l0.GitOID, error) {
	return g.port.CommitTree(ctx, req)
}

func (g portPortalGit) UpdateRef(
	ctx context.Context, _ broker.PortalRef, name string, newOID, oldOID l0.GitOID,
) error {
	return g.port.UpdateRef(ctx, name, newOID, oldOID)
}

type exportTestJournal struct{}

func (exportTestJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	return l1.JournalAck{Rows: len(inputs)}, nil
}

func (exportTestJournal) ChainRows(context.Context) ([]l1.JournalChainRow, error) { return nil, nil }

func (exportTestJournal) VerifyEffectIntent(context.Context, l1.EffectIntentReceipt) error {
	return nil
}

type exportTestRoots struct{}

func (exportTestRoots) Activate(string, uint64, leaf.ResourceID, string) error { return nil }
func (exportTestRoots) Deactivate(string) error                                { return nil }
func (exportTestRoots) Hold(context.Context, string, uint64, func(broker.PortalFS) error) error {
	return errors.New("unused")
}

type fixedPortalGitResolver struct{ git broker.PortalGit }

func (r fixedPortalGitResolver) Git(broker.PortalRef) (broker.PortalGit, error) {
	return r.git, nil
}

func newExportBroker(t *testing.T, port *Port) *broker.Broker {
	t.Helper()
	policy, err := l1.LoadTrustedPolicy(broker.SoloPortalPolicy(), "gitport-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := broker.New(broker.Config{
		InstanceID:     "gitport-test",
		Portals:        []schemas.PortalPermissions{{Alias: "docs", TargetPath: "/private/target"}},
		Policy:         policy,
		Roots:          exportTestRoots{},
		Journal:        exportTestJournal{},
		IntentVerifier: exportTestJournal{},
		Git:            fixedPortalGitResolver{git: portPortalGit{port: port}},
		Clock:          func() time.Time { return time.Unix(100, 0).UTC() },
		NewID:          func() (string, error) { return "row-id", nil },
		Logger:         slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type sinkRecord struct {
	entry   l0.TreeEntry
	content []byte
}

type recordingSink struct {
	records []sinkRecord
}

func (s *recordingSink) WriteEntry(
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
	s.records = append(s.records, sinkRecord{entry: entry, content: data})
	return nil
}

func exportRef() broker.PortalRef {
	return broker.PortalRef{Alias: "docs", Generation: 7, RepositoryID: "portal/docs"}
}

func runHardenedGit(t *testing.T, stdin []byte, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	t.Helper()
	cmd := exec.CommandContext(t.Context(), hostGitPath(t), args...)
	cmd.Env = make([]string, 0, 8)
	for _, entry := range HardenedGitEnvironment() {
		cmd.Env = append(cmd.Env, entry.Key+"="+entry.Value)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git failed: %s", stderr.String())
	}
	return stdout.String(), nil
}

func TestGitArgvAndEnvironmentExact(t *testing.T) {
	t.Parallel()
	gitDir := "/trusted/repo/.git"
	commit := l0.GitOID(strings.Repeat("1", 40))
	treeOID := l0.GitOID(strings.Repeat("2", 40))
	blobOID, err := l0.BlobOID(l0.GitObjectFormatSHA1, []byte("abc"))
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeGitRunner{
		run:       gitArgvResponder(commit, treeOID),
		runStream: gitArgvStreamResponder(blobOID),
	}
	port := &Port{gitDir: gitDir, runner: fake}
	checkGitPortMethods(t, port, commit, treeOID, blobOID)
	checkGitRequestBounds(t, fake, gitDir, commit)

	t.Run("old git refuses", func(t *testing.T) {
		t.Parallel()
		checkOldGitVersionRefused(t)
	})
}

func gitArgvResponder(
	commit, treeOID l0.GitOID,
) func(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error) {
	return func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
		command := strings.Join(req.Args, " ")
		switch {
		case strings.Contains(command, " rev-parse --show-object-format"):
			return oci.RawProcessOutput{ExitCode: 0, Stdout: "sha1\n"}, nil
		case strings.Contains(command, " rev-parse --verify "+string(commit)+"^{tree}"):
			return oci.RawProcessOutput{ExitCode: 0, Stdout: string(treeOID) + "\n"}, nil
		case strings.Contains(command, " rev-parse --verify --quiet refs/heads/main"):
			return oci.RawProcessOutput{ExitCode: 0, Stdout: string(commit) + "\n"}, nil
		case strings.Contains(command, " rev-parse --verify refs/heads/main^{commit}"):
			return oci.RawProcessOutput{ExitCode: 0, Stdout: string(commit) + "\n"}, nil
		case slices.Equal(req.Args, []string{"--version"}):
			return oci.RawProcessOutput{ExitCode: 0, Stdout: "git version 2.44.4\n"}, nil
		default:
			return oci.RawProcessOutput{ExitCode: 1}, nil
		}
	}
}

func gitArgvStreamResponder(
	blobOID l0.GitOID,
) func(context.Context, oci.StreamRequest) (oci.RawProcessOutput, error) {
	return func(_ context.Context, req oci.StreamRequest) (oci.RawProcessOutput, error) {
		command := strings.Join(req.Args, " ")
		switch {
		case strings.Contains(command, " config --no-includes --list --null"):
			return streamChunkResponse(req.OnStdout, []byte("user.name\ntester\x00"))
		case strings.Contains(command, " ls-tree "):
			return streamChunkResponse(
				req.OnStdout, []byte("100644 blob "+string(blobOID)+"\tfile\x00"))
		case strings.Contains(command, " cat-file --batch"):
			_, _ = io.ReadAll(req.Stdin)
			header := string(blobOID) + " blob 3\n"
			for _, chunk := range [][]byte{[]byte(header + "a"), []byte("bc\n")} {
				if cbErr := req.OnStdout(chunk); cbErr != nil {
					return oci.RawProcessOutput{}, cbErr
				}
			}
			return oci.RawProcessOutput{ExitCode: 0}, nil
		default:
			return oci.RawProcessOutput{ExitCode: 1}, nil
		}
	}
}

func streamChunkResponse(
	onStdout func([]byte) error, data []byte,
) (oci.RawProcessOutput, error) {
	if onStdout != nil {
		if err := onStdout(data); err != nil {
			return oci.RawProcessOutput{}, err
		}
	}
	return oci.RawProcessOutput{ExitCode: 0}, nil
}

func checkGitPortMethods(t *testing.T, port *Port, commit, treeOID, blobOID l0.GitOID) {
	t.Helper()
	checkGitPortRefs(t, port, commit, treeOID, blobOID)
	checkGitPortReads(t, port, commit, blobOID)
	checkGitVersionRead(t, port)
}

func checkGitPortRefs(
	t *testing.T, port *Port, commit, treeOID, blobOID l0.GitOID,
) {
	t.Helper()
	ctx := t.Context()
	if cfgErr := port.CheckConfig(ctx); cfgErr != nil {
		t.Fatalf("CheckConfig: %v", cfgErr)
	}
	if format, formatErr := port.ObjectFormat(ctx); formatErr != nil ||
		format != l0.GitObjectFormatSHA1 {
		t.Fatalf("ObjectFormat = %q, %v", format, formatErr)
	}
	entries, listErr := port.ListTree(ctx, commit)
	if listErr != nil || len(entries) != 1 || entries[0].Path != "file" ||
		entries[0].GitOID != blobOID {
		t.Fatalf("ListTree = %+v, %v", entries, listErr)
	}
	if oid, found, refErr := port.ReadRef(ctx, "refs/heads/main"); refErr != nil || !found ||
		oid != commit {
		t.Fatalf("ReadRef = %q, %t, %v", oid, found, refErr)
	}
	if gotTree, treeErr := port.TreeOIDOfCommit(ctx, commit); treeErr != nil ||
		gotTree != treeOID {
		t.Fatalf("TreeOIDOfCommit = %q, %v", gotTree, treeErr)
	}
}

func checkGitPortReads(
	t *testing.T, port *Port, commit, blobOID l0.GitOID,
) {
	t.Helper()
	ctx := t.Context()
	if format, base, err := port.ResolveBase(ctx, "refs/heads/main"); err != nil ||
		format != l0.GitObjectFormatSHA1 || base != commit {
		t.Fatalf("ResolveBase = %q, %q, %v", format, base, err)
	}
	var blob []byte
	if blobErr := port.ReadBlobs(ctx, []l0.GitOID{blobOID}, func(
		_ int, _ int64, content func(func([]byte) error) error,
	) error {
		return content(func(chunk []byte) error {
			blob = append(blob, chunk...)
			return nil
		})
	}); blobErr != nil || string(blob) != "abc" {
		t.Fatalf("ReadBlobs = %q, %v", blob, blobErr)
	}
}

func checkGitVersionRead(t *testing.T, port *Port) {
	t.Helper()
	ctx := t.Context()
	version, versionErr := ReadVersion(ctx, port.runner)
	if versionErr != nil || version.Major != 2 || version.Minor != 44 || version.Patch != 4 {
		t.Fatalf("ReadVersion = %+v, %v", version, versionErr)
	}
	if checkErr := CheckVersion(version); checkErr != nil {
		t.Fatalf("CheckVersion(2.44.4) = %v", checkErr)
	}
}

func checkGitRequestBounds(
	t *testing.T, fake *fakeGitRunner, gitDir string, commit l0.GitOID,
) {
	t.Helper()
	prefix := HardenedGitFlags(gitDir)
	if len(fake.requests) == 0 || len(fake.streamCalls) == 0 {
		t.Fatalf("requests = %d, stream calls = %d", len(fake.requests), len(fake.streamCalls))
	}
	seen := map[string]bool{}
	checkGitRunRequests(t, fake.requests, prefix, seen)
	checkGitStreamRequests(t, fake.streamCalls, prefix, seen)
	for _, want := range []string{
		"config --no-includes --list --null",
		"rev-parse --show-object-format",
		"ls-tree -r -t -z --full-tree " + string(commit),
		"cat-file --batch",
		"rev-parse --verify " + string(commit) + "^{tree}",
		"rev-parse --verify --quiet refs/heads/main",
		"rev-parse --verify refs/heads/main^{commit}",
	} {
		if !seen[want] {
			t.Errorf("did not observe exact git command %q in %v", want, seen)
		}
	}
}

func checkGitRunRequests(
	t *testing.T, requests []oci.ProcessRequest, prefix []string, seen map[string]bool,
) {
	t.Helper()
	for _, req := range requests {
		if req.Executable != "git" || req.Cwd != "" {
			t.Errorf("request executable=%q cwd=%q, want git and no work cwd", req.Executable, req.Cwd)
		}
		if slices.Equal(req.Args, []string{"--version"}) {
			assertHardenedRequest(t, req, req.Args)
			continue
		}
		assertHardenedRequest(t, req, prefix)
		seen[strings.Join(req.Args[len(prefix):], " ")] = true
	}
}

func checkGitStreamRequests(
	t *testing.T, calls []oci.StreamRequest, prefix []string, seen map[string]bool,
) {
	t.Helper()
	for _, streamReq := range calls {
		assertHardenedRequest(t, streamReq.ProcessRequest, prefix)
		if streamReq.OnStdout == nil {
			t.Errorf("stream request lacks stdout callback: %+v", streamReq)
		}
		if strings.Contains(strings.Join(streamReq.Args, " "), " cat-file --batch") &&
			(streamReq.Stdin == nil || streamReq.MaxStdinBytes <= 0) {
			t.Errorf("cat-file stream request lacks bounded stdin: %+v", streamReq)
		}
		if slices.Contains(streamReq.Args, "cat-file") && (streamReq.Timeout != oci.MaxProcessTimeout ||
			int64(streamReq.MaxOutputBytes) != l0.TreeBytesCap+MaxCatFileHeaderBytes+1) {
			t.Errorf("cat-file bounds = %d bytes and %v, want the tree cap with one header and %v",
				streamReq.MaxOutputBytes, streamReq.Timeout, oci.MaxProcessTimeout)
		}
		seen[strings.Join(streamReq.Args[len(prefix):], " ")] = true
	}
}

// wantGitEnvironment is written out here, so a change of the production list fails the argv test.
func wantGitEnvironment() []oci.ProcessEnvironment {
	return []oci.ProcessEnvironment{
		{Key: "GIT_CONFIG_GLOBAL", Value: "/dev/null"},
		{Key: "GIT_CONFIG_NOSYSTEM", Value: "1"},
		{Key: "GIT_ATTR_NOSYSTEM", Value: "1"},
		{Key: "GIT_TERMINAL_PROMPT", Value: "0"},
		{Key: "HOME", Value: "/dev/null"},
	}
}

func assertHardenedRequest(t *testing.T, req oci.ProcessRequest, wantPrefix []string) {
	t.Helper()
	if len(req.Args) < len(wantPrefix) || !slices.Equal(req.Args[:len(wantPrefix)], wantPrefix) {
		t.Errorf("args prefix = %v, want %v in %v", req.Args[:min(len(req.Args), len(wantPrefix))],
			wantPrefix, req.Args)
	}
	for _, arg := range req.Args {
		if strings.Contains(arg, "no-lazy-fetch") {
			t.Errorf("args contain forbidden --no-lazy-fetch: %v", req.Args)
		}
	}
	if !slices.Equal(req.Environment, wantGitEnvironment()) {
		t.Errorf("environment = %+v, want %+v", req.Environment, wantGitEnvironment())
	}
	if req.MaxOutputBytes <= 0 || req.Timeout <= 0 {
		t.Errorf("unbounded request: max_output=%d timeout=%v", req.MaxOutputBytes, req.Timeout)
	}
}

func checkOldGitVersionRefused(t *testing.T) {
	t.Helper()
	old := &fakeGitRunner{run: func(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error) {
		return oci.RawProcessOutput{ExitCode: 0, Stdout: "git version 2.29.9\n"}, nil
	}}
	version, err := ReadVersion(context.Background(), old)
	if err != nil {
		t.Fatalf("ReadVersion old: %v", err)
	}
	if err := CheckVersion(version); !errors.Is(err, ErrGitVersionUnsupported) {
		t.Fatalf("CheckVersion(old) = %v, want %v", err, ErrGitVersionUnsupported)
	}
}

func TestExportsBothObjectFormats(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			checkExportBothFormats(t, format)
		})
	}
}

func checkExportBothFormats(t *testing.T, format l0.GitObjectFormat) {
	t.Helper()
	repo := newRealRepo(t, format)
	const gitignoreContent = "build/\n!build/keep.txt\n"
	const helloContent = "hello\n"
	const scriptContent = "#!/bin/sh\necho hi\n"
	const linkTarget = "hello.txt"
	writeRepoFile(t, repo, "hello.txt", helloContent, 0o644)
	writeRepoFile(t, repo, "bin/run.sh", scriptContent, 0o755)
	writeRepoFile(t, repo, ".gitignore", gitignoreContent, 0o644)
	writeRepoSymlink(t, repo, "link", linkTarget)
	commit := commitRepo(t, repo, "base")
	writeRepoFile(t, repo, "untracked.txt", "not exported", 0o644)

	port := realPort(t, repo)
	sink := &recordingSink{}
	exported, err := newExportBroker(t, port).ExportBase(
		t.Context(), exportRef(), l0.GitOID(commit), sink)
	if err != nil {
		t.Fatalf("ExportBase: %v", err)
	}
	wantTree := gitIn(t, repo, nil, "rev-parse", commit+"^{tree}")
	if exported.Commit != l0.GitOID(commit) || exported.ObjectFormat != format ||
		string(exported.TreeOID) != wantTree {
		t.Fatalf("export header = %+v, want commit %s tree %s", exported, commit, wantTree)
	}
	computed, err := l0.TreeObjectOID(exported.Manifest)
	if err != nil || computed != exported.TreeOID {
		t.Fatalf("TreeObjectOID = %q, %v, want %q", computed, err, exported.TreeOID)
	}
	wantPaths := []string{".gitignore", "bin", "bin/run.sh", "hello.txt", "link"}
	if exported.Entries != len(wantPaths) || len(exported.Manifest.Entries) != len(wantPaths) {
		t.Fatalf("Entries = %d, manifest=%d, want %d", exported.Entries,
			len(exported.Manifest.Entries), len(wantPaths))
	}
	gotPaths := make([]string, 0, len(exported.Manifest.Entries))
	for _, entry := range exported.Manifest.Entries {
		gotPaths = append(gotPaths, entry.Path)
	}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("paths = %v, want %v", gotPaths, wantPaths)
	}
	wantContent := map[string]string{
		".gitignore": gitignoreContent, "bin/run.sh": scriptContent,
		"hello.txt": helloContent, "link": linkTarget,
	}
	entries := map[string]l0.TreeEntry{}
	for _, entry := range exported.Manifest.Entries {
		entries[entry.Path] = entry
	}
	checkExportEntries(t, format, entries, wantContent)
	if bin := entries["bin"]; bin.Kind != l0.TreeEntryKindDir || bin.Mode != 0o040000 {
		t.Fatalf("bin entry = %+v", bin)
	}
	checkExportSink(t, sink, wantContent)
}

func checkExportEntries(
	t *testing.T, format l0.GitObjectFormat, entries map[string]l0.TreeEntry, wantContent map[string]string,
) {
	t.Helper()
	var wantBytes int64
	for path, content := range wantContent {
		wantBytes += int64(len(content))
		entry := entries[path]
		if entry.Size != int64(len(content)) || entry.SHA256 != digestOf([]byte(content)) {
			t.Errorf("%s metadata = %+v, want size %d and matching sha256", path, entry, len(content))
		}
		blob, blobErr := l0.BlobOID(format, []byte(content))
		if blobErr != nil || entry.GitOID != blob {
			t.Errorf("%s GitOID = %q, %v, want %q", path, entry.GitOID, blobErr, blob)
		}
		if path == "link" && entry.Target != content {
			t.Errorf("link Target = %q, want %q", entry.Target, content)
		}
	}
	gitignore := entries[".gitignore"]
	if string(gitignore.Content) != wantContent[".gitignore"] {
		t.Errorf(".gitignore Content = %q", gitignore.Content)
	}
	for path, entry := range entries {
		if path != ".gitignore" && entry.Content != nil {
			t.Errorf("%s Content = %q, want nil", path, entry.Content)
		}
	}
}

func checkExportSink(t *testing.T, sink *recordingSink, wantContent map[string]string) {
	t.Helper()
	sinkContent := map[string]string{}
	for _, record := range sink.records {
		sinkContent[record.entry.Path] = string(record.content)
	}
	if len(sink.records) != 5 {
		t.Fatalf("sink entries = %d, want 5", len(sink.records))
	}
	for path, content := range wantContent {
		if sinkContent[path] != content {
			t.Errorf("sink %s = %q, want %q", path, sinkContent[path], content)
		}
	}
	if sinkContent["bin"] != "" {
		t.Errorf("sink directory content = %q, want empty", sinkContent["bin"])
	}
	if _, found := sinkContent["untracked.txt"]; found {
		t.Fatal("export included an untracked file")
	}
}

func TestExportIgnoresExportAttributes(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	const kept = "$Format:%H$ unchanged\n"
	writeRepoFile(t, repo, ".gitattributes", "kept.txt export-ignore\nexported.txt export-ignore\n"+
		"kept.txt export-subst\n", 0o644)
	writeRepoFile(t, repo, "kept.txt", kept, 0o644)
	writeRepoFile(t, repo, "exported.txt", "still exported\n", 0o644)
	commit := commitRepo(t, repo, "attributes")
	port := realPort(t, repo)
	sink := &recordingSink{}
	exported, err := newExportBroker(t, port).ExportBase(
		t.Context(), exportRef(), l0.GitOID(commit), sink)
	if err != nil {
		t.Fatalf("ExportBase: %v", err)
	}
	contents := map[string]string{}
	for _, entry := range exported.Manifest.Entries {
		if entry.Path == "kept.txt" || entry.Path == "exported.txt" {
			contents[entry.Path] = string(entry.Content)
		}
	}
	for _, record := range sink.records {
		if record.entry.Path == "kept.txt" || record.entry.Path == "exported.txt" {
			contents[record.entry.Path] = string(record.content)
		}
	}
	if contents["kept.txt"] != kept || contents["exported.txt"] != "still exported\n" {
		t.Fatalf("exported content = %q", contents)
	}
}

func TestTreeOIDsMatchRealGitBothFormats(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			checkTreeOIDVectors(t, format)
		})
	}
}

func checkTreeOIDVectors(t *testing.T, format l0.GitObjectFormat) {
	t.Helper()
	repo := newRealRepo(t, format)
	contentA, contentB := "alpha\n", "beta\n"
	blobA := gitIn(t, repo, []byte(contentA), "hash-object", "-w", "--stdin")
	blobB := gitIn(t, repo, []byte(contentB), "hash-object", "-w", "--stdin")
	gotBlobA, errA := l0.BlobOID(format, []byte(contentA))
	gotBlobB, errB := l0.BlobOID(format, []byte(contentB))
	if errA != nil || string(gotBlobA) != blobA || errB != nil || string(gotBlobB) != blobB {
		t.Fatalf("BlobOID = %q,%v %q,%v, want %q %q", gotBlobA, errA, gotBlobB, errB, blobA, blobB)
	}
	subTree := gitIn(t, repo, []byte("100644 blob "+blobB+"\tb.txt\n"), "mktree")
	rootTree := gitIn(t, repo, []byte("100644 blob "+blobA+"\ta.txt\n040000 tree "+subTree+"\tsub\n"),
		"mktree")
	manifest := l0.TreeManifest{ObjectFormat: format, Entries: []l0.TreeEntry{
		{
			Path: "a.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, Size: int64(len(contentA)),
			GitOID: gotBlobA, SHA256: digestOf([]byte(contentA)),
		},
		{
			Path: "sub/b.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, Size: int64(len(contentB)),
			GitOID: gotBlobB, SHA256: digestOf([]byte(contentB)),
		},
	}}
	gotTree, err := l0.TreeObjectOID(manifest)
	if err != nil || string(gotTree) != rootTree {
		t.Fatalf("TreeObjectOID = %q, %v, want %q", gotTree, err, rootTree)
	}
}

func TestIsAncestorBothFormats(t *testing.T) {
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			dir := newRealRepo(t, format)
			writeRepoFile(t, dir, "a.txt", "one\n", 0o644)
			first := l0.GitOID(commitRepo(t, dir, "first"))
			writeRepoFile(t, dir, "a.txt", "two\n", 0o644)
			second := l0.GitOID(commitRepo(t, dir, "second"))
			port := realPort(t, dir)
			ok, err := port.IsAncestor(t.Context(), first, second)
			if err != nil || !ok {
				t.Fatalf("IsAncestor(first, second) = %v, %v; want true", ok, err)
			}
			ok, err = port.IsAncestor(t.Context(), second, first)
			if err != nil || ok {
				t.Fatalf("IsAncestor(second, first) = %v, %v; want false", ok, err)
			}
			if _, err = port.IsAncestor(t.Context(), l0.GitOID("bad"), second); err == nil {
				t.Fatal("IsAncestor accepted an invalid OID")
			}
			if _, err = port.IsAncestor(t.Context(), first, l0.ZeroGitOID(format)); err == nil {
				t.Fatal("IsAncestor accepted a zero OID")
			}
		})
	}
}

func TestTreeOIDOfCommitBothFormats(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			checkTreeOIDOfCommit(t, format)
		})
	}
}

func checkTreeOIDOfCommit(t *testing.T, format l0.GitObjectFormat) {
	t.Helper()
	repo := newRealRepo(t, format)
	writeRepoFile(t, repo, "f.txt", "tree walk\n", 0o644)
	commit := commitRepo(t, repo, "commit")
	port := realPort(t, repo)
	got, err := port.TreeOIDOfCommit(t.Context(), l0.GitOID(commit))
	if err != nil {
		t.Fatalf("TreeOIDOfCommit: %v", err)
	}
	if want := gitIn(t, repo, nil, "rev-parse", commit+"^{tree}"); string(got) != want {
		t.Fatalf("TreeOIDOfCommit = %q, want %q", got, want)
	}
	missing := l0.GitOID(strings.Repeat("a", len(commit)))
	if _, err := port.TreeOIDOfCommit(t.Context(), missing); err == nil {
		t.Fatal("TreeOIDOfCommit accepted a missing commit")
	}
}

func TestFixGitportReadRefDistinguishesAbsentFromFailure(t *testing.T) {
	t.Parallel()
	gitDir := "/trusted/repo/.git"
	commit := l0.GitOID(strings.Repeat("1", 40))
	cases := []struct {
		name      string
		exitCode  int
		stdout    string
		wantOID   l0.GitOID
		wantFound bool
		wantErr   bool
	}{
		{"present ref", 0, string(commit) + "\n", commit, true, false},
		{"absent ref", 1, "", "", false, false},
		{"repository read failure", 128, "", "", false, true},
		{"absent exit with output", 1, string(commit) + "\n", "", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeGitRunner{run: func(_ context.Context, req oci.ProcessRequest) (
				oci.RawProcessOutput, error,
			) {
				command := strings.Join(req.Args, " ")
				switch {
				case strings.Contains(command, " rev-parse --show-object-format"):
					return oci.RawProcessOutput{ExitCode: 0, Stdout: "sha1\n"}, nil
				case strings.Contains(command, " rev-parse --verify --quiet refs/heads/main"):
					return oci.RawProcessOutput{ExitCode: tc.exitCode, Stdout: tc.stdout}, nil
				default:
					return oci.RawProcessOutput{ExitCode: 1}, nil
				}
			}}
			port := &Port{gitDir: gitDir, runner: fake}
			oid, found, err := port.ReadRef(t.Context(), "refs/heads/main")
			if (err != nil) != tc.wantErr || found != tc.wantFound || oid != tc.wantOID {
				t.Fatalf("ReadRef = %q, %t, %v; want %q, %t, error=%t",
					oid, found, err, tc.wantOID, tc.wantFound, tc.wantErr)
			}
		})
	}
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	writeRepoFile(t, repo, "f.txt", "base\n", 0o644)
	head := commitRepo(t, repo, "base")
	port := realPort(t, repo)
	if oid, found, err := port.ReadRef(t.Context(), "HEAD"); err != nil || !found ||
		string(oid) != head {
		t.Fatalf("ReadRef(HEAD) = %q, %t, %v, want %q", oid, found, err, head)
	}
	if oid, found, err := port.ReadRef(t.Context(), "refs/heads/missing"); err != nil || found || oid != "" {
		t.Fatalf("ReadRef(missing) = %q, %t, %v, want absent with nil error", oid, found, err)
	}
}

func TestResolveBaseRejectsOptionLikeRef(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	writeRepoFile(t, repo, "f.txt", "base\n", 0o644)
	commit := commitRepo(t, repo, "base")
	gitDir := filepath.Join(repo, ".git")
	counting := &fakeGitRunner{run: func(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error) {
		t.Errorf("invalid base ref reached git")
		return oci.RawProcessOutput{ExitCode: 1}, nil
	}}
	invalidPort := &Port{gitDir: gitDir, runner: counting}
	for _, baseRef := range []string{
		"", "-x", "..", "a..b", "a\x01b", "a\u2028b", "a\\b", strings.Repeat("a", MaxBaseRefBytes+1),
	} {
		if _, _, err := invalidPort.ResolveBase(t.Context(), baseRef); !errors.Is(err, ErrBaseRefInvalid) {
			t.Fatalf("ResolveBase(%q) = %v, want %v", baseRef, err, ErrBaseRefInvalid)
		}
	}
	if len(counting.requests) != 0 {
		t.Fatalf("invalid base refs started %d git commands", len(counting.requests))
	}

	port := realPort(t, repo)
	format, resolved, err := port.ResolveBase(t.Context(), "HEAD")
	if err != nil || format != l0.GitObjectFormatSHA1 || string(resolved) != commit {
		t.Fatalf("ResolveBase(HEAD) = %q, %q, %v, want sha1 and %q", format, resolved, err, commit)
	}
	if _, recorded, err := port.ResolveBase(t.Context(), commit); err != nil ||
		string(recorded) != commit {
		t.Fatalf("ResolveBase(%s) = %q, %v, want the same commit", commit, recorded, err)
	}
	if _, _, err := port.ResolveBase(t.Context(), "refs/heads/missing"); err == nil {
		t.Fatal("ResolveBase accepted an unknown ref")
	}
	longRef := strings.Repeat("a", MaxBaseRefBytes)
	if _, _, err := port.ResolveBase(t.Context(), longRef); err == nil ||
		errors.Is(err, ErrBaseRefInvalid) {
		t.Fatalf("ResolveBase(1024-byte ref) = %v, want a resolution error after validation", err)
	}
}

func TestMissingObjectsFailWithoutNetwork(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	writeRepoFile(t, repo, "f.txt", "base\n", 0o644)
	commitRepo(t, repo, "base")
	gitDir := filepath.Join(repo, ".git")
	missing := strings.Repeat("1", 40)

	stdout, err := runHardenedGit(t, []byte(missing+"\n"),
		append(HardenedGitFlags(gitDir), "cat-file", "--batch")...)
	if err != nil {
		t.Fatalf("cat-file --batch missing: %v", err)
	}
	if !strings.Contains(stdout, missing+" missing\n") {
		t.Fatalf("cat-file --batch missing output = %q, want missing marker", stdout)
	}
	if _, err := runHardenedGit(t, nil,
		append(HardenedGitFlags(gitDir), "cat-file", "-e", missing)...); err == nil {
		t.Fatal("cat-file -e accepted a missing object")
	}
	treeInput := []byte("100644 blob " + missing + "\tbroken\n")
	if _, err := runHardenedGit(t, treeInput,
		append(HardenedGitFlags(gitDir), "mktree")...); err == nil {
		t.Fatal("mktree accepted a missing object")
	}
	treeOID := gitIn(t, repo, treeInput, "mktree", "--missing")
	commit := gitIn(t, repo, []byte("missing blob\n"), "commit-tree", treeOID)
	port := realPort(t, repo)
	sink := &recordingSink{}
	exported, exportErr := newExportBroker(t, port).ExportBase(
		t.Context(), exportRef(), l0.GitOID(commit), sink)
	if !errors.Is(exportErr, broker.ErrExportFailed) {
		t.Fatalf("ExportBase(missing blob) = %+v, %v, want %v", exported, exportErr, broker.ErrExportFailed)
	}
	if exported.Commit != "" || exported.TreeOID != "" || exported.Entries != 0 || exported.Bytes != 0 {
		t.Fatalf("failed export returned partial header: %+v", exported)
	}
}

func TestExportBaseOmitsGitAndUntracked(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	writeRepoFile(t, repo, "tracked.txt", "base\n", 0o644)
	base := commitRepo(t, repo, "base")
	writeRepoFile(t, repo, ".env", "secret\n", 0o600)
	_ = commitRepo(t, repo, "head includes env")
	writeRepoFile(t, repo, "untracked.env", "untracked\n", 0o600)
	port := realPort(t, repo)
	sink := &recordingSink{}
	exported, err := newExportBroker(t, port).ExportBase(
		t.Context(), exportRef(), l0.GitOID(base), sink)
	if err != nil {
		t.Fatalf("ExportBase: %v", err)
	}
	for _, entry := range exported.Manifest.Entries {
		if strings.Contains(entry.Path, ".git") || entry.Path == ".env" ||
			entry.Path == "untracked.env" {
			t.Fatalf("export contained forbidden entry %q", entry.Path)
		}
	}
	for _, record := range sink.records {
		if record.entry.Path == ".env" || record.entry.Path == "untracked.env" ||
			strings.Contains(record.entry.Path, ".git") {
			t.Fatalf("sink received forbidden entry %q", record.entry.Path)
		}
	}
	if len(exported.Manifest.Entries) != 1 || exported.Manifest.Entries[0].Path != "tracked.txt" {
		t.Fatalf("entries = %+v, want only tracked.txt", exported.Manifest.Entries)
	}
}

func TestPortRejectsInvalidSetup(t *testing.T) {
	t.Parallel()
	if port, err := NewPort("relative/.git", hostGitRunner(t)); err == nil || port != nil {
		t.Fatalf("NewPort(relative) = %v, %v, want refusal", port, err)
	}
	if port, err := NewPort("/repo/.git", nil); err == nil || port != nil {
		t.Fatalf("NewPort(nil runner) = %v, %v, want refusal", port, err)
	}
}

func TestNewPortRejectsSymlinkedGitDir(t *testing.T) {
	t.Parallel()
	runner := hostGitRunner(t)
	realGitDir := filepath.Join(t.TempDir(), "real", ".git")
	if err := os.MkdirAll(realGitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symlinkRepo := t.TempDir()
	if err := os.Symlink(realGitDir, filepath.Join(symlinkRepo, ".git")); err != nil {
		t.Fatal(err)
	}
	if port, err := NewPort(filepath.Join(symlinkRepo, ".git"), runner); err == nil || port != nil {
		t.Fatalf("NewPort(symlinked .git) = %v, %v, want refusal", port, err)
	}
	fileRepo := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(fileRepo, ".git"), []byte("gitdir: /tmp/outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if port, err := NewPort(filepath.Join(fileRepo, ".git"), runner); err == nil || port != nil {
		t.Fatalf("NewPort(non-directory .git) = %v, %v, want refusal", port, err)
	}
	missingRepo := t.TempDir()
	if port, err := NewPort(filepath.Join(missingRepo, ".git"), runner); err == nil || port != nil {
		t.Fatalf("NewPort(missing .git) = %v, %v, want refusal", port, err)
	}
}

func listTreeFakeRunner(
	t *testing.T,
	lsTree func(context.Context, oci.StreamRequest) (oci.RawProcessOutput, error),
) *fakeGitRunner {
	t.Helper()
	return &fakeGitRunner{
		run: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			if strings.Contains(strings.Join(req.Args, " "), " rev-parse --show-object-format") {
				return oci.RawProcessOutput{ExitCode: 0, Stdout: "sha1\n"}, nil
			}
			return oci.RawProcessOutput{ExitCode: 1}, nil
		},
		runStream: func(ctx context.Context, req oci.StreamRequest) (oci.RawProcessOutput, error) {
			command := strings.Join(req.Args, " ")
			switch {
			case strings.Contains(command, " config --no-includes --list --null"):
				return streamChunkResponse(req.OnStdout, []byte("user.name\ntester\x00"))
			case strings.Contains(command, " ls-tree "):
				return lsTree(ctx, req)
			default:
				return oci.RawProcessOutput{ExitCode: 1}, nil
			}
		},
	}
}

func TestListTreeStreamsOverOneMiB(t *testing.T) {
	t.Parallel()
	t.Run("boundary aligned tree returns every entry", checkListTreeOverOneMiB)
	t.Run("ls-tree output without trailing NUL refuses", checkListTreeTruncatedOutput)
	t.Run("ls-tree output limit refuses", checkListTreeOutputLimit)
}

func checkListTreeOverOneMiB(t *testing.T) {
	t.Helper()
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	blob := gitIn(t, repo, []byte("x"), "hash-object", "-w", "--stdin")
	const entryCount = 16385
	var treeInput strings.Builder
	treeInput.Grow(entryCount * 64)
	for index := range entryCount {
		fmt.Fprintf(&treeInput, "100644 blob %s\tf%09d\n", blob, index)
	}
	treeOID := gitIn(t, repo, []byte(treeInput.String()), "mktree")
	commit := gitIn(t, repo, []byte("big tree\n"), "commit-tree", treeOID)
	raw, err := runHardenedGit(t, nil, append(
		HardenedGitFlags(filepath.Join(repo, ".git")),
		"ls-tree", "-r", "-t", "-z", "--full-tree", commit)...)
	if err != nil {
		t.Fatalf("ls-tree: %v", err)
	}
	if len(raw) != entryCount*64 {
		t.Fatalf("ls-tree output = %d bytes, want %d", len(raw), entryCount*64)
	}
	if len(raw) <= oci.MaxProcessOutputBytes || raw[oci.MaxProcessOutputBytes-1] != 0 {
		t.Fatalf("ls-tree output is not boundary aligned over 1 MiB: len=%d", len(raw))
	}
	entries, err := realPort(t, repo).ListTree(t.Context(), l0.GitOID(commit))
	if err != nil {
		t.Fatalf("ListTree: %v", err)
	}
	if len(entries) != entryCount {
		t.Fatalf("ListTree entries = %d, want %d", len(entries), entryCount)
	}
	if entries[0].Path != "f000000000" || entries[entryCount-1].Path != "f000016384" {
		t.Fatalf("ListTree endpoints = %q and %q", entries[0].Path, entries[entryCount-1].Path)
	}
}

func checkListTreeTruncatedOutput(t *testing.T) {
	t.Helper()
	t.Parallel()
	blobOID := l0.GitOID(strings.Repeat("a", 40))
	fake := listTreeFakeRunner(t, func(
		_ context.Context, req oci.StreamRequest,
	) (oci.RawProcessOutput, error) {
		return streamChunkResponse(
			req.OnStdout, []byte("100644 blob "+string(blobOID)+"\tfile"))
	})
	port := &Port{gitDir: "/repo/.git", runner: fake}
	entries, err := port.ListTree(
		t.Context(), l0.GitOID(strings.Repeat("b", 40)))
	if err == nil || entries != nil {
		t.Fatalf("ListTree(truncated) = %v, %v, want refusal", entries, err)
	}
}

func checkListTreeOutputLimit(t *testing.T) {
	t.Helper()
	t.Parallel()
	fake := listTreeFakeRunner(t, func(
		_ context.Context, _ oci.StreamRequest,
	) (oci.RawProcessOutput, error) {
		return oci.RawProcessOutput{}, oci.ErrStreamOutputLimit
	})
	port := &Port{gitDir: "/repo/.git", runner: fake}
	entries, err := port.ListTree(
		t.Context(), l0.GitOID(strings.Repeat("b", 40)))
	if err == nil || entries != nil {
		t.Fatalf("ListTree(over limit) = %v, %v, want refusal", entries, err)
	}
}

func TestExportPopulatesGitIgnoreContent(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	const ignore = "build/\n!build/keep.txt\n"
	writeRepoFile(t, repo, ".gitignore", ignore, 0o644)
	writeRepoFile(t, repo, "src/a.txt", "alpha\n", 0o644)
	commit := commitRepo(t, repo, "base")
	port := realPort(t, repo)
	sink := &recordingSink{}
	exported, err := newExportBroker(t, port).ExportBase(
		t.Context(), exportRef(), l0.GitOID(commit), sink)
	if err != nil {
		t.Fatalf("ExportBase: %v", err)
	}
	var ignored l0.TreeEntry
	for _, entry := range exported.Manifest.Entries {
		if entry.Path == ".gitignore" {
			ignored = entry
		} else if entry.Content != nil {
			t.Fatalf("%s Content = %q, want nil", entry.Path, entry.Content)
		}
	}
	if string(ignored.Content) != ignore || ignored.Size != int64(len(ignore)) ||
		ignored.SHA256 != digestOf([]byte(ignore)) {
		t.Fatalf(".gitignore entry = %+v, want exact content metadata", ignored)
	}
	blob, blobErr := l0.BlobOID(l0.GitObjectFormatSHA1, []byte(ignore))
	if blobErr != nil || ignored.GitOID != blob {
		t.Fatalf(".gitignore GitOID = %q, %v, want %q", ignored.GitOID, blobErr, blob)
	}
	checker, err := NewIgnoreChecker(hostGitRunner(t))
	if err != nil {
		t.Fatalf("NewIgnoreChecker: %v", err)
	}
	got, err := checker.Check(t.Context(), []l0.TreeEntry{ignored}, []l0.IgnoreQuery{
		{Path: "build/out.txt"}, {Path: "src/a.txt"},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if _, drops := got["build/out.txt"]; !drops || len(got) != 1 {
		t.Fatalf("ignored = %v, want only build/out.txt from the exported .gitignore content", got)
	}
}

// HardenedGitFlags returns the fixed Git global options for one repository.
func HardenedGitFlags(gitDir string) []string {
	return append([]string{"--git-dir=" + gitDir}, hardenedGlobalFlags()...)
}

func TestDiffSummaryNamesAndCountsBothFormats(t *testing.T) {
	t.Parallel()
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()
			repo := newRealRepo(t, format)
			writeRepoFile(t, repo, "a.txt", "one\ntwo\n", 0o644)
			base := l0.GitOID(commitRepo(t, repo, "base"))
			writeRepoFile(t, repo, "a.txt", "one\nchanged\nthree\n", 0o644)
			writeRepoFile(t, repo, "dir/b.txt", "new\n", 0o644)
			next := l0.GitOID(commitRepo(t, repo, "next"))
			port := realPort(t, repo)
			entries, err := port.DiffSummary(t.Context(), base, next)
			if err != nil {
				t.Fatalf("DiffSummary: %v", err)
			}
			want := []l0.DriftNoticeEntry{
				{Path: "a.txt", Additions: 2, Deletions: 1},
				{Path: "dir/b.txt", Additions: 1, Deletions: 0},
			}
			if !slices.Equal(entries, want) {
				t.Fatalf("DiffSummary = %+v, want %+v", entries, want)
			}
			if _, err := l0.EvaluateDriftNotice(entries); err != nil {
				t.Fatalf("EvaluateDriftNotice: %v", err)
			}
		})
	}
}

//nolint:gocognit,gocyclo // The test checks exact arg slice, outputs and bounded refusals.
func TestDiffSummaryUsesHardenedArgSliceAndBounds(t *testing.T) {
	t.Parallel()
	gitDir := "/trusted/repo/.git"
	base := l0.GitOID(strings.Repeat("1", 40))
	next := l0.GitOID(strings.Repeat("2", 40))
	newFake := func() *fakeGitRunner {
		return &fakeGitRunner{
			runStream: func(_ context.Context, req oci.StreamRequest) (oci.RawProcessOutput, error) {
				command := strings.Join(req.Args, " ")
				if strings.Contains(command, "config --no-includes --list --null") {
					return oci.RawProcessOutput{ExitCode: 0, Stdout: string(configOutput())}, nil
				}
				if strings.Contains(command, " diff --numstat -z") {
					output := []byte("2\t1\tsrc/a.go\x00" + "-\t-\tassets/logo.png\x00")
					if req.OnStdout != nil {
						if err := req.OnStdout(output); err != nil {
							return oci.RawProcessOutput{}, err
						}
					}
					return oci.RawProcessOutput{ExitCode: 0}, nil
				}
				return oci.RawProcessOutput{ExitCode: 1}, nil
			},
			run: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
				command := strings.Join(req.Args, " ")
				if strings.Contains(command, " rev-parse --show-object-format") {
					return oci.RawProcessOutput{ExitCode: 0, Stdout: "sha1\n"}, nil
				}
				return oci.RawProcessOutput{ExitCode: 1}, nil
			},
		}
	}
	fake := newFake()
	port := &Port{gitDir: gitDir, runner: fake}
	entries, err := port.DiffSummary(t.Context(), base, next)
	if err != nil {
		t.Fatalf("DiffSummary: %v", err)
	}
	want := []l0.DriftNoticeEntry{
		{Path: "assets/logo.png", Additions: 0, Deletions: 0},
		{Path: "src/a.go", Additions: 2, Deletions: 1},
	}
	if !slices.Equal(entries, want) {
		t.Fatalf("DiffSummary = %+v, want %+v", entries, want)
	}
	var diffReq *oci.ProcessRequest
	for index := range fake.streamCalls {
		if strings.Contains(strings.Join(fake.streamCalls[index].Args, " "), " diff ") {
			diffReq = &fake.streamCalls[index].ProcessRequest
			break
		}
	}
	if diffReq == nil {
		t.Fatal("DiffSummary did not run git diff")
	}
	wantArgs := []string{
		"--git-dir=" + gitDir, "--no-replace-objects", "--no-optional-locks",
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "protocol.allow=never",
		"diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv",
		string(base), string(next),
	}
	if !slices.Equal(diffReq.Args, wantArgs) {
		t.Fatalf("git diff args = %q, want %q", diffReq.Args, wantArgs)
	}
	if len(diffReq.Args) == 0 || diffReq.Args[0] == "sh" || !slices.Contains(diffReq.Args, "-c") {
		t.Fatal("DiffSummary did not use the hardened arg-slice runner")
	}

	for name, tc := range map[string]struct {
		output string
		oid    l0.GitOID
	}{
		"over entry cap": {
			output: strings.Repeat("1\t0\tsrc/x.go\x00", l0.MaxDriftNoticeEntries+1),
			oid:    next,
		},
		"invalid oid":      {output: "", oid: l0.GitOID("not-an-oid")},
		"zero base":        {output: "", oid: next},
		"malformed record": {output: "bad-record\x00", oid: next},
		"negative count":   {output: "-1\t0\tsrc/a.go\x00", oid: next},
		"invalid path":     {output: "1\t0\t../escape.go\x00", oid: next},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFake()
			fake.runStream = func(_ context.Context, req oci.StreamRequest) (oci.RawProcessOutput, error) {
				command := strings.Join(req.Args, " ")
				switch {
				case strings.Contains(command, "config --no-includes --list --null"):
					return oci.RawProcessOutput{ExitCode: 0, Stdout: string(configOutput())}, nil
				case strings.Contains(command, " diff --numstat -z"):
					if req.OnStdout != nil {
						if err := req.OnStdout([]byte(tc.output)); err != nil {
							return oci.RawProcessOutput{}, err
						}
					}
					return oci.RawProcessOutput{ExitCode: 0}, nil
				default:
					return oci.RawProcessOutput{ExitCode: 1}, nil
				}
			}
			fake.run = func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
				command := strings.Join(req.Args, " ")
				if strings.Contains(command, " rev-parse --show-object-format") {
					return oci.RawProcessOutput{ExitCode: 0, Stdout: "sha1\n"}, nil
				}
				return oci.RawProcessOutput{ExitCode: 1}, nil
			}
			port := &Port{gitDir: gitDir, runner: fake}
			input := tc.oid
			if name == "zero base" {
				input = l0.ZeroGitOID(l0.GitObjectFormatSHA1)
			}
			entries, err := port.DiffSummary(t.Context(), base, input)
			if err == nil {
				t.Fatalf("DiffSummary = %+v, want refusal", entries)
			}
		})
	}
}

func TestDiffSummaryFailsClosedOnOutputLimit(t *testing.T) {
	t.Parallel()
	gitDir := "/trusted/repo/.git"
	base := l0.GitOID(strings.Repeat("1", 40))
	next := l0.GitOID(strings.Repeat("2", 40))
	fake := &fakeGitRunner{
		runStream: func(_ context.Context, req oci.StreamRequest) (oci.RawProcessOutput, error) {
			if strings.Contains(strings.Join(req.Args, " "), "config --no-includes --list --null") {
				return oci.RawProcessOutput{ExitCode: 0, Stdout: string(configOutput())}, nil
			}
			return oci.RawProcessOutput{}, oci.ErrStreamOutputLimit
		},
		run: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			command := strings.Join(req.Args, " ")
			if strings.Contains(command, " rev-parse --show-object-format") {
				return oci.RawProcessOutput{ExitCode: 0, Stdout: "sha1\n"}, nil
			}
			return oci.RawProcessOutput{}, oci.ErrStreamOutputLimit
		},
	}
	port := &Port{gitDir: gitDir, runner: fake}
	if entries, err := port.DiffSummary(t.Context(), base, next); err == nil {
		t.Fatalf("DiffSummary = %+v, want refusal on stream output limit", entries)
	}
}

// Ensure the fake portal Git used by broker tests also satisfies the extended contract.
func (g portPortalGit) DiffSummary(
	ctx context.Context, _ broker.PortalRef, baseA, baseB l0.GitOID,
) ([]l0.DriftNoticeEntry, error) {
	return g.port.DiffSummary(ctx, baseA, baseB)
}
