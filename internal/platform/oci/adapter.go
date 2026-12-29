package oci

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/trustedbin"
)

const (
	executablePermMask = 0o111
	writablePermMask   = 0o022
	defaultHostPATH    = "/usr/bin:/bin"
	containerNamePref  = "exaix-attempt-"
	// Under Podman --read-only, this flag keeps /run, /var/tmp and /dev/shm read-only.
	podmanNoReadOnlyTmpfs = "--read-only-tmpfs=false"
	containerLabelPref    = "exaix.attempt_id="
	tmpfsMountPrefix      = "/tmp:rw,noexec,nosuid,nodev,size="
	containerWorkdir      = "/tmp"
	containerEnvPATH      = "PATH=/usr/bin:/bin"
	containerEnvHOME      = "HOME=/tmp"
	unixScheme            = "unix"
	ociCLIExitImageErr    = 125
	ociCLIExitMax         = 127

	stagingUnshareArg    = "unshare"
	stagingHandOverOwner = "65532:65532"
	stagingReclaimOwner  = "0:0"
	stagingFindXDev      = "-xdev"
	stagingFindDepth     = "-depth"
	stagingFindSame      = "-samefile"
	stagingFindOr        = "-o"
	stagingFindUID       = "-uid"
	stagingFindPrintf    = "-printf"
	stagingFindQuit      = "-quit"
	stagingDaemonRecord  = "daemon"
	stagingEndRecord     = "end"
	stagingRecordEnd     = "\\0"
	stagingHelperChown   = "chown"
	stagingHelperFind    = "find"
	stagingNamespaceRoot = "0"
	stagingDirMode       = 0o700
)

// Adapter translates attempt specs into strict Podman or Docker invocations through ProcessRunFunc.
type Adapter struct {
	run           ProcessRunFunc
	preferred     attempt.BackendKind
	mu            sync.RWMutex
	activeBackend attempt.BackendKind
	activeProfile attempt.ProfileAttestation
	swapLimit     bool
	hostEnv       []ProcessEnvironment
	logger        *slog.Logger
}

var _ attempt.Runtime = (*Adapter)(nil)

// NewAdapter constructs an OCI CLI adapter backed by run.
func NewAdapter(run ProcessRunFunc, preferred attempt.BackendKind) (*Adapter, error) {
	if run == nil {
		return nil, errors.New("oci: nil process runner")
	}
	return &Adapter{
		run:       run,
		preferred: preferred,
		hostEnv:   []ProcessEnvironment{{Key: "PATH", Value: defaultHostPATH}},
		logger:    slog.New(slog.DiscardHandler),
	}, nil
}

// SetHostEnv replaces the allowlisted host OCI CLI environment used for subprocess invocations.
func (a *Adapter) SetHostEnv(env []ProcessEnvironment) {
	a.mu.Lock()
	a.hostEnv = slices.Clone(env)
	a.mu.Unlock()
}

func (a *Adapter) hostEnvCopy() []ProcessEnvironment {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return slices.Clone(a.hostEnv)
}

// DefaultTrustedDirs returns the fixed system directories searched for OCI binaries.
// Ubuntu 26.04 symlinks uutils coreutils helpers such as chown from /usr/bin into
// /usr/lib/cargo/bin/coreutils, so that provider directory is trusted as a target root.
func DefaultTrustedDirs() []string {
	return []string{"/usr/bin", "/usr/local/bin", "/bin", "/run/current-system/sw/bin", "/usr/lib/cargo/bin/coreutils"}
}

func isTrustedHelperName(name string) bool {
	switch name {
	case string(attempt.BackendPodman), string(attempt.BackendDocker), stagingHelperChown, stagingHelperFind:
		return true
	default:
		return false
	}
}

// ErrStagingInspection reports an unreadable or malformed ownership inspection result.
var ErrStagingInspection = errors.New("staging_inspection_failed")

var (
	errStagingHelperUnavailable = errors.New("staging_helper_unavailable")
	errStagingUnshareFailed     = errors.New("staging_unshare_failed")
	errAttemptReclaimFailed     = errors.New("attempt_reclaim_failed")
)

// DiscoverTrustedBinaries resolves podman and docker binaries from trustedDirs.
func DiscoverTrustedBinaries(trustedDirs []string) map[string]string {
	found := make(map[string]string)
	for _, name := range []string{string(attempt.BackendPodman), string(attempt.BackendDocker)} {
		if resolved, ok := ResolveTrustedBinary(name, trustedDirs); ok {
			found[name] = resolved
		}
	}
	return found
}

