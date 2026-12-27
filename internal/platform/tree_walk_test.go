//go:build linux

package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	walkTestAttemptID = "11111111-2222-4333-8444-555555555555"
	walkTestToken     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	walkDirMode       = 0o755
	walkFileMode      = 0o644
	walkExecMode      = 0o755
	walkTempTimeout   = 30 * time.Second
)

func treeNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func requireEqual[T comparable](t *testing.T, label string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func requireSliceEqual[T comparable](t *testing.T, label string, got, want []T) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func walkResolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func walkOpenRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func walkDigest(data []byte) leaf.Digest {
	sum := sha256.Sum256(data)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func walkFileEntry(t *testing.T, path, content string, mode uint32, format l0.GitObjectFormat) l0.TreeEntry {
	t.Helper()
	data := []byte(content)
	oid, err := l0.BlobOID(format, data)
	if err != nil {
		t.Fatal(err)
	}
	entry := l0.TreeEntry{
		Path: path, Kind: l0.TreeEntryKindFile, Mode: mode,
		Size: int64(len(data)), GitOID: oid, SHA256: walkDigest(data),
	}
	if filepath.Base(path) == ".gitignore" {
		entry.Content = append([]byte(nil), data...)
	}
	return entry
}

func walkSymlinkEntry(t *testing.T, path, target string, format l0.GitObjectFormat) l0.TreeEntry {
	t.Helper()
	data := []byte(target)
	oid, err := l0.BlobOID(format, data)
	if err != nil {
		t.Fatal(err)
	}
	return l0.TreeEntry{
		Path: path, Kind: l0.TreeEntryKindSymlink, Mode: 0o120000,
		Size: int64(len(data)), GitOID: oid, SHA256: walkDigest(data), Target: target,
	}
}

func walkWriteEntry(t *testing.T, root *os.Root, entry l0.TreeEntry, content []byte) error {
	t.Helper()
	return WriteWorkTreeEntry(context.Background(), root, entry, func(write func([]byte) error) error {
		if len(content) == 0 {
			return nil
		}
		return write(content)
	})
}

func walkWorkspace(t *testing.T) *AttemptWorkspace {
	t.Helper()
	executable := filepath.Join(walkResolvedTempDir(t), "exaix")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	task := attempt.ExecutionTask{
		SchemaVersion: 1, RunID: "run-walk", RequestID: "req-walk", Step: 1, Title: "Step",
		Prompt: attempt.ExecutionPrompt{
			Role: "coder", Capabilities: []string{}, Request: "req", Plan: "plan",
			Portal: "portal", TraceID: "trace",
		},
		Actions: []attempt.ExecutionAction{{
			Tool: "write_file", Params: []byte(`{"path":"a.txt","content":"x"}`),
		}},
		AllowedTools:              l0.CoreExecutionToolNames(),
		MaxIterations:             10,
		MaxToolCalls:              attempt.DefaultExecutionMaxToolCalls,
		MaxFileBytes:              attempt.DefaultExecutionMaxFileBytes,
		GrepMaxResults:            50,
		GrepExcludeDirs:           []string{".git", "node_modules"},
		ToolResultHistoryMaxChars: 4000,
		Temperature:               0.1,
		MaxTokens:                 8192,
	}
	rawTask, err := attempt.EncodeExecutionTask(task)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := PrepareExecuteWorkspace(walkTestAttemptID, walkTestToken, map[string][]byte{
		attempt.ExecutionTaskPath:   rawTask,
		attempt.ExecutionPromptPath: []byte("execute the step"),
	}, executable, walkTempTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = ws.Release(false) })
	return ws
}

func walkProof(t *testing.T) attempt.RemovalProof {
	t.Helper()
	proof, err := attempt.NewRemovalProof(attempt.AttemptOutcome{CleanedUp: true}, walkTestAttemptID)
	if err != nil {
		t.Fatal(err)
	}
	return proof
}

type walkDeviceInfo struct{}

func (walkDeviceInfo) Name() string       { return "device" }
func (walkDeviceInfo) Size() int64        { return 0 }
func (walkDeviceInfo) Mode() fs.FileMode  { return fs.ModeDevice | fs.ModeCharDevice | 0o666 }
func (walkDeviceInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (walkDeviceInfo) IsDir() bool        { return false }
func (walkDeviceInfo) Sys() any           { return nil }

func TestSpecialFilesAndHardLinksRefused(t *testing.T) {
	t.Run("inside symlink allowed", assertInsideSymlinkAllowed)
	for name, plant := range hostileWorkPlants() {
		t.Run(name, func(t *testing.T) { assertHostileWorkEntryRefused(t, name, plant) })
	}
	t.Run("device", func(t *testing.T) {
		_, _, err := validateWorkEntryMode(walkDeviceInfo{})
		if !errors.Is(err, ErrSpecialFileRefused) {
			t.Fatalf("validateWorkEntryMode(device) = %v, want ErrSpecialFileRefused", err)
		}
	})
}

func assertInsideSymlinkAllowed(t *testing.T) {
	t.Helper()
	rootDir := walkResolvedTempDir(t)
	treeNoError(t, os.WriteFile(filepath.Join(rootDir, "target.txt"), []byte("target"), walkFileMode))
	treeNoError(t, os.Symlink("target.txt", filepath.Join(rootDir, "link")))
	manifest, err := WalkWorkTree(t.Context(), walkOpenRoot(t, rootDir), l0.GitObjectFormatSHA1)
	treeNoError(t, err)
	link := findWalkEntry(t, manifest, "link")
	requireEqual(t, "symlink kind", link.Kind, l0.TreeEntryKindSymlink)
	requireEqual(t, "symlink mode", link.Mode, uint32(0o120000))
	requireEqual(t, "symlink target", link.Target, "target.txt")
	requireEqual(t, "symlink size", link.Size, int64(len("target.txt")))
	requireEqual(t, "symlink oid", link.GitOID, mustBlobOID(t, l0.GitObjectFormatSHA1, "target.txt"))
}

type hostileWorkPlant struct {
	plant func(*testing.T, string)
	want  error
}

func hostileWorkPlants() map[string]hostileWorkPlant {
	return map[string]hostileWorkPlant{
		"fifo": {
			plant: func(t *testing.T, dir string) {
				t.Helper()
				treeNoError(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600))
			},
			want: ErrSpecialFileRefused,
		},
		"socket": {
			plant: func(t *testing.T, dir string) {
				t.Helper()
				var config net.ListenConfig
				listener, err := config.Listen(t.Context(), "unix", filepath.Join(dir, "sock"))
				treeNoError(t, err)
				if unixListener, ok := listener.(*net.UnixListener); ok {
					unixListener.SetUnlinkOnClose(false)
				}
				t.Cleanup(func() { _ = listener.Close() })
			},
			want: ErrSpecialFileRefused,
		},
		"hard link": {
			plant: func(t *testing.T, dir string) {
				t.Helper()
				treeNoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), walkFileMode))
				treeNoError(t, os.Link(filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")))
			},
			want: ErrHardLinkRefused,
		},
		"setuid file": {
			plant: func(t *testing.T, dir string) {
				t.Helper()
				path := filepath.Join(dir, "setuid")
				treeNoError(t, os.WriteFile(path, []byte("x"), walkFileMode))
				treeNoError(t, os.Chmod(path, os.ModeSetuid|0o755))
			},
			want: ErrSpecialFileRefused,
		},
		"setgid file": {
			plant: func(t *testing.T, dir string) {
				t.Helper()
				path := filepath.Join(dir, "setgid")
				treeNoError(t, os.WriteFile(path, []byte("x"), walkFileMode))
				treeNoError(t, os.Chmod(path, os.ModeSetgid|0o755))
			},
			want: ErrSpecialFileRefused,
		},
		"sticky dir": {
			plant: func(t *testing.T, dir string) {
				t.Helper()
				path := filepath.Join(dir, "sticky")
				treeNoError(t, os.Mkdir(path, walkDirMode))
				treeNoError(t, os.Chmod(path, fs.ModeSticky|0o755))
			},
			want: ErrSpecialFileRefused,
		},
		"escape symlink": {
			plant: func(t *testing.T, dir string) {
				t.Helper()
				treeNoError(t, os.Symlink("../outside.txt", filepath.Join(dir, "link")))
			},
			want: ErrUnsupportedTreeEntry,
		},
		"absolute symlink": {
			plant: func(t *testing.T, dir string) {
				t.Helper()
				treeNoError(t, os.Symlink("/etc/passwd", filepath.Join(dir, "link")))
			},
			want: ErrUnsupportedTreeEntry,
		},
	}
}

