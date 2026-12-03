//go:build !linux

package daemonhost

import (
	"errors"
	"testing"
)

func TestDaemonUnsupportedProfile(t *testing.T) {
	if _, err := OpenRuntimeDir(t.TempDir(), ".exa"); !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("OpenRuntimeDir err = %v, want ErrUnsupportedProfile", err)
	}
	if _, err := OpenExistingRuntimeDir(t.TempDir(), ".exa"); !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("OpenExistingRuntimeDir err = %v, want ErrUnsupportedProfile", err)
	}
}
