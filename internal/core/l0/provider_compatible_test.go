package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

const compatibleFixturePath = referenceFolder + "/compatible_chat.json"

type compatibleRouteCase struct {
	ID     string `json:"id"`
	Config string `json:"config"`
	Go     *struct {
		Reason           string `json:"reason"`
		Endpoint         string `json:"endpoint"`
		Origin           string `json:"origin"`
		Model            string `json:"model"`
		ProviderID       string `json:"provider_id"`
		KeyEnv           string `json:"key_env"`
		MaxResponseBytes int    `json:"max_response_bytes"`
	} `json:"go_route"`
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
		if test.Go == nil {
			continue
		}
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
		seen[test.ID] = test.Go != nil
	}
	if !seen["local-defaults"] || !seen["local-opt-in-required"] {
		t.Fatal("missing local route success or refusal case")
	}
	return fixture
}

func replayCompatibleRoute(test compatibleRouteCase) error {
	cfg, err := schemas.DecodeConfig([]byte(test.Config), schemas.DefaultLimits())
	if err != nil {
		return fmt.Errorf("decode authored config: %w", err)
	}
	route, err := ResolveCompatibleRoute(cfg.AI)
	switch test.Go.Reason {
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
			Profile: schemas.CompatibleProfileLocalTest, Endpoint: test.Go.Endpoint, Origin: test.Go.Origin,
			Model: test.Go.Model, ProviderID: test.Go.ProviderID, KeyEnv: test.Go.KeyEnv,
			MaxResponseBytes: test.Go.MaxResponseBytes,
		}
		if err == nil && route == want {
			return nil
		}
	default:
		return fmt.Errorf("unknown expected reason %q", test.Go.Reason)
	}
	if err != nil {
		return fmt.Errorf("route differs: expected %+v: %w", *test.Go, err)
	}
	return fmt.Errorf("route differs: got %+v, want %+v", route, *test.Go)
}
