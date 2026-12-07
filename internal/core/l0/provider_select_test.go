package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	mockProviderSuite = "mock-provider-v1"
	mockProviderLock  = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
	selectionFixture  = referenceFolder + "/provider_selection.json"
	mockFixture       = referenceFolder + "/mock_provider.json"
	rateFixture       = referenceFolder + "/rate_limit.json"
)

type mockProviderProvenance struct {
	Suite           string `json:"suite"`
	ReferenceParent string `json:"reference_parent"`
	LockSHA256      string `json:"lock_sha256"`
}

type selectionReferenceFixture struct {
	mockProviderProvenance
	RegisteredProviders []string        `json:"registered_providers"`
	PortedProviders     []string        `json:"ported_providers"`
	Cases               []selectionCase `json:"cases"`
}

type selectionCase struct {
	ID        string             `json:"id"`
	Config    string             `json:"config"`
	Env       map[string]string  `json:"env"`
	Reference selectionReference `json:"reference"`
	Go        *struct {
		Reason string `json:"reason"`
	} `json:"go"`
}

type selectionReference struct {
	Reason     string `json:"reason"`
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	Source     string `json:"source"`
	ProviderID string `json:"provider_id"`
	FellBack   bool   `json:"fell_back"`
	Mock       struct {
		Strategy    string  `json:"strategy"`
		FixturesDir *string `json:"fixtures_dir"`
		Strict      bool    `json:"strict"`
	} `json:"mock"`
}

// loadMockProviderReference verifies the manifest and the suite provenance, then decodes one fixture file.
func loadMockProviderReference(t *testing.T, path string, out any) {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, path)
	if err != nil {
		t.Fatal(err)
	}
	var provenance mockProviderProvenance
	if err := json.Unmarshal(raw, &provenance); err != nil {
		t.Fatal(err)
	}
	if provenance.Suite != mockProviderSuite || provenance.ReferenceParent != pinnedParent ||
		provenance.LockSHA256 != mockProviderLock {
		t.Fatalf("%s: wrong mock provider provenance", path)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatal(err)
	}
}

