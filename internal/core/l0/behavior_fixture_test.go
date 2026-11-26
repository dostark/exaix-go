package l0

import (
	"embed"
	"encoding/json"
	"testing"
)

//go:embed testdata/reference/errors.json testdata/reference/prompts.json testdata/reference/func_helpers.json
//go:embed testdata/reference/portal_knowledge.json testdata/reference/parsing.json
//go:embed testdata/reference/cost.json testdata/reference/capabilities.json testdata/reference/request.json
//go:embed testdata/reference/prompt_budget.json
var behaviorFixtures embed.FS

// loadBehaviorFixture decodes one reference fixture group into dst.
func loadBehaviorFixture(t *testing.T, group string, dst any) {
	t.Helper()
	data, err := behaviorFixtures.ReadFile("testdata/reference/" + group + ".json")
	if err != nil {
		t.Fatalf("read %s fixture: %v", group, err)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatalf("decode %s fixture: %v", group, err)
	}
}

// fixtureTokenizer counts tokens with the character ratio estimator.
type fixtureTokenizer struct{}

func (fixtureTokenizer) CountTokens(text, _ string) (int, error) {
	return EstimateTokens(text), nil
}
