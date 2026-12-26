//go:build !linux

package platform

import "io/fs"

// stagingSupported is false, so PrepareAttemptWorkspace returns attempt.ErrUnsupportedProfile.
const stagingSupported = false

const listedFileOpenFlags = regularReadOpenFlags

func stagingLinks(fs.FileInfo) (uint64, bool) { return 0, false }

func ownedByEffectiveUser(fs.FileInfo) bool { return false }
