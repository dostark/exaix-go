package credential

import (
	"context"
	"errors"
	"time"

	"github.com/dostark/exaix-go/internal/platform"
)

const (
	// EnvDBusSessionBusAddress names the session bus socket variable snapshotted at daemon boot.
	EnvDBusSessionBusAddress = "DBUS_SESSION_BUS_ADDRESS"
	// DefaultCredentialLookupTimeout bounds the complete Secret Service lookup, setup, and cleanup.
	DefaultCredentialLookupTimeout = 5 * time.Second
	// KeychainServiceName is the fixed Secret Service attribute identifying Exaix items.
	KeychainServiceName = "exaix"
)

// ValidKeychainCredentialName reports whether name is eligible for OS keychain lookup.
func ValidKeychainCredentialName(name string) bool {
	return name == EnvDeepSeekAPIKey || name == EnvOpenAIAPIKey
}

// Resolver queries ordered credential sources and optionally gates fallback to remote-eligible names.
type Resolver struct {
	sources    []Source
	profiled   bool
	remoteOnly Source
}

// NewResolver queries sources in order and falls through only on ErrNotFound.
func NewResolver(sources ...Source) *Resolver {
	kept := make([]Source, 0, len(sources))
	for _, src := range sources {
		if src != nil {
			kept = append(kept, src)
		}
	}
	return &Resolver{sources: kept}
}

// NewProfileResolver keeps local-test environment-only while falling through to remoteFallback for remote profiles.
func NewProfileResolver(env, remoteFallback Source) *Resolver {
	var base []Source
	if env != nil {
		base = []Source{env}
	}
	return &Resolver{sources: base, profiled: true, remoteOnly: remoteFallback}
}

// Lookup resolves name across the configured sources, falling through only on ErrNotFound.
func (r *Resolver) Lookup(ctx context.Context, name string) (LookupResult, error) {
	if err := ctx.Err(); err != nil {
		return LookupResult{Source: SourceNone}, err
	}
	if !ValidCredentialName(name) {
		return LookupResult{Source: SourceNone}, ErrUnavailable
	}
	sources := r.sources
	if r.profiled && ValidKeychainCredentialName(name) && r.remoteOnly != nil {
		sources = append(append([]Source(nil), sources...), r.remoteOnly)
	}
	if len(sources) == 0 {
		return LookupResult{Source: SourceNone}, ErrNotFound
	}
	last := LookupResult{Source: SourceNone}
	for _, src := range sources {
		if err := ctx.Err(); err != nil {
			return last, err
		}
		res, err := src.Lookup(ctx, name)
		if err == nil {
			if res.Secret.IsZero() {
				return LookupResult{Source: res.Source}, ErrUnavailable
			}
			return res, nil
		}
		if errors.Is(err, ErrNotFound) {
			last = LookupResult{Source: res.Source}
			continue
		}
		return LookupResult{Source: res.Source}, err
	}
	return last, ErrNotFound
}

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
