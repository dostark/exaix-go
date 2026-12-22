package oci

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
)

// RecordMountRefused names the log record of a refused worker mount set.
const RecordMountRefused = "oci.mount.refused"

const (
	bindMountPrefix    = "type=bind,source="
	bindTargetField    = ",target="
	bindReadOnlyOption = ",readonly"
	exaDirName         = ".exa"
	daemonSocketName   = "daemon.sock"
	unsafeSourceChars  = ",\n\r\x00"
	fieldAttemptID     = "attempt_id"
	fieldReason        = "reason"

	mountReasonTargetSet   = "target_set"
	mountReasonUnsafePath  = "unsafe_path"
	mountReasonDenied      = "denied_source"
	mountReasonOutsideRoot = "outside_attempt_root"
	mountReasonExecutable  = "executable_mismatch"
	mountReasonKind        = "source_kind"
	mountReasonEnvFile     = "env_file"
)

// ErrMountRefused reports a worker mount set outside the Sandboxed boundary. Its text carries a reason, never a path.
var ErrMountRefused = errors.New("mount_refused")

type mountKind int

const (
	mountKindDir mountKind = iota
	mountKindSocket
	mountKindRegular
)

type sandboxedTarget struct {
	target   string
	readOnly bool
	kind     mountKind
}

func sandboxedTargets(task string) []sandboxedTarget {
	targets := []sandboxedTarget{
		{target: attempt.ContainerAssetsDir, readOnly: true, kind: mountKindDir},
		{target: attempt.ContainerStagingDir, kind: mountKindDir},
		{target: attempt.ContainerWorkerSocket, kind: mountKindSocket},
		{target: attempt.ContainerExecutable, readOnly: true, kind: mountKindRegular},
	}
	if task == attempt.AttemptTaskExecuteStep {
		targets = append(targets, sandboxedTarget{
			target: attempt.ContainerWorkDir, kind: mountKindDir,
		})
	}
	return targets
}

func mountRefused(reason string) error {
	return fmt.Errorf("%w: %s", ErrMountRefused, reason)
}

// orderedMounts checks the exact Sandboxed target set and flags and returns the mounts in target order.
func orderedMounts(task string, mounts []attempt.MountSpec) ([]attempt.MountSpec, error) {
	targets := sandboxedTargets(task)
	if len(mounts) != len(targets) {
		return nil, mountRefused(mountReasonTargetSet)
	}
	ordered := make([]attempt.MountSpec, len(targets))
	seen := make([]bool, len(targets))
	for _, m := range mounts {
		i := slices.IndexFunc(targets, func(t sandboxedTarget) bool { return t.target == m.Target })
		if i < 0 || seen[i] || m.ReadOnly != targets[i].readOnly {
			return nil, mountRefused(mountReasonTargetSet)
		}
		if !cleanAbsPath(m.Source) {
			return nil, mountRefused(mountReasonUnsafePath)
		}
		seen[i] = true
		ordered[i] = m
	}
	return ordered, nil
}

func cleanAbsPath(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.ContainsAny(p, unsafeSourceChars)
}

// resolvedPath reports whether p is clean, absolute and free of links in every component.
func resolvedPath(p string) bool {
	if !cleanAbsPath(p) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(p)
	return err == nil && resolved == p
}

func deniedSource(p string) bool {
	segments := strings.Split(p, string(filepath.Separator))
	return filepath.Base(p) == daemonSocketName || slices.Contains(segments, exaDirName)
}

func insideRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && filepath.IsLocal(rel) && rel != "."
}

func kindMatches(p string, kind mountKind) bool {
	info, err := os.Lstat(p)
	if err != nil {
		return false
	}
	switch kind {
	case mountKindDir:
		return info.IsDir()
	case mountKindSocket:
		return info.Mode()&fs.ModeType == fs.ModeSocket
	case mountKindRegular:
		return info.Mode().IsRegular()
	default:
		return false
	}
}

// ValidateSeccompProfile checks the carrier is the clean regular seccomp profile inside the attempt root.
func ValidateSeccompProfile(attemptRoot, seccompProfile string) error {
	if !cleanAbsPath(attemptRoot) || !resolvedPath(attemptRoot) ||
		!cleanAbsPath(seccompProfile) || !resolvedPath(seccompProfile) ||
		!insideRoot(attemptRoot, seccompProfile) ||
		filepath.Base(seccompProfile) != platform.SeccompProfileName ||
		!kindMatches(seccompProfile, mountKindRegular) {
		return mountRefused(mountReasonUnsafePath)
	}
	return nil
}

