// Package sdk defines the public contracts that editions and the runtime share.
package sdk

// Role is one process role the edition binary can dispatch.
type Role string

const (
	// RoleDaemon runs the daemon role.
	RoleDaemon Role = "daemon"
	// RoleExactl runs the CLI role.
	RoleExactl Role = "exactl"
)

// Runner is the public runtime entry point.
type Runner interface {
	Run(role Role) error
}
