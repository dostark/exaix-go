package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// RecordStagingQuarantined names the log record of a staging tree that failed inspection.
	RecordStagingQuarantined = "attempt.staging.quarantined"
	// RecordAttemptDirectoryKept names the log record of an attempt directory that a release could not remove.
	RecordAttemptDirectoryKept = "attempt.directory.kept"
	// MaxStagingEntries bounds the entries that one inspection walks, directories included.
	MaxStagingEntries = 4 * attempt.DefaultStagingMaxFiles

	attemptDirPattern = "exaix-attempt-"
	attemptDirMode    = 0o711
	stagingDirMode    = 0o700
	assetDirMode      = 0o555
	assetFileMode     = 0o444
	tokenFileMode     = 0o600
	attemptTokenBytes = 32
	tokenEnvName      = "token.env"
	assetsDirName     = "assets"
	stagingDirName    = "staging"
	ipcDirName        = "ipc"
	depsDirName       = "deps"
	workerSocketName  = "worker.sock"
	exaDirName        = ".exa"
	daemonSocketName  = "daemon.sock"

	artifactEntryScanLimit = 2

	// The deepest tree that a walk accepts is below releaseDepthCap, so only a hostile tree reaches it.
	releaseDepthCap = 2 * l0.TreeDepthCap
	// The time limit lets a slow disk remove an ordinary tree of l0.TreeEntryCap entries. It stops a very wide tree.
	releaseTimeLimit = 30 * time.Second
	releaseReadBatch = 1024

	fieldAttemptID  = "attempt_id"
	fieldViolations = "violations"
)

// ErrAttemptWorkspace reports an attempt ID, token, asset path or directory that fails the workspace checks.
var ErrAttemptWorkspace = errors.New("attempt_workspace_invalid")

// ErrStagingUnreadable reports a staging tree that inspection cannot walk. The caller quarantines it.
var ErrStagingUnreadable = errors.New("staging_unreadable")

// ErrAttemptTreeKept reports an attempt tree over the depth or time limit of a release. The directory stays.
var ErrAttemptTreeKept = errors.New("attempt_tree_kept")

// AttemptWorkspace owns one per-attempt directory with read-only assets, the env file, the IPC directory and staging.
type AttemptWorkspace struct {
	mu         sync.Mutex
	dir        string
	executable string
	agentSHA   leaf.Digest
	attemptID  string
	work       bool
	depsDir    string
	root       *os.Root
	logger     *slog.Logger
}

// PrepareAttemptWorkspace creates an owner-only temporary directory outside .exa and stages the assets read-only.
// It refuses an asset set over policy before it creates anything, and it leaves no directory on failure.
func PrepareAttemptWorkspace(
	attemptID, token string, files map[string][]byte, policy attempt.AssetPolicy,
) (*AttemptWorkspace, error) {
	return prepareAttemptWorkspace(attemptID, token, files, policy, executeWorkspace{})
}

type executeWorkspace struct {
	executable string
	timeout    time.Duration
	work       bool
	depsDir    string
}

// PrepareExecuteWorkspace prepares one execute-step attempt workspace with the owned /work directory.
func PrepareExecuteWorkspace(
	attemptID, token string, files map[string][]byte, executable string, timeout time.Duration,
) (*AttemptWorkspace, error) {
	return prepareExecuteWorkspace(attemptID, token, files, executable, timeout, "")
}

// PrepareExecuteWorkspaceWithDeps prepares one execute-step attempt workspace with an external
// owner-only dependency cache directory that outlives the attempt directory.
func PrepareExecuteWorkspaceWithDeps(
	attemptID, token string, files map[string][]byte, executable string, timeout time.Duration,
	depsDir string,
) (*AttemptWorkspace, error) {
	if err := validateExternalDepsDir(depsDir); err != nil {
		return nil, err
	}
	return prepareExecuteWorkspace(attemptID, token, files, executable, timeout, depsDir)
}

func prepareExecuteWorkspace(
	attemptID, token string, files map[string][]byte, executable string, timeout time.Duration,
	depsDir string,
) (*AttemptWorkspace, error) {
	if !filepath.IsAbs(executable) || timeout < attempt.MinAttemptTimeout || timeout > attempt.MaxAttemptTimeout {
		return nil, ErrAttemptWorkspace
	}
	if err := validateExecutionFiles(files); err != nil {
		return nil, err
	}
	return prepareAttemptWorkspace(attemptID, token, files, attempt.DefaultAssetPolicy(),
		executeWorkspace{executable: executable, timeout: timeout, work: true, depsDir: depsDir})
}

