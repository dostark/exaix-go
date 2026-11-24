package schemas

import (
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func decodeVoting(t *testing.T, raw string) (VotingGroupConfig, error) {
	t.Helper()
	got, err := Decoders()["voting.VotingGroupConfigSchema"]([]byte(raw), DefaultLimits())
	if err != nil {
		return VotingGroupConfig{}, err
	}
	cfg, ok := got.(VotingGroupConfig)
	if !ok {
		t.Fatalf("decoder returned %T, want VotingGroupConfig", got)
	}
	return cfg, nil
}

func TestVotingGroupConfigDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := decodeVoting(
		t, `{"runners":[{"blueprint":"a"},{"blueprint":"b","model_slot":"fast","prompt_variant":"v2"}]}`,
	)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if cfg.Strategy != leaf.VotingStrategyMajority || !cfg.HaltOnNoConsensus || cfg.TimeoutMs != 30000 {
		t.Errorf("defaults = %+v", cfg)
	}
	want := []VotingRunner{
		{Blueprint: "a", ModelSlot: "default"},
		{Blueprint: "b", ModelSlot: "fast", PromptVariant: Set("v2")},
	}
	if !slices.Equal(cfg.Runners, want) || !cfg.JudgeBlueprint.IsAbsent() {
		t.Errorf("runners = %+v, want %+v and no judge", cfg.Runners, want)
	}
}

func TestVotingGroupConfigRejections(t *testing.T) {
	t.Parallel()

	two := `"runners":[{"blueprint":"a"},{"blueprint":"b"}]`
	cases := map[string]struct {
		raw, path string
		code      IssueCode
	}{
		"one runner":      {`{"runners":[{"blueprint":"a"}]}`, "runners", IssueTooSmall},
		"missing runners": {`{}`, "runners", IssueInvalidType},
		"empty blueprint": {
			`{"runners":[{"blueprint":""},{"blueprint":"b"}]}`, "runners[0].blueprint", IssueTooSmall,
		},
		"bad slot": {
			`{"runners":[{"blueprint":"a","model_slot":"x"},{"blueprint":"b"}]}`,
			"runners[0].model_slot", IssueInvalidValue,
		},
		"bad strategy":       {`{` + two + `,"strategy":"coin"}`, "strategy", IssueInvalidValue},
		"judge missing":      {`{` + two + `,"strategy":"llm-judge"}`, "judge_blueprint", IssueCustom},
		"zero timeout":       {`{` + two + `,"timeout_ms":0}`, "timeout_ms", IssueTooSmall},
		"fractional timeout": {`{` + two + `,"timeout_ms":1.5}`, "timeout_ms", IssueInvalidType},
		"non-boolean halt": {
			`{` + two + `,"halt_on_no_consensus":"yes"}`, "halt_on_no_consensus", IssueInvalidType,
		},
		"runner not an object": {`{"runners":["a","b"]}`, "runners[0]", IssueInvalidType},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertValidationIssueAt(t, "voting.VotingGroupConfigSchema", tc.raw, tc.path, tc.code)
		})
	}
}

func TestVotingGroupConfigJudgeStrategyAccepted(t *testing.T) {
	t.Parallel()

	cfg, err := decodeVoting(t,
		`{"runners":[{"blueprint":"a"},{"blueprint":"b"}],"strategy":"llm-judge","judge_blueprint":"j",`+
			`"halt_on_no_consensus":false,"timeout_ms":500,"extra":1}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if cfg.Strategy != leaf.VotingStrategyLLMJudge || cfg.JudgeBlueprint != Set("j") ||
		cfg.HaltOnNoConsensus || cfg.TimeoutMs != 500 {
		t.Errorf("config = %+v", cfg)
	}
}
