//go:build linux

package oci

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	commandContainerNamePrefix  = "exaix-command-"
	commandContainerLabelPrefix = "exaix.command_id="
	commandTmpfsMountPrefix     = "/tmp:rw,exec,nosuid,nodev,size="
	commandWorkDir              = "/work"
	commandWorkSubdirSeparator  = "/"

	minCommandTimeoutMS     = 1
	maxCommandTimeoutMS     = schemas.MaxRunCommandTimeoutMS
	minCommandStallMS       = 1000
	maxCommandStallMS       = 1800000
	maxCommandOutputBytes   = 16 << 20
	maxCommandArgvEntries   = 1024
	commandDecimalBase      = 10
	commandSizeKibi         = 1 << 10
	commandSizeMebi         = 1 << 20
	commandSizeGibi         = 1 << 30
	commandSizeSuffixLen    = 2
	commandSizeMaxDigits    = 6
	commandMountReasonSet   = "target_set"
	commandFieldCommandID   = "command_id"
	commandFieldExitCode    = "exit_code"
	commandFieldReason      = "reason"
	commandOutcomeOK        = "ok"
	commandOutcomeTimeout   = "timed_out"
	commandOutcomeStalled   = "stalled"
	commandOutcomeDiskLimit = "work_disk_limit"
	commandOutcomeCleanup   = "cleanup_failed"
	commandOutcomeFailed    = "failed"
)

// commandContainerEnv returns the fixed offline environment of a command container. The Go
// module cache points at the read-only /deps layout populated by host prefetch, while the
// build cache stays on the writable /tmp tmpfs.
func commandContainerEnv() []string {
	return []string{
		"HOME=/tmp",
		"TMPDIR=/tmp",
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOPATH=/deps/go",
		"GOMODCACHE=/deps/go/modcache",
		"GOCACHE=/tmp/go-build-cache",
		"GOTMPDIR=/tmp",
		"GOENV=off",
		"GOTOOLCHAIN=local",
		"GOWORK=off",
		"GOFLAGS=-mod=readonly",
		"GOVCS=*:off",
		"npm_config_offline=true",
		"npm_config_ignore_scripts=true",
		"PIP_NO_INDEX=1",
	}
}

// RunCommand probes a rootless Podman backend and runs one dedicated command container.
// The container mounts only the work tree and the read-only /deps cache.
func (a *Adapter) RunCommand(ctx context.Context, spec CommandRunSpec) (CommandRunResult, error) {
	attemptSpec, workdir, err := buildCommandAttemptSpec(spec)
	if err != nil {
		return CommandRunResult{}, err
	}
	if mountErr := a.validateCommandMounts(ctx, spec); mountErr != nil {
		return CommandRunResult{}, mountErr
	}
	workLimit, err := parseCommandSize(spec.Config.WorkDiskLimit)
	if err != nil {
		return CommandRunResult{}, err
	}
	profile, ok := a.probeBackend(ctx, attempt.BackendPodman)
	if !ok || !profile.Qualified || attempt.AdmitWorker(profile) != nil {
		return CommandRunResult{}, attempt.ErrUnsupportedProfile
	}
	args := buildCommandRunArgs(spec, attemptSpec, workdir, profile.SwapLimit)
	timeout, err := durationFromMilliseconds(spec.Config.TimeoutMS)
	if err != nil {
		return CommandRunResult{}, err
	}
	stallTimeout, err := durationFromMilliseconds(spec.Config.StallTimeoutMS)
	if err != nil {
		return CommandRunResult{}, err
	}
	logger := a.loggerSnapshot()
	logger.Info(EventRunCommandStarted, commandFieldCommandID, spec.CommandID)
	raw, runErr := a.run(ctx, ProcessRequest{
		Executable:     string(attempt.BackendPodman),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: spec.Config.MaxOutputBytes,
		ExcerptBytes:   CommandOutputExcerptBytes,
		Timeout:        timeout,
		StallTimeout:   stallTimeout,
	})
	result := CommandRunResult{
		ExitCode:  raw.ExitCode,
		Stdout:    raw.Stdout,
		Stderr:    raw.Stderr,
		Truncated: raw.StdoutCut || raw.StderrCut,
	}
	cleanupErr := a.cleanupCommandContainer(ctx, spec.CommandID)
	diskErr := a.enforceWorkDiskLimit(ctx, spec.WorkDir, workLimit)
	finalErr := errors.Join(runErr, cleanupErr, diskErr)
	logger.Info(EventRunCommandFinished,
		commandFieldCommandID, spec.CommandID,
		commandFieldExitCode, result.ExitCode,
		commandFieldReason, commandOutcomeReason(finalErr),
	)
	if finalErr != nil {
		return result, finalErr
	}
	return result, nil
}

