package l0

import (
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	compatibleLoopbackOrigin = "http://127.0.0.1"
	compatibleChatBase       = "/v1"
	compatibleChatPath       = "/v1/chat/completions"
	compatibleFixtureKeyEnv  = "EXA_COMPAT_TEST_API_KEY"
	compatibleOpenAIKeyEnv   = "OPENAI_API_KEY"
	compatibleDeepSeekKeyEnv = "DEEPSEEK_API_KEY"
	defaultHTTPPort          = 80
	deepSeekFlashModel       = "deepseek-flash"
	deepSeekProModel         = "deepseek-v4-pro"
	tcpPortBits              = 16
)

// ErrCompatibleProfileMismatch reports an invalid compatible provider tuple.
var ErrCompatibleProfileMismatch = errors.New(string(leaf.ProviderProfileMismatch))

// ErrCompatibleProfileUnsupported reports a compatible profile outside the active adapter.
var ErrCompatibleProfileUnsupported = errors.New(string(leaf.ProviderProfileUnsupported))

// CompatibleRoute identifies the resolved endpoint, model, credential reference and response limit.
type CompatibleRoute struct {
	Kind             RouteKind
	Profile          schemas.CompatibleChatProfile
	ProviderID       string
	Model            string
	Endpoint         string
	Origin           string
	KeyEnv           string
	MaxResponseBytes int
	// MaxCompletionTokens is zero when the caller omits the provider option.
	MaxCompletionTokens int64
	Temperature         schemas.Field[float64]
	OpenRouterSiteName  string
	OpenRouterSiteURL   string
}

