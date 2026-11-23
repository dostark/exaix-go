package schemas

import (
	"fmt"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	compatibleByteLimitCeiling    = 64 * 1024 * 1024
	defaultCompatibleMaxRespBytes = 8 * 1024 * 1024
	defaultCompatibleMaxToolBytes = 64 * 1024
	defaultCompatibleMaxHistBytes = 8 * 1024 * 1024
	defaultAITemperatureMin       = 0.0
	defaultAITemperatureMax       = 2.0
	minCostTargetTokensPerRequest = 5043
	maxClaudeAllowedTools         = 20
	envVarNamePattern             = `^[A-Z][A-Z0-9_]*$`
	effortAutoLiteral             = "auto"
	boolTrueLiteral               = "true"
	boolFalseLiteral              = "false"
	compatibleSelfHostedProfile   = CompatibleChatProfile("self-hosted")
	defaultBudgetCloudEnabled     = true
	defaultBudgetLocalEnabled     = true
	defaultHardenPermissions      = false
	defaultDelegateEnabled        = false
	defaultWorkspaceTmp           = false
	defaultAllowInsecureLoopback  = false
	defaultMockStrategy           = leaf.MockStrategyRecorded
	defaultAIProvider             = string(leaf.ProviderMock)
	defaultSessionLaunchMode      = SessionLaunchModeAdvisory
	defaultCodexSandbox           = CodexSandboxReadOnly
	defaultOpencodeBash           = OpencodeBashDeny
	defaultCliToolExposure        = CliToolExposureDefault
	keyProfile                    = "profile"
	keyEndpoint                   = "endpoint"
	keyModel                      = "model"
	keyAllowInsecureLoopback      = "allow_insecure_loopback"
	keySupportsToolChoice         = "supports_tool_choice"
	keyHeaders                    = "headers"
	keyKeyEnv                     = "key_env"
	keyMaxResponseBytes           = "max_response_bytes"
	keyMaxToolArgumentBytes       = "max_tool_argument_bytes"
	keyMaxHistoryBytes            = "max_history_bytes"
	keyStrategy                   = "strategy"
	keyFixturesDir                = "fixtures_dir"
	keyErrorMessage               = "error_message"
	keyDelayMs                    = "delay_ms"
	keyStrict                     = "strict"
	keyProvider                   = "provider"
	keyBaseURL                    = "base_url"
	keyTimeoutMs                  = "timeout_ms"
	keyMaxTokens                  = "max_tokens"
	keyTemperature                = "temperature"
	keyMock                       = "mock"
	keyCompatible                 = "compatible"
	keyCloud                      = "cloud"
	keyLocal                      = "local"
	keyEnabled                    = "enabled"
	keyCostTargetTokens           = "costTargetTokens"
	keyMaxInputTokens             = "max_input_tokens"
	keyMaxOutputTokens            = "max_output_tokens"
	keyMaxTotalTokens             = "max_total_tokens"
	keyClaudeAllowedTools         = "claude_allowed_tools"
	keyCodexSandbox               = "codex_sandbox"
	keyOpencodeBash               = "opencode_bash"
	keyWorkspaceTmp               = "workspace_tmp"
	keyTool                       = "tool"
	keyEffort                     = "effort"
	keyToolExposure               = "tool_exposure"
	keyProviderTools              = "provider_tools"
	keyBinOverrides               = "bin_overrides"
	keyName                       = "name"
	keyGates                      = "gates"
	keyLaunchMode                 = "launch_mode"
	keyTokenBudget                = "token_budget"
	keyPermittedPaths             = "permitted_paths"
	keyHardenPermissions          = "harden_permissions"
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
	case KindNull, KindInt, KindFloat, KindList, KindMap, KindTime:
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

// SessionTool identifies a supported external session delegation CLI tool.
type SessionTool string

// SessionTool values match the kept reference strings.
const (
	SessionToolClaudeCode SessionTool = "claude-code"
	SessionToolOpenCode   SessionTool = "opencode"
	SessionToolCodex      SessionTool = "codex"
	SessionToolCursor     SessionTool = "cursor"
	SessionToolVSCode     SessionTool = "vscode"
)

// ParseSessionTool validates a SessionTool string.
func ParseSessionTool(raw string) (SessionTool, error) {
	switch SessionTool(raw) {
	case SessionToolClaudeCode, SessionToolOpenCode, SessionToolCodex, SessionToolCursor, SessionToolVSCode:
		return SessionTool(raw), nil
	default:
		return "", fmt.Errorf("invalid session tool %q", raw)
	}
}

// SessionLaunchMode selects how a delegated session tool launches.
type SessionLaunchMode string

// SessionLaunchMode values match the kept reference strings.
const (
	SessionLaunchModeAdvisory   SessionLaunchMode = "advisory"
	SessionLaunchModeSupervised SessionLaunchMode = "supervised"
	SessionLaunchModeHeadless   SessionLaunchMode = "headless"
)

// ParseSessionLaunchMode validates a SessionLaunchMode string.
func ParseSessionLaunchMode(raw string) (SessionLaunchMode, error) {
	switch SessionLaunchMode(raw) {
	case SessionLaunchModeAdvisory, SessionLaunchModeSupervised, SessionLaunchModeHeadless:
		return SessionLaunchMode(raw), nil
	default:
		return "", fmt.Errorf("invalid session launch mode %q", raw)
	}
}

// SessionGate names a delegation gate.
type SessionGate string

// SessionGate values match the kept reference strings.
const (
	SessionGateRefinement  SessionGate = "refinement"
	SessionGatePlanReview  SessionGate = "plan_review"
	SessionGateCodeChanges SessionGate = "code_changes"
	SessionGateReview      SessionGate = "review"
)

// ParseSessionGate validates a SessionGate string.
func ParseSessionGate(raw string) (SessionGate, error) {
	switch SessionGate(raw) {
	case SessionGateRefinement, SessionGatePlanReview, SessionGateCodeChanges, SessionGateReview:
		return SessionGate(raw), nil
	default:
		return "", fmt.Errorf("invalid session gate %q", raw)
	}
}

// SessionTokenBudget holds token limits for a delegated session.
type SessionTokenBudget struct {
	MaxInputTokens  int
	MaxOutputTokens int
	MaxTotalTokens  int
}

// CodexSandboxMode selects the Codex sandbox level for CLI provider calls.
type CodexSandboxMode string

// CodexSandboxMode values match the kept reference strings.
const (
	CodexSandboxReadOnly       CodexSandboxMode = "read-only"
	CodexSandboxWorkspaceWrite CodexSandboxMode = "workspace-write"
)

// ParseCodexSandboxMode validates a CodexSandboxMode string.
func ParseCodexSandboxMode(raw string) (CodexSandboxMode, error) {
	switch CodexSandboxMode(raw) {
	case CodexSandboxReadOnly, CodexSandboxWorkspaceWrite:
		return CodexSandboxMode(raw), nil
	default:
		return "", fmt.Errorf("invalid codex sandbox mode %q", raw)
	}
}

// OpencodeBashMode selects the OpenCode bash permission for CLI provider calls.
type OpencodeBashMode string

// OpencodeBashMode values match the kept reference strings.
const (
	OpencodeBashAllow OpencodeBashMode = "allow"
	OpencodeBashDeny  OpencodeBashMode = "deny"
)

// ParseOpencodeBashMode validates an OpencodeBashMode string.
func ParseOpencodeBashMode(raw string) (OpencodeBashMode, error) {
	switch OpencodeBashMode(raw) {
	case OpencodeBashAllow, OpencodeBashDeny:
		return OpencodeBashMode(raw), nil
	default:
		return "", fmt.Errorf("invalid opencode bash mode %q", raw)
	}
}

// CliToolExposure selects the native CLI tool catalog mode.
type CliToolExposure string

// CliToolExposure values match the kept reference strings.
const (
	CliToolExposureDefault   CliToolExposure = "default"
	CliToolExposureShellOnly CliToolExposure = "shell_only"
)

// ParseCliToolExposure validates a CliToolExposure string.
func ParseCliToolExposure(raw string) (CliToolExposure, error) {
	switch CliToolExposure(raw) {
	case CliToolExposureDefault, CliToolExposureShellOnly:
		return CliToolExposure(raw), nil
	default:
		return "", fmt.Errorf("invalid tool exposure %q", raw)
	}
}

// CliDelegateProviderTools holds opt-in native-tool settings for direct CLI provider calls.
type CliDelegateProviderTools struct {
	ClaudeAllowedTools []string
	CodexSandbox       CodexSandboxMode
	OpencodeBash       OpencodeBashMode
	WorkspaceTmp       bool
}

// SessionDelegateProvider holds gateway routing details for a delegated tool.
type SessionDelegateProvider struct {
	Name    string
	KeyEnv  string
	BaseURL Field[string]
}

// CliDelegateConfig holds the [cli_delegate] configuration block.
type CliDelegateConfig struct {
	Enabled       bool
	Tool          SessionTool
	Model         Field[string]
	Effort        Field[string]
	ToolExposure  CliToolExposure
	ProviderTools *CliDelegateProviderTools
	BinOverrides  []string
	Provider      *SessionDelegateProvider
}

// SessionDelegateConfig holds the [session_delegate] configuration block.
type SessionDelegateConfig struct {
	Enabled           bool
	Tool              SessionTool
	Model             Field[string]
	Gates             []SessionGate
	LaunchMode        SessionLaunchMode
	TokenBudget       *SessionTokenBudget
	BinOverrides      []string
	PermittedPaths    []string
	Provider          *SessionDelegateProvider
	HardenPermissions bool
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

func decodeSessionTokenBudgetValue(val Value, base Path) (SessionTokenBudget, error) {
	known := []string{keyMaxInputTokens, keyMaxOutputTokens, keyMaxTotalTokens}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SessionTokenBudget{}, &ValidationError{Issues: issues}
	}
	var out SessionTokenBudget
	out.MaxInputTokens, issues = requirePositiveInt(kept, keyMaxInputTokens, base, issues)
	out.MaxOutputTokens, issues = requirePositiveInt(kept, keyMaxOutputTokens, base, issues)
	out.MaxTotalTokens, issues = requirePositiveInt(kept, keyMaxTotalTokens, base, issues)
	if len(issues) > 0 {
		return SessionTokenBudget{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requirePositiveInt(fields map[string]Value, key string, base Path, issues []Issue) (int, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedInteger})
	}
	n, err := parsePositiveInt(v, p)
	if err != nil {
		return 0, append(issues, extractIssues(err)...)
	}
	return n, issues
}

func decodeCliDelegateProviderToolsValue(val Value, base Path) (CliDelegateProviderTools, error) {
	known := []string{keyClaudeAllowedTools, keyCodexSandbox, keyOpencodeBash, keyWorkspaceTmp}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return CliDelegateProviderTools{}, &ValidationError{Issues: issues}
	}
	out := CliDelegateProviderTools{
		CodexSandbox: defaultCodexSandbox,
		OpencodeBash: defaultOpencodeBash,
		WorkspaceTmp: defaultWorkspaceTmp,
	}
	if av, ok := kept[keyClaudeAllowedTools]; ok {
		p := base.Append(KeySeg(keyClaudeAllowedTools))
		items, aIssues := decodeNonEmptyStringSlice(av, p, 0, maxClaudeAllowedTools)
		issues = append(issues, aIssues...)
		out.ClaudeAllowedTools = items
	}
	out.CodexSandbox, issues = optionalEnumDefault(
		kept, keyCodexSandbox, defaultCodexSandbox, ParseCodexSandboxMode, base, issues,
	)
	out.OpencodeBash, issues = optionalEnumDefault(
		kept, keyOpencodeBash, defaultOpencodeBash, ParseOpencodeBashMode, base, issues,
	)
	out.WorkspaceTmp, issues = optionalBool(kept, keyWorkspaceTmp, defaultWorkspaceTmp, base, issues)
	if len(issues) > 0 {
		return CliDelegateProviderTools{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeNonEmptyStringSlice(val Value, base Path, minLen, maxLen int) ([]string, []Issue) {
	if val.Kind != KindList {
		return nil, []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedArray}}
	}
	var issues []Issue
	if minLen > 0 && len(val.Items) < minLen {
		issues = append(issues, Issue{
			Path: base, Code: IssueTooSmall, Message: fmt.Sprintf("must have at least %d items", minLen),
		})
	}
	if maxLen > 0 && len(val.Items) > maxLen {
		issues = append(issues, Issue{
			Path: base, Code: IssueTooBig, Message: fmt.Sprintf("must have at most %d items", maxLen),
		})
	}
	out := make([]string, 0, len(val.Items))
	for i, item := range val.Items {
		s, itemIssues := nonEmptyString(item, base.Append(IndexSeg(i)), nil)
		if len(itemIssues) > 0 {
			issues = append(issues, itemIssues...)
			continue
		}
		out = append(out, s)
	}
	return out, issues
}

func decodeSessionDelegateProviderValue(val Value, base Path) (SessionDelegateProvider, []Issue) {
	known := []string{keyName, keyKeyEnv, keyBaseURL}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SessionDelegateProvider{}, issues
	}
	var out SessionDelegateProvider
	out.Name, issues = requireNonEmptyString(kept, keyName, base, issues)
	out.KeyEnv, issues = requireNonEmptyString(kept, keyKeyEnv, base, issues)
	out.BaseURL, issues = optionalStringField(kept, keyBaseURL, base, issues)
	if out.BaseURL.IsSet() && !isValidURL(out.BaseURL.Value) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyBaseURL)), Code: IssueInvalidString, Message: msgInvalidURL,
		})
	}
	return out, issues
}