func validateExternalDepsDir(depsDir string) error {
	if depsDir == "" || !filepath.IsAbs(depsDir) || filepath.Clean(depsDir) != depsDir ||
		deniedDepsPath(depsDir) {
		return ErrAttemptWorkspace
	}
	resolved, err := filepath.EvalSymlinks(depsDir)
	if err != nil || resolved != depsDir {
		return ErrAttemptWorkspace
	}
	info, err := os.Lstat(depsDir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != stagingDirMode {
		return ErrAttemptWorkspace
	}
	return nil
}

// deniedDepsPath reports whether path contains a denied .exa or daemon.sock segment.
func deniedDepsPath(p string) bool {
	for part := range strings.SplitSeq(p, string(filepath.Separator)) {
		if part == exaDirName || part == daemonSocketName {
			return true
		}
	}
	return false
}

func validateExecutionFiles(files map[string][]byte) error {
	task, hasTask := files[attempt.ExecutionTaskPath]
	prompt, hasPrompt := files[attempt.ExecutionPromptPath]
	if len(files) != 2 || !hasTask || !hasPrompt {
		return ErrAttemptWorkspace
	}
	if _, err := attempt.DecodeExecutionTask(task); err != nil {
		return err
	}
	if len(prompt) == 0 || len(prompt) > attempt.MaxExecutionPromptBytes || !utf8.Valid(prompt) {
		return ErrAttemptWorkspace
	}
	return nil
}

func prepareAttemptWorkspace(
	attemptID, token string, files map[string][]byte, policy attempt.AssetPolicy, execute executeWorkspace,
) (*AttemptWorkspace, error) {
	if !stagingSupported {
		return nil, attempt.ErrUnsupportedProfile
	}
	if attempt.ValidateUUIDv4(attemptID) != nil || !validAttemptToken(token) {
		return nil, ErrAttemptWorkspace
	}
	if err := attempt.CheckAssets(files, policy); err != nil {
		return nil, err
	}
	rels, ok := assetPaths(files)
	if !ok {
		return nil, ErrAttemptWorkspace
	}
	executable := execute.executable
	if executable == "" {
		resolved, err := resolvedExecutable()
		if err != nil {
			return nil, err
		}
		executable = resolved
	}
	created, err := os.MkdirTemp("", attemptDirPattern)
	if err != nil {
		return nil, ErrAttemptWorkspace
	}
	ws, err := openAttemptDir(created, attemptID, executable, execute)
	if err != nil {
		_ = os.RemoveAll(created)
		return nil, err
	}
	if err := ws.stage(rels, files, token, execute.timeout); err != nil {
		_, _ = ws.Release(false)
		return nil, err
	}
	return ws, nil
}

func validAttemptToken(token string) bool {
	raw, err := hex.DecodeString(token)
	return err == nil && len(raw) == attemptTokenBytes
}

func assetPaths(files map[string][]byte) ([]string, bool) {
	rels := make([]string, 0, len(files))
	for rel := range files {
		if !filepath.IsLocal(rel) || path.Clean(rel) != rel || strings.ContainsAny(rel, "\\\x00") {
			return nil, false
		}
		rels = append(rels, rel)
	}
	slices.Sort(rels)
	return rels, true
}

func resolvedExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", ErrAttemptWorkspace
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", ErrAttemptWorkspace
	}
	return resolved, nil
}

