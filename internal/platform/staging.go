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
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// RecordStagingQuarantined names the log record of a staging tree that failed inspection.
	RecordStagingQuarantined = "attempt.staging.quarantined"
	// MaxStagingEntries bounds the entries that one inspection walks, directories included.
	MaxStagingEntries = 4 * attempt.DefaultStagingMaxFiles

	attemptDirPattern        = "exaix-attempt-"
	attemptDirMode           = 0o711
	stagingDirMode           = 0o700
	assetDirMode             = 0o555
	assetFileMode            = 0o444
	tokenFileMode            = 0o600
	attemptTokenBytes        = 32
	tokenEnvName             = "token.env"
	assetsDirName            = "assets"
	stagingDirName           = "staging"
	ipcDirName               = "ipc"
	workerSocketName         = "worker.sock"
	fieldAttemptID           = "attempt_id"
	fieldViolations          = "violations"
	completionEntryScanLimit = 2
)

// ErrAttemptWorkspace reports an attempt ID, token, asset path or directory that fails the workspace checks.
var ErrAttemptWorkspace = errors.New("attempt_workspace_invalid")

// ErrStagingUnreadable reports a staging tree that inspection cannot walk. The caller quarantines it.
var ErrStagingUnreadable = errors.New("staging_unreadable")

// AttemptWorkspace owns one per-attempt directory with read-only assets, the env file, the IPC directory and staging.
type AttemptWorkspace struct {
	mu         sync.Mutex
	dir        string
	executable string
	agentSHA   leaf.Digest
	attemptID  string
	work       bool
	root       *os.Root
	logger     *slog.Logger
}

// PrepareAttemptWorkspace creates an owner-only temporary directory outside .exa and stages the assets read-only.
// It refuses an asset set over policy before it creates anything, and it leaves no directory on failure.
func PrepareAttemptWorkspace(
	attemptID, token string, files map[string][]byte, policy attempt.AssetPolicy,
) (*AttemptWorkspace, error) {
	return prepareAttemptWorkspace(attemptID, token, files, policy, completionWorkspace{})
}

type completionWorkspace struct {
	executable string
	timeout    time.Duration
	work       bool
}

// PrepareCompletionWorkspace stages the prompt and the bounded worker timeout.
// The executable is the command adapter's resolved and verified static executable.
func PrepareCompletionWorkspace(
	attemptID, token string, files map[string][]byte, executable string, timeout time.Duration,
) (*AttemptWorkspace, error) {
	if !filepath.IsAbs(executable) || timeout < attempt.MinAttemptTimeout || timeout > attempt.MaxAttemptTimeout ||
		!validCompletionFiles(files) {
		return nil, ErrAttemptWorkspace
	}
	return prepareAttemptWorkspace(attemptID, token, files, attempt.DefaultAssetPolicy(),
		completionWorkspace{executable: executable, timeout: timeout})
}

// PreparePlanningWorkspace prepares one planning attempt workspace with a plan-sized prompt.
func PreparePlanningWorkspace(
	attemptID, token string, files map[string][]byte, executable string, timeout time.Duration,
) (*AttemptWorkspace, error) {
	if !filepath.IsAbs(executable) || timeout < attempt.MinAttemptTimeout || timeout > attempt.MaxAttemptTimeout ||
		!validPlanningFiles(files) {
		return nil, ErrAttemptWorkspace
	}
	return prepareAttemptWorkspace(attemptID, token, files, attempt.DefaultAssetPolicy(),
		completionWorkspace{executable: executable, timeout: timeout})
}

func validPlanningFiles(files map[string][]byte) bool {
	return len(files) == 1 && leaf.ValidPlanningPrompt(string(files[attempt.CompletionPromptPath]))
}

