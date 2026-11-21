package l0

import "syscall"

// Seed returns the process ID.
func Seed() int {
	return syscall.Getpid()
}