func assertHostileWorkEntryRefused(t *testing.T, name string, plant hostileWorkPlant) {
	t.Helper()
	dir := walkResolvedTempDir(t)
	plant.plant(t, dir)
	_, err := WalkWorkTree(t.Context(), walkOpenRoot(t, dir), l0.GitObjectFormatSHA1)
	if err == nil {
		t.Fatalf("WalkWorkTree accepted %s", name)
	}
	if !errors.Is(err, plant.want) {
		t.Fatalf("WalkWorkTree(%s) error = %v, want %v", name, err, plant.want)
	}
	if strings.Contains(err.Error(), dir) {
		t.Fatalf("error leaks host path: %q", err.Error())
	}
}

func findWalkEntry(t *testing.T, manifest l0.TreeManifest, path string) l0.TreeEntry {
	t.Helper()
	index := slices.IndexFunc(manifest.Entries, func(entry l0.TreeEntry) bool { return entry.Path == path })
	if index < 0 {
		t.Fatalf("manifest lacks %q", path)
	}
	return manifest.Entries[index]
}

func mustBlobOID(t *testing.T, format l0.GitObjectFormat, content string) l0.GitOID {
	t.Helper()
	oid, err := l0.BlobOID(format, []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return oid
}

func TestWalkWorkTreeCaps(t *testing.T) {
	t.Run("entries", assertWalkEntryCap)
	t.Run("total bytes", assertWalkByteCap)
	t.Run("gitignore cap", assertWalkGitIgnoreCap)
	t.Run("modes formats and gitignore content", assertWalkModesAndFormats)
}

func assertWalkEntryCap(t *testing.T) {
	t.Helper()
	dir := walkResolvedTempDir(t)
	for index := range l0.TreeEntryCap + 1 {
		name := filepath.Join(dir, fmt.Sprintf("f%06d", index))
		treeNoError(t, os.WriteFile(name, nil, walkFileMode))
	}
	_, err := WalkWorkTree(t.Context(), walkOpenRoot(t, dir), l0.GitObjectFormatSHA1)
	if !errors.Is(err, ErrTreeEntryLimit) {
		t.Fatalf("entry cap error = %v, want ErrTreeEntryLimit", err)
	}
}

func assertWalkByteCap(t *testing.T) {
	t.Helper()
	dir := walkResolvedTempDir(t)
	file, err := os.Create(filepath.Join(dir, "sparse.bin"))
	treeNoError(t, err)
	treeNoError(t, file.Truncate(l0.TreeBytesCap+1))
	treeNoError(t, file.Close())
	_, err = WalkWorkTree(t.Context(), walkOpenRoot(t, dir), l0.GitObjectFormatSHA1)
	if !errors.Is(err, ErrTreeBytesExceeded) {
		t.Fatalf("byte cap error = %v, want ErrTreeBytesExceeded", err)
	}
}

func assertWalkGitIgnoreCap(t *testing.T) {
	t.Helper()
	dir := walkResolvedTempDir(t)
	content := strings.Repeat("a\n", l0.GitIgnoreBytesCap/2+1)
	treeNoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(content), walkFileMode))
	_, err := WalkWorkTree(t.Context(), walkOpenRoot(t, dir), l0.GitObjectFormatSHA1)
	if !errors.Is(err, ErrTreeBytesExceeded) {
		t.Fatalf("gitignore cap error = %v, want ErrTreeBytesExceeded", err)
	}
}

