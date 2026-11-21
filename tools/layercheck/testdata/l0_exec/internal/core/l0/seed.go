package l0

import "os/exec"

// Seed runs a command.
func Seed(name string) error {
	return exec.Command(name).Run()
}
