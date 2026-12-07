//go:build !exaix_liveinspect

package main

import "context"

// inspectWorker does nothing in a normal build. Only the exaix_liveinspect test build stages observations.
func inspectWorker(context.Context, agentCompletePaths, string) {}
