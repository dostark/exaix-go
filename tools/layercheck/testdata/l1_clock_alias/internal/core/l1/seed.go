package l1

import clk "time"

// Seed measures elapsed wall-clock time.
func Seed(start clk.Time) clk.Duration {
	return clk.Since(start)
}
