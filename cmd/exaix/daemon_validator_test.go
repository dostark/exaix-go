package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

var (
	_ daemon.ValidationTreeFactory = daemonValidationTrees{}
	_ daemon.ValidationTree        = (*daemonValidationTree)(nil)
	_ daemon.FinalizationBroker    = (*broker.Broker)(nil)
	_ daemon.EffectReceiptReader   = (*journalstore.Store)(nil)
)

func validationTestEntry(t *testing.T, path, body string) l0.TreeEntry {
	t.Helper()
	raw := []byte(body)
	oid, err := l0.BlobOID(l0.GitObjectFormatSHA1, raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return l0.TreeEntry{
		Path: path, Kind: l0.TreeEntryKindFile, Mode: 0o100644, Size: int64(len(raw)),
		GitOID: oid, SHA256: leaf.Digest(hex.EncodeToString(sum[:])),
	}
}

func writeValidationEntry(
	t *testing.T, sink interface {
		WriteEntry(context.Context, l0.TreeEntry, func(func([]byte) error) error) error
	},
	entry l0.TreeEntry, body string,
) {
	t.Helper()
	if err := sink.WriteEntry(t.Context(), entry, func(emit func([]byte) error) error {
		return emit([]byte(body))
	}); err != nil {
		t.Fatalf("WriteEntry(%s): %v", entry.Path, err)
	}
}

func TestDaemonValidationTreeAssemblesRestoresAndReleases(t *testing.T) {
	tree, err := (daemonValidationTrees{}).PrepareValidationTree(t.Context(), "validation-1", "run-validation-1")
	if err != nil {
		t.Fatalf("PrepareValidationTree: %v", err)
	}
	released := false
	defer func() {
		if !released {
			_ = tree.Release()
		}
	}()
	if tree.WorkRoot() != tree.WorkDir() || tree.DepsRoot() != tree.DepsDir() ||
		tree.WorkDir() == tree.DepsDir() {
		t.Fatalf("tree paths work=%q/%q deps=%q/%q",
			tree.WorkRoot(), tree.WorkDir(), tree.DepsRoot(), tree.DepsDir())
	}
	if info, statErr := os.Stat(tree.WorkDir()); statErr != nil || !info.IsDir() {
		t.Fatalf("work dir stat = %v, %v", info, statErr)
	}
	candidateEntry := validationTestEntry(t, "pkg/a_test.go", "candidate test")
	writeValidationEntry(t, tree.CandidateSink(), candidateEntry, "candidate test")
	writeValidationEntry(t, tree.BaseSink(), candidateEntry, "base test")
	raw, err := os.ReadFile(filepath.Join(tree.WorkDir(), "pkg", "a_test.go"))
	if err != nil || string(raw) != "base test" {
		t.Fatalf("restored base test = %q, %v; want base test", raw, err)
	}
	workDir := tree.WorkDir()
	rootDir := filepath.Dir(workDir)
	if err := tree.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	released = true
	if _, statErr := os.Stat(rootDir); !os.IsNotExist(statErr) {
		t.Fatalf("validation root remains after release: %v", statErr)
	}
	if slices.Contains([]string{tree.WorkDir(), tree.DepsDir()}, rootDir) {
		t.Fatalf("validation root equals work or deps dir: %q", rootDir)
	}
}

func TestFixDaemonValidationTreeResolvesSymlinkedTempRoot(t *testing.T) {
	root := t.TempDir()
	realRoot := filepath.Join(root, "real")
	if err := os.Mkdir(realRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(realRoot, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", link)
	tree, err := (daemonValidationTrees{}).PrepareValidationTree(
		t.Context(), "validation-symlink", "run-symlink")
	if err != nil {
		t.Fatalf("PrepareValidationTree: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(realRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tree.WorkDir(), resolvedRoot+string(os.PathSeparator)) {
		t.Fatalf("work dir = %q, want under resolved root %q", tree.WorkDir(), resolvedRoot)
	}
	entry := validationTestEntry(t, "pkg/a_test.go", "candidate")
	writeValidationEntry(t, tree.CandidateSink(), entry, "candidate")
	workDir := tree.WorkDir()
	if err := tree.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Fatalf("work dir remains after release: %v", statErr)
	}
	if info, statErr := os.Stat(realRoot); statErr != nil || !info.IsDir() {
		t.Fatalf("real temp root state = %+v, %v; want existing directory", info, statErr)
	}
}

func TestFixDaemonValidationTreeOwnerOnlyPermissions(t *testing.T) {
	tree, err := (daemonValidationTrees{}).PrepareValidationTree(
		t.Context(), "validation-perms", "run-perms")
	if err != nil {
		t.Fatalf("PrepareValidationTree: %v", err)
	}
	defer func() { _ = tree.Release() }()
	root := filepath.Dir(tree.WorkDir())
	for _, dir := range []string{root, tree.WorkDir(), tree.DepsDir()} {
		info, statErr := os.Stat(dir)
		if statErr != nil {
			t.Fatalf("stat %q: %v", dir, statErr)
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 || perm != 0o700 {
			t.Fatalf("%s mode = %o, want 0700", dir, perm)
		}
	}
	entry := validationTestEntry(t, "pkg/a_test.go", "candidate")
	writeValidationEntry(t, tree.CandidateSink(), entry, "candidate")
	filePath := filepath.Join(tree.WorkDir(), "pkg", "a_test.go")
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 || perm != 0o600 {
		t.Fatalf("validation file mode = %o, want 0600", perm)
	}
	parent, err := os.Stat(filepath.Dir(filePath))
	if err != nil {
		t.Fatal(err)
	}
	if perm := parent.Mode().Perm(); perm != 0o700 {
		t.Fatalf("validation parent dir mode = %o, want 0700", perm)
	}
	execEntry := validationTestEntry(t, "scripts/run.sh", "#!/bin/sh\n")
	execEntry.Mode = 0o100755
	writeValidationEntry(t, tree.CandidateSink(), execEntry, "#!/bin/sh\n")
	execInfo, err := os.Stat(filepath.Join(tree.WorkDir(), "scripts", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := execInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("validation executable mode = %o, want 0700", perm)
	}
}

type validationRuntimeFake struct {
	mu          sync.Mutex
	ops         []string
	err         error
	handOverErr map[string]error
	reclaimErr  map[string]error
}

func (r *validationRuntimeFake) HandOverWork(_ context.Context, dir string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ops = append(r.ops, "handover:"+dir)
	if err := r.handOverErr[dir]; err != nil {
		return err
	}
	return r.err
}

func (r *validationRuntimeFake) ReclaimWork(_ context.Context, dir string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ops = append(r.ops, "reclaim:"+dir)
	if err := r.reclaimErr[dir]; err != nil {
		return err
	}
	return r.err
}

func (r *validationRuntimeFake) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ops...)
}

func TestFixDaemonValidationTreeHandsOverAndReclaimsApprovedCache(t *testing.T) {
	depsRoot := t.TempDir()
	cacheDir := filepath.Join(depsRoot, "run-cache")
	if err := os.Mkdir(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(cacheDir, "go", "modcache", "marker")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("cached"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtime := &validationRuntimeFake{}
	tree, err := (daemonValidationTrees{depsRoot: depsRoot, runtime: runtime}).
		PrepareValidationTree(t.Context(), "validation-handover", "run-cache")
	if err != nil {
		t.Fatalf("PrepareValidationTree: %v", err)
	}
	if tree.DepsDir() != cacheDir || tree.DepsRoot() != cacheDir {
		t.Fatalf("deps = %q/%q, want approved cache %q", tree.DepsRoot(), tree.DepsDir(), cacheDir)
	}
	markerPath := filepath.Join(tree.DepsDir(), "go", "modcache", "marker")
	if raw, readErr := os.ReadFile(markerPath); readErr != nil || string(raw) != "cached" {
		t.Fatalf("cache marker = %q, %v", raw, readErr)
	}
	if err := tree.HandOver(t.Context()); err != nil {
		t.Fatalf("HandOver: %v", err)
	}
	if err := tree.Reclaim(t.Context()); err != nil {
		t.Fatalf("Reclaim: %v", err)
	}
	workDir := tree.WorkDir()
	if err := tree.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	ops := runtime.snapshot()
	want := []string{
		"handover:" + workDir, "handover:" + cacheDir,
		"reclaim:" + cacheDir, "reclaim:" + workDir,
	}
	if !slices.Equal(ops, want) {
		t.Fatalf("runtime operations = %v, want %v", ops, want)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("approved cache removed on release: %v", err)
	}
}

func TestFixDaemonValidationTreeHandOverFailureRollsBackWork(t *testing.T) {
	depsRoot := t.TempDir()
	cacheDir := filepath.Join(depsRoot, "run-rollback")
	if err := os.Mkdir(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(cacheDir, "marker")
	if err := os.WriteFile(marker, []byte("cached"), 0o600); err != nil {
		t.Fatal(err)
	}
	handOverErr := errors.New("deps chown failed")
	runtime := &validationRuntimeFake{
		handOverErr: map[string]error{cacheDir: handOverErr},
	}
	tree, err := (daemonValidationTrees{depsRoot: depsRoot, runtime: runtime}).
		PrepareValidationTree(t.Context(), "validation-rollback", "run-rollback")
	if err != nil {
		t.Fatalf("PrepareValidationTree: %v", err)
	}
	workDir := tree.WorkDir()
	if err := tree.HandOver(t.Context()); !errors.Is(err, handOverErr) {
		t.Fatalf("HandOver error = %v, want %v", err, handOverErr)
	}
	if err := tree.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	ops := runtime.snapshot()
	want := []string{
		"handover:" + workDir, "handover:" + cacheDir,
		"reclaim:" + cacheDir, "reclaim:" + workDir,
	}
	if !slices.Equal(ops, want) {
		t.Fatalf("runtime operations = %v, want %v", ops, want)
	}
	if _, statErr := os.Stat(filepath.Dir(workDir)); !os.IsNotExist(statErr) {
		t.Fatalf("validation tree remains after release: %v", statErr)
	}
	if raw, readErr := os.ReadFile(marker); readErr != nil || string(raw) != "cached" {
		t.Fatalf("approved cache = %q, %v; want retained cache", raw, readErr)
	}
}

func TestFixDaemonValidationTreeWorkHandOverFailureReclaims(t *testing.T) {
	depsRoot := t.TempDir()
	cacheDir := filepath.Join(depsRoot, "run-work-fail")
	if err := os.Mkdir(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(cacheDir, "marker")
	if err := os.WriteFile(marker, []byte("cached"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtime := &validationRuntimeFake{}
	tree, err := (daemonValidationTrees{depsRoot: depsRoot, runtime: runtime}).
		PrepareValidationTree(t.Context(), "validation-work-fail", "run-work-fail")
	if err != nil {
		t.Fatalf("PrepareValidationTree: %v", err)
	}
	workDir := tree.WorkDir()
	workErr := errors.New("work chown failed")
	runtime.handOverErr = map[string]error{workDir: workErr}
	if handOverErr := tree.HandOver(t.Context()); !errors.Is(handOverErr, workErr) {
		t.Fatalf("HandOver error = %v, want %v", handOverErr, workErr)
	}
	if err := tree.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	ops := runtime.snapshot()
	want := []string{"handover:" + workDir, "reclaim:" + workDir}
	if !slices.Equal(ops, want) {
		t.Fatalf("runtime operations = %v, want %v", ops, want)
	}
	if _, statErr := os.Stat(filepath.Dir(workDir)); !os.IsNotExist(statErr) {
		t.Fatalf("validation tree remains after release: %v", statErr)
	}
	if raw, readErr := os.ReadFile(marker); readErr != nil || string(raw) != "cached" {
		t.Fatalf("approved cache = %q, %v; want retained cache", raw, readErr)
	}
}

func TestFixDaemonValidationTreeReclaimAttemptsWorkAfterDepsFailure(t *testing.T) {
	depsRoot := t.TempDir()
	cacheDir := filepath.Join(depsRoot, "run-reclaim")
	if err := os.Mkdir(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	depsErr := errors.New("deps reclaim failed")
	runtime := &validationRuntimeFake{
		reclaimErr: map[string]error{cacheDir: depsErr},
	}
	tree, err := (daemonValidationTrees{depsRoot: depsRoot, runtime: runtime}).
		PrepareValidationTree(t.Context(), "validation-reclaim", "run-reclaim")
	if err != nil {
		t.Fatalf("PrepareValidationTree: %v", err)
	}
	defer func() { _ = tree.Release() }()
	workDir := tree.WorkDir()
	if err := tree.HandOver(t.Context()); err != nil {
		t.Fatalf("HandOver: %v", err)
	}
	reclaimErr := tree.Reclaim(t.Context())
	if !errors.Is(reclaimErr, depsErr) {
		t.Fatalf("Reclaim error = %v, want %v", reclaimErr, depsErr)
	}
	ops := runtime.snapshot()
	want := []string{
		"handover:" + workDir, "handover:" + cacheDir,
		"reclaim:" + cacheDir, "reclaim:" + workDir,
	}
	if !slices.Equal(ops, want) {
		t.Fatalf("runtime operations = %v, want %v", ops, want)
	}
	if err := tree.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, statErr := os.Stat(filepath.Dir(workDir)); !os.IsNotExist(statErr) {
		t.Fatalf("validation tree remains after release: %v", statErr)
	}
}

func cmdValidationTaskFiles(t *testing.T) map[string][]byte {
	t.Helper()
	raw, err := attempt.EncodeExecutionTask(execTestTask())
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		attempt.ExecutionTaskPath:   raw,
		attempt.ExecutionPromptPath: []byte("execute the step"),
	}
}

//nolint:gocognit,gocyclo // The test checks the default, custom and refused dependency cache paths together.
func TestFixRunDepsRootUsesConfiguredDepsPath(t *testing.T) {
	defaultCfg, err := schemas.DecodeConfig([]byte("[system]\nroot = \".\"\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	if defaultCfg.Paths.Runtime != ".exa" || defaultCfg.Paths.Deps != ".exa-deps" {
		t.Fatalf("default paths runtime=%q deps=%q, want .exa/.exa-deps",
			defaultCfg.Paths.Runtime, defaultCfg.Paths.Deps)
	}
	root := resolvedTempDir(t)
	depsRoot, err := ensureRunDepsRoot(root, defaultCfg.Paths)
	if err != nil {
		t.Fatalf("ensureRunDepsRoot default: %v", err)
	}
	want := filepath.Join(root, ".exa-deps")
	if depsRoot != want {
		t.Fatalf("default deps root = %q, want %q", depsRoot, want)
	}
	if strings.HasPrefix(depsRoot, filepath.Join(root, defaultCfg.Paths.Runtime)+string(os.PathSeparator)) {
		t.Fatalf("default deps root %q lies under the runtime directory", depsRoot)
	}
	cacheDir, err := ensureRunDepsDir(depsRoot, "run-default-deps")
	if err != nil {
		t.Fatalf("ensureRunDepsDir: %v", err)
	}
	if cacheDir != filepath.Join(want, "run-default-deps") {
		t.Fatalf("run deps dir = %q, want under %q", cacheDir, want)
	}
	info, err := os.Stat(cacheDir)
	if err != nil || info.Mode().Perm() != runDepsDirMode {
		t.Fatalf("run deps dir stat = %+v, %v; want mode %o", info, err, runDepsDirMode)
	}

	customRoot := resolvedTempDir(t)
	customCfg := defaultCfg
	customCfg.Paths.Runtime = "state"
	customCfg.Paths.Deps = "cache/deps"
	customDeps, err := ensureRunDepsRoot(customRoot, customCfg.Paths)
	if err != nil {
		t.Fatalf("ensureRunDepsRoot custom: %v", err)
	}
	if customDeps != filepath.Join(customRoot, "cache", "deps") {
		t.Fatalf("custom deps root = %q, want %q", customDeps, filepath.Join(customRoot, "cache", "deps"))
	}

	target := resolvedTempDir(t)
	invalid := map[string]string{
		"unclean":       "cache//deps",
		"traversal":     "../escape",
		"absolute":      "/tmp/deps",
		"exa":           ".exa/deps",
		"daemon socket": "cache/daemon.sock",
		"symlink":       "linked",
		"backslash":     `cache\deps`,
	}
	for name, configured := range invalid {
		t.Run(name, func(t *testing.T) {
			testRoot := resolvedTempDir(t)
			if name == "symlink" {
				if linkErr := os.Symlink(target, filepath.Join(testRoot, "linked")); linkErr != nil {
					t.Fatal(linkErr)
				}
			}
			paths := defaultCfg.Paths
			paths.Deps = configured
			if _, depsErr := ensureRunDepsRoot(testRoot, paths); depsErr == nil {
				t.Fatalf("ensureRunDepsRoot(%q) succeeded, want refusal", configured)
			}
		})
	}

	runtimeOverlaps := []struct {
		name, runtime, deps string
	}{
		{"equal", "state", "state"},
		{"inside", "state", "state/deps"},
		{"ancestor", "state/cache", "state"},
	}
	for _, tc := range runtimeOverlaps {
		t.Run("runtime overlap "+tc.name, func(t *testing.T) {
			testRoot := resolvedTempDir(t)
			paths := defaultCfg.Paths
			paths.Runtime = tc.runtime
			paths.Deps = tc.deps
			if _, depsErr := ensureRunDepsRoot(testRoot, paths); !errors.Is(depsErr, errValidationDepsRoot) {
				t.Fatalf("ensureRunDepsRoot(runtime=%q, deps=%q) error = %v, want %v",
					tc.runtime, tc.deps, depsErr, errValidationDepsRoot)
			}
		})
	}
}

//nolint:gocognit,gocyclo // The test prepares two attempts and checks every cache retention assertion together.
func TestFixDaemonAttemptWorkspacesPersistsRunDepsCacheAcrossAttempts(t *testing.T) {
	depsRoot := t.TempDir()
	exe := filepath.Join(t.TempDir(), "exaix")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	workspaces := daemonAttemptWorkspaces{
		logger: slog.New(slog.DiscardHandler), executable: exe, depsRoot: depsRoot,
	}
	assets := daemon.AttemptAssets{Files: cmdValidationTaskFiles(t)}
	const runID = leaf.RunID("run-deps-cache")
	firstIdentity := daemon.AttemptIdentity{
		AttemptID: execTestAttemptID, TraceID: "trace-1", Token: execTestToken,
		Task: daemon.AttemptTaskExecuteStep, CompletionTimeout: 30 * time.Second, RunID: runID,
	}
	first, err := workspaces.Prepare(t.Context(), firstIdentity, assets)
	if err != nil {
		t.Fatalf("Prepare first: %v", err)
	}
	firstExec, ok := first.(daemon.ExecutionWorkspace)
	if !ok {
		t.Fatal("first workspace is not an ExecutionWorkspace")
	}
	deps1 := firstExec.DepsDir()
	wantDeps := filepath.Join(depsRoot, string(runID))
	if deps1 != wantDeps {
		t.Fatalf("first deps dir = %q, want %q", deps1, wantDeps)
	}
	marker := filepath.Join(deps1, "go", "modcache", "example.com", "dep@v1.0.0", "go.mod")
	if mkdirErr := os.MkdirAll(filepath.Dir(marker), 0o700); mkdirErr != nil {
		t.Fatal(mkdirErr)
	}
	if writeErr := os.WriteFile(marker, []byte("module example.com/dep\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, releaseErr := first.Release(false); releaseErr != nil {
		t.Fatalf("release first: %v", releaseErr)
	}
	if raw, readErr := os.ReadFile(marker); readErr != nil || string(raw) != "module example.com/dep\n" {
		t.Fatalf("deps cache after first release = %q, %v", raw, readErr)
	}
	secondIdentity := firstIdentity
	secondIdentity.AttemptID = "7f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
	second, err := workspaces.Prepare(t.Context(), secondIdentity, assets)
	if err != nil {
		t.Fatalf("Prepare second: %v", err)
	}
	defer func() { _, _ = second.Release(false) }()
	secondExec, ok := second.(daemon.ExecutionWorkspace)
	if !ok {
		t.Fatal("second workspace is not an ExecutionWorkspace")
	}
	deps2 := secondExec.DepsDir()
	if deps2 != deps1 {
		t.Fatalf("second deps dir = %q, want retained %q", deps2, deps1)
	}
	if raw, readErr := os.ReadFile(marker); readErr != nil || string(raw) != "module example.com/dep\n" {
		t.Fatalf("deps cache for second attempt = %q, %v", raw, readErr)
	}
	if info, statErr := os.Stat(deps2); statErr != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("deps dir stat = %+v, %v; want 0700", info, statErr)
	}
}