func openAttemptDir(created, attemptID, executable string, execute executeWorkspace) (*AttemptWorkspace, error) {
	dir, err := filepath.EvalSymlinks(created)
	if err != nil || slices.Contains(strings.Split(dir, string(filepath.Separator)), ".exa") {
		return nil, ErrAttemptWorkspace
	}
	if execute.depsDir != "" && pathWithin(dir, execute.depsDir) {
		return nil, ErrAttemptWorkspace
	}
	if execute.depsDir != "" && pathWithin(execute.depsDir, dir) {
		return nil, ErrAttemptWorkspace
	}
	if err = os.Chmod(dir, attemptDirMode); err != nil {
		return nil, ErrAttemptWorkspace
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != attemptDirMode || !ownedByEffectiveUser(info) {
		return nil, ErrAttemptWorkspace
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrAttemptWorkspace
	}
	return &AttemptWorkspace{
		dir: dir, executable: executable, attemptID: attemptID, work: execute.work,
		depsDir: execute.depsDir, root: root, logger: slog.New(slog.DiscardHandler),
	}, nil
}

func pathWithin(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && filepath.IsLocal(rel)
}

func stageDirectories(work, externalDeps bool) []struct {
	name string
	mode fs.FileMode
} {
	dirs := []struct {
		name string
		mode fs.FileMode
	}{
		{assetsDirName, attemptDirMode},
		{stagingDirName, stagingDirMode},
		{ipcDirName, attemptDirMode},
	}
	if work {
		dirs = append(dirs, struct {
			name string
			mode fs.FileMode
		}{workDirName, stagingDirMode})
		if !externalDeps {
			dirs = append(dirs, struct {
				name string
				mode fs.FileMode
			}{depsDirName, stagingDirMode})
		}
	}
	return dirs
}

func (ws *AttemptWorkspace) stage(rels []string, files map[string][]byte, token string, timeout time.Duration) error {
	for _, dir := range stageDirectories(ws.work, ws.depsDir != "") {
		if err := ws.mkdirOwner(dir.name, dir.mode); err != nil {
			return err
		}
	}
	if _, err := WriteSeccompProfile(ws.root); err != nil {
		return ErrAttemptWorkspace
	}
	for _, rel := range rels {
		name := path.Join(assetsDirName, rel)
		if err := ws.root.MkdirAll(path.Dir(name), attemptDirMode); err != nil {
			return ErrAttemptWorkspace
		}
		if err := ws.writeFile(name, files[rel], assetFileMode); err != nil {
			return err
		}
	}
	for _, dir := range assetDirs(rels) {
		if err := ws.root.Chmod(dir, assetDirMode); err != nil {
			return ErrAttemptWorkspace
		}
	}
	env := attempt.EnvAttemptToken + "=" + token + "\n"
	if timeout != 0 {
		digest, err := attemptExecutableDigest(ws.executable)
		if err != nil {
			return err
		}
		ws.agentSHA = digest
		env += attempt.EnvCompletionTimeoutMS + "=" + strconv.FormatInt(timeout.Milliseconds(), 10) + "\n"
	}
	return ws.writeFile(tokenEnvName, []byte(env), tokenFileMode)
}

// assetDirs returns assets and every directory above an asset file.
func assetDirs(rels []string) []string {
	dirs := []string{assetsDirName}
	for _, rel := range rels {
		for parent := path.Dir(path.Join(assetsDirName, rel)); parent != assetsDirName; parent = path.Dir(parent) {
			if !slices.Contains(dirs, parent) {
				dirs = append(dirs, parent)
			}
		}
	}
	return dirs
}

func (ws *AttemptWorkspace) mkdirOwner(name string, mode fs.FileMode) error {
	if err := ws.root.Mkdir(name, mode); err != nil {
		return ErrAttemptWorkspace
	}
	if err := ws.root.Chmod(name, mode); err != nil {
		return ErrAttemptWorkspace
	}
	return nil
}

func (ws *AttemptWorkspace) writeFile(name string, data []byte, mode fs.FileMode) error {
	file, err := ws.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return ErrAttemptWorkspace
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return ErrAttemptWorkspace
	}
	if err := ws.root.Chmod(name, mode); err != nil {
		return ErrAttemptWorkspace
	}
	return nil
}

// SetLogger sets the logger for the quarantine record. A nil logger discards it.
func (ws *AttemptWorkspace) SetLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	ws.mu.Lock()
	ws.logger = logger
	ws.mu.Unlock()
}

// StagingDir returns the host path of the staging mount.
func (ws *AttemptWorkspace) StagingDir() string {
	return filepath.Join(ws.dir, stagingDirName)
}

// SeccompProfile returns the host path of the staged worker seccomp profile.
func (ws *AttemptWorkspace) SeccompProfile() string {
	return filepath.Join(ws.dir, SeccompProfileName)
}

