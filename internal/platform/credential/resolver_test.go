package credential_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

func lookupSecretText(t *testing.T, res credential.LookupResult) string {
	t.Helper()
	var secret string
	if err := res.Secret.WithBytes(func(raw []byte) error {
		secret = string(raw)
		return nil
	}); err != nil {
		t.Fatalf("secret bytes: %v", err)
	}
	return secret
}

//nolint:gocognit,gocyclo // The resolver test checks environment, keychain, extra-name and refusal gates together.
func TestProfileResolverHonorsConfiguredOpenRouterKeyEnv(t *testing.T) {
	const (
		oldName = "OLD_OPENROUTER_KEY"
		newName = "MY_OPENROUTER_KEY"
		oldVal  = "sk-synthetic-old-openrouter-key"
		newVal  = "sk-synthetic-new-openrouter-key"
	)
	if credential.ValidCredentialName(oldName) {
		t.Fatal("custom OpenRouter key name must not be a fixed credential name")
	}
	t.Setenv(oldName, oldVal)
	t.Setenv(newName, "")
	t.Setenv(credential.EnvOpenAIAPIKey, "sk-synthetic-openai-decoy")
	boot := platform.SnapshotBootEnvironment(oldName, newName, credential.EnvOpenAIAPIKey)
	t.Setenv(oldName, "mutated-after-boot")
	t.Setenv(newName, "set-after-boot")

	env := credential.NewEnvSource(boot, oldName, newName, "bad name", "lowercase")
	result, err := env.Lookup(t.Context(), oldName)
	if err != nil || result.Source != credential.SourceEnvironment {
		t.Fatalf("env Lookup(%s) = %+v, %v", oldName, result, err)
	}
	if got := lookupSecretText(t, result); got != oldVal {
		t.Fatalf("env value = %q, want boot snapshot value", got)
	}
	if _, err = env.Lookup(t.Context(), newName); !errors.Is(err, credential.ErrNotFound) {
		t.Fatalf("post-boot value lookup = %v, want ErrNotFound", err)
	}
	for _, name := range []string{"bad name", "lowercase", "UNKNOWN_KEY"} {
		if _, err = env.Lookup(t.Context(), name); !errors.Is(err, credential.ErrUnavailable) {
			t.Fatalf("env Lookup(%q) = %v, want ErrUnavailable", name, err)
		}
	}

	chain := credential.NewResolverWithExtraNames([]string{oldName, newName, "bad name"}, env)
	result, err = chain.Lookup(t.Context(), oldName)
	if err != nil || lookupSecretText(t, result) != oldVal {
		t.Fatalf("chain Lookup(%s) = %+v, %v", oldName, result, err)
	}
	if _, err = chain.Lookup(t.Context(), "UNKNOWN_KEY"); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatalf("chain unknown lookup = %v, want ErrUnavailable", err)
	}
	unrelated := credential.NewResolver(env)
	if _, err = unrelated.Lookup(t.Context(), oldName); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatalf("unrelated NewResolver lookup = %v, want ErrUnavailable", err)
	}

	keychainSecret, err := credential.NewSecret(newVal)
	if err != nil {
		t.Fatal(err)
	}
	fallback := &countingSource{fn: func(_ context.Context, name string) (credential.LookupResult, error) {
		if name == newName {
			return credential.LookupResult{Secret: keychainSecret, Source: credential.SourceKeychain}, nil
		}
		return credential.LookupResult{Source: credential.SourceKeychain}, credential.ErrNotFound
	}}
	resolver := credential.NewProfileResolver(
		credential.NewEnvSource(boot, oldName, newName), fallback, oldName, newName, "bad name",
	)
	result, err = resolver.Lookup(t.Context(), oldName)
	if err != nil || result.Source != credential.SourceEnvironment || lookupSecretText(t, result) != oldVal {
		t.Fatalf("profile env lookup = %+v, %v", result, err)
	}
	result, err = resolver.Lookup(t.Context(), newName)
	if err != nil || result.Source != credential.SourceKeychain || lookupSecretText(t, result) != newVal {
		t.Fatalf("profile keychain lookup = %+v, %v", result, err)
	}
	if fallback.calls.Load() != 1 {
		t.Fatalf("fallback calls = %d, want 1", fallback.calls.Load())
	}
	if _, err = resolver.Lookup(t.Context(), "bad name"); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatalf("invalid extra lookup = %v, want ErrUnavailable", err)
	}
	if _, err = resolver.Lookup(t.Context(), "UNKNOWN_KEY"); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatalf("unknown profile name lookup = %v, want ErrUnavailable", err)
	}
	localResult, err := resolver.Lookup(t.Context(), credential.EnvCompatTestAPIKey)
	if !errors.Is(err, credential.ErrNotFound) || localResult.Source != credential.SourceEnvironment ||
		fallback.calls.Load() != 1 {
		t.Fatalf("local-test lookup = %+v, %v calls=%d", localResult, err, fallback.calls.Load())
	}

	unavailable := credential.NewProfileResolver(
		credential.NewEnvSource(boot, newName),
		unavailableTestSource{},
		newName,
	)
	if _, err = unavailable.Lookup(t.Context(), newName); !errors.Is(err, credential.ErrUnavailable) {
		t.Fatalf("unavailable keychain lookup = %v, want ErrUnavailable", err)
	}
	rendered := fmt.Sprintf("%v %#v %s", result.Secret, result.Secret, result.Secret)
	if strings.Contains(rendered, newVal) {
		t.Fatalf("secret rendered in formatting: %q", rendered)
	}
}

type unavailableTestSource struct{}

func (unavailableTestSource) Lookup(
	context.Context, string,
) (credential.LookupResult, error) {
	return credential.LookupResult{Source: credential.SourceKeychain}, credential.ErrUnavailable
}
