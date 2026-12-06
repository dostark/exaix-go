package credential

import (
	"context"

	"github.com/dostark/exaix-go/internal/platform"
)

type envSource struct {
	boot platform.BootEnvironment
}

// NewEnvSource builds a credential source over an immutable daemon boot environment snapshot.
func NewEnvSource(boot platform.BootEnvironment) Source {
	return envSource{boot: boot}
}

func (s envSource) Lookup(ctx context.Context, name string) (LookupResult, error) {
	res := LookupResult{Source: SourceEnvironment}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if !ValidCredentialName(name) {
		return res, ErrUnavailable
	}
	raw, found := s.boot.Lookup(name)
	if !found || raw == "" {
		return res, ErrNotFound
	}
	secret, err := NewSecret(raw)
	if err != nil {
		return res, ErrUnavailable
	}
	res.Secret = secret
	return res, nil
}