// ResolveCompatibleRoute validates a pinned compatible tuple without consulting the host.
func ResolveCompatibleRoute(ai *schemas.AiConfig) (CompatibleRoute, error) {
	if ai == nil || ai.Provider != string(leaf.ProviderOpenAIChat) || ai.Compatible == nil {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	cfg := ai.Compatible
	if !cfg.Profile.IsSet() {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	profile := cfg.Profile.Value
	keyEnv := CompatibleCredentialEnv(profile)
	if keyEnv == "" {
		return CompatibleRoute{}, ErrCompatibleProfileUnsupported
	}

	defaults := leaf.OpenaiCompatibleProfileDefaults()[string(profile)]
	fallback, accepted := compatibleProfileModels(profile)
	model, ok := compatibleModel(ai.Model, cfg.Model, fallback, accepted)
	if !ok || !cfg.KeyEnv.IsAbsent() || len(cfg.Headers) != 0 {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	origin, err := compatibleOrigin(cfg, ai.BaseURL, defaults.Endpoint)
	if err != nil {
		return CompatibleRoute{}, err
	}
	return compatibleRouteOptions(ai, CompatibleRoute{
		Kind: RouteKindCompatibleChat, Profile: profile,
		ProviderID: string(leaf.ProviderOpenAIChat) + "-" + model,
		Model:      model, Endpoint: origin + compatibleChatPath, Origin: origin, KeyEnv: keyEnv,
	})
}

// CompatibleCredentialEnv returns the fixed credential variable name for a pinned profile.
func CompatibleCredentialEnv(profile schemas.CompatibleChatProfile) string {
	switch profile {
	case schemas.CompatibleProfileLocalTest:
		return compatibleFixtureKeyEnv
	case schemas.CompatibleProfileOpenAI:
		return compatibleOpenAIKeyEnv
	case schemas.CompatibleProfileDeepSeek:
		return compatibleDeepSeekKeyEnv
	default:
		return ""
	}
}

func compatibleRouteOptions(ai *schemas.AiConfig, route CompatibleRoute) (CompatibleRoute, error) {
	cfg := ai.Compatible
	responseBytes := leaf.OpenaiCompatibleMaxResponseBytes
	if cfg.MaxResponseBytes.IsSet() {
		responseBytes = cfg.MaxResponseBytes.Value
	}
	if cfg.MaxResponseBytes.IsNull() || responseBytes < 1 {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	maxTokens := ai.MaxTokens.Value
	if !ai.MaxTokens.IsAbsent() {
		if !ai.MaxTokens.IsSet() || maxTokens < 1 || maxTokens > maxCompatibleSafeInteger ||
			math.Trunc(maxTokens) != maxTokens {
			return CompatibleRoute{}, ErrCompatibleProfileMismatch
		}
		route.MaxCompletionTokens = int64(maxTokens)
	}
	if ai.Temperature.IsNull() || (ai.Temperature.IsSet() && !finiteCompatibleTemperature(ai.Temperature.Value)) {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	route.Temperature = ai.Temperature
	route.MaxResponseBytes = responseBytes
	return route, nil
}

func finiteCompatibleTemperature(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

// compatibleProfileModels returns the default model and the accepted models of a pinned profile.
// The deepseek profile defaults to the flash model and also accepts the pro model.
func compatibleProfileModels(profile schemas.CompatibleChatProfile) (fallback string, accepted []string) {
	if profile == schemas.CompatibleProfileDeepSeek {
		return deepSeekFlashModel, []string{deepSeekFlashModel, deepSeekProModel}
	}
	if defaults := leaf.OpenaiCompatibleProfileDefaults()[string(profile)]; defaults.Model != nil {
		return *defaults.Model, []string{*defaults.Model}
	}
	return "", nil
}

// compatibleModel picks the compatible model, then the startup model, then the default.
// Every value that is present must be an accepted model.
func compatibleModel(startup, compatible schemas.Field[string], fallback string, accepted []string) (string, bool) {
	for _, value := range []schemas.Field[string]{startup, compatible} {
		if value.IsNull() || (value.IsSet() && !slices.Contains(accepted, value.Value)) {
			return "", false
		}
	}
	if chosen := firstField(compatible, startup); chosen.IsSet() {
		return chosen.Value, true
	}
	return fallback, fallback != ""
}

func compatibleOrigin(
	cfg *schemas.CompatibleChatOverride, baseURL schemas.Field[string], defaultEndpoint *string,
) (string, error) {
	if cfg.Profile.Value == schemas.CompatibleProfileLocalTest {
		return compatibleLocalOrigin(cfg, baseURL)
	}
	if defaultEndpoint == nil {
		return "", ErrCompatibleProfileMismatch
	}
	pinned, ok := strings.CutSuffix(*defaultEndpoint, compatibleChatPath)
	if !ok || !compatiblePublicEndpointMatches(cfg.Endpoint, pinned) ||
		!compatiblePublicEndpointMatches(baseURL, pinned) {
		return "", ErrCompatibleProfileMismatch
	}
	return pinned, nil
}

func compatibleLocalOrigin(cfg *schemas.CompatibleChatOverride, baseURL schemas.Field[string]) (string, error) {
	if !cfg.AllowInsecureLoopback.IsSet() || !cfg.AllowInsecureLoopback.Value || !cfg.Endpoint.IsSet() {
		return "", ErrCompatibleProfileMismatch
	}
	origin, err := projectCompatibleLoopback(cfg.Endpoint.Value)
	if err != nil || !compatibleLocalBaseMatches(baseURL, origin) {
		return "", ErrCompatibleProfileMismatch
	}
	return origin, nil
}

func projectCompatibleLoopback(endpoint string) (string, error) {
	portAndPath, hasHost := strings.CutPrefix(endpoint, compatibleLoopbackOrigin+":")
	portText, hasPath := strings.CutSuffix(portAndPath, compatibleChatPath)
	port, err := strconv.ParseUint(portText, 10, tcpPortBits)
	if !hasHost || !hasPath || err != nil || port == 0 {
		return "", ErrCompatibleProfileMismatch
	}
	if port == defaultHTTPPort {
		return compatibleLoopbackOrigin, nil
	}
	return compatibleLoopbackOrigin + ":" + strconv.FormatUint(port, 10), nil
}

func compatibleLocalBaseMatches(value schemas.Field[string], pinned string) bool {
	if value.IsAbsent() {
		return true
	}
	if !value.IsSet() {
		return false
	}
	origin, err := projectCompatibleLoopback(value.Value)
	return err == nil && origin == pinned
}

func compatiblePublicEndpointMatches(value schemas.Field[string], pinned string) bool {
	if value.IsAbsent() {
		return true
	}
	if !value.IsSet() {
		return false
	}
	scheme, rest, ok := strings.Cut(value.Value, "://")
	if !ok {
		return false
	}
	authority, path, _ := strings.Cut(rest, "/")
	origin, err := leaf.ParseEgressOrigin(scheme + "://" + authority)
	if err != nil || origin.Origin != pinned {
		return false
	}
	// Match the authored path bytes before URL normalization can hide an alias.
	switch strings.TrimSuffix("/"+path, "/") {
	case "", compatibleChatBase, compatibleChatPath:
		return true
	default:
		return false
	}
}
