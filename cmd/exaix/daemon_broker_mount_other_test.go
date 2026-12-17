//go:build unix && !linux

package main

import "testing"

func mountForBrokerTest(*testing.T, string) (func(), bool) {
	return nil, false
}

func mountBrokerCrossing(t *testing.T, _ string) (func(), bool) {
	t.Helper()
	t.Skip("mounting a device is unavailable")
	return nil, false
}
