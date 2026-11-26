package l0

import (
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	budgetFixtureGroup = "prompt_budget"
	budgetSeed         = 249
	budgetGenerated    = 400
	floorSystem        = 1000
	floorPlan          = 2000
)

type budgetFixtureSections struct {
	System          int64 `json:"system"`
	Plan            int64 `json:"plan"`
	PortalKnowledge int64 `json:"portalKnowledge"`
	Memory          int64 `json:"memory"`
	Skills          int64 `json:"skills"`
	LoopHistory     int64 `json:"loopHistory"`
}

func (s budgetFixtureSections) sections() PromptBudgetSections {
	return PromptBudgetSections(s)
}

type budgetFixtureCase struct {
	Name  string `json:"name"`
	Model string `json:"model"`
	Input struct {
		ContextWindowTokens int64  `json:"context_window_tokens"`
		WindowSource        string `json:"window_source"`
		Local               bool   `json:"local"`
		Policy              struct {
			Cloud            bool   `json:"cloud"`
			Local            bool   `json:"local"`
			Enabled          *bool  `json:"enabled"`
			CostTargetTokens *int64 `json:"cost_target_tokens"`
		} `json:"policy"`
		Hints struct {
			System          int64 `json:"system_used_tokens"`
			Plan            int64 `json:"plan_used_tokens"`
			PortalKnowledge int64 `json:"portal_knowledge_used_tokens"`
			Memory          int64 `json:"memory_used_tokens"`
			Skills          int64 `json:"skills_used_tokens"`
			LoopHistory     int64 `json:"loop_history_used_tokens"`
		} `json:"hints"`
		TaskType        string `json:"task_type"`
		ReferencedFiles int    `json:"referenced_files"`
	} `json:"input"`
	Expected struct {
		OK     bool `json:"ok"`
		Budget struct {
			Model              string                `json:"model"`
			TotalBudgetTokens  int64                 `json:"totalBudgetTokens"`
			SafetyBufferTokens int64                 `json:"safetyBufferTokens"`
			Sections           budgetFixtureSections `json:"sections"`
		} `json:"budget"`
		Error struct {
			Message         string                `json:"message"`
			Model           string                `json:"model"`
			ContextWindow   int64                 `json:"contextWindow"`
			EstimatedTokens int64                 `json:"estimatedTokens"`
			Sections        budgetFixtureSections `json:"sectionBreakdown"`
		} `json:"error"`
	} `json:"expected"`
}

func (c budgetFixtureCase) promptInput() PromptBudgetInput {
	in := c.Input
	return PromptBudgetInput{
		Model:               c.Model,
		ContextWindowTokens: in.ContextWindowTokens,
		Local:               in.Local,
		Policy: PromptBudgetPolicy{
			Cloud: in.Policy.Cloud, Local: in.Policy.Local, Enabled: in.Policy.Enabled,
			CostTargetTokens: in.Policy.CostTargetTokens,
		},
		Hints: PromptUsageHints{
			System: in.Hints.System, Plan: in.Hints.Plan, PortalKnowledge: in.Hints.PortalKnowledge,
			Memory: in.Hints.Memory, Skills: in.Hints.Skills, LoopHistory: in.Hints.LoopHistory,
		},
		TaskType:        leaf.TaskType(in.TaskType),
		ReferencedFiles: in.ReferencedFiles,
	}
}

func loadBudgetCases(t *testing.T) []budgetFixtureCase {
	t.Helper()
	var fixture struct {
		Cases []budgetFixtureCase `json:"cases"`
	}
	loadBehaviorFixture(t, budgetFixtureGroup, &fixture)
	if len(fixture.Cases) == 0 {
		t.Fatal("the prompt budget fixture lists no case")
	}
	return fixture.Cases
}

// checkBudgetCase compares one case with the pinned result and returns the branch that it took.
func checkBudgetCase(t *testing.T, tc budgetFixtureCase) string {
	t.Helper()
	got, err := AllocatePromptBudget(tc.promptInput())
	if !tc.Expected.OK {
		assertBudgetExceeded(t, tc, err)
		return "exceeded"
	}
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := tc.Expected.Budget
	if got.Model != want.Model || got.TotalBudgetTokens != want.TotalBudgetTokens ||
		got.SafetyBufferTokens != want.SafetyBufferTokens || got.Sections != want.Sections.sections() {
		t.Errorf("budget\n got  %+v\n want %+v", got, want)
	}
	if got.SafetyBufferTokens == 0 {
		return "relaxed"
	}
	return "enforced"
}

