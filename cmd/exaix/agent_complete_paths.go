//go:build !exaix_fakeoci

package main

import (
	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform/workerconfine"
)

func completionAgentPaths() agentCompletePaths {
	return agentCompletePaths{
		socket:         attempt.ContainerWorkerSocket,
		assets:         attempt.ContainerAssetsDir,
		staging:        attempt.ContainerStagingDir,
		mountinfo:      agentMountInfoPath,
		netdev:         agentNetDevPath,
		expectedMounts: agentExpectedMounts(),
		confine:        workerconfine.Apply,
	}
}
