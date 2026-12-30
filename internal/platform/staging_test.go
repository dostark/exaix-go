//go:build linux

package platform_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	stagingAttemptID = "11111111-2222-4333-8444-555555555555"
	stagingToken     = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
	modeAttemptRoot  = 0o711
	modeOwnerDir     = 0o700
	modeAssetDir     = 0o555
	modeAssetFile    = 0o444
	modeOwnerFile    = 0o600
	exaDirSegment    = ".exa"
)

func stagingAssets() map[string][]byte {
	return map[string][]byte{
		"blueprints/coder.md":           []byte("# coder\n"),
		"skills/code-review/SKILL.md":   []byte("---\nname: code-review\n---\n"),
		"skills/code-review/exaix.yaml": []byte("triggers: {}\n"),
	}
}

func prepareWorkspace(t *testing.T, files map[string][]byte) *platform.AttemptWorkspace {
	t.Helper()
	ws, err := platform.PrepareAttemptWorkspace(stagingAttemptID, stagingToken, files, attempt.DefaultAssetPolicy())
	if err != nil {
		t.Fatalf("PrepareAttemptWorkspace: %v", err)
	}
	t.Cleanup(func() { _, _ = ws.Release(false) })
	return ws
}

func workspaceRoot(ws *platform.AttemptWorkspace) string {
	return filepath.Dir(ws.EnvFile())
}

func wantMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want || info.Mode()&fs.ModeSymlink != 0 {
		t.Fatalf("%s mode = %v, want %o", path, info.Mode(), want)
	}
}

func mountSource(t *testing.T, ws *platform.AttemptWorkspace, target string) string {
	t.Helper()
	for _, m := range ws.Mounts() {
		if m.Target == target {
			return m.Source
		}
	}
	t.Fatalf("no mount for %s in %+v", target, ws.Mounts())
	return ""
}

func cleanProof(t *testing.T) attempt.RemovalProof {
	t.Helper()
	proof, err := attempt.NewRemovalProof(attempt.AttemptOutcome{CleanedUp: true}, stagingAttemptID)
	if err != nil {
		t.Fatal(err)
	}
	return proof
}

func assertStagedAssets(t *testing.T, assets string) {
	t.Helper()
	dirs := []string{assets, filepath.Join(assets, "blueprints"), filepath.Join(assets, "skills", "code-review")}
	for _, dir := range dirs {
		wantMode(t, dir, modeAssetDir)
	}
	for rel, want := range stagingAssets() {
		path := filepath.Join(assets, filepath.FromSlash(rel))
		wantMode(t, path, modeAssetFile)
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s = %q, %v", rel, got, err)
		}
	}
}

func TestPrepareAttemptWorkspaceStagesReadOnlyAssets(t *testing.T) {
	ws := prepareWorkspace(t, stagingAssets())
	root := workspaceRoot(ws)
	if resolved, err := filepath.EvalSymlinks(root); err != nil || resolved != root {
		t.Fatalf("root %q resolves to %q, %v", root, resolved, err)
	}
	if slices.Contains(strings.Split(root, string(filepath.Separator)), exaDirSegment) {
		t.Fatalf("root %q lies under .exa", root)
	}
	wantMode(t, root, modeAttemptRoot)
	wantMode(t, ws.IPCDir(), modeAttemptRoot)
	wantMode(t, ws.EnvFile(), modeOwnerFile)
	envData, err := os.ReadFile(ws.EnvFile())
	if err != nil || string(envData) != attempt.EnvAttemptToken+"="+stagingToken+"\n" {
		t.Fatalf("token.env = %q, %v", envData, err)
	}

	assertStagedAssets(t, mountSource(t, ws, attempt.ContainerAssetsDir))
	wantMode(t, mountSource(t, ws, attempt.ContainerStagingDir), modeOwnerDir)
	if got := mountSource(t, ws, attempt.ContainerWorkerSocket); got != filepath.Join(ws.IPCDir(), "worker.sock") {
		t.Fatalf("worker.sock source = %q", got)
	}
	exe := mountSource(t, ws, attempt.ContainerExecutable)
	if resolved, err := filepath.EvalSymlinks(exe); err != nil || resolved != exe {
		t.Fatalf("executable source %q is not resolved: %v", exe, err)
	}
	for _, m := range ws.Mounts() {
		if m.Target != attempt.ContainerExecutable && !strings.HasPrefix(m.Source, root+string(filepath.Separator)) {
			t.Fatalf("mount %+v lies outside the attempt root %q", m, root)
		}
	}
}

