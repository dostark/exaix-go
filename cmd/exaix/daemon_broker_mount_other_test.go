//go:build unix && !linux

package main

import "testing"

func mountForBrokerTest(*testing.T, string) (func(), bool) {
	return nil, false
}
