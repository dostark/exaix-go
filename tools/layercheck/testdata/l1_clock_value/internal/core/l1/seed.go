package l1

import "time"

// Seed returns the clock function itself.
func Seed() func() time.Time {
	return time.Now
}