func assertWalkModesAndFormats(t *testing.T) {
	t.Helper()
	dir := walkResolvedTempDir(t)
	treeNoError(t, os.Mkdir(filepath.Join(dir, "dir"), walkDirMode))
	treeNoError(t, os.WriteFile(filepath.Join(dir, "dir", "plain.txt"), []byte("plain"), 0o600))
	treeNoError(t, os.Chmod(filepath.Join(dir, "dir", "plain.txt"), walkFileMode))
	treeNoError(t, os.WriteFile(filepath.Join(dir, "dir", "run.sh"), []byte("#!/bin/sh\n"), 0o600))
	treeNoError(t, os.Chmod(filepath.Join(dir, "dir", "run.sh"), walkExecMode))
	ignore := "ignored.txt\n*.log\n"
	treeNoError(t, os.WriteFile(filepath.Join(dir, "dir", ".gitignore"), []byte(ignore), walkFileMode))
	treeNoError(t, os.Symlink("dir/plain.txt", filepath.Join(dir, "link")))
	for _, format := range []l0.GitObjectFormat{l0.GitObjectFormatSHA1, l0.GitObjectFormatSHA256} {
		manifest, err := WalkWorkTree(t.Context(), walkOpenRoot(t, dir), format)
		treeNoError(t, err)
		requireEqual(t, "manifest format", manifest.ObjectFormat, format)
		assertWalkManifest(t, format, manifest, ignore)
		_, err = l0.TreeObjectOID(manifest)
		treeNoError(t, err)
	}
}

