package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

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
		Reason     string `json:"reason"`
		Model      string `json:"model"`
		ProviderID string `json:"provider_id"`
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
	reason, want := test.Reference.Reason, test.Reference
	if test.Go != nil {
		reason = test.Go.Reason
		want.Model, want.ProviderID = test.Go.Model, test.Go.ProviderID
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
	return compareSelection(got, want)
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

// selectionEnvOf reads recorded variables through the production reader and refuses a name it does not read.
func selectionEnvOf(values map[string]string) (SelectionEnv, error) {
	for name := range values {
		if !slices.Contains(SelectionEnvKeys(), name) {
			return SelectionEnv{}, fmt.Errorf("unmapped selection variable %s", name)
		}
	}
	return NewSelectionEnv(func(key string) (string, bool) {
		value, found := values[key]
		return value, found
	}), nil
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

func TestResolveProviderSelectionDeepSeekModels(t *testing.T) {
	config := deepSeekConfig + "[ai]\nprovider = \"openai-chat\"\n[ai.compatible]\nprofile = \"deepseek\"\n"
	cfg, err := schemas.DecodeConfig([]byte(config), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		env   SelectionEnv
		model string
	}{
		"default is flash":     {model: deepSeekFlashModel},
		"env selects pro":      {env: SelectionEnv{Model: schemas.Set(deepSeekProModel)}, model: deepSeekProModel},
		"env legacy alias":     {env: SelectionEnv{Model: schemas.Set("deepseek-v4-flash")}},
		"env empty model":      {env: SelectionEnv{Model: schemas.Set("")}},
		"env unlisted model":   {env: SelectionEnv{Model: schemas.Set("deepseek-reasoner")}},
		"env selects flash id": {env: SelectionEnv{Model: schemas.Set(deepSeekFlashModel)}, model: deepSeekFlashModel},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := ResolveProviderSelection(cfg.AI, test.env)
			if test.model == "" {
				if !errors.Is(err, ErrCompatibleProfileMismatch) || got != (ProviderSelection{}) {
					t.Fatalf("got %+v, %v; want profile_mismatch", got, err)
				}
				return
			}
			if err != nil || got.Model != test.model || got.ID != "openai-chat-"+test.model {
				t.Fatalf("got %+v, %v; want model %s", got, err, test.model)
			}
		})
	}
}

func TestResolveProviderSelectionMockSettings(t *testing.T) {
	tests := map[string]struct {
		config  string
		message string
		delay   time.Duration
	}{
		"defaults": {
			config: "[system]\n", message: DefaultMockErrorMessage, delay: leaf.MockDelayMs * time.Millisecond,
		},
		"configured": {
			config:  "[system]\n[ai]\n[ai.mock]\nstrategy = \"slow\"\nerror_message = \"boom\"\ndelay_ms = 7\n",
			message: "boom", delay: 7 * time.Millisecond,
		},
		"capped": {
			config:  "[system]\n[ai]\n[ai.mock]\ndelay_ms = 1e300\n",
			message: DefaultMockErrorMessage, delay: time.Duration(math.MaxInt64),
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			cfg, err := schemas.DecodeConfig([]byte(test.config), schemas.DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			got, err := ResolveProviderSelection(cfg.AI, SelectionEnv{})
			if err != nil || got.Mock.ErrorMessage != test.message || got.Mock.Delay != test.delay {
				t.Fatalf("got %+v, %v", got.Mock, err)
			}
		})
	}
}

func TestNewSelectionEnvKeepsAbsentAndEmptyApart(t *testing.T) {
	values := map[string]string{EnvLLMProvider: "", EnvMockStrict: "1"}
	env := NewSelectionEnv(func(key string) (string, bool) {
		value, found := values[key]
		return value, found
	})
	if !env.Provider.IsSet() || env.Provider.Value != "" || !env.MockStrict.IsSet() || env.MockStrict.Value != "1" ||
		env.Model.IsSet() || env.Capture.IsSet() {
		t.Fatalf("selection env = %+v", env)
	}
}

