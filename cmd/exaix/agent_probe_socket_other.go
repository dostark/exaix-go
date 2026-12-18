//go:build !linux

package main

func inetSocketAllowed() bool { return false }