// ResolveTrustedBinary resolves an approved OCI or staging helper inside trustedDirs.
// It delegates to trustedbin.Resolve and never accepts a name outside its fixed allowlist.
func ResolveTrustedBinary(name string, trustedDirs []string) (string, bool) {
	if !isTrustedHelperName(name) {
		return "", false
	}
	return trustedbin.Resolve(name, trustedDirs)
}

// ValidateSocketURI validates a local unix:// socket URI for DOCKER_HOST or CONTAINER_HOST.
func ValidateSocketURI(raw string) error {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return errors.New("invalid socket uri: empty or nul")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid socket uri: %w", err)
	}
	if parsed.Scheme != unixScheme || parsed.Host != "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("invalid socket uri: non-local unix socket")
	}
	sockPath := parsed.Path
	if sockPath == "" || !filepath.IsAbs(sockPath) ||
		strings.Contains(sockPath, "..") || filepath.Clean(sockPath) != sockPath {
		return errors.New("invalid socket uri: unsafe path")
	}
	if info, statErr := os.Lstat(sockPath); statErr == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return errors.New("invalid socket uri: existing path is not a socket")
		}
	}
	return nil
}

// BuildHostCLIEnv constructs the allowlisted host environment for OCI CLI subprocesses.
func BuildHostCLIEnv(boot platform.BootEnvironment) ([]ProcessEnvironment, error) {
	env := []ProcessEnvironment{{Key: "PATH", Value: defaultHostPATH}}
	for _, key := range []string{"HOME", "XDG_RUNTIME_DIR"} {
		if val, ok := boot.Lookup(key); ok && val != "" && !strings.ContainsRune(val, 0) {
			env = append(env, ProcessEnvironment{Key: key, Value: val})
		}
	}
	for _, key := range []string{"DOCKER_HOST", "CONTAINER_HOST"} {
		val, ok := boot.Lookup(key)
		if !ok || val == "" {
			continue
		}
		if err := ValidateSocketURI(val); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		env = append(env, ProcessEnvironment{Key: key, Value: val})
	}
	return env, nil
}

type runFlagOptions struct {
	namePrefix  string
	labelPrefix string
	tmpfsPrefix string
	workdir     string
	env         []string
}

func defaultRunFlagOptions() runFlagOptions {
	return runFlagOptions{
		namePrefix:  containerNamePref,
		labelPrefix: containerLabelPref,
		tmpfsPrefix: tmpfsMountPrefix,
		workdir:     containerWorkdir,
		env:         []string{containerEnvPATH, containerEnvHOME},
	}
}

// runFlags returns the SEC-04 flags that precede the image in every run argv.
// Podman mounts writable tmpfs on /run, /var/tmp and /dev/shm under --read-only unless told not to.
func runFlags(spec attempt.AttemptSpec, backend attempt.BackendKind, swapLimit bool) []string {
	return runFlagsWith(spec, backend, swapLimit, defaultRunFlagOptions())
}

func runFlagsWith(
	spec attempt.AttemptSpec, backend attempt.BackendKind, swapLimit bool, options runFlagOptions,
) []string {
	args := []string{
		"run",
		"--entrypoint=",
		"--pull=never",
		"--rm=false",
		"--init",
		"--ipc=none",
		"--name", options.namePrefix + spec.AttemptID,
		"--label", options.labelPrefix + spec.AttemptID,
		"--user", attempt.AttemptContainerUser,
		"--read-only",
	}
	if backend == attempt.BackendPodman {
		args = append(args, podmanNoReadOnlyTmpfs)
	}
	args = append(args,
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges:true",
		"--network=none",
		"--pids-limit="+strconv.Itoa(spec.PIDsLimit),
		"--memory="+spec.MemoryLimit,
	)
	if swapLimit {
		args = append(args, "--memory-swap="+spec.MemoryLimit)
	}
	args = append(args,
		"--cpus="+spec.CPUsLimit,
		"--ulimit", "nofile="+spec.NofileLimit,
		"--tmpfs", options.tmpfsPrefix+spec.ScratchLimit,
		"--workdir", options.workdir,
	)
	for _, entry := range options.env {
		args = append(args, "--env", entry)
	}
	return args
}

// Attest probes the active OCI runtime and returns its security profile attestation.
func (a *Adapter) Attest(ctx context.Context, preferred attempt.BackendKind) (attempt.ProfileAttestation, error) {
	if preferred == "" {
		preferred = a.preferred
	}
	return a.attestHostProfile(ctx, preferred)
}

