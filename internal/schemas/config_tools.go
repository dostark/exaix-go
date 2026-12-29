package schemas

import (
	"path"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyPolicyRoot           = "policy_root"
	keyFindingsLimit        = "findings_limit"
	keyJSONMaxBytes         = "json_max_bytes"
	keyStderrMaxBytes       = "stderr_max_bytes"
	keyBatchMaxFiles        = "batch_max_files"
	keyGitMaxBytes          = "git_max_bytes"
	keyStrictParams         = "strict_params"
	keyParallelCalls        = "parallel_calls"
	keyMaxCallsPerTurn      = "max_calls_per_turn"
	keyMaxConcurrentCalls   = "max_concurrent_calls"
	keyMaxCallArgumentBytes = "max_call_argument_bytes"
	keyMaxRoundReplayBytes  = "max_round_replay_bytes"
	keyMaxResultTokens      = "max_result_tokens"
	keyMaxFileBytes         = "max_file_bytes"
	keyFetchURL             = "fetch_url"
	keyGrepSearch           = "grep_search"
	keyConfirmationTimeoutS = "confirmation_timeout_s"
	keyAllowedDomains       = "allowed_domains"
	keyMaxResponseSizeKB    = "max_response_size_kb"
	keyMaxResults           = "max_results"
	keyExcludeDirs          = "exclude_dirs"
	keyRunCommand           = "run_command"
	keyRunCommandImage      = "image"
	keyStallTimeoutMs       = "stall_timeout_ms"
	keyMaxOutputBytes       = "max_output_bytes"
	keyMemoryLimit          = "memory_limit"
	keyCPULimit             = "cpu_limit"
	keyPIDsLimit            = "pids_limit"
	keyTmpfsLimit           = "tmpfs_limit"
	keyWorkDiskLimit        = "work_disk_limit"

	// Defaults.
	defaultLintPolicyRoot    = "lint"
	defaultToolsStrictParams = false

	// Lint.
	defaultLintBatchMaxFiles  = 32
	maxLintBatchFiles         = 128
	defaultLintFindingsLimit  = 50
	maxLintFindings           = 1000
	defaultLintGitMaxBytes    = 16777216
	defaultLintJSONMaxBytes   = 8388608
	minLintJSONBytes          = 65536
	maxLintJSONBytes          = 67108864
	defaultLintStderrMaxBytes = 65536

	// Tools.
	minConfirmTimeoutS           = 10.0
	maxConfirmTimeoutS           = 3600.0
	defaultToolsMaxArgBytes      = 65536
	minToolsArgBytes             = 1024
	maxToolsArgBytes             = 1048576
	defaultToolsMaxCallsTurn     = 4
	minToolsMaxCalls             = 1
	maxToolsMaxCalls             = 20
	defaultToolsMaxConcurrent    = 4
	maxToolsMaxConcurrent        = 8
	defaultToolsMaxReplayBytes   = 1048576
	minToolsReplayBytes          = 16384
	maxToolsReplayBytes          = 16777216
	defaultToolsMaxResponseCalls = 64
	maxToolsMaxResponseCalls     = 128
	defaultToolsMaxResultTokens  = 2048
	minToolsResultTokens         = 128
	maxToolsResultTokens         = 16384
	defaultToolsMaxFileBytes     = 4 << 20
	minToolsFileBytes            = 1024
	maxToolsFileBytes            = 32 << 20

	// Web fetch and search.
	defaultFetchMaxRespKB = 50.0
	defaultFetchTimeoutMs = 5000.0
	defaultGrepMaxResults = 50.0

	// Run command.
	defaultRunCommandTimeoutMs      = 120000
	minRunCommandTimeoutMs          = 1000
	defaultRunCommandStallTimeoutMs = 30000
	minRunCommandStallTimeoutMs     = 1000
	maxRunCommandStallTimeoutMs     = 1800000
	defaultRunCommandMaxOutputBytes = 1048576
	minRunCommandMaxOutputBytes     = 4096
	maxRunCommandMaxOutputBytes     = 16777216
	defaultRunCommandPIDsLimit      = 64
	minRunCommandPIDsLimit          = 1
	maxRunCommandPIDsLimit          = 1024
	defaultRunCommandMemoryLimit    = "2g"
	defaultRunCommandCPULimit       = "2.0"
	defaultRunCommandTmpfsLimit     = "256m"
	defaultRunCommandWorkDiskLimit  = "1g"
	minRunCommandSizeBytes          = 1 << 20
	maxRunCommandMemoryBytes        = 32 << 30
	maxRunCommandTmpfsBytes         = 4 << 30
	maxRunCommandWorkDiskBytes      = 16 << 30
	maxRunCommandCPUs               = 64.0
	maxRunCommandImageBytes         = 255
	minRunCommandSizeLen            = 2
	maxRunCommandSizeDigits         = 6
	runCommandKibi                  = 1 << 10
	runCommandMebi                  = 1 << 20
	runCommandGibi                  = 1 << 30
	runCommandImageDigestDelimiter  = "@sha256:"
	msgTagOnlyImageRefused          = "tag_only_image_refused"
	msgRunCommandInvalidSize        = "invalid size limit"
	msgRunCommandInvalidCPULimit    = "invalid cpu limit"
)

