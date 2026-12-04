//go:build unix

package platform

import "syscall"

const regularReadOpenFlags = syscall.O_NONBLOCK
