package l0

import "testing"

type splitCase struct {
	Body  string `json:"body"`
	Split struct {
		Instructions string  `json:"instructions"`
		Examples     *string `json:"examples"`
	} `json:"split"`
	Stripped string `json:"stripped"`
}

type promptsFixture struct {
	SkillsContext   SkillsContext  `json:"skills_context"`
	SplitAndStrip   []splitCase    `json:"split_and_strip"`
	EntryFull       string         `json:"render_skill_entry_full"`
	EntryTrimmed    string         `json:"render_skill_entry_trimmed"`
	SectionFull     string         `json:"render_skills_section_full"`
	SectionTrimmed  string         `json:"render_skills_section_trimmed"`
	CriticalSection string         `json:"render_critical_skills_section"`
	TokenCounts     []estimateCase `json:"token_counts"`
	EmptySections   struct {
		NullContext      string `json:"null_context"`
		NullCritical     string `json:"null_critical"`
		NoMatches        string `json:"no_matches"`
		OnlyCritical     string `json:"only_critical_ordinary"`
		OnlyOrdinaryCrit string `json:"only_ordinary_critical"`
		OmittedNote      string `json:"omitted_note"`
	} `json:"empty_sections"`
}

func loadPrompts(t *testing.T) promptsFixture {
	t.Helper()
	var ref promptsFixture
	loadBehaviorFixture(t, "prompts", &ref)
	return ref
}

func TestPromptFormattingMatchesReferenceByteForByte(t *testing.T) {
	ref := loadPrompts(t)
	ctx := ref.SkillsContext
	checks := map[string][2]string{
		"entry full":       {RenderSkillEntry(ctx.Matched[0], true), ref.EntryFull},
		"entry trimmed":    {RenderSkillEntry(ctx.Matched[0], false), ref.EntryTrimmed},
		"section full":     {RenderSkillsSection(&ctx, false), ref.SectionFull},
		"section trimmed":  {RenderSkillsSection(&ctx, true), ref.SectionTrimmed},
		"critical section": {RenderCriticalSkillsSection(&ctx), ref.CriticalSection},
		"null context":     {RenderSkillsSection(nil, false), ref.EmptySections.NullContext},
		"null critical":    {RenderCriticalSkillsSection(nil), ref.EmptySections.NullCritical},
		"no matches":       {RenderSkillsSection(&SkillsContext{}, false), ref.EmptySections.NoMatches},
		"only critical":    {RenderSkillsSection(withMatched(ctx, 1), false), ref.EmptySections.OnlyCritical},
		"only ordinary":    {RenderCriticalSkillsSection(withMatched(ctx, 0)), ref.EmptySections.OnlyOrdinaryCrit},
		"omitted note": {
			RenderSkillsSection(withTotal(withMatched(ctx, 0), 9), false), ref.EmptySections.OmittedNote,
		},
	}
	for name, pair := range checks {
		if pair[0] != pair[1] {
			t.Errorf("%s\n got: %q\nwant: %q", name, pair[0], pair[1])
		}
	}
}

func withMatched(ctx SkillsContext, index int) *SkillsContext {
	ctx.Matched = []SkillMatch{ctx.Matched[index]}
	return &ctx
}

func withTotal(ctx *SkillsContext, total int64) *SkillsContext {
	ctx.TotalAvailable = total
	return ctx
}

func equalOptional(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestSkillBodySplitAndStripMatchReference(t *testing.T) {
	ref := loadPrompts(t)
	if SkillExamplesHeading != "## Examples" {
		t.Fatalf("heading: %q", SkillExamplesHeading)
	}
	for _, tc := range ref.SplitAndStrip {
		instructions, examples := SplitInstructionsAndExamples(tc.Body)
		if instructions != tc.Split.Instructions || !equalOptional(examples, tc.Split.Examples) {
			t.Errorf("split %q: got %q %v", tc.Body, instructions, examples)
		}
		if got := StripExamplesSection(tc.Body); got != tc.Stripped {
			t.Errorf("strip %q: got %q, want %q", tc.Body, got, tc.Stripped)
		}
	}
}

func TestEstimateTokensMatchesTheReferenceCounter(t *testing.T) {
	for _, tc := range loadPrompts(t).TokenCounts {
		if got := EstimateTokens(tc.Text); got != tc.Tokens {
			t.Errorf("EstimateTokens(%q): got %d, want %d", tc.Text, got, tc.Tokens)
		}
	}
}
