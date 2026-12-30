package schemas

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// HarnessManifestSchemaVersion is the supported HarnessManifest schema version.
	HarnessManifestSchemaVersion = 1

	// DefaultQuestionRoundsPerRun caps mid-execution human questionnaires per run.
	DefaultQuestionRoundsPerRun = 3

	maxHarnessExitCode       = 255
	maxStdinIdleTimeoutSec   = 3600
	maxQuestionRoundsPerRun  = 10
	maxHarnessIDLength       = 64
	maxHarnessStripPathBytes = 256

	keyHarnessID               = "id"
	keyHarnessKind             = "kind"
	keyHarnessTransport        = "transport"
	keyHarnessIsolationMode    = "isolation_mode"
	keyHarnessWorkerImage      = "worker_image"
	keyHarnessBinary           = "binary"
	keyHarnessArgs             = "args"
	keyHarnessPromptDelivery   = "prompt_delivery"
	keyHarnessUDSProxyEnv      = "uds_proxy_env"
	keyHarnessStripRepoPaths   = "strip_repo_paths"
	keyHarnessQuotaSignals     = "quota_signals"
	keyHarnessQuestionBridge   = "question_bridge"
	keyHarnessMemoryBridge     = "memory_bridge"
	keyHarnessBillingMode      = "billing_mode"
	keyQuotaExitCodes          = "exit_codes"
	keyQuotaJSONErrorTypes     = "json_error_types"
	keyQuotaStderrFooterRegex  = "stderr_footer_regex"
	keyQuestionBridgeMode      = "mode"
	keyStdinIdleTimeoutSec     = "stdin_idle_timeout_sec"
	keyMaxQuestionRoundsPerRun = "max_question_rounds_per_run"
	keyEphemeralHome           = "ephemeral_home"
	keyInjectOKFPath           = "inject_okf_path"
	keyCaptureGlobs            = "capture_globs"
)

// HarnessKind classifies a harness manifest.
type HarnessKind string

// HarnessKind values are the closed set of harness kinds.
const (
	HarnessKindCLIDelegate    HarnessKind = "cli_delegate"
	HarnessKindMCPIDEBridge   HarnessKind = "mcp_ide_bridge"
	HarnessKindBuiltinMinimal HarnessKind = "builtin_minimal"
)

// ParseHarnessKind validates a HarnessKind value.
func ParseHarnessKind(raw string) (HarnessKind, error) {
	switch HarnessKind(raw) {
	case HarnessKindCLIDelegate, HarnessKindMCPIDEBridge, HarnessKindBuiltinMinimal:
		return HarnessKind(raw), nil
	default:
		return "", fmt.Errorf("invalid harness kind %q", raw)
	}
}

// HarnessTransport selects the primary harness control transport.
type HarnessTransport string

// HarnessTransport values are the closed set of supported transports.
const (
	HarnessTransportACP     HarnessTransport = "acp"
	HarnessTransportCLIExec HarnessTransport = "cli_exec"
)

// ParseHarnessTransport validates a HarnessTransport value.
func ParseHarnessTransport(raw string) (HarnessTransport, error) {
	switch HarnessTransport(raw) {
	case HarnessTransportACP, HarnessTransportCLIExec:
		return HarnessTransport(raw), nil
	default:
		return "", fmt.Errorf("invalid harness transport %q", raw)
	}
}

// HarnessIsolationMode selects Mode A container isolation or opt-in Mode B host delegation.
type HarnessIsolationMode string

// HarnessIsolationMode values are the closed set of isolation modes.
const (
	HarnessIsolationModeContainerUDSProxy HarnessIsolationMode = "container_uds_proxy"
	HarnessIsolationModeHostDelegateOptIn HarnessIsolationMode = "host_delegate_opt_in"
)

// ParseHarnessIsolationMode validates a HarnessIsolationMode value.
func ParseHarnessIsolationMode(raw string) (HarnessIsolationMode, error) {
	switch HarnessIsolationMode(raw) {
	case HarnessIsolationModeContainerUDSProxy, HarnessIsolationModeHostDelegateOptIn:
		return HarnessIsolationMode(raw), nil
	default:
		return "", fmt.Errorf("invalid isolation_mode %q", raw)
	}
}

