package l0

import (
	"errors"
	"slices"
	"strings"
)

const (
	planningTaskDelimiter   = "---\nYOUR TASK — this is the actual task to complete now:\n---\n\n"
	enrichmentDelimiter     = "\n\n## Non-authoritative enrichment (the original request above wins on conflict)\n\n"
	promptSegmentJoin       = "\n\n"
	planningSegmentCapacity = 6
)

// PlanningPromptInput carries the trusted inputs of one planning prompt.
type PlanningPromptInput struct {
	Blueprint     string
	TaskBody      string
	Enrichment    string
	Skills        *SkillsContext
	PortalContext string
	ModelID       string
	ContextWindow int64
	LocalModel    bool
	BudgetPolicy  PromptBudgetPolicy
	Tokenizer     Tokenizer
}

// PlanningPromptResult is the assembled prompt and its budget.
type PlanningPromptResult struct {
	Prompt   string
	Budget   PromptBudget
	Included int
	Dropped  int
	// Skills holds the skills whose text is in the prompt, critical skills first.
	Skills []SkillMatch
}

// AssemblePlanningPrompt orders the trusted prompt sections within the prompt budget.
func AssemblePlanningPrompt(in PlanningPromptInput) (PlanningPromptResult, error) {
	if strings.TrimSpace(in.ModelID) == "" || in.ContextWindow <= 0 {
		return PlanningPromptResult{}, errors.New("planning prompt needs a model and a context window")
	}
	system := strings.TrimSpace(in.Blueprint)
	critical := RenderCriticalSkillsSection(criticalSkills(in.Skills))
	ordinaryMatches := ordinarySkills(in.Skills)
	schema := PlanSchemaInstructions()
	portal := strings.TrimSpace(in.PortalContext)
	task := planningTaskDelimiter + strings.TrimSpace(in.TaskBody)
	if enrichment := strings.TrimSpace(in.Enrichment); enrichment != "" {
		task += enrichmentDelimiter + enrichment
	}
	fitted, err := fitPlanningSkills(in, ordinaryMatches, system, critical, schema, portal, task)
	if err != nil {
		return PlanningPromptResult{}, err
	}
	segments := make([]string, 0, planningSegmentCapacity)
	for _, segment := range []string{system, critical, fitted.ordinary, schema, portal, task} {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	return PlanningPromptResult{
		Prompt: strings.Join(segments, promptSegmentJoin), Budget: fitted.budget,
		Included: fitted.included, Dropped: fitted.dropped,
		Skills: slices.Concat(usedCriticalSkills(in.Skills), ordinaryMatches[:fitted.included]),
	}, nil
}

func usedCriticalSkills(context *SkillsContext) []SkillMatch {
	if context == nil {
		return nil
	}
	return skillsWhere(context.Matched, true)
}

type fittedPlanningSkills struct {
	ordinary string
	included int
	dropped  int
	budget   PromptBudget
}

func fitPlanningSkills(
	in PlanningPromptInput, matches []SkillMatch, system, critical, schema, portal, task string,
) (fittedPlanningSkills, error) {
	for count := len(matches); count >= 0; count-- {
		ordinary := RenderSkillsSection(skillsContext(matches[:count]), false)
		budget, err := planningBudget(in, system, critical, ordinary, schema, portal, task)
		if err == nil {
			return fittedPlanningSkills{
				ordinary: ordinary, included: count, dropped: len(matches) - count, budget: budget,
			}, nil
		}
	}
	return fittedPlanningSkills{dropped: len(matches)}, errors.New("planning prompt exceeds the context window")
}

func planningBudget(
	in PlanningPromptInput, system, critical, ordinary, schema, portal, task string,
) (PromptBudget, error) {
	return AllocatePromptBudget(PromptBudgetInput{
		Model: in.ModelID, ContextWindowTokens: in.ContextWindow, Local: in.LocalModel, Policy: in.BudgetPolicy,
		Hints: PromptUsageHints{
			System:          planningTokens(in, system),
			Plan:            planningTokens(in, schema),
			PortalKnowledge: planningTokens(in, portal),
			Skills:          planningTokens(in, critical) + planningTokens(in, ordinary),
			LoopHistory:     planningTokens(in, task),
		},
	})
}

func planningTokens(in PlanningPromptInput, text string) int64 {
	return promptTokens(in.Tokenizer, in.ModelID, text)
}

// promptTokens counts text with tokenizer, or with EstimateTokens when there is no tokenizer or it fails.
func promptTokens(tokenizer Tokenizer, model, text string) int64 {
	if text == "" {
		return 0
	}
	if tokenizer != nil {
		if count, err := tokenizer.CountTokens(text, model); err == nil {
			return int64(count)
		}
	}
	return int64(EstimateTokens(text))
}

func criticalSkills(context *SkillsContext) *SkillsContext {
	return filteredSkills(context, true)
}

func ordinarySkills(context *SkillsContext) []SkillMatch {
	filtered := filteredSkills(context, false)
	if filtered == nil {
		return nil
	}
	return filtered.Matched
}

func filteredSkills(context *SkillsContext, critical bool) *SkillsContext {
	if context == nil {
		return nil
	}
	matches := make([]SkillMatch, 0, len(context.Matched))
	for _, match := range context.Matched {
		if match.Critical == critical {
			matches = append(matches, match)
		}
	}
	if len(matches) == 0 {
		return nil
	}
	return &SkillsContext{Matched: matches, TotalAvailable: int64(len(matches))}
}

func skillsContext(matches []SkillMatch) *SkillsContext {
	if len(matches) == 0 {
		return nil
	}
	return &SkillsContext{Matched: matches, TotalAvailable: int64(len(matches))}
}

// MergePlanningSkills merges pinned, matched and default skills in the recorded order.
func MergePlanningSkills(pinned, matched, defaults, suppressed []string) []string {
	merged := make([]string, 0, len(pinned)+len(matched)+len(defaults))
	add := func(id string) {
		if id == "" || slices.Contains(merged, id) {
			return
		}
		merged = append(merged, id)
	}
	for _, group := range [][]string{pinned, matched, defaults} {
		for _, id := range group {
			add(id)
		}
	}
	out := make([]string, 0, len(merged))
	for _, id := range merged {
		if !slices.Contains(suppressed, id) {
			out = append(out, id)
		}
	}
	return out
}
