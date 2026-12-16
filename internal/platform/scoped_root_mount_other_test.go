//go:build !linux

package platform

import "testing"

func mountCrossDevice(*testing.T, string) (func(), bool) {
	return nil, false
}
