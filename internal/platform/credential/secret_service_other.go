//go:build !linux

package credential

import (
	"context"

	"github.com/dostark/exaix-go/internal/platform"
)

type unavailableKeychainSource struct{}

var _ KeychainSource = unavailableKeychainSource{}

// NewKeychainSource returns an unavailable keychain source on non-Linux targets.
func NewKeychainSource(_ platform.BootEnvironment, _ uint32, _ ...string) KeychainSource {
	return unavailableKeychainSource{}
}

func (unavailableKeychainSource) Lookup(ctx context.Context, _ string) (LookupResult, error) {
	res := LookupResult{Source: SourceKeychain}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, ErrUnavailable
}

func (unavailableKeychainSource) LookupAttributes(
	ctx context.Context, _ AttributeQuery,
) (LookupResult, error) {
	res := LookupResult{Source: SourceKeychain}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, ErrUnavailable
}
