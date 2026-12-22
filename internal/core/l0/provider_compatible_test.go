package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const compatibleFixturePath = referenceFolder + "/compatible_chat.json"

type compatibleRouteCase struct {
	ID        string                     `json:"id"`
	Config    string                     `json:"config"`
	Go        *compatibleRouteProjection `json:"go_route"`
	Reference struct {
		Qualified compatibleRouteProjection `json:"qualified"`
	} `json:"reference"`
}

type compatibleRouteProjection struct {
	Reason           string `json:"reason"`
	Endpoint         string `json:"endpoint"`
	Origin           string `json:"origin"`
	Model            string `json:"model"`
	ProviderID       string `json:"provider_id"`
	KeyEnv           string `json:"key_env"`
	MaxResponseBytes int    `json:"max_response_bytes"`
	Credentials      []struct {
		Name   string `json:"name"`
		Source string `json:"source"`
	} `json:"credentials"`
}

func (tc compatibleRouteCase) expectedRoute() (compatibleRouteProjection, error) {
	if tc.Go != nil {
		return *tc.Go, nil
	}
	want := tc.Reference.Qualified
	if want.Reason != "" {
		return want, nil
	}
	if len(want.Credentials) != 1 || want.Credentials[0].Source != "environment" || want.Credentials[0].Name == "" {
		return compatibleRouteProjection{}, fmt.Errorf("invalid recorded credential projection for %s", tc.ID)
	}
	want.KeyEnv = want.Credentials[0].Name
	want.MaxResponseBytes = leaf.OpenaiCompatibleMaxResponseBytes
	return want, nil
}

type compatibleReferenceFixture struct {
	Suite           string                `json:"suite"`
	ReferenceParent string                `json:"reference_parent"`
	LockSHA256      string                `json:"lock_sha256"`
	Routes          []compatibleRouteCase `json:"routes"`
}