// HarnessPromptDelivery selects how the task prompt reaches the harness.
type HarnessPromptDelivery string

// HarnessPromptDelivery values are the closed set of prompt delivery mechanisms.
const (
	HarnessPromptDeliveryACPSession HarnessPromptDelivery = "acp_session"
	HarnessPromptDeliveryStdin      HarnessPromptDelivery = "stdin"
	HarnessPromptDeliveryFile       HarnessPromptDelivery = "file"
)

// ParseHarnessPromptDelivery validates a HarnessPromptDelivery value.
func ParseHarnessPromptDelivery(raw string) (HarnessPromptDelivery, error) {
	switch HarnessPromptDelivery(raw) {
	case HarnessPromptDeliveryACPSession, HarnessPromptDeliveryStdin, HarnessPromptDeliveryFile:
		return HarnessPromptDelivery(raw), nil
	default:
		return "", fmt.Errorf("invalid prompt_delivery %q", raw)
	}
}

// HarnessQuestionBridgeMode selects how mid-execution human questionnaires are intercepted.
type HarnessQuestionBridgeMode string

// HarnessQuestionBridgeMode values are the closed set of question bridge modes.
const (
	HarnessQuestionBridgeACPElicitation HarnessQuestionBridgeMode = "acp_elicitation"
	HarnessQuestionBridgeStructuredTool HarnessQuestionBridgeMode = "structured_tool"
	HarnessQuestionBridgeStdinWatchdog  HarnessQuestionBridgeMode = "stdin_watchdog"
)

// ParseHarnessQuestionBridgeMode validates a HarnessQuestionBridgeMode value.
func ParseHarnessQuestionBridgeMode(raw string) (HarnessQuestionBridgeMode, error) {
	switch HarnessQuestionBridgeMode(raw) {
	case HarnessQuestionBridgeACPElicitation, HarnessQuestionBridgeStructuredTool,
		HarnessQuestionBridgeStdinWatchdog:
		return HarnessQuestionBridgeMode(raw), nil
	default:
		return "", fmt.Errorf("invalid question_bridge.mode %q", raw)
	}
}

// HarnessBillingMode classifies how a harness bills inference usage.
type HarnessBillingMode string

// HarnessBillingMode values are the closed set of billing modes.
const (
	HarnessBillingModeSubscription  HarnessBillingMode = "subscription"
	HarnessBillingModeAPIMetered    HarnessBillingMode = "api_metered"
	HarnessBillingModeLocalZeroCost HarnessBillingMode = "local_zero_cost"
)

// ParseHarnessBillingMode validates a HarnessBillingMode value.
func ParseHarnessBillingMode(raw string) (HarnessBillingMode, error) {
	switch HarnessBillingMode(raw) {
	case HarnessBillingModeSubscription, HarnessBillingModeAPIMetered, HarnessBillingModeLocalZeroCost:
		return HarnessBillingMode(raw), nil
	default:
		return "", fmt.Errorf("invalid billing_mode %q", raw)
	}
}

// HarnessQuotaSignals defines structured quota-wall detection rules.
type HarnessQuotaSignals struct {
	ExitCodes         []int
	JSONErrorTypes    []string
	StderrFooterRegex []string
}

// HarnessQuestionBridge configures mid-execution worker questionnaire handling.
type HarnessQuestionBridge struct {
	Mode                    HarnessQuestionBridgeMode
	StdinIdleTimeoutSec     int
	MaxQuestionRoundsPerRun int
}

// HarnessMemoryBridge configures ephemeral HOME and OKF projection/harvest.
type HarnessMemoryBridge struct {
	EphemeralHome bool
	InjectOKFPath string
	CaptureGlobs  []string
}

