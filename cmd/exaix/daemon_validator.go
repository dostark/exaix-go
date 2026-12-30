package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	validationTempPrefix = "exaix-validation-"
	validationWorkDir    = "work"
	validationDepsDir    = "deps"
	validationRootMode   = 0o700
	validationDirMode    = 0o700
	validationFileMode   = 0o600
	validationExecMode   = 0o700
	runDepsDirMode       = 0o700
	depsDeniedExa        = ".exa"
	depsDeniedSocket     = "daemon.sock"
)

var errValidationDepsRoot = errors.New("validation_deps_root_invalid")

// daemonValidationTrees prepares fresh validation trees for Pass-1 validation.
type daemonValidationTrees struct {
	depsRoot string
	runtime  daemon.ValidationTreeRuntime
}

// PrepareValidationTree creates a fresh host validation tree with owner-only permissions.
// It mounts the retained run dependency cache when one exists and never deletes that cache.
func (f daemonValidationTrees) PrepareValidationTree(
	ctx context.Context, _ string, runID leaf.RunID,
) (daemon.ValidationTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	externalDeps := ""
	if f.depsRoot != "" {
		deps, err := ensureRunDepsDir(f.depsRoot, runID)
		if err != nil {
			return nil, err
		}
		externalDeps = deps
	}
	dir, err := os.MkdirTemp("", validationTempPrefix)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	// Use the resolved directory in place. Removing the created path would delete the live tree.
	dir = resolved
	if err = os.Chmod(dir, validationRootMode); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	work := filepath.Join(dir, validationWorkDir)
	deps := externalDeps
	if err = makeValidationDir(work); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if deps == "" {
		deps = filepath.Join(dir, validationDepsDir)
		if err = makeValidationDir(deps); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return &daemonValidationTree{
		dir: dir, work: work, deps: deps, root: root,
		externalDeps: externalDeps != "", runtime: f.runtime,
	}, nil
}

func makeValidationDir(path string) error {
	if err := os.Mkdir(path, validationDirMode); err != nil {
		return err
	}
	return os.Chmod(path, validationDirMode)
}

// ensureRunDepsRoot creates and validates the configured directory that holds retained per-run dependency caches.
func ensureRunDepsRoot(root string, paths schemas.PathsConfig) (string, error) {
	configured := paths.Deps
	if root == "" || configured == "" {
		return "", nil
	}
	if !validRunDepsConfigPath(paths) {
		return "", errValidationDepsRoot
	}
	resolved, _, err := platform.EnsureLocalDir(root, configured)
	if err != nil {
		return "", errValidationDepsRoot
	}
	if err := validateValidationDepsRoot(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

// validRunDepsConfigPath reports whether paths.Deps is a clean local path outside denied names and paths.Runtime.
func validRunDepsConfigPath(paths schemas.PathsConfig) bool {
	configured := paths.Deps
	if configured == "" || filepath.IsAbs(configured) || filepath.Clean(configured) != configured ||
		strings.ContainsAny(configured, "\\:\x00") {
		return false
	}
	for part := range strings.SplitSeq(configured, "/") {
		if part == "" || part == "." || part == ".." ||
			part == depsDeniedExa || part == depsDeniedSocket {
			return false
		}
	}
	return !runDepsOverlapsRuntime(configured, paths.Runtime)
}

// runDepsOverlapsRuntime reports whether deps equals, lies inside or contains runtime.
func runDepsOverlapsRuntime(deps, runtime string) bool {
	cleanDeps, cleanRuntime := pathpkg.Clean(deps), pathpkg.Clean(runtime)
	if cleanDeps == "." {
		return true
	}
	return cleanDeps == cleanRuntime ||
		strings.HasPrefix(cleanDeps, cleanRuntime+"/") ||
		strings.HasPrefix(cleanRuntime, cleanDeps+"/")
}

// ensureRunDepsDir returns one run-scoped owner-only dependency cache directory.
func ensureRunDepsDir(depsRoot string, runID leaf.RunID) (string, error) {
	if _, parseErr := leaf.ParseRunID(string(runID)); parseErr != nil {
		return "", errValidationDepsRoot
	}
	if rootErr := validateValidationDepsRoot(depsRoot); rootErr != nil {
		return "", rootErr
	}
	root, openErr := os.OpenRoot(depsRoot)
	if openErr != nil {
		return "", errValidationDepsRoot
	}
	defer func() { _ = root.Close() }()
	name := string(runID)
	if entryErr := ensureDepsRunEntry(root, name); entryErr != nil {
		return "", entryErr
	}
	info, statErr := root.Lstat(name)
	if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errValidationDepsRoot
	}
	if chmodErr := root.Chmod(name, runDepsDirMode); chmodErr != nil {
		return "", errValidationDepsRoot
	}
	dir := filepath.Join(depsRoot, name)
	resolvedDir, evalErr := filepath.EvalSymlinks(dir)
	if evalErr != nil || resolvedDir != dir {
		return "", errValidationDepsRoot
	}
	return dir, nil
}

func validateValidationDepsRoot(depsRoot string) error {
	if depsRoot == "" || !filepath.IsAbs(depsRoot) || filepath.Clean(depsRoot) != depsRoot ||
		strings.ContainsRune(depsRoot, 0) || deniedDepsPathSegment(depsRoot) {
		return errValidationDepsRoot
	}
	resolvedRoot, err := filepath.EvalSymlinks(depsRoot)
	if err != nil || resolvedRoot != depsRoot {
		return errValidationDepsRoot
	}
	info, err := os.Lstat(depsRoot)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errValidationDepsRoot
	}
	return nil
}

// deniedDepsPathSegment reports whether path contains a denied .exa or daemon.sock segment.
func deniedDepsPathSegment(depsPath string) bool {
	for part := range strings.SplitSeq(filepath.ToSlash(depsPath), "/") {
		if part == depsDeniedExa || part == depsDeniedSocket {
			return true
		}
	}
	return false
}

func ensureDepsRunEntry(root *os.Root, name string) error {
	if _, statErr := root.Lstat(name); !errors.Is(statErr, fs.ErrNotExist) {
		return nil
	}
	if mkErr := root.Mkdir(name, runDepsDirMode); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
		return errValidationDepsRoot
	}
	return nil
}

