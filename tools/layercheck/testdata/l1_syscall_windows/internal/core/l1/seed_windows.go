package l1

import "syscall"

// Seed returns a process identifier.
func Seed() int {
	return syscall.Getpid()
}
