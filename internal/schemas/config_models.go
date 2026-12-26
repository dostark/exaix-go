package schemas

import (
	"reflect"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyDefaultSlot = "default"
	keyLocalSlot   = "local"

	// Defaults.
	defaultFastModelName  = "gemini-3.8-flash"
	defaultLocalModelName = "llama3.2"
	defaultMockModelName  = "mock-model"

	// AI provider.
	defaultLocalTimeoutMs = 120000.0

	// Model size profiles.
	sizeSCost     = 0.5
	sizeSContext  = 32000
	sizeMCost     = 3.0
	sizeMContext  = 128000
	sizeLCost     = 5.0
	sizeLContext  = 200000
	sizeXLCost    = 10.0
	sizeXLContext = 1000000
)

func availableModelTargets(models map[string]NamedModelConfig, chains map[string][]string) []string {
	builtIn := []string{
		string(leaf.ProviderOllama),
		string(leaf.ProviderAnthropic),
		string(leaf.ProviderOpenAI),
		string(leaf.ProviderGoogle),
		string(leaf.ProviderVertex),
		string(leaf.ProviderOpenRouter),
		string(leaf.ProviderMock),
		defaultAgentModelName,
	}
	targets := make([]string, 0, len(builtIn)+len(models)+len(chains))
	targets = append(targets, builtIn...)
	for k := range models {
		targets = append(targets, k)
	}
	for k := range chains {
		targets = append(targets, k)
	}
	return targets
}

func defaultModelEntries() map[string]NamedModelConfig {
	return map[string]NamedModelConfig{
		keyDefaultSlot: {
			Provider:  string(leaf.ProviderGoogle),
			Model:     defaultFastModelName,
			TimeoutMs: Set(DefaultAITimeoutMs),
		},
		keyFastSlot: {
			Provider:  string(leaf.ProviderGoogle),
			Model:     defaultFastModelName,
			TimeoutMs: Set(DefaultAITimeoutMs),
		},
		keyLocalSlot: {
			Provider:  string(leaf.ProviderOllama),
			Model:     defaultLocalModelName,
			TimeoutMs: Set(defaultLocalTimeoutMs),
		},
	}
}

func deriveModelsFromAI(ai AiConfig) map[string]NamedModelConfig {
	model := ai.Model.Value
	if !ai.Model.IsSet() {
		if ai.Provider == string(leaf.ProviderOpenAIChat) {
			model = ""
		} else {
			model = defaultModelForProvider(ai.Provider)
		}
	}
	entry := NamedModelConfig{
		Provider:    ai.Provider,
		Model:       model,
		TimeoutMs:   ai.TimeoutMs,
		MaxTokens:   ai.MaxTokens,
		Temperature: ai.Temperature,
		Compatible:  ai.Compatible,
	}
	if ai.BaseURL.IsSet() && ai.BaseURL.Value != "" {
		entry.BaseURL = ai.BaseURL
	}
	return map[string]NamedModelConfig{
		keyDefaultSlot: entry,
		keyFastSlot:    entry,
		keyLocalSlot: {
			Provider:  string(leaf.ProviderOllama),
			Model:     defaultLocalModelName,
			TimeoutMs: Set(defaultLocalTimeoutMs),
		},
	}
}

func defaultModelForProvider(provider string) string {
	switch provider {
	case string(leaf.ProviderMock):
		return defaultMockModelName
	case string(leaf.ProviderOllama):
		return defaultLocalModelName
	default:
		return defaultFastModelName
	}
}

func decodeExplicitModels(
	kept map[string]Value,
	base Path,
) (models map[string]NamedModelConfig, present bool, issues []Issue) {
	mv, ok := kept[keyModels]
	if !ok {
		return nil, false, nil
	}
	p := base.Append(KeySeg(keyModels))
	if mv.Kind != KindMap {
		return nil, false, []Issue{{Path: p, Code: IssueInvalidType, Message: msgExpectedObject}}
	}
	out := make(map[string]NamedModelConfig, len(mv.Fields))
	known := []string{keyProvider, keyModel, keyTimeoutMs, keyMaxTokens, keyTemperature, keyBaseURL, keyCompatible}
	for _, name := range sortedKeys(mv.Fields) {
		entryVal := mv.Fields[name]
		ep := p.Append(KeySeg(name))
		ek, kIssues := decodeObjectKeys(entryVal, known, UnknownKeysStrip, ep)
		if entryVal.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		var entry NamedModelConfig
		entry.Provider, issues = requireNonEmptyString(ek, keyProvider, ep, issues)
		mField, mIssues := optionalStringField(ek, keyModel, ep, nil)
		issues = append(issues, mIssues...)
		if !mField.IsSet() && entry.Provider != string(leaf.ProviderOpenAIChat) {
			issues = append(issues, Issue{
				Path: ep.Append(KeySeg(keyModel)), Code: IssueCustom, Message: "Model is required for this provider",
			})
		}
		entry.Model = mField.Value
		entry.TimeoutMs, issues = optionalFloatField(ek, keyTimeoutMs, posFloat(), ep, issues)
		entry.MaxTokens, issues = optionalFloatField(ek, keyMaxTokens, posFloat(), ep, issues)
		tempBounds := rangeFloat(defaultAITemperatureMin, defaultAITemperatureMax)
		entry.Temperature, issues = optionalFloatField(ek, keyTemperature, tempBounds, ep, issues)
		entry.BaseURL, issues = optionalStringField(ek, keyBaseURL, ep, issues)
		if cv, hasCompat := ek[keyCompatible]; hasCompat {
			compat, err := decodeCompatibleChatOverrideValue(cv, ep.Append(KeySeg(keyCompatible)))
			if err != nil {
				issues = append(issues, extractIssues(err)...)
			} else {
				entry.Compatible = &compat
			}
		}
		out[name] = entry
	}
	return out, true, issues
}