func assertWalkManifest(t *testing.T, format l0.GitObjectFormat, manifest l0.TreeManifest, ignore string) {
	t.Helper()
	paths := make([]string, len(manifest.Entries))
	for index, entry := range manifest.Entries {
		paths[index] = entry.Path
	}
	requireSliceEqual(t, "manifest paths", paths,
		[]string{"dir", "dir/.gitignore", "dir/plain.txt", "dir/run.sh", "link"})
	dirEntry := findWalkEntry(t, manifest, "dir")
	requireEqual(t, "dir kind", dirEntry.Kind, l0.TreeEntryKindDir)
	requireEqual(t, "dir mode", dirEntry.Mode, uint32(0o040000))
	ignoreEntry := findWalkEntry(t, manifest, "dir/.gitignore")
	requireEqual(t, "gitignore content", string(ignoreEntry.Content), ignore)
	requireEqual(t, "gitignore size", ignoreEntry.Size, int64(len(ignore)))
	requireEqual(t, "gitignore sha", ignoreEntry.SHA256, walkDigest([]byte(ignore)))
	requireEqual(t, "gitignore oid", ignoreEntry.GitOID, mustBlobOID(t, format, ignore))
	requireEqual(t, "gitignore mode", ignoreEntry.Mode, uint32(0o100644))
	plain := findWalkEntry(t, manifest, "dir/plain.txt")
	requireEqual(t, "plain mode", plain.Mode, uint32(0o100644))
	requireEqual(t, "plain size", plain.Size, int64(len("plain")))
	requireEqual(t, "plain oid", plain.GitOID, mustBlobOID(t, format, "plain"))
	requireEqual(t, "plain content nil", plain.Content != nil, false)
	run := findWalkEntry(t, manifest, "dir/run.sh")
	requireEqual(t, "run mode", run.Mode, uint32(0o100755))
	requireEqual(t, "run oid", run.GitOID, mustBlobOID(t, format, "#!/bin/sh\n"))
	link := findWalkEntry(t, manifest, "link")
	requireEqual(t, "link kind", link.Kind, l0.TreeEntryKindSymlink)
	requireEqual(t, "link target", link.Target, "dir/plain.txt")
	requireEqual(t, "link oid", link.GitOID, mustBlobOID(t, format, "dir/plain.txt"))
}

type openTreeFileFixture struct {
	ws    *AttemptWorkspace
	work  string
	path  string
	entry l0.TreeEntry
	proof attempt.RemovalProof
}

func TestOpenTreeFileRefusesEscapeAndSpecial(t *testing.T) {
	fixture := newOpenTreeFileFixture(t)
	assertOpenTreeFileReads(t, fixture.ws, fixture.proof, fixture.entry)
	assertOpenTreeFileRejectsProof(t, fixture.ws, fixture.entry)
	assertOpenTreeFileRejectsChanged(t, fixture.ws, fixture.path, fixture.entry, fixture.proof)
	assertOpenTreeFileRejectsHostile(t, fixture)
}

func newOpenTreeFileFixture(t *testing.T) openTreeFileFixture {
	t.Helper()
	ws := walkWorkspace(t)
	work := ws.WorkDir()
	path := filepath.Join(work, "a.txt")
	treeNoError(t, os.WriteFile(path, []byte("hello"), walkFileMode))
	manifest, err := ws.WalkWorkTree(t.Context(), l0.GitObjectFormatSHA1)
	treeNoError(t, err)
	return openTreeFileFixture{
		ws: ws, work: work, path: path,
		entry: findWalkEntry(t, manifest, "a.txt"), proof: walkProof(t),
	}
}

func assertOpenTreeFileReads(
	t *testing.T, ws *AttemptWorkspace, proof attempt.RemovalProof, entry l0.TreeEntry,
) {
	t.Helper()
	reader, err := ws.OpenTreeFile(t.Context(), proof, entry)
	treeNoError(t, err)
	data, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	treeNoError(t, errors.Join(readErr, closeErr))
	requireEqual(t, "opened content", string(data), "hello")
}

func assertOpenTreeFileRejectsProof(t *testing.T, ws *AttemptWorkspace, entry l0.TreeEntry) {
	t.Helper()
	_, err := ws.OpenTreeFile(t.Context(), attempt.RemovalProof{}, entry)
	requireEqual(t, "missing proof is removal unverified",
		errors.Is(err, attempt.ErrRemovalUnverified), true)
	otherProof, err := attempt.NewRemovalProof(attempt.AttemptOutcome{CleanedUp: true},
		"66666666-7777-4888-9999-aaaaaaaaaaaa")
	treeNoError(t, err)
	_, err = ws.OpenTreeFile(t.Context(), otherProof, entry)
	requireEqual(t, "other attempt proof is removal unverified",
		errors.Is(err, attempt.ErrRemovalUnverified), true)
}

