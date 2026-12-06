//go:build linux

package platform

import (
	"io/fs"
	"os"
	"syscall"
)

const stagingSupported = true

const completionOpenFlags = regularReadOpenFlags | syscall.O_NOFOLLOW

func stagingLinks(info fs.FileInfo) (uint64, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(stat.Nlink), true //nolint:unconvert // Nlink is uint32 on linux/arm64.
}

func ownedByEffectiveUser(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	euid := os.Geteuid()
	return ok && euid >= 0 && uint64(stat.Uid) == uint64(euid)
}
