package l0

import (
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// RouteKind identifies the provider route protocol.
type RouteKind string

// RouteKind values name the provider route protocols.
const (
	RouteKindCompatibleChat RouteKind = "compatible_chat"
	RouteKindOpenRouter     RouteKind = "openrouter"
)

const defaultRouteModel = "default"

// RouteTarget holds the resolved per-route settings of a route plan.
type RouteTarget struct {
	Provider    leaf.ProviderType
	Model       string
	TimeoutMs   schemas.Field[float64]
	MaxTokens   schemas.Field[float64]
	Temperature schemas.Field[float64]
	BaseURL     schemas.Field[string]
	Compatible  *schemas.CompatibleChatOverride
	OpenRouter  schemas.AIOpenRouterConfig
}

// ProviderRoutePlan holds the ordered routes and their immutable targets.
type ProviderRoutePlan struct {
	Name        string
	Chain       []RouteID
	Targets     map[RouteID]RouteTarget
	Source      string
	ActiveChain bool
}

type resolvedRouteTarget struct {
	id     RouteID
	target RouteTarget
}

// ResolveOpenRouterRoute resolves the pinned OpenRouter route for one selection.
func ResolveOpenRouterRoute(cfg schemas.Config, selection ProviderSelection) (CompatibleRoute, error) {
	openRouterCfg, err := schemas.OpenRouterConfigFrom(cfg)
	if err != nil {
		return CompatibleRoute{}, err
	}
	return resolveOpenRouterRouteWith(cfg, selection, openRouterCfg, nil)
}

func resolveOpenRouterRouteWith(
	cfg schemas.Config,
	selection ProviderSelection,
	openRouterCfg schemas.AIOpenRouterConfig,
	target *RouteTarget,
) (CompatibleRoute, error) {
	model, ok := openRouterRouteModel(cfg, selection, target)
	if !ok {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	if !validOpenRouterConfigFields(openRouterCfg) {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	maxTokens, temperature, ok := openRouterRouteOptions(cfg, target)
	if !ok {
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	}
	return CompatibleRoute{
		Kind:                RouteKindOpenRouter,
		Profile:             schemas.CompatibleProfileOpenRouter,
		ProviderID:          "openrouter-" + model,
		Model:               model,
		Endpoint:            OpenRouterOrigin + OpenRouterChatPath,
		Origin:              OpenRouterOrigin,
		KeyEnv:              openRouterCfg.APIKeyEnv,
		MaxResponseBytes:    OpenRouterDefaultResponseBytes,
		MaxCompletionTokens: maxTokens,
		Temperature:         temperature,
		OpenRouterSiteName:  openRouterCfg.SiteName,
		OpenRouterSiteURL:   openRouterCfg.SiteURL,
	}, nil
}

func openRouterRouteModel(
	cfg schemas.Config, selection ProviderSelection, target *RouteTarget,
) (string, bool) {
	model := selection.Model
	if model == "" && target != nil {
		model = target.Model
	}
	if model == "" && cfg.AI != nil {
		if cfg.AI.Model.IsNull() {
			return "", false
		}
		if cfg.AI.Model.IsSet() {
			model = cfg.AI.Model.Value
		}
	}
	if model == "" {
		model = OpenRouterDefaultModel
	}
	return model, true
}

type openRouterRouteOptionFields struct {
	maxTokens   schemas.Field[float64]
	temperature schemas.Field[float64]
	baseURL     schemas.Field[string]
	compatible  *schemas.CompatibleChatOverride
}

func openRouterRouteOptions(
	cfg schemas.Config, target *RouteTarget,
) (int64, schemas.Field[float64], bool) {
	fields := openRouterRouteOptionFieldsFor(cfg, target)
	if !openRouterOptionFieldsValid(cfg, target, fields) {
		return 0, schemas.Field[float64]{}, false
	}
	maxTokens, ok := openRouterMaxTokenValue(fields.maxTokens)
	if !ok || fields.temperature.IsNull() ||
		(fields.temperature.IsSet() && !finiteCompatibleTemperature(fields.temperature.Value)) {
		return 0, schemas.Field[float64]{}, false
	}
	return maxTokens, fields.temperature, true
}

func openRouterRouteOptionFieldsFor(
	cfg schemas.Config, target *RouteTarget,
) openRouterRouteOptionFields {
	if target != nil {
		return openRouterRouteOptionFields{
			maxTokens: target.MaxTokens, temperature: target.Temperature,
			baseURL: target.BaseURL, compatible: target.Compatible,
		}
	}
	if cfg.AI != nil {
		return openRouterRouteOptionFields{
			maxTokens: cfg.AI.MaxTokens, temperature: cfg.AI.Temperature,
			baseURL: cfg.AI.BaseURL, compatible: cfg.AI.Compatible,
		}
	}
	return openRouterRouteOptionFields{
		maxTokens: schemas.Absent[float64](), temperature: schemas.Absent[float64](),
		baseURL: schemas.Absent[string](),
	}
}

func openRouterOptionFieldsValid(
	cfg schemas.Config, target *RouteTarget, fields openRouterRouteOptionFields,
) bool {
	if fields.compatible != nil || fields.baseURL.IsNull() {
		return false
	}
	if fields.baseURL.IsSet() && !openRouterBaseURLAllowed(fields.baseURL.Value) {
		return false
	}
	if target != nil && fields.baseURL.IsAbsent() && cfg.AI != nil && cfg.AI.BaseURL.IsSet() {
		return openRouterBaseURLAllowed(cfg.AI.BaseURL.Value)
	}
	return true
}

func openRouterMaxTokenValue(field schemas.Field[float64]) (int64, bool) {
	if field.IsAbsent() {
		return 0, true
	}
	if !field.IsSet() || field.Value < 1 || field.Value > maxCompatibleSafeInteger ||
		math.Trunc(field.Value) != field.Value {
		return 0, false
	}
	return int64(field.Value), true
}

func openRouterBaseURLAllowed(value string) bool {
	return value == OpenRouterOrigin || value == OpenRouterOrigin+OpenRouterChatPath
}

func validOpenRouterConfigFields(cfg schemas.AIOpenRouterConfig) bool {
	if !validOpenRouterKeyEnv(cfg.APIKeyEnv) {
		return false
	}
	return validOpenRouterSiteField(cfg.SiteName) && validOpenRouterSiteField(cfg.SiteURL)
}

func validOpenRouterSiteField(value string) bool {
	if value == "" || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validOpenRouterKeyEnv(value string) bool {
	if value == "" || value[0] < 'A' || value[0] > 'Z' {
		return false
	}
	for i := 1; i < len(value); i++ {
		ch := value[i]
		isUpper := ch >= 'A' && ch <= 'Z'
		isDigit := ch >= '0' && ch <= '9'
		if !isUpper && !isDigit && ch != '_' {
			return false
		}
	}
	return true
}

// ResolveProviderRoutePlan resolves the active route plan from the environment, models and provider config.
func ResolveProviderRoutePlan(cfg schemas.Config, env SelectionEnv) (ProviderRoutePlan, error) {
	if env.Capture.IsSet() && env.Capture.Value != "" {
		return ProviderRoutePlan{}, ErrCaptureUnsupported
	}
	defaultModel := cfg.Agents.DefaultModel
	if defaultModel == "" {
		defaultModel = defaultRouteModel
	}
	envProvider := ""
	if env.Provider.IsSet() {
		envProvider = strings.TrimSpace(strings.ToLower(env.Provider.Value))
	}
	if envProvider != "" || env.Model.IsSet() {
		return singleEnvRoutePlan(cfg, env, defaultModel)
	}
	if chain, ok := cfg.ProviderStrategy.FallbackChains[defaultModel]; ok && cfg.ProviderStrategy.FallbackEnabled {
		return chainRoutePlan(cfg, defaultModel, chain)
	}
	return singleConfigRoutePlan(cfg, defaultModel)
}

func singleEnvRoutePlan(cfg schemas.Config, env SelectionEnv, name string) (ProviderRoutePlan, error) {
	var providerName string
	source := SelectionSourceConfig
	switch {
	case env.Provider.IsSet() && strings.TrimSpace(env.Provider.Value) != "":
		providerName = strings.TrimSpace(strings.ToLower(env.Provider.Value))
		source = SelectionSourceEnv
	case cfg.AI != nil && cfg.AI.Provider != "":
		providerName = cfg.AI.Provider
	default:
		providerName = string(leaf.ProviderMock)
	}
	provider := leaf.ProviderType(providerName)
	if !slices.Contains(registeredProviders(), provider) {
		provider = leaf.ProviderMock
	}
	if !slices.Contains(portedProviders(), provider) {
		return ProviderRoutePlan{}, ErrProviderUnsupported
	}
	model, err := selectedModel(cfg.AI, env, provider)
	if err != nil {
		return ProviderRoutePlan{}, err
	}
	target, err := routeTargetForProvider(cfg, provider, model)
	if err != nil {
		return ProviderRoutePlan{}, err
	}
	id := RouteID{Provider: provider, Model: model}
	return ProviderRoutePlan{
		Name: name, Chain: []RouteID{id}, Targets: map[RouteID]RouteTarget{id: target}, Source: source,
	}, nil
}

func singleConfigRoutePlan(cfg schemas.Config, name string) (ProviderRoutePlan, error) {
	if routeModelsDerived(cfg) {
		if cfg.AI != nil {
			return singleEnvRoutePlan(cfg, SelectionEnv{}, name)
		}
		return mockDefaultPlan(name)
	}
	var target RouteTarget
	var id RouteID
	var err error
	if entry, ok := cfg.Models[name]; ok {
		id, target, err = routeTargetFromNamedModel(cfg, entry)
	} else if entry, ok := cfg.Models[defaultRouteModel]; ok {
		id, target, err = routeTargetFromNamedModel(cfg, entry)
	} else if cfg.AI != nil {
		return singleEnvRoutePlan(cfg, SelectionEnv{}, name)
	} else {
		return mockDefaultPlan(name)
	}
	if err != nil {
		return ProviderRoutePlan{}, err
	}
	if !slices.Contains(portedProviders(), id.Provider) {
		return ProviderRoutePlan{}, ErrProviderUnsupported
	}
	return ProviderRoutePlan{
		Name: name, Chain: []RouteID{id}, Targets: map[RouteID]RouteTarget{id: target},
		Source: SelectionSourceConfig,
	}, nil
}

func mockDefaultPlan(name string) (ProviderRoutePlan, error) {
	id := RouteID{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}
	target := RouteTarget{Provider: leaf.ProviderMock, Model: id.Model}
	return ProviderRoutePlan{
		Name: name, Chain: []RouteID{id}, Targets: map[RouteID]RouteTarget{id: target},
		Source: SelectionSourceConfig,
	}, nil
}

func chainRoutePlan(cfg schemas.Config, name string, chain []string) (ProviderRoutePlan, error) {
	if len(chain) == 0 {
		return ProviderRoutePlan{}, ErrFallbackChainInvalid
	}
	resolved, err := expandRouteChain(cfg, name, map[string]bool{})
	if err != nil {
		return ProviderRoutePlan{}, err
	}
	if len(resolved) == 0 || len(resolved) > schemas.MaxFallbackChainLength {
		return ProviderRoutePlan{}, ErrFallbackChainInvalid
	}
	ids := make([]RouteID, 0, len(resolved))
	targets := make(map[RouteID]RouteTarget, len(resolved))
	for _, item := range resolved {
		if _, duplicate := targets[item.id]; duplicate {
			return ProviderRoutePlan{}, ErrFallbackChainInvalid
		}
		ids = append(ids, item.id)
		targets[item.id] = item.target
	}
	if !slices.Contains(portedProviders(), ids[0].Provider) {
		return ProviderRoutePlan{}, ErrProviderUnsupported
	}
	return ProviderRoutePlan{
		Name: name, Chain: ids, Targets: targets, Source: SelectionSourceConfig, ActiveChain: true,
	}, nil
}

func expandRouteChain(
	cfg schemas.Config, name string, visiting map[string]bool,
) ([]resolvedRouteTarget, error) {
	if visiting[name] {
		return nil, ErrFallbackChainInvalid
	}
	chain, ok := cfg.ProviderStrategy.FallbackChains[name]
	if !ok {
		return nil, ErrFallbackChainInvalid
	}
	visiting[name] = true
	defer delete(visiting, name)
	out := make([]resolvedRouteTarget, 0, len(chain))
	for _, targetName := range chain {
		if strings.TrimSpace(targetName) == "" {
			return nil, ErrFallbackChainInvalid
		}
		if _, nested := cfg.ProviderStrategy.FallbackChains[targetName]; nested {
			child, err := expandRouteChain(cfg, targetName, visiting)
			if err != nil {
				return nil, err
			}
			out = append(out, child...)
			continue
		}
		item, err := resolveLeafRouteTarget(cfg, targetName)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func resolveLeafRouteTarget(cfg schemas.Config, name string) (resolvedRouteTarget, error) {
	if entry, ok := cfg.Models[name]; ok && (name != defaultRouteModel || !routeModelsDerived(cfg)) {
		id, target, err := routeTargetFromNamedModel(cfg, entry)
		if err != nil {
			return resolvedRouteTarget{}, err
		}
		return resolvedRouteTarget{id: id, target: target}, nil
	}
	switch name {
	case string(leaf.ProviderOpenRouter):
		target, err := routeTargetForProvider(cfg, leaf.ProviderOpenRouter, OpenRouterDefaultModel)
		if err != nil {
			return resolvedRouteTarget{}, err
		}
		id := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
		return resolvedRouteTarget{id: id, target: target}, nil
	case string(leaf.ProviderMock):
		id := RouteID{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}
		return resolvedRouteTarget{id: id, target: RouteTarget{Provider: leaf.ProviderMock, Model: id.Model}}, nil
	case defaultRouteModel:
		if cfg.AI != nil {
			plan, err := singleEnvRoutePlan(cfg, SelectionEnv{}, defaultRouteModel)
			if err != nil {
				return resolvedRouteTarget{}, err
			}
			return resolvedRouteTarget{id: plan.Chain[0], target: plan.Targets[plan.Chain[0]]}, nil
		}
		id := RouteID{Provider: leaf.ProviderMock, Model: leaf.DefaultMockModel}
		return resolvedRouteTarget{id: id, target: RouteTarget{Provider: leaf.ProviderMock, Model: id.Model}}, nil
	default:
		provider, err := leaf.ParseProviderType(name)
		if err != nil {
			return resolvedRouteTarget{}, ErrFallbackChainInvalid
		}
		id := RouteID{Provider: provider}
		return resolvedRouteTarget{id: id, target: RouteTarget{Provider: provider}}, nil
	}
}

func routeTargetFromNamedModel(
	cfg schemas.Config, entry schemas.NamedModelConfig,
) (RouteID, RouteTarget, error) {
	provider := leaf.ProviderType(entry.Provider)
	if parsed, err := leaf.ParseProviderType(entry.Provider); err == nil {
		provider = parsed
	}
	target := RouteTarget{
		Provider: provider, Model: entry.Model, TimeoutMs: entry.TimeoutMs, MaxTokens: entry.MaxTokens,
		Temperature: entry.Temperature, BaseURL: entry.BaseURL,
	}
	if entry.Compatible != nil {
		compatible := *entry.Compatible
		target.Compatible = &compatible
	}
	switch provider {
	case leaf.ProviderOpenAI, leaf.ProviderAnthropic, leaf.ProviderGoogle, leaf.ProviderOllama, leaf.ProviderVertex:
		return RouteID{Provider: provider, Model: entry.Model}, target, nil
	case leaf.ProviderOpenRouter:
		if entry.Compatible != nil {
			return RouteID{}, RouteTarget{}, ErrCompatibleProfileMismatch
		}
		model := entry.Model
		if model == "" {
			model = OpenRouterDefaultModel
		}
		target.Model = model
		openRouterCfg, err := schemas.OpenRouterConfigFrom(cfg)
		if err != nil {
			return RouteID{}, RouteTarget{}, err
		}
		target.OpenRouter = openRouterCfg
		return RouteID{Provider: provider, Model: model}, target, nil
	case leaf.ProviderMock:
		model := entry.Model
		if model == "" {
			model = leaf.DefaultMockModel
		}
		target.Model = model
		return RouteID{Provider: provider, Model: model}, target, nil
	case leaf.ProviderOpenAIChat:
		model, err := compatibleTargetModel(entry, provider)
		if err != nil {
			return RouteID{}, RouteTarget{}, err
		}
		target.Model = model
		return RouteID{Provider: provider, Model: model}, target, nil
	default:
		return RouteID{Provider: provider, Model: entry.Model}, target, nil
	}
}

func compatibleTargetModel(entry schemas.NamedModelConfig, provider leaf.ProviderType) (string, error) {
	ai := &schemas.AiConfig{Provider: string(provider)}
	if entry.Model != "" {
		ai.Model = schemas.Set(entry.Model)
	}
	if entry.Compatible != nil {
		compatible := *entry.Compatible
		ai.Compatible = &compatible
	}
	route, err := ResolveCompatibleRoute(ai)
	if err != nil {
		return "", err
	}
	return route.Model, nil
}

func routeTargetForProvider(
	cfg schemas.Config, provider leaf.ProviderType, model string,
) (RouteTarget, error) {
	target := RouteTarget{Provider: provider, Model: model}
	if cfg.AI != nil {
		target.TimeoutMs = cfg.AI.TimeoutMs
		target.MaxTokens = cfg.AI.MaxTokens
		target.Temperature = cfg.AI.Temperature
		target.BaseURL = cfg.AI.BaseURL
		if cfg.AI.Compatible != nil {
			compatible := *cfg.AI.Compatible
			target.Compatible = &compatible
		}
	}
	if provider == leaf.ProviderOpenRouter {
		if target.Compatible != nil {
			return RouteTarget{}, ErrCompatibleProfileMismatch
		}
		openRouterCfg, err := schemas.OpenRouterConfigFrom(cfg)
		if err != nil {
			return RouteTarget{}, err
		}
		target.OpenRouter = openRouterCfg
	}
	return target, nil
}

func routeModelsDerived(cfg schemas.Config) bool {
	if cfg.AI != nil {
		return routeModelsDerivedFromAI(cfg)
	}
	return routeModelsDefaultShape(cfg)
}

func routeModelsDerivedFromAI(cfg schemas.Config) bool {
	slots := routeModelSlotEntries(cfg)
	if !slots.ok || slots.entry != slots.fast || slots.entry.Provider != cfg.AI.Provider ||
		slots.entry.Model != aiDerivedModel(cfg.AI) {
		return false
	}
	return slots.local.Provider == string(leaf.ProviderOllama) && slots.local.Model == defaultLocalModel
}

func routeModelsDefaultShape(cfg schemas.Config) bool {
	slots := routeModelSlotEntries(cfg)
	if !slots.ok || slots.entry != slots.fast || slots.entry.Provider != string(leaf.ProviderGoogle) ||
		slots.entry.Model != defaultGoogleModel {
		return false
	}
	return slots.local.Provider == string(leaf.ProviderOllama) && slots.local.Model == defaultLocalModel
}

type routeModelSlots struct {
	entry schemas.NamedModelConfig
	fast  schemas.NamedModelConfig
	local schemas.NamedModelConfig
	ok    bool
}

const routeModelSlotCount = 3

func routeModelSlotEntries(cfg schemas.Config) routeModelSlots {
	if len(cfg.Models) != routeModelSlotCount {
		return routeModelSlots{}
	}
	entry, hasEntry := cfg.Models[defaultRouteModel]
	fast, hasFast := cfg.Models["fast"]
	local, hasLocal := cfg.Models["local"]
	if !hasEntry || !hasFast || !hasLocal {
		return routeModelSlots{}
	}
	return routeModelSlots{entry: entry, fast: fast, local: local, ok: true}
}

const (
	defaultGoogleModel = "gemini-3.8-flash"
	defaultLocalModel  = "llama3.2"
)

func aiDerivedModel(ai *schemas.AiConfig) string {
	if ai.Model.IsSet() {
		return ai.Model.Value
	}
	switch ai.Provider {
	case string(leaf.ProviderOpenAIChat):
		return ""
	case string(leaf.ProviderMock):
		return leaf.DefaultMockModel
	case string(leaf.ProviderOllama):
		return defaultLocalModel
	default:
		return defaultGoogleModel
	}
}

// PrimarySelection projects the primary route plan entry into the comparable boot selection.
func PrimarySelection(plan ProviderRoutePlan, ai *schemas.AiConfig, env SelectionEnv) ProviderSelection {
	if len(plan.Chain) == 0 {
		return ProviderSelection{}
	}
	primary := plan.Chain[0]
	selection := ProviderSelection{
		Provider: primary.Provider, Model: primary.Model, RouteID: primary, Source: plan.Source,
		Mock: mockSettings(ai, env),
	}
	if selection.Source == "" {
		selection.Source = SelectionSourceConfig
	}
	requested, _ := requestedProvider(ai, env)
	selection.FellBack = primary.Provider == leaf.ProviderMock &&
		!slices.Contains(registeredProviders(), leaf.ProviderType(requested))
	selection.ID = providerID(selection)
	return selection
}

// ResolveRouteForSelection resolves the selected route or the zero-route selection fallback.
func ResolveRouteForSelection(
	cfg schemas.Config, plan ProviderRoutePlan, selection ProviderSelection,
) (CompatibleRoute, error) {
	route := selection.RouteID
	if route == (RouteID{}) {
		route = RouteID{Provider: selection.Provider, Model: selection.Model}
	}
	return ResolveSelectedRoute(cfg, plan, route)
}

// ResolveSelectedRoute resolves one route from the plan, or projects the zero-plan selection.
func ResolveSelectedRoute(
	cfg schemas.Config, plan ProviderRoutePlan, route RouteID,
) (CompatibleRoute, error) {
	if target, ok := plan.Targets[route]; ok {
		return resolvePlannedRoute(cfg, route, target)
	}
	return resolveUnplannedRoute(cfg, route)
}

func resolvePlannedRoute(
	cfg schemas.Config, route RouteID, target RouteTarget,
) (CompatibleRoute, error) {
	switch target.Provider {
	case leaf.ProviderOpenRouter:
		return resolvePlannedOpenRouterRoute(cfg, route, target)
	case leaf.ProviderOpenAIChat:
		return resolvePlannedCompatibleRoute(route, target)
	case leaf.ProviderMock:
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	default:
		return CompatibleRoute{}, ErrProviderUnsupported
	}
}

func resolvePlannedOpenRouterRoute(
	cfg schemas.Config, route RouteID, target RouteTarget,
) (CompatibleRoute, error) {
	openRouterCfg := target.OpenRouter
	if openRouterCfg == (schemas.AIOpenRouterConfig{}) {
		var err error
		openRouterCfg, err = schemas.OpenRouterConfigFrom(cfg)
		if err != nil {
			return CompatibleRoute{}, err
		}
	}
	model := route.Model
	if model == "" {
		model = target.Model
	}
	selection := ProviderSelection{RouteID: route, Provider: leaf.ProviderOpenRouter, Model: model}
	return resolveOpenRouterRouteWith(cfg, selection, openRouterCfg, &target)
}

func resolvePlannedCompatibleRoute(route RouteID, target RouteTarget) (CompatibleRoute, error) {
	ai := &schemas.AiConfig{
		Provider: string(leaf.ProviderOpenAIChat), TimeoutMs: target.TimeoutMs,
		MaxTokens: target.MaxTokens, Temperature: target.Temperature, BaseURL: target.BaseURL,
	}
	model := route.Model
	if model == "" {
		model = target.Model
	}
	if model != "" {
		ai.Model = schemas.Set(model)
	}
	if target.Compatible != nil {
		compatible := *target.Compatible
		if model != "" {
			compatible.Model = schemas.Set(model)
		}
		ai.Compatible = &compatible
	}
	return ResolveCompatibleRoute(ai)
}

func resolveUnplannedRoute(cfg schemas.Config, route RouteID) (CompatibleRoute, error) {
	switch route.Provider {
	case "":
		return ResolveCompatibleRoute(cfg.AI)
	case leaf.ProviderOpenRouter:
		selection := ProviderSelection{RouteID: route, Provider: leaf.ProviderOpenRouter, Model: route.Model}
		return ResolveOpenRouterRoute(cfg, selection)
	case leaf.ProviderOpenAIChat:
		if cfg.AI == nil || cfg.AI.Compatible == nil {
			return CompatibleRoute{}, ErrCompatibleProfileMismatch
		}
		aiCopy := *cfg.AI
		compatCopy := *cfg.AI.Compatible
		aiCopy.Provider = string(route.Provider)
		if route.Model != "" {
			aiCopy.Model = schemas.Set(route.Model)
			compatCopy.Model = aiCopy.Model
		}
		aiCopy.Compatible = &compatCopy
		return ResolveCompatibleRoute(&aiCopy)
	case leaf.ProviderMock:
		return CompatibleRoute{}, ErrCompatibleProfileMismatch
	default:
		return CompatibleRoute{}, ErrProviderUnsupported
	}
}