func TestAttemptWorkspaceModesForSubordinateUID(t *testing.T) {
	ws := prepareWorkspace(t, stagingAssets())
	root := workspaceRoot(ws)
	if ws.StagingDir() != filepath.Join(root, "staging") {
		t.Fatalf("StagingDir() = %q, want %q", ws.StagingDir(), filepath.Join(root, "staging"))
	}
	if ws.SeccompProfile() != filepath.Join(root, "seccomp.json") {
		t.Fatalf("SeccompProfile() = %q, want %q", ws.SeccompProfile(), filepath.Join(root, "seccomp.json"))
	}
	expected := map[string]fs.FileMode{
		root:                          modeAttemptRoot,
		ws.IPCDir():                   modeAttemptRoot,
		ws.StagingDir():               modeOwnerDir,
		ws.EnvFile():                  modeOwnerFile,
		ws.SeccompProfile():           modeAssetFile,
		filepath.Join(root, "assets"): modeAssetDir,
		filepath.Join(root, "assets", "blueprints"):                          modeAssetDir,
		filepath.Join(root, "assets", "blueprints", "coder.md"):              modeAssetFile,
		filepath.Join(root, "assets", "skills"):                              modeAssetDir,
		filepath.Join(root, "assets", "skills", "code-review"):               modeAssetDir,
		filepath.Join(root, "assets", "skills", "code-review", "SKILL.md"):   modeAssetFile,
		filepath.Join(root, "assets", "skills", "code-review", "exaix.yaml"): modeAssetFile,
	}
	seen := map[string]bool{}
	if err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		want, ok := expected[path]
		if !ok {
			t.Fatalf("unexpected workspace entry %q", path)
		}
		wantMode(t, path, want)
		seen[path] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != len(expected) {
		t.Fatalf("checked %d entries, want %d", len(seen), len(expected))
	}
}

func TestPrepareAttemptWorkspaceRefusesAssetOverBudget(t *testing.T) {
	tooMany := map[string][]byte{}
	for i := range attempt.MaxAssetFiles + 1 {
		tooMany["skills/s"+strconv.Itoa(i)+"/SKILL.md"] = []byte("x")
	}
	tooLarge := map[string][]byte{"a": make([]byte, attempt.MaxAssetBytes), "b": {0}}
	refused := map[string]struct {
		files map[string][]byte
		want  error
	}{
		"65 files":        {tooMany, attempt.ErrAssetBudgetExceeded},
		"4 MiB plus one":  {tooLarge, attempt.ErrAssetBudgetExceeded},
		"traversal path":  {map[string][]byte{"../escape": {0}}, platform.ErrAttemptWorkspace},
		"absolute path":   {map[string][]byte{"/etc/x": {0}}, platform.ErrAttemptWorkspace},
		"file over a dir": {map[string][]byte{"a": {0}, "a/b": {0}}, platform.ErrAttemptWorkspace},
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			policy := attempt.DefaultAssetPolicy()
			_, err := platform.PrepareAttemptWorkspace(stagingAttemptID, stagingToken, tc.files, policy)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Fatalf("a refused workspace left %d entries", len(left))
			}
		})
	}
	for name, args := range map[string][2]string{
		"bad attempt id": {"not-a-uuid", stagingToken},
		"bad token":      {stagingAttemptID, "token\nEXTRA=1"},
	} {
		if _, err := platform.PrepareAttemptWorkspace(args[0], args[1], stagingAssets(),
			attempt.DefaultAssetPolicy()); !errors.Is(err, platform.ErrAttemptWorkspace) {
			t.Fatalf("%s error = %v, want ErrAttemptWorkspace", name, err)
		}
	}
}