func defaultModelSizes() map[string]ModelSizeProfile {
	return map[string]ModelSizeProfile{
		string(ModelSizeS):  {MaxCostPerMTok: sizeSCost, MinContextWindow: sizeSContext, SupportsThinking: false},
		string(ModelSizeM):  {MaxCostPerMTok: sizeMCost, MinContextWindow: sizeMContext, SupportsThinking: true},
		string(ModelSizeL):  {MaxCostPerMTok: sizeLCost, MinContextWindow: sizeLContext, SupportsThinking: true},
		string(ModelSizeXL): {MaxCostPerMTok: sizeXLCost, MinContextWindow: sizeXLContext, SupportsThinking: true},
	}
}

func decodeModelSizesMap(val Value, base Path, issues []Issue) (map[string]ModelSizeProfile, []Issue) {
	if val.Kind != KindMap {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]ModelSizeProfile, len(val.Fields))
	known := []string{"max_cost_per_mtok", "min_context_window", "supports_thinking", "candidates", "characteristics"}
	for _, k := range sortedKeys(val.Fields) {
		v := val.Fields[k]
		kp := base.Append(KeySeg(k))
		kept, kIssues := decodeObjectKeys(v, known, UnknownKeysStrip, kp)
		if v.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		var prof ModelSizeProfile
		prof.MaxCostPerMTok, issues = requireFloatBounded(kept, "max_cost_per_mtok", minFloat(0), kp, issues)
		prof.MinContextWindow, issues = requireIntBounded(kept, "min_context_window", minInt(1), kp, issues)
		prof.SupportsThinking, issues = requireBool(kept, "supports_thinking", kp, issues)
		prof.Candidates, issues = optionalStringSlice(kept, "candidates", kp, issues)
		prof.Characteristics, issues = optionalStringSliceMap(kept, "characteristics", kp, issues)
		out[k] = prof
	}
	return out, issues
}

func requireFloatBounded(
	fields map[string]Value,
	key string,
	b floatBounds,
	base Path,
	issues []Issue,
) (float64, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedNumber})
	}
	n, errs := parseFloatBounded(v, p, b)
	return n, append(issues, errs...)
}

// ModelsDerivedFromConfig reports whether cfg.Models equals the decoder-derived model table.
func ModelsDerivedFromConfig(cfg Config) bool {
	want := defaultModelEntries()
	if cfg.AI != nil {
		want = deriveModelsFromAI(*cfg.AI)
	}
	if len(cfg.Models) != len(want) {
		return false
	}
	for name, entry := range want {
		got, ok := cfg.Models[name]
		if !ok || !reflect.DeepEqual(got, entry) {
			return false
		}
	}
	return true
}

// NamedModelConfig holds one entry of the [models] table.
type NamedModelConfig struct {
	Provider    string
	Model       string
	TimeoutMs   Field[float64]
	MaxTokens   Field[float64]
	Temperature Field[float64]
	BaseURL     Field[string]
	Compatible  *CompatibleChatOverride
}

// ModelSize names a built-in model size profile.
type ModelSize string

// ModelSize values are the built-in profile names. Operators may add other names in the
// configuration.
const (
	ModelSizeS  ModelSize = "S"
	ModelSizeM  ModelSize = "M"
	ModelSizeL  ModelSize = "L"
	ModelSizeXL ModelSize = "XL"
)

// ModelSizeProfile holds one capability profile under [model_sizes].
type ModelSizeProfile struct {
	MaxCostPerMTok   float64
	MinContextWindow int
	SupportsThinking bool
	Candidates       []string
	Characteristics  map[string][]string
}

// ParseModelSize validates a built-in ModelSize string.
func ParseModelSize(raw string) (ModelSize, error) {
	return parseLocalEnum("model size", raw, ModelSizeS, ModelSizeM, ModelSizeL, ModelSizeXL)
}