func TestResolveProviderSelectionMatchesReference(t *testing.T) {
	var fixture selectionReferenceFixture
	loadMockProviderReference(t, selectionFixture, &fixture)
	if !sameProviders(registeredProviders(), fixture.RegisteredProviders) ||
		!sameProviders(portedProviders(), fixture.PortedProviders) {
		t.Fatalf("registered %v and ported %v differ from the reference", registeredProviders(), portedProviders())
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("no recorded selection cases")
	}
	for _, test := range fixture.Cases {
		t.Run(test.ID, func(t *testing.T) {
			if err := replaySelection(test); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func sameProviders(got []leaf.ProviderType, want []string) bool {
	names := make([]string, 0, len(got))
	for _, provider := range got {
		names = append(names, string(provider))
	}
	return slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(want)))
}

func replaySelection(test selectionCase) error {
	cfg, err := schemas.DecodeConfig([]byte(test.Config), schemas.DefaultLimits())
	if err != nil {
		return fmt.Errorf("decode authored config: %w", err)
	}
	env, err := selectionEnvOf(test.Env)
	if err != nil {
		return err
	}
	got, err := ResolveProviderSelection(cfg.AI, env)
	reason := test.Reference.Reason
	if test.Go != nil {
		reason = test.Go.Reason
	}
	if reason != "" {
		if selectionReason(err) != reason || got != (ProviderSelection{}) {
			return fmt.Errorf("got %+v, %w; want refusal %s", got, err, reason)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("unexpected refusal: %w", err)
	}
	return compareSelection(got, test.Reference)
}

func compareSelection(got ProviderSelection, want selectionReference) error {
	fixturesDir := ""
	if want.Mock.FixturesDir != nil {
		fixturesDir = *want.Mock.FixturesDir
	}
	if string(got.Provider) != want.Provider || got.Model != want.Model || got.Source != want.Source ||
		got.ID != want.ProviderID || got.FellBack != want.FellBack ||
		string(got.Mock.Strategy) != want.Mock.Strategy || got.Mock.FixturesDir != fixturesDir ||
		got.Mock.Strict != want.Mock.Strict {
		return fmt.Errorf("selection = %+v, reference %+v", got, want)
	}
	return nil
}

func selectionEnvOf(values map[string]string) (SelectionEnv, error) {
	var env SelectionEnv
	for name, value := range values {
		field := schemas.Set(value)
		switch name {
		case "EXA_LLM_PROVIDER":
			env.Provider = field
		case "EXA_LLM_MODEL":
			env.Model = field
		case "MOCK_STRICT":
			env.MockStrict = field
		case "EXA_CAPTURE_FIXTURES_DIR":
			env.Capture = field
		default:
			return SelectionEnv{}, fmt.Errorf("unmapped selection variable %s", name)
		}
	}
	return env, nil
}

func selectionReason(err error) string {
	for _, known := range []error{ErrProviderUnsupported, ErrCaptureUnsupported, ErrCompatibleProfileMismatch} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return ""
}

func TestResolveProviderSelectionRefusesUnported(t *testing.T) {
	deepseek := &schemas.AiConfig{
		Provider:   string(leaf.ProviderOpenAIChat),
		Mock:       &schemas.MockConfig{Strategy: leaf.MockStrategyRecorded},
		Compatible: &schemas.CompatibleChatOverride{Profile: schemas.Set(schemas.CompatibleProfileDeepSeek)},
	}
	tests := map[string]struct {
		ai   *schemas.AiConfig
		env  SelectionEnv
		want error
	}{
		"env anthropic":    {env: SelectionEnv{Provider: schemas.Set("anthropic")}, want: ErrProviderUnsupported},
		"env google":       {env: SelectionEnv{Provider: schemas.Set("Google")}, want: ErrProviderUnsupported},
		"env ollama":       {env: SelectionEnv{Provider: schemas.Set(" ollama ")}, want: ErrProviderUnsupported},
		"config anthropic": {ai: &schemas.AiConfig{Provider: "anthropic"}, want: ErrProviderUnsupported},
		"capture with mock": {
			env:  SelectionEnv{Capture: schemas.Set("captured")},
			want: ErrCaptureUnsupported,
		},
		"capture with compatible": {
			ai:   deepseek,
			env:  SelectionEnv{Capture: schemas.Set("captured")},
			want: ErrCaptureUnsupported,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := ResolveProviderSelection(test.ai, test.env)
			if !errors.Is(err, test.want) || got != (ProviderSelection{}) {
				t.Fatalf("got %+v, %v; want %v", got, err, test.want)
			}
		})
	}
	t.Run("empty capture keeps the mock", func(t *testing.T) {
		got, err := ResolveProviderSelection(nil, SelectionEnv{Capture: schemas.Set("")})
		if err != nil || got.Provider != leaf.ProviderMock {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
}

func TestProviderWindowAndDriftConstantsMatchReference(t *testing.T) {
	var mock struct {
		Constants struct {
			DriftThreshold float64 `json:"drift_recapture_threshold"`
		} `json:"constants"`
	}
	loadMockProviderReference(t, mockFixture, &mock)
	var rate struct {
		Constants struct {
			MinuteMs int64 `json:"window_minute_ms"`
		} `json:"constants"`
	}
	loadMockProviderReference(t, rateFixture, &rate)
	if MockDriftRecaptureThreshold != mock.Constants.DriftThreshold ||
		RateLimitWindowMinuteMs != rate.Constants.MinuteMs {
		t.Fatalf("drift %v, minute %v; reference %+v, %+v", MockDriftRecaptureThreshold, RateLimitWindowMinuteMs,
			mock.Constants, rate.Constants)
	}
}
