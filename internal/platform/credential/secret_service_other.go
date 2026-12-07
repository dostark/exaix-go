//go:build !linux

package credential

import (
	"context"

	"github.com/dostark/exaix-go/internal/platform"
)

type unavailableKeychainSource struct{}

// NewKeychainSource returns an unavailable keychain source on non-Linux targets.
func NewKeychainSource(_ platform.BootEnvironment, _ uint32) Source {
	return unavailableKeychainSource{}
}

func (unavailableKeychainSource) Lookup(ctx context.Context, _ string) (LookupResult, error) {
	res := LookupResult{Source: SourceKeychain}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, ErrUnavailable
}