// MaxRunCommandTimeoutMS is the longest accepted run_command timeout in milliseconds.
const MaxRunCommandTimeoutMS = 1800000

// LintSettings holds bounded operator settings for verification lint checks.
type LintSettings struct {
	PolicyRoot     string
	FindingsLimit  int
	JSONMaxBytes   int
	StderrMaxBytes int
	BatchMaxFiles  int
	GitMaxBytes    int
}

// FetchURLConfig holds [tools.fetch_url] settings.
type FetchURLConfig struct {
	Enabled           bool
	AllowedDomains    []string
	TimeoutMs         float64
	MaxResponseSizeKB float64
}

// GrepSearchConfig holds [tools.grep_search] settings.
type GrepSearchConfig struct {
	MaxResults  float64
	ExcludeDirs []string
}

// RunCommandConfig holds [tools.run_command] settings.
type RunCommandConfig struct {
	Enabled        bool
	Image          string
	TimeoutMS      int
	StallTimeoutMS int
	MaxOutputBytes int
	MemoryLimit    string
	CPULimit       string
	PIDsLimit      int
	TmpfsLimit     string
	WorkDiskLimit  string
}

// ToolsConfig holds the [tools] configuration section.
type ToolsConfig struct {
	StrictParams         bool
	ParallelCalls        leaf.ToolsRoundMode
	MaxCallsPerTurn      int
	MaxConcurrentCalls   int
	MaxResponseCalls     int
	MaxCallArgumentBytes int
	MaxRoundReplayBytes  int
	MaxResultTokens      int
	MaxFileBytes         int
	FetchURL             FetchURLConfig
	GrepSearch           GrepSearchConfig
	RunCommand           RunCommandConfig
	ConfirmationTimeoutS Field[float64]
}

func isLintPolicyRoot(raw string) bool {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "\\") {
		return false
	}
	cleaned := path.Clean(strings.ReplaceAll(raw, "\\", "/"))
	parts := strings.Split(cleaned, "/")
	return len(parts) > 0 && parts[0] == defaultLintPolicyRoot
}

