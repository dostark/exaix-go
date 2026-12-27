package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // Git object IDs use SHA-1 for sha1 repositories.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	workDirName          = "work"
	workTempPrefix       = ".exaix-"
	workTempBytes        = 8
	workDirPerm          = 0o755
	workFilePerm         = 0o644
	workExecPerm         = 0o755
	workTreeOpenFlags    = listedFileOpenFlags
	workTempPerm         = 0o600
	workGitOIDSHA256Len  = 64
	workGitIgnoreName    = ".gitignore"
	workGitModulesName   = ".gitmodules"
	workFileEntryMode    = 0o100644
	workExecEntryMode    = 0o100755
	workSymlinkEntryMode = 0o120000
	workDirEntryMode     = 0o040000
)

// workPathBytesCap bounds the sum of the path lengths: 671 bytes for each entry of a tree at TreeEntryCap.
const workPathBytesCap = 32 << 20

// Work tree refusal reasons.
var (
	// ErrSpecialFileRefused reports a FIFO, socket, device or unsafe mode bit in a work tree.
	ErrSpecialFileRefused = errors.New("special_file_refused")
	// ErrHardLinkRefused reports a regular work file with more than one link.
	ErrHardLinkRefused = errors.New("hardlink_refused")
	// ErrUnsupportedTreeEntry reports a hostile or malformed work tree entry.
	ErrUnsupportedTreeEntry = errors.New("unsupported_tree_entry")
	// ErrTreeEntryLimit reports a work tree over TreeEntryCap entries.
	ErrTreeEntryLimit = errors.New("tree_entry_limit")
	// ErrTreeBytesExceeded reports a work tree over TreeBytesCap, workPathBytesCap or a .gitignore content bound.
	ErrTreeBytesExceeded = errors.New("tree_bytes_exceeded")
	// ErrWorkTreeChanged reports a work entry that changed after the walk.
	ErrWorkTreeChanged = errors.New("work_tree_changed")
)

// WriteWorkTreeEntry writes one validated tree entry below root without following links.
func WriteWorkTreeEntry(
	ctx context.Context, root *os.Root, entry l0.TreeEntry,
	stream func(func([]byte) error) error,
) error {
	if root == nil {
		return ErrUnsupportedTreeEntry
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateWorkTreeWriteEntry(entry); err != nil {
		return err
	}
	parts := strings.Split(entry.Path, "/")
	switch entry.Kind {
	case l0.TreeEntryKindDir:
		return writeWorkDir(ctx, root, parts, stream)
	case l0.TreeEntryKindSymlink:
		return writeWorkSymlink(ctx, root, entry, parts, stream)
	case l0.TreeEntryKindFile:
		return writeWorkFile(ctx, root, entry, parts, stream)
	default:
		return ErrUnsupportedTreeEntry
	}
}

func writeWorkDir(
	ctx context.Context, root *os.Root, parts []string, stream func(func([]byte) error) error,
) error {
	if err := ensureWorkDirectory(ctx, root, parts); err != nil {
		return err
	}
	return consumeWorkStream(ctx, stream, nil)
}

func writeWorkSymlink(
	ctx context.Context, root *os.Root, entry l0.TreeEntry, parts []string,
	stream func(func([]byte) error) error,
) error {
	if err := ensureWorkParents(ctx, root, parts, workDirPerm); err != nil {
		return err
	}
	if stream != nil {
		target, err := collectWorkStream(ctx, stream, int64(len(entry.Target))+1)
		if err != nil {
			return err
		}
		if len(target) > 0 && string(target) != entry.Target {
			return ErrUnsupportedTreeEntry
		}
	}
	if _, err := root.Lstat(entry.Path); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return ErrUnsupportedTreeEntry
	}
	if err := root.Symlink(entry.Target, entry.Path); err != nil {
		return ErrUnsupportedTreeEntry
	}
	return nil
}

func validateWorkTreeWriteEntry(entry l0.TreeEntry) error {
	if entry.Kind == l0.TreeEntryKindSymlink && filepath.Base(entry.Path) == workGitModulesName {
		return ErrUnsupportedTreeEntry
	}
	format := l0.GitObjectFormatSHA1
	if len(entry.GitOID) == workGitOIDSHA256Len {
		format = l0.GitObjectFormatSHA256
	}
	if _, err := l0.TreeObjectOID(l0.TreeManifest{ObjectFormat: format, Entries: []l0.TreeEntry{entry}}); err != nil {
		return ErrUnsupportedTreeEntry
	}
	return nil
}