// WorkerSeccompFlag returns the exact seccomp flag from the WorkerRunSpec carrier.
func WorkerSeccompFlag(spec attempt.WorkerRunSpec) (string, error) {
	if !cleanAbsPath(spec.SeccompProfile) {
		return "", mountRefused(mountReasonUnsafePath)
	}
	return "--security-opt=seccomp=" + spec.SeccompProfile, nil
}

// ValidateMounts checks every worker mount source against the attempt root and the resolved daemon executable.
// No source may pass through a link, sit in .exa, or be daemon.sock.
func ValidateMounts(
	attemptRoot string, mounts []attempt.MountSpec, executable, seccompProfile, task string,
) error {
	ordered, err := orderedMounts(task, mounts)
	if err != nil {
		return err
	}
	if !resolvedPath(attemptRoot) || !resolvedPath(executable) {
		return mountRefused(mountReasonUnsafePath)
	}
	if err := ValidateSeccompProfile(attemptRoot, seccompProfile); err != nil {
		return err
	}
	for i, target := range sandboxedTargets(task) {
		source := ordered[i].Source
		switch {
		case !resolvedPath(source):
			return mountRefused(mountReasonUnsafePath)
		case deniedSource(source):
			return mountRefused(mountReasonDenied)
		case target.target == attempt.ContainerExecutable && source != executable:
			return mountRefused(mountReasonExecutable)
		case target.target != attempt.ContainerExecutable && !insideRoot(attemptRoot, source):
			return mountRefused(mountReasonOutsideRoot)
		case !kindMatches(source, target.kind):
			return mountRefused(mountReasonKind)
		}
	}
	return nil
}

// BuildWorkerRunArgs returns the SEC-04 argv of one Sandboxed worker with an env file and the bind mounts.
// Workers run only on rootless Podman, so the argv always carries the Podman flags.
// The token stays in the env file and never reaches argv.
func BuildWorkerRunArgs(spec attempt.WorkerRunSpec, swapLimit bool) ([]string, error) {
	if _, err := attempt.ParseWorkerMode(string(spec.Mode)); err != nil {
		return nil, err
	}
	if err := attempt.ValidateAttemptSpec(spec.AttemptSpec); err != nil {
		return nil, err
	}
	ordered, err := orderedMounts(spec.Task, spec.Mounts)
	if err != nil {
		return nil, err
	}
	if !cleanAbsPath(spec.EnvFile) {
		return nil, mountRefused(mountReasonEnvFile)
	}
	seccompFlag, err := WorkerSeccompFlag(spec)
	if err != nil {
		return nil, err
	}
	args := runFlags(spec.AttemptSpec, attempt.BackendPodman, swapLimit)
	args = append(args, seccompFlag)
	args = append(args, "--env-file", spec.EnvFile)
	for _, m := range ordered {
		flag := bindMountPrefix + m.Source + bindTargetField + m.Target
		if m.ReadOnly {
			flag += bindReadOnlyOption
		}
		args = append(args, "--mount", flag)
	}
	args = append(args, spec.ImageDigest)
	return append(args, spec.Command...), nil
}

// SetLogger sets the logger for worker refusal records. A nil logger discards them.
func (a *Adapter) SetLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	a.mu.Lock()
	a.logger = logger
	a.mu.Unlock()
}

// RunWorker admits the attested profile, validates the mounts and env file, then runs one worker container.
// It stops, removes and verifies the container like RunAttempt.
func (a *Adapter) RunWorker(ctx context.Context, spec attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
	a.mu.RLock()
	profile, logger := a.activeProfile, a.logger
	a.mu.RUnlock()
	if err := attempt.AdmitWorker(profile); err != nil {
		return attempt.AttemptOutcome{}, err
	}
	backend, swapLimit, err := a.activeConfig()
	if err != nil {
		return attempt.AttemptOutcome{}, err
	}
	if err = validateWorkerFiles(spec); err != nil {
		logger.Warn(RecordMountRefused, fieldAttemptID, spec.AttemptID, fieldReason, err.Error())
		return attempt.AttemptOutcome{}, err
	}
	args, err := BuildWorkerRunArgs(spec, swapLimit)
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

// validateWorkerFiles takes the attempt root from the env file and the executable from os.Executable.
func validateWorkerFiles(spec attempt.WorkerRunSpec) error {
	if !resolvedPath(spec.EnvFile) || !kindMatches(spec.EnvFile, mountKindRegular) {
		return mountRefused(mountReasonEnvFile)
	}
	executable, err := os.Executable()
	if err != nil {
		return mountRefused(mountReasonExecutable)
	}
	if executable, err = filepath.EvalSymlinks(executable); err != nil {
		return mountRefused(mountReasonExecutable)
	}
	return ValidateMounts(filepath.Dir(spec.EnvFile), spec.Mounts, executable, spec.SeccompProfile, spec.Task)
}