// HarnessManifest is the declarative YAML specification of an external coding harness.
type HarnessManifest struct {
	SchemaVersion  int
	ID             string
	Kind           HarnessKind
	Transport      HarnessTransport
	IsolationMode  HarnessIsolationMode
	WorkerImage    string
	Binary         string
	Args           []string
	PromptDelivery HarnessPromptDelivery
	UDSProxyEnv    map[string]string
	StripRepoPaths []string
	QuotaSignals   HarnessQuotaSignals
	QuestionBridge HarnessQuestionBridge
	MemoryBridge   HarnessMemoryBridge
	BillingMode    HarnessBillingMode
}

// DecodeHarnessManifest decodes and validates a YAML HarnessManifest document under limits.
func DecodeHarnessManifest(raw []byte, limits Limits) (HarnessManifest, error) {
	val, err := DecodeYAML(raw, limits)
	if err != nil {
		return HarnessManifest{}, err
	}
	return decodeHarnessManifestValue(val, nil)
}

func decodeHarnessManifestValue(val Value, base Path) (HarnessManifest, error) {
	known := []string{
		keySchemaVersion, keyHarnessID, keyHarnessKind, keyHarnessTransport,
		keyHarnessIsolationMode, keyHarnessWorkerImage, keyHarnessBinary, keyHarnessArgs,
		keyHarnessPromptDelivery, keyHarnessUDSProxyEnv, keyHarnessStripRepoPaths,
		keyHarnessQuotaSignals, keyHarnessQuestionBridge, keyHarnessMemoryBridge,
		keyHarnessBillingMode,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return HarnessManifest{}, &ValidationError{Issues: issues}
	}
	out := defaultHarnessManifest()
	issues = decodeHarnessCoreFields(kept, &out, base, issues)
	issues = decodeHarnessSubsections(kept, &out, base, issues)
	issues = append(issues, validateHarnessManifestIssues(out, base)...)
	if len(issues) > 0 {
		return HarnessManifest{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func defaultHarnessManifest() HarnessManifest {
	return HarnessManifest{
		Kind: HarnessKindCLIDelegate,
		QuestionBridge: HarnessQuestionBridge{
			MaxQuestionRoundsPerRun: DefaultQuestionRoundsPerRun,
		},
		MemoryBridge: HarnessMemoryBridge{
			EphemeralHome: true,
		},
		BillingMode: HarnessBillingModeAPIMetered,
	}
}

func decodeHarnessCoreFields(
	kept map[string]Value, out *HarnessManifest, base Path, issues []Issue,
) []Issue {
	out.SchemaVersion, issues = requireIntBounds(
		kept, keySchemaVersion, rangeInt(HarnessManifestSchemaVersion, HarnessManifestSchemaVersion), base, issues,
	)
	out.ID, issues = requireString(kept, keyHarnessID, base, issues)
	out.Kind, issues = optionalEnumDefault(kept, keyHarnessKind, out.Kind, ParseHarnessKind, base, issues)
	out.Transport, issues = requireEnumField(kept, keyHarnessTransport, ParseHarnessTransport, base, issues)
	out.IsolationMode, issues = requireEnumField(
		kept, keyHarnessIsolationMode, ParseHarnessIsolationMode, base, issues,
	)
	out.WorkerImage, issues = optionalStringDefault(kept, keyHarnessWorkerImage, "", base, issues)
	out.Binary, issues = requireString(kept, keyHarnessBinary, base, issues)
	out.Args, issues = optionalStringSliceDefault(kept, keyHarnessArgs, nil, base, issues)

	defaultDelivery := HarnessPromptDeliveryStdin
	if out.Transport == HarnessTransportACP {
		defaultDelivery = HarnessPromptDeliveryACPSession
	}
	out.PromptDelivery, issues = optionalEnumDefault(
		kept, keyHarnessPromptDelivery, defaultDelivery, ParseHarnessPromptDelivery, base, issues,
	)
	out.BillingMode, issues = optionalEnumDefault(
		kept, keyHarnessBillingMode, out.BillingMode, ParseHarnessBillingMode, base, issues,
	)
	return issues
}

func decodeHarnessSubsections(
	kept map[string]Value, out *HarnessManifest, base Path, issues []Issue,
) []Issue {
	if _, ok := kept[keyHarnessUDSProxyEnv]; ok {
		out.UDSProxyEnv, issues = optionalStringMap(kept, keyHarnessUDSProxyEnv, base, issues)
	}
	out.StripRepoPaths, issues = optionalStringSliceDefault(kept, keyHarnessStripRepoPaths, nil, base, issues)
	if qv, ok := kept[keyHarnessQuotaSignals]; ok {
		out.QuotaSignals, issues = decodeQuotaSignals(qv, base.Append(KeySeg(keyHarnessQuotaSignals)), issues)
	}
	if qbv, ok := kept[keyHarnessQuestionBridge]; ok {
		out.QuestionBridge, issues = decodeQuestionBridge(
			qbv, out.QuestionBridge, base.Append(KeySeg(keyHarnessQuestionBridge)), issues,
		)
	}
	if mbv, ok := kept[keyHarnessMemoryBridge]; ok {
		out.MemoryBridge, issues = decodeMemoryBridge(
			mbv, out.MemoryBridge, base.Append(KeySeg(keyHarnessMemoryBridge)), issues,
		)
	}
	return issues
}

func decodeQuotaSignals(val Value, base Path, issues []Issue) (HarnessQuotaSignals, []Issue) {
	known := []string{keyQuotaExitCodes, keyQuotaJSONErrorTypes, keyQuotaStderrFooterRegex}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return HarnessQuotaSignals{}, issues
	}
	var out HarnessQuotaSignals
	if ev, ok := kept[keyQuotaExitCodes]; ok {
		out.ExitCodes, issues = decodeExitCodesList(ev, base.Append(KeySeg(keyQuotaExitCodes)), issues)
	}
	out.JSONErrorTypes, issues = optionalStringSliceDefault(kept, keyQuotaJSONErrorTypes, nil, base, issues)
	out.StderrFooterRegex, issues = optionalStringSliceDefault(kept, keyQuotaStderrFooterRegex, nil, base, issues)
	return out, issues
}

func decodeExitCodesList(val Value, base Path, issues []Issue) ([]int, []Issue) {
	if val.Kind != KindList {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]int, 0, len(val.Items))
	for i, item := range val.Items {
		code, errs := parseIntBounded(item, base.Append(IndexSeg(i)), rangeInt(1, maxHarnessExitCode))
		if len(errs) > 0 {
			issues = append(issues, errs...)
			continue
		}
		out = append(out, code)
	}
	return out, issues
}

func decodeQuestionBridge(
	val Value, fallback HarnessQuestionBridge, base Path, issues []Issue,
) (HarnessQuestionBridge, []Issue) {
	known := []string{keyQuestionBridgeMode, keyStdinIdleTimeoutSec, keyMaxQuestionRoundsPerRun}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	if _, ok := kept[keyQuestionBridgeMode]; ok {
		out.Mode, issues = optionalEnumDefault(
			kept, keyQuestionBridgeMode, out.Mode, ParseHarnessQuestionBridgeMode, base, issues,
		)
	}
	out.StdinIdleTimeoutSec, issues = optionalIntDefault(
		kept, keyStdinIdleTimeoutSec, out.StdinIdleTimeoutSec, rangeInt(0, maxStdinIdleTimeoutSec), base, issues,
	)
	out.MaxQuestionRoundsPerRun, issues = optionalIntDefault(
		kept, keyMaxQuestionRoundsPerRun, out.MaxQuestionRoundsPerRun,
		rangeInt(0, maxQuestionRoundsPerRun), base, issues,
	)
	return out, issues
}

func decodeMemoryBridge(
	val Value, fallback HarnessMemoryBridge, base Path, issues []Issue,
) (HarnessMemoryBridge, []Issue) {
	known := []string{keyEphemeralHome, keyInjectOKFPath, keyCaptureGlobs}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.EphemeralHome, issues = optionalBool(kept, keyEphemeralHome, out.EphemeralHome, base, issues)
	out.InjectOKFPath, issues = optionalStringDefault(kept, keyInjectOKFPath, out.InjectOKFPath, base, issues)
	out.CaptureGlobs, issues = optionalStringSliceDefault(kept, keyCaptureGlobs, out.CaptureGlobs, base, issues)
	return out, issues
}

// ValidateHarnessManifest checks all structural and security invariants on a HarnessManifest.
func ValidateHarnessManifest(m HarnessManifest) error {
	issues := validateHarnessManifestIssues(m, nil)
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func validateHarnessManifestIssues(m HarnessManifest, base Path) []Issue {
	var issues []Issue
	if m.SchemaVersion != HarnessManifestSchemaVersion {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keySchemaVersion)), Code: IssueInvalidValue,
			Message: fmt.Sprintf("schema_version must be %d", HarnessManifestSchemaVersion),
		})
	}
	if !isValidHarnessID(m.ID) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHarnessID)), Code: IssueInvalidValue,
			Message: "invalid harness id",
		})
	}
	if _, err := ParseHarnessTransport(string(m.Transport)); err != nil {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHarnessTransport)), Code: IssueInvalidValue, Message: err.Error(),
		})
	}
	if _, err := ParseHarnessIsolationMode(string(m.IsolationMode)); err != nil {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHarnessIsolationMode)), Code: IssueInvalidValue, Message: err.Error(),
		})
	}
	if m.IsolationMode == HarnessIsolationModeContainerUDSProxy || m.WorkerImage != "" {
		if !isDigestPinnedRunCommandImage(m.WorkerImage) {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyHarnessWorkerImage)), Code: IssueCustom, Message: msgTagOnlyImageRefused,
			})
		}
	}
	if !isSafeHarnessToken(m.Binary) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHarnessBinary)), Code: IssueInvalidValue,
			Message: "binary must be a non-empty token without whitespace or control characters",
		})
	}
	issues = append(issues, validateHarnessEnumsAndBounds(m, base)...)
	issues = append(issues, validateHarnessPathsAndEnv(m, base)...)
	return issues
}

