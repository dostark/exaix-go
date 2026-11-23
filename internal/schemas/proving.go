package schemas

import (
	"fmt"
	"strconv"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	maxStepTitleLength       = 200
	defaultAgentRole         = "senior-coder"
	defaultCheckInterval     = 1
	defaultGuardrailSlot     = leaf.VotingModelSlotFast
	defaultGuardrailSeverity = GuardrailSeverityBlock
	msgExpectedObject        = "expected object"
	msgExpectedString        = "expected string"
	msgExpectedBool          = "expected bool"
)

// GuardrailSeverity classifies whether a guardrail violation warns or blocks.
type GuardrailSeverity string

// GuardrailSeverity values match the kept reference strings.
const (
	GuardrailSeverityWarn  GuardrailSeverity = "warn"
	GuardrailSeverityBlock GuardrailSeverity = "block"
)

// ParseGuardrailSeverity validates a GuardrailSeverity string.
func ParseGuardrailSeverity(raw string) (GuardrailSeverity, error) {
	switch GuardrailSeverity(raw) {
	case GuardrailSeverityWarn, GuardrailSeverityBlock:
		return GuardrailSeverity(raw), nil
	default:
		return "", fmt.Errorf("invalid guardrail severity %q", raw)
	}
}

// GuardrailPolicy describes one screening policy evaluated against agent output.
type GuardrailPolicy struct {
	PolicyID    string
	Description string
	Blueprint   string
	ModelSlot   leaf.VotingModelSlot
	Severity    GuardrailSeverity
}

// GuardrailConfig holds the [guardrail] configuration block.
type GuardrailConfig struct {
	Enabled                 bool
	Policies                []GuardrailPolicy
	CheckIntervalIterations int
	ScreenFinalOutput       bool
}

// OpencodePermissionValue names a tool-level OpenCode permission decision.
type OpencodePermissionValue string

// OpencodePermissionValue constants match the kept reference strings.
const (
	OpencodePermissionAllow OpencodePermissionValue = "allow"
	OpencodePermissionAsk   OpencodePermissionValue = "ask"
	OpencodePermissionDeny  OpencodePermissionValue = "deny"
)

// ParseOpencodePermissionValue validates an OpencodePermissionValue string.
func ParseOpencodePermissionValue(raw string) (OpencodePermissionValue, error) {
	switch OpencodePermissionValue(raw) {
	case OpencodePermissionAllow, OpencodePermissionAsk, OpencodePermissionDeny:
		return OpencodePermissionValue(raw), nil
	default:
		return "", fmt.Errorf("invalid opencode permission %q", raw)
	}
}

// StepManifestAcceptance holds the test and outcome assertions of a step manifest.
type StepManifestAcceptance struct {
	Tests    []string
	Outcomes []string
}

// StepManifest holds one phase-plan step-manifest YAML block.
type StepManifest struct {
	Step         int
	Title        string
	AgentRole    string
	Skills       []string
	Portal       string
	TargetBranch string
	DependsOn    []int
	Acceptance   *StepManifestAcceptance
}

func registerProvingDecoders(registry map[string]Decoder) {
	registry["guardrail.GuardrailSeveritySchema"] = stringEnumDecoder(ParseGuardrailSeverity)
	registry["guardrail.GuardrailPolicySchema"] = func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeTOML(raw, limits)
		if err != nil {
			return nil, err
		}
		return decodeGuardrailPolicyValue(val, nil)
	}
	registry["guardrail.GuardrailConfigSchema"] = func(raw []byte, limits Limits) (any, error) {
		return DecodeGuardrailConfig(raw, limits)
	}
	registry["opencode_config.OpencodePermissionValueSchema"] = stringEnumDecoder(ParseOpencodePermissionValue)
	registry["step_manifest.StepManifestSchema"] = func(raw []byte, limits Limits) (any, error) {
		return DecodeStepManifest(raw, limits)
	}
}

// DecodeGuardrailConfig decodes a TOML guardrail config block under limits.
func DecodeGuardrailConfig(raw []byte, limits Limits) (GuardrailConfig, error) {
	val, err := DecodeTOML(raw, limits)
	if err != nil {
		return GuardrailConfig{}, err
	}
	return decodeGuardrailConfigValue(val, nil)
}

