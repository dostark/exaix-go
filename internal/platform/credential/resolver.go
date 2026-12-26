package credential

import (
	"context"
	"errors"
	"slices"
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
	return name == EnvDeepSeekAPIKey || name == EnvOpenAIAPIKey || name == EnvOpenRouterAPIKey
}

// Resolver queries ordered credential sources and optionally gates fallback to remote-eligible names.
type Resolver struct {
	sources    []Source
	profiled   bool
	remoteOnly Source
	extraNames []string
}

// NewResolver queries sources in order and falls through only on ErrNotFound.
func NewResolver(sources ...Source) *Resolver {
	return NewResolverWithExtraNames(nil, sources...)
}

// NewResolverWithExtraNames queries sources in order and also allows the validated extra names.
func NewResolverWithExtraNames(extraKeyNames []string, sources ...Source) *Resolver {
	kept := make([]Source, 0, len(sources))
	for _, src := range sources {
		if src != nil {
			kept = append(kept, src)
		}
	}
	return &Resolver{sources: kept, extraNames: validExtraCredentialNames(extraKeyNames)}
}

func validExtraCredentialNames(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if validExtraCredentialName(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func validExtraCredentialName(name string) bool {
	if name == "" || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		ch := name[i]
		isUpper := ch >= 'A' && ch <= 'Z'
		isDigit := ch >= '0' && ch <= '9'
		if !isUpper && !isDigit && ch != '_' {
			return false
		}
	}
	return true
}

// NewProfileResolver keeps local-test environment-only while falling through to remoteFallback for remote profiles.
func NewProfileResolver(env, remoteFallback Source, extraKeyNames ...string) *Resolver {
	var base []Source
	if env != nil {
		base = []Source{env}
	}
	return &Resolver{
		sources: base, profiled: true, remoteOnly: remoteFallback,
		extraNames: validExtraCredentialNames(extraKeyNames),
	}
}

// usesRemote reports whether name may fall through to the remote-only source.
func (r *Resolver) usesRemote(name string) bool {
	if !r.profiled || r.remoteOnly == nil || name == EnvCompatTestAPIKey {
		return false
	}
	return ValidKeychainCredentialName(name) || slices.Contains(r.extraNames, name)
}

// Lookup resolves name across the configured sources, falling through only on ErrNotFound.
func (r *Resolver) Lookup(ctx context.Context, name string) (LookupResult, error) {
	if err := ctx.Err(); err != nil {
		return LookupResult{Source: SourceNone}, err
	}
	if !ValidCredentialName(name) && !slices.Contains(r.extraNames, name) {
		return LookupResult{Source: SourceNone}, ErrUnavailable
	}
	sources := r.sources
	if r.usesRemote(name) {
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
	boot       platform.BootEnvironment
	extraNames []string
}

// NewEnvSource builds a credential source over an immutable daemon boot environment snapshot.
func NewEnvSource(boot platform.BootEnvironment, extraKeyNames ...string) Source {
	return envSource{boot: boot, extraNames: validExtraCredentialNames(extraKeyNames)}
}

func (s envSource) Lookup(ctx context.Context, name string) (LookupResult, error) {
	res := LookupResult{Source: SourceEnvironment}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if !ValidCredentialName(name) && !slices.Contains(s.extraNames, name) {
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
