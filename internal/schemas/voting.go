package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyRunners           = "runners"
	keyBlueprint         = "blueprint"
	keyModelSlot         = "model_slot"
	keyPromptVariant     = "prompt_variant"
	keyJudgeBlueprint    = "judge_blueprint"
	keyHaltOnNoConsensus = "halt_on_no_consensus"

	// Other.
	minVotingRunners = 2
	// Voting.
	defaultVotingTimeoutMs = 30000
)

// VotingRunner names one blueprint that takes part in a voting group.
type VotingRunner struct {
	Blueprint     string
	ModelSlot     leaf.VotingModelSlot
	PromptVariant Field[string]
}

// VotingGroupConfig holds the voting group declared on a flow step.
type VotingGroupConfig struct {
	Runners           []VotingRunner
	Strategy          leaf.VotingStrategy
	JudgeBlueprint    Field[string]
	HaltOnNoConsensus bool
	TimeoutMs         int
}

// DecodeVotingGroupConfig decodes a voting group declaration under limits.
func DecodeVotingGroupConfig(raw []byte, limits Limits) (VotingGroupConfig, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return VotingGroupConfig{}, err
	}
	return decodeVotingGroupConfigValue(val, nil)
}

func registerVotingDecoders(registry map[string]Decoder) {
	registry["voting.VotingGroupConfigSchema"] = yamlStructuredDecoder(decodeVotingGroupConfigValue)
}

func decodeVotingGroupConfigValue(val Value, base Path) (VotingGroupConfig, error) {
	known := []string{keyRunners, keyStrategy, keyJudgeBlueprint, keyHaltOnNoConsensus, keyTimeoutMs}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return VotingGroupConfig{}, &ValidationError{Issues: issues}
	}
	var out VotingGroupConfig
	out.Runners, issues = decodeVotingRunners(kept, base, issues)
	out.Strategy, issues = optionalEnumDefault(
		kept, keyStrategy, leaf.VotingStrategyMajority, leaf.ParseVotingStrategy, base, issues,
	)
	out.JudgeBlueprint, issues = optionalStringField(kept, keyJudgeBlueprint, base, issues)
	var halt Field[bool]
	halt, issues = optionalBoolField(kept, keyHaltOnNoConsensus, base, issues)
	out.HaltOnNoConsensus = ApplyDefault(halt, true)
	out.TimeoutMs, issues = optionalIntDefault(kept, keyTimeoutMs, defaultVotingTimeoutMs, minInt(1), base, issues)
	if out.Strategy == leaf.VotingStrategyLLMJudge && !out.JudgeBlueprint.IsSet() {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyJudgeBlueprint)), Code: IssueCustom,
			Message: "judge_blueprint is required when strategy is 'llm-judge'",
		})
	}
	if len(issues) > 0 {
		return VotingGroupConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeVotingRunners(kept map[string]Value, base Path, issues []Issue) ([]VotingRunner, []Issue) {
	p := base.Append(KeySeg(keyRunners))
	rv, ok := kept[keyRunners]
	if !ok || rv.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	if len(rv.Items) < minVotingRunners {
		issues = append(issues, Issue{Path: p, Code: IssueTooSmall, Message: "at least 2 runners are required"})
	}
	out := make([]VotingRunner, 0, len(rv.Items))
	for i, item := range rv.Items {
		runner, err := decodeVotingRunnerValue(item, p.Append(IndexSeg(i)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out = append(out, runner)
	}
	return out, issues
}

func decodeVotingRunnerValue(val Value, base Path) (VotingRunner, error) {
	known := []string{keyBlueprint, keyModelSlot, keyPromptVariant}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return VotingRunner{}, &ValidationError{Issues: issues}
	}
	var out VotingRunner
	if bv, ok := kept[keyBlueprint]; ok {
		out.Blueprint, issues = nonEmptyString(bv, base.Append(KeySeg(keyBlueprint)), issues)
	} else {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyBlueprint)), Code: IssueInvalidType, Message: msgExpectedString,
		})
	}
	out.ModelSlot, issues = optionalEnumDefault(
		kept, keyModelSlot, leaf.VotingModelSlotDefault, leaf.ParseVotingModelSlot, base, issues,
	)
	out.PromptVariant, issues = optionalStringField(kept, keyPromptVariant, base, issues)
	if len(issues) > 0 {
		return VotingRunner{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
