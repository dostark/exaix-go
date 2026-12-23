//go:build exaix_fakeoci

package main

import "os"

func completionAgentPaths() agentCompletePaths {
	assets := os.Getenv("EXA_FAKE_OCI_ASSETS")
	return agentCompletePaths{
		socket:         os.Getenv("EXA_FAKE_OCI_SOCKET"),
		assets:         assets,
		staging:        os.Getenv("EXA_FAKE_OCI_STAGING"),
		mountinfo:      os.Getenv("EXA_FAKE_OCI_MOUNTINFO"),
		netdev:         os.Getenv("EXA_FAKE_OCI_NETDEV"),
		expectedMounts: []string{rootMountPoint, assets},
	}
}
