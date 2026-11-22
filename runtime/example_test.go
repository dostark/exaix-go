package runtime_test

import (
	"fmt"

	"github.com/dostark/exaix-go/runtime"
	"github.com/dostark/exaix-go/sdk"
)

func ExampleBootstrap_Run() {
	runner := runtime.Bootstrap{}
	fmt.Println("exactl accepted:", runner.Run(sdk.RoleExactl) == nil)
	fmt.Println("unknown rejected:", runner.Run("unknown") != nil)
	// Output:
	// exactl accepted: true
	// unknown rejected: true
}
