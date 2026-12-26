package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const atomicTempRandomBytes = 8

// FileReadKind names the category of a failed file read.
type FileReadKind string

// The categories of a failed file read.
const (
	FileReadInvalidName  FileReadKind = "invalid_name"
	FileReadMissing      FileReadKind = "missing"
	FileReadNotRegular   FileReadKind = "not_regular"
	FileReadNotDirectory FileReadKind = "not_directory"
	FileReadSymlink      FileReadKind = "symlink"
	FileReadTooLarge     FileReadKind = "too_large"
	FileReadClosed       FileReadKind = "closed"
	FileReadUnreadable   FileReadKind = "unreadable"
	// FileReadUnsupported reports that the platform cannot supply the scoped file identity.
	FileReadUnsupported FileReadKind = "unsupported"
)

var errOverLimit = errors.New("file exceeds the byte limit")

// FileReadError reports a failed file read with its category and relative name.
// Its text carries no host directory. The wrapped cause stays available through errors.Unwrap.
type FileReadError struct {
	// Name is the requested relative name. It is empty when the request was not a valid name.
	Name  string
	Kind  FileReadKind
	cause error
}

// Error returns the category and the relative name.
func (e *FileReadError) Error() string {
	if e.Name == "" {
		return "file " + string(e.Kind)
	}
	return "file " + string(e.Kind) + ": " + e.Name
}

// Unwrap returns the host error that caused the failure, when there is one.
func (e *FileReadError) Unwrap() error { return e.cause }

// ReadKind returns the bounded category of the failed read.
func (e *FileReadError) ReadKind() string { return string(e.Kind) }

// rootFiles reads regular files below one directory root. A read holds a shared lease on the root,
// and Close waits for the reads in flight. It follows no symlink at any path component.
type rootFiles struct {
	mu   sync.RWMutex
	root *os.Root
	// nested allows a relative path with separators. Otherwise a name is one base file name.
	nested bool
	// beforeReadOpen is a test hook between the path check and open.
	beforeReadOpen func()
	// device is the device ID of the managed root when the platform exposes it.
	device      uint64
	deviceKnown bool
}

func openRootFiles(dir string, nested bool) (*rootFiles, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, &FileReadError{Kind: FileReadUnreadable, cause: err}
	}
	files := &rootFiles{root: root, nested: nested}
	if hasScopedIdentity() {
		info, statErr := os.Stat(dir)
		if statErr != nil {
			_ = root.Close()
			return nil, &FileReadError{Kind: FileReadUnreadable, cause: statErr}
		}
		_, device, ok := fileIdentity(info)
		if !ok {
			_ = root.Close()
			return nil, &FileReadError{Kind: FileReadUnsupported}
		}
		files.device, files.deviceKnown = device, true
	}
	return files, nil
}

// scopedRootDevice returns the device ID of the managed root.
func (r *rootFiles) scopedRootDevice() (uint64, bool) {
	if r.deviceKnown {
		return r.device, true
	}
	if r.root == nil || !hasScopedIdentity() {
		return 0, false
	}
	info, err := r.root.Lstat(".")
	if err != nil {
		return 0, false
	}
	_, device, ok := fileIdentity(info)
	return device, ok
}

// checkFileIdentity refuses a link count above one and a file on another device.
func (r *rootFiles) checkFileIdentity(relative string, info fs.FileInfo) error {
	nlink, device, ok := fileIdentity(info)
	if !ok {
		return &FileReadError{Name: relative, Kind: FileReadUnsupported}
	}
	rootDevice, known := r.scopedRootDevice()
	if !known {
		return &FileReadError{Name: relative, Kind: FileReadUnsupported}
	}
	if nlink > 1 || device != rootDevice {
		return &FileReadError{Name: relative, Kind: FileReadNotRegular}
	}
	return nil
}

// readFile returns the bytes of one regular file. A file over limit is rejected.
func (r *rootFiles) readFile(ctx context.Context, relative string, limit int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("read file: %w", err)
	}
	return r.readFileImmediate(relative, limit)
}