// VerifyRemoved confirms via inspect that the container for attemptID no longer exists.
func (a *Adapter) VerifyRemoved(ctx context.Context, attemptID string) (bool, error) {
	if err := attempt.ValidateUUIDv4(attemptID); err != nil {
		return false, err
	}
	backend, _, err := a.activeConfig()
	if err != nil {
		return false, err
	}
	return a.verifyContainerRemoved(ctx, backend, containerNamePref+attemptID)
}

func (a *Adapter) verifyContainerRemoved(
	ctx context.Context, backend attempt.BackendKind, name string,
) (bool, error) {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attempt.DefaultCleanupTimeout)
	defer cancel()
	req := ProcessRequest{
		Executable:     string(backend),
		Args:           []string{"inspect", name},
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	}
	raw, runErr := a.run(cleanCtx, req)
	if runErr != nil || isBackendLossStderr(raw.Stderr) {
		return false, attempt.ErrBackendUnqualified
	}
	if raw.ExitCode == 0 {
		return false, nil
	}
	if isContainerNotFound(raw.Stderr) {
		return true, nil
	}
	return false, errors.New("oci: inspect failed without not-found")
}

// HandOverStagingArgv returns the exact argv after the trusted Podman executable for staging hand-over.
func HandOverStagingArgv(chownPath, stagingDir string) ([]string, error) {
	if !cleanAbsPath(stagingDir) || !cleanAbsPath(chownPath) {
		return nil, ErrMountRefused
	}
	return []string{stagingUnshareArg, chownPath, stagingHandOverOwner, stagingDir}, nil
}

// ReclaimStagingArgv returns the exact argv after the trusted Podman executable for staging reclaim.
func ReclaimStagingArgv(chownPath, stagingDir string) ([]string, error) {
	if !cleanAbsPath(stagingDir) || !cleanAbsPath(chownPath) {
		return nil, ErrMountRefused
	}
	return []string{stagingUnshareArg, chownPath, "-R", "-h", "-P", stagingReclaimOwner, stagingDir}, nil
}

// HandOverWorkArgv returns the exact argv after the trusted Podman executable for work hand-over.
func HandOverWorkArgv(chownPath, workDir string) ([]string, error) {
	if !cleanAbsPath(workDir) || !cleanAbsPath(chownPath) {
		return nil, ErrMountRefused
	}
	return []string{
		stagingUnshareArg, chownPath, "-R", "-h", "-P", stagingHandOverOwner, workDir,
	}, nil
}

// ReclaimWorkArgv returns the exact argv after the trusted Podman executable for work reclaim.
func ReclaimWorkArgv(chownPath, workDir string) ([]string, error) {
	if !cleanAbsPath(workDir) || !cleanAbsPath(chownPath) {
		return nil, ErrMountRefused
	}
	return []string{stagingUnshareArg, chownPath, "-R", "-h", "-P", stagingReclaimOwner, workDir}, nil
}

// InspectStagingOwnershipArgv returns the read-only inspection argv after the trusted Podman executable.
// The answer is one short record for a tree of any size: "daemon" at the first entry below stagingDir that the
// namespace root owns, or "end" at stagingDir itself. With -depth, find visits stagingDir after all its entries.
func InspectStagingOwnershipArgv(findPath, stagingDir string) ([]string, error) {
	if !cleanAbsPath(stagingDir) || !cleanAbsPath(findPath) {
		return nil, ErrMountRefused
	}
	return []string{
		stagingUnshareArg, findPath, stagingDir, stagingFindXDev, stagingFindDepth,
		stagingFindSame, stagingDir, stagingFindPrintf, stagingEndRecord + stagingRecordEnd, stagingFindOr,
		stagingFindUID, stagingNamespaceRoot,
		stagingFindPrintf, stagingDaemonRecord + stagingRecordEnd, stagingFindQuit,
	}, nil
}

// ParseStagingOwnershipOutput parses the single inspection record. Any other text, also a cut or an empty one,
// is not a complete inspection.
func ParseStagingOwnershipOutput(stdout []byte, hostUID uint32) (attempt.StagingOwnershipReport, error) {
	switch string(stdout) {
	case stagingEndRecord + "\x00":
		return attempt.StagingOwnershipReport{HostUID: hostUID}, nil
	case stagingDaemonRecord + "\x00":
		return attempt.StagingOwnershipReport{HostUID: hostUID, DaemonOwned: true}, nil
	default:
		return attempt.StagingOwnershipReport{}, ErrStagingInspection
	}
}

