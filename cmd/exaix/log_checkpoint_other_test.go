//go:build !linux

package main

import "testing"

func extraNonRegularCheckpointPinCases(t *testing.T) []checkpointPinPathCase {
	t.Helper()
	return nil
}
