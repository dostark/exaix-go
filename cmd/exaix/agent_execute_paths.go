//go:build !exaix_fakeoci

package main

import "github.com/dostark/exaix-go/internal/attempt"

func executionAgentPaths() agentCompletePaths {
	paths := completionAgentPaths()
	paths.work = attempt.ContainerWorkDir
	paths.expectedMounts = agentExpectedMountsForWork(paths.assets, paths.work)
	return paths
}
