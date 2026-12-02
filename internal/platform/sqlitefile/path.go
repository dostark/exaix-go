package sqlitefile

import (
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Kind identifies a closed, path-free filesystem refusal.
type Kind string

// Filesystem refusals shared by the read-only stores.
const (
	PathNotFound   Kind = "not_found"
	PathNotRegular Kind = "not_regular"
	PathSymlink    Kind = "symlink"
	PathOpenFailed Kind = "open_failed"
)

// Error reports a file or directory refusal by kind.
type Error struct {
	Kind Kind
}

// Error returns the bounded kind.
func (e *Error) Error() string { return string(e.Kind) }

// CheckPath verifies an existing leaf is a regular file. It accepts a missing leaf when creating.
func CheckPath(path string, create bool) error {
	return checkEntry(path, create, fs.FileMode.IsRegular)
}

// CheckDir verifies that a directory exists and its last component is a real directory.
func CheckDir(path string) error {
	return checkEntry(path, false, fs.FileMode.IsDir)
}

func checkEntry(path string, allowMissing bool, match func(fs.FileMode) bool) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !allowMissing {
			return &Error{Kind: PathNotFound}
		}
		return nil
	case err != nil:
		return &Error{Kind: PathOpenFailed}
	case info.Mode()&os.ModeSymlink != 0:
		return &Error{Kind: PathSymlink}
	case !match(info.Mode()):
		return &Error{Kind: PathNotRegular}
	default:
		return nil
	}
}

// FileURI builds a SQLite file URI with an empty authority, so no path segment reads as a host.
func FileURI(absolute string, query url.Values) string {
	slashed := filepath.ToSlash(absolute)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	location := url.URL{Scheme: "file", Path: slashed, RawQuery: query.Encode()}
	return location.String()
}
