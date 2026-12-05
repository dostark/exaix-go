package runtime

import (
	"testing"

	"github.com/dostark/exaix-go/sdk"
)

func TestKnownRoles(t *testing.T) {
	for _, role := range []sdk.Role{sdk.RoleDaemon, sdk.RoleExactl, sdk.RoleAgent} {
		if err := (Bootstrap{}).Run(role); err != nil {
			t.Fatalf("role %q: %v", role, err)
		}
	}
}

func TestUnknownRole(t *testing.T) {
	if err := (Bootstrap{}).Run("unknown"); err == nil {
		t.Fatal("unknown role must fail")
	}
}
