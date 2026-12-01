package oci

import (
	"context"
	"errors"
	"fmt"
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
)

const (
	executablePermMask = 0o111
	writablePermMask   = 0o022
	defaultHostPATH    = "/usr/bin:/bin"
	containerNamePref  = "exaix-attempt-"
	containerLabelPref = "exaix.attempt_id="
	tmpfsMountPrefix   = "/tmp:rw,noexec,nosuid,nodev,size="
	containerWorkdir   = "/tmp"
	containerEnvPATH   = "PATH=/usr/bin:/bin"
	containerEnvHOME   = "HOME=/tmp"
	unixScheme         = "unix"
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
	swapLimit     bool
	hostEnv       []l1.ProcessEnvironment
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
func DefaultTrustedDirs() []string {
	return []string{"/usr/bin", "/usr/local/bin", "/bin", "/run/current-system/sw/bin"}
}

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

// ResolveTrustedBinary resolves an approved OCI binary inside trustedDirs and rejects symlink escapes.
func ResolveTrustedBinary(name string, trustedDirs []string) (string, bool) {
	if name != string(attempt.BackendPodman) && name != string(attempt.BackendDocker) {
		return "", false
	}
	resolvedRoots := resolveTrustedRoots(trustedDirs)
	for _, dir := range trustedDirs {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			continue
		}
		if !isSafeExecutable(resolved) {
			continue
		}
		if isUnderAnyRoot(resolved, resolvedRoots) {
			return resolved, true
		}
	}
	return "", false
}

func resolveTrustedRoots(dirs []string) []string {
	roots := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			roots = append(roots, filepath.Clean(resolved))
		}
		roots = append(roots, filepath.Clean(dir))
	}
	return roots
}

func isSafeExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	mode := info.Mode()
	return mode.IsRegular() && mode&executablePermMask != 0 && mode&writablePermMask == 0
}

func isUnderAnyRoot(target string, roots []string) bool {
	cleanTarget := filepath.Clean(target)
	for _, root := range roots {
		rel, err := filepath.Rel(root, cleanTarget)
		if err == nil && rel != "." && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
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

// BuildRunArgs validates spec and returns the strict SEC-04 argument vector for oci run.
func BuildRunArgs(spec attempt.AttemptSpec, swapLimit bool) ([]string, error) {
	if err := attempt.ValidateAttemptSpec(spec); err != nil {
		return nil, err
	}
	args := []string{
		"run",
		"--pull=never",
		"--rm=false",
		"--init",
		"--ipc=none",
		"--name", containerNamePref + spec.AttemptID,
		"--label", containerLabelPref + spec.AttemptID,
		"--user", attempt.AttemptContainerUser,
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges:true",
		"--network=none",
		"--pids-limit=" + strconv.Itoa(spec.PIDsLimit),
		"--memory=" + spec.MemoryLimit,
	}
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
		spec.ImageDigest,
	)
	args = append(args, spec.Command...)
	return args, nil
}

// Attest probes the active OCI runtime and returns its security profile attestation.
func (a *Adapter) Attest(ctx context.Context, preferred attempt.BackendKind) (attempt.ProfileAttestation, error) {
	return a.attestHostProfile(ctx, preferred)
}

// RunAttempt executes one isolated container attempt through ReadyProcessRunner.
func (a *Adapter) RunAttempt(ctx context.Context, spec attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
	a.mu.RLock()
	backend := a.activeBackend
	swapLimit := a.swapLimit
	a.mu.RUnlock()
	if backend == "" {
		return attempt.AttemptOutcome{}, errors.New(attempt.ReasonUnqualifiedBackend)
	}
	args, err := BuildRunArgs(spec, swapLimit)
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
	outcome := mapProcessOutcome(raw, runErr)
	return outcome, runErr
}

// RunCancelProbe is implemented in Step 5 with ready-line cancellation and verified cleanup.
func (a *Adapter) RunCancelProbe(
	_ context.Context, _ attempt.AttemptSpec, _ string,
) (attempt.AttemptOutcome, error) {
	return attempt.AttemptOutcome{}, errors.New("oci: RunCancelProbe not implemented")
}

// VerifyRemoved is implemented in Step 5 to verify container removal via inspect.
func (a *Adapter) VerifyRemoved(_ context.Context, _ string) (bool, error) {
	return false, errors.New("oci: VerifyRemoved not implemented")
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
