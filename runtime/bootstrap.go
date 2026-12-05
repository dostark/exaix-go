// Package runtime wires the public roles for an edition binary.
//
// Boundary: public. It imports the sdk package and the standard library and composes the roles of an edition.
package runtime

import (
	"fmt"

	"github.com/dostark/exaix-go/sdk"
)

// Bootstrap dispatches one role.
type Bootstrap struct{}

// Run dispatches a known role and rejects an unknown one.
func (Bootstrap) Run(role sdk.Role) error {
	switch role {
	case sdk.RoleDaemon, sdk.RoleExactl, sdk.RoleAgent:
		return nil
	default:
		return fmt.Errorf("unknown role %q", role)
	}
}
