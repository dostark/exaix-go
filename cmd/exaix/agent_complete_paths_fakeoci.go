//go:build exaix_fakeoci

package main

import (
	"os"

	"github.com/dostark/exaix-go/internal/platform/workerconfine"
)

func completionAgentPaths() agentCompletePaths {
	assets := os.Getenv("EXA_FAKE_OCI_ASSETS")
	executable, _ := os.Executable()
	return agentCompletePaths{
		socket:         os.Getenv("EXA_FAKE_OCI_SOCKET"),
		assets:         assets,
		staging:        os.Getenv("EXA_FAKE_OCI_STAGING"),
		mountinfo:      os.Getenv("EXA_FAKE_OCI_MOUNTINFO"),
		netdev:         os.Getenv("EXA_FAKE_OCI_NETDEV"),
		expectedMounts: []string{rootMountPoint, assets},
		executable:     executable,
		confine:        workerconfine.Apply,
	}
}
