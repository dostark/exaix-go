package credential

import (
	"context"
	"slices"
	"time"
)

const (
	// EnvDBusSessionBusAddress names the session bus socket variable snapshotted at daemon boot.
	EnvDBusSessionBusAddress = "DBUS_SESSION_BUS_ADDRESS"
	// DefaultCredentialLookupTimeout bounds the complete Secret Service lookup, setup, and cleanup.
	DefaultCredentialLookupTimeout = 5 * time.Second
	// KeychainServiceName is the fixed Secret Service attribute identifying Exaix items.
	KeychainServiceName = "exaix"
)

type profileResolver struct {
	localOnly   Source
	remoteChain Source
	extraNames  []string
}

// ValidKeychainCredentialName reports whether name is eligible for OS keychain lookup.
func ValidKeychainCredentialName(name string) bool {
	switch name {
	case EnvDeepSeekAPIKey, EnvOpenAIAPIKey, EnvOpenRouterAPIKey:
		return true
	default:
		return false
	}
}

// NewProfileResolver keeps local-test environment-only while falling through to remoteFallback for remote profiles.
func NewProfileResolver(env, remoteFallback Source, extraKeyNames ...string) Source {
	extraNames := validExtraCredentialNames(extraKeyNames)
	return profileResolver{
		localOnly:   NewResolver(env),
		remoteChain: NewResolverWithExtraNames(extraNames, env, remoteFallback),
		extraNames:  extraNames,
	}
}

func (r profileResolver) Lookup(ctx context.Context, name string) (LookupResult, error) {
	if err := ctx.Err(); err != nil {
		return LookupResult{Source: SourceNone}, err
	}
	if name == EnvCompatTestAPIKey {
		return r.localOnly.Lookup(ctx, name)
	}
	if ValidKeychainCredentialName(name) || slices.Contains(r.extraNames, name) {
		return r.remoteChain.Lookup(ctx, name)
	}
	return LookupResult{Source: SourceNone}, ErrUnavailable
}
