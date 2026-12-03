package daemonhost

import (
	"errors"
	"path/filepath"
	"strings"
)

const (
	runtimeDirMode  = 0o700
	lockFileMode    = 0o600
	groupOtherMask  = 0o077
	lockFileName    = "daemon.lock"
	journalFileName = "journal.db"
)

var (
	// ErrUnsupportedProfile reports a host platform that does not support the solo daemon profile.
	ErrUnsupportedProfile = errors.New("unsupported_profile")
	// ErrRuntimeDirUnsafe reports a runtime directory that fails path, ownership, mode, or symlink checks.
	ErrRuntimeDirUnsafe = errors.New("runtime_dir_unsafe")
	// ErrAlreadyRunning reports a workspace lock already held by another daemon process.
	ErrAlreadyRunning = errors.New("already_running")
	// ErrNotRunning reports an absent runtime directory or daemon endpoint.
	ErrNotRunning = errors.New("not_running")
)

// validateRuntimeRelPath checks that an authored runtime path is local, non-empty, and not ".".
func validateRuntimeRelPath(runtimeDir string) ([]string, error) {
	if runtimeDir == "" || runtimeDir == "." || !filepath.IsLocal(runtimeDir) {
		return nil, ErrRuntimeDirUnsafe
	}
	cleaned := filepath.ToSlash(filepath.Clean(runtimeDir))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") {
		return nil, ErrRuntimeDirUnsafe
	}
	parts := strings.Split(cleaned, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, ErrRuntimeDirUnsafe
		}
	}
	return parts, nil
}