func checkWorkFileTarget(root *os.Root, path string) error {
	info, err := root.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return ErrUnsupportedTreeEntry
	case info.Mode()&fs.ModeSymlink != 0 || info.IsDir() || !info.Mode().IsRegular():
		return ErrUnsupportedTreeEntry
	default:
		return nil
	}
}

func streamToWorkTemp(
	ctx context.Context, root *os.Root, tempName string, stream func(func([]byte) error) error,
) error {
	file, err := root.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, workTempPerm)
	if err != nil {
		return ErrUnsupportedTreeEntry
	}
	err = stream(func(chunk []byte) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		_, writeErr := file.Write(chunk)
		return writeErr
	})
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(tempName)
		return err
	}
	return nil
}

func writeWorkFile(
	ctx context.Context, root *os.Root, entry l0.TreeEntry, parts []string, stream func(func([]byte) error) error,
) error {
	if stream == nil {
		return ErrUnsupportedTreeEntry
	}
	if err := ensureWorkParents(ctx, root, parts, workDirPerm); err != nil {
		return err
	}
	if err := checkWorkFileTarget(root, entry.Path); err != nil {
		return err
	}
	tempName, err := workTempName(parts)
	if err != nil {
		return err
	}
	if streamErr := streamToWorkTemp(ctx, root, tempName, stream); streamErr != nil {
		return streamErr
	}
	mode := os.FileMode(workFilePerm)
	if entry.Mode == workExecEntryMode {
		mode = workExecPerm
	}
	if err = root.Chmod(tempName, mode); err != nil {
		_ = root.Remove(tempName)
		return ErrUnsupportedTreeEntry
	}
	if err = root.Rename(tempName, entry.Path); err != nil {
		_ = root.Remove(tempName)
		return ErrUnsupportedTreeEntry
	}
	return nil
}

func workTempName(parts []string) (string, error) {
	suffix := make([]byte, workTempBytes)
	if _, err := rand.Read(suffix); err != nil {
		return "", ErrUnsupportedTreeEntry
	}
	name := workTempPrefix + hex.EncodeToString(suffix)
	if len(parts) == 1 {
		return name, nil
	}
	return strings.Join(append(append([]string(nil), parts[:len(parts)-1]...), name), "/"), nil
}

func ensureWorkDirectory(ctx context.Context, root *os.Root, parts []string) error {
	if len(parts) == 0 {
		return ErrUnsupportedTreeEntry
	}
	if err := ensureWorkDirs(ctx, root, parts, workDirPerm); err != nil {
		return err
	}
	if err := root.Chmod(strings.Join(parts, "/"), workDirPerm); err != nil {
		return ErrUnsupportedTreeEntry
	}
	return nil
}

func ensureWorkParents(ctx context.Context, root *os.Root, parts []string, mode fs.FileMode) error {
	if len(parts) <= 1 {
		return ctx.Err()
	}
	return ensureWorkDirs(ctx, root, parts[:len(parts)-1], mode)
}

func ensureWorkDirs(ctx context.Context, root *os.Root, parts []string, mode fs.FileMode) error {
	for index := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := strings.Join(parts[:index+1], "/")
		info, err := root.Lstat(name)
		switch {
		case err == nil && info.Mode()&fs.ModeSymlink != 0:
			return ErrUnsupportedTreeEntry
		case err == nil && !info.IsDir():
			return ErrUnsupportedTreeEntry
		case err == nil:
			continue
		case !errors.Is(err, fs.ErrNotExist):
			return ErrUnsupportedTreeEntry
		}
		if err = root.Mkdir(name, mode); err != nil {
			return ErrUnsupportedTreeEntry
		}
		if err = root.Chmod(name, mode); err != nil {
			return ErrUnsupportedTreeEntry
		}
	}
	return nil
}

func consumeWorkStream(ctx context.Context, stream func(func([]byte) error) error, want []byte) error {
	if stream == nil {
		return nil
	}
	_, err := collectWorkStream(ctx, stream, int64(len(want))+1)
	return err
}