func (r *rootFiles) readFileImmediate(relative string, limit int) ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.root == nil {
		return nil, &FileReadError{Name: relative, Kind: FileReadClosed}
	}
	components, ok := r.components(relative)
	if !ok {
		return nil, &FileReadError{Kind: FileReadInvalidName}
	}
	info, err := r.checkPath(relative, components, limit)
	if err != nil {
		return nil, err
	}
	return r.readRegular(relative, info, limit)
}

// components splits a valid name into its parts.
func (r *rootFiles) components(relative string) ([]string, bool) {
	if relative == "" || !filepath.IsLocal(relative) || strings.ContainsAny(relative, "\\\x00") {
		return nil, false
	}
	parts := strings.Split(relative, "/")
	if len(parts) > 1 && !r.nested {
		return nil, false
	}
	if slices.ContainsFunc(parts, func(part string) bool { return part == "" || part == "." || part == ".." }) {
		return nil, false
	}
	return parts, true
}

// checkPath rejects a symlink at any component and a final entry that is not a regular file within limit.
func (r *rootFiles) checkPath(relative string, components []string, limit int) (fs.FileInfo, error) {
	var info fs.FileInfo
	for index := range components {
		prefix := strings.Join(components[:index+1], "/")
		var err error
		if info, err = r.root.Lstat(prefix); err != nil {
			return nil, classifyRead(relative, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, &FileReadError{Name: relative, Kind: FileReadSymlink}
		}
		if index < len(components)-1 && !info.IsDir() {
			return nil, &FileReadError{Name: relative, Kind: FileReadNotRegular}
		}
	}
	if !info.Mode().IsRegular() {
		return nil, &FileReadError{Name: relative, Kind: FileReadNotRegular}
	}
	if info.Size() > int64(limit) {
		return nil, &FileReadError{Name: relative, Kind: FileReadTooLarge}
	}
	return info, nil
}

func (r *rootFiles) readRegular(relative string, listed fs.FileInfo, limit int) ([]byte, error) {
	if !hasScopedIdentity() {
		return nil, &FileReadError{Name: relative, Kind: FileReadUnsupported}
	}
	if hook := r.beforeReadOpen; hook != nil {
		hook()
	}
	file, err := r.root.OpenFile(relative, os.O_RDONLY|regularReadOpenFlags, 0)
	if err != nil {
		return nil, classifyRead(relative, err)
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, classifyRead(relative, err)
	}
	if !opened.Mode().IsRegular() {
		return nil, &FileReadError{Name: relative, Kind: FileReadNotRegular}
	}
	if !os.SameFile(listed, opened) {
		return nil, &FileReadError{Name: relative, Kind: FileReadUnreadable}
	}
	if identityErr := r.checkFileIdentity(relative, opened); identityErr != nil {
		return nil, identityErr
	}
	data, err := readWithinLimit(file, limit)
	if errors.Is(err, errOverLimit) {
		return nil, &FileReadError{Name: relative, Kind: FileReadTooLarge}
	}
	if err != nil {
		return nil, classifyRead(relative, err)
	}
	return data, nil
}

// regularNames lists the regular files at the top level of the root in sorted order. It skips every other entry.
func (r *rootFiles) regularNames(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.root == nil {
		return nil, &FileReadError{Kind: FileReadClosed}
	}
	dir, err := r.root.Open(".")
	if err != nil {
		return nil, classifyRead("", err)
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(MaxListEntries + 1)
	if err != nil {
		return nil, classifyRead("", err)
	}
	if len(entries) > MaxListEntries {
		return nil, ErrListTooLarge
	}
	names := []string{}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// regularNamesIn lists the regular files directly in one relative directory, in sorted order.
// Every component of dir must be a directory and not a symlink. A directory with more than limit entries is refused.
func (r *rootFiles) regularNamesIn(ctx context.Context, dir string, limit int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.root == nil {
		return nil, &FileReadError{Name: dir, Kind: FileReadClosed}
	}
	components, ok := r.components(dir)
	if !ok {
		return nil, &FileReadError{Kind: FileReadInvalidName}
	}
	listed, err := r.checkDirectory(dir, components)
	if err != nil {
		return nil, err
	}
	handle, err := r.root.Open(dir)
	if err != nil {
		return nil, classifyRead(dir, err)
	}
	defer func() { _ = handle.Close() }()
	if opened, statErr := handle.Stat(); statErr != nil || !os.SameFile(listed, opened) {
		return nil, &FileReadError{Name: dir, Kind: FileReadUnreadable, cause: statErr}
	}
	entries, err := handle.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, classifyRead(dir, err)
	}
	if len(entries) > limit {
		return nil, ErrListTooLarge
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// checkDirectory rejects a symlink at any component and a component that is not a directory.
func (r *rootFiles) checkDirectory(dir string, components []string) (fs.FileInfo, error) {
	var info fs.FileInfo
	for index := range components {
		var err error
		if info, err = r.root.Lstat(strings.Join(components[:index+1], "/")); err != nil {
			return nil, classifyRead(dir, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, &FileReadError{Name: dir, Kind: FileReadSymlink}
		}
		if !info.IsDir() {
			return nil, &FileReadError{Name: dir, Kind: FileReadNotDirectory}
		}
	}
	return info, nil
}

// close releases the root. A later read returns the closed category. A second close returns nil.
func (r *rootFiles) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.root == nil {
		return nil
	}
	err := r.root.Close()
	r.root = nil
	return err
}

// readWithinLimit reads at most one byte past the limit. A source that reports no size cannot exceed the cap.
func readWithinLimit(source io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(source, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errOverLimit
	}
	return data, nil
}

func classifyRead(name string, err error) error {
	kind := FileReadUnreadable
	if errors.Is(err, fs.ErrNotExist) {
		kind = FileReadMissing
	}
	return &FileReadError{Name: name, Kind: kind, cause: err}
}

// ReadBoundedNestedFile reads one regular file below root, allowing nested relative path segments.
// It rejects symlinks at every path component, non-regular files, hardlinks, and files over limit bytes.
func ReadBoundedNestedFile(root *os.Root, rel string, limit int) ([]byte, error) {
	files := rootFiles{root: root, nested: true}
	return files.readFileImmediate(rel, limit)
}

// WriteRootTempFile writes data to a new synced temporary file inside dir (or root when dir is "")
// and returns its root-relative path. On any error, the temporary file is removed.
func WriteRootTempFile(root *os.Root, dir, prefix string, mode fs.FileMode, data []byte) (string, error) {
	if root == nil {
		return "", &FileReadError{Kind: FileReadClosed}
	}
	var suffix [atomicTempRandomBytes]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("temporary name: %w", err)
	}
	temp := prefix + hex.EncodeToString(suffix[:])
	if dir != "" && dir != "." {
		temp = dir + "/" + temp
	}
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = root.Remove(temp)
		return "", err
	}
	return temp, nil
}

// WriteRootFileAtomic writes data to a synced temporary file inside dir and renames it onto target.
// When syncDir is true, the parent directory is also fsynced after the rename.
func WriteRootFileAtomic(
	root *os.Root, dir, target, prefix string, mode fs.FileMode, data []byte, syncDir bool,
) error {
	temp, err := WriteRootTempFile(root, dir, prefix, mode, data)
	if err != nil {
		return err
	}
	if renameErr := root.Rename(temp, target); renameErr != nil {
		_ = root.Remove(temp)
		return renameErr
	}
	if !syncDir {
		return nil
	}
	syncTarget := dir
	if syncTarget == "" {
		syncTarget = "."
	}
	dirHandle, err := root.Open(syncTarget)
	if err != nil {
		return err
	}
	return errors.Join(dirHandle.Sync(), dirHandle.Close())
}