func (a *Adapter) runStagingUnshare(
	ctx context.Context, argv func(chownPath string) ([]string, error),
) error {
	backend, _, err := a.activeConfig()
	if err != nil {
		return err
	}
	chownPath, ok := ResolveTrustedBinary(stagingHelperChown, DefaultTrustedDirs())
	if !ok {
		return errStagingHelperUnavailable
	}
	args, err := argv(chownPath)
	if err != nil {
		return err
	}
	cleanCtx, cancel := context.WithTimeout(ctx, attempt.DefaultCleanupTimeout)
	defer cancel()
	raw, runErr := a.run(cleanCtx, ProcessRequest{
		Executable:     string(backend),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	})
	if runErr != nil || raw.ExitCode != 0 {
		return errStagingUnshareFailed
	}
	return nil
}

// HandOverStaging gives the staging tree to the worker container UID through trusted Podman unshare.
func (a *Adapter) HandOverStaging(ctx context.Context, stagingDir string) error {
	return a.runStagingUnshare(ctx, func(chownPath string) ([]string, error) {
		return HandOverStagingArgv(chownPath, stagingDir)
	})
}

// ReclaimStaging returns the staging tree to the daemon user through trusted Podman unshare.
func (a *Adapter) ReclaimStaging(ctx context.Context, stagingDir string) error {
	return a.reclaimTree(ctx, stagingDir, ReclaimStagingArgv)
}

// HandOverWork gives the execute-step work tree to the worker container UID through trusted Podman unshare.
func (a *Adapter) HandOverWork(ctx context.Context, workDir string) error {
	return a.runStagingUnshare(ctx, func(chownPath string) ([]string, error) {
		return HandOverWorkArgv(chownPath, workDir)
	})
}

// ReclaimWork returns the execute-step work tree to the daemon user through trusted Podman unshare.
func (a *Adapter) ReclaimWork(ctx context.Context, workDir string) error {
	return a.reclaimTree(ctx, workDir, ReclaimWorkArgv)
}

// reclaimTree takes the tree back and closes its top directory again, because the worker can change that mode.
func (a *Adapter) reclaimTree(
	ctx context.Context, dir string, argv func(chownPath, dir string) ([]string, error),
) error {
	if err := a.runStagingUnshare(ctx, func(chownPath string) ([]string, error) {
		return argv(chownPath, dir)
	}); err != nil {
		return err
	}
	if err := os.Chmod(dir, stagingDirMode); err != nil {
		return errStagingUnshareFailed
	}
	return nil
}

// InspectStagingOwnership reads staging ownership through trusted Podman unshare without a host-side walk.
func (a *Adapter) InspectStagingOwnership(
	ctx context.Context, stagingDir string,
) (attempt.StagingOwnershipReport, error) {
	return a.inspectOwnership(ctx, stagingDir)
}

// InspectWorkOwnership reads execute-step work ownership through trusted Podman unshare.
func (a *Adapter) InspectWorkOwnership(
	ctx context.Context, workDir string,
) (attempt.StagingOwnershipReport, error) {
	return a.inspectOwnership(ctx, workDir)
}

func (a *Adapter) inspectOwnership(
	ctx context.Context, dir string,
) (attempt.StagingOwnershipReport, error) {
	backend, _, err := a.activeConfig()
	if err != nil {
		return attempt.StagingOwnershipReport{}, err
	}
	findPath, ok := ResolveTrustedBinary(stagingHelperFind, DefaultTrustedDirs())
	if !ok {
		return attempt.StagingOwnershipReport{}, ErrStagingInspection
	}
	args, err := InspectStagingOwnershipArgv(findPath, dir)
	if err != nil {
		return attempt.StagingOwnershipReport{}, err
	}
	cleanCtx, cancel := context.WithTimeout(ctx, attempt.DefaultCleanupTimeout)
	defer cancel()
	raw, runErr := a.run(cleanCtx, ProcessRequest{
		Executable:     string(backend),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	})
	if runErr != nil || raw.ExitCode != 0 || raw.StdoutCut {
		return attempt.StagingOwnershipReport{}, ErrStagingInspection
	}
	hostUID, uidErr := stagingHostUID()
	if uidErr != nil {
		return attempt.StagingOwnershipReport{}, uidErr
	}
	return ParseStagingOwnershipOutput([]byte(raw.Stdout), hostUID)
}

// ReclaimAttempt removes one stale attempt container with trusted Podman and verifies its removal.
func (a *Adapter) ReclaimAttempt(ctx context.Context, attemptID string) error {
	if err := attempt.ValidateUUIDv4(attemptID); err != nil {
		return err
	}
	backend, _, err := a.activeConfig()
	if err != nil {
		return err
	}
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attempt.DefaultCleanupTimeout)
	defer cancel()
	raw, runErr := a.run(cleanCtx, ProcessRequest{
		Executable:     string(backend),
		Args:           []string{"rm", "--force", "--ignore", containerNamePref + attemptID},
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	})
	if runErr != nil || raw.ExitCode != 0 {
		return errAttemptReclaimFailed
	}
	removed, verifyErr := a.VerifyRemoved(cleanCtx, attemptID)
	if verifyErr != nil || !removed {
		return errAttemptReclaimFailed
	}
	return nil
}