func decodeCliDelegateConfigValue(val Value, base Path) (CliDelegateConfig, error) {
	known := []string{
		keyEnabled, keyTool, keyModel, keyEffort,
		keyToolExposure, keyProviderTools, keyBinOverrides, keyProvider,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return CliDelegateConfig{}, &ValidationError{Issues: issues}
	}
	out := CliDelegateConfig{Enabled: defaultDelegateEnabled, ToolExposure: defaultCliToolExposure}
	out.Enabled, issues = optionalBool(kept, keyEnabled, defaultDelegateEnabled, base, issues)
	out.Tool, issues = requireEnum(kept, keyTool, ParseSessionTool, base, issues)
	out.Model, issues = optionalNonEmptyStringField(kept, keyModel, base, issues)
	out.Effort, issues = optionalNonEmptyStringField(kept, keyEffort, base, issues)
	out.ToolExposure, issues = optionalEnumDefault(
		kept, keyToolExposure, defaultCliToolExposure, ParseCliToolExposure, base, issues,
	)
	if ptv, ok := kept[keyProviderTools]; ok {
		pt, ptErr := decodeCliDelegateProviderToolsValue(ptv, base.Append(KeySeg(keyProviderTools)))
		if ptErr != nil {
			issues = append(issues, extractIssues(ptErr)...)
		} else {
			out.ProviderTools = &pt
		}
	}
	out.BinOverrides, issues = optionalStringSlice(kept, keyBinOverrides, base, issues)
	if pv, ok := kept[keyProvider]; ok {
		prov, pIssues := decodeSessionDelegateProviderValue(pv, base.Append(KeySeg(keyProvider)))
		issues = append(issues, pIssues...)
		out.Provider = &prov
	}
	if len(issues) > 0 {
		return CliDelegateConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSessionDelegateConfigValue(val Value, base Path) (SessionDelegateConfig, error) {
	known := []string{
		keyEnabled, keyTool, keyModel, keyGates, keyLaunchMode,
		keyTokenBudget, keyBinOverrides, keyPermittedPaths, keyProvider, keyHardenPermissions,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SessionDelegateConfig{}, &ValidationError{Issues: issues}
	}
	out := SessionDelegateConfig{
		Enabled:           defaultDelegateEnabled,
		LaunchMode:        defaultSessionLaunchMode,
		HardenPermissions: defaultHardenPermissions,
	}
	out.Enabled, issues = optionalBool(kept, keyEnabled, defaultDelegateEnabled, base, issues)
	out.Tool, issues = requireEnum(kept, keyTool, ParseSessionTool, base, issues)
	out.Model, issues = optionalNonEmptyStringField(kept, keyModel, base, issues)
	out.Gates, issues = decodeRequiredGates(kept, base, issues)
	out.LaunchMode, issues = optionalEnumDefault(
		kept, keyLaunchMode, defaultSessionLaunchMode, ParseSessionLaunchMode, base, issues,
	)
	if tbv, ok := kept[keyTokenBudget]; ok {
		tb, tbErr := decodeSessionTokenBudgetValue(tbv, base.Append(KeySeg(keyTokenBudget)))
		if tbErr != nil {
			issues = append(issues, extractIssues(tbErr)...)
		} else {
			out.TokenBudget = &tb
		}
	}
	out.BinOverrides, issues = optionalStringSlice(kept, keyBinOverrides, base, issues)
	if ppv, ok := kept[keyPermittedPaths]; ok {
		paths, ppIssues := decodeNonEmptyStringSlice(ppv, base.Append(KeySeg(keyPermittedPaths)), 1, 0)
		issues = append(issues, ppIssues...)
		out.PermittedPaths = paths
	}
	if pv, ok := kept[keyProvider]; ok {
		prov, pIssues := decodeSessionDelegateProviderValue(pv, base.Append(KeySeg(keyProvider)))
		issues = append(issues, pIssues...)
		out.Provider = &prov
	}
	out.HardenPermissions, issues = optionalBool(kept, keyHardenPermissions, defaultHardenPermissions, base, issues)
	if len(issues) > 0 {
		return SessionDelegateConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequiredGates(fields map[string]Value, base Path, issues []Issue) ([]SessionGate, []Issue) {
	gv, ok := fields[keyGates]
	p := base.Append(KeySeg(keyGates))
	if !ok || gv.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	if len(gv.Items) == 0 {
		return nil, append(issues, Issue{Path: p, Code: IssueTooSmall, Message: msgMustNotBeEmpty})
	}
	out := make([]SessionGate, 0, len(gv.Items))
	for i, item := range gv.Items {
		g, err := parseEnumField(item, p.Append(IndexSeg(i)), ParseSessionGate)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out = append(out, g)
	}
	return out, issues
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

func registerAIConfigDecoders(registry map[string]Decoder) {
	registry["ai_config.ProviderTypeSchema"] = structuredDecoder(decodeProviderTypeValue)
	registry["ai_config.CompatibleChatOverrideSchema"] = structuredDecoder(decodeCompatibleChatOverrideValue)
	registry["ai_config.CompatibleChatConfigSchema"] = structuredDecoder(decodeCompatibleChatConfigValue)
	registry["ai_config.AiConfigSchema"] = structuredDecoder(decodeAiConfigValue)
	registry["model_intent.EffortTierSchema"] = stringEnumDecoder(ParseEffortTier)
	registry["model_intent.EffortDeclarationSchema"] = stringEnumDecoder(ParseEffortDeclaration)
	registry["model_intent.ThinkingDeclarationSchema"] = structuredDecoder(decodeThinkingDeclarationDecoder)
	registry["prompt_budget.ZBudgetPolicy"] = structuredDecoder(decodeBudgetPolicyValue)
	registry["session_delegate.SessionToolSchema"] = stringEnumDecoder(ParseSessionTool)
	registry["session_delegate.SessionLaunchModeSchema"] = stringEnumDecoder(ParseSessionLaunchMode)
	registry["session_delegate.SessionTokenBudgetSchema"] = structuredDecoder(decodeSessionTokenBudgetValue)
	registry["session_delegate.CliDelegateProviderToolsSchema"] = structuredDecoder(decodeCliDelegateProviderToolsValue)
	registry["session_delegate.CliDelegateConfigSchema"] = structuredDecoder(decodeCliDelegateConfigValue)
	registry["session_delegate.SessionDelegateConfigSchema"] = structuredDecoder(decodeSessionDelegateConfigValue)
}
