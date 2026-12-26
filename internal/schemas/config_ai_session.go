package schemas

import (
	"fmt"
)

const (
	keyMaxOutputTokens    = "max_output_tokens"
	keyMaxTotalTokens     = "max_total_tokens"
	keyClaudeAllowedTools = "claude_allowed_tools"
	keyCodexSandbox       = "codex_sandbox"
	keyOpencodeBash       = "opencode_bash"
	keyWorkspaceTmp       = "workspace_tmp"
	keyToolExposure       = "tool_exposure"
	keyProviderTools      = "provider_tools"
	keyBinOverrides       = "bin_overrides"
	keyTokenBudget        = "token_budget"
	keyPermittedPaths     = "permitted_paths"
	keyHardenPermissions  = "harden_permissions"

	defaultHardenPermissions = false
	defaultDelegateEnabled   = false
	defaultWorkspaceTmp      = false

	maxClaudeAllowedTools = 20
)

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