func decodeLintSettingsValue(val Value, base Path) (LintSettings, error) {
	known := []string{
		keyPolicyRoot, keyFindingsLimit, keyJSONMaxBytes,
		keyStderrMaxBytes, keyBatchMaxFiles, keyGitMaxBytes,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return LintSettings{}, &ValidationError{Issues: issues}
	}
	out := defaultLintSettings()
	out.PolicyRoot, issues = optionalStringDefault(kept, keyPolicyRoot, out.PolicyRoot, base, issues)
	if !isLintPolicyRoot(out.PolicyRoot) {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(keyPolicyRoot)),
			Code:    IssueCustom,
			Message: "policy_root must be a relative path at or below the lint directory",
		})
	}
	out.FindingsLimit, issues = optionalIntDefault(
		kept, keyFindingsLimit, out.FindingsLimit, rangeInt(1, maxLintFindings), base, issues,
	)
	out.JSONMaxBytes, issues = optionalIntDefault(
		kept, keyJSONMaxBytes, out.JSONMaxBytes, rangeInt(minLintJSONBytes, maxLintJSONBytes), base, issues,
	)
	out.StderrMaxBytes, issues = optionalIntDefault(
		kept, keyStderrMaxBytes, out.StderrMaxBytes, rangeInt(minToolsArgBytes, maxToolsArgBytes), base, issues,
	)
	out.BatchMaxFiles, issues = optionalIntDefault(
		kept, keyBatchMaxFiles, out.BatchMaxFiles, rangeInt(1, maxLintBatchFiles), base, issues,
	)
	out.GitMaxBytes, issues = optionalIntDefault(
		kept, keyGitMaxBytes, out.GitMaxBytes, rangeInt(minLintJSONBytes, maxLintJSONBytes), base, issues,
	)
	if len(issues) > 0 {
		return LintSettings{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func defaultLintSettings() LintSettings {
	return LintSettings{
		PolicyRoot:     defaultLintPolicyRoot,
		FindingsLimit:  defaultLintFindingsLimit,
		JSONMaxBytes:   defaultLintJSONMaxBytes,
		StderrMaxBytes: defaultLintStderrMaxBytes,
		BatchMaxFiles:  defaultLintBatchMaxFiles,
		GitMaxBytes:    defaultLintGitMaxBytes,
	}
}

// DefaultGrepExcludeDirs returns the directories that a text search does not enter by default.
func DefaultGrepExcludeDirs() []string {
	return []string{gitDirName, "node_modules", "dist", "coverage"}
}

func defaultToolsConfig() ToolsConfig {
	return ToolsConfig{
		StrictParams:         defaultToolsStrictParams,
		ParallelCalls:        leaf.ToolsRoundModeAuto,
		MaxCallsPerTurn:      defaultToolsMaxCallsTurn,
		MaxConcurrentCalls:   defaultToolsMaxConcurrent,
		MaxResponseCalls:     defaultToolsMaxResponseCalls,
		MaxCallArgumentBytes: defaultToolsMaxArgBytes,
		MaxRoundReplayBytes:  defaultToolsMaxReplayBytes,
		MaxResultTokens:      defaultToolsMaxResultTokens,
		MaxFileBytes:         defaultToolsMaxFileBytes,
		FetchURL: FetchURLConfig{
			Enabled:           false,
			AllowedDomains:    []string{"deno.land", "docs.deno.com", "npmjs.com", "github.com", "stackoverflow.com"},
			TimeoutMs:         defaultFetchTimeoutMs,
			MaxResponseSizeKB: defaultFetchMaxRespKB,
		},
		GrepSearch: GrepSearchConfig{
			MaxResults:  defaultGrepMaxResults,
			ExcludeDirs: DefaultGrepExcludeDirs(),
		},
		RunCommand: defaultRunCommandConfig(),
	}
}

func defaultRunCommandConfig() RunCommandConfig {
	return RunCommandConfig{
		Enabled:        false,
		Image:          "",
		TimeoutMS:      defaultRunCommandTimeoutMs,
		StallTimeoutMS: defaultRunCommandStallTimeoutMs,
		MaxOutputBytes: defaultRunCommandMaxOutputBytes,
		MemoryLimit:    defaultRunCommandMemoryLimit,
		CPULimit:       defaultRunCommandCPULimit,
		PIDsLimit:      defaultRunCommandPIDsLimit,
		TmpfsLimit:     defaultRunCommandTmpfsLimit,
		WorkDiskLimit:  defaultRunCommandWorkDiskLimit,
	}
}

func decodeRunCommandConfig(
	val Value,
	fallback RunCommandConfig,
	base Path,
	issues []Issue,
) (RunCommandConfig, []Issue) {
	known := []string{
		keyEnabled, keyRunCommandImage, keyTimeoutMs, keyStallTimeoutMs, keyMaxOutputBytes,
		keyMemoryLimit, keyCPULimit, keyPIDsLimit, keyTmpfsLimit, keyWorkDiskLimit,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.Image, issues = optionalStringDefault(kept, keyRunCommandImage, out.Image, base, issues)
	out.TimeoutMS, issues = optionalIntDefault(
		kept, keyTimeoutMs, out.TimeoutMS, rangeInt(minRunCommandTimeoutMs, MaxRunCommandTimeoutMS), base, issues,
	)
	out.StallTimeoutMS, issues = optionalIntDefault(
		kept, keyStallTimeoutMs, out.StallTimeoutMS,
		rangeInt(minRunCommandStallTimeoutMs, maxRunCommandStallTimeoutMs), base, issues,
	)
	out.MaxOutputBytes, issues = optionalIntDefault(
		kept, keyMaxOutputBytes, out.MaxOutputBytes,
		rangeInt(minRunCommandMaxOutputBytes, maxRunCommandMaxOutputBytes), base, issues,
	)
	out.MemoryLimit, issues = optionalRunCommandSize(
		kept, keyMemoryLimit, out.MemoryLimit,
		minRunCommandSizeBytes, maxRunCommandMemoryBytes, base, issues,
	)
	out.CPULimit, issues = optionalRunCommandCPU(kept, keyCPULimit, out.CPULimit, base, issues)
	out.PIDsLimit, issues = optionalIntDefault(
		kept, keyPIDsLimit, out.PIDsLimit, rangeInt(minRunCommandPIDsLimit, maxRunCommandPIDsLimit), base, issues,
	)
	out.TmpfsLimit, issues = optionalRunCommandSize(
		kept, keyTmpfsLimit, out.TmpfsLimit,
		minRunCommandSizeBytes, maxRunCommandTmpfsBytes, base, issues,
	)
	out.WorkDiskLimit, issues = optionalRunCommandSize(
		kept, keyWorkDiskLimit, out.WorkDiskLimit,
		minRunCommandSizeBytes, maxRunCommandWorkDiskBytes, base, issues,
	)
	if (out.Image != "" || out.Enabled) && !isDigestPinnedRunCommandImage(out.Image) {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(keyRunCommandImage)),
			Code:    IssueCustom,
			Message: msgTagOnlyImageRefused,
		})
	}
	return out, issues
}

