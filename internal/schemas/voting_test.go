package schemas

import (
	"strings"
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
	if cfg.Runners[0].ModelSlot != leaf.VotingModelSlotDefault || cfg.Runners[1].ModelSlot != leaf.VotingModelSlotFast {
		t.Errorf("model slots = %+v", cfg.Runners)
	}
	if !cfg.Runners[1].PromptVariant.IsSet() || cfg.Runners[0].PromptVariant.IsSet() {
		t.Errorf("prompt variant presence = %+v", cfg.Runners)
	}
}

func TestVotingGroupConfigRejections(t *testing.T) {
	t.Parallel()

	two := `"runners":[{"blueprint":"a"},{"blueprint":"b"}]`
	cases := map[string]struct{ raw, want string }{
		"one runner":           {`{"runners":[{"blueprint":"a"}]}`, "runners"},
		"missing runners":      {`{}`, "runners"},
		"empty blueprint":      {`{"runners":[{"blueprint":""},{"blueprint":"b"}]}`, "runners[0].blueprint"},
		"bad slot":             {`{"runners":[{"blueprint":"a","model_slot":"x"},{"blueprint":"b"}]}`, "model_slot"},
		"bad strategy":         {`{` + two + `,"strategy":"coin"}`, "strategy"},
		"judge missing":        {`{` + two + `,"strategy":"llm-judge"}`, "judge_blueprint"},
		"zero timeout":         {`{` + two + `,"timeout_ms":0}`, "timeout_ms"},
		"fractional timeout":   {`{` + two + `,"timeout_ms":1.5}`, "timeout_ms"},
		"non-boolean halt":     {`{` + two + `,"halt_on_no_consensus":"yes"}`, "halt_on_no_consensus"},
		"runner not an object": {`{"runners":["a","b"]}`, "runners[0]"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := decodeVoting(t, tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want mention of %q", err, tc.want)
			}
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
	if cfg.Strategy != leaf.VotingStrategyLLMJudge || !cfg.JudgeBlueprint.IsSet() ||
		cfg.HaltOnNoConsensus || cfg.TimeoutMs != 500 {
		t.Errorf("config = %+v", cfg)
	}
}