func decodeGuardrailConfigValue(val Value, base Path) (GuardrailConfig, error) {
	if val.Kind != KindMap {
		return GuardrailConfig{}, &ValidationError{Issues: []Issue{{
			Path: base, Code: IssueInvalidType, Message: msgExpectedObject,
		}}}
	}
	known := []string{"enabled", "policies", "check_interval_iterations", "screen_final_output"}
	kept, _ := ValidateObjectKeys(val.Fields, known, UnknownKeysStrip, base)
	out := GuardrailConfig{
		Enabled:                 false,
		Policies:                []GuardrailPolicy{},
		CheckIntervalIterations: defaultCheckInterval,
		ScreenFinalOutput:       true,
	}
	var issues []Issue
	out.Enabled, issues = optionalBool(kept, "enabled", out.Enabled, base, issues)
	out.ScreenFinalOutput, issues = optionalBool(kept, "screen_final_output", out.ScreenFinalOutput, base, issues)
	if v, ok := kept["check_interval_iterations"]; ok {
		n, err := parsePositiveInt(v, base.Append(KeySeg("check_interval_iterations")))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.CheckIntervalIterations = n
		}
	}
	if v, ok := kept["policies"]; ok {
		policies, err := decodeGuardrailPolicies(v, base.Append(KeySeg("policies")))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Policies = policies
		}
	}
	if len(issues) > 0 {
		return GuardrailConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func optionalBool(fields map[string]Value, key string, fallback bool, base Path, issues []Issue) (bool, []Issue) {
	v, ok := fields[key]
	if !ok {
		return fallback, issues
	}
	if v.Kind != KindBool {
		return fallback, append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedBool,
		})
	}
	return v.Bool, issues
}

