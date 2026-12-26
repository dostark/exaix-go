//go:build exaix_fakeoci

package main

import "os"

func executionAgentPaths() agentCompletePaths {
	paths := completionAgentPaths()
	paths.work = os.Getenv("EXA_FAKE_OCI_WORK")
	paths.expectedMounts = agentExpectedMountsForWork(paths.assets, paths.work)
	return paths
}
