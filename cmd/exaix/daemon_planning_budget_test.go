package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

// budgetSkillCount is the number of large skills the production budget test loads.
const budgetSkillCount = 5

// budgetTestConfig sets a cost target small enough that some large skills must be dropped.
const budgetTestConfig = "[system]\nroot = \".\"\n[budget_enforcement]\ncostTargetTokens = 6000\n"

// TestPlanningPromptProductionBudget resolves the planning prompt settings from a TOML config and trims real
// skill files with the o200k tokenizer. A config without [budget_enforcement] keeps enforcement on.
func TestPlanningPromptProductionBudget(t *testing.T) {
	t.Parallel()
	cfg, err := schemas.DecodeConfig([]byte(budgetTestConfig), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	policy, promptTokenizer := planningPromptSettings(cfg)
	if !policy.Cloud || !policy.Local || policy.CostTargetTokens == nil || *policy.CostTargetTokens != 6000 ||
		promptTokenizer == nil {
		t.Fatalf("settings = %+v, tokenizer %v", policy, promptTokenizer)
	}
	result, err := l0.AssemblePlanningPrompt(l0.PlanningPromptInput{
		Blueprint: "You are a planner.", TaskBody: "Implement the login page.", Skills: loadLargeSkills(t),
		ModelID: "mock/model", ContextWindow: daemon.DefaultPlanningContextWindowTokens,
		BudgetPolicy: policy, Tokenizer: promptTokenizer,
	})
	if err != nil {
		t.Fatal(err)
	}
	taskKept := strings.Contains(result.Prompt, "Implement the login page.")
	if result.Dropped == 0 || result.Included+result.Dropped != budgetSkillCount || !taskKept {
		t.Fatalf("included %d dropped %d, task kept %t", result.Included, result.Dropped, taskKept)
	}
	defaults, _ := planningPromptSettings(schemas.Config{})
	if !defaults.Cloud || !defaults.Local || defaults.CostTargetTokens != nil || defaults.Enabled != nil {
		t.Fatalf("default settings = %+v, want enforcement on with no target", defaults)
	}
}

// loadLargeSkills writes budgetSkillCount large skill folders and loads them through the production loader.
func loadLargeSkills(t *testing.T) *l0.SkillsContext {
	t.Helper()
	dir := t.TempDir()
	names := make([]string, 0, budgetSkillCount)
	for index := range budgetSkillCount {
		name := fmt.Sprintf("skill-%d", index)
		names = append(names, name)
		writeResolverFile(t, filepath.Join(dir, "Skills", name, "SKILL.md"),
			"---\nname: "+name+"\ndescription: \"A large skill\"\n---\n\n"+strings.Repeat("word ", 1600)+"\n")
	}
	source, err := platform.OpenSkillSource(filepath.Join(dir, "Skills"), attemptSourceTenant, attemptSourceGeneration)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	result, err := daemonPlanSkills{source: source}.LoadSkills(t.Context(), daemon.SkillLoadRequest{Requested: names})
	if err != nil {
		t.Fatal(err)
	}
	return result.Skills
}