func stagingHostUID() (uint32, error) {
	euid := os.Geteuid()
	if euid < 0 || euid > math.MaxUint32 {
		return 0, ErrStagingInspection
	}
	return uint32(euid), nil
}

func (a *Adapter) activeConfig() (attempt.BackendKind, bool, error) {
	a.mu.RLock()
	backend := a.activeBackend
	swapLimit := a.swapLimit
	a.mu.RUnlock()
	if backend == "" {
		return "", false, attempt.ErrBackendUnqualified
	}
	return backend, swapLimit, nil
}

func (a *Adapter) finalizeAttempt(
	ctx context.Context, backend attempt.BackendKind, attemptID string, raw RawProcessOutput, runErr error,
) (attempt.AttemptOutcome, error) {
	if isImageNotPresent(raw.ExitCode, raw.Stderr) {
		_ = a.forceRemove(ctx, backend, attemptID)
		return attempt.AttemptOutcome{ExitCode: raw.ExitCode, CleanedUp: true}, attempt.ErrImageNotPresent
	}
	if isRunBackendLoss(raw.ExitCode, raw.Stderr) || (runErr != nil && !isContextErr(runErr)) {
		_ = a.forceRemove(ctx, backend, attemptID)
		return attempt.AttemptOutcome{}, attempt.ErrBackendUnqualified
	}
	outcome := mapProcessOutcome(raw, runErr)
	_ = a.forceRemove(ctx, backend, attemptID)
	removed, verifyErr := a.VerifyRemoved(ctx, attemptID)
	if errors.Is(verifyErr, attempt.ErrBackendUnqualified) {
		return attempt.AttemptOutcome{}, attempt.ErrBackendUnqualified
	}
	if verifyErr != nil || !removed {
		outcome.CleanedUp = false
		outcome.Quarantined = true
		outcome.Category = attempt.OutcomeQuarantined
		//nolint:nilerr // Unverified removal is reported via AttemptOutcome.Quarantined rather than transport error.
		return outcome, nil
	}
	outcome.CleanedUp = true
	outcome.Quarantined = false
	return outcome, runErr
}

func (a *Adapter) forceRemove(ctx context.Context, backend attempt.BackendKind, attemptID string) error {
	return a.forceRemoveContainer(ctx, backend, containerNamePref+attemptID)
}

func (a *Adapter) forceRemoveContainer(ctx context.Context, backend attempt.BackendKind, name string) error {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attempt.DefaultCleanupTimeout)
	defer cancel()
	req := ProcessRequest{
		Executable:     string(backend),
		Args:           []string{"rm", "-f", name},
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	}
	_, err := a.run(cleanCtx, req)
	return err
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func isContainerNotFound(stderr string) bool {
	lower := strings.ToLower(stderr)
	for _, marker := range []string{
		"no such object",
		"no such container",
		"no such image or container",
		"unable to find",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isImageNotPresent(exitCode int, stderr string) bool {
	if exitCode != ociCLIExitImageErr {
		return false
	}
	lower := strings.ToLower(stderr)
	for _, marker := range []string{
		"unable to find image",
		"image not known",
		"no such image",
		"manifest unknown",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isRunBackendLoss(exitCode int, stderr string) bool {
	if exitCode < ociCLIExitImageErr || exitCode > ociCLIExitMax {
		return false
	}
	return isBackendLossStderr(stderr)
}

func isBackendLossStderr(stderr string) bool {
	lower := strings.ToLower(stderr)
	for _, marker := range []string{
		"cannot connect to the docker daemon",
		"is the docker daemon running",
		"unable to connect to podman",
		"connection refused",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func mapProcessOutcome(raw RawProcessOutput, runErr error) attempt.AttemptOutcome {
	category := attempt.OutcomeOK
	switch {
	case errors.Is(runErr, context.DeadlineExceeded):
		category = attempt.OutcomeTimedOut
	case errors.Is(runErr, context.Canceled):
		category = attempt.OutcomeCanceled
	case raw.ExitCode != 0 || runErr != nil:
		category = attempt.OutcomeFailed
	}
	return attempt.AttemptOutcome{
		ExitCode: raw.ExitCode,
		Stdout:   raw.Stdout,
		Stderr:   raw.Stderr,
		Category: category,
	}
}
