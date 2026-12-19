package memorystore

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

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

const (
	walSuffix          = "-wal"
	sharedMemorySuffix = "-shm"
	rollbackSuffix     = "-journal"
	runtimeDirMode     = 0o700
)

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
	if err := ensureDBDir(dir); err != nil {
		return "", err
	}
	if err := sqlitefile.CheckDir(dir); err != nil {
		return "", fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	if err := sqlitefile.CheckPath(absolute, true); err != nil {
		return "", fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	for _, suffix := range []string{walSuffix, sharedMemorySuffix, rollbackSuffix} {
		if err := sqlitefile.CheckPath(absolute+suffix, true); err != nil {
			return "", fmt.Errorf("%w: %w", ErrPathRefused, err)
		}
	}
	return absolute, nil
}

func ensureDBDir(dir string) error {
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if mkdirErr := os.Mkdir(dir, runtimeDirMode); mkdirErr != nil {
			return fmt.Errorf("%w: %w", ErrPathRefused, mkdirErr)
		}
		return nil
	case err != nil:
		return fmt.Errorf("%w: %w", ErrPathRefused, err)
	case info.Mode()&os.ModeSymlink != 0 || !info.IsDir():
		return fmt.Errorf("%w: database directory", ErrPathRefused)
	default:
		return nil
	}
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
	if err := checkComponents(root, rel, false); err != nil {
		return nil, err
	}
	file, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: not a regular file", ErrPathRefused)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrFileTooLarge
	}
	return data, nil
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
