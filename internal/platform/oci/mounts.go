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

	maxDeniedAncestorEntries = 1 << 16
	maxDeniedAncestorDepth   = 32

	mountReasonTargetSet   = "target_set"
	mountReasonUnsafePath  = "unsafe_path"
	mountReasonDenied      = "denied_source"
	mountReasonOutsideRoot = "outside_attempt_root"
	mountReasonExecutable  = "executable_mismatch"
	mountReasonKind        = "source_kind"
	mountReasonEnvFile     = "env_file"
	mountReasonOverlap     = "source_overlap"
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

// orderedMounts checks the exact Sandboxed target set, optional read-only /deps and flags.
// It returns the mounts in target order, with /deps last.
func orderedMounts(task string, mounts []attempt.MountSpec) ([]attempt.MountSpec, error) {
	targets := sandboxedTargets(task)
	ordered := make([]attempt.MountSpec, len(targets))
	seen := make([]bool, len(targets))
	var deps *attempt.MountSpec
	for _, m := range mounts {
		if m.Target == attempt.ContainerDepsDir {
			next, err := acceptDepsMount(deps, m)
			if err != nil {
				return nil, err
			}
			deps = next
			continue
		}
		if err := placeSandboxedMount(targets, seen, ordered, m); err != nil {
			return nil, err
		}
	}
	for _, found := range seen {
		if !found {
			return nil, mountRefused(mountReasonTargetSet)
		}
	}
	if deps == nil {
		return ordered, nil
	}
	result := make([]attempt.MountSpec, 0, len(ordered)+1)
	result = append(result, ordered...)
	return append(result, *deps), nil
}

func acceptDepsMount(current *attempt.MountSpec, m attempt.MountSpec) (*attempt.MountSpec, error) {
	if current != nil || !m.ReadOnly {
		return nil, mountRefused(mountReasonTargetSet)
	}
	if !cleanAbsPath(m.Source) {
		return nil, mountRefused(mountReasonUnsafePath)
	}
	copied := m
	return &copied, nil
}

func placeSandboxedMount(
	targets []sandboxedTarget, seen []bool, ordered []attempt.MountSpec, m attempt.MountSpec,
) error {
	i := slices.IndexFunc(targets, func(t sandboxedTarget) bool { return t.target == m.Target })
	if i < 0 || seen[i] || m.ReadOnly != targets[i].readOnly {
		return mountRefused(mountReasonTargetSet)
	}
	if !cleanAbsPath(m.Source) {
		return mountRefused(mountReasonUnsafePath)
	}
	seen[i] = true
	ordered[i] = m
	return nil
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
	attemptRoot string, mounts []attempt.MountSpec, executable, seccompProfile, task, depsRoot string,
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
	for _, mounted := range ordered {
		if err := validateMountedSource(attemptRoot, executable, depsRoot, task, ordered, mounted); err != nil {
			return err
		}
	}
	return nil
}

func validateMountedSource(
	attemptRoot, executable, depsRoot, task string, ordered []attempt.MountSpec, mounted attempt.MountSpec,
) error {
	source := mounted.Source
	if !resolvedPath(source) {
		return mountRefused(mountReasonUnsafePath)
	}
	if deniedSource(source) {
		return mountRefused(mountReasonDenied)
	}
	if mounted.Target == attempt.ContainerExecutable {
		if source != executable {
			return mountRefused(mountReasonExecutable)
		}
		if !kindMatches(source, mountKindForTarget(task, mounted.Target)) {
			return mountRefused(mountReasonKind)
		}
		return nil
	}
	if mounted.Target == attempt.ContainerDepsDir {
		if err := validateDepsSource(source, attemptRoot, depsRoot, deniedAncestorFailClosed); err != nil {
			return err
		}
		if depsOverlapsMounts(source, ordered, mounted.Target) {
			return mountRefused(mountReasonOverlap)
		}
		return nil
	}
	if !insideRoot(attemptRoot, source) {
		return mountRefused(mountReasonOutsideRoot)
	}
	if !kindMatches(source, mountKindForTarget(task, mounted.Target)) {
		return mountRefused(mountReasonKind)
	}
	return nil
}

type deniedTreeCheck func(path string) (bool, error)

func deniedAncestorFailClosed(path string) (bool, error) { return deniedAncestor(path), nil }

func treeHasDenied(tree deniedTreeCheck, path string) bool {
	denied, err := tree(path)
	return denied || err != nil
}

func validateDepsSource(
	source, protectedRoot, allowedDepsRoot string, tree deniedTreeCheck,
) error {
	if !cleanAbsPath(source) || !resolvedPath(source) || source == string(filepath.Separator) ||
		source == attempt.ContainerStagingDir || source == attempt.ContainerDepsDir ||
		!kindMatches(source, mountKindDir) {
		return mountRefused(mountReasonUnsafePath)
	}
	if deniedSource(source) || treeHasDenied(tree, source) {
		return mountRefused(mountReasonDenied)
	}
	if err := validateAllowedDepsRoot(source, allowedDepsRoot, tree); err != nil {
		return err
	}
	return validateDepsOutsideRoot(source, protectedRoot)
}

