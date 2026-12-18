package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dostark/exaix-go/internal/leaf"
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
	dir, err := os.Open(resolved)
	if err != nil {
		return "", workspaceRootError(err)
	}
	info, statErr := dir.Stat()
	closeErr := dir.Close()
	if statErr != nil {
		return "", workspaceRootError(statErr)
	}
	if !info.IsDir() || closeErr != nil {
		return "", ErrWorkspaceRootInvalid
	}
	return resolved, nil
}

// WorkspaceRootDigest returns the lowercase SHA-256 digest of the canonical workspace root bytes.
// Callers pass the canonical directory returned by ResolveWorkspaceRoot.
func WorkspaceRootDigest(canonicalRoot string) (leaf.Digest, error) {
	if canonicalRoot == "" || !filepath.IsAbs(canonicalRoot) {
		return "", ErrWorkspaceRootInvalid
	}
	sum := sha256.Sum256([]byte(canonicalRoot))
	return leaf.Digest(hex.EncodeToString(sum[:])), nil
}

func workspaceRootError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrWorkspaceRootMissing
	}
	return ErrWorkspaceRootInvalid
}
