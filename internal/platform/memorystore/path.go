package memorystore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
)

var (
	// ErrPathRefused reports a symlink, non-directory or escaping path in the Memory tree or index path.
	ErrPathRefused = errors.New("memory path refused")
	// ErrFileTooLarge reports a Memory file or directory that exceeds its read bound.
	ErrFileTooLarge = errors.New("memory file too large")
	// ErrSchemaRefused reports an incompatible derived memory database schema.
	ErrSchemaRefused = errors.New("memory schema refused")
)

const runtimeDirMode = 0o700

func openMemoryRoot(memoryRoot string) (*os.Root, error) {
	if strings.TrimSpace(memoryRoot) == "" {
		return nil, fmt.Errorf("%w: empty memory root", ErrPathRefused)
	}
	absolute, err := filepath.Abs(memoryRoot)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("%w: memory root", ErrPathRefused)
	}
	if err = sqlitefile.CheckDir(absolute); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	root, err := os.OpenRoot(absolute)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	return root, nil
}

func admitDBPath(dbPath string) (string, error) {
	if strings.TrimSpace(dbPath) == "" {
		return "", fmt.Errorf("%w: empty database path", ErrPathRefused)
	}
	absolute, err := filepath.Abs(dbPath)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(absolute)
	if err := sqlitefile.EnsureDir(dir, runtimeDirMode); err != nil {
		return "", fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	if err := sqlitefile.CheckDir(dir); err != nil {
		return "", fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	if err := sqlitefile.CheckDatabasePaths(absolute, true); err != nil {
		return "", fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	return absolute, nil
}

func checkComponents(root *os.Root, rel string, wantDir bool) error {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	prefix := ""
	for index, part := range parts {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%w: %q", ErrPathRefused, rel)
		}
		if prefix == "" {
			prefix = part
		} else {
			prefix += "/" + part
		}
		info, err := root.Lstat(prefix)
		if err != nil {
			return err
		}
		if err := checkComponentInfo(info, index == len(parts)-1, wantDir); err != nil {
			return err
		}
	}
	return nil
}

func checkComponentInfo(info fs.FileInfo, last, wantDir bool) error {
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: symlink component", ErrPathRefused)
	}
	if !last {
		if !info.IsDir() {
			return fmt.Errorf("%w: non-directory component", ErrPathRefused)
		}
		return nil
	}
	if wantDir {
		if !info.IsDir() {
			return fmt.Errorf("%w: not a directory", ErrPathRefused)
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: not a regular file", ErrPathRefused)
	}
	return nil
}

func safeRead(root *os.Root, rel string, limit int64) ([]byte, error) {
	if root == nil {
		return nil, fs.ErrNotExist
	}
	data, err := platform.ReadBoundedNestedFile(root, filepath.ToSlash(rel), int(limit))
	if err == nil {
		return data, nil
	}
	if readErr, ok := errors.AsType[*platform.FileReadError](err); ok {
		switch readErr.Kind {
		case platform.FileReadMissing:
			return nil, fs.ErrNotExist
		case platform.FileReadTooLarge:
			return nil, ErrFileTooLarge
		default:
			return nil, fmt.Errorf("%w: %s", ErrPathRefused, readErr.Kind)
		}
	}
	return nil, err
}

func readOptionalFile(root *os.Root, rel string) ([]byte, error) {
	if root == nil {
		return nil, nil
	}
	data, err := safeRead(root, rel, maxMemoryFileBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

func listSubdirs(root *os.Root, rel string) ([]string, error) {
	if root == nil {
		return []string{}, nil
	}
	if err := checkComponents(root, rel, true); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	dir, err := root.Open(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(maxMemoryDirItems + 1)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxMemoryDirItems {
		return nil, ErrFileTooLarge
	}
	return filterSubdirs(root, rel, entries)
}

func filterSubdirs(root *os.Root, rel string, entries []fs.DirEntry) ([]string, error) {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		info, err := root.Lstat(rel + "/" + entry.Name())
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink entry", ErrPathRefused)
		}
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

func listMarkdownFiles(root *os.Root, rel string) ([]string, error) {
	if root == nil {
		return []string{}, nil
	}
	if err := checkComponents(root, rel, true); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	dir, err := root.Open(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(maxMemoryDirItems + 1)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxMemoryDirItems {
		return nil, ErrFileTooLarge
	}
	return filterMarkdownFiles(root, rel, entries)
}

func filterMarkdownFiles(root *os.Root, rel string, entries []fs.DirEntry) ([]string, error) {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		info, err := root.Lstat(rel + "/" + name)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink entry", ErrPathRefused)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: not a regular file", ErrPathRefused)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func fileTimestamp(root *os.Root, rel string) string {
	if root == nil {
		return ""
	}
	info, err := root.Lstat(rel)
	if err != nil {
		return ""
	}
	return info.ModTime().UTC().Format(timestampLayout)
}
