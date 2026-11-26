package l1

import "os/signal"

// Seed resets signal handling.
func Seed() {
	signal.Reset()
}