func assertOpenTreeFileRejectsChanged(
	t *testing.T, ws *AttemptWorkspace, path string, entry l0.TreeEntry, proof attempt.RemovalProof,
) {
	t.Helper()
	treeNoError(t, os.WriteFile(path, []byte("world"), walkFileMode))
	_, err := ws.OpenTreeFile(t.Context(), proof, entry)
	if !errors.Is(err, ErrWorkTreeChanged) {
		t.Fatalf("changed file error = %v, want ErrWorkTreeChanged", err)
	}
}

func assertOpenTreeFileRejectsHostile(t *testing.T, fixture openTreeFileFixture) {
	t.Helper()
	treeNoError(t, os.Remove(fixture.path))
	outside := filepath.Join(walkResolvedTempDir(t), "outside.txt")
	treeNoError(t, os.WriteFile(outside, []byte("secret"), walkFileMode))
	treeNoError(t, os.Symlink(outside, fixture.path))
	_, err := fixture.ws.OpenTreeFile(t.Context(), fixture.proof, fixture.entry)
	if !errors.Is(err, ErrUnsupportedTreeEntry) {
		t.Fatalf("symlink escape error = %v, want ErrUnsupportedTreeEntry", err)
	}
	treeNoError(t, os.Remove(fixture.path))
	treeNoError(t, syscall.Mkfifo(fixture.path, 0o600))
	_, err = fixture.ws.OpenTreeFile(t.Context(), fixture.proof, fixture.entry)
	if !errors.Is(err, ErrSpecialFileRefused) {
		t.Fatalf("fifo error = %v, want ErrSpecialFileRefused", err)
	}
	treeNoError(t, os.Remove(fixture.path))
	base := filepath.Join(fixture.work, "base.txt")
	treeNoError(t, os.WriteFile(base, []byte("x"), walkFileMode))
	treeNoError(t, os.Link(base, fixture.path))
	_, err = fixture.ws.OpenTreeFile(t.Context(), fixture.proof, fixture.entry)
	if !errors.Is(err, ErrHardLinkRefused) {
		t.Fatalf("hardlink error = %v, want ErrHardLinkRefused", err)
	}
	escape := fixture.entry
	escape.Path = "../escape"
	_, err = fixture.ws.OpenTreeFile(t.Context(), fixture.proof, escape)
	if !errors.Is(err, ErrUnsupportedTreeEntry) {
		t.Fatalf("traversal error = %v, want ErrUnsupportedTreeEntry", err)
	}
}

func TestWriteWorkTreeEntryKeepsModesAndSymlinks(t *testing.T) {
	dir := walkResolvedTempDir(t)
	root := walkOpenRoot(t, dir)
	writeModeFixtureEntries(t, root)
	assertWorkMode(t, filepath.Join(dir, "dir"), 0o755)
	assertWorkMode(t, filepath.Join(dir, "dir", "plain.txt"), 0o644)
	assertWorkMode(t, filepath.Join(dir, "dir", "run.sh"), 0o755)
	content, err := os.ReadFile(filepath.Join(dir, "dir", ".gitignore"))
	treeNoError(t, err)
	requireEqual(t, ".gitignore content", string(content), "ignored.txt\n")
	info, err := os.Lstat(filepath.Join(dir, "link"))
	treeNoError(t, err)
	requireEqual(t, "link is symlink", info.Mode()&os.ModeSymlink != 0, true)
	target, err := os.Readlink(filepath.Join(dir, "link"))
	treeNoError(t, err)
	requireEqual(t, "link target", target, "dir/plain.txt")
	assertWorkStreamFailureLeavesNoTemp(t, root, dir)
}

func writeModeFixtureEntries(t *testing.T, root *os.Root) {
	t.Helper()
	const format = l0.GitObjectFormatSHA1
	entries := []l0.TreeEntry{
		{Path: "dir", Kind: l0.TreeEntryKindDir, Mode: 0o040000},
		walkFileEntry(t, "dir/plain.txt", "hello\n", 0o100644, format),
		walkFileEntry(t, "dir/run.sh", "#!/bin/sh\n", 0o100755, format),
		walkFileEntry(t, "dir/.gitignore", "ignored.txt\n", 0o100644, format),
		walkSymlinkEntry(t, "link", "dir/plain.txt", format),
	}
	for _, entry := range entries {
		content := entry.Content
		if entry.Kind == l0.TreeEntryKindSymlink {
			content = []byte(entry.Target)
		}
		treeNoError(t, walkWriteEntry(t, root, entry, content))
	}
}

