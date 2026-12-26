//go:build !linux

package credential

import (
	"context"

	"github.com/dostark/exaix-go/internal/platform"
)

// Keychain is unavailable on non-Linux targets.
type Keychain struct{}

var _ Source = (*Keychain)(nil)

// NewKeychainSource returns an unavailable keychain source on non-Linux targets.
func NewKeychainSource(_ platform.BootEnvironment, _ uint32, _ ...string) *Keychain {
	return &Keychain{}
}

// Lookup always returns ErrUnavailable on non-Linux targets.
func (*Keychain) Lookup(ctx context.Context, _ string) (LookupResult, error) {
	res := LookupResult{Source: SourceKeychain}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, ErrUnavailable
}

// LookupAttributes always returns ErrUnavailable on non-Linux targets.
func (*Keychain) LookupAttributes(
	ctx context.Context, _ AttributeQuery,
) (LookupResult, error) {
	res := LookupResult{Source: SourceKeychain}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, ErrUnavailable
}