func TestPromptBudgetMatchesReference(t *testing.T) {
	branches := map[string]int{}
	for _, tc := range loadBudgetCases(t) {
		t.Run(tc.Name, func(t *testing.T) { branches[checkBudgetCase(t, tc)]++ })
	}
	for _, branch := range []string{"enforced", "relaxed", "exceeded"} {
		if branches[branch] == 0 {
			t.Errorf("the fixture observes no %s case: %v", branch, branches)
		}
	}
}

func assertBudgetExceeded(t *testing.T, tc budgetFixtureCase, err error) {
	t.Helper()
	exceeded, ok := errors.AsType[*ContextBudgetExceededError](err)
	if !ok {
		t.Fatalf("error = %v, want a context budget error", err)
	}
	want := tc.Expected.Error
	if exceeded.Error() != want.Message || exceeded.Model != want.Model {
		t.Errorf("message %q model %q, want %q %q", exceeded.Error(), exceeded.Model, want.Message, want.Model)
	}
	if int64(exceeded.ContextWindow) != want.ContextWindow || int64(exceeded.EstimatedTokens) != want.EstimatedTokens {
		t.Errorf("window %d estimate %d, want %d %d",
			exceeded.ContextWindow, exceeded.EstimatedTokens, want.ContextWindow, want.EstimatedTokens)
	}
	if !maps.Equal(exceeded.SectionBreakdown, want.Sections.sections().breakdown()) {
		t.Errorf("breakdown %v, want %+v", exceeded.SectionBreakdown, want.Sections)
	}
}

func TestPromptBudgetFixtureCoversTheContractedInputs(t *testing.T) {
	covers := map[string]func(c budgetFixtureCase) bool{
		"local":          func(c budgetFixtureCase) bool { return c.Input.Local },
		"cloud":          func(c budgetFixtureCase) bool { return !c.Input.Local },
		"cost target":    func(c budgetFixtureCase) bool { return c.Input.Policy.CostTargetTokens != nil },
		"enabled absent": func(c budgetFixtureCase) bool { return c.Input.Policy.Enabled == nil },
		"enabled false": func(c budgetFixtureCase) bool {
			return c.Input.Policy.Enabled != nil && !*c.Input.Policy.Enabled
		},
		"enabled true": func(c budgetFixtureCase) bool {
			return c.Input.Policy.Enabled != nil && *c.Input.Policy.Enabled
		},
		"hints":    func(c budgetFixtureCase) bool { return c.Input.Hints.Memory > 0 },
		"analysis": func(c budgetFixtureCase) bool { return c.Input.TaskType != "" },
		"many files": func(c budgetFixtureCase) bool {
			return c.Input.ReferencedFiles > leaf.AdjustmentFileCountThreshold
		},
		"local fallback":  func(c budgetFixtureCase) bool { return c.Input.WindowSource == "local_fallback" },
		"cloud fallback":  func(c budgetFixtureCase) bool { return c.Input.WindowSource == "cloud_fallback" },
		"registry window": func(c budgetFixtureCase) bool { return c.Input.WindowSource == "registry" },
	}
	cases := loadBudgetCases(t)
	for name, covered := range covers {
		if !slices.ContainsFunc(cases, covered) {
			t.Errorf("the fixture has no case for %q", name)
		}
	}
}

func generatedBudgetInput(random *rand.Rand) PromptBudgetInput {
	tasks := []leaf.TaskType{
		"", leaf.TaskTypeFeature, leaf.TaskTypeRefactor, leaf.TaskTypeAnalysis, leaf.TaskTypeDocs, leaf.TaskTypeBugfix,
	}
	window := int64(random.IntN(300_000) + 1)
	hint := func() int64 {
		if random.IntN(2) == 0 {
			return 0
		}
		return int64(random.IntN(int(window)/2 + 1))
	}
	input := PromptBudgetInput{
		Model: "generated", ContextWindowTokens: window, Local: random.IntN(2) == 0,
		Policy: PromptBudgetPolicy{Cloud: random.IntN(4) != 0, Local: random.IntN(4) != 0},
		Hints: PromptUsageHints{
			System: hint(), Plan: hint(), PortalKnowledge: hint(), Memory: hint(), Skills: hint(), LoopHistory: hint(),
		},
		TaskType: tasks[random.IntN(len(tasks))], ReferencedFiles: random.IntN(20),
	}
	if random.IntN(3) == 0 {
		target := int64(random.IntN(int(window)) + 1)
		input.Policy.CostTargetTokens = &target
	}
	return input
}

func totalOf(s PromptBudgetSections) int64 {
	return s.System + s.Plan + s.PortalKnowledge + s.Memory + s.Skills + s.LoopHistory
}