func assertWorkStreamFailureLeavesNoTemp(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	failing := walkFileEntry(t, "failed.txt", "partial", 0o100644, l0.GitObjectFormatSHA1)
	err := WriteWorkTreeEntry(context.Background(), root, failing, func(write func([]byte) error) error {
		if writeErr := write([]byte("part")); writeErr != nil {
			return writeErr
		}
		return errors.New("stream failed")
	})
	requireEqual(t, "stream failure returned", err == nil, false)
	requireEqual(t, "stream error hides host path", strings.Contains(err.Error(), dir), false)
	_, statErr := os.Lstat(filepath.Join(dir, "failed.txt"))
	requireEqual(t, "no partial file", errors.Is(statErr, fs.ErrNotExist), true)
}

func assertWorkMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		t.Fatalf("%s mode = %o, want %o", path, info.Mode().Perm(), want)
	}
}

func TestWorkTreeKeepsMarkerNames(t *testing.T) {
	const format = l0.GitObjectFormatSHA1
	root := walkOpenRoot(t, walkResolvedTempDir(t))
	want := []string{"HEAD", "config", "config/app.yml", "objects", "objects/x"}
	for _, path := range []string{"HEAD", "config/app.yml", "objects/x"} {
		treeNoError(t, walkWriteEntry(t, root, walkFileEntry(t, path, "x", 0o100644, format), []byte("x")))
	}
	manifest, err := WalkWorkTree(t.Context(), root, format)
	treeNoError(t, err)
	got := make([]string, 0, len(manifest.Entries))
	for _, entry := range manifest.Entries {
		got = append(got, entry.Path)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("walked paths = %v, want %v", got, want)
	}
}

func TestUnpackRefusesHostileEntries(t *testing.T) {
	const format = l0.GitObjectFormatSHA1
	hostile := map[string]l0.TreeEntry{
		"traversal":       walkFileEntry(t, "../escape", "x", 0o100644, format),
		"absolute":        walkFileEntry(t, "/etc/passwd", "x", 0o100644, format),
		"dot segment":     walkFileEntry(t, "a/../b", "x", 0o100644, format),
		"git component":   walkFileEntry(t, ".git/config", "x", 0o100644, format),
		"upper git":       walkFileEntry(t, ".GIT/config", "x", 0o100644, format),
		"git tilde":       walkFileEntry(t, "git~1/config", "x", 0o100644, l0.GitObjectFormatSHA256),
		"gitmodules":      walkSymlinkEntry(t, ".gitmodules", "x", l0.GitObjectFormatSHA256),
		"escape target":   walkSymlinkEntry(t, "dir/link", "../../outside.txt", format),
		"absolute target": walkSymlinkEntry(t, "link", "/etc/passwd", format),
		"gitlink kind": {
			Path: "sub", Kind: l0.TreeEntryKind("gitlink"), Mode: 0o160000,
			GitOID: mustBlobOID(t, format, ""), SHA256: walkDigest(nil),
		},
		"bad dir mode": {Path: "dir", Kind: l0.TreeEntryKindDir, Mode: 0o100644},
	}
	for name, entry := range hostile {
		t.Run(name, func(t *testing.T) {
			dir := walkResolvedTempDir(t)
			root := walkOpenRoot(t, dir)
			if err := walkWriteEntry(t, root, entry, []byte("x")); !errors.Is(err, ErrUnsupportedTreeEntry) {
				t.Fatalf("WriteWorkTreeEntry(%s) error = %v, want ErrUnsupportedTreeEntry", name, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("hostile entry left %d entries, %v", len(entries), err)
			}
		})
	}
}

// growWorkChain creates depth nested directories below dir and returns a handle on the deepest one.
func growWorkChain(t *testing.T, dir, name string, depth int) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	treeNoError(t, err)
	for range depth {
		treeNoError(t, root.Mkdir(name, stagingDirMode))
		child, openErr := root.OpenRoot(name)
		_ = root.Close()
		treeNoError(t, openErr)
		root = child
	}
	return root
}

