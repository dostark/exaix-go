package schemas

import (
	"fmt"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyStrategy = "strategy"
)

const (
	keyFixturesDir  = "fixtures_dir"
	keyErrorMessage = "error_message"
	keyMock         = "mock"
)

const (
	compatibleSelfHostedProfile = CompatibleChatProfile("self-hosted")
	defaultMockStrategy         = leaf.MockStrategyRecorded
	defaultAIProvider           = string(leaf.ProviderMock)
	defaultSessionLaunchMode    = SessionLaunchModeAdvisory
	defaultCodexSandbox         = CodexSandboxReadOnly
	defaultOpencodeBash         = OpencodeBashDeny
	defaultCliToolExposure      = CliToolExposureDefault

	// Config keys.
	keyMaxToolArgumentBytes = "max_tool_argument_bytes"
	keyMaxHistoryBytes      = "max_history_bytes"
	keyStrict               = "strict"
	keyCloud                = "cloud"
	keyLocal                = "local"
	keyCostTargetTokens     = "costTargetTokens"

	// Defaults.
	defaultBudgetCloudEnabled    = true
	defaultBudgetLocalEnabled    = true
	defaultAllowInsecureLoopback = false

	// Names.
	effortAutoLiteral = "auto"
	boolTrueLiteral   = "true"
	boolFalseLiteral  = "false"

	// Compatible chat limits.
	defaultCompatibleMaxHistBytes = 8 * 1024 * 1024
	defaultCompatibleMaxRespBytes = 8 * 1024 * 1024
	defaultCompatibleMaxToolBytes = 64 * 1024
	compatibleByteLimitCeiling    = 64 * 1024 * 1024

	// Cost targets.
)

// EffortTier names a normalized reasoning effort tier.
type EffortTier string

// EffortTier values match the kept reference strings.
const (
	EffortTierLow    EffortTier = "low"
	EffortTierMedium EffortTier = "medium"
	EffortTierHigh   EffortTier = "high"
	EffortTierXHigh  EffortTier = "xhigh"
	EffortTierMax    EffortTier = "max"
)

// ParseEffortTier validates an EffortTier string.
func ParseEffortTier(raw string) (EffortTier, error) {
	switch EffortTier(raw) {
	case EffortTierLow, EffortTierMedium, EffortTierHigh, EffortTierXHigh, EffortTierMax:
		return EffortTier(raw), nil
	default:
		return "", fmt.Errorf("invalid effort tier %q", raw)
	}
}

// EffortDeclaration holds either an explicit EffortTier or "auto".
type EffortDeclaration string

// EffortDeclarationAuto defers effort resolution to the runtime resolver.
const EffortDeclarationAuto EffortDeclaration = effortAutoLiteral

// ParseEffortDeclaration validates an EffortDeclaration string.
func ParseEffortDeclaration(raw string) (EffortDeclaration, error) {
	if raw == effortAutoLiteral {
		return EffortDeclarationAuto, nil
	}
	tier, err := ParseEffortTier(raw)
	if err != nil {
		return "", err
	}
	return EffortDeclaration(tier), nil
}

// ThinkingDeclaration holds either an explicit boolean thinking toggle or auto mode.
type ThinkingDeclaration struct {
	Auto    bool
	Enabled bool
}

func decodeThinkingDeclarationValue(val Value, base Path) (ThinkingDeclaration, []Issue) {
	switch val.Kind {
	case KindBool:
		return ThinkingDeclaration{Enabled: val.Bool}, nil
	case KindString:
		switch val.Text {
		case boolTrueLiteral:
			return ThinkingDeclaration{Enabled: true}, nil
		case boolFalseLiteral:
			return ThinkingDeclaration{Enabled: false}, nil
		case effortAutoLiteral:
			return ThinkingDeclaration{Auto: true}, nil
		}
	case KindAbsent, KindNull, KindInt, KindFloat, KindDatetime, KindLocalDatetime, KindDate,
		KindTime, KindList, KindMap:
	}
	return ThinkingDeclaration{}, []Issue{{
		Path: base, Code: IssueInvalidValue, Message: "expected boolean or auto",
	}}
}

// CompatibleChatProfile selects an OpenAI-compatible Chat Completions profile.
type CompatibleChatProfile string

