package l1

import "time"

// Seed waits on the wall clock.
func Seed() {
	time.Sleep(time.Millisecond)
	<-time.After(time.Millisecond)
}