// Mounts returns the four Sandboxed bind mounts and the execute-step work mount.
func (ws *AttemptWorkspace) Mounts() []attempt.MountSpec {
	mounts := []attempt.MountSpec{
		{Source: filepath.Join(ws.dir, assetsDirName), Target: attempt.ContainerAssetsDir, ReadOnly: true},
		{Source: ws.StagingDir(), Target: attempt.ContainerStagingDir},
		{Source: filepath.Join(ws.dir, ipcDirName, workerSocketName), Target: attempt.ContainerWorkerSocket},
		{Source: ws.executable, Target: attempt.ContainerExecutable, ReadOnly: true},
	}
	if ws.work {
		mounts = append(mounts, attempt.MountSpec{Source: ws.WorkDir(), Target: attempt.ContainerWorkDir})
	}
	return mounts
}

// WorkDir returns the host path of the execute-step work mount, or an empty string for other tasks.
func (ws *AttemptWorkspace) WorkDir() string {
	if !ws.work {
		return ""
	}
	return filepath.Join(ws.dir, workDirName)
}

// DepsDir returns the host path of the execute-step dependency cache, or an empty string for other tasks.
func (ws *AttemptWorkspace) DepsDir() string {
	if !ws.work {
		return ""
	}
	if ws.depsDir != "" {
		return ws.depsDir
	}
	return filepath.Join(ws.dir, depsDirName)
}