func validateHarnessEnumsAndBounds(m HarnessManifest, base Path) []Issue {
	var issues []Issue
	if _, err := ParseHarnessKind(string(m.Kind)); err != nil {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHarnessKind)), Code: IssueInvalidValue, Message: err.Error(),
		})
	}
	if _, err := ParseHarnessPromptDelivery(string(m.PromptDelivery)); err != nil {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHarnessPromptDelivery)), Code: IssueInvalidValue, Message: err.Error(),
		})
	}
	if _, err := ParseHarnessBillingMode(string(m.BillingMode)); err != nil {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHarnessBillingMode)), Code: IssueInvalidValue, Message: err.Error(),
		})
	}
	qbBase := base.Append(KeySeg(keyHarnessQuestionBridge))
	if m.QuestionBridge.Mode != "" {
		if _, err := ParseHarnessQuestionBridgeMode(string(m.QuestionBridge.Mode)); err != nil {
			issues = append(issues, Issue{
				Path: qbBase.Append(KeySeg(keyQuestionBridgeMode)), Code: IssueInvalidValue, Message: err.Error(),
			})
		}
	}
	if m.QuestionBridge.StdinIdleTimeoutSec < 0 || m.QuestionBridge.StdinIdleTimeoutSec > maxStdinIdleTimeoutSec {
		issues = append(issues, Issue{
			Path: qbBase.Append(KeySeg(keyStdinIdleTimeoutSec)), Code: IssueInvalidValue,
			Message: fmt.Sprintf("stdin_idle_timeout_sec must be in [0, %d]", maxStdinIdleTimeoutSec),
		})
	}
	if m.QuestionBridge.MaxQuestionRoundsPerRun < 0 ||
		m.QuestionBridge.MaxQuestionRoundsPerRun > maxQuestionRoundsPerRun {
		issues = append(issues, Issue{
			Path: qbBase.Append(KeySeg(keyMaxQuestionRoundsPerRun)), Code: IssueInvalidValue,
			Message: fmt.Sprintf("max_question_rounds_per_run must be in [0, %d]", maxQuestionRoundsPerRun),
		})
	}
	exitBase := base.Append(KeySeg(keyHarnessQuotaSignals)).Append(KeySeg(keyQuotaExitCodes))
	for i, code := range m.QuotaSignals.ExitCodes {
		if code < 1 || code > maxHarnessExitCode {
			issues = append(issues, Issue{
				Path: exitBase.Append(IndexSeg(i)), Code: IssueInvalidValue,
				Message: fmt.Sprintf("exit_codes entry must be in [1, %d]", maxHarnessExitCode),
			})
		}
	}
	return issues
}