// TestFixWalkRefusesDeepPathBeforeDescent plants a FIFO below the limit. A walk that descends refuses the FIFO,
// and a walk that stops at the limit refuses the path.
func TestFixWalkRefusesDeepPathBeforeDescent(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		dirName string
		depth   int
	}{
		"depth":      {"d", l0.TreeDepthCap + 1},
		"path bytes": {strings.Repeat("n", 250), l0.TreePathBytesCap/250 + 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := walkResolvedTempDir(t)
			deepest := growWorkChain(t, dir, tc.dirName, tc.depth)
			plantFIFO(t, deepest)
			_, err := WalkWorkTree(t.Context(), walkOpenRoot(t, dir), l0.GitObjectFormatSHA1)
			if !errors.Is(err, ErrUnsupportedTreeEntry) {
				t.Fatalf("walk error = %v, want ErrUnsupportedTreeEntry before the FIFO", err)
			}
		})
	}
}

func plantFIFO(t *testing.T, dir *os.Root) {
	t.Helper()
	handle, err := dir.Open(".")
	treeNoError(t, err)
	treeNoError(t, dir.Close())
	defer func() { _ = handle.Close() }()
	treeNoError(t, syscall.Mknodat(int(handle.Fd()), "pipe", syscall.S_IFIFO|0o600, 0))
}