func namedChainConfig(t *testing.T, fallbackEnabled bool) schemas.Config {
	t.Helper()
	enabled := "true"
	if !fallbackEnabled {
		enabled = "false"
	}
	return decodeTestConfig(t, `[system]
root = "/w"

[agents]
default_model = "balanced"

[models.deepseek]
provider = "openai-chat"

[models.deepseek.compatible]
profile = "deepseek"

[models.openrouter]
provider = "openrouter"
model = "openai/gpt-4o-mini"

[provider_strategy]
fallback_enabled = `+enabled+`

[provider_strategy.fallback_chains]
balanced = ["deepseek", "openrouter"]
`)
}

//nolint:gocognit,gocyclo // The activation test checks the enabled chain and disabled single route together.
func TestNamedModelChainActivation(t *testing.T) {
	t.Parallel()

	t.Run("enabled chain activates in order and projects primary selection", func(t *testing.T) {
		t.Parallel()
		cfg := namedChainConfig(t, true)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		wantChain := []RouteID{
			{Provider: leaf.ProviderOpenAIChat, Model: "deepseek-flash"},
			{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel},
		}
		if !slices.Equal(plan.Chain, wantChain) || !plan.ActiveChain || plan.Name != "balanced" ||
			plan.Source != SelectionSourceConfig {
			t.Fatalf("route plan = %+v, want chain %+v", plan, wantChain)
		}
		if target := plan.Targets[wantChain[1]]; target.OpenRouter.APIKeyEnv != "OPENROUTER_API_KEY" ||
			target.OpenRouter.SiteName != "Exaix" {
			t.Fatalf("openrouter chain target = %+v", target)
		}
		selection := PrimarySelection(plan, cfg.AI, SelectionEnv{})
		if selection.Provider != leaf.ProviderOpenAIChat || selection.Model != "deepseek-flash" ||
			selection.ID != "openai-chat-deepseek-flash" || selection.Source != SelectionSourceConfig ||
			selection.RouteID != wantChain[0] || selection.FellBack {
			t.Fatalf("primary selection = %+v", selection)
		}
	})

	t.Run("disabled fallback resolves named model single route", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, `[system]
root = "/w"

[agents]
default_model = "balanced"

[models.balanced]
provider = "openrouter"
model = "openai/gpt-4o-mini"

[provider_strategy]
fallback_enabled = false
`)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
		if !slices.Equal(plan.Chain, []RouteID{want}) || plan.ActiveChain ||
			plan.Source != SelectionSourceConfig {
			t.Fatalf("route plan = %+v, want named model route %v", plan, want)
		}
	})
}

//nolint:gocognit // The fallback test checks the default entry, ai route and environment override together.
func TestNamedModelFallsBackToDefaultEntry(t *testing.T) {
	t.Parallel()

	t.Run("missing named entry uses models default", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, `[system]
root = "/w"

[agents]
default_model = "balanced"

[models.deepseek]
provider = "openai-chat"

[models.deepseek.compatible]
profile = "deepseek"

[models.default]
provider = "mock"
model = "default-mock"

[provider_strategy]
fallback_enabled = false

[provider_strategy.fallback_chains]
balanced = ["deepseek"]
`)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderMock, Model: "default-mock"}
		if !slices.Equal(plan.Chain, []RouteID{want}) || plan.Name != "balanced" {
			t.Fatalf("route plan = %+v, want default entry %v", plan, want)
		}
	})

	t.Run("missing default entry uses ai route", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, `[system]
root = "/w"

[agents]
default_model = "balanced"

[models.deepseek]
provider = "openai-chat"

[models.deepseek.compatible]
profile = "deepseek"

[ai]
provider = "mock"
model = "ai-model"

[provider_strategy]
fallback_enabled = false

[provider_strategy.fallback_chains]
balanced = ["deepseek"]
`)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderMock, Model: "ai-model"}
		if !slices.Equal(plan.Chain, []RouteID{want}) {
			t.Fatalf("route plan = %+v, want ai route %v", plan, want)
		}
	})

	t.Run("environment selects one route", func(t *testing.T) {
		t.Parallel()
		cfg := namedChainConfig(t, true)
		env := NewSelectionEnv(func(key string) (string, bool) {
			switch key {
			case EnvLLMProvider:
				return "openrouter", true
			case EnvLLMModel:
				return OpenRouterDefaultModel, true
			default:
				return "", false
			}
		})
		plan, err := ResolveProviderRoutePlan(cfg, env)
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
		if !slices.Equal(plan.Chain, []RouteID{want}) || plan.ActiveChain ||
			plan.Source != SelectionSourceEnv {
			t.Fatalf("route plan = %+v, want env route %v", plan, want)
		}
	})
}