func validateDepsOutsideRoot(source, protectedRoot string) error {
	if protectedRoot == "" {
		return nil
	}
	if !cleanAbsPath(protectedRoot) || !resolvedPath(protectedRoot) {
		return mountRefused(mountReasonUnsafePath)
	}
	if source == protectedRoot || insideRoot(protectedRoot, source) || insideRoot(source, protectedRoot) {
		return mountRefused(mountReasonOutsideRoot)
	}
	return nil
}

func validateAllowedDepsRoot(source, allowedDepsRoot string, tree deniedTreeCheck) error {
	if allowedDepsRoot == "" || !cleanAbsPath(allowedDepsRoot) || !resolvedPath(allowedDepsRoot) ||
		allowedDepsRoot == string(filepath.Separator) || !kindMatches(allowedDepsRoot, mountKindDir) ||
		deniedSource(allowedDepsRoot) || treeHasDenied(tree, allowedDepsRoot) {
		return mountRefused(mountReasonOutsideRoot)
	}
	if source != allowedDepsRoot && !insideRoot(allowedDepsRoot, source) {
		return mountRefused(mountReasonOutsideRoot)
	}
	return nil
}

type deniedAncestorWalk struct {
	remaining int
	visited   map[string]struct{}
}

func deniedAncestor(p string) bool {
	denied, err := inspectDeniedAncestor(p)
	return denied || err != nil
}

// inspectDeniedAncestor reports whether the tree below p contains a denied name and returns an access
// error when the caller cannot read p. A caller with a namespace helper can use that error to inspect
// a tree that the container UID owns.
func inspectDeniedAncestor(p string) (bool, error) {
	if p == string(filepath.Separator) {
		return true, nil
	}
	walk := deniedAncestorWalk{
		remaining: maxDeniedAncestorEntries,
		visited:   make(map[string]struct{}),
	}
	return walk.containsDenied(p, 0)
}

func (w *deniedAncestorWalk) containsDenied(dir string, depth int) (bool, error) {
	if depth > maxDeniedAncestorDepth {
		return true, nil
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, err
	}
	if !w.enter(resolved) {
		return false, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if !w.claimEntry() || deniedAncestorName(entry.Name()) {
			return true, nil
		}
		denied, childErr := w.childContainsDenied(dir, entry, depth)
		if childErr != nil || denied {
			return denied, childErr
		}
	}
	return false, nil
}

func (w *deniedAncestorWalk) enter(resolved string) bool {
	if _, seen := w.visited[resolved]; seen {
		return false
	}
	w.visited[resolved] = struct{}{}
	return true
}

func (w *deniedAncestorWalk) claimEntry() bool {
	if w.remaining <= 0 {
		return false
	}
	w.remaining--
	return true
}

func (w *deniedAncestorWalk) childContainsDenied(
	dir string, entry fs.DirEntry, depth int,
) (bool, error) {
	child := filepath.Join(dir, entry.Name())
	if entry.Type()&fs.ModeSymlink != 0 {
		return w.symlinkContainsDenied(child, depth)
	}
	if !entry.IsDir() {
		return false, nil
	}
	return w.containsDenied(child, depth+1)
}

func (w *deniedAncestorWalk) symlinkContainsDenied(path string, depth int) (bool, error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false, nil //nolint:nilerr // A dangling symlink cannot reach a denied target.
	}
	if deniedAncestorName(filepath.Base(target)) {
		return true, nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, nil
	}
	return w.containsDenied(target, depth+1)
}

func deniedAncestorName(name string) bool {
	return name == exaDirName || name == daemonSocketName
}

func depsOverlapsMounts(source string, mounts []attempt.MountSpec, depsTarget string) bool {
	for _, mounted := range mounts {
		if mounted.Target == depsTarget {
			continue
		}
		if source == mounted.Source || insideRoot(mounted.Source, source) || insideRoot(source, mounted.Source) {
			return true
		}
	}
	return false
}

func mountKindForTarget(task, target string) mountKind {
	for _, candidate := range sandboxedTargets(task) {
		if candidate.target == target {
			return candidate.kind
		}
	}
	return mountKindDir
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
// It stops, removes and verifies the container.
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
	req := ProcessRequest{
		Executable:     string(backend),
		Args:           args,
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: MaxProcessOutputBytes,
		Timeout:        spec.Timeout,
	}
	raw, runErr := a.run(ctx, req)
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
	return ValidateMounts(
		filepath.Dir(spec.EnvFile), spec.Mounts, executable, spec.SeccompProfile, spec.Task, spec.DepsRoot,
	)
}