func collectWorkStream(ctx context.Context, stream func(func([]byte) error) error, limit int64) ([]byte, error) {
	var data []byte
	err := stream(func(chunk []byte) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if int64(len(data)+len(chunk)) > limit {
			return ErrUnsupportedTreeEntry
		}
		data = append(data, chunk...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

type walkWorkState struct {
	format       l0.GitObjectFormat
	entries      []l0.TreeEntry
	listed       int
	pathBytes    int
	totalBytes   int64
	gitIgnoreSum int64
}

// WalkWorkTree walks root with Lstat and hashes normalized work-tree entries.
func WalkWorkTree(ctx context.Context, root *os.Root, format l0.GitObjectFormat) (l0.TreeManifest, error) {
	if root == nil || l0.ZeroGitOID(format) == "" {
		return l0.TreeManifest{}, ErrUnsupportedTreeEntry
	}
	state := &walkWorkState{format: format}
	if err := walkWorkDirectory(ctx, root, "", state); err != nil {
		return l0.TreeManifest{}, err
	}
	slices.SortFunc(state.entries, func(left, right l0.TreeEntry) int {
		return strings.Compare(left.Path, right.Path)
	})
	manifest := l0.TreeManifest{ObjectFormat: format, Entries: state.entries}
	if _, err := l0.TreeObjectOID(manifest); err != nil {
		if strings.Contains(err.Error(), ".gitignore content exceeds") {
			return l0.TreeManifest{}, ErrTreeBytesExceeded
		}
		return l0.TreeManifest{}, ErrUnsupportedTreeEntry
	}
	return manifest, nil
}

// walkWorkDirectory walks one directory through its own handle, so the cost of an entry does not grow with
// its depth. It refuses a path over the manifest limits before it opens the path.
func walkWorkDirectory(ctx context.Context, root *os.Root, dir string, state *walkWorkState) error {
	items, err := readWorkDir(ctx, root, ".", l0.TreeEntryCap+1-state.listed)
	if err != nil {
		return err
	}
	if state.listed += len(items); state.listed > l0.TreeEntryCap {
		return ErrTreeEntryLimit
	}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := workRelativePath(dir, item.Name())
		if err := state.checkPath(rel); err != nil {
			return err
		}
		entry, err := walkWorkEntry(ctx, root, rel, state)
		if err != nil {
			return err
		}
		state.entries = append(state.entries, entry)
		if entry.Kind == l0.TreeEntryKindDir {
			if walkErr := walkWorkSubdirectory(ctx, root, rel, state); walkErr != nil {
				return walkErr
			}
		}
	}
	return nil
}

// checkPath applies the path limits before the walk opens the entry.
func (state *walkWorkState) checkPath(rel string) error {
	if len(rel) > l0.TreePathBytesCap || strings.Count(rel, "/") >= l0.TreeDepthCap {
		return ErrUnsupportedTreeEntry
	}
	if state.pathBytes += len(rel); state.pathBytes > workPathBytesCap {
		return ErrTreeBytesExceeded
	}
	return nil
}

func walkWorkSubdirectory(ctx context.Context, parent *os.Root, rel string, state *walkWorkState) error {
	child, err := parent.OpenRoot(filepath.Base(rel))
	if err != nil {
		return ErrUnsupportedTreeEntry
	}
	defer func() { _ = child.Close() }()
	return walkWorkDirectory(ctx, child, rel, state)
}

func readWorkDir(ctx context.Context, root *os.Root, dir string, remaining int) ([]fs.DirEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return listDirectory(root, dir, max(remaining, 1))
}

// listDirectory returns at most limit entries of dir in directory order.
func listDirectory(root *os.Root, dir string, limit int) ([]fs.DirEntry, error) {
	handle, err := root.Open(dir)
	if err != nil {
		return nil, ErrUnsupportedTreeEntry
	}
	items, err := handle.ReadDir(limit)
	_ = handle.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, ErrUnsupportedTreeEntry
	}
	return items, nil
}

func workRelativePath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func validateWorkEntryMode(info fs.FileInfo) (l0.TreeEntryKind, uint32, error) {
	mode := info.Mode()
	if mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return "", 0, ErrSpecialFileRefused
	}
	switch {
	case mode.IsRegular():
		if mode.Perm()&0o111 != 0 {
			return l0.TreeEntryKindFile, workExecEntryMode, nil
		}
		return l0.TreeEntryKindFile, workFileEntryMode, nil
	case mode.IsDir():
		return l0.TreeEntryKindDir, workDirEntryMode, nil
	case mode&fs.ModeSymlink != 0:
		return l0.TreeEntryKindSymlink, workSymlinkEntryMode, nil
	default:
		return "", 0, ErrSpecialFileRefused
	}
}