func TestInspectAttemptStagingQuarantinesSymlinksAndOverBudget(t *testing.T) {
	ws := prepareWorkspace(t, stagingAssets())
	staging := mountSource(t, ws, attempt.ContainerStagingDir)
	writeTree(t, staging, map[string]string{"probe.json": `{"ok":true}`, "out/result.txt": "done"})
	report, err := ws.Inspect(t.Context(), cleanProof(t), attempt.DefaultStagingPolicy())
	if err != nil || !report.OK || report.Quarantined {
		t.Fatalf("clean staging = %+v, %v", report, err)
	}
	sum := sha256.Sum256([]byte(`{"ok":true}`))
	if len(report.Entries) != 2 || report.Entries[1].RelPath != "probe.json" ||
		report.Entries[1].SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("entries = %+v, want both files with digests", report.Entries)
	}

	small := attempt.DefaultStagingPolicy()
	small.MaxFileBytes = 4
	cases := map[string]struct {
		plant  func(t *testing.T, dir string)
		policy attempt.StagingPolicy
		want   string
	}{
		"symlink": {func(t *testing.T, dir string) {
			t.Helper()
			mustDo(t, os.Symlink("/etc/passwd", filepath.Join(dir, "link")))
		}, attempt.DefaultStagingPolicy(), attempt.StagingViolationSymlink},
		"hard link": {func(t *testing.T, dir string) {
			t.Helper()
			writeTree(t, dir, map[string]string{"a": "x"})
			mustDo(t, os.Link(filepath.Join(dir, "a"), filepath.Join(dir, "b")))
		}, attempt.DefaultStagingPolicy(), attempt.StagingViolationHardLink},
		"fifo": {func(t *testing.T, dir string) {
			t.Helper()
			mustDo(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), modeOwnerFile))
		}, attempt.DefaultStagingPolicy(), attempt.StagingViolationSpecialFile},
		"oversized file": {func(t *testing.T, dir string) {
			t.Helper()
			writeTree(t, dir, map[string]string{"big": "12345"})
		}, small, attempt.StagingViolationFileTooLarge},
		"too deep": {func(t *testing.T, dir string) {
			t.Helper()
			writeTree(t, dir, map[string]string{"a/b/c/d/e/f/g/h/i/j.txt": "x"})
		}, attempt.DefaultStagingPolicy(), attempt.StagingViolationTooDeep},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			ws := prepareWorkspace(t, stagingAssets())
			ws.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
			tc.plant(t, mountSource(t, ws, attempt.ContainerStagingDir))
			report, err := ws.Inspect(t.Context(), cleanProof(t), tc.policy)
			if err != nil || report.OK || !report.Quarantined || !slices.Contains(report.Violations, tc.want) {
				t.Fatalf("report = %+v, %v, want quarantine with %q", report, err, tc.want)
			}
			logged := logs.String()
			if !strings.Contains(logged, platform.RecordStagingQuarantined) ||
				!strings.Contains(logged, stagingAttemptID) || strings.Contains(logged, workspaceRoot(ws)) {
				t.Fatalf("logs = %q, want %s with the attempt ID and no host path", logged,
					platform.RecordStagingQuarantined)
			}
		})
	}
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestInspectAttemptStagingRequiresRemovalProof(t *testing.T) {
	ws := prepareWorkspace(t, stagingAssets())
	staging := mountSource(t, ws, attempt.ContainerStagingDir)
	mustDo(t, syscall.Mkfifo(filepath.Join(staging, "pipe"), modeOwnerFile))
	otherProof, err := attempt.NewRemovalProof(attempt.AttemptOutcome{CleanedUp: true},
		"66666666-7777-4888-9999-aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	for name, proof := range map[string]attempt.RemovalProof{"zero": {}, "other attempt": otherProof} {
		report, err := ws.Inspect(t.Context(), proof, attempt.DefaultStagingPolicy())
		if !errors.Is(err, attempt.ErrRemovalUnverified) || report.OK || len(report.Entries) != 0 {
			t.Fatalf("%s proof = %+v, %v, want ErrRemovalUnverified before any read", name, report, err)
		}
	}
}

func removeKeptTree(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, modeOwnerDir)
		}
		return nil
	})
	if err := os.RemoveAll(dir); err != nil {
		t.Errorf("remove kept tree: %v", err)
	}
}