func (a *Adapter) loggerSnapshot() *slog.Logger {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return a.logger
}

func commandOutcomeReason(err error) string {
	switch {
	case err == nil:
		return commandOutcomeOK
	case errors.Is(err, context.DeadlineExceeded):
		return commandOutcomeTimeout
	case errors.Is(err, ErrProcessStalled):
		return commandOutcomeStalled
	case errors.Is(err, ErrWorkDiskLimit):
		return commandOutcomeDiskLimit
	case errors.Is(err, ErrCommandCleanup):
		return commandOutcomeCleanup
	default:
		return commandOutcomeFailed
	}
}

func buildCommandAttemptSpec(spec CommandRunSpec) (attempt.AttemptSpec, string, error) {
	if err := attempt.ValidateUUIDv4(spec.CommandID); err != nil {
		return attempt.AttemptSpec{}, "", fmt.Errorf("%w: command id", ErrCommandRefused)
	}
	if len(spec.Command) == 0 || !validCommandArgv(spec.Command) {
		return attempt.AttemptSpec{}, "", fmt.Errorf("%w: command", ErrCommandRefused)
	}
	if err := attempt.ValidateImageDigest(spec.Config.Image); err != nil {
		return attempt.AttemptSpec{}, "", fmt.Errorf("%w: image", ErrCommandRefused)
	}
	if spec.Config.MaxOutputBytes <= 0 || spec.Config.MaxOutputBytes > maxCommandOutputBytes {
		return attempt.AttemptSpec{}, "", fmt.Errorf("%w: output limit", ErrCommandRefused)
	}
	if err := validateCommandTimeout(spec.Config.TimeoutMS, minCommandTimeoutMS, maxCommandTimeoutMS); err != nil {
		return attempt.AttemptSpec{}, "", err
	}
	if err := validateCommandTimeout(spec.Config.StallTimeoutMS, minCommandStallMS, maxCommandStallMS); err != nil {
		return attempt.AttemptSpec{}, "", err
	}
	workdir, err := commandWorkdir(spec.Cwd)
	if err != nil {
		return attempt.AttemptSpec{}, "", err
	}
	attemptSpec := attempt.AttemptSpec{
		AttemptID:    spec.CommandID,
		ImageDigest:  spec.Config.Image,
		Command:      append([]string(nil), spec.Command...),
		ScratchLimit: spec.Config.TmpfsLimit,
		PIDsLimit:    spec.Config.PIDsLimit,
		MemoryLimit:  spec.Config.MemoryLimit,
		CPUsLimit:    spec.Config.CPULimit,
		NofileLimit:  attempt.DefaultNofileLimit,
		Timeout:      attempt.DefaultAttemptTimeout,
	}
	if err := attempt.ValidateAttemptSpec(attemptSpec); err != nil {
		return attempt.AttemptSpec{}, "", fmt.Errorf("%w: limits", ErrCommandRefused)
	}
	return attemptSpec, workdir, nil
}

func validCommandArgv(argv []string) bool {
	if len(argv) > maxCommandArgvEntries {
		return false
	}
	for _, arg := range argv {
		if !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
			return false
		}
	}
	return argv[0] != ""
}

func validateCommandTimeout(value, minValue, maxValue int) error {
	if value < minValue || value > maxValue {
		return fmt.Errorf("%w: timeout", ErrCommandRefused)
	}
	return nil
}

func durationFromMilliseconds(value int) (time.Duration, error) {
	if value < minCommandTimeoutMS || value > maxCommandTimeoutMS {
		return 0, fmt.Errorf("%w: timeout", ErrCommandRefused)
	}
	return time.Duration(value) * time.Millisecond, nil
}

func commandWorkdir(cwd string) (string, error) {
	if cwd == "" {
		return commandWorkDir, nil
	}
	canonical, ok := l0.CanonicalWorkPath(cwd)
	if !ok {
		return "", fmt.Errorf("%w: cwd", ErrCommandRefused)
	}
	return commandWorkDir + commandWorkSubdirSeparator + canonical, nil
}

func (a *Adapter) validateCommandMounts(ctx context.Context, spec CommandRunSpec) error {
	return validateCommandMounts(spec, func(path string) (bool, error) {
		denied, err := inspectDeniedAncestor(path)
		if err == nil {
			return denied, nil
		}
		if !errors.Is(err, os.ErrPermission) {
			return false, err
		}
		return a.deniedTreeThroughNamespace(ctx, path)
	})
}

