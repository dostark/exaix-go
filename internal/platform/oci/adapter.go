package oci

import (
	"bytes"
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
	"github.com/dostark/exaix-go/internal/core/l1"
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

	stagingUnshareArg      = "unshare"
	stagingHandOverOwner   = "65532:65532"
	stagingReclaimOwner    = "0:0"
	stagingFindXDev        = "-xdev"
	stagingFindMinDepth    = "-mindepth"
	stagingFindDepthOne    = "1"
	stagingFindPrintf      = "-printf"
	stagingFindFormat      = "%U\\0%y\\0%P\\0"
	stagingHelperChown     = "chown"
	stagingHelperFind      = "find"
	stagingOutputFieldSize = 3
	stagingNamespaceRoot   = 0
)

// ReadyProcessRunner extends l1.ProcessRecorder with live ready-line scanning for check 7.
type ReadyProcessRunner interface {
	l1.ProcessRecorder
	RunUntilReady(
		ctx context.Context, req l1.ProcessRequest, readyLine string, onReady func(),
	) (l1.RawProcessOutput, error)
}

// Adapter translates attempt specs into strict Podman or Docker invocations through ReadyProcessRunner.
type Adapter struct {
	runner        ReadyProcessRunner
	preferred     attempt.BackendKind
	mu            sync.RWMutex
	activeBackend attempt.BackendKind
	activeProfile attempt.ProfileAttestation
	swapLimit     bool
	hostEnv       []l1.ProcessEnvironment
	logger        *slog.Logger
}

var _ attempt.Runtime = (*Adapter)(nil)

// NewAdapter constructs an OCI CLI adapter backed by runner.
func NewAdapter(runner ReadyProcessRunner, preferred attempt.BackendKind) (*Adapter, error) {
	if runner == nil {
		return nil, errors.New("oci: nil process runner")
	}
	return &Adapter{
		runner:    runner,
		preferred: preferred,
		hostEnv:   []l1.ProcessEnvironment{{Key: "PATH", Value: defaultHostPATH}},
		logger:    slog.New(slog.DiscardHandler),
	}, nil
}

// SetHostEnv replaces the allowlisted host OCI CLI environment used for subprocess invocations.
func (a *Adapter) SetHostEnv(env []l1.ProcessEnvironment) {
	a.mu.Lock()
	a.hostEnv = slices.Clone(env)
	a.mu.Unlock()
}