// walkWorkEntry reads the entry rel through root, the handle of its parent directory.
func walkWorkEntry(ctx context.Context, root *os.Root, rel string, state *walkWorkState) (l0.TreeEntry, error) {
	info, err := root.Lstat(filepath.Base(rel))
	if err != nil {
		return l0.TreeEntry{}, ErrUnsupportedTreeEntry
	}
	kind, mode, err := validateWorkEntryMode(info)
	if err != nil {
		return l0.TreeEntry{}, err
	}
	switch kind {
	case l0.TreeEntryKindDir:
		return l0.TreeEntry{Path: rel, Kind: kind, Mode: mode}, nil
	case l0.TreeEntryKindSymlink:
		if filepath.Base(rel) == workGitModulesName {
			return l0.TreeEntry{}, ErrUnsupportedTreeEntry
		}
		target, readErr := root.Readlink(filepath.Base(rel))
		if readErr != nil || int64(len(target)) > l0.TreeBytesCap-state.totalBytes {
			if readErr != nil {
				return l0.TreeEntry{}, ErrUnsupportedTreeEntry
			}
			return l0.TreeEntry{}, ErrTreeBytesExceeded
		}
		state.totalBytes += int64(len(target))
		oid, oidErr := l0.BlobOID(state.format, []byte(target))
		if oidErr != nil {
			return l0.TreeEntry{}, ErrUnsupportedTreeEntry
		}
		return l0.TreeEntry{
			Path: rel, Kind: kind, Mode: mode, Size: int64(len(target)),
			GitOID: oid, SHA256: digestWorkBytes([]byte(target)), Target: target,
		}, nil
	case l0.TreeEntryKindFile:
		return walkWorkFile(ctx, root, rel, mode, info, state)
	default:
		return l0.TreeEntry{}, ErrUnsupportedTreeEntry
	}
}

func walkWorkFile(
	ctx context.Context, root *os.Root, rel string, mode uint32, info fs.FileInfo, state *walkWorkState,
) (l0.TreeEntry, error) {
	if err := checkWorkFileIdentity(info); err != nil {
		return l0.TreeEntry{}, err
	}
	size := info.Size()
	isGitIgnore := filepath.Base(rel) == workGitIgnoreName
	if err := checkWorkFileBounds(size, isGitIgnore, state); err != nil {
		return l0.TreeEntry{}, err
	}
	file, opened, err := openListedRegular(root, filepath.Base(rel), info, workTreeOpenFlags)
	if err != nil {
		return l0.TreeEntry{}, ErrUnsupportedTreeEntry
	}
	defer func() { _ = file.Close() }()
	if opened.Size() != size {
		return l0.TreeEntry{}, ErrWorkTreeChanged
	}
	if identityErr := checkWorkFileIdentity(opened); identityErr != nil {
		return l0.TreeEntry{}, identityErr
	}
	hashes, err := hashWorkFile(ctx, file, state.format, size, isGitIgnore)
	if err != nil {
		return l0.TreeEntry{}, err
	}
	state.totalBytes += size
	if isGitIgnore {
		state.gitIgnoreSum += size
	}
	entry := l0.TreeEntry{
		Path: rel, Kind: l0.TreeEntryKindFile, Mode: mode, Size: size,
		GitOID: hashes.gitOID, SHA256: hashes.shaDigest,
	}
	if isGitIgnore {
		entry.Content = hashes.content
	}
	return entry, nil
}

func checkWorkFileIdentity(info fs.FileInfo) error {
	links, ok := stagingLinks(info)
	if !ok {
		return ErrUnsupportedTreeEntry
	}
	if links != 1 {
		return ErrHardLinkRefused
	}
	return nil
}

func checkWorkFileBounds(size int64, isGitIgnore bool, state *walkWorkState) error {
	if size < 0 || size > l0.TreeBytesCap-state.totalBytes {
		return ErrTreeBytesExceeded
	}
	if isGitIgnore && size > l0.GitIgnoreBytesCap {
		return ErrTreeBytesExceeded
	}
	if isGitIgnore && size > l0.GitIgnoreTotalBytesCap-state.gitIgnoreSum {
		return ErrTreeBytesExceeded
	}
	return nil
}

