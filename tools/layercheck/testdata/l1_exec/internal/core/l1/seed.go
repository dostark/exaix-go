package l1

import "os/exec"

// Seed names a command.
func Seed() string {
	return exec.Command("true").Path
}
