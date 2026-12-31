package l0

import (
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

type planningPromptReference struct {
	SchemaInstructions string `json:"schema_instructions"`
	PlainPrompt        string `json:"plain_prompt"`
	CriticalSkills     string `json:"critical_skills"`
	Skills             string `json:"skills"`
	Precedence         []struct {
		Pinned   []string `json:"pinned"`
		Matched  []string `json:"matched"`
		Defaults []string `json:"defaults"`
		Expected []string `json:"expected"`
	} `json:"skills_precedence"`
	// toolNames holds the tools that the unchanged reference text offers.
	toolNames []string
}

// plannerToolNames returns the names in the tool list of the planning instructions.
func plannerToolNames(t *testing.T, text string) []string {
	t.Helper()
	_, rest, _ := strings.Cut(text, "must be exactly one of these execution tool names: ")
	list, _, found := strings.Cut(rest, ".\n")
	if !found {
		t.Fatal("the planning instructions have no tool list")
	}
	return strings.Split(list, ", ")
}

func loadPlanningPromptReference(t *testing.T) planningPromptReference {
	t.Helper()
	raw, err := fs.ReadFile(referenceTree, "testdata/reference/planning_prompt.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference planningPromptReference
	if decodeErr := json.Unmarshal(raw, &reference); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	reference.toolNames = plannerToolNames(t, reference.SchemaInstructions)
	for _, text := range []*string{&reference.SchemaInstructions, &reference.PlainPrompt} {
		*text = offerExecutableToolsOnly(t, *text)
	}
	reference.SchemaInstructions = correctedString(t, "planning_prompt.json", "", 0,
		"schema_instructions", reference.SchemaInstructions)
	reference.PlainPrompt = correctedString(t, "planning_prompt.json", "", 0,
		"plain_prompt", reference.PlainPrompt)
	return reference
}

// offerExecutableToolsOnly makes the named changes to the reference text: the tools that execution refuses, the
// run_command contract and the run_deno_task text go away. Each other difference still fails a comparison.
func offerExecutableToolsOnly(t *testing.T, text string) string {
	t.Helper()
	replace := func(old, next string) {
		if strings.Count(text, old) != 1 {
			t.Fatalf("the reference text does not have %.60q one time", old)
		}
		text = strings.Replace(text, old, next, 1)
	}
	replace("create_directory, run_command, fetch_url, search_text,", "create_directory, search_text,")
	replace("delete_file, git_info, run_deno_task, patch_file, query_relationships, find_dependents, query_symbols, "+
		"get_module_dependencies, remember_fact, search_memory.", "delete_file, patch_file.")
	start, end := strings.Index(text, "- run_command: "), strings.Index(text, "- patch_file parameters: ")
	if start < 0 || end < start || strings.Count(text[start:end], "\n") != len([]string{"contract", "parameters"}) {
		t.Fatal("the reference text does not have the two run_command lines before patch_file")
	}
	replace(text[start:end], "")
	return text
}

func TestPlannerToolListEqualsExecutionList(t *testing.T) {
	planning := PlanSchemaInstructions()
	if names := plannerToolNames(t, planning); !slices.Equal(names, CoreExecutionToolNames()) {
		t.Fatalf("planning tool names = %q, want %q", names, CoreExecutionToolNames())
	}
	guidance, _ := RenderAciDocFragments(CoreExecutionTools(), CoreExecutionToolNames(), 1<<20)
	texts := map[string]string{"planning instructions": planning}
	for name, native := range map[string]bool{"text prompt": false, "native prompt": true} {
		prompt, err := BuildExecutionPrompt(PromptInput{
			VisibleTools: CoreExecutionToolNames(), ToolGuidance: guidance, NativeTools: native,
		})
		if err != nil {
			t.Fatal(err)
		}
		texts[name] = prompt
	}
	refused := slices.DeleteFunc(loadPlanningPromptReference(t).toolNames, func(name string) bool {
		return slices.Contains(CoreExecutionToolNames(), name)
	})
	if !slices.Contains(refused, "run_command") || !slices.Contains(refused, "run_deno_task") {
		t.Fatalf("refused reference tools = %q", refused)
	}
	for _, tool := range refused {
		for name, text := range texts {
			if strings.Contains(text, tool) {
				t.Errorf("the %s has the tool %s, which execution refuses", name, tool)
			}
		}
	}
}

func planningSkill(id, name, description, content string, critical bool) SkillMatch {
	return SkillMatch{SkillID: id, Name: name, Description: description, Content: content, Critical: critical}
}

func TestAssemblePlanningPromptMatchesReference(t *testing.T) {
	reference := loadPlanningPromptReference(t)
	if got := PlanSchemaInstructions(); got != reference.SchemaInstructions {
		t.Fatalf("schema instructions differ: got %d chars, want %d", len(got), len(reference.SchemaInstructions))
	}
	result, err := AssemblePlanningPrompt(PlanningPromptInput{
		Blueprint: "You are a planner.", TaskBody: "Do the task.",
		PortalContext: "Portal names: docs/README.md", ModelID: "mock-model", ContextWindow: 200000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Prompt != reference.PlainPrompt {
		t.Fatalf("plain prompt\n got %q\n want %q", result.Prompt, reference.PlainPrompt)
	}
	skills := &SkillsContext{Matched: []SkillMatch{
		planningSkill("critical-skill", "Critical", "Critical skill.", "Critical body.", true),
		planningSkill("normal-skill", "Normal", "Normal skill.", "Normal body.", false),
	}, TotalAvailable: 2}
	withSkills, err := AssemblePlanningPrompt(PlanningPromptInput{
		Blueprint: "You are a planner.", TaskBody: "Do the task.",
		PortalContext: "Portal names: docs/README.md", Skills: skills, ModelID: "mock-model", ContextWindow: 200000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(withSkills.Prompt, reference.CriticalSkills) ||
		!strings.Contains(withSkills.Prompt, reference.Skills) {
		t.Fatalf("skills sections are missing:\n%s", withSkills.Prompt)
	}
	criticalAt := strings.Index(withSkills.Prompt, reference.CriticalSkills)
	ordinaryAt := strings.Index(withSkills.Prompt, reference.Skills)
	schemaAt := strings.Index(withSkills.Prompt, reference.SchemaInstructions)
	portalAt := strings.Index(withSkills.Prompt, "Portal names: docs/README.md")
	taskAt := strings.Index(withSkills.Prompt, "YOUR TASK")
	if criticalAt >= ordinaryAt || ordinaryAt >= schemaAt || schemaAt >= portalAt || portalAt >= taskAt {
		t.Fatalf("segment order is wrong: %d %d %d %d %d", criticalAt, ordinaryAt, schemaAt, portalAt, taskAt)
	}
}

func TestAssemblePlanningPromptKeepsCriticalAndTaskUnderPressure(t *testing.T) {
	matches := make([]SkillMatch, 0, 41)
	matches = append(matches, planningSkill("critical-skill", "Critical", "Critical skill.", "Critical body.", true))
	for index := range 40 {
		matches = append(matches, planningSkill(
			"skill-"+string(rune('a'+index%26))+string(rune('0'+index/26)),
			"Ordinary", "Ordinary skill.", strings.Repeat("detail ", 120), false,
		))
	}
	skills := &SkillsContext{Matched: matches, TotalAvailable: int64(len(matches))}
	enabled := true
	result, err := AssemblePlanningPrompt(PlanningPromptInput{
		Blueprint: "You are a planner.", TaskBody: "Do the task.", Skills: skills,
		ModelID: "mock-model", ContextWindow: 8000, BudgetPolicy: PromptBudgetPolicy{Enabled: &enabled},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Dropped == 0 {
		t.Fatal("no ordinary skill was dropped under pressure")
	}
	if !strings.Contains(result.Prompt, "Critical body.") || !strings.Contains(result.Prompt, "Do the task.") {
		t.Fatalf("critical skill or task was dropped:\n%s", result.Prompt)
	}
}

// TestPlanningInstructionsRequireSurfaceAPlanEnvelope checks that every planning producer prompt asks for the
// same top-level envelope object that the production planner parser accepts.
func TestPlanningInstructionsRequireSurfaceAPlanEnvelope(t *testing.T) {
	assertPromptContains(t, "planning instructions", PlanSchemaInstructions(),
		[]string{
			`"envelope"`, `"plan"`, `"schema_version"`, `"code_delivery"`, `"non_code_deliverable"`,
			`"subtasks"`, `"criteria"`, `"owned_globs"`,
		},
		[]string{"<content>", "<thought>", "</content>", "</thought>"},
	)
	assertPromptContains(t, "validation feedback",
		BuildPlanValidationFeedbackPrompt("Do the task.", "title is required", "{}"),
		[]string{`"envelope"`, `"plan"`}, []string{"<content>", "<thought>"},
	)
	assertPromptContains(t, "final round", leaf.PlanningToolsFinalRoundInstruction,
		[]string{"envelope"}, []string{"<content>", "<thought>"})
	assertPromptContains(t, "explore round", leaf.PlanningToolsExploreRoundInstruction,
		nil, []string{"<content>", "<thought>"})
}

func assertPromptContains(
	t *testing.T, label, text string, wants, forbidden []string,
) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s lacks %s", label, want)
		}
	}
	for _, legacy := range forbidden {
		if strings.Contains(text, legacy) {
			t.Errorf("%s still contains legacy %s", label, legacy)
		}
	}
}

func TestPlanningSkillPrecedenceMatchesReference(t *testing.T) {
	reference := loadPlanningPromptReference(t)
	for index, test := range reference.Precedence {
		got := MergePlanningSkills(test.Pinned, test.Matched, test.Defaults, nil)
		if len(got) != len(test.Expected) {
			t.Fatalf("case %d: got %v, want %v", index, got, test.Expected)
		}
		for position := range test.Expected {
			if got[position] != test.Expected[position] {
				t.Fatalf("case %d: got %v, want %v", index, got, test.Expected)
			}
		}
	}
	if got := MergePlanningSkills([]string{"a", "b"}, nil, []string{"b", "c"}, []string{"b"}); len(got) != 2 ||
		got[0] != "a" || got[1] != "c" {
		t.Fatalf("suppression merge = %v", got)
	}
}