func TestResolveProviderRoutePlanEnvOverride(t *testing.T) {
	t.Parallel()
	cfg := namedChainConfig(t, true)

	lookup := func(values map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) {
			value, ok := values[key]
			return value, ok
		}
	}
	overridden, err := ResolveProviderRoutePlan(cfg, NewSelectionEnv(lookup(map[string]string{
		EnvLLMProvider: "openrouter",
		EnvLLMModel:    OpenRouterDefaultModel,
	})))
	if err != nil {
		t.Fatalf("env route plan: %v", err)
	}
	want := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
	if !slices.Equal(overridden.Chain, []RouteID{want}) || overridden.ActiveChain ||
		overridden.Source != SelectionSourceEnv {
		t.Fatalf("env route plan = %+v, want single env override", overridden)
	}
	chain, err := ResolveProviderRoutePlan(cfg, NewSelectionEnv(lookup(map[string]string{})))
	if err != nil {
		t.Fatalf("chain route plan: %v", err)
	}
	if !chain.ActiveChain || len(chain.Chain) != 2 || chain.Chain[0].Provider != leaf.ProviderOpenAIChat ||
		chain.Chain[1].Provider != leaf.ProviderOpenRouter {
		t.Fatalf("chain route plan = %+v, want activated named chain", chain)
	}
}

func TestSelectionEnvIgnoresBaseURLAndTimeout(t *testing.T) {
	t.Parallel()
	cfg := decodeTestConfig(t, `[system]
root = "/w"

[ai]
provider = "openrouter"
model = "openai/gpt-4o-mini"
timeout_ms = 12000
max_tokens = 100

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"
`)
	baseEnv := NewSelectionEnv(func(string) (string, bool) { return "", false })
	env := NewSelectionEnv(func(key string) (string, bool) {
		values := map[string]string{
			"EXA_LLM_BASE_URL":   "https://evil.example/v1",
			"EXA_LLM_ENDPOINT":   "http://openrouter.ai.evil/api/v1/chat/completions",
			"EXA_LLM_TIMEOUT_MS": "1",
		}
		value, ok := values[key]
		return value, ok
	})
	if env != baseEnv {
		t.Fatalf("selection env changed by ignored keys: %+v", env)
	}
	for _, key := range SelectionEnvKeys() {
		if strings.HasPrefix(key, "EXA_LLM_BASE_URL") || strings.HasPrefix(key, "EXA_LLM_ENDPOINT") ||
			strings.HasPrefix(key, "EXA_LLM_TIMEOUT_MS") {
			t.Fatalf("selection env reads forbidden key %q", key)
		}
	}
	basePlan, err := ResolveProviderRoutePlan(cfg, baseEnv)
	if err != nil {
		t.Fatalf("base plan: %v", err)
	}
	plan, err := ResolveProviderRoutePlan(cfg, env)
	if err != nil {
		t.Fatalf("env plan: %v", err)
	}
	id := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
	if !slices.Equal(plan.Chain, basePlan.Chain) || plan.Source != basePlan.Source {
		t.Fatalf("plan changed by ignored env = %+v, base %+v", plan, basePlan)
	}
	target := plan.Targets[id]
	if !target.TimeoutMs.IsSet() || target.TimeoutMs.Value != 12000 {
		t.Fatalf("target timeout = %+v, want 12000", target.TimeoutMs)
	}
	route, err := ResolveSelectedRoute(cfg, plan, id)
	if err != nil {
		t.Fatalf("ResolveSelectedRoute: %v", err)
	}
	if route.Origin != OpenRouterOrigin || route.Endpoint != OpenRouterOrigin+OpenRouterChatPath {
		t.Fatalf("route escaped pinned endpoint: %+v", route)
	}
}