// CompatibleChatProfile values match the kept reference strings.
const (
	CompatibleProfileOpenAI     CompatibleChatProfile = "openai"
	CompatibleProfileDeepSeek   CompatibleChatProfile = "deepseek"
	CompatibleProfileLocalTest  CompatibleChatProfile = "local-test"
	CompatibleProfileSelfHosted CompatibleChatProfile = "self-hosted"
)

// ParseCompatibleChatProfile validates a CompatibleChatProfile string.
func ParseCompatibleChatProfile(raw string) (CompatibleChatProfile, error) {
	switch CompatibleChatProfile(raw) {
	case CompatibleProfileOpenAI, CompatibleProfileDeepSeek, CompatibleProfileLocalTest, CompatibleProfileSelfHosted:
		return CompatibleChatProfile(raw), nil
	default:
		return "", fmt.Errorf("invalid compatible chat profile %q", raw)
	}
}

// CompatibleChatOverride holds partial profile-scoped OpenAI-compatible settings.
type CompatibleChatOverride struct {
	Profile               Field[CompatibleChatProfile]
	Endpoint              Field[string]
	Model                 Field[string]
	AllowInsecureLoopback Field[bool]
	SupportsToolChoice    Field[bool]
	Headers               map[string]string
	HasHeaders            bool
	KeyEnv                Field[string]
	MaxResponseBytes      Field[int]
	MaxToolArgumentBytes  Field[int]
	MaxHistoryBytes       Field[int]
}

// CompatibleChatConfig holds fully resolved OpenAI-compatible chat settings.
type CompatibleChatConfig struct {
	Profile               CompatibleChatProfile
	Endpoint              Field[string]
	Model                 Field[string]
	AllowInsecureLoopback bool
	SupportsToolChoice    Field[bool]
	Headers               map[string]string
	HasHeaders            bool
	KeyEnv                Field[string]
	MaxResponseBytes      int
	MaxToolArgumentBytes  int
	MaxHistoryBytes       int
}

// MockConfig holds [ai.mock] settings.
type MockConfig struct {
	Strategy     leaf.MockStrategy
	FixturesDir  Field[string]
	ErrorMessage Field[string]
	DelayMs      Field[float64]
	Strict       Field[bool]
}

// AiConfig holds the [ai] configuration section.
type AiConfig struct {
	Provider    string
	Model       Field[string]
	BaseURL     Field[string]
	TimeoutMs   Field[float64]
	MaxTokens   Field[float64]
	Temperature Field[float64]
	Mock        *MockConfig
	Compatible  *CompatibleChatOverride
}

// BudgetPolicy holds prompt budget enforcement overrides.
type BudgetPolicy struct {
	Cloud            bool
	Local            bool
	Enabled          Field[bool]
	CostTargetTokens Field[int]
}

func decodeProviderTypeValue(val Value, base Path) (string, error) {
	s, issues := nonEmptyString(val, base, nil)
	if len(issues) > 0 {
		return "", &ValidationError{Issues: issues}
	}
	return s, nil
}

func compatibleChatKnownKeys() []string {
	return []string{
		keyProfile, keyEndpoint, keyModel, keyAllowInsecureLoopback, keySupportsToolChoice,
		keyHeaders, keyKeyEnv, keyMaxResponseBytes, keyMaxToolArgumentBytes, keyMaxHistoryBytes,
	}
}

