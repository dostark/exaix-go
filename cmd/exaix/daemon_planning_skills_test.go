package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
)

// TestPlanningPromptProductionSkills loads real skill folders through the production loader. A sidecar marks one
// pinned skill critical, pins written as a string or as a list select the same skills, and the order is pinned
// before Blueprint defaults with no matched skill (D-261-14).
func TestPlanningPromptProductionSkills(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeResolverSkill(t, dir, "crit-skill", "crit-skill", "critical: true\n")
	writeResolverSkill(t, dir, "pinned-skill", "pinned-skill", "")
	writeResolverSkill(t, dir, "default-skill", "default-skill", "")
	source, err := platform.OpenSkillSource(filepath.Join(dir, "Skills"), attemptSourceTenant, attemptSourceGeneration)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	loader := daemonPlanSkills{source: source}
	pins := []string{`"crit-skill, pinned-skill, crit-skill"`, `["crit-skill","pinned-skill","crit-skill"]`}
	prompts := make([]string, 0, len(pins))
	for _, raw := range pins {
		requested := l0.NormalizeFrontmatterList([]byte(raw))
		skills, loadErr := loader.LoadSkills(t.Context(), requested, []string{"default-skill"})
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		assertSkillOrder(t, skills)
		result, assembleErr := l0.AssemblePlanningPrompt(l0.PlanningPromptInput{
			Blueprint: "You are a planner.", TaskBody: "Do it.", Skills: skills, ModelID: "mock/model",
			ContextWindow: daemon.DefaultPlanningContextWindowTokens,
		})
		if assembleErr != nil {
			t.Fatal(assembleErr)
		}
		prompts = append(prompts, result.Prompt)
	}
	if prompts[0] != prompts[1] {
		t.Fatal("string and list pins gave different prompts")
	}
	critical := strings.Index(prompts[0], "### REQUIRED SKILLS & CONTRACT")
	ordinary := strings.Index(prompts[0], "### APPLICABLE SKILLS & PROCEDURES")
	if critical < 0 || ordinary < 0 || critical > ordinary {
		t.Fatalf("critical section at %d and ordinary section at %d", critical, ordinary)
	}
	if strings.Index(prompts[0], "pinned-skill") > strings.Index(prompts[0], "default-skill") {
		t.Fatal("a Blueprint default came before a pinned skill")
	}
	writeResolverSkill(t, dir, "broken-skill", "broken-skill", "critical: [unclosed\n")
	if _, err := loader.LoadSkills(t.Context(), []string{"broken-skill"}, nil); err == nil {
		t.Fatal("a sidecar that does not decode was accepted")
	}
}

func assertSkillOrder(t *testing.T, skills *l0.SkillsContext) {
	t.Helper()
	if skills == nil {
		t.Fatal("no skills were loaded")
	}
	names := make([]string, 0, len(skills.Matched))
	for _, match := range skills.Matched {
		names = append(names, match.Name)
		if match.Critical != (match.Name == "crit-skill") {
			t.Errorf("%s critical = %t", match.Name, match.Critical)
		}
	}
	if want := []string{"crit-skill", "pinned-skill", "default-skill"}; !slices.Equal(names, want) {
		t.Fatalf("skills = %v, want %v", names, want)
	}
}
