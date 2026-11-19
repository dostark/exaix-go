// Command exaix is the feasibility role-dispatch stub.
package main

import (
	"fmt"
	"os"

	"github.com/dostark/exaix-go/runtime"
	"github.com/dostark/exaix-go/sdk"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: exaix <daemon|exactl>")
		os.Exit(2)
	}
	if err := (runtime.Bootstrap{}).Run(sdk.Role(os.Args[1])); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
