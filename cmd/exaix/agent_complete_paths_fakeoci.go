//go:build exaix_fakeoci

package main

import (
	"os"
)

func completionAgentPaths() agentCompletePaths {
	assets := os.Getenv("EXA_FAKE_OCI_ASSETS")
	work := os.Getenv("EXA_FAKE_OCI_WORK")
	return agentCompletePaths{
		socket:         os.Getenv("EXA_FAKE_OCI_SOCKET"),
		assets:         assets,
		staging:        os.Getenv("EXA_FAKE_OCI_STAGING"),
		work:           work,
		mountinfo:      os.Getenv("EXA_FAKE_OCI_MOUNTINFO"),
		netdev:         os.Getenv("EXA_FAKE_OCI_NETDEV"),
		expectedMounts: agentExpectedMountsForWork(assets, work),
	}
}