type workFileHashes struct {
	shaDigest leaf.Digest
	gitOID    l0.GitOID
	content   []byte
}

type workFileHashWriter struct {
	sha     hash.Hash
	git     hash.Hash
	capture bool
	content []byte
}

func (w *workFileHashWriter) Write(chunk []byte) (int, error) {
	_, _ = w.sha.Write(chunk)
	_, _ = w.git.Write(chunk)
	if w.capture {
		w.content = append(w.content, chunk...)
	}
	return len(chunk), nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

func newWorkHashers(format l0.GitObjectFormat) (shaHasher, gitHasher hash.Hash, err error) {
	shaHasher = sha256.New()
	switch format {
	case l0.GitObjectFormatSHA1:
		return shaHasher, sha1.New(), nil //nolint:gosec // Git object IDs use SHA-1 for sha1 repositories.
	case l0.GitObjectFormatSHA256:
		return shaHasher, sha256.New(), nil
	default:
		return nil, nil, ErrUnsupportedTreeEntry
	}
}

func hashWorkFile(
	ctx context.Context, file *os.File, format l0.GitObjectFormat, size int64, capture bool,
) (workFileHashes, error) {
	shaHasher, gitHasher, err := newWorkHashers(format)
	if err != nil {
		return workFileHashes{}, err
	}
	_, _ = fmt.Fprintf(gitHasher, "blob %d\x00", size)
	writer := &workFileHashWriter{sha: shaHasher, git: gitHasher, capture: capture}
	if capture {
		writer.content = make([]byte, 0, size)
	}
	source := contextReader{ctx: ctx, reader: io.LimitReader(file, size+1)}
	total, err := io.Copy(writer, source)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return workFileHashes{}, ctxErr
		}
		return workFileHashes{}, ErrUnsupportedTreeEntry
	}
	if total != size {
		return workFileHashes{}, ErrWorkTreeChanged
	}
	return workFileHashes{
		shaDigest: leaf.Digest(hex.EncodeToString(shaHasher.Sum(nil))),
		gitOID:    l0.GitOID(hex.EncodeToString(gitHasher.Sum(nil))),
		content:   writer.content,
	}, nil
}

