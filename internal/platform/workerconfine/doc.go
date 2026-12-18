// Package workerconfine applies the worker Landlock ruleset before task input.
//
// Boundary: platform. It calls the Linux Landlock API and imports no internal package.
package workerconfine

import "errors"

// ErrUnsupported reports a host that lacks the required Landlock ABI.
var ErrUnsupported = errors.New("landlock_unavailable")

// MinLandlockABI is the lowest accepted Landlock ABI version.
const MinLandlockABI = 3

// Paths lists the filesystem trees that the worker may read or write.
type Paths struct {
	// ReadOnly lists files and directory trees that the worker may read.
	ReadOnly []string
	// ReadWrite lists directory trees that the worker may read and write.
	ReadWrite []string
}