func (a *Adapter) hostEnvCopy() []l1.ProcessEnvironment {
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
func BuildHostCLIEnv(boot platform.BootEnvironment) ([]l1.ProcessEnvironment, error) {
	env := []l1.ProcessEnvironment{{Key: "PATH", Value: defaultHostPATH}}
	for _, key := range []string{"HOME", "XDG_RUNTIME_DIR"} {
		if val, ok := boot.Lookup(key); ok && val != "" && !strings.ContainsRune(val, 0) {
			env = append(env, l1.ProcessEnvironment{Key: key, Value: val})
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
		env = append(env, l1.ProcessEnvironment{Key: key, Value: val})
	}
	return env, nil
}

// BuildRunArgs validates spec and returns the strict SEC-04 argument vector for oci run on backend.
func BuildRunArgs(spec attempt.AttemptSpec, backend attempt.BackendKind, swapLimit bool) ([]string, error) {
	if err := attempt.ValidateAttemptSpec(spec); err != nil {
		return nil, err
	}
	args := runFlags(spec, backend, swapLimit)
	args = append(args, spec.ImageDigest)
	return append(args, spec.Command...), nil
}

// runFlags returns the SEC-04 flags that precede the image in every run argv.
// Podman mounts writable tmpfs on /run, /var/tmp and /dev/shm under --read-only unless told not to.
func runFlags(spec attempt.AttemptSpec, backend attempt.BackendKind, swapLimit bool) []string {
	args := []string{
		"run",
		"--entrypoint=",
		"--pull=never",
		"--rm=false",
		"--init",
		"--ipc=none",
		"--name", containerNamePref + spec.AttemptID,
		"--label", containerLabelPref + spec.AttemptID,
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
		"--tmpfs", tmpfsMountPrefix+spec.ScratchLimit,
		"--workdir", containerWorkdir,
		"--env", containerEnvPATH,
		"--env", containerEnvHOME,
	)
	return args
}

// Attest probes the active OCI runtime and returns its security profile attestation.
func (a *Adapter) Attest(ctx context.Context, preferred attempt.BackendKind) (attempt.ProfileAttestation, error) {
	if preferred == "" {
		preferred = a.preferred
	}
	return a.attestHostProfile(ctx, preferred)
}

// RunAttempt executes one isolated container attempt, removes it, and verifies removal.
func (a *Adapter) RunAttempt(ctx context.Context, spec attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
	backend, swapLimit, err := a.activeConfig()
	if err != nil {
		return attempt.AttemptOutcome{}, err
	}
	args, err := BuildRunArgs(spec, backend, swapLimit)
	if err != nil {
		return attempt.AttemptOutcome{}, err
	}
	req := l1.ProcessRequest{
		Executable:     string(backend),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: l1.MaxProcessOutputBytes,
		Timeout:        spec.Timeout,
	}
	raw, runErr := a.runner.Run(ctx, req)
	return a.finalizeAttempt(ctx, backend, spec.AttemptID, raw, runErr)
}

// RunCancelProbe starts a container, cancels upon readyLine, runs rm -f under WithoutCancel, and verifies removal.
func (a *Adapter) RunCancelProbe(
	ctx context.Context, spec attempt.AttemptSpec, readyLine string,
) (attempt.AttemptOutcome, error) {
	backend, swapLimit, err := a.activeConfig()
	if err != nil {
		return attempt.AttemptOutcome{}, err
	}
	args, err := BuildRunArgs(spec, backend, swapLimit)
	if err != nil {
		return attempt.AttemptOutcome{}, err
	}
	req := l1.ProcessRequest{
		Executable:     string(backend),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: l1.MaxProcessOutputBytes,
		Timeout:        spec.Timeout,
	}
	probeCtx, cancelProbe := context.WithCancel(ctx)
	defer cancelProbe()

	raw, runErr := a.runner.RunUntilReady(probeCtx, req, readyLine, cancelProbe)
	outcome, finErr := a.finalizeAttempt(ctx, backend, spec.AttemptID, raw, runErr)
	if errors.Is(finErr, context.Canceled) && ctx.Err() == nil {
		return outcome, nil
	}
	return outcome, finErr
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
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attempt.DefaultCleanupTimeout)
	defer cancel()
	req := l1.ProcessRequest{
		Executable:     string(backend),
		Args:           []string{"inspect", containerNamePref + attemptID},
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: l1.MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	}
	raw, runErr := a.runner.Run(cleanCtx, req)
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
func InspectStagingOwnershipArgv(findPath, stagingDir string) ([]string, error) {
	if !cleanAbsPath(stagingDir) || !cleanAbsPath(findPath) {
		return nil, ErrMountRefused
	}
	return []string{
		stagingUnshareArg, findPath, stagingDir,
		stagingFindXDev, stagingFindMinDepth, stagingFindDepthOne, stagingFindPrintf, stagingFindFormat,
	}, nil
}

// ParseStagingOwnershipOutput parses the fixed NUL-delimited find output into host-identity evidence.
func ParseStagingOwnershipOutput(stdout []byte, hostUID uint32) (attempt.StagingOwnershipReport, error) {
	report := attempt.StagingOwnershipReport{HostUID: hostUID}
	if len(stdout) == 0 {
		return report, nil
	}
	fields := bytes.Split(stdout, []byte{0})
	if len(fields) < 1 || len(fields[len(fields)-1]) != 0 || len(fields)%stagingOutputFieldSize != 1 {
		return attempt.StagingOwnershipReport{}, ErrStagingInspection
	}
	for i := 0; i+stagingOutputFieldSize-1 < len(fields)-1; i += stagingOutputFieldSize {
		uid, err := strconv.ParseUint(string(fields[i]), 10, 32)
		if err != nil || len(fields[i+1]) != 1 || len(fields[i+2]) == 0 {
			return attempt.StagingOwnershipReport{}, ErrStagingInspection
		}
		report.Entries++
		if uid == stagingNamespaceRoot {
			report.DaemonOwned++
		}
	}
	return report, nil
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
	raw, runErr := a.runner.Run(cleanCtx, l1.ProcessRequest{
		Executable:     string(backend),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: l1.MaxProcessOutputBytes,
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
	return a.runStagingUnshare(ctx, func(chownPath string) ([]string, error) {
		return ReclaimStagingArgv(chownPath, stagingDir)
	})
}

// HandOverWork gives the execute-step work tree to the worker container UID through trusted Podman unshare.
func (a *Adapter) HandOverWork(ctx context.Context, workDir string) error {
	return a.runStagingUnshare(ctx, func(chownPath string) ([]string, error) {
		return HandOverWorkArgv(chownPath, workDir)
	})
}

// ReclaimWork returns the execute-step work tree to the daemon user through trusted Podman unshare.
func (a *Adapter) ReclaimWork(ctx context.Context, workDir string) error {
	return a.runStagingUnshare(ctx, func(chownPath string) ([]string, error) {
		return ReclaimWorkArgv(chownPath, workDir)
	})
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
	raw, runErr := a.runner.Run(cleanCtx, l1.ProcessRequest{
		Executable:     string(backend),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: l1.MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	})
	if runErr != nil || raw.ExitCode != 0 {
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
	raw, runErr := a.runner.Run(cleanCtx, l1.ProcessRequest{
		Executable:     string(backend),
		Args:           []string{"rm", "--force", "--ignore", containerNamePref + attemptID},
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: l1.MaxProcessOutputBytes,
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
	ctx context.Context, backend attempt.BackendKind, attemptID string, raw l1.RawProcessOutput, runErr error,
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
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attempt.DefaultCleanupTimeout)
	defer cancel()
	req := l1.ProcessRequest{
		Executable:     string(backend),
		Args:           []string{"rm", "-f", containerNamePref + attemptID},
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: l1.MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	}
	_, err := a.runner.Run(cleanCtx, req)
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

func mapProcessOutcome(raw l1.RawProcessOutput, runErr error) attempt.AttemptOutcome {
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