func TestResolveCompatibleRouteMatchesReference(t *testing.T) {
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	fixture := loadCompatibleReference(t, referenceTree)
	for _, test := range fixture.Routes {
		t.Run(test.ID, func(t *testing.T) {
			if err := replayCompatibleRoute(test); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func loadCompatibleReference(t *testing.T, tree fs.FS) compatibleReferenceFixture {
	t.Helper()
	raw, err := fs.ReadFile(tree, compatibleFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture compatibleReferenceFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	const (
		suite = "compatible-chat-v1"
		lock  = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
	)
	if fixture.Suite != suite || fixture.ReferenceParent != pinnedParent || fixture.LockSHA256 != lock {
		t.Fatal("wrong compatible chat provenance")
	}
	seen := make(map[string]bool)
	for _, test := range fixture.Routes {
		if _, present := seen[test.ID]; test.ID == "" || present {
			t.Fatalf("invalid or duplicate route ID %q", test.ID)
		}
		seen[test.ID] = true
	}
	required := []string{"local-defaults", "local-opt-in-required", "deepseek-pro-model", "deepseek-legacy-flash"}
	for _, id := range required {
		if !seen[id] {
			t.Fatalf("missing route case %s", id)
		}
	}
	return fixture
}

func replayCompatibleRoute(test compatibleRouteCase) error {
	cfg, err := schemas.DecodeConfig([]byte(test.Config), schemas.DefaultLimits())
	if err != nil {
		return fmt.Errorf("decode authored config: %w", err)
	}
	expected, expectErr := test.expectedRoute()
	if expectErr != nil {
		return expectErr
	}
	route, err := ResolveCompatibleRoute(cfg.AI)
	switch expected.Reason {
	case "profile_unsupported":
		if errors.Is(err, ErrCompatibleProfileUnsupported) && route == (CompatibleRoute{}) {
			return nil
		}
	case "profile_mismatch":
		if errors.Is(err, ErrCompatibleProfileMismatch) && route == (CompatibleRoute{}) {
			return nil
		}
	case "":
		want := CompatibleRoute{
			Kind: RouteKindCompatibleChat, Profile: cfg.AI.Compatible.Profile.Value,
			Endpoint: expected.Endpoint, Origin: expected.Origin,
			Model: expected.Model, ProviderID: expected.ProviderID, KeyEnv: expected.KeyEnv,
			MaxResponseBytes: expected.MaxResponseBytes,
		}
		if err == nil && route == want {
			return nil
		}
	default:
		return fmt.Errorf("unknown expected reason %q", expected.Reason)
	}
	if err != nil {
		return fmt.Errorf("route differs: expected %+v: %w", expected, err)
	}
	return fmt.Errorf("route differs: got %+v, want %+v", route, expected)
}

func TestResolveCompatibleRouteRefusesSelfHosted(t *testing.T) {
	ai := codecConfig(schemas.CompatibleProfileSelfHosted)
	ai.Compatible.Endpoint = schemas.Set("https://fixture.invalid/v1/chat/completions")
	ai.Compatible.Model = schemas.Set("fixture-model")
	ai.Model = schemas.Set("fixture-model")
	route, err := ResolveCompatibleRoute(&ai)
	if route != (CompatibleRoute{}) || !errors.Is(err, ErrCompatibleProfileUnsupported) {
		t.Fatalf("self-hosted route = %+v, %v", route, err)
	}
}

func TestResolveCompatibleRouteNormalizesPublicEndpoints(t *testing.T) {
	const pinned = "https://api.openai.com/v1/chat/completions"
	for _, endpoint := range []string{
		"https://API.OPENAI.COM:443/", "https://api.openai.com/v1/", pinned + "/",
	} {
		t.Run(endpoint, func(t *testing.T) {
			ai := codecConfig(schemas.CompatibleProfileOpenAI)
			ai.Compatible.Endpoint = schemas.Set(endpoint)
			ai.BaseURL = schemas.Set("https://api.openai.com/v1")
			route, err := ResolveCompatibleRoute(&ai)
			if err != nil || route.Endpoint != pinned || route.Origin != "https://api.openai.com" {
				t.Fatalf("normalized route = %+v, %v", route, err)
			}
		})
	}
}

func TestResolveCompatibleRouteRefusesPublicAliases(t *testing.T) {
	for _, raw := range []string{
		"http://api.openai.com/v1",
		"https://api.openai.com./v1",
		"https://api.openai.com/v1?",
		"https://api.openai.com/v1#",
		"https://api.openai.com/%761",
		"https://api.openai.com/v1//",
		"https://api.openai.com/v1/../v1",
		"https://user@api.openai.com/v1",
		"https://api.openai.com%2e/v1",
		"https://api.openaí.com/v1",
		"https://api.openai.com:/v1",
	} {
		t.Run(raw, func(t *testing.T) {
			ai := codecConfig(schemas.CompatibleProfileOpenAI)
			ai.Compatible.Endpoint = schemas.Set(raw)
			route, err := ResolveCompatibleRoute(&ai)
			if route != (CompatibleRoute{}) || !errors.Is(err, ErrCompatibleProfileMismatch) {
				t.Fatalf("unexpected route = %+v, %v", route, err)
			}
		})
	}
}

func TestResolveCompatibleRouteChecksPublicTupleOptions(t *testing.T) {
	for name, apply := range map[string]func(*schemas.AiConfig){
		"wrong requested model": func(ai *schemas.AiConfig) {
			ai.Model = schemas.Set("gpt-6-luna")
		},
		"wrong profile model": func(ai *schemas.AiConfig) {
			ai.Compatible.Model = schemas.Set("gpt-6-luna")
		},
		"null model": func(ai *schemas.AiConfig) {
			ai.Model = schemas.Null[string]()
		},
		"null endpoint": func(ai *schemas.AiConfig) {
			ai.Compatible.Endpoint = schemas.Null[string]()
		},
		"conflicting base": func(ai *schemas.AiConfig) {
			ai.BaseURL = schemas.Set("https://api.openai.com")
		},
		"credential override": func(ai *schemas.AiConfig) {
			ai.Compatible.KeyEnv = schemas.Set("DEEPSEEK_API_KEY")
		},
		"custom headers": func(ai *schemas.AiConfig) {
			ai.Compatible.Headers = map[string]string{"X-Fixture": "fixture"}
		},
		"null response cap": func(ai *schemas.AiConfig) {
			ai.Compatible.MaxResponseBytes = schemas.Null[int]()
		},
	} {
		t.Run(name, func(t *testing.T) {
			ai := codecConfig(schemas.CompatibleProfileDeepSeek)
			apply(&ai)
			route, err := ResolveCompatibleRoute(&ai)
			if route != (CompatibleRoute{}) || !errors.Is(err, ErrCompatibleProfileMismatch) {
				t.Fatalf("unexpected route = %+v, %v", route, err)
			}
		})
	}
}

const deepSeekConfig = "[system]\n"

func TestResolveCompatibleRouteDeepSeekModels(t *testing.T) {
	tests := map[string]struct {
		lines []string
		model string
	}{
		"default is flash":         {model: deepSeekFlashModel},
		"compatible model pro":     {lines: []string{`model = "deepseek-v4-pro"`}, model: deepSeekProModel},
		"compatible model flash":   {lines: []string{`model = "deepseek-flash"`}, model: deepSeekFlashModel},
		"legacy flash alias":       {lines: []string{`model = "deepseek-v4-flash"`}},
		"retired chat alias":       {lines: []string{`model = "deepseek-chat"`}},
		"compatible model wins":    {lines: []string{`model = "deepseek-v4-pro"`}, model: deepSeekProModel},
		"startup model pro":        {lines: nil, model: deepSeekProModel},
		"startup model not listed": {lines: nil},
	}
	startup := map[string]string{
		"compatible model wins":    `model = "deepseek-flash"`,
		"startup model pro":        `model = "deepseek-v4-pro"`,
		"startup model not listed": `model = "deepseek-reasoner"`,
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			config := deepSeekConfig + "[ai]\nprovider = \"openai-chat\"\n" + startup[name] +
				"\n[ai.compatible]\nprofile = \"deepseek\"\n" + strings.Join(test.lines, "\n") + "\n"
			cfg, err := schemas.DecodeConfig([]byte(config), schemas.DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			route, err := ResolveCompatibleRoute(cfg.AI)
			if test.model == "" {
				if !errors.Is(err, ErrCompatibleProfileMismatch) {
					t.Fatalf("route %+v, %v; want profile_mismatch", route, err)
				}
				return
			}
			if err != nil || route.Model != test.model || route.ProviderID != "openai-chat-"+test.model {
				t.Fatalf("route %+v, %v; want model %s", route, err, test.model)
			}
		})
	}
}
