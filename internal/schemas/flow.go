package schemas

import (
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyRequiresCaps    = "requires_capabilities"
	keyOutput          = "output"
	keySettings        = "settings"
	keyMaxParallelism  = "maxParallelism"
	keyFailFast        = "failFast"
	keyDefaultSkillsFl = "defaultSkills"

	// Defaults.
	defaultFlowVersion = "1.0.0"

	// Names.
	capabilityVoting = "voting"

	// Flow.
	// Flows.
	defaultFlowMaxParallelism = 3
)

// FlowOutput names the steps whose output is the flow result.
type FlowOutput struct {
	From   Value
	Format leaf.FlowOutputFormat
}

// FlowSettings holds the run settings of a flow.
type FlowSettings struct {
	MaxParallelism         int
	FailFast               bool
	Timeout                Field[float64]
	IncludeRequestCriteria bool
}

// Flow is an authored workflow document.
type Flow struct {
	ID                   string
	Name                 string
	Description          string
	Version              string
	RequiresCapabilities Field[[]string]
	Steps                []FlowStep
	Output               FlowOutput
	Settings             FlowSettings
	DefaultSkills        Field[[]string]
	Namespace            Field[FlowNamespaceConfig]
}

func registerFlowDecoders(registry map[string]Decoder) {
	registerFlowStepDecoders(registry)
	registry["flow.FlowSchema"] = yamlStructuredDecoder(decodeFlowValue)
}

func decodeFlowOutputValue(val Value, base Path) (FlowOutput, error) {
	kept, issues := decodeObjectKeys(val, []string{keyFrom, keyFormat}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowOutput{}, &ValidationError{Issues: issues}
	}
	var out FlowOutput
	switch fv, ok := kept[keyFrom]; {
	case ok && fv.Kind == KindString:
		out.From = fv
	case ok && fv.Kind == KindList:
		_, issues = requireStringSlice(kept, keyFrom, base, issues)
		out.From = fv
	default:
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyFrom)), Code: IssueInvalidType, Message: "expected a step id or a list of " +
				"step ids",
		})
	}
	out.Format, issues = optionalEnumDefault(
		kept, keyFormat, leaf.FlowOutputFormatMarkdown, leaf.ParseFlowOutputFormat, base, issues,
	)
	if len(issues) > 0 {
		return FlowOutput{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowSettingsValue(val Value, base Path) (FlowSettings, error) {
	known := []string{keyMaxParallelism, keyFailFast, keyTimeout, keyIncludeRequestCrit}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowSettings{}, &ValidationError{Issues: issues}
	}
	var out FlowSettings
	out.MaxParallelism, issues = optionalIntDefault(
		kept, keyMaxParallelism, defaultFlowMaxParallelism, minInt(1), base, issues,
	)
	failFast, next := optionalBoolField(kept, keyFailFast, base, issues)
	issues = next
	out.FailFast = ApplyDefault(failFast, true)
	out.Timeout, issues = optionalFloatField(kept, keyTimeout, posFloat(), base, issues)
	include, next := optionalBoolField(kept, keyIncludeRequestCrit, base, issues)
	issues = next
	out.IncludeRequestCriteria = ApplyDefault(include, false)
	if len(issues) > 0 {
		return FlowSettings{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequiredCapabilities(kept map[string]Value, base Path, issues []Issue) (Field[[]string], []Issue) {
	caps, next := optionalStringList(kept, keyRequiresCaps, base, issues)
	if caps.IsSet() {
		for i, c := range caps.Value {
			if c != capabilityVoting {
				next = append(next, Issue{
					Path: base.Append(KeySeg(keyRequiresCaps)).Append(IndexSeg(i)), Code: IssueInvalidValue,
					Message: fmt.Sprintf("expected %q", capabilityVoting),
				})
			}
		}
	}
	return caps, next
}

func flowKeys() []string {
	return []string{
		keyID2, keyName, keyDescription, keyVersion, keyRequiresCaps, keySteps, keyOutput, keySettings,
		keyDefaultSkillsFl, keyNamespaceStep,
	}
}

func decodeFlowValue(val Value, base Path) (Flow, error) {
	kept, issues := decodeObjectKeys(val, flowKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return Flow{}, &ValidationError{Issues: issues}
	}
	var out Flow
	out.ID, issues = requireBounded(kept, keyID2, 1, 0, base, issues)
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.Version, issues = optionalNonEmptyOrDefault(kept, keyVersion, defaultFlowVersion, base, issues)
	out.RequiresCapabilities, issues = decodeRequiredCapabilities(kept, base, issues)
	out.Steps, issues = decodeFlowSteps(kept, base, issues)
	out.Output, issues = decodeRequiredObject(kept, keyOutput, base, decodeFlowOutputValue, issues)
	out.Settings, issues = decodeDefaultedObject(kept, keySettings, base, decodeFlowSettingsValue, issues)
	out.DefaultSkills, issues = optionalStringList(kept, keyDefaultSkillsFl, base, issues)
	out.Namespace, issues = optionalDecoded(kept, keyNamespaceStep, base, decodeFlowNamespaceConfigValue, issues)
	if len(issues) == 0 {
		issues = validateBranchTargets(out.Steps, base)
	}
	if len(issues) > 0 {
		return Flow{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowSteps(kept map[string]Value, base Path, issues []Issue) ([]FlowStep, []Issue) {
	steps, next := decodeRequiredList(kept, keySteps, base, decodeFlowStepValue, issues)
	if len(next) == len(issues) && len(steps) == 0 {
		next = append(next, Issue{
			Path: base.Append(KeySeg(keySteps)), Code: IssueTooSmall, Message: "Flow must have at least one step",
		})
	}
	return steps, next
}

// validateBranchTargets requires every branch target to depend directly on its branch step.
func validateBranchTargets(steps []FlowStep, base Path) []Issue {
	var issues []Issue
	for i, step := range steps {
		if step.Type != leaf.FlowStepTypeBranch {
			continue
		}
		var targets []string
		if step.Branches.IsSet() {
			for _, branch := range step.Branches.Value {
				targets = append(targets, branch.Goto)
			}
		}
		if step.Default.IsSet() {
			targets = append(targets, step.Default.Value)
		}
		slices.Sort(targets)
		for _, target := range slices.Compact(targets) {
			if !dependsOnStep(steps, target, step.ID) {
				issues = append(issues, Issue{
					Path:    base.Append(KeySeg(keySteps)).Append(IndexSeg(i)).Append(KeySeg(keyBranches)),
					Code:    IssueCustom,
					Message: fmt.Sprintf("Branch target '%s' must directly depend on '%s'", target, step.ID),
				})
			}
		}
	}
	return issues
}

func dependsOnStep(steps []FlowStep, targetID, dependencyID string) bool {
	for _, step := range steps {
		if step.ID == targetID {
			return slices.Contains(step.DependsOn, dependencyID)
		}
	}
	return false
}