func TestReleaseRemovesTokenFirst(t *testing.T) {
	kept := prepareWorkspace(t, stagingAssets())
	writeTree(t, mountSource(t, kept, attempt.ContainerStagingDir), map[string]string{"probe.json": "{}"})
	dir, err := kept.Release(true)
	if err != nil || dir != workspaceRoot(kept) {
		t.Fatalf("Release(true) = %q, %v, want the attempt root", dir, err)
	}
	t.Cleanup(func() { removeKeptTree(t, dir) })
	if _, err := os.Lstat(filepath.Join(dir, "token.env")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("kept token.env: %v, want removed", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "staging", "probe.json")); err != nil {
		t.Fatalf("kept staging file: %v", err)
	}

	removed := prepareWorkspace(t, stagingAssets())
	staging := mountSource(t, removed, attempt.ContainerStagingDir)
	writeTree(t, staging, map[string]string{"locked/file": "x"})
	mustDo(t, os.Chmod(filepath.Join(staging, "locked"), 0))
	root := workspaceRoot(removed)
	if dir, err := removed.Release(false); err != nil || dir != "" {
		t.Fatalf("Release(false) = %q, %v", dir, err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("released root: %v, want removed", err)
	}
}

func stagingResolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func executionTestExecutable(t *testing.T) string {
	t.Helper()
	path := filepath.Join(stagingResolvedTempDir(t), "exaix")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func executionTestTask() attempt.ExecutionTask {
	return attempt.ExecutionTask{
		SchemaVersion: 1, RunID: "run-stage", RequestID: "req-stage", Step: 1, Title: "Write file",
		Prompt: attempt.ExecutionPrompt{
			Role: "coder", Capabilities: []string{"write_file"}, Request: "write", Plan: "step",
			Portal: "portal", TraceID: "trace",
		},
		Actions: []attempt.ExecutionAction{{
			Tool: "write_file", Params: []byte(`{"path":"a.txt","content":"x"}`),
		}},
		AllowedTools: []string{
			"read_file", "write_file", "list_directory", "create_directory", "delete_file",
		},
		MaxIterations: 10, MaxToolCalls: attempt.DefaultExecutionMaxToolCalls,
		MaxFileBytes: attempt.DefaultExecutionMaxFileBytes, ToolResultHistoryMaxChars: 4000,
		GrepMaxResults: 50, GrepExcludeDirs: []string{},
		Temperature: 0.1, MaxTokens: 8192,
	}
}

func executionTestFiles(t *testing.T) map[string][]byte {
	t.Helper()
	raw, err := attempt.EncodeExecutionTask(executionTestTask())
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		attempt.ExecutionTaskPath:   raw,
		attempt.ExecutionPromptPath: []byte("execute the step"),
	}
}

func TestExecuteStepWorkspaceHasFiveMounts(t *testing.T) {
	ws, err := platform.PrepareExecuteWorkspace(
		stagingAttemptID, stagingToken, executionTestFiles(t), executionTestExecutable(t), 30*time.Second,
	)
	if err != nil {
		t.Fatalf("PrepareExecuteWorkspace: %v", err)
	}
	t.Cleanup(func() { _, _ = ws.Release(false) })
	root := workspaceRoot(ws)
	if ws.WorkDir() != filepath.Join(root, "work") {
		t.Fatalf("WorkDir() = %q, want %q", ws.WorkDir(), filepath.Join(root, "work"))
	}
	wantMode(t, ws.WorkDir(), modeOwnerDir)
	workRoot := ws.Work()
	if workRoot == nil {
		t.Fatal("Work() = nil")
	}
	if info, statErr := workRoot.Lstat("."); statErr != nil || !info.IsDir() {
		t.Fatalf("Work() root = %+v, %v", info, statErr)
	}
	_ = workRoot.Close()
	mounts := ws.Mounts()
	if len(mounts) != 5 {
		t.Fatalf("Mounts() = %+v, want five mounts", mounts)
	}
	wantTargets := []string{
		attempt.ContainerAssetsDir, attempt.ContainerStagingDir,
		attempt.ContainerWorkerSocket, attempt.ContainerExecutable, attempt.ContainerWorkDir,
	}
	for index, mount := range mounts {
		if mount.Target != wantTargets[index] {
			t.Fatalf("mount %d = %+v, want target %q", index, mount, wantTargets[index])
		}
	}
	workMount := mounts[4]
	if workMount.Source != ws.WorkDir() || workMount.ReadOnly {
		t.Fatalf("work mount = %+v, want RW source WorkDir()", workMount)
	}
	other := prepareWorkspace(t, stagingAssets())
	if len(other.Mounts()) != 4 {
		t.Fatalf("non-execute Mounts() = %+v, want four", other.Mounts())
	}
	if _, statErr := os.Lstat(filepath.Join(workspaceRoot(other), "work")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("non-execute workspace has work dir: %v", statErr)
	}
}

func TestExecuteStepWorkspaceAssetValidation(t *testing.T) {
	executable := executionTestExecutable(t)
	valid := executionTestFiles(t)
	invalidTask := map[string][]byte{}
	for key, value := range valid {
		invalidTask[key] = append([]byte(nil), value...)
	}
	invalidTask[attempt.ExecutionTaskPath] = []byte(`{"schema_version":2}`)
	extra := map[string][]byte{}
	for key, value := range valid {
		extra[key] = append([]byte(nil), value...)
	}
	extra["task/extra.txt"] = []byte("extra")
	missingPrompt := map[string][]byte{attempt.ExecutionTaskPath: valid[attempt.ExecutionTaskPath]}
	missingTask := map[string][]byte{attempt.ExecutionPromptPath: valid[attempt.ExecutionPromptPath]}
	invalidPrompt := map[string][]byte{}
	for key, value := range valid {
		invalidPrompt[key] = append([]byte(nil), value...)
	}
	invalidPrompt[attempt.ExecutionPromptPath] = []byte("bad\xff")
	emptyPrompt := map[string][]byte{}
	for key, value := range valid {
		emptyPrompt[key] = append([]byte(nil), value...)
	}
	emptyPrompt[attempt.ExecutionPromptPath] = []byte{}
	overPrompt := map[string][]byte{}
	for key, value := range valid {
		overPrompt[key] = append([]byte(nil), value...)
	}
	overPrompt[attempt.ExecutionPromptPath] = []byte(strings.Repeat("a", attempt.MaxExecutionPromptBytes+1))
	bothInvalid := map[string][]byte{}
	for key, value := range invalidTask {
		bothInvalid[key] = append([]byte(nil), value...)
	}
	bothInvalid[attempt.ExecutionPromptPath] = []byte("bad\xff")

	cases := map[string]struct {
		files map[string][]byte
		want  error
	}{
		"extra asset":        {extra, platform.ErrAttemptWorkspace},
		"missing prompt":     {missingPrompt, platform.ErrAttemptWorkspace},
		"missing task":       {missingTask, platform.ErrAttemptWorkspace},
		"invalid task":       {invalidTask, attempt.ErrInvalidExecutionTask},
		"invalid prompt":     {invalidPrompt, platform.ErrAttemptWorkspace},
		"empty prompt":       {emptyPrompt, platform.ErrAttemptWorkspace},
		"oversized prompt":   {overPrompt, platform.ErrAttemptWorkspace},
		"task checked first": {bothInvalid, attempt.ErrInvalidExecutionTask},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := platform.PrepareExecuteWorkspace(
				stagingAttemptID, stagingToken, tc.files, executable, 30*time.Second,
			)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

//nolint:gocognit // The table checks every external deps path validation dimension together.
func TestPrepareExecuteWorkspaceWithDepsValidatesExternalDepsDir(t *testing.T) {
	executable := executionTestExecutable(t)
	files := executionTestFiles(t)
	cases := []struct {
		name  string
		setup func(t *testing.T) string
		valid bool
	}{
		{name: "valid owner only", valid: true, setup: func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(stagingResolvedTempDir(t), "deps")
			mustDo(t, os.Mkdir(dir, 0o700))
			return dir
		}},
		{name: "relative", setup: func(*testing.T) string { return "deps" }},
		{name: "unclean", setup: func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(stagingResolvedTempDir(t), "deps")
			mustDo(t, os.Mkdir(dir, 0o700))
			return dir + "/."
		}},
		{name: "missing", setup: func(t *testing.T) string {
			t.Helper()
			return filepath.Join(stagingResolvedTempDir(t), "missing")
		}},
		{name: "symlink", setup: func(t *testing.T) string {
			t.Helper()
			root := stagingResolvedTempDir(t)
			target := filepath.Join(root, "target")
			mustDo(t, os.Mkdir(target, 0o700))
			link := filepath.Join(root, "link")
			mustDo(t, os.Symlink(target, link))
			return link
		}},
		{name: "mode 0600", setup: func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(stagingResolvedTempDir(t), "deps")
			mustDo(t, os.Mkdir(dir, 0o700))
			mustDo(t, os.Chmod(dir, 0o600))
			return dir
		}},
		{name: "mode 0777", setup: func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(stagingResolvedTempDir(t), "deps")
			mustDo(t, os.Mkdir(dir, 0o700))
			mustDo(t, os.Chmod(dir, 0o777))
			return dir
		}},
		{name: "regular file", setup: func(t *testing.T) string {
			t.Helper()
			path := filepath.Join(stagingResolvedTempDir(t), "deps")
			mustDo(t, os.WriteFile(path, []byte("x"), 0o700))
			return path
		}},
		{name: "exa path", setup: func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(stagingResolvedTempDir(t), exaDirSegment, "deps")
			mustDo(t, os.MkdirAll(dir, 0o700))
			return dir
		}},
		{name: "daemon socket path", setup: func(t *testing.T) string {
			t.Helper()
			dir := filepath.Join(stagingResolvedTempDir(t), "deps", "daemon.sock")
			mustDo(t, os.MkdirAll(dir, 0o700))
			return dir
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps := tc.setup(t)
			tmp := stagingResolvedTempDir(t)
			t.Setenv("TMPDIR", tmp)
			ws, err := platform.PrepareExecuteWorkspaceWithDeps(
				stagingAttemptID, stagingToken, files, executable, 30*time.Second, deps,
			)
			if tc.valid {
				if err != nil {
					t.Fatalf("PrepareExecuteWorkspaceWithDeps: %v", err)
				}
				t.Cleanup(func() { _, _ = ws.Release(false) })
				if ws.DepsDir() != deps {
					t.Fatalf("DepsDir() = %q, want %q", ws.DepsDir(), deps)
				}
				internalDeps := filepath.Join(workspaceRoot(ws), "deps")
				if _, statErr := os.Lstat(internalDeps); !errors.Is(statErr, fs.ErrNotExist) {
					t.Fatalf("internal deps directory exists with external deps: %v", statErr)
				}
				return
			}
			if !errors.Is(err, platform.ErrAttemptWorkspace) {
				if ws != nil {
					_, _ = ws.Release(false)
				}
				t.Fatalf("error = %v, want ErrAttemptWorkspace", err)
			}
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Fatalf("a refused workspace left %d entries", len(left))
			}
		})
	}
}

