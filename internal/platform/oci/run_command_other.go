//go:build !linux

package oci

import (
	"context"

	"github.com/dostark/exaix-go/internal/attempt"
)

// RunCommand refuses non-Linux targets with attempt.ErrUnsupportedProfile.
func (a *Adapter) RunCommand(_ context.Context, _ CommandRunSpec) (CommandRunResult, error) {
	return CommandRunResult{}, attempt.ErrUnsupportedProfile
}
