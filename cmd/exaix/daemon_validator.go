package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	validationTempPrefix = "exaix-validation-"
	validationWorkDir    = "work"
	validationDepsDir    = "deps"
	validationRootMode   = 0o711
	validationDirMode    = 0o755
)

// daemonValidationTrees prepares fresh validation trees for Pass-1 validation.
type daemonValidationTrees struct{}

// PrepareValidationTree creates a fresh host validation tree with work and deps directories.
func (daemonValidationTrees) PrepareValidationTree(
	ctx context.Context, _ string,
) (daemon.ValidationTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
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
	if resolved != dir {
		_ = os.RemoveAll(dir)
		dir = resolved
	}
	if err = os.Chmod(dir, validationRootMode); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	work := filepath.Join(dir, validationWorkDir)
	deps := filepath.Join(dir, validationDepsDir)
	if err = makeValidationDir(work); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err = makeValidationDir(deps); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return &daemonValidationTree{dir: dir, work: work, deps: deps, root: root}, nil
}

func makeValidationDir(path string) error {
	if err := os.Mkdir(path, validationDirMode); err != nil {
		return err
	}
	return os.Chmod(path, validationDirMode)
}

// daemonValidationTree owns one temporary validation tree.
type daemonValidationTree struct {
	dir  string
	work string
	deps string
	root *os.Root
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

// Release closes the tree handle and removes the temporary tree.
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
	return platform.WriteWorkTreeEntry(ctx, s.root, entry, content)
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
