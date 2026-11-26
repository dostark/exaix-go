package l1

import . "time"

// Seed reads the wall clock through a dot import.
func Seed() Time {
	return Now()
}