func validateCommandMounts(spec CommandRunSpec, tree deniedTreeCheck) error {
	if err := validateCommandWorkRoot(spec.WorkRoot, tree); err != nil {
		return err
	}
	if err := validateCommandWorkDir(spec.WorkRoot, spec.WorkDir, tree); err != nil {
		return err
	}
	return validateDepsSource(spec.DepsDir, spec.WorkDir, spec.DepsRoot, tree)
}

func validateCommandWorkRoot(root string, tree deniedTreeCheck) error {
	if !cleanAbsPath(root) || !resolvedPath(root) || root == string(filepath.Separator) ||
		deniedSource(root) || treeHasDenied(tree, root) || !kindMatches(root, mountKindDir) {
		return mountRefused(mountReasonUnsafePath)
	}
	return nil
}

func validateCommandWorkDir(root, workDir string, tree deniedTreeCheck) error {
	if !cleanAbsPath(workDir) || !resolvedPath(workDir) || workDir == string(filepath.Separator) ||
		(workDir != root && !insideRoot(root, workDir)) ||
		deniedSource(workDir) || treeHasDenied(tree, workDir) || !kindMatches(workDir, mountKindDir) {
		return mountRefused(mountReasonUnsafePath)
	}
	return nil
}

func deniedTreeArgv(findPath, dir string) ([]string, error) {
	if !cleanAbsPath(findPath) || !cleanAbsPath(dir) {
		return nil, ErrMountRefused
	}
	return []string{
		stagingUnshareArg, findPath, dir,
		"(", "-name", exaDirName, "-o", "-name", daemonSocketName, ")",
		"-print", "-quit",
	}, nil
}

func (a *Adapter) deniedTreeThroughNamespace(ctx context.Context, dir string) (bool, error) {
	findPath, ok := ResolveTrustedBinary(stagingHelperFind, DefaultTrustedDirs())
	if !ok {
		return false, errStagingHelperUnavailable
	}
	args, err := deniedTreeArgv(findPath, dir)
	if err != nil {
		return false, err
	}
	cleanCtx, cancel := context.WithTimeout(ctx, attempt.DefaultCleanupTimeout)
	defer cancel()
	raw, runErr := a.run(cleanCtx, ProcessRequest{
		Executable:     string(attempt.BackendPodman),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	})
	if runErr != nil || raw.ExitCode != 0 {
		return false, ErrStagingInspection
	}
	return strings.TrimSpace(raw.Stdout) != "", nil
}

func buildCommandRunArgs(
	spec CommandRunSpec, attemptSpec attempt.AttemptSpec, workdir string, swapLimit bool,
) []string {
	options := runFlagOptions{
		namePrefix:  commandContainerNamePrefix,
		labelPrefix: commandContainerLabelPrefix,
		tmpfsPrefix: commandTmpfsMountPrefix,
		workdir:     workdir,
		env:         commandContainerEnv(),
	}
	args := runFlagsWith(attemptSpec, attempt.BackendPodman, swapLimit, options)
	args = append(args,
		"--mount", commandWorkMount(spec),
		"--mount", commandDepsMount(spec.DepsDir),
		spec.Config.Image,
	)
	return append(args, spec.Command...)
}

func commandWorkMount(spec CommandRunSpec) string {
	flag := bindMountPrefix + spec.WorkDir + bindTargetField + attempt.ContainerWorkDir
	if spec.WorkReadOnly {
		flag += bindReadOnlyOption
	}
	return flag
}

func commandDepsMount(depsDir string) string {
	return bindMountPrefix + depsDir + bindTargetField + attempt.ContainerDepsDir + bindReadOnlyOption
}

func (a *Adapter) cleanupCommandContainer(ctx context.Context, commandID string) error {
	name := commandContainerNamePrefix + commandID
	if err := a.forceRemoveContainer(ctx, attempt.BackendPodman, name); err != nil {
		return fmt.Errorf("%w: remove", ErrCommandCleanup)
	}
	removed, err := a.verifyContainerRemoved(ctx, attempt.BackendPodman, name)
	if err != nil || !removed {
		return fmt.Errorf("%w: verify", ErrCommandCleanup)
	}
	return nil
}

var errWorkTreeUnreadable = errors.New("work_tree_unreadable")

