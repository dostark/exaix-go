//go:build !exaix_phonebridgefixture

package main

// phoneBridgeLoopbackTest is the loopback fixture seam of the phone bridge.
// A production build refuses every loopback Telegram origin; only a fixture
// build (tag exaix_phonebridgefixture) admits one.
const phoneBridgeLoopbackTest = false
