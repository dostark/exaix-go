// Command exaix is the feasibility role-dispatch stub.
//
// Boundary: command. It reads the role from the arguments and dispatches it through the runtime package.
package main

import (
	"fmt"
	"os"

	"github.com/dostark/exaix-go/runtime"
	"github.com/dostark/exaix-go/sdk"
)

const (
	expectedArgs = 2
	exitUsage    = 2
	exitFailure  = 1
)

func main() {
	if len(os.Args) != expectedArgs {
		fmt.Fprintln(os.Stderr, "usage: exaix <daemon|exactl>")
		os.Exit(exitUsage)
	}
	if err := (runtime.Bootstrap{}).Run(sdk.Role(os.Args[1])); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailure)
	}
}