func digestWorkBytes(data []byte) leaf.Digest {
	sum := sha256.Sum256(data)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func validateOpenTreeEntry(entry l0.TreeEntry) bool {
	format := l0.GitObjectFormatSHA1
	if len(entry.GitOID) == workGitOIDSHA256Len {
		format = l0.GitObjectFormatSHA256
	}
	_, err := l0.TreeObjectOID(l0.TreeManifest{ObjectFormat: format, Entries: []l0.TreeEntry{entry}})
	return err == nil
}

// WalkWorkTree walks the workspace work root for the repository object format.
func (ws *AttemptWorkspace) WalkWorkTree(ctx context.Context, format l0.GitObjectFormat) (l0.TreeManifest, error) {
	if ws == nil {
		return l0.TreeManifest{}, ErrAttemptWorkspace
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.root == nil || !ws.work {
		return l0.TreeManifest{}, ErrAttemptWorkspace
	}
	workRoot, err := ws.root.OpenRoot(workDirName)
	if err != nil {
		return l0.TreeManifest{}, ErrAttemptWorkspace
	}
	defer func() { _ = workRoot.Close() }()
	return WalkWorkTree(ctx, workRoot, format)
}

// OpenTreeFile opens one walked work file or symlink after proof verification.
func (ws *AttemptWorkspace) OpenTreeFile(
	ctx context.Context, proof attempt.RemovalProof, entry l0.TreeEntry,
) (io.ReadCloser, error) {
	if ws == nil || !proof.Valid() || proof.AttemptID() != ws.attemptID {
		return nil, attempt.ErrRemovalUnverified
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validateOpenTreeEntry(entry) || entry.Size < 0 {
		return nil, ErrUnsupportedTreeEntry
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.root == nil || !ws.work {
		return nil, ErrAttemptWorkspace
	}
	workRoot, err := ws.root.OpenRoot(workDirName)
	if err != nil {
		return nil, ErrAttemptWorkspace
	}
	defer func() { _ = workRoot.Close() }()
	return openWorkTreeEntry(workRoot, entry)
}

func openWorkTreeEntry(workRoot *os.Root, entry l0.TreeEntry) (io.ReadCloser, error) {
	info, err := workRoot.Lstat(entry.Path)
	if err != nil {
		return nil, ErrUnsupportedTreeEntry
	}
	switch entry.Kind {
	case l0.TreeEntryKindSymlink:
		return openWorkTreeSymlink(workRoot, entry, info)
	case l0.TreeEntryKindFile:
		return openWorkTreeRegular(workRoot, entry, info)
	default:
		return nil, ErrUnsupportedTreeEntry
	}
}

func openWorkTreeSymlink(workRoot *os.Root, entry l0.TreeEntry, info fs.FileInfo) (io.ReadCloser, error) {
	if info.Mode()&fs.ModeSymlink == 0 {
		return nil, ErrUnsupportedTreeEntry
	}
	target, err := workRoot.Readlink(entry.Path)
	if err != nil || target != entry.Target {
		return nil, ErrWorkTreeChanged
	}
	return io.NopCloser(strings.NewReader(entry.Target)), nil
}

func openWorkTreeRegular(workRoot *os.Root, entry l0.TreeEntry, info fs.FileInfo) (io.ReadCloser, error) {
	kind, _, err := validateWorkEntryMode(info)
	if err != nil {
		return nil, err
	}
	if kind != l0.TreeEntryKindFile {
		return nil, ErrUnsupportedTreeEntry
	}
	if identityErr := checkWorkFileIdentity(info); identityErr != nil {
		return nil, identityErr
	}
	if info.Size() != entry.Size {
		return nil, ErrWorkTreeChanged
	}
	file, opened, err := openListedRegular(workRoot, entry.Path, info, workTreeOpenFlags)
	if err != nil {
		return nil, ErrUnsupportedTreeEntry
	}
	if opened.Size() != entry.Size {
		_ = file.Close()
		return nil, ErrWorkTreeChanged
	}
	if verifyErr := verifyOpenWorkFile(file, entry); verifyErr != nil {
		_ = file.Close()
		return nil, verifyErr
	}
	return &limitedWorkReader{Reader: io.LimitReader(file, entry.Size), closer: file}, nil
}

func verifyOpenWorkFile(file *os.File, entry l0.TreeEntry) error {
	hasher := sha256.New()
	readTotal, err := io.Copy(hasher, io.LimitReader(file, entry.Size+1))
	if err != nil {
		return ErrUnsupportedTreeEntry
	}
	if readTotal != entry.Size {
		return ErrWorkTreeChanged
	}
	if leaf.Digest(hex.EncodeToString(hasher.Sum(nil))) != entry.SHA256 {
		return ErrWorkTreeChanged
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return ErrUnsupportedTreeEntry
	}
	return nil
}

type limitedWorkReader struct {
	io.Reader
	closer io.Closer
}

func (r *limitedWorkReader) Close() error { return r.closer.Close() }

// OpenStepResult verifies removal proof, digest, size and strict shape of step_result.json.
func (ws *AttemptWorkspace) OpenStepResult(
	ctx context.Context, proof attempt.RemovalProof, expectedDigest string,
) (attempt.StepResult, error) {
	if ws == nil || !proof.Valid() || proof.AttemptID() != ws.attemptID {
		return attempt.StepResult{}, attempt.ErrRemovalUnverified
	}
	if _, err := leaf.ParseDigest(expectedDigest); err != nil {
		return attempt.StepResult{}, ErrStagingUnreadable
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return attempt.StepResult{}, err
	}
	if ws.root == nil {
		return attempt.StepResult{}, ErrStagingUnreadable
	}
	data, err := ws.readArtifact(attempt.StepResultFilename, attempt.MaxStepResultBytes)
	if err != nil {
		return attempt.StepResult{}, ErrStagingUnreadable
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != expectedDigest {
		return attempt.StepResult{}, ErrStagingUnreadable
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return attempt.StepResult{}, ctxErr
	}
	result, err := attempt.DecodeStepResult(data)
	if err != nil {
		return attempt.StepResult{}, ErrStagingUnreadable
	}
	return result, nil
}
