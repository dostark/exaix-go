package schemas

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"unicode/utf16"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	maxStepTitleLength                = 200
	maxSafeInteger                    = 1<<53 - 1
	defaultAgentRole                  = "senior-coder"
	defaultGuardrailEnabled           = false
	defaultGuardrailScreenFinalOutput = true
	defaultCheckInterval              = 1
	defaultGuardrailSlot              = leaf.VotingModelSlotFast
	defaultGuardrailSeverity          = GuardrailSeverityBlock
	msgExpectedObject                 = "expected object"
	msgExpectedString                 = "expected string"
	msgExpectedBool                   = "expected bool"
)

const (
	guardrailEnabledKey     = "enabled"
	guardrailPoliciesKey    = "policies"
	guardrailIntervalKey    = "check_interval_iterations"
	guardrailScreenFinalKey = "screen_final_output"
	policyIDKey             = "policy_id"
	policyDescriptionKey    = "description"
	policyBlueprintKey      = "blueprint"
	policyModelSlotKey      = "model_slot"
	policySeverityKey       = "severity"
	manifestStepKey         = "step"
	manifestTitleKey        = "title"
	manifestAgentRoleKey    = "agent_role"
	manifestSkillsKey       = "skills"
	manifestPortalKey       = "portal"
	manifestTargetBranchKey = "target_branch"
	manifestDependsOnKey    = "depends_on"
	manifestAcceptanceKey   = "acceptance"
	acceptanceTestsKey      = "tests"
	acceptanceOutcomesKey   = "outcomes"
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
// A title holds at most 200 UTF-16 code units. Step numbers are positive safe integers.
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
	known := []string{guardrailEnabledKey, guardrailPoliciesKey, guardrailIntervalKey, guardrailScreenFinalKey}
	kept, _ := ValidateObjectKeys(val.Fields, known, UnknownKeysStrip, base)
	out := GuardrailConfig{
		Enabled:                 defaultGuardrailEnabled,
		Policies:                []GuardrailPolicy{},
		CheckIntervalIterations: defaultCheckInterval,
		ScreenFinalOutput:       defaultGuardrailScreenFinalOutput,
	}
	var issues []Issue
	out.Enabled, issues = optionalBool(kept, guardrailEnabledKey, out.Enabled, base, issues)
	out.ScreenFinalOutput, issues = optionalBool(kept, guardrailScreenFinalKey, out.ScreenFinalOutput, base, issues)
	if v, ok := kept[guardrailIntervalKey]; ok {
		n, err := parsePositiveInt(v, base.Append(KeySeg(guardrailIntervalKey)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.CheckIntervalIterations = n
		}
	}
	if v, ok := kept[guardrailPoliciesKey]; ok {
		policies, err := decodeGuardrailPolicies(v, base.Append(KeySeg(guardrailPoliciesKey)))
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
	v := ApplyDefault(objectField(fields, key), Value{Kind: KindBool, Bool: fallback})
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
	known := []string{policyIDKey, policyDescriptionKey, policyBlueprintKey, policyModelSlotKey, policySeverityKey}
	kept, _ := ValidateObjectKeys(val.Fields, known, UnknownKeysStrip, base)
	out := GuardrailPolicy{ModelSlot: defaultGuardrailSlot, Severity: defaultGuardrailSeverity}
	var issues []Issue
	out.PolicyID, issues = requireNonEmptyString(kept, policyIDKey, base, issues)
	out.Description, issues = requireNonEmptyString(kept, policyDescriptionKey, base, issues)
	out.Blueprint, issues = requireNonEmptyString(kept, policyBlueprintKey, base, issues)
	if v, ok := kept[policyModelSlotKey]; ok {
		slot, err := parseEnumField(v, base.Append(KeySeg(policyModelSlotKey)), leaf.ParseVotingModelSlot)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.ModelSlot = slot
		}
	}
	if v, ok := kept[policySeverityKey]; ok {
		sev, err := parseEnumField(v, base.Append(KeySeg(policySeverityKey)), ParseGuardrailSeverity)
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
	known := []string{
		manifestStepKey, manifestTitleKey, manifestAgentRoleKey, manifestSkillsKey,
		manifestPortalKey, manifestTargetBranchKey, manifestDependsOnKey, manifestAcceptanceKey,
	}
	kept, _ := ValidateObjectKeys(val.Fields, known, UnknownKeysStrip, nil)
	var out StepManifest
	var issues []Issue
	stepVal, ok := kept[manifestStepKey]
	if !ok {
		issues = append(issues, Issue{Path: Path{KeySeg(manifestStepKey)}, Code: IssueInvalidType, Message: "required"})
	} else if n, err := parsePositiveInt(stepVal, Path{KeySeg(manifestStepKey)}); err != nil {
		issues = append(issues, extractIssues(err)...)
	} else {
		out.Step = n
	}
	out.Title, issues = requireNonEmptyString(kept, manifestTitleKey, nil, issues)
	issues = append(issues, ApplyRefines(out.Title, Path{KeySeg(manifestTitleKey)}, checkStepTitleLength)...)
	role := ApplyDefault(objectField(kept, manifestAgentRoleKey), Value{Kind: KindString, Text: defaultAgentRole})
	out.AgentRole, issues = nonEmptyString(role, Path{KeySeg(manifestAgentRoleKey)}, issues)
	out.Portal, issues = optionalNonEmptyString(kept, manifestPortalKey, "", nil, issues)
	out.TargetBranch, issues = optionalNonEmptyString(kept, manifestTargetBranchKey, "", nil, issues)
	out.Skills, issues = optionalStringSlice(kept, manifestSkillsKey, nil, issues)
	out.DependsOn, issues = optionalPositiveIntSlice(kept, manifestDependsOnKey, nil, issues)
	out.Acceptance, issues = optionalStepAcceptance(kept, nil, issues)
	if len(issues) > 0 {
		return StepManifest{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func checkStepTitleLength(title string, path Path) []Issue {
	length := 0
	for _, r := range title {
		length += utf16.RuneLen(r)
	}
	if length <= maxStepTitleLength {
		return nil
	}
	return []Issue{{Path: path, Code: IssueTooBig, Message: fmt.Sprintf("exceeds %d chars", maxStepTitleLength)}}
}

func objectField(fields map[string]Value, key string) Field[Value] {
	value, ok := fields[key]
	if !ok {
		return Absent[Value]()
	}
	if value.Kind == KindNull {
		return Null[Value]()
	}
	return Set(value)
}

func requireNonEmptyString(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	return nonEmptyString(fields[key], base.Append(KeySeg(key)), issues)
}

func nonEmptyString(v Value, p Path, issues []Issue) (string, []Issue) {
	if v.Kind != KindString {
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
	v, ok := fields[manifestAcceptanceKey]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg(manifestAcceptanceKey))
	if v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	kept, _ := ValidateObjectKeys(v.Fields, []string{acceptanceTestsKey, acceptanceOutcomesKey}, UnknownKeysStrip, p)
	acc := &StepManifestAcceptance{}
	acc.Tests, issues = optionalStringSlice(kept, acceptanceTestsKey, p, issues)
	acc.Outcomes, issues = optionalStringSlice(kept, acceptanceOutcomesKey, p, issues)
	return acc, issues
}

func parsePositiveInt(val Value, path Path) (int, error) {
	if val.Kind != KindInt && val.Kind != KindFloat {
		return 0, &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidType, Message: "expected integer"}}}
	}
	number, err := strconv.ParseFloat(val.Number, floatBits)
	if err != nil || math.IsInf(number, 0) || math.Trunc(number) != number {
		return 0, &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidType, Message: "expected integer"}}}
	}
	if number > maxSafeInteger {
		return 0, &ValidationError{Issues: []Issue{{
			Path: path, Code: IssueTooBig, Message: "exceeds safe integer range",
		}}}
	}
	if number <= 0 {
		return 0, &ValidationError{Issues: nonPositiveIntegerIssues(number, path)}
	}
	return int(number), nil
}

func nonPositiveIntegerIssues(number float64, path Path) []Issue {
	positive := Issue{Path: path, Code: IssueTooSmall, Message: "must be positive"}
	if number < -maxSafeInteger {
		return []Issue{{Path: path, Code: IssueTooSmall, Message: "below safe integer range"}, positive}
	}
	return []Issue{positive}
}

func parseEnumField[T ~string](val Value, path Path, parse func(string) (T, error)) (T, error) {
	if val.Kind != KindString {
		return "", &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidValue, Message: msgExpectedString}}}
	}
	parsed, err := parse(val.Text)
	if err != nil {
		return "", &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidValue, Message: err.Error()}}}
	}
	return parsed, nil
}

func extractIssues(err error) []Issue {
	if err == nil {
		return nil
	}
	if verr, ok := errors.AsType[*ValidationError](err); ok {
		return verr.Issues
	}
	return []Issue{{Code: IssueCustom, Message: err.Error()}}
}
