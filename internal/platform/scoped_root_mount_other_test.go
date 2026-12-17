//go:build !linux

package platform

import "testing"

func mountCrossDevice(t *testing.T, _ string) (func(), bool) {
	t.Helper()
	t.Skip("mounting a device is unavailable")
	return nil, false
}
