package l0

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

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

func TestSkillBodySplitAndStripMatchReference(t *testing.T) {
	ref := loadPrompts(t)
	if SkillExamplesHeading != "## Examples" {
		t.Fatalf("heading: %q", SkillExamplesHeading)
	}
	for _, tc := range ref.SplitAndStrip {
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

func TestFitExecutionSkills(t *testing.T) {
	skill := func(name string, size int, critical bool) SkillMatch {
		return SkillMatch{
			SkillID: name + "-id", Name: name, Description: "d", Content: strings.Repeat("漢", size), Critical: critical,
		}
	}
	entry := func(name string, size int) string {
		return "#### " + name + "\nd\n\n**Instructions:**\n" + strings.Repeat("漢", size)
	}
	const (
		critical = "### REQUIRED SKILLS & CONTRACT\n" +
			"The following procedures are MANDATORY and must be applied in full:\n\n"
		ordinary = "### APPLICABLE SKILLS & PROCEDURES\n" +
			"The following specialized procedures should be applied to this task:\n\n"
	)
	skills := []SkillMatch{
		skill("small", 1, false), skill("rule", 10, true), skill("large", 500, false), skill("last", 2, false),
	}
	all := critical + entry("rule", 10) + "\n\n" + ordinary +
		entry("small", 1) + "\n\n" + entry("large", 500) + "\n\n" + entry("last", 2)
	withoutLarge := critical + entry("rule", 10) + "\n\n" + ordinary +
		entry("small", 1) + "\n\n" + entry("last", 2)
	withoutLast := critical + entry("rule", 10) + "\n\n" + ordinary +
		entry("small", 1) + "\n\n" + entry("large", 500)
	rule, size := critical+entry("rule", 10), utf8.RuneCountInString
	for name, tc := range map[string]struct {
		skills []SkillMatch
		limit  int
		want   ExecutionSkillsText
	}{
		"no skills":       {nil, 100, ExecutionSkillsText{}},
		"no bound":        {skills, 0, ExecutionSkillsText{Text: all}},
		"all fit exactly": {skills, size(all), ExecutionSkillsText{Text: all}},
		"one rune missing": {
			skills, size(all) - 1, ExecutionSkillsText{Text: withoutLast, Dropped: []string{"last-id"}},
		},
		"a later small skill is kept": {
			skills, size(withoutLarge), ExecutionSkillsText{Text: withoutLarge, Dropped: []string{"large-id"}},
		},
		"only the critical skill fits": {
			skills, size(rule), ExecutionSkillsText{Text: rule, Dropped: []string{"small-id", "large-id", "last-id"}},
		},
		"the critical skill does not fit": {
			skills[1:2], size(rule) - 1, ExecutionSkillsText{CriticalDropped: true},
		},
	} {
		if got := FitExecutionSkills(tc.skills, tc.limit); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}
}