func validateHarnessPathsAndEnv(m HarnessManifest, base Path) []Issue {
	var issues []Issue
	for i, arg := range m.Args {
		if !isValidControlFreeUTF8(arg) {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyHarnessArgs)).Append(IndexSeg(i)), Code: IssueInvalidValue,
				Message: "arg contains invalid UTF-8 or control characters",
			})
		}
	}
	for i, p := range m.StripRepoPaths {
		if !IsSafeRelativeRepoPath(p) {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyHarnessStripRepoPaths)).Append(IndexSeg(i)), Code: IssueInvalidValue,
				Message: fmt.Sprintf("unsafe strip_repo_paths entry %q", p),
			})
		}
	}
	mbBase := base.Append(KeySeg(keyHarnessMemoryBridge))
	if m.MemoryBridge.InjectOKFPath != "" && !IsSafeRelativeRepoPath(m.MemoryBridge.InjectOKFPath) {
		issues = append(issues, Issue{
			Path: mbBase.Append(KeySeg(keyInjectOKFPath)),
			Code: IssueInvalidValue, Message: "unsafe inject_okf_path",
		})
	}
	for i, glob := range m.MemoryBridge.CaptureGlobs {
		if !IsSafeRelativeRepoPath(glob) {
			issues = append(issues, Issue{
				Path: mbBase.Append(KeySeg(keyCaptureGlobs)).Append(IndexSeg(i)),
				Code: IssueInvalidValue, Message: fmt.Sprintf("unsafe capture_globs entry %q", glob),
			})
		}
	}
	for _, k := range sortedKeys(m.UDSProxyEnv) {
		if !isValidEnvVarName(k) || !isValidControlFreeUTF8(m.UDSProxyEnv[k]) {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyHarnessUDSProxyEnv)).Append(KeySeg(k)),
				Code: IssueInvalidValue, Message: "invalid uds_proxy_env entry",
			})
		}
	}
	return issues
}

