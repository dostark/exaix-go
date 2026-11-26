package l1

import "time"

// Seed reads the wall clock.
func Seed() time.Time {
	return time.Now()
}
