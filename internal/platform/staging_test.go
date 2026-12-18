//go:build linux

package platform_test

import (
	"bytes"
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

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform"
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

func TestReadAttemptCompletion(t *testing.T) {
	const stagedName = "completion.json"
	data := []byte("{\"model\":\"fixture\",\"content\":\"answer\",\"finish_reason\":\"stop\"}\n")
	sum := sha256.Sum256(data)
	expected := hex.EncodeToString(sum[:])
	proof := cleanProof(t)

	t.Run("accepted inspection", func(t *testing.T) {
		ws := prepareWorkspace(t, nil)
		writeTree(t, mountSource(t, ws, attempt.ContainerStagingDir), map[string]string{stagedName: string(data)})
		report, err := ws.Inspect(t.Context(), proof, attempt.DefaultStagingPolicy())
		if err != nil || !report.OK || len(report.Entries) != 1 || report.Entries[0].SHA256 != expected {
			t.Fatalf("inspection = %+v, %v", report, err)
		}
		got, err := ws.ReadCompletion(t.Context(), proof, report.Entries[0].SHA256)
		want := attempt.ProviderCompletion{Model: "fixture", Content: "answer", FinishReason: "stop"}
		if err != nil || got != want {
			t.Fatalf("completion = %+v, %v", got, err)
		}
		_, err = ws.ReadCompletion(t.Context(), attempt.RemovalProof{}, expected)
		if !errors.Is(err, attempt.ErrRemovalUnverified) {
			t.Fatalf("accepted missing removal proof: %v", err)
		}
		other, err := attempt.NewRemovalProof(
			attempt.AttemptOutcome{CleanedUp: true}, "22222222-2222-4333-8444-555555555555",
		)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ws.ReadCompletion(t.Context(), other, expected); !errors.Is(err, attempt.ErrRemovalUnverified) {
			t.Fatalf("accepted foreign removal proof: %v", err)
		}
	})
	testCompletionArtifactRefusals(t, stagedName, data, expected, proof)
}

func testCompletionArtifactRefusals(t *testing.T, name string, data []byte, digest string, proof attempt.RemovalProof) {
	t.Helper()
	artifacts := map[string]func(*testing.T, string, string){
		"missing": func(_ *testing.T, _, _ string) {},
		"wrong path": func(t *testing.T, dir, _ string) {
			t.Helper()
			writeTree(t, dir, map[string]string{"other.json": string(data)})
		},
		"changed digest": func(t *testing.T, dir, name string) {
			t.Helper()
			writeTree(t, dir, map[string]string{name: string(data) + "\n"})
		},
		"oversized": func(t *testing.T, dir, name string) {
			t.Helper()
			writeTree(t, dir, map[string]string{name: strings.Repeat("x", attempt.MaxCompletionFrameBytes+1)})
		},
		"directory": func(t *testing.T, dir, name string) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(dir, name), modeOwnerDir); err != nil {
				t.Fatal(err)
			}
		},
		"extra directory": func(t *testing.T, dir, name string) {
			t.Helper()
			writeTree(t, dir, map[string]string{name: string(data)})
			if err := os.Mkdir(filepath.Join(dir, "extra"), modeOwnerDir); err != nil {
				t.Fatal(err)
			}
		},
		"symlink": func(t *testing.T, dir, name string) {
			t.Helper()
			writeTree(t, dir, map[string]string{"copy.json": string(data)})
			if err := os.Symlink("copy.json", filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		},
		"hard link": func(t *testing.T, dir, name string) {
			t.Helper()
			writeTree(t, dir, map[string]string{"copy.json": string(data)})
			if err := os.Link(filepath.Join(dir, "copy.json"), filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		},
		"fifo": func(t *testing.T, dir, name string) {
			t.Helper()
			if err := syscall.Mkfifo(filepath.Join(dir, name), modeOwnerFile); err != nil {
				t.Fatal(err)
			}
		},
	}
	for label, setup := range artifacts {
		t.Run(label, func(t *testing.T) {
			ws := prepareWorkspace(t, nil)
			setup(t, mountSource(t, ws, attempt.ContainerStagingDir), name)
			got, err := ws.ReadCompletion(t.Context(), proof, digest)
			if !errors.Is(err, platform.ErrStagingUnreadable) || got != (attempt.ProviderCompletion{}) {
				t.Fatalf("accepted invalid artifact: %+v, %v", got, err)
			}
		})
	}
}

func TestReadAttemptCompletionRejectsUntrustedArtifactShape(t *testing.T) {
	proof := cleanProof(t)
	t.Run("matching digest for malformed content", func(t *testing.T) {
		ws := prepareWorkspace(t, nil)
		const data = `{"model":"fixture","content":"answer","finish_reason":"stop","extra":true}`
		staging := mountSource(t, ws, attempt.ContainerStagingDir)
		writeTree(t, staging, map[string]string{attempt.CompletionFilename: data})
		sum := sha256.Sum256([]byte(data))
		_, err := ws.ReadCompletion(t.Context(), proof, hex.EncodeToString(sum[:]))
		if !errors.Is(err, platform.ErrStagingUnreadable) {
			t.Fatalf("accepted malformed result: %v", err)
		}
	})
	t.Run("staging directory replaced by symlink", func(t *testing.T) {
		ws := prepareWorkspace(t, nil)
		const data = `{"model":"fixture","content":"answer","finish_reason":"stop"}`
		staging := mountSource(t, ws, attempt.ContainerStagingDir)
		other := filepath.Join(workspaceRoot(ws), "replacement")
		if err := os.Rename(staging, other); err != nil {
			t.Fatal(err)
		}
		writeTree(t, other, map[string]string{attempt.CompletionFilename: data})
		if err := os.Symlink(filepath.Base(other), staging); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(data))
		_, err := ws.ReadCompletion(t.Context(), proof, hex.EncodeToString(sum[:]))
		if !errors.Is(err, platform.ErrStagingUnreadable) {
			t.Fatalf("accepted symlinked staging directory: %v", err)
		}
	})
}
