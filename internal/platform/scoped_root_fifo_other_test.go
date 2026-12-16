//go:build !linux

package platform

import "testing"

func createTestFIFO(*testing.T, string) bool {
	return false
}
