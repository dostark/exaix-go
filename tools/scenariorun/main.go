package main

import (
	"fmt"
	"os"
)

const (
	exitUsage = 2
	usageText = "usage: scenariorun --bin <path> --scenarios-dir <path> [--profile <ci-smoke|all>]"
)

// main reports the usage and exits 2 until the runner commands are wired.
func main() {
	_, _ = fmt.Fprintln(os.Stderr, usageText)
	os.Exit(exitUsage)
}