func decodeCompatibleChatOverrideValue(val Value, base Path) (CompatibleChatOverride, error) {
	kept, issues := decodeObjectKeys(val, compatibleChatKnownKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return CompatibleChatOverride{}, &ValidationError{Issues: issues}
	}
	var out CompatibleChatOverride
	out.Profile, issues = optionalEnumField(kept, keyProfile, ParseCompatibleChatProfile, base, issues)
	out.Endpoint, issues = optionalStringField(kept, keyEndpoint, base, issues)
	out.Model, issues = optionalStringField(kept, keyModel, base, issues)
	out.AllowInsecureLoopback, issues = optionalBoolField(kept, keyAllowInsecureLoopback, base, issues)
	out.SupportsToolChoice, issues = optionalBoolField(kept, keySupportsToolChoice, base, issues)
	if hv, ok := kept[keyHeaders]; ok {
		hdrs, hErr := decodeServiceHeadersValue(hv, base.Append(KeySeg(keyHeaders)))
		if hErr != nil {
			issues = append(issues, extractIssues(hErr)...)
		} else {
			out.Headers = hdrs
			out.HasHeaders = true
		}
	}
	if kv, ok := kept[keyKeyEnv]; ok {
		k, errs := validatePatternString(kv, envVarNamePattern, base.Append(KeySeg(keyKeyEnv)))
		if len(errs) > 0 {
			issues = append(issues, errs...)
		} else {
			out.KeyEnv = Set(k)
		}
	}
	byteBounds := rangeInt(1, compatibleByteLimitCeiling)
	out.MaxResponseBytes, issues = optionalIntField(kept, keyMaxResponseBytes, byteBounds, base, issues)
	out.MaxToolArgumentBytes, issues = optionalIntField(kept, keyMaxToolArgumentBytes, byteBounds, base, issues)
	out.MaxHistoryBytes, issues = optionalIntField(kept, keyMaxHistoryBytes, byteBounds, base, issues)
	if len(issues) > 0 {
		return CompatibleChatOverride{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeCompatibleChatConfigValue(val Value, base Path) (CompatibleChatConfig, error) {
	ovr, err := decodeCompatibleChatOverrideValue(val, base)
	if err != nil {
		return CompatibleChatConfig{}, err
	}
	var issues []Issue
	if !ovr.Profile.IsSet() {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyProfile)), Code: IssueInvalidType, Message: msgExpectedString,
		})
	}
	out := CompatibleChatConfig{
		Profile:               ovr.Profile.Value,
		Endpoint:              ovr.Endpoint,
		Model:                 ovr.Model,
		AllowInsecureLoopback: ApplyDefault(ovr.AllowInsecureLoopback, defaultAllowInsecureLoopback),
		SupportsToolChoice:    ovr.SupportsToolChoice,
		Headers:               ovr.Headers,
		HasHeaders:            ovr.HasHeaders,
		KeyEnv:                ovr.KeyEnv,
		MaxResponseBytes:      ApplyDefault(ovr.MaxResponseBytes, defaultCompatibleMaxRespBytes),
		MaxToolArgumentBytes:  ApplyDefault(ovr.MaxToolArgumentBytes, defaultCompatibleMaxToolBytes),
		MaxHistoryBytes:       ApplyDefault(ovr.MaxHistoryBytes, defaultCompatibleMaxHistBytes),
	}
	issues = append(issues, validateCompatibleChatRules(out, base)...)
	if len(issues) > 0 {
		return CompatibleChatConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func validateCompatibleChatRules(cfg CompatibleChatConfig, base Path) []Issue {
	var issues []Issue
	if cfg.Profile == compatibleSelfHostedProfile {
		if cfg.Endpoint.Value == "" || cfg.Model.Value == "" {
			issues = append(issues, Issue{
				Path: base, Code: IssueCustom, Message: "self-hosted profile requires both endpoint and model",
			})
		}
		return issues
	}
	if cfg.SupportsToolChoice.IsSet() {
		issues = append(issues, Issue{
			Path: base, Code: IssueCustom, Message: "supports_tool_choice applies to the self-hosted profile only",
		})
	}
	if cfg.HasHeaders {
		issues = append(issues, Issue{
			Path: base, Code: IssueCustom, Message: "headers applies to the self-hosted profile only",
		})
	}
	if cfg.KeyEnv.IsSet() {
		issues = append(issues, Issue{
			Path: base, Code: IssueCustom, Message: "key_env applies to the self-hosted profile only",
		})
	}
	return issues
}

func decodeMockConfigValue(val Value, base Path) (MockConfig, []Issue) {
	known := []string{keyStrategy, keyFixturesDir, keyErrorMessage, keyDelayMs, keyStrict}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MockConfig{}, issues
	}
	out := MockConfig{Strategy: defaultMockStrategy}
	out.Strategy, issues = optionalEnumDefault(
		kept, keyStrategy, defaultMockStrategy, leaf.ParseMockStrategy, base, issues,
	)
	out.FixturesDir, issues = optionalStringField(kept, keyFixturesDir, base, issues)
	out.ErrorMessage, issues = optionalStringField(kept, keyErrorMessage, base, issues)
	out.DelayMs, issues = optionalFloatField(kept, keyDelayMs, posFloat(), base, issues)
	out.Strict, issues = optionalBoolField(kept, keyStrict, base, issues)
	return out, issues
}

