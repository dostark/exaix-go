package harness

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrInvalidStripPath reports a strip_repo_paths entry that is unsafe or traverses a symlink.
var ErrInvalidStripPath = errors.New("invalid strip repo path")

// StripRepoPaths removes each listed relative path from worktreeDir using os.Root and Lstat
// without ever following symlinks. If a target entry is a symlink, only the symlink itself is
// unlinked and its target is never touched. Returns the list of paths that existed and were removed.
func StripRepoPaths(worktreeDir string, relPaths []string) ([]string, error) {
	root, err := os.OpenRoot(worktreeDir)
	if err != nil {
		return nil, fmt.Errorf("open worktree root: %w", err)
	}
	defer func() { _ = root.Close() }()

	removed := make([]string, 0, len(relPaths))
	for _, rel := range relPaths {
		didRemove, stripErr := stripOnePath(root, rel)
		if stripErr != nil {
			return removed, stripErr
		}
		if didRemove {
			removed = append(removed, rel)
		}
	}
	return removed, nil
}

func stripOnePath(root *os.Root, rel string) (bool, error) {
	if !schemas.IsSafeRelativeRepoPath(rel) {
		return false, fmt.Errorf("%w: %q", ErrInvalidStripPath, rel)
	}
	if err := ensureNoParentSymlink(root, rel); err != nil {
		return false, err
	}
	info, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lstat %q: %w", rel, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if rmErr := root.Remove(rel); rmErr != nil {
			return false, fmt.Errorf("unlink symlink %q: %w", rel, rmErr)
		}
		return true, nil
	}
	if info.IsDir() {
		if rmErr := root.RemoveAll(rel); rmErr != nil {
			return false, fmt.Errorf("remove directory %q: %w", rel, rmErr)
		}
		return true, nil
	}
	if rmErr := root.Remove(rel); rmErr != nil {
		return false, fmt.Errorf("remove file %q: %w", rel, rmErr)
	}
	return true, nil
}

func ensureNoParentSymlink(root *os.Root, rel string) error {
	parts := strings.Split(rel, "/")
	if len(parts) <= 1 {
		return nil
	}
	prefix := ""
	for _, part := range parts[:len(parts)-1] {
		if prefix == "" {
			prefix = part
		} else {
			prefix += "/" + part
		}
		info, err := root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lstat parent %q: %w", prefix, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%w: parent %q is a symlink", ErrInvalidStripPath, prefix)
		}
	}
	return nil
}