// daemonValidationTree owns one temporary validation tree.
type daemonValidationTree struct {
	dir          string
	work         string
	deps         string
	root         *os.Root
	externalDeps bool
	runtime      daemon.ValidationTreeRuntime
	workOwned    bool
	depsOwned    bool
}

func (t *daemonValidationTree) WorkRoot() string { return t.work }
func (t *daemonValidationTree) WorkDir() string  { return t.work }
func (t *daemonValidationTree) DepsRoot() string { return t.deps }
func (t *daemonValidationTree) DepsDir() string  { return t.deps }

func (t *daemonValidationTree) CandidateSink() broker.BaseTreeSink {
	return validationTreeSink{root: t.root}
}

func (t *daemonValidationTree) BaseSink() broker.BaseTreeSink {
	return validationTreeSink{root: t.root, overwrite: true}
}

// HandOver gives the validation tree and external dependency cache to the container UID.
func (t *daemonValidationTree) HandOver(ctx context.Context) error {
	if t == nil || t.runtime == nil {
		return errValidationDepsRoot
	}
	t.workOwned = true
	if err := t.runtime.HandOverWork(ctx, t.work); err != nil {
		if rollbackErr := t.Reclaim(ctx); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		return err
	}
	if t.externalDeps {
		t.depsOwned = true
		if err := t.runtime.HandOverWork(ctx, t.deps); err != nil {
			if rollbackErr := t.Reclaim(ctx); rollbackErr != nil {
				return errors.Join(err, rollbackErr)
			}
			return err
		}
	}
	return nil
}

// Reclaim returns the validation tree and external dependency cache to the daemon user.
func (t *daemonValidationTree) Reclaim(ctx context.Context) error {
	if t == nil || t.runtime == nil {
		return errValidationDepsRoot
	}
	var errs []error
	if t.depsOwned {
		if err := t.runtime.ReclaimWork(ctx, t.deps); err != nil {
			errs = append(errs, err)
		} else {
			t.depsOwned = false
		}
	}
	if t.workOwned {
		if err := t.runtime.ReclaimWork(ctx, t.work); err != nil {
			errs = append(errs, err)
		} else {
			t.workOwned = false
		}
	}
	return errors.Join(errs...)
}

// Release closes the tree handle and removes the temporary tree without removing an external cache.
func (t *daemonValidationTree) Release() error {
	if t == nil {
		return nil
	}
	var closeErr error
	if t.root != nil {
		closeErr = t.root.Close()
		t.root = nil
	}
	removeErr := os.RemoveAll(t.dir)
	if closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
		return closeErr
	}
	return removeErr
}

// validationTreeSink writes exported entries below the validation work root.
type validationTreeSink struct {
	root      *os.Root
	overwrite bool
}

// WriteEntry writes one entry and, for a base restore, replaces an existing target.
func (s validationTreeSink) WriteEntry(
	ctx context.Context, entry l0.TreeEntry, content func(func([]byte) error) error,
) error {
	if s.root == nil {
		return platform.ErrUnsupportedTreeEntry
	}
	if s.overwrite {
		if err := removeValidationTarget(s.root, entry.Path); err != nil {
			return err
		}
	}
	if err := platform.WriteWorkTreeEntry(ctx, s.root, entry, content); err != nil {
		return err
	}
	return restrictValidationEntry(s.root, entry)
}

func restrictValidationEntry(root *os.Root, entry l0.TreeEntry) error {
	parts := strings.Split(entry.Path, "/")
	for index := range len(parts) - 1 {
		dir := strings.Join(parts[:index+1], "/")
		if err := root.Chmod(dir, validationDirMode); err != nil {
			return platform.ErrUnsupportedTreeEntry
		}
	}
	if entry.Kind == l0.TreeEntryKindSymlink {
		return nil
	}
	mode := os.FileMode(validationFileMode)
	if entry.Kind == l0.TreeEntryKindDir {
		mode = validationDirMode
	} else if entry.Mode&0o111 != 0 {
		mode = validationExecMode
	}
	if err := root.Chmod(entry.Path, mode); err != nil {
		return platform.ErrUnsupportedTreeEntry
	}
	return nil
}

func removeValidationTarget(root *os.Root, path string) error {
	info, err := root.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || info.IsDir() {
		return platform.ErrUnsupportedTreeEntry
	}
	if err := root.Remove(path); err != nil {
		return platform.ErrUnsupportedTreeEntry
	}
	return nil
}