func decodeAiConfigValue(val Value, base Path) (AiConfig, error) {
	known := []string{
		keyProvider, keyModel, keyBaseURL, keyTimeoutMs,
		keyMaxTokens, keyTemperature, keyMock, keyCompatible,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return AiConfig{}, &ValidationError{Issues: issues}
	}
	out := AiConfig{Provider: defaultAIProvider}
	if pv, ok := kept[keyProvider]; ok {
		out.Provider, issues = nonEmptyString(pv, base.Append(KeySeg(keyProvider)), issues)
	}
	out.Model, issues = optionalStringField(kept, keyModel, base, issues)
	out.BaseURL, issues = optionalStringField(kept, keyBaseURL, base, issues)
	if out.BaseURL.IsSet() && out.BaseURL.Value != "" && !isValidURL(out.BaseURL.Value) {
		issues = append(issues, Issue{Path: base.Append(KeySeg(keyBaseURL)), Code: IssueCustom, Message: msgInvalidURL})
	}
	out.TimeoutMs, issues = optionalFloatField(kept, keyTimeoutMs, posFloat(), base, issues)
	out.MaxTokens, issues = optionalFloatField(kept, keyMaxTokens, posFloat(), base, issues)
	tempBounds := rangeFloat(defaultAITemperatureMin, defaultAITemperatureMax)
	out.Temperature, issues = optionalFloatField(kept, keyTemperature, tempBounds, base, issues)
	if mv, ok := kept[keyMock]; ok {
		mockCfg, mIssues := decodeMockConfigValue(mv, base.Append(KeySeg(keyMock)))
		issues = append(issues, mIssues...)
		out.Mock = &mockCfg
	} else {
		out.Mock = &MockConfig{Strategy: defaultMockStrategy}
	}
	if cv, ok := kept[keyCompatible]; ok {
		compat, cErr := decodeCompatibleChatOverrideValue(cv, base.Append(KeySeg(keyCompatible)))
		if cErr != nil {
			issues = append(issues, extractIssues(cErr)...)
		} else {
			out.Compatible = &compat
		}
	}
	if len(issues) > 0 {
		return AiConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeBudgetPolicyValue(val Value, base Path) (BudgetPolicy, error) {
	known := []string{keyCloud, keyLocal, keyEnabled, keyCostTargetTokens}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return BudgetPolicy{}, &ValidationError{Issues: issues}
	}
	out := BudgetPolicy{Cloud: defaultBudgetCloudEnabled, Local: defaultBudgetLocalEnabled}
	out.Cloud, issues = optionalBool(kept, keyCloud, defaultBudgetCloudEnabled, base, issues)
	out.Local, issues = optionalBool(kept, keyLocal, defaultBudgetLocalEnabled, base, issues)
	out.Enabled, issues = optionalBoolField(kept, keyEnabled, base, issues)
	out.CostTargetTokens, issues = optionalIntField(
		kept, keyCostTargetTokens, minInt(minCostTargetTokensPerRequest), base, issues,
	)
	if len(issues) > 0 {
		return BudgetPolicy{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requireEnum[T ~string](
	fields map[string]Value,
	key string,
	parse func(string) (T, error),
	base Path,
	issues []Issue,
) (T, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	parsed, err := parseEnumField(v, p, parse)
	if err != nil {
		return "", append(issues, extractIssues(err)...)
	}
	return parsed, issues
}

func optionalNonEmptyStringField(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (Field[string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[string](), issues
	}
	s, sIssues := nonEmptyString(v, base.Append(KeySeg(key)), nil)
	if len(sIssues) > 0 {
		return Absent[string](), append(issues, sIssues...)
	}
	return Set(s), issues
}

func decodeThinkingDeclarationDecoder(val Value, base Path) (ThinkingDeclaration, error) {
	decl, issues := decodeThinkingDeclarationValue(val, base)
	if len(issues) > 0 {
		return ThinkingDeclaration{}, &ValidationError{Issues: issues}
	}
	return decl, nil
}
