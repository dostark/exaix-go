package platform

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

var (
	// ErrWorkspaceRootMissing reports an absent workspace root.
	ErrWorkspaceRootMissing = errors.New("root_not_found")
	// ErrWorkspaceRootInvalid reports an invalid or inaccessible workspace root.
	ErrWorkspaceRootInvalid = errors.New("root_invalid")
)

// ResolveWorkspaceRoot returns the canonical directory for a local operator's selected workspace.
func ResolveWorkspaceRoot(configDir, authoredRoot string) (string, error) {
	if authoredRoot == "" {
		return "", ErrWorkspaceRootInvalid
	}
	if !filepath.IsAbs(authoredRoot) {
		authoredRoot = filepath.Join(configDir, authoredRoot)
	}
	absolute, err := filepath.Abs(authoredRoot)
	if err != nil {
		return "", ErrWorkspaceRootInvalid
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", workspaceRootError(err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", workspaceRootError(err)
	}
	if !info.IsDir() {
		return "", ErrWorkspaceRootInvalid
	}
	dir, err := os.Open(resolved)
	if err != nil {
		return "", workspaceRootError(err)
	}
	if err = dir.Close(); err != nil {
		return "", ErrWorkspaceRootInvalid
	}
	return resolved, nil
}

func workspaceRootError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrWorkspaceRootMissing
	}
	return ErrWorkspaceRootInvalid
}
