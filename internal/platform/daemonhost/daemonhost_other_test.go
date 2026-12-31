//go:build !linux

package daemonhost

import (
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

func TestDaemonUnsupportedProfile(t *testing.T) {
	if _, err := OpenRuntimeDir(t.TempDir(), ".exa"); !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("OpenRuntimeDir err = %v, want ErrUnsupportedProfile", err)
	}
	if _, err := OpenExistingRuntimeDir(t.TempDir(), ".exa"); !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("OpenExistingRuntimeDir err = %v, want ErrUnsupportedProfile", err)
	}
}

func TestSpawnDetachedUnsupportedOffLinux(t *testing.T) {
	if _, err := SpawnDetached(t.Context(), SpawnOptions{}); !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("SpawnDetached err = %v, want ErrUnsupportedProfile", err)
	}
}

func TestPortalClientUnsupportedOffLinux(t *testing.T) {
	_, err := (&Client{}).Portal(t.Context(), daemon.ControlRequest{Op: "portal.file.read"})
	if !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("Portal err = %v, want ErrUnsupportedProfile", err)
	}
}

func TestRunReverifyClientUnsupportedOffLinux(t *testing.T) {
	_, err := (&Client{}).RunReverify(t.Context(), leaf.RunID("run-1"), "request-1")
	if !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("RunReverify err = %v, want ErrUnsupportedProfile", err)
	}
}
