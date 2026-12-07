package l0

import (
	"errors"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// RateLimitWindowMinuteMs is the kept calls-per-minute window.
	RateLimitWindowMinuteMs int64 = 60_000
	// MockDriftRecaptureThreshold is the kept drift rate above which a recapture is advised.
	MockDriftRecaptureThreshold = 0.2

	// SelectionSourceEnv marks a provider chosen by EXA_LLM_PROVIDER.
	SelectionSourceEnv = "env"
	// SelectionSourceConfig marks a provider chosen by the startup config or the default.
	SelectionSourceConfig = "config"

	mockSelectionStrictValue = "1"
)

var (
	// ErrProviderUnsupported reports a kept provider type that Go does not implement.
	ErrProviderUnsupported = errors.New("provider_unsupported")
	// ErrCaptureUnsupported reports a fixture capture request, which Go does not implement.
	ErrCaptureUnsupported = errors.New("capture_unsupported")
)

// registeredProviders returns the kept registry. Another name falls back to the mock.
func registeredProviders() []leaf.ProviderType {
	return []leaf.ProviderType{
		leaf.ProviderMock, leaf.ProviderOllama, leaf.ProviderAnthropic, leaf.ProviderOpenAI, leaf.ProviderOpenAIChat,
		leaf.ProviderGoogle, leaf.ProviderOpenRouter, leaf.ProviderClaudeCLI, leaf.ProviderOpenCodeCLI,
		leaf.ProviderCodexCLI,
	}
}

// portedProviders returns the registered providers that Go implements.
func portedProviders() []leaf.ProviderType {
	return []leaf.ProviderType{leaf.ProviderMock, leaf.ProviderOpenAIChat}
}

// SelectionEnv holds the boot environment values that select the provider. Absent differs from empty.
type SelectionEnv struct {
	Provider   schemas.Field[string] // EXA_LLM_PROVIDER
	Model      schemas.Field[string] // EXA_LLM_MODEL
	MockStrict schemas.Field[string] // MOCK_STRICT
	Capture    schemas.Field[string] // EXA_CAPTURE_FIXTURES_DIR
}

// MockSettings holds the resolved mock strategy, fixture directory and strict mode.
type MockSettings struct {
	Strategy    leaf.MockStrategy
	FixturesDir string
	Strict      bool
}

// ProviderSelection is the provider route that the daemon opens at boot.
type ProviderSelection struct {
	Provider leaf.ProviderType
	Model    string
	// ID is the kept provider id, with the effective mock strategy.
	ID       string
	Source   string
	FellBack bool
	Mock     MockSettings
}

// ResolveProviderSelection applies the kept selection order and refuses what Go cannot run.
func ResolveProviderSelection(ai *schemas.AiConfig, env SelectionEnv) (ProviderSelection, error) {
	name, source := requestedProvider(ai, env)
	selection := ProviderSelection{Provider: leaf.ProviderType(name), Source: source, Mock: mockSettings(ai, env)}
	if !slices.Contains(registeredProviders(), selection.Provider) {
		selection.Provider, selection.FellBack = leaf.ProviderMock, true
	}
	model, err := selectedModel(ai, env, selection.Provider)
	if err != nil {
		return ProviderSelection{}, err
	}
	if !slices.Contains(portedProviders(), selection.Provider) {
		return ProviderSelection{}, ErrProviderUnsupported
	}
	if env.Capture.IsSet() && env.Capture.Value != "" {
		return ProviderSelection{}, ErrCaptureUnsupported
	}
	selection.Model = model
	selection.ID = providerID(selection)
	return selection, nil
}

func requestedProvider(ai *schemas.AiConfig, env SelectionEnv) (name, source string) {
	if env.Provider.IsSet() && env.Provider.Value != "" {
		return strings.TrimSpace(strings.ToLower(env.Provider.Value)), SelectionSourceEnv
	}
	if ai != nil && ai.Provider != "" {
		return ai.Provider, SelectionSourceConfig
	}
	return string(leaf.ProviderMock), SelectionSourceConfig
}

func mockSettings(ai *schemas.AiConfig, env SelectionEnv) MockSettings {
	settings := MockSettings{Strategy: leaf.MockStrategy(leaf.DefaultMockStrategy)}
	var strict schemas.Field[bool]
	if ai != nil && ai.Mock != nil {
		settings.Strategy, strict = ai.Mock.Strategy, ai.Mock.Strict
		if ai.Mock.FixturesDir.IsSet() {
			settings.FixturesDir = ai.Mock.FixturesDir.Value
		}
	}
	if env.MockStrict.IsSet() {
		settings.Strict = env.MockStrict.Value == mockSelectionStrictValue
	} else {
		settings.Strict = strict.IsSet() && strict.Value
	}
	return settings
}

// selectedModel applies the kept model order and the kept compatible settings checks.
func selectedModel(ai *schemas.AiConfig, env SelectionEnv, provider leaf.ProviderType) (string, error) {
	var compatible *schemas.CompatibleChatOverride
	if ai != nil {
		compatible = ai.Compatible
	}
	if provider != leaf.ProviderOpenAIChat {
		if compatible != nil {
			return "", ErrCompatibleProfileMismatch
		}
		return firstModel(env.Model, configModel(ai), leaf.DefaultMockModel), nil
	}
	if compatible == nil || !compatible.Profile.IsSet() {
		return "", ErrCompatibleProfileMismatch
	}
	var inherited schemas.Field[string]
	if ai.Provider == string(leaf.ProviderOpenAIChat) {
		inherited = ai.Model
	}
	fallback, accepted := compatibleProfileModels(compatible.Profile.Value)
	model := firstModel(env.Model, firstField(compatible.Model, inherited), fallback)
	if accepted != nil && !slices.Contains(accepted, model) {
		return "", ErrCompatibleProfileMismatch
	}
	return model, nil
}

func configModel(ai *schemas.AiConfig) schemas.Field[string] {
	if ai == nil {
		return schemas.Absent[string]()
	}
	return ai.Model
}

func firstField(first, second schemas.Field[string]) schemas.Field[string] {
	if first.IsSet() {
		return first
	}
	return second
}

func firstModel(env, configured schemas.Field[string], fallback string) string {
	if chosen := firstField(env, configured); chosen.IsSet() {
		return chosen.Value
	}
	return fallback
}

func providerID(selection ProviderSelection) string {
	if selection.Provider != leaf.ProviderMock {
		return string(selection.Provider) + "-" + selection.Model
	}
	strategy := selection.Mock.Strategy
	if strategy == leaf.MockStrategyRecorded && selection.Mock.FixturesDir == "" {
		strategy = leaf.MockStrategyPattern
	}
	return string(leaf.ProviderMock) + "-" + string(strategy) + "-" + selection.Model
}
