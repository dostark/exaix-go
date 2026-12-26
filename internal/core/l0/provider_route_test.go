package l0

import (
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

//nolint:gocognit,gocyclo // The route plan matrix checks authored models, derived defaults and AI routes in one flow.
func TestResolveProviderRoutePlanExplicitModels(t *testing.T) {
	t.Parallel()

	t.Run("default-shaped explicit google entries refuse unported provider", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, `[system]
root = "/w"

[models.default]
provider = "google"
model = "gemini-3.8-flash"
timeout_ms = 45000

[models.fast]
provider = "google"
model = "gemini-3.8-flash"
timeout_ms = 45000

[models.local]
provider = "ollama"
model = "llama3.2"
`)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if !errors.Is(err, ErrProviderUnsupported) || len(plan.Chain) != 0 {
			t.Fatalf("plan = %+v, err = %v; want ErrProviderUnsupported", plan, err)
		}
	})

	t.Run("default-shaped explicit entries without timeouts stay authored", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, `[system]
root = "/w"

[models.default]
provider = "google"
model = "gemini-3.8-flash"

[models.fast]
provider = "google"
model = "gemini-3.8-flash"

[models.local]
provider = "ollama"
model = "llama3.2"
`)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if !errors.Is(err, ErrProviderUnsupported) || len(plan.Chain) != 0 {
			t.Fatalf("plan = %+v, err = %v; want ErrProviderUnsupported", plan, err)
		}
	})

	t.Run("explicit mock entry keeps authored fields", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, `[system]
root = "/w"

[ai]
provider = "mock"
model = "mock-model"

[models.default]
provider = "mock"
model = "mock-model"
timeout_ms = 45000
max_tokens = 1234
temperature = 0.2
base_url = "https://example.test/v1"

[models.fast]
provider = "mock"
model = "mock-model"
timeout_ms = 45000
max_tokens = 1234
temperature = 0.2
base_url = "https://example.test/v1"

[models.local]
provider = "ollama"
model = "llama3.2"
`)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		id := RouteID{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}
		if len(plan.Chain) != 1 || plan.Chain[0] != id {
			t.Fatalf("route plan chain = %+v, want %v", plan.Chain, id)
		}
		target := plan.Targets[id]
		if !target.TimeoutMs.IsSet() || target.TimeoutMs.Value != 45000 ||
			!target.MaxTokens.IsSet() || target.MaxTokens.Value != 1234 ||
			!target.Temperature.IsSet() || target.Temperature.Value != 0.2 ||
			!target.BaseURL.IsSet() || target.BaseURL.Value != "https://example.test/v1" {
			t.Fatalf("explicit mock target = %+v", target)
		}
	})

	t.Run("explicit openrouter entry keeps authored fields", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, `[system]
root = "/w"

[ai]
provider = "openrouter"
model = "openai/gpt-4o-mini"

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[models.default]
provider = "openrouter"
model = "openai/gpt-4o-mini"
timeout_ms = 45000
max_tokens = 1234

[models.fast]
provider = "openrouter"
model = "openai/gpt-4o-mini"
timeout_ms = 45000
max_tokens = 1234

[models.local]
provider = "ollama"
model = "llama3.2"
`)
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		id := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
		if len(plan.Chain) != 1 || plan.Chain[0] != id {
			t.Fatalf("route plan chain = %+v, want %v", plan.Chain, id)
		}
		target := plan.Targets[id]
		if !target.TimeoutMs.IsSet() || target.TimeoutMs.Value != 45000 ||
			!target.MaxTokens.IsSet() || target.MaxTokens.Value != 1234 ||
			target.OpenRouter.APIKeyEnv != "OPENROUTER_API_KEY" {
			t.Fatalf("explicit openrouter target = %+v", target)
		}
	})

	t.Run("decoder-derived defaults still select mock", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, "[system]\nroot = \"/w\"\n")
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if err != nil {
			t.Fatalf("ResolveProviderRoutePlan: %v", err)
		}
		id := RouteID{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}
		if len(plan.Chain) != 1 || plan.Chain[0] != id || plan.Source != SelectionSourceConfig {
			t.Fatalf("route plan = %+v, want default mock %v", plan, id)
		}
	})

	t.Run("decoder-derived AI entries still use the AI route", func(t *testing.T) {
		t.Parallel()
		cfg := decodeTestConfig(t, "[system]\nroot = \"/w\"\n[ai]\nprovider = \"google\"\n")
		plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
		if !errors.Is(err, ErrProviderUnsupported) || len(plan.Chain) != 0 {
			t.Fatalf("plan = %+v, err = %v; want ErrProviderUnsupported", plan, err)
		}
	})
}
