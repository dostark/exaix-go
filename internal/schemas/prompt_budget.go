package schemas

const (
	// Config keys.
	keyTotalBudgetTokens  = "totalBudgetTokens"
	keySafetyBufferTokens = "safetyBufferTokens"
	keyPlanSection        = "plan"
	keyPortalKnowledge    = "portalKnowledge"
	keyLoopHistory        = "loopHistory"
)

// PromptBudgetSections holds per-section token allocations for prompt composition.
type PromptBudgetSections struct {
	System          int
	Plan            int
	PortalKnowledge int
	Memory          int
	Skills          int
	LoopHistory     int
}

// PromptBudget holds model-aware prompt budget allocations.
type PromptBudget struct {
	Model              string
	TotalBudgetTokens  int
	SafetyBufferTokens int
	Sections           PromptBudgetSections
}

func registerPromptBudgetDecoders(registry map[string]Decoder) {
	registry["prompt_budget.ZPromptBudget"] = structuredDecoder(decodePromptBudgetValue)
}

func decodePromptBudgetSectionsValue(val Value, base Path) (PromptBudgetSections, error) {
	known := []string{
		keySystem, keyPlanSection, keyPortalKnowledge, keyMemory, keySkills, keyLoopHistory,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PromptBudgetSections{}, &ValidationError{Issues: issues}
	}
	var out PromptBudgetSections
	out.System, issues = requireIntBounded(kept, keySystem, minInt(0), base, issues)
	out.Plan, issues = requireIntBounded(kept, keyPlanSection, minInt(0), base, issues)
	out.PortalKnowledge, issues = requireIntBounded(kept, keyPortalKnowledge, minInt(0), base, issues)
	out.Memory, issues = requireIntBounded(kept, keyMemory, minInt(0), base, issues)
	out.Skills, issues = requireIntBounded(kept, keySkills, minInt(0), base, issues)
	out.LoopHistory, issues = requireIntBounded(kept, keyLoopHistory, minInt(0), base, issues)
	if len(issues) > 0 {
		return PromptBudgetSections{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodePromptBudgetValue(val Value, base Path) (PromptBudget, error) {
	known := []string{keyModel, keyTotalBudgetTokens, keySafetyBufferTokens, keySections}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PromptBudget{}, &ValidationError{Issues: issues}
	}
	var out PromptBudget
	out.Model, issues = requireBounded(kept, keyModel, 1, 0, base, issues)
	out.TotalBudgetTokens, issues = requireIntBounded(kept, keyTotalBudgetTokens, minInt(1), base, issues)
	out.SafetyBufferTokens, issues = requireIntBounded(kept, keySafetyBufferTokens, minInt(0), base, issues)
	out.Sections, issues = decodeRequiredObject(kept, keySections, base, decodePromptBudgetSectionsValue, issues)
	if len(issues) > 0 {
		return PromptBudget{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
