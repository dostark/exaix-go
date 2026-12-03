//go:build linux

package daemonhost

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"syscall"
)

// RuntimeDir owns an opened, verified runtime directory handle for one workspace.
type RuntimeDir struct {
	root *os.Root
	path string
}

// Lock owns the exclusive workspace flock handle for one daemon process.
type Lock struct {
	file *os.File
}

// OpenRuntimeDir opens and validates <root>/<runtimeDir>, creating missing segments with mode 0700.
func OpenRuntimeDir(root, runtimeDir string) (*RuntimeDir, error) {
	return openRuntimeDir(root, runtimeDir, true)
}

// OpenExistingRuntimeDir opens and validates an existing <root>/<runtimeDir> without creating directories.
func OpenExistingRuntimeDir(root, runtimeDir string) (*RuntimeDir, error) {
	return openRuntimeDir(root, runtimeDir, false)
}

func openRuntimeDir(root, runtimeDir string, create bool) (*RuntimeDir, error) {
	parts, err := validateRuntimeRelPath(runtimeDir)
	if err != nil {
		return nil, err
	}
	uid, ok := effectiveUID()
	if !ok {
		return nil, ErrRuntimeDirUnsafe
	}
	wsRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, ErrRuntimeDirUnsafe
	}
	defer func() { _ = wsRoot.Close() }()

	relPath, err := ensureDirSegments(wsRoot, parts, uid, create)
	if err != nil {
		return nil, err
	}
	rtRoot, err := wsRoot.OpenRoot(relPath)
	if err != nil {
		return nil, ErrRuntimeDirUnsafe
	}
	if err := checkJournalEntry(rtRoot); err != nil {
		_ = rtRoot.Close()
		return nil, err
	}
	return &RuntimeDir{root: rtRoot, path: filepath.Join(root, filepath.FromSlash(relPath))}, nil
}

func ensureDirSegments(wsRoot *os.Root, parts []string, uid uint32, create bool) (string, error) {
	var current string
	for idx, part := range parts {
		if idx == 0 {
			current = part
		} else {
			current = current + "/" + part
		}
		if err := ensureOneSegment(wsRoot, current, uid, create, idx == len(parts)-1); err != nil {
			return "", err
		}
	}
	return current, nil
}

func ensureOneSegment(wsRoot *os.Root, rel string, uid uint32, create, isFinal bool) error {
	info, err := wsRoot.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return ErrNotRunning
		}
		if mkErr := wsRoot.Mkdir(rel, runtimeDirMode); mkErr != nil {
			return ErrRuntimeDirUnsafe
		}
		info, err = wsRoot.Lstat(rel)
	}
	if err != nil {
		return ErrRuntimeDirUnsafe
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return ErrRuntimeDirUnsafe
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uid {
		return ErrRuntimeDirUnsafe
	}
	if isFinal && info.Mode().Perm()&groupOtherMask != 0 {
		return ErrRuntimeDirUnsafe
	}
	return nil
}

func checkJournalEntry(rtRoot *os.Root) error {
	info, err := rtRoot.Lstat(journalFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrRuntimeDirUnsafe
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrRuntimeDirUnsafe
	}
	return nil
}

func effectiveUID() (uint32, bool) {
	euid := os.Geteuid()
	if euid < 0 || uint64(euid) > math.MaxUint32 {
		return 0, false
	}
	return uint32(euid), true
}

// Path returns the host path of the verified runtime directory.
func (d *RuntimeDir) Path() string {
	if d == nil {
		return ""
	}
	return d.path
}

// JournalPath returns the host path of journal.db inside the verified runtime directory.
func (d *RuntimeDir) JournalPath() string {
	if d == nil {
		return ""
	}
	return filepath.Join(d.path, journalFileName)
}

// JournalExists reports whether journal.db already exists as a regular file inside the runtime directory.
func (d *RuntimeDir) JournalExists() (bool, error) {
	if d == nil || d.root == nil {
		return false, ErrRuntimeDirUnsafe
	}
	info, err := d.root.Lstat(journalFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, ErrRuntimeDirUnsafe
	}
	return true, nil
}

// Close releases the opened runtime directory handle.
func (d *RuntimeDir) Close() error {
	if d == nil || d.root == nil {
		return nil
	}
	return d.root.Close()
}

// Lock acquires a non-blocking exclusive flock on daemon.lock inside the runtime directory.
func (d *RuntimeDir) Lock() (*Lock, error) {
	if d == nil || d.root == nil {
		return nil, ErrRuntimeDirUnsafe
	}
	if info, err := d.root.Lstat(lockFileName); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, ErrRuntimeDirUnsafe
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, ErrRuntimeDirUnsafe
	}
	file, err := d.root.OpenFile(lockFileName, os.O_CREATE|os.O_RDWR, lockFileMode)
	if err != nil {
		return nil, ErrRuntimeDirUnsafe
	}
	if err := flockNonBlocking(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &Lock{file: file}, nil
}

func flockNonBlocking(file *os.File) error {
	fd := file.Fd()
	// #nosec G115 -- File descriptors returned by os.File.Fd fit in int on Linux.
	err := syscall.Flock(int(fd), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return ErrAlreadyRunning
	}
	return ErrRuntimeDirUnsafe
}

// Close releases the workspace lock and closes its file descriptor.
func (l *Lock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	fd := l.file.Fd()
	// #nosec G115 -- File descriptors returned by os.File.Fd fit in int on Linux.
	_ = syscall.Flock(int(fd), syscall.LOCK_UN)
	return l.file.Close()
}