// IsSafeRelativeRepoPath reports whether rel is a bounded relative path inside a worktree.
// It rejects empty paths, ".", "..", traversal segments, leading slashes, backslashes, and control characters.
func IsSafeRelativeRepoPath(rel string) bool {
	if rel == "" || len(rel) > maxHarnessStripPathBytes || !isValidControlFreeUTF8(rel) {
		return false
	}
	if strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") || strings.Contains(rel, "\\") {
		return false
	}
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func isValidHarnessID(id string) bool {
	if id == "" || len(id) > maxHarnessIDLength || !isLowerASCIIAlnum(id[0]) {
		return false
	}
	for i := range len(id) {
		ch := id[i]
		if isLowerASCIIAlnum(ch) || ch == '-' || ch == '_' {
			continue
		}
		return false
	}
	return true
}

func isSafeHarnessToken(s string) bool {
	if s == "" || !isValidControlFreeUTF8(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func isValidControlFreeUTF8(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isValidEnvVarName(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		ch := name[i]
		isLetter := (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || ch == '_'
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func requireIntBounds(
	fields map[string]Value, key string, bounds intBounds, base Path, issues []Issue,
) (int, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgRequired})
	}
	n, errs := parseIntBounded(v, p, bounds)
	return n, append(issues, errs...)
}

func requireEnumField[T ~string](
	fields map[string]Value, key string, parse func(string) (T, error), base Path, issues []Issue,
) (T, []Issue) {
	var zero T
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return zero, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgRequired})
	}
	if v.Kind != KindString {
		return zero, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	parsed, err := parse(v.Text)
	if err != nil {
		return zero, append(issues, Issue{Path: p, Code: IssueInvalidValue, Message: err.Error()})
	}
	return parsed, issues
}
