//go:build unix

package main

import "syscall"

const agentWorkOpenFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