func (a *Adapter) enforceWorkDiskLimit(ctx context.Context, workDir string, limitBytes int64) error {
	err := enforceWorkDiskLimit(ctx, workDir, limitBytes)
	if err == nil || !errors.Is(err, errWorkTreeUnreadable) {
		return err
	}
	return a.enforceWorkDiskLimitThroughNamespace(ctx, workDir, limitBytes)
}

func (a *Adapter) enforceWorkDiskLimitThroughNamespace(
	ctx context.Context, workDir string, limitBytes int64,
) error {
	findPath, ok := ResolveTrustedBinary(stagingHelperFind, DefaultTrustedDirs())
	if !ok {
		return ErrWorkDiskLimit
	}
	args, err := workDiskArgv(findPath, workDir)
	if err != nil {
		return ErrWorkDiskLimit
	}
	cleanCtx, cancel := context.WithTimeout(ctx, attempt.DefaultCleanupTimeout)
	defer cancel()
	raw, runErr := a.run(cleanCtx, ProcessRequest{
		Executable:     string(attempt.BackendPodman),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: MaxProcessOutputBytes,
		Timeout:        attempt.DefaultCleanupTimeout,
	})
	if runErr != nil || raw.ExitCode != 0 || raw.StdoutCut {
		return ErrWorkDiskLimit
	}
	return parseWorkDiskListing(raw.Stdout, limitBytes)
}

func workDiskArgv(findPath, workDir string) ([]string, error) {
	if !cleanAbsPath(findPath) || !cleanAbsPath(workDir) {
		return nil, ErrMountRefused
	}
	return []string{
		stagingUnshareArg, findPath, workDir, "-xdev", "-printf", `%y|%n|%s` + "\n",
	}, nil
}

func parseWorkDiskListing(output string, limitBytes int64) error {
	var total int64
	for line := range strings.SplitSeq(output, "\n") {
		size, err := parseWorkDiskLine(line)
		if err != nil {
			return err
		}
		total += size
		if total > limitBytes {
			return ErrWorkDiskLimit
		}
	}
	return nil
}

func parseWorkDiskLine(line string) (int64, error) {
	if line == "" {
		return 0, nil
	}
	kind, rest, ok := strings.Cut(line, "|")
	if !ok {
		return 0, platform.ErrUnsupportedTreeEntry
	}
	if kind == "d" {
		return 0, nil
	}
	if kind != "f" && kind != "l" {
		return 0, platform.ErrUnsupportedTreeEntry
	}
	linksText, sizeText, ok := strings.Cut(rest, "|")
	if !ok || linksText != "1" {
		return 0, platform.ErrUnsupportedTreeEntry
	}
	size, err := strconv.ParseInt(sizeText, commandDecimalBase, 64)
	if err != nil || size < 0 {
		return 0, ErrWorkDiskLimit
	}
	return size, nil
}

func enforceWorkDiskLimit(ctx context.Context, workDir string, limitBytes int64) error {
	walkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attempt.DefaultCleanupTimeout)
	defer cancel()
	root, err := os.OpenRoot(workDir)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return errWorkTreeUnreadable
		}
		return ErrWorkDiskLimit
	}
	defer func() { _ = root.Close() }()
	manifest, err := platform.WalkWorkTree(walkCtx, root, l0.GitObjectFormatSHA1)
	if err != nil {
		if errors.Is(err, platform.ErrTreeBytesExceeded) {
			return ErrWorkDiskLimit
		}
		return err
	}
	var total int64
	for _, entry := range manifest.Entries {
		total += entry.Size
		if total > limitBytes {
			return ErrWorkDiskLimit
		}
	}
	return nil
}

func parseCommandSize(raw string) (int64, error) {
	if len(raw) < commandSizeSuffixLen {
		return 0, fmt.Errorf("%w: work disk limit", ErrCommandRefused)
	}
	var multiplier int64
	switch raw[len(raw)-1] {
	case 'k':
		multiplier = commandSizeKibi
	case 'm':
		multiplier = commandSizeMebi
	case 'g':
		multiplier = commandSizeGibi
	default:
		return 0, fmt.Errorf("%w: work disk limit", ErrCommandRefused)
	}
	digits := raw[:len(raw)-1]
	if len(digits) > commandSizeMaxDigits || digits[0] == '0' {
		return 0, fmt.Errorf("%w: work disk limit", ErrCommandRefused)
	}
	var value int64
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, fmt.Errorf("%w: work disk limit", ErrCommandRefused)
		}
		value = value*commandDecimalBase + int64(digits[i]-'0')
	}
	return value * multiplier, nil
}
