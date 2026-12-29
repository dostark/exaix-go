//go:build !linux

package prefetch

import (
	"context"

	"github.com/dostark/exaix-go/internal/attempt"
)

// Prefetch refuses non-Linux targets with attempt.ErrUnsupportedProfile.
func (a *Adapter) Prefetch(_ context.Context, _ Request) (Result, error) {
	return Result{}, attempt.ErrUnsupportedProfile
}