func TestPromptBudgetPreservesAllocationInvariants(t *testing.T) {
	random := rand.New(rand.NewPCG(budgetSeed, budgetSeed))
	var enforced, relaxed, exceeded int
	for range budgetGenerated {
		input := generatedBudgetInput(random)
		total := input.ContextWindowTokens
		if input.Policy.CostTargetTokens != nil {
			total = min(total, *input.Policy.CostTargetTokens)
		}
		got, err := AllocatePromptBudget(input)
		switch {
		case err != nil:
			exceeded++
			exceededErr, ok := errors.AsType[*ContextBudgetExceededError](err)
			if !ok || int64(exceededErr.EstimatedTokens) <= total || int64(exceededErr.ContextWindow) != total {
				t.Fatalf("input %+v: error %v is not an over-budget error for total %d", input, err, total)
			}
		case got.SafetyBufferTokens == 0:
			relaxed++
			uncapped := PromptBudgetSections{total, total, total, total, total, total}
			if got.TotalBudgetTokens != total || got.Sections != uncapped {
				t.Fatalf("input %+v: relaxed budget %+v is not uncapped at %d", input, got, total)
			}
		default:
			enforced++
			assertEnforcedInvariants(t, input, got, total)
		}
	}
	if enforced == 0 || relaxed == 0 || exceeded == 0 {
		t.Errorf("the generator misses a branch: enforced %d, relaxed %d, exceeded %d", enforced, relaxed, exceeded)
	}
}

func assertEnforcedInvariants(t *testing.T, input PromptBudgetInput, got PromptBudget, total int64) {
	t.Helper()
	s := got.Sections
	if got.TotalBudgetTokens != total || got.SafetyBufferTokens < 0 || got.SafetyBufferTokens > total/5 {
		t.Errorf("input %+v: got %+v for total %d", input, got, total)
	}
	if s.System < floorSystem || s.Plan < floorPlan {
		t.Errorf("input %+v: sections %+v are below the floors", input, s)
	}
	others := map[string]int64{
		"portal": s.PortalKnowledge, "memory": s.Memory, "skills": s.Skills, "loop": s.LoopHistory,
	}
	for name, value := range others {
		if value < 0 {
			t.Errorf("input %+v: section %s is negative", input, name)
		}
	}
	if (input.Hints.Memory == 0 && s.Memory != 0) || (input.Hints.Skills == 0 && s.Skills != 0) ||
		(input.Hints.LoopHistory == 0 && s.LoopHistory != 0) {
		t.Errorf("input %+v: an unused section kept budget: %+v", input, s)
	}
	if totalOf(s) > total {
		t.Errorf("input %+v: sections %d exceed the total %d", input, totalOf(s), total)
	}
}

func TestPromptBudgetRejectsInvalidInput(t *testing.T) {
	valid := PromptBudgetInput{Model: "m", ContextWindowTokens: 100_000}
	zero, negative, huge := int64(0), int64(-5), int64(1)<<53
	tests := map[string]func(in *PromptBudgetInput){
		"empty model":             func(in *PromptBudgetInput) { in.Model = "" },
		"zero window":             func(in *PromptBudgetInput) { in.ContextWindowTokens = 0 },
		"negative window":         func(in *PromptBudgetInput) { in.ContextWindowTokens = -1 },
		"window past exact range": func(in *PromptBudgetInput) { in.ContextWindowTokens = huge },
		"zero cost target":        func(in *PromptBudgetInput) { in.Policy.CostTargetTokens = &zero },
		"negative cost target":    func(in *PromptBudgetInput) { in.Policy.CostTargetTokens = &negative },
		"negative memory hint":    func(in *PromptBudgetInput) { in.Hints.Memory = -1 },
		"negative system hint":    func(in *PromptBudgetInput) { in.Hints.System = -1 },
		"hint past exact range":   func(in *PromptBudgetInput) { in.Hints.Plan = huge },
		"negative file count":     func(in *PromptBudgetInput) { in.ReferencedFiles = -1 },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			input := valid
			change(&input)
			if _, err := AllocatePromptBudget(input); !errors.Is(err, ErrInvalidPromptBudgetInput) {
				t.Fatalf("error = %v, want ErrInvalidPromptBudgetInput", err)
			}
		})
	}
	if _, err := AllocatePromptBudget(valid); err != nil {
		t.Fatalf("the valid input failed: %v", err)
	}
}

func TestWeightRoundingMatchesTheRuntime(t *testing.T) {
	var fixture struct {
		ToFixed []struct {
			Input  float64 `json:"input"`
			Output float64 `json:"output"`
		} `json:"to_fixed"`
	}
	loadBehaviorFixture(t, budgetFixtureGroup, &fixture)
	if len(fixture.ToFixed) == 0 {
		t.Fatal("the fixture lists no rounding case")
	}
	for _, tc := range fixture.ToFixed {
		if got := toFixedFour(tc.Input); got != tc.Output {
			t.Errorf("toFixedFour(%v) = %v, want %v", tc.Input, got, tc.Output)
		}
	}
}
