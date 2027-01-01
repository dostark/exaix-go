//go:build exaix_phonebridgefixture

package main

// phoneBridgeLoopbackTest is the loopback fixture seam of the phone bridge.
// This fixture build admits a loopback Telegram fixture origin so scenario
// fixtures can serve the Telegram API locally. Production builds refuse it.
const phoneBridgeLoopbackTest = true
