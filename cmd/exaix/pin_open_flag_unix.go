//go:build unix

package main

import "syscall"

// checkpointPinOpenFlags keeps a replaced non-regular pin open from blocking.
const checkpointPinOpenFlags = syscall.O_NONBLOCK
