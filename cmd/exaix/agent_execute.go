package main

// agentExpectedMountsForWork returns the expected root and asset mounts plus the work mount when set.
func agentExpectedMountsForWork(assets, work string) []string {
	mounts := agentExpectedMounts()
	if len(mounts) > 1 {
		mounts[1] = assets
	}
	if work != "" {
		mounts = append(mounts, work)
	}
	return mounts
}