func TestPrepareExecuteWorkspaceWithDepsRefusesAttemptDirectoryOverlap(t *testing.T) {
	deps := filepath.Join(stagingResolvedTempDir(t), "deps")
	mustDo(t, os.Mkdir(deps, 0o700))
	tmp := filepath.Join(deps, "tmp")
	mustDo(t, os.Mkdir(tmp, 0o700))
	t.Setenv("TMPDIR", tmp)
	ws, err := platform.PrepareExecuteWorkspaceWithDeps(
		stagingAttemptID, stagingToken, executionTestFiles(t), executionTestExecutable(t),
		30*time.Second, deps,
	)
	if !errors.Is(err, platform.ErrAttemptWorkspace) {
		if ws != nil {
			_, _ = ws.Release(false)
		}
		t.Fatalf("error = %v, want ErrAttemptWorkspace for attempt dir inside deps", err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("overlap refusal left %d entries in %s", len(left), tmp)
	}
}

func TestPrepareExecuteWorkspaceWithDepsRetainsExternalCacheAcrossRelease(t *testing.T) {
	deps := filepath.Join(stagingResolvedTempDir(t), "deps")
	mustDo(t, os.Mkdir(deps, 0o700))
	marker := filepath.Join(deps, "go", "modcache", "marker")
	mustDo(t, os.MkdirAll(filepath.Dir(marker), 0o700))
	mustDo(t, os.WriteFile(marker, []byte("cached"), 0o600))
	ws, err := platform.PrepareExecuteWorkspaceWithDeps(
		stagingAttemptID, stagingToken, executionTestFiles(t), executionTestExecutable(t),
		30*time.Second, deps,
	)
	if err != nil {
		t.Fatalf("PrepareExecuteWorkspaceWithDeps: %v", err)
	}
	if ws.DepsDir() != deps {
		t.Fatalf("DepsDir() = %q, want %q", ws.DepsDir(), deps)
	}
	root := workspaceRoot(ws)
	if _, statErr := os.Lstat(filepath.Join(root, "deps")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("internal deps directory exists with external deps: %v", statErr)
	}
	if dir, releaseErr := ws.Release(false); releaseErr != nil || dir != "" {
		t.Fatalf("Release(false) = %q, %v", dir, releaseErr)
	}
	if _, statErr := os.Lstat(root); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("attempt root remains after release: %v", statErr)
	}
	if raw, readErr := os.ReadFile(marker); readErr != nil || string(raw) != "cached" {
		t.Fatalf("external deps cache after release = %q, %v", raw, readErr)
	}
	wantMode(t, deps, modeOwnerDir)
}