func optionalRunCommandSize(
	fields map[string]Value,
	key, fallback string,
	minBytes, maxBytes int64,
	base Path,
	issues []Issue,
) (string, []Issue) {
	v, ok := fields[key]
	if !ok {
		return fallback, issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindString {
		return fallback, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	bytes, valid := runCommandSizeBytes(v.Text)
	if !valid {
		return fallback, append(issues, Issue{Path: p, Code: IssueCustom, Message: msgRunCommandInvalidSize})
	}
	if bytes < minBytes {
		return fallback, append(issues, Issue{Path: p, Code: IssueTooSmall, Message: msgMustBePositive})
	}
	if bytes > maxBytes {
		return fallback, append(issues, Issue{Path: p, Code: IssueTooBig, Message: "size limit is too large"})
	}
	return v.Text, issues
}

func runCommandSizeBytes(raw string) (int64, bool) {
	if len(raw) < minRunCommandSizeLen {
		return 0, false
	}
	var multiplier int64
	switch raw[len(raw)-1] {
	case 'k':
		multiplier = runCommandKibi
	case 'm':
		multiplier = runCommandMebi
	case 'g':
		multiplier = runCommandGibi
	default:
		return 0, false
	}
	digits := raw[:len(raw)-1]
	if len(digits) > maxRunCommandSizeDigits || (digits[0] == '0' && len(digits) > 1) {
		return 0, false
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	value, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, false
	}
	return value * multiplier, true
}

func optionalRunCommandCPU(
	fields map[string]Value,
	key, fallback string,
	base Path,
	issues []Issue,
) (string, []Issue) {
	v, ok := fields[key]
	if !ok {
		return fallback, issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindString {
		return fallback, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	parsed, err := strconv.ParseFloat(v.Text, 64)
	if err != nil || parsed <= 0 || parsed > maxRunCommandCPUs || !validRunCommandCPUChars(v.Text) {
		return fallback, append(issues, Issue{Path: p, Code: IssueCustom, Message: msgRunCommandInvalidCPULimit})
	}
	return v.Text, issues
}

func validRunCommandCPUChars(raw string) bool {
	if raw == "" {
		return false
	}
	for i := range len(raw) {
		if (raw[i] < '0' || raw[i] > '9') && raw[i] != '.' {
			return false
		}
	}
	return true
}

func isDigestPinnedRunCommandImage(ref string) bool {
	if ref == "" || len(ref) > maxRunCommandImageBytes {
		return false
	}
	repo, hex, found := strings.Cut(ref, runCommandImageDigestDelimiter)
	if !found || repo == "" {
		return false
	}
	if _, err := leaf.ParseDigest(hex); err != nil {
		return false
	}
	if strings.HasPrefix(repo, "-") || strings.Contains(repo, "..") || strings.Contains(repo, "//") {
		return false
	}
	for segment := range strings.SplitSeq(repo, "/") {
		if !validRunCommandImageSegment(segment) {
			return false
		}
	}
	return true
}

func validRunCommandImageSegment(segment string) bool {
	if segment == "" || !isLowerASCIIAlnum(segment[0]) || !isLowerASCIIAlnum(segment[len(segment)-1]) {
		return false
	}
	for i := range len(segment) {
		ch := segment[i]
		if isLowerASCIIAlnum(ch) || ch == '.' || ch == '_' || ch == '-' || ch == ':' {
			continue
		}
		return false
	}
	return true
}

func isLowerASCIIAlnum(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
}

func decodeToolsConfigValue(val Value, base Path) (ToolsConfig, error) {
	known := []string{
		keyStrictParams, keyParallelCalls, keyMaxCallsPerTurn, keyMaxConcurrentCalls,
		keyMaxResponseCalls, keyMaxCallArgumentBytes, keyMaxRoundReplayBytes,
		keyMaxResultTokens, keyMaxFileBytes, keyFetchURL, keyGrepSearch, keyRunCommand,
		keyConfirmationTimeoutS,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolsConfig{}, &ValidationError{Issues: issues}
	}
	out := defaultToolsConfig()
	out.StrictParams, issues = optionalBool(kept, keyStrictParams, out.StrictParams, base, issues)
	out.ParallelCalls, issues = optionalEnumDefault(
		kept, keyParallelCalls, out.ParallelCalls, leaf.ParseToolsRoundMode, base, issues,
	)
	out.MaxCallsPerTurn, issues = optionalIntDefault(
		kept, keyMaxCallsPerTurn, out.MaxCallsPerTurn, rangeInt(minToolsMaxCalls, maxToolsMaxCalls), base, issues,
	)
	out.MaxConcurrentCalls, issues = optionalIntDefault(
		kept, keyMaxConcurrentCalls, out.MaxConcurrentCalls, rangeInt(minToolsMaxCalls, maxToolsMaxConcurrent), base,
		issues,
	)
	out.MaxResponseCalls, issues = optionalIntDefault(
		kept, keyMaxResponseCalls, out.MaxResponseCalls, rangeInt(minToolsMaxCalls, maxToolsMaxResponseCalls), base,
		issues,
	)
	out.MaxCallArgumentBytes, issues = optionalIntDefault(
		kept, keyMaxCallArgumentBytes, out.MaxCallArgumentBytes, rangeInt(minToolsArgBytes, maxToolsArgBytes), base,
		issues,
	)
	out.MaxRoundReplayBytes, issues = optionalIntDefault(
		kept, keyMaxRoundReplayBytes, out.MaxRoundReplayBytes, rangeInt(minToolsReplayBytes, maxToolsReplayBytes),
		base, issues,
	)
	out.MaxResultTokens, issues = optionalIntDefault(
		kept, keyMaxResultTokens, out.MaxResultTokens, rangeInt(minToolsResultTokens, maxToolsResultTokens), base,
		issues,
	)
	out.MaxFileBytes, issues = optionalIntDefault(
		kept, keyMaxFileBytes, out.MaxFileBytes, rangeInt(minToolsFileBytes, maxToolsFileBytes), base, issues,
	)
	if fv, ok := kept[keyFetchURL]; ok {
		out.FetchURL, issues = decodeFetchURLConfig(fv, out.FetchURL, base.Append(KeySeg(keyFetchURL)), issues)
	}
	if gv, ok := kept[keyGrepSearch]; ok {
		out.GrepSearch, issues = decodeGrepSearchConfig(gv, out.GrepSearch, base.Append(KeySeg(keyGrepSearch)), issues)
	}
	if rv, ok := kept[keyRunCommand]; ok {
		out.RunCommand, issues = decodeRunCommandConfig(rv, out.RunCommand, base.Append(KeySeg(keyRunCommand)), issues)
	}
	out.ConfirmationTimeoutS, issues = optionalFloatField(
		kept, keyConfirmationTimeoutS, rangeFloat(minConfirmTimeoutS, maxConfirmTimeoutS), base, issues,
	)
	if len(issues) > 0 {
		return ToolsConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFetchURLConfig(val Value, fallback FetchURLConfig, base Path, issues []Issue) (FetchURLConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(
		val, []string{keyEnabled, keyAllowedDomains, keyTimeoutMs, keyMaxResponseSizeKB}, UnknownKeysStrip, base,
	)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.AllowedDomains, issues = optionalStringSliceDefault(kept, keyAllowedDomains, out.AllowedDomains, base, issues)
	out.TimeoutMs, issues = optionalFloatDefault(kept, keyTimeoutMs, out.TimeoutMs, floatBounds{}, base, issues)
	out.MaxResponseSizeKB, issues = optionalFloatDefault(
		kept, keyMaxResponseSizeKB, out.MaxResponseSizeKB, floatBounds{}, base, issues,
	)
	return out, issues
}

func decodeGrepSearchConfig(
	val Value,
	fallback GrepSearchConfig,
	base Path,
	issues []Issue,
) (GrepSearchConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyMaxResults, keyExcludeDirs}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.MaxResults, issues = optionalFloatDefault(kept, keyMaxResults, out.MaxResults, floatBounds{}, base, issues)
	out.ExcludeDirs, issues = optionalStringSliceDefault(kept, keyExcludeDirs, out.ExcludeDirs, base, issues)
	return out, issues
}

func isCanonicalToolName(name string) bool {
	if _, err := leaf.ParseToolName(name); err == nil {
		return true
	}
	_, err := leaf.ParseMCPToolName(name)
	return err == nil
}

func isExactNativeToolName(lower string) bool {
	switch lower {
	case string(leaf.ToolDenoTask), string(leaf.ToolWhoDependsOn),
		string(leaf.ToolQuerySymbols), string(leaf.ToolQueryRelationships),
		string(leaf.ToolGetModuleDependencies), string(leaf.MCPToolRequestCreate),
		string(leaf.MCPToolPlanList), string(leaf.MCPToolPlanApprove),
		string(leaf.MCPToolLogList), string(leaf.MCPToolConfigGet),
		string(leaf.MCPToolConfigSet), string(leaf.MCPToolConfigValidate),
		string(leaf.MCPToolConfigDiff), string(leaf.MCPToolConfigGetProvenance),
		string(leaf.MCPToolConfigApply), string(leaf.MCPToolQuerySymbolReferences):
		return true
	default:
		return false
	}
}

func canonicalizeToolName(name string) string {
	if isCanonicalToolName(name) {
		return name
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	if isExactNativeToolName(lower) {
		return name
	}
	if isCanonicalToolName(lower) {
		return lower
	}
	if target, ok := toolAliasTarget(lower); ok {
		return target
	}
	return name
}

func toolAliasTarget(lower string) (string, bool) {
	switch lower {
	case "glob", "glob_file_search", "file_search", "find_files":
		return string(leaf.ToolSearchFiles), true
	case "grep", "rg", "ripgrep", "text_search", "search_file_content", "grep_files", "grep_search":
		return string(leaf.ToolGrepSearch), true
	case "read", "read_text_file":
		return string(leaf.ToolReadFile), true
	case "write", "create_file":
		return string(leaf.ToolWriteFile), true
	case "edit", "str_replace", "replace":
		return string(leaf.ToolPatchFile), true
	case "list_dir", "ls", "list":
		return string(leaf.ToolListDirectory), true
	case "mkdir":
		return string(leaf.ToolCreateDirectory), true
	case "move", "mv", "rename_file":
		return string(leaf.ToolMoveFile), true
	case "copy", "cp":
		return string(leaf.ToolCopyFile), true
	case "delete", "rm", "remove_file":
		return string(leaf.ToolDeleteFile), true
	case "webfetch", "web_fetch":
		return string(leaf.ToolFetchURL), true
	case "save_memory":
		return string(leaf.ToolRememberFact), true
	case "list_tools":
		return string(leaf.ToolListAvailableTools), true
	default:
		return "", false
	}
}
