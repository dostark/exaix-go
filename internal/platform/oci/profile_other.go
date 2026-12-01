//go:build !linux

package oci

import (
	"context"

	"github.com/dostark/exaix-go/internal/attempt"
)

func (a *Adapter) attestHostProfile(
	_ context.Context, preferred attempt.BackendKind,
) (attempt.ProfileAttestation, error) {
	return attempt.ProfileAttestation{
		Backend:      preferred,
		ProfileClass: attempt.ProfileClassUnsupported,
		Qualified:    false,
		Reasons:      []string{attempt.ReasonUnsupportedProfile},
	}, nil
}