// TestFixWalkBoundsListsAndPaths starts one step below each limit of the complete tree. The FIFO is the first
// entry, so the refusal shows that the limit comes before the entry.
func TestFixWalkBoundsListsAndPaths(t *testing.T) {
	t.Parallel()
	dir := walkResolvedTempDir(t)
	treeNoError(t, syscall.Mkfifo(filepath.Join(dir, "a1"), 0o600))
	treeNoError(t, syscall.Mkfifo(filepath.Join(dir, "b1"), 0o600))
	for name, tc := range map[string]struct {
		state walkWorkState
		want  error
	}{
		"listed entries": {walkWorkState{listed: l0.TreeEntryCap - 1}, ErrTreeEntryLimit},
		"path bytes":     {walkWorkState{pathBytes: workPathBytesCap - 1}, ErrTreeBytesExceeded},
		"below both": {
			walkWorkState{listed: l0.TreeEntryCap - 2, pathBytes: workPathBytesCap - 2}, ErrSpecialFileRefused,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.state.format = l0.GitObjectFormatSHA1
			err := walkWorkDirectory(t.Context(), walkOpenRoot(t, dir), "", &tc.state)
			if !errors.Is(err, tc.want) {
				t.Fatalf("walk error = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestFixReleaseBoundsHostileTree checks that a release stops at the depth limit, keeps the directory for the
// operator and locks it against other users.
func TestFixReleaseBoundsHostileTree(t *testing.T) {
	ws := walkWorkspace(t)
	var logs bytes.Buffer
	ws.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	deepest := growWorkChain(t, ws.WorkDir(), "d", releaseDepthCap+2)
	defer func() { _ = deepest.Close() }()
	treeNoError(t, os.Chmod(ws.WorkDir(), 0o777))
	t.Cleanup(func() { removeKeptWorkspace(t, ws.dir) })

	kept, err := ws.Release(false)
	if !errors.Is(err, ErrAttemptTreeKept) || kept != ws.dir {
		t.Fatalf("Release(false) = %q, %v, want the kept directory", kept, err)
	}
	if _, err = deepest.Stat("."); err != nil {
		t.Fatalf("deepest directory: %v", err)
	}
	assertLockedAttempt(t, ws.dir)
	if _, err = os.Lstat(ws.EnvFile()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("token.env: %v, want removed", err)
	}
	if got := logs.String(); !strings.Contains(got, RecordAttemptDirectoryKept) ||
		!strings.Contains(got, walkTestAttemptID) || strings.Contains(got, ws.dir) {
		t.Fatalf("logs = %q, want the record with the attempt ID and no host path", got)
	}
}

func removeKeptWorkspace(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, stagingDirMode)
		}
		return nil
	})
	if err := os.RemoveAll(dir); err != nil {
		t.Errorf("remove kept workspace: %v", err)
	}
}

func assertLockedAttempt(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Lstat(dir)
	treeNoError(t, err)
	if info.Mode().Perm() != stagingDirMode {
		t.Fatalf("attempt root mode = %v, want %v", info.Mode().Perm(), fs.FileMode(stagingDirMode))
	}
}

// TestReleaseKeepLocksAttemptRoot covers a kept tree that the daemon could not reclaim: only the attempt root
// still belongs to the daemon, so its mode keeps other users out.
func TestReleaseKeepLocksAttemptRoot(t *testing.T) {
	ws := walkWorkspace(t)
	kept, err := ws.Release(true)
	treeNoError(t, err)
	t.Cleanup(func() { removeKeptWorkspace(t, kept) })
	assertLockedAttempt(t, kept)
}

// TestRemoveAttemptTreeStopsAtDeadline checks that a passed deadline stops the removal and keeps the entries.
func TestRemoveAttemptTreeStopsAtDeadline(t *testing.T) {
	t.Parallel()
	dir := walkResolvedTempDir(t)
	treeNoError(t, os.WriteFile(filepath.Join(dir, "kept"), nil, 0o600))
	root := walkOpenRoot(t, dir)
	if err := removeAttemptTree(root, 0, time.Now().Add(-time.Second)); !errors.Is(err, ErrAttemptTreeKept) {
		t.Fatalf("removal error = %v, want ErrAttemptTreeKept", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "kept")); err != nil {
		t.Fatalf("file after the deadline: %v", err)
	}
	if err := removeAttemptTree(root, 0, time.Now().Add(releaseTimeLimit)); err != nil {
		t.Fatalf("removal: %v", err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Fatalf("entries after the removal = %v, %v", left, err)
	}
}

// TestFixStagingWalkBoundsWideDirectory checks that a wide staging directory is not read to its end.
func TestFixStagingWalkBoundsWideDirectory(t *testing.T) {
	ws := walkWorkspace(t)
	for index := range MaxStagingEntries + 50 {
		treeNoError(t, os.WriteFile(filepath.Join(ws.StagingDir(), fmt.Sprintf("f%d", index)), nil, 0o600))
	}
	walk := &stagingWalk{policy: attempt.DefaultStagingPolicy()}
	treeNoError(t, ws.walkStagingDir(t.Context(), stagingDirName, walk))
	if walk.listed != MaxStagingEntries+1 || len(walk.entries) != MaxStagingEntries || !walk.overflow {
		t.Fatalf("listed %d, entries %d, overflow %t", walk.listed, len(walk.entries), walk.overflow)
	}
}

// TestFixStagingWalkRefusesInvalidName checks that a name that is not UTF-8 makes the staging tree unreadable.
func TestFixStagingWalkRefusesInvalidName(t *testing.T) {
	invalid := string([]byte{'a', 0xff})
	for name, plant := range map[string]func(path string) error{
		"file":      func(path string) error { return os.WriteFile(path, nil, 0o600) },
		"directory": func(path string) error { return os.Mkdir(path, 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			ws := walkWorkspace(t)
			treeNoError(t, plant(filepath.Join(ws.StagingDir(), invalid)))
			report, err := ws.Inspect(t.Context(), walkProof(t), attempt.DefaultStagingPolicy())
			if !errors.Is(err, ErrStagingUnreadable) || report.OK {
				t.Fatalf("Inspect = %+v, %v, want ErrStagingUnreadable", report, err)
			}
		})
	}
}

// TestFixStagingWalkBoundsNestedLists uses the list budget before the walk reaches the last directories.
func TestFixStagingWalkBoundsNestedLists(t *testing.T) {
	ws := walkWorkspace(t)
	for index := range MaxStagingEntries - 200 {
		dir := filepath.Join(ws.StagingDir(), fmt.Sprintf("d%d", index))
		treeNoError(t, os.Mkdir(dir, 0o700))
		for _, file := range []string{"a", "b"} {
			treeNoError(t, os.WriteFile(filepath.Join(dir, file), nil, 0o600))
		}
	}
	walk := &stagingWalk{policy: attempt.DefaultStagingPolicy()}
	treeNoError(t, ws.walkStagingDir(t.Context(), stagingDirName, walk))
	if walk.listed != MaxStagingEntries+1 || !walk.overflow {
		t.Fatalf("listed %d, overflow %t, want %d listed entries and an overflow",
			walk.listed, walk.overflow, MaxStagingEntries+1)
	}
}

// TestFixStagingHashStopsAtTotalLimit checks that the inspection hashes no file over the total byte limit and
// that the violation stays the same.
func TestFixStagingHashStopsAtTotalLimit(t *testing.T) {
	ws := walkWorkspace(t)
	for _, name := range []string{"a", "b", "c"} {
		treeNoError(t, os.WriteFile(filepath.Join(ws.StagingDir(), name), []byte("1234"), 0o600))
	}
	policy := attempt.DefaultStagingPolicy()
	policy.MaxTotalBytes = 8
	report, err := ws.Inspect(t.Context(), walkProof(t), policy)
	treeNoError(t, err)
	requireSliceEqual(t, "violations", report.Violations, []string{attempt.StagingViolationBudgetExceeded})
	hashed := make([]bool, 0, len(report.Entries))
	for _, entry := range report.Entries {
		hashed = append(hashed, entry.SHA256 != "")
	}
	requireSliceEqual(t, "hashed files", hashed, []bool{true, true, false})
}
