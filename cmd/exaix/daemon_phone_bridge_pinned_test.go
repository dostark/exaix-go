//go:build !exaix_phonebridgefixture

package main

import "testing"

func TestFixPinnedPhoneBridgeOriginRefusesLoopbackWithoutFixtureSeam(t *testing.T) {
	t.Parallel()
	if pinnedPhoneBridgeOrigin("http://127.0.0.1:43210") {
		t.Fatal("loopback origin admitted by the production startup pin without the fixture seam")
	}
	if !pinnedPhoneBridgeOrigin("https://api.telegram.org") {
		t.Fatal("production Telegram origin refused by the startup pin")
	}
}