// Work returns a rooted handle over the execute-step work directory.
func (ws *AttemptWorkspace) Work() *os.Root {
	if ws == nil || !ws.work {
		return nil
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.root == nil {
		return nil
	}
	root, err := ws.root.OpenRoot(workDirName)
	if err != nil {
		return nil
	}
	return root
}

// RemoveToken removes token.env through the open root without closing the workspace.
func (ws *AttemptWorkspace) RemoveToken() error {
	if ws == nil {
		return nil
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.root == nil {
		return nil
	}
	if err := ws.root.Remove(tokenEnvName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// WorkOwnershipReclaimable reports whether an ownership report found no daemon-owned work entries.
func WorkOwnershipReclaimable(report attempt.StagingOwnershipReport) bool {
	return !report.DaemonOwned
}

// EnvFile returns the host path of token.env.
func (ws *AttemptWorkspace) EnvFile() string {
	return filepath.Join(ws.dir, tokenEnvName)
}

// IPCDir returns the host path of the owner-only IPC directory.
func (ws *AttemptWorkspace) IPCDir() string {
	return filepath.Join(ws.dir, ipcDirName)
}

// Inspect walks staging with Lstat after a verified removal and passes every entry to attempt.EvaluateStaging.
// It never trusts a file list from the worker.
func (ws *AttemptWorkspace) Inspect(
	ctx context.Context, proof attempt.RemovalProof, policy attempt.StagingPolicy,
) (attempt.StagingReport, error) {
	if !proof.Valid() || proof.AttemptID() != ws.attemptID {
		return attempt.StagingReport{}, attempt.ErrRemovalUnverified
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.root == nil {
		return attempt.StagingReport{}, ErrAttemptWorkspace
	}
	entries, overflow, err := ws.walkStaging(ctx, policy)
	if err != nil {
		return attempt.StagingReport{}, err
	}
	report := attempt.EvaluateStaging(entries, policy)
	if overflow && !slices.Contains(report.Violations, attempt.StagingViolationTooManyFiles) {
		report.Violations = append(report.Violations, attempt.StagingViolationTooManyFiles)
		report.OK, report.Quarantined = false, true
	}
	if report.Quarantined {
		ws.logger.Warn(RecordStagingQuarantined, fieldAttemptID, ws.attemptID, fieldViolations, report.Violations)
	}
	return report, nil
}

type stagingWalk struct {
	policy   attempt.StagingPolicy
	entries  []attempt.StagingEntry
	listed   int
	hashed   int64
	overflow bool
}

func (ws *AttemptWorkspace) walkStaging(
	ctx context.Context, policy attempt.StagingPolicy,
) ([]attempt.StagingEntry, bool, error) {
	walk := &stagingWalk{policy: policy}
	if err := ws.walkStagingDir(ctx, stagingDirName, walk); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
		return nil, false, ErrStagingUnreadable
	}
	return walk.entries, walk.overflow, nil
}

// walkStagingDir walks one directory in name order. It never lists more than MaxStagingEntries+1 entries of the
// complete tree, so a wide directory cannot fill the memory of the daemon.
func (ws *AttemptWorkspace) walkStagingDir(ctx context.Context, dir string, walk *stagingWalk) error {
	remaining := MaxStagingEntries + 1 - walk.listed
	if remaining <= 0 {
		walk.overflow = true
		return nil
	}
	items, err := readWorkDir(ctx, ws.root, dir, remaining)
	if err != nil {
		return err
	}
	walk.listed += len(items)
	slices.SortFunc(items, func(left, right fs.DirEntry) int { return strings.Compare(left.Name(), right.Name()) })
	for _, item := range items {
		if len(walk.entries) >= MaxStagingEntries {
			walk.overflow = true
			return nil
		}
		if err := ws.walkStagingItem(ctx, path.Join(dir, item.Name()), item.IsDir(), walk); err != nil {
			return err
		}
	}
	return nil
}

func (ws *AttemptWorkspace) walkStagingItem(ctx context.Context, name string, isDir bool, walk *stagingWalk) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !utf8.ValidString(name) {
		return ErrStagingUnreadable
	}
	entry, err := ws.stagingEntry(name, walk)
	if err != nil {
		return err
	}
	walk.entries = append(walk.entries, entry)
	// A directory that is already too deep carries the violation itself.
	if !isDir || strings.Count(entry.RelPath, "/") >= walk.policy.MaxDepth {
		return nil
	}
	return ws.walkStagingDir(ctx, name, walk)
}

// stagingEntry reads one entry. It hashes no file that brings the hashed bytes over the total limit, because the
// size alone then gives the violation.
func (ws *AttemptWorkspace) stagingEntry(name string, walk *stagingWalk) (attempt.StagingEntry, error) {
	info, err := ws.root.Lstat(name)
	if err != nil {
		return attempt.StagingEntry{}, err
	}
	entry := attempt.StagingEntry{RelPath: strings.TrimPrefix(name, stagingDirName+"/"), Size: info.Size()}
	links, ok := stagingLinks(info)
	if !ok {
		return attempt.StagingEntry{}, ErrStagingUnreadable
	}
	entry.Links = links
	switch mode := info.Mode(); {
	case mode.IsDir():
		entry.Kind = attempt.EntryKindDir
	case mode&fs.ModeSymlink != 0:
		entry.Kind = attempt.EntryKindSymlink
	case mode.IsRegular():
		entry.Kind = attempt.EntryKindRegular
		if links == 1 && info.Size() <= walk.policy.MaxFileBytes &&
			info.Size() <= walk.policy.MaxTotalBytes-walk.hashed {
			if entry.SHA256, err = ws.digest(name, info, walk.policy.MaxFileBytes); err != nil {
				return attempt.StagingEntry{}, err
			}
			walk.hashed += info.Size()
		}
	default:
		entry.Kind = attempt.EntryKindSpecial
	}
	return entry, nil
}

func (ws *AttemptWorkspace) digest(name string, listed fs.FileInfo, limit int64) (string, error) {
	file, _, err := openListedRegular(ws.root, name, listed, regularReadOpenFlags)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	read, err := io.Copy(hash, io.LimitReader(file, limit+1))
	if err != nil || read != listed.Size() {
		return "", ErrStagingUnreadable
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func openListedRegular(root *os.Root, name string, listed fs.FileInfo, flags int) (*os.File, fs.FileInfo, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|flags, 0)
	if err != nil {
		return nil, nil, err
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(listed, opened) || !opened.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, ErrStagingUnreadable
	}
	return file, opened, nil
}

// Release removes token.env first. With keep it returns the directory for the operator, otherwise it removes the tree.
// A tree over the depth or time limit stays, and Release returns its directory with the error.
func (ws *AttemptWorkspace) Release(keep bool) (string, error) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.root == nil {
		return "", nil
	}
	var releaseErr error
	if err := ws.root.Remove(tokenEnvName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		releaseErr = err
	}
	// The worker is gone, so no other user needs to pass the attempt root.
	if err := ws.root.Chmod(".", stagingDirMode); err != nil && !errors.Is(err, fs.ErrNotExist) && releaseErr == nil {
		releaseErr = err
	}
	root := ws.root
	ws.root = nil
	defer func() { _ = root.Close() }()
	if keep {
		return ws.dir, releaseErr
	}
	err := removeAttemptTree(root, 0, time.Now().Add(releaseTimeLimit))
	if err == nil {
		err = os.Remove(ws.dir)
	}
	if _, statErr := os.Lstat(ws.dir); err != nil && !errors.Is(statErr, fs.ErrNotExist) {
		ws.logger.Error(RecordAttemptDirectoryKept, fieldAttemptID, ws.attemptID)
		return ws.dir, err
	}
	return "", releaseErr
}

// removeAttemptTree removes every entry below root through directory handles, so the cost of an entry does not
// grow with its depth. It stops at the first entry that it cannot remove, at releaseDepthCap and at the deadline.
func removeAttemptTree(root *os.Root, depth int, deadline time.Time) error {
	if depth > releaseDepthCap {
		return ErrAttemptTreeKept
	}
	for {
		items, err := listDirectory(root, ".", releaseReadBatch)
		if err != nil || len(items) == 0 {
			return err
		}
		for _, item := range items {
			if time.Now().After(deadline) {
				return ErrAttemptTreeKept
			}
			if err := removeAttemptEntry(root, item, depth, deadline); err != nil {
				return err
			}
		}
	}
}

func removeAttemptEntry(root *os.Root, item fs.DirEntry, depth int, deadline time.Time) error {
	name := item.Name()
	err := root.Remove(name)
	if err == nil || !item.IsDir() {
		return err
	}
	// The owner needs access to a read-only or locked directory before its entries can go.
	if chmodErr := root.Chmod(name, stagingDirMode); chmodErr != nil {
		return chmodErr
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return err
	}
	err = removeAttemptTree(child, depth+1, deadline)
	_ = child.Close()
	if err != nil {
		return err
	}
	return root.Remove(name)
}

func attemptExecutableDigest(executable string) (leaf.Digest, error) {
	root, err := os.OpenRoot(filepath.Dir(executable))
	if err != nil {
		return "", ErrAttemptWorkspace
	}
	defer func() { _ = root.Close() }()
	name := filepath.Base(executable)
	listed, err := root.Lstat(name)
	if err != nil || !listed.Mode().IsRegular() {
		return "", ErrAttemptWorkspace
	}
	file, opened, err := openListedRegular(root, name, listed, listedFileOpenFlags)
	if err != nil {
		return "", ErrAttemptWorkspace
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	n, err := io.Copy(hash, file)
	if err != nil || n != opened.Size() {
		return "", ErrAttemptWorkspace
	}
	return leaf.Digest(hex.EncodeToString(hash.Sum(nil))), nil
}

func (ws *AttemptWorkspace) readArtifact(name string, limit int64) ([]byte, error) {
	listedDir, err := ws.root.Lstat(stagingDirName)
	if err != nil || !listedDir.IsDir() {
		return nil, ErrStagingUnreadable
	}
	root, err := ws.root.OpenRoot(stagingDirName)
	if err != nil {
		return nil, ErrStagingUnreadable
	}
	defer func() { _ = root.Close() }()
	openedDir, err := root.Stat(".")
	if err != nil || !os.SameFile(listedDir, openedDir) || !onlyArtifact(root, name) {
		return nil, ErrStagingUnreadable
	}
	return readListedArtifact(root, name, limit)
}

func onlyArtifact(root *os.Root, name string) bool {
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer func() { _ = dir.Close() }()
	names, err := dir.Readdirnames(artifactEntryScanLimit)
	return (err == nil || errors.Is(err, io.EOF)) && len(names) == 1 && names[0] == name
}

func readListedArtifact(root *os.Root, name string, limit int64) ([]byte, error) {
	listed, err := root.Lstat(name)
	if err != nil || !validStagedFile(listed, limit) {
		return nil, ErrStagingUnreadable
	}
	file, opened, err := openListedRegular(root, name, listed, listedFileOpenFlags)
	if err != nil {
		return nil, ErrStagingUnreadable
	}
	defer func() { _ = file.Close() }()
	if !validStagedFile(opened, limit) {
		return nil, ErrStagingUnreadable
	}
	data, err := readWithinLimit(file, int(limit))
	if err != nil || int64(len(data)) != listed.Size() {
		return nil, ErrStagingUnreadable
	}
	return data, nil
}

func validStagedFile(info fs.FileInfo, limit int64) bool {
	links, ok := stagingLinks(info)
	return ok && links == 1 && info.Mode().IsRegular() && info.Size() <= limit
}

// AgentSHA256 returns the host digest of the executable that an execute-step worker runs.
func (ws *AttemptWorkspace) AgentSHA256() leaf.Digest { return ws.agentSHA }