// PrepareExecuteWorkspace prepares one execute-step attempt workspace with the owned /work directory.
func PrepareExecuteWorkspace(
	attemptID, token string, files map[string][]byte, executable string, timeout time.Duration,
) (*AttemptWorkspace, error) {
	if !filepath.IsAbs(executable) || timeout < attempt.MinAttemptTimeout || timeout > attempt.MaxAttemptTimeout {
		return nil, ErrAttemptWorkspace
	}
	if err := validateExecutionFiles(files); err != nil {
		return nil, err
	}
	return prepareAttemptWorkspace(attemptID, token, files, attempt.DefaultAssetPolicy(),
		completionWorkspace{executable: executable, timeout: timeout, work: true})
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

// validCompletionFiles accepts the prompt and an optional valid call site, and no other file.
func validCompletionFiles(files map[string][]byte) bool {
	if !leaf.ValidCompletionPrompt(string(files[attempt.CompletionPromptPath])) {
		return false
	}
	site, ok := files[attempt.CompletionCallSitePath]
	if !ok {
		return len(files) == 1
	}
	_, err := attempt.DecodeCallSite(site)
	return err == nil && len(files) == 2
}

func prepareAttemptWorkspace(
	attemptID, token string, files map[string][]byte, policy attempt.AssetPolicy, completion completionWorkspace,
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
	executable := completion.executable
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
	ws, err := openAttemptDir(created, attemptID, executable, completion.work)
	if err != nil {
		_ = os.RemoveAll(created)
		return nil, err
	}
	if err := ws.stage(rels, files, token, completion.timeout); err != nil {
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

func openAttemptDir(created, attemptID, executable string, work bool) (*AttemptWorkspace, error) {
	dir, err := filepath.EvalSymlinks(created)
	if err != nil || slices.Contains(strings.Split(dir, string(filepath.Separator)), ".exa") {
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
		dir: dir, executable: executable, attemptID: attemptID, work: work, root: root,
		logger: slog.New(slog.DiscardHandler),
	}, nil
}

func stageDirectories(work bool) []struct {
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
	}
	return dirs
}

func (ws *AttemptWorkspace) stage(rels []string, files map[string][]byte, token string, timeout time.Duration) error {
	for _, dir := range stageDirectories(ws.work) {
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
	file, opened, err := openListedRegular(root, name, listed, completionOpenFlags)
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
	return report.DaemonOwned == 0
}

// EnvFile returns the host path of token.env.
func (ws *AttemptWorkspace) EnvFile() string {
	return filepath.Join(ws.dir, tokenEnvName)
}

// IPCDir returns the host path of the owner-only IPC directory.
func (ws *AttemptWorkspace) IPCDir() string {
	return filepath.Join(ws.dir, ipcDirName)
}

// AgentSHA256 returns the host digest of the mounted completion agent.
func (ws *AttemptWorkspace) AgentSHA256() leaf.Digest { return ws.agentSHA }

// ReadCompletionPrompt reads the bounded prompt through the existing rooted regular-file reader.
func ReadCompletionPrompt(ctx context.Context, dir, name string) (string, error) {
	source, err := openRootFiles(dir, true)
	if err != nil {
		return "", err
	}
	defer func() { _ = source.close() }()
	data, _, err := source.readFile(ctx, name, attempt.MaxCompletionPromptBytes)
	if err != nil {
		return "", err
	}
	prompt := string(data)
	if !leaf.ValidCompletionPrompt(prompt) {
		return "", attempt.ErrInvalidCompletion
	}
	return prompt, nil
}

// ReadPlanningPrompt reads the daemon-held planning prompt within the planner bound.
func ReadPlanningPrompt(ctx context.Context, dir, name string) (string, error) {
	source, err := openRootFiles(dir, true)
	if err != nil {
		return "", err
	}
	defer func() { _ = source.close() }()
	data, _, err := source.readFile(ctx, name, leaf.MaxPlanningPromptBytes)
	if err != nil {
		return "", err
	}
	prompt := string(data)
	if !leaf.ValidPlanningPrompt(prompt) {
		return "", attempt.ErrInvalidCompletion
	}
	return prompt, nil
}

// ReadCompletionCallSite reads the optional call site of a completion task below dir.
// A missing file returns false and no error. A symlinked, oversized or invalid file is refused.
func ReadCompletionCallSite(ctx context.Context, dir, name string) (attempt.CallSite, bool, error) {
	source, err := openRootFiles(dir, true)
	if err != nil {
		return attempt.CallSite{}, false, err
	}
	defer func() { _ = source.close() }()
	data, _, err := source.readFile(ctx, name, attempt.MaxCallSiteBytes)
	if readErr, isRead := errors.AsType[*FileReadError](err); isRead && readErr.Kind == FileReadMissing {
		return attempt.CallSite{}, false, nil
	}
	if err != nil {
		return attempt.CallSite{}, false, err
	}
	site, err := attempt.DecodeCallSite(data)
	if err != nil {
		return attempt.CallSite{}, false, err
	}
	return site, true, nil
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

// ReadCompletion reads the fixed staged artifact after removal and accepted inspection.
// The caller supplies the accepted SHA-256 digest. The read checks the file and digest again.
func (ws *AttemptWorkspace) ReadCompletion(
	ctx context.Context, proof attempt.RemovalProof, expectedDigest string,
) (attempt.ProviderCompletion, error) {
	return ws.readStagedReply(ctx, proof, expectedDigest, attempt.CompletionFilename,
		attempt.MaxCompletionFrameBytes, attempt.DecodeCompletion)
}

// ReadPlanReply reads the staged planning reply after removal verification.
func (ws *AttemptWorkspace) ReadPlanReply(
	ctx context.Context, proof attempt.RemovalProof, expectedDigest string,
) (attempt.ProviderCompletion, error) {
	return ws.readStagedReply(ctx, proof, expectedDigest, attempt.PlanReplyFilename,
		attempt.MaxPlanningFrameBytes, attempt.DecodePlanReply)
}

func (ws *AttemptWorkspace) readStagedReply(
	ctx context.Context, proof attempt.RemovalProof, expectedDigest, name string, limit int64,
	decode func([]byte) (attempt.ProviderCompletion, error),
) (attempt.ProviderCompletion, error) {
	if !proof.Valid() || proof.AttemptID() != ws.attemptID {
		return attempt.ProviderCompletion{}, attempt.ErrRemovalUnverified
	}
	if _, err := leaf.ParseDigest(expectedDigest); err != nil {
		return attempt.ProviderCompletion{}, ErrStagingUnreadable
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return attempt.ProviderCompletion{}, err
	}
	if ws.root == nil {
		return attempt.ProviderCompletion{}, ErrStagingUnreadable
	}
	data, err := ws.readArtifact(name, limit)
	if err != nil {
		return attempt.ProviderCompletion{}, ErrStagingUnreadable
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return attempt.ProviderCompletion{}, ctxErr
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != expectedDigest {
		return attempt.ProviderCompletion{}, ErrStagingUnreadable
	}
	result, err := decode(data)
	if err != nil {
		return attempt.ProviderCompletion{}, ErrStagingUnreadable
	}
	return result, nil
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
	names, err := dir.Readdirnames(completionEntryScanLimit)
	return (err == nil || errors.Is(err, io.EOF)) && len(names) == 1 && names[0] == name
}

func readListedArtifact(root *os.Root, name string, limit int64) ([]byte, error) {
	listed, err := root.Lstat(name)
	if err != nil || !validStagedFile(listed, limit) {
		return nil, ErrStagingUnreadable
	}
	file, opened, err := openListedRegular(root, name, listed, completionOpenFlags)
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

func (ws *AttemptWorkspace) walkStaging(
	ctx context.Context, policy attempt.StagingPolicy,
) ([]attempt.StagingEntry, bool, error) {
	var (
		entries  []attempt.StagingEntry
		overflow bool
	)
	walkErr := fs.WalkDir(ws.root.FS(), stagingDirName, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if name == stagingDirName {
			return nil
		}
		if len(entries) >= MaxStagingEntries {
			overflow = true
			return fs.SkipAll
		}
		entry, err := ws.stagingEntry(name, policy)
		if err != nil {
			return err
		}
		entries = append(entries, entry)
		return skipTooDeep(d, entry, policy)
	})
	if walkErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
		return nil, false, ErrStagingUnreadable
	}
	return entries, overflow, nil
}

// skipTooDeep stops at a directory that is already too deep. The directory itself carries the violation.
func skipTooDeep(d fs.DirEntry, entry attempt.StagingEntry, policy attempt.StagingPolicy) error {
	if d.IsDir() && strings.Count(entry.RelPath, "/") >= policy.MaxDepth {
		return fs.SkipDir
	}
	return nil
}

func (ws *AttemptWorkspace) stagingEntry(name string, policy attempt.StagingPolicy) (attempt.StagingEntry, error) {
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
		if links == 1 && info.Size() <= policy.MaxFileBytes {
			if entry.SHA256, err = ws.digest(name, info, policy.MaxFileBytes); err != nil {
				return attempt.StagingEntry{}, err
			}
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
	if keep {
		_ = ws.root.Close()
		ws.root = nil
		return ws.dir, releaseErr
	}
	ws.unlockTree()
	_ = ws.root.Close()
	ws.root = nil
	if err := os.RemoveAll(ws.dir); err != nil && releaseErr == nil {
		releaseErr = err
	}
	return "", releaseErr
}

// unlockTree gives the owner write access to every directory, so read-only or locked directories can be removed.
func (ws *AttemptWorkspace) unlockTree() {
	_ = fs.WalkDir(ws.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = ws.root.Chmod(name, attemptDirMode)
		}
		return nil
	})
}