func decodeGuardrailPolicies(val Value, base Path) ([]GuardrailPolicy, error) {
	if val.Kind != KindList {
		return nil, &ValidationError{Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: "expected array"}}}
	}
	out := make([]GuardrailPolicy, 0, len(val.Items))
	var issues []Issue
	for i, item := range val.Items {
		pol, err := decodeGuardrailPolicyValue(item, base.Append(IndexSeg(i)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out = append(out, pol)
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeGuardrailPolicyValue(val Value, base Path) (GuardrailPolicy, error) {
	if val.Kind != KindMap {
		return GuardrailPolicy{}, &ValidationError{Issues: []Issue{{
			Path: base, Code: IssueInvalidType, Message: msgExpectedObject,
		}}}
	}
	known := []string{"policy_id", "description", "blueprint", "model_slot", "severity"}
	kept, _ := ValidateObjectKeys(val.Fields, known, UnknownKeysStrip, base)
	out := GuardrailPolicy{ModelSlot: defaultGuardrailSlot, Severity: defaultGuardrailSeverity}
	var issues []Issue
	out.PolicyID, issues = requireNonEmptyString(kept, "policy_id", base, issues)
	out.Description, issues = requireNonEmptyString(kept, "description", base, issues)
	out.Blueprint, issues = requireNonEmptyString(kept, "blueprint", base, issues)
	if v, ok := kept["model_slot"]; ok {
		slot, err := parseEnumField(v, base.Append(KeySeg("model_slot")), leaf.ParseVotingModelSlot)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.ModelSlot = slot
		}
	}
	if v, ok := kept["severity"]; ok {
		sev, err := parseEnumField(v, base.Append(KeySeg("severity")), ParseGuardrailSeverity)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Severity = sev
		}
	}
	if len(issues) > 0 {
		return GuardrailPolicy{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// DecodeStepManifest decodes a YAML step-manifest block under limits.
func DecodeStepManifest(raw []byte, limits Limits) (StepManifest, error) {
	val, err := DecodeYAML(raw, limits)
	if err != nil {
		return StepManifest{}, err
	}
	if val.Kind != KindMap {
		return StepManifest{}, &ValidationError{Issues: []Issue{{Code: IssueInvalidType, Message: msgExpectedObject}}}
	}
	known := []string{"step", "title", "agent_role", "skills", "portal", "target_branch", "depends_on", "acceptance"}
	kept, _ := ValidateObjectKeys(val.Fields, known, UnknownKeysStrip, nil)
	out := StepManifest{AgentRole: defaultAgentRole}
	var issues []Issue
	stepVal, ok := kept["step"]
	if !ok {
		issues = append(issues, Issue{Path: Path{KeySeg("step")}, Code: IssueInvalidType, Message: "required"})
	} else if n, err := parsePositiveInt(stepVal, Path{KeySeg("step")}); err != nil {
		issues = append(issues, extractIssues(err)...)
	} else {
		out.Step = n
	}
	out.Title, issues = requireNonEmptyString(kept, "title", nil, issues)
	if len(out.Title) > maxStepTitleLength {
		issues = append(issues, Issue{Path: Path{KeySeg("title")}, Code: IssueTooBig, Message: "exceeds 200 chars"})
	}
	out.AgentRole, issues = optionalNonEmptyString(kept, "agent_role", out.AgentRole, nil, issues)
	out.Portal, issues = optionalNonEmptyString(kept, "portal", "", nil, issues)
	out.TargetBranch, issues = optionalNonEmptyString(kept, "target_branch", "", nil, issues)
	out.Skills, issues = optionalStringSlice(kept, "skills", nil, issues)
	out.DependsOn, issues = optionalPositiveIntSlice(kept, "depends_on", nil, issues)
	out.Acceptance, issues = optionalStepAcceptance(kept, nil, issues)
	if len(issues) > 0 {
		return StepManifest{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requireNonEmptyString(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	p := base.Append(KeySeg(key))
	v, ok := fields[key]
	if !ok || v.Kind != KindString {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if v.Text == "" {
		return "", append(issues, Issue{Path: p, Code: IssueTooSmall, Message: "must not be empty"})
	}
	return v.Text, issues
}

func optionalNonEmptyString(
	fields map[string]Value,
	key, fallback string,
	base Path,
	issues []Issue,
) (string, []Issue) {
	if _, ok := fields[key]; !ok {
		return fallback, issues
	}
	return requireNonEmptyString(fields, key, base, issues)
}

func optionalStringSlice(fields map[string]Value, key string, base Path, issues []Issue) ([]string, []Issue) {
	v, ok := fields[key]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: "expected string array"})
	}
	out := make([]string, 0, len(v.Items))
	for i, item := range v.Items {
		if item.Kind != KindString {
			issues = append(issues, Issue{
				Path: p.Append(IndexSeg(i)), Code: IssueInvalidType, Message: msgExpectedString,
			})
			continue
		}
		out = append(out, item.Text)
	}
	return out, issues
}

func optionalPositiveIntSlice(fields map[string]Value, key string, base Path, issues []Issue) ([]int, []Issue) {
	v, ok := fields[key]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: "expected integer array"})
	}
	out := make([]int, 0, len(v.Items))
	for i, item := range v.Items {
		n, err := parsePositiveInt(item, p.Append(IndexSeg(i)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out = append(out, n)
	}
	return out, issues
}

func optionalStepAcceptance(
	fields map[string]Value,
	base Path,
	issues []Issue,
) (*StepManifestAcceptance, []Issue) {
	v, ok := fields["acceptance"]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg("acceptance"))
	if v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	kept, _ := ValidateObjectKeys(v.Fields, []string{"tests", "outcomes"}, UnknownKeysStrip, p)
	acc := &StepManifestAcceptance{}
	acc.Tests, issues = optionalStringSlice(kept, "tests", p, issues)
	acc.Outcomes, issues = optionalStringSlice(kept, "outcomes", p, issues)
	return acc, issues
}

func parsePositiveInt(val Value, path Path) (int, error) {
	if val.Kind != KindInt {
		return 0, &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidType, Message: "expected integer"}}}
	}
	n, err := strconv.Atoi(val.Number)
	if err != nil || n <= 0 {
		return 0, &ValidationError{Issues: []Issue{{Path: path, Code: IssueTooSmall, Message: "must be positive"}}}
	}
	return n, nil
}

func parseEnumField[T ~string](val Value, path Path, parse func(string) (T, error)) (T, error) {
	if val.Kind != KindString {
		return "", &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidType, Message: msgExpectedString}}}
	}
	parsed, err := parse(val.Text)
	if err != nil {
		return "", &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidEnumValue, Message: err.Error()}}}
	}
	return parsed, nil
}

func extractIssues(err error) []Issue {
	var verr *ValidationError
	if err == nil {
		return nil
	}
	if ok := asValidationError(err, &verr); ok {
		return verr.Issues
	}
	return []Issue{{Code: IssueCustom, Message: err.Error()}}
}

func asValidationError(err error, target **ValidationError) bool {
	verr, ok := err.(*ValidationError) //nolint:errorlint // ValidationError is constructed locally without wrapping.
	if !ok {
		return false
	}
	*target = verr
	return true
}
