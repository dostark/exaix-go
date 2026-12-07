package credential_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

type countingSource struct {
	calls atomic.Int32
	fn    func(ctx context.Context, name string) (credential.LookupResult, error)
}

func (s *countingSource) Lookup(ctx context.Context, name string) (credential.LookupResult, error) {
	s.calls.Add(1)
	return s.fn(ctx, name)
}

func TestResolverPrefersEnvironment(t *testing.T) {
	keychainSecret, err := credential.NewSecret("sk-from-keychain-9988")
	if err != nil {
		t.Fatal(err)
	}
	fallback := &countingSource{
		fn: func(_ context.Context, _ string) (credential.LookupResult, error) {
			return credential.LookupResult{
				Secret: keychainSecret,
				Source: credential.SourceKeychain,
			}, nil
		},
	}

	t.Setenv(credential.EnvOpenAIAPIKey, "sk-from-env-1122")
	t.Setenv(credential.EnvDeepSeekAPIKey, "")
	t.Setenv(credential.EnvCompatTestAPIKey, "")
	boot := platform.SnapshotBootEnvironment(
		credential.EnvOpenAIAPIKey, credential.EnvDeepSeekAPIKey, credential.EnvCompatTestAPIKey,
	)
	resolver := credential.NewProfileResolver(credential.NewEnvSource(boot), fallback)

	envRes, err := resolver.Lookup(t.Context(), credential.EnvOpenAIAPIKey)
	if err != nil || envRes.Source != credential.SourceEnvironment || fallback.calls.Load() != 0 {
		t.Fatalf("env hit = %+v, err=%v, fallback calls=%d", envRes, err, fallback.calls.Load())
	}

	kcRes, err := resolver.Lookup(t.Context(), credential.EnvDeepSeekAPIKey)
	if err != nil || kcRes.Source != credential.SourceKeychain || fallback.calls.Load() != 1 {
		t.Fatalf("remote fallback = %+v, err=%v, fallback calls=%d", kcRes, err, fallback.calls.Load())
	}

	localRes, err := resolver.Lookup(t.Context(), credential.EnvCompatTestAPIKey)
	if !errors.Is(err, credential.ErrNotFound) || localRes.Source != credential.SourceEnvironment ||
		fallback.calls.Load() != 1 {
		t.Fatalf("local-test must remain env-only: res=%+v err=%v calls=%d", localRes, err, fallback.calls.Load())
	}

	t.Setenv(credential.EnvOpenAIAPIKey, "invalid with space")
	badBoot := platform.SnapshotBootEnvironment(credential.EnvOpenAIAPIKey)
	badResolver := credential.NewProfileResolver(credential.NewEnvSource(badBoot), fallback)
	badRes, err := badResolver.Lookup(t.Context(), credential.EnvOpenAIAPIKey)
	if !errors.Is(err, credential.ErrUnavailable) || badRes.Source != credential.SourceEnvironment ||
		fallback.calls.Load() != 1 {
		t.Fatalf("invalid env key fell through: res=%+v err=%v calls=%d", badRes, err, fallback.calls.Load())
	}
}