func quoteTargets(targets []string) string {
	quoted := make([]string, len(targets))
	for index, target := range targets {
		quoted[index] = fmt.Sprintf("%q", target)
	}
	return strings.Join(quoted, ", ")
}

func decodeChainConfig(t *testing.T, targets []string, extra string) schemas.Config {
	t.Helper()
	return decodeTestConfig(t, `[system]
root = "/w"

[agents]
default_model = "balanced"

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = [`+quoteTargets(targets)+`]

`+extra)
}

//nolint:gocognit,gocyclo // The route plan matrix checks every accepted built-in target in one flow.
func TestProviderRoutePlanRejectsUnsupportedTargetsAtRuntime(t *testing.T) {
	t.Parallel()

	t.Run("built-in unported providers produce skip targets", func(t *testing.T) {
		t.Parallel()
		for _, target := range []string{"anthropic", "google", "ollama", "vertex-ai", "openai"} {
			t.Run(target, func(t *testing.T) {
				t.Parallel()
				cfg := decodeChainConfig(t, []string{"mock", target}, "")
				plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
				if err != nil {
					t.Fatalf("ResolveProviderRoutePlan: %v", err)
				}
				provider := leaf.ProviderType(target)
				want := RouteID{Provider: provider, Model: target + "-model"}
				if !slices.Equal(plan.Chain, []RouteID{
					{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}, want,
				}) || !plan.ActiveChain {
					t.Fatalf("route plan = %+v, want unported target %v", plan, want)
				}
				if targetEntry := plan.Targets[want]; targetEntry.Provider != provider ||
					targetEntry.Model != want.Model {
					t.Fatalf("target = %+v, want provider %s model %s", targetEntry, provider, want.Model)
				}
			})
		}
	})

	t.Run("openai model key keeps authored model", func(t *testing.T) {
		t.Parallel()
		cfg := decodeChainConfig(t, []string{"mock", "openai"},
			"[models.openai]\nprovider = \"openai\"\nmodel = \"gpt-5\"\n")
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderOpenAI, Model: "gpt-5"}
		if !slices.Equal(plan.Chain, []RouteID{
			{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}, want,
		}) {
			t.Fatalf("route plan = %+v, want authored openai target %v", plan, want)
		}
	})

	t.Run("built-in default resolves models default entry", func(t *testing.T) {
		t.Parallel()
		cfg := decodeChainConfig(t, []string{"mock", "default"},
			"[models.default]\nprovider = \"mock\"\nmodel = \"default-mock\"\n")
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderMock, Model: "default-mock"}
		if !slices.Equal(plan.Chain, []RouteID{
			{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}, want,
		}) {
			t.Fatalf("route plan = %+v, want models default %v", plan, want)
		}
	})

	t.Run("built-in default resolves ai route", func(t *testing.T) {
		t.Parallel()
		cfg := decodeChainConfig(t, []string{"mock", "default"},
			"[ai]\nprovider = \"openrouter\"\nmodel = \"openai/gpt-4o-mini\"\n")
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
		if !slices.Equal(plan.Chain, []RouteID{
			{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}, want,
		}) {
			t.Fatalf("route plan = %+v, want ai route %v", plan, want)
		}
	})

	t.Run("built-in default resolves mock when no ai exists", func(t *testing.T) {
		t.Parallel()
		cfg := decodeChainConfig(t, []string{"openrouter", "default"}, "")
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		wantDefault := RouteID{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}
		wantOpenRouter := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
		if !slices.Equal(plan.Chain, []RouteID{wantOpenRouter, wantDefault}) {
			t.Fatalf("route plan = %+v, want default mock %v", plan, wantDefault)
		}
	})

	t.Run("built-in openrouter resolves default model and options", func(t *testing.T) {
		t.Parallel()
		cfg := decodeChainConfig(t, []string{"mock", "openrouter"},
			"[ai_openrouter]\napi_key_env = \"OPENROUTER_API_KEY\"\n")
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
		if !slices.Equal(plan.Chain, []RouteID{
			{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}, want,
		}) {
			t.Fatalf("route plan = %+v, want openrouter route %v", plan, want)
		}
		if target := plan.Targets[want]; target.OpenRouter.APIKeyEnv != "OPENROUTER_API_KEY" {
			t.Fatalf("openrouter target = %+v", target)
		}
	})

	t.Run("deepseek model key resolves compatible route", func(t *testing.T) {
		t.Parallel()
		cfg := decodeChainConfig(t, []string{"mock", "deepseek"},
			"[models.deepseek]\nprovider = \"openai-chat\"\n"+
				"[models.deepseek.compatible]\nprofile = \"deepseek\"\n")
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		want := RouteID{Provider: leaf.ProviderOpenAIChat, Model: "deepseek-flash"}
		if !slices.Equal(plan.Chain, []RouteID{
			{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}, want,
		}) {
			t.Fatalf("route plan = %+v, want deepseek route %v", plan, want)
		}
	})

	t.Run("deepseek without model entry fails config decode", func(t *testing.T) {
		t.Parallel()
		raw := `[system]
root = "/w"
[agents]
default_model = "balanced"
[provider_strategy]
fallback_enabled = true
[provider_strategy.fallback_chains]
balanced = ["mock", "deepseek"]
`
		if _, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits()); err == nil ||
			!strings.Contains(err.Error(), "unknown fallback target") {
			t.Fatalf("decode error = %v, want unknown fallback target", err)
		}
	})

	t.Run("nested chain keys flatten", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, `[system]
root = "/w"
[agents]
default_model = "outer"
[provider_strategy]
fallback_enabled = true
[provider_strategy.fallback_chains]
outer = ["mock", "inner"]
inner = ["openrouter"]
`)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		wantChain := []RouteID{
			{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel},
			{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel},
		}
		if !slices.Equal(plan.Chain, wantChain) || !plan.ActiveChain || plan.Name != "outer" {
			t.Fatalf("route plan = %+v, want flattened chain %v", plan, wantChain)
		}
	})

	t.Run("model key target without required model is refused", func(t *testing.T) {
		t.Parallel()
		cfg := decodeChainConfig(t, []string{"mock", "deepseek"},
			"[models.deepseek]\nprovider = \"openai-chat\"\n"+
				"[models.deepseek.compatible]\nprofile = \"deepseek\"\n")
		cfg.Models["bad"] = schemas.NamedModelConfig{Provider: string(leaf.ProviderOpenAI)}
		cfg.ProviderStrategy.FallbackChains["balanced"] = []string{"mock", "bad"}
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if !errors.Is(err, ErrProviderUnsupported) || len(plan.Chain) != 0 {
			t.Fatalf("plan = %+v, err = %v, want ErrProviderUnsupported", plan, err)
		}
	})
}

func TestProviderSelectionWithoutFixtures(t *testing.T) {
	ai := &schemas.AiConfig{Mock: &schemas.MockConfig{
		Strategy: leaf.MockStrategyRecorded, FixturesDir: schemas.Set("fixtures"),
	}}
	selection, err := ResolveProviderSelection(ai, SelectionEnv{})
	if err != nil {
		t.Fatal(err)
	}
	empty := selection.WithoutFixtures()
	if selection.ID != "mock-recorded-mock-model" || empty.ID != "mock-pattern-mock-model" ||
		empty.EffectiveMockStrategy() != leaf.MockStrategyPattern || selection.Mock.FixturesDir != "fixtures" {
		t.Fatalf("selection %q, without fixtures %q", selection.ID, empty.ID)
	}
}
