//go:build !unix

package platform

import "io/fs"

// fileIdentity reports that this platform has no scoped file identity.
func fileIdentity(fs.FileInfo) (nlink, dev uint64, ok bool) {
	return 0, 0, false
}

// hasScopedIdentity reports that this platform has no scoped file identity.
func hasScopedIdentity() bool { return false }
