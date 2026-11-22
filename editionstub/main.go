// Command editionstub proves that a separate module can import the public surface.
//
// Boundary: edition stub. It is a separate module that imports only the public sdk and runtime packages.
package main

import (
	"fmt"

	"github.com/dostark/exaix-go/runtime"
	"github.com/dostark/exaix-go/sdk"
)

func main() {
	if err := (runtime.Bootstrap{}).Run(sdk.RoleExactl); err != nil {
		panic(err)
	}
	fmt.Println("edition stub ok")
}
