package l0

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	compatibleLoopbackOrigin = "http://127.0.0.1"
	compatibleChatPath       = "/v1/chat/completions"
	compatibleFixtureKeyEnv  = "EXA_COMPAT_TEST_API_KEY"
	defaultHTTPPort          = 80
	tcpPortBits              = 16
)

// ErrCompatibleProfileMismatch reports an invalid compatible provider tuple.
var ErrCompatibleProfileMismatch = errors.New(string(leaf.ProviderProfileMismatch))

// ErrCompatibleProfileUnsupported reports a compatible profile outside the active adapter.
var ErrCompatibleProfileUnsupported = errors.New(string(leaf.ProviderProfileUnsupported))

// CompatibleRoute identifies the resolved endpoint, model, credential reference and response limit.
type CompatibleRoute struct {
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
}

// ResolveCompatibleRoute validates the local compatible tuple without consulting the host.
func ResolveCompatibleRoute(ai *schemas.AiConfig) (CompatibleRoute, error) {
	if ai == nil || ai.Provider != string(leaf.ProviderOpenAIChat) || ai.Compatible == nil {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	cfg := ai.Compatible
	if !cfg.Profile.IsSet() {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	if cfg.Profile.Value != schemas.CompatibleProfileLocalTest {
		return CompatibleRoute{}, ErrCompatibleProfileUnsupported
	}

	model := *leaf.OpenaiCompatibleProfileDefaults()[string(cfg.Profile.Value)].Model
	if !compatibleModelMatches(ai.Model, model) || !compatibleModelMatches(cfg.Model, model) ||
		!cfg.KeyEnv.IsAbsent() || len(cfg.Headers) != 0 {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	origin, err := compatibleLocalOrigin(cfg)
	if err != nil {
		return CompatibleRoute{}, err
	}
	endpoint := origin + compatibleChatPath
	if !compatibleBaseURLMatches(ai.BaseURL, endpoint) {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	return compatibleRouteOptions(ai, CompatibleRoute{
		Profile: cfg.Profile.Value, ProviderID: string(leaf.ProviderOpenAIChat) + "-" + model,
		Model: model, Endpoint: endpoint, Origin: origin, KeyEnv: compatibleFixtureKeyEnv,
	})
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

func compatibleModelMatches(value schemas.Field[string], model string) bool {
	return value.IsAbsent() || (value.IsSet() && value.Value == model)
}

func compatibleLocalOrigin(cfg *schemas.CompatibleChatOverride) (string, error) {
	if !cfg.AllowInsecureLoopback.IsSet() || !cfg.AllowInsecureLoopback.Value || !cfg.Endpoint.IsSet() {
		return "", ErrCompatibleProfileMismatch
	}
	return projectCompatibleLoopback(cfg.Endpoint.Value)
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

func compatibleBaseURLMatches(value schemas.Field[string], endpoint string) bool {
	if value.IsAbsent() {
		return true
	}
	if !value.IsSet() {
		return false
	}
	origin, err := projectCompatibleLoopback(value.Value)
	return err == nil && origin+compatibleChatPath == endpoint
}
