package trustedbin

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	executablePermMask = 0o111
	writablePermMask   = 0o022
)

// Resolve returns the resolved path of name inside the first trusted directory
// that holds a safe regular executable. It rejects relative directories, path
// separators in name, symlink escapes, group or world writable executables and
// files outside the resolved trusted roots.
func Resolve(name string, trustedDirs []string) (string, bool) {
	if !validName(name) {
		return "", false
	}
	roots := resolveTrustedRoots(trustedDirs)
	for _, dir := range trustedDirs {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil || !isSafeExecutable(resolved) {
			continue
		}
		if isUnderAnyRoot(resolved, roots) {
			return resolved, true
		}
	}
	return "", false
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsAny(name, `/\`+"\x00")
}

func resolveTrustedRoots(dirs []string) []string {
	roots := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			roots = append(roots, filepath.Clean(resolved))
		}
		roots = append(roots, filepath.Clean(dir))
	}
	return roots
}

func isSafeExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	mode := info.Mode()
	return mode.IsRegular() && mode&executablePermMask != 0 && mode&writablePermMask == 0
}

func isUnderAnyRoot(target string, roots []string) bool {
	cleanTarget := filepath.Clean(target)
	for _, root := range roots {
		rel, err := filepath.Rel(root, cleanTarget)
		if err == nil && rel != "." && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}
