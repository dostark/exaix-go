//go:build unix

package platform

import (
	"io/fs"
	"syscall"
)

// fileIdentity returns the link count and device ID of one file.
func fileIdentity(info fs.FileInfo) (nlink, dev uint64, ok bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	//nolint:unconvert // Stat_t field types differ across Unix platforms.
	return uint64(stat.Nlink), uint64(stat.Dev), true
}

// hasScopedIdentity reports whether this platform exposes the scoped file identity.
func hasScopedIdentity() bool { return true }