func TestPrepareExecuteWorkspaceCreatesInternalDepsWithoutExternalCache(t *testing.T) {
	ws, err := platform.PrepareExecuteWorkspace(
		stagingAttemptID, stagingToken, executionTestFiles(t), executionTestExecutable(t), 30*time.Second,
	)
	if err != nil {
		t.Fatalf("PrepareExecuteWorkspace: %v", err)
	}
	t.Cleanup(func() { _, _ = ws.Release(false) })
	want := filepath.Join(workspaceRoot(ws), "deps")
	if ws.DepsDir() != want {
		t.Fatalf("DepsDir() = %q, want %q", ws.DepsDir(), want)
	}
	wantMode(t, want, modeOwnerDir)
}

func prepareResultWorkspace(t *testing.T) (ws *platform.AttemptWorkspace, digest string) {
	t.Helper()
	var err error
	ws, err = platform.PrepareExecuteWorkspace(
		stagingAttemptID, stagingToken, executionTestFiles(t), executionTestExecutable(t), 30*time.Second,
	)
	if err != nil {
		t.Fatalf("PrepareExecuteWorkspace: %v", err)
	}
	t.Cleanup(func() { _, _ = ws.Release(false) })
	if writeErr := os.WriteFile(filepath.Join(ws.WorkDir(), "a.txt"), []byte("hello"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	result := attempt.StepResult{
		SchemaVersion: 1, Answer: "done", Iterations: 1, ToolCalls: 0,
		Files: []string{"a.txt"}, Outcome: "completed",
	}
	encoded, err := attempt.EncodeStepResult(result)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(encoded)
	digest = hex.EncodeToString(sum[:])
	stagingPath := filepath.Join(mountSource(t, ws, attempt.ContainerStagingDir),
		attempt.StepResultFilename)
	if err = os.WriteFile(stagingPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	return ws, digest
}

func TestRemoveTokenKeepsWorkReadable(t *testing.T) {
	ws, digest := prepareResultWorkspace(t)
	assertTokenRemovedWorkReadable(t, ws, digest)
	assertExecuteReleaseKeepsWork(t, ws)
}

func assertTokenRemovedWorkReadable(t *testing.T, ws *platform.AttemptWorkspace, digest string) {
	t.Helper()
	if err := ws.RemoveToken(); err != nil {
		t.Fatalf("RemoveToken: %v", err)
	}
	if _, statErr := os.Lstat(ws.EnvFile()); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("token.env still exists: %v", statErr)
	}
	workRoot := ws.Work()
	if workRoot == nil {
		t.Fatal("Work() = nil after RemoveToken")
	}
	data, readErr := workRoot.ReadFile("a.txt")
	_ = workRoot.Close()
	if readErr != nil || string(data) != "hello" {
		t.Fatalf("work read = %q, %v", data, readErr)
	}
	got, err := ws.OpenStepResult(t.Context(), cleanProof(t), digest)
	if err != nil || got.Answer != "done" || got.Outcome != "completed" {
		t.Fatalf("OpenStepResult = %+v, %v", got, err)
	}
	_, err = ws.OpenStepResult(t.Context(), attempt.RemovalProof{}, digest)
	if !errors.Is(err, attempt.ErrRemovalUnverified) {
		t.Fatalf("missing proof error = %v, want ErrRemovalUnverified", err)
	}
	if err = ws.RemoveToken(); err != nil {
		t.Fatalf("second RemoveToken: %v", err)
	}
}

func assertExecuteReleaseKeepsWork(t *testing.T, ws *platform.AttemptWorkspace) {
	t.Helper()
	kept, err := ws.Release(true)
	if err != nil || kept != workspaceRoot(ws) {
		t.Fatalf("Release(true) = %q, %v", kept, err)
	}
	t.Cleanup(func() { removeKeptTree(t, kept) })
	if _, statErr := os.Lstat(filepath.Join(kept, "token.env")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("kept token.env: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(kept, "work", "a.txt")); statErr != nil {
		t.Fatalf("kept work file: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(kept, "staging", attempt.StepResultFilename)); statErr != nil {
		t.Fatalf("kept step result: %v", statErr)
	}
}

type workOwnershipRunner struct {
	calls []oci.ProcessRequest
	fail  bool
}

func (r *workOwnershipRunner) Run(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
	r.calls = append(r.calls, req)
	if len(req.Args) > 0 && req.Args[0] == "info" {
		return oci.RawProcessOutput{ExitCode: 0, Stdout: `{"version":{"Version":"5.2.0"},` +
			`"host":{"os":"linux","arch":"amd64","kernel":"6.8.0","cgroupVersion":"v2",` +
			`"security":{"rootless":true,"seccompEnabled":true,"apparmorEnabled":true}}}`}, nil
	}
	if r.fail {
		return oci.RawProcessOutput{ExitCode: 1}, nil
	}
	if len(req.Args) > 3 && req.Args[0] == "unshare" && req.Args[3] == "-xdev" {
		return oci.RawProcessOutput{ExitCode: 0, Stdout: "end\x00"}, nil
	}
	return oci.RawProcessOutput{ExitCode: 0}, nil
}

func TestWorkOwnershipInspectionAndReclaim(t *testing.T) {
	assertOwnershipReportRules(t)
	ctx := t.Context()
	ws, err := platform.PrepareExecuteWorkspace(
		stagingAttemptID, stagingToken, executionTestFiles(t), executionTestExecutable(t), 30*time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = ws.Release(false) })
	runner := &workOwnershipRunner{}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = adapter.Attest(ctx, attempt.BackendPodman); err != nil {
		t.Fatal(err)
	}
	assertWorkAdapterCalls(ctx, t, adapter, runner, ws)
	if _, err = ws.Release(false); err != nil {
		t.Fatalf("Release(false): %v", err)
	}
	if _, statErr := os.Lstat(workspaceRoot(ws)); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("work tree remained after release: %v", statErr)
	}
}

func assertOwnershipReportRules(t *testing.T) {
	t.Helper()
	daemonOwned := attempt.StagingOwnershipReport{HostUID: 1000, DaemonOwned: true}
	if platform.WorkOwnershipReclaimable(daemonOwned) {
		t.Fatal("daemon-owned work report accepted for reclaim")
	}
	report, err := oci.ParseStagingOwnershipOutput([]byte("daemon\x00"), 1000)
	if err != nil || platform.WorkOwnershipReclaimable(report) {
		t.Fatalf("daemon-owned report = %+v, %v, want refused", report, err)
	}
	workerReport, err := oci.ParseStagingOwnershipOutput([]byte("end\x00"), 1000)
	if err != nil || !platform.WorkOwnershipReclaimable(workerReport) {
		t.Fatalf("worker report = %+v, %v, want reclaimable", workerReport, err)
	}
}

func assertWorkAdapterCalls(
	ctx context.Context, t *testing.T, adapter *oci.Adapter, runner *workOwnershipRunner,
	ws *platform.AttemptWorkspace,
) {
	t.Helper()
	if err := adapter.HandOverWork(ctx, ws.WorkDir()); err != nil {
		t.Fatalf("HandOverWork: %v", err)
	}
	inspected, err := adapter.InspectWorkOwnership(ctx, ws.WorkDir())
	if err != nil || !platform.WorkOwnershipReclaimable(inspected) {
		t.Fatalf("InspectWorkOwnership = %+v, %v", inspected, err)
	}
	if err = adapter.ReclaimWork(ctx, ws.WorkDir()); err != nil {
		t.Fatalf("ReclaimWork: %v", err)
	}
	runner.fail = true
	if err = adapter.ReclaimWork(ctx, ws.WorkDir()); err == nil {
		t.Fatal("ReclaimWork failure succeeded")
	}
}
