//go:build !exaix_fakeoci

package main

import (
	"github.com/dostark/exaix-go/internal/attempt"
)

func completionAgentPaths() agentCompletePaths {
	return agentCompletePaths{
		socket:         attempt.ContainerWorkerSocket,
		assets:         attempt.ContainerAssetsDir,
		staging:        attempt.ContainerStagingDir,
		mountinfo:      agentMountInfoPath,
		netdev:         agentNetDevPath,
		expectedMounts: agentExpectedMountsForWork(attempt.ContainerAssetsDir, ""),
	}
}
