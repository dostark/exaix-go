//go:build !exaix_liveprobe

package main

import "context"

// holdProbe does nothing in a normal build. Only the exaix_liveprobe test build holds the worker.
func holdProbe(context.Context, agentProbePaths) {}
