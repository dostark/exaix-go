package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
)

const (
	publishTempPrefix = ".publish-"
	publishTempBytes  = 8
	publishFileMode   = 0o600
	directoryMode     = 0o700
)

// RunNameMapper maps a logical run store name into the granted runs subtree.
type RunNameMapper func(name string) (string, error)

// RunRoot exposes one os.Root-confined directory as the read, list and atomic write store of Factory runs.
type RunRoot struct {
	mu      sync.RWMutex
	writeMu sync.Mutex
	files   *rootFiles
	closed  bool
	mapper  RunNameMapper
}

// OpenRunRoot opens dir as a confined run store with optional logical name mapping.
func OpenRunRoot(dir string, mappers ...RunNameMapper) (*RunRoot, error) {
	files, err := openRootFiles(dir, true)
	if err != nil {
		return nil, err
	}
	var mapper RunNameMapper
	if len(mappers) > 0 {
		mapper = mappers[0]
	}
	return &RunRoot{files: files, mapper: mapper}, nil
}

// Close closes the underlying os.Root after any in-flight operations complete.
func (r *RunRoot) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	return r.files.close()
}

func (r *RunRoot) name(logical string) (string, error) {
	if r.mapper == nil {
		return logical, nil
	}
	return r.mapper(logical)
}

func (r *RunRoot) withOpen(fn func(*rootFiles) error) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return &FileReadError{Kind: FileReadClosed}
	}
	return fn(r.files)
}

func (r *RunRoot) withWrite(ctx context.Context, fn func(*rootFiles) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.withOpen(fn)
}

// ReadRunFile returns one regular file below the root.
func (r *RunRoot) ReadRunFile(ctx context.Context, name string) ([]byte, error) {
	mapped, err := r.name(name)
	if err != nil {
		return nil, err
	}
	var data []byte
	err = r.withOpen(func(files *rootFiles) error {
		var readErr error
		data, readErr = files.readFile(ctx, mapped, MaxScopedFileBytes)
		return readErr
	})
	return data, err
}

// ListRunFiles returns the sorted names in one directory below the root.
func (r *RunRoot) ListRunFiles(ctx context.Context, dir string) ([]string, error) {
	mapped, err := r.name(dir)
	if err != nil {
		return nil, err
	}
	var entries []ListedEntry
	err = r.withOpen(func(files *rootFiles) error {
		var listErr error
		entries, listErr = files.listDirectory(ctx, mapped)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	slices.Sort(names)
	return names, nil
}

// WriteRunFile atomically stores one regular file below the root via temp + Sync + Rename.
func (r *RunRoot) WriteRunFile(ctx context.Context, name string, data []byte) error {
	if len(data) > MaxScopedFileBytes {
		return ErrWriteTooLarge
	}
	mapped, err := r.name(name)
	if err != nil {
		return err
	}
	parts, err := publicationParts(mapped)
	if err != nil {
		return err
	}
	return r.withWrite(ctx, func(files *rootFiles) error {
		return files.writeNew(ctx, mapped, parts, data)
	})
}

// RemoveRunFile removes one regular file below the run root while rejecting symlinks and directories.
func (r *RunRoot) RemoveRunFile(ctx context.Context, name string) error {
	mapped, err := r.name(name)
	if err != nil {
		return err
	}
	return r.withWrite(ctx, func(files *rootFiles) error {
		parts, ok := files.components(mapped)
		if !ok {
			return &FileReadError{Name: mapped, Kind: FileReadInvalidName}
		}
		return files.removeRegular(ctx, mapped, parts)
	})
}

// EnsureRunDir creates one directory below the root when it is absent, rejecting symlinks or non-directories.
func (r *RunRoot) EnsureRunDir(ctx context.Context, dir string) error {
	mapped, err := r.name(dir)
	if err != nil {
		return err
	}
	parts, ok := (&rootFiles{nested: true}).components(mapped)
	if !ok {
		return ErrInvalidPublication
	}
	return r.withWrite(ctx, func(files *rootFiles) error {
		return files.ensureDirectory(ctx, mapped, parts)
	})
}

// publicationParts validates the destination name and returns its components.
func publicationParts(to string) ([]string, error) {
	probe := &rootFiles{nested: true}
	parts, ok := probe.components(to)
	if !ok || strings.HasPrefix(parts[len(parts)-1], publishTempPrefix) {
		return nil, ErrInvalidPublication
	}
	return parts, nil
}

// writeNew writes data to a temporary file in the destination directory and renames it over the destination.
func (r *rootFiles) writeNew(ctx context.Context, to string, parts []string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	if len(parts) > 1 {
		if err := r.checkDirectories(to, parts[:len(parts)-1]); err != nil {
			return err
		}
	}
	if info, err := r.root.Lstat(to); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 {
			return &FileReadError{Name: to, Kind: FileReadSymlink}
		}
		if !info.Mode().IsRegular() {
			return &FileReadError{Name: to, Kind: FileReadNotRegular}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return classifyRead(to, err)
	}
	temp, err := temporaryName(parts)
	if err != nil {
		return err
	}
	if err := r.writeFile(temp, data); err != nil {
		_ = r.root.Remove(temp)
		return classifyRead(to, err)
	}
	if err := r.root.Rename(temp, to); err != nil {
		_ = r.root.Remove(temp)
		return classifyRead(to, err)
	}
	return nil
}

func (r *rootFiles) writeFile(name string, data []byte) error {
	file, err := r.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, publishFileMode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	return errors.Join(writeErr, file.Close())
}

func temporaryName(parts []string) (string, error) {
	suffix := make([]byte, publishTempBytes)
	if _, err := rand.Read(suffix); err != nil {
		return "", fmt.Errorf("temporary name: %w", err)
	}
	name := publishTempPrefix + hex.EncodeToString(suffix)
	return strings.Join(append(slices.Clone(parts[:len(parts)-1]), name), "/"), nil
}

func (r *rootFiles) removeRegular(ctx context.Context, name string, parts []string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("remove: %w", err)
	}
	info, err := r.checkPath(name, parts, MaxScopedFileBytes)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &FileReadError{Name: name, Kind: FileReadNotRegular}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("remove: %w", err)
	}
	if err := r.root.Remove(name); err != nil {
		return classifyRead(name, err)
	}
	return nil
}

func (r *rootFiles) ensureDirectory(ctx context.Context, dir string, parts []string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("ensure directory: %w", err)
	}
	for index := range parts {
		name := strings.Join(parts[:index+1], "/")
		info, err := r.root.Lstat(name)
		switch {
		case err == nil && info.Mode()&fs.ModeSymlink != 0:
			return &FileReadError{Name: dir, Kind: FileReadSymlink}
		case err == nil && !info.IsDir():
			return &FileReadError{Name: dir, Kind: FileReadNotRegular}
		case err == nil:
			continue
		case !errors.Is(err, fs.ErrNotExist):
			return classifyRead(dir, err)
		}
		if err := r.root.Mkdir(name, directoryMode); err != nil {
			return classifyRead(dir, err)
		}
	}
	return nil
}
