//go:build linux

package main

import (
	"syscall"
	"testing"
)

func mountForBrokerTest(t *testing.T, target string) (func(), bool) {
	t.Helper()
	if err := syscall.Mount("tmpfs", target, "tmpfs", 0, ""); err != nil {
		return nil, false
	}
	return func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Logf("unmount %s: %v", target, err)
		}
	}, true
}
