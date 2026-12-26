package l0

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/dostark/exaix-go/internal/leaf"
)

// maxBudgetTokens is the largest count whose arithmetic stays exact in a double.
const maxBudgetTokens = int64(1) << 53

const (
	budgetSectionCount    = 6
	weightRounding        = 10000
	halfDenominator       = 2
	sectionKeySystem      = "system"
	sectionKeyPlan        = "plan"
	sectionKeyPortal      = "portalKnowledge"
	sectionKeyMemory      = "memory"
	sectionKeySkills      = "skills"
	sectionKeyLoopHistory = "loopHistory"
)

// ErrInvalidPromptBudgetInput marks an input that no budget can be computed from.
var ErrInvalidPromptBudgetInput = errors.New("invalid prompt budget input")

// PromptBudgetPolicy holds the authored enforcement switches. Cloud and Local carry their resolved defaults.
type PromptBudgetPolicy struct {
	Cloud bool
	Local bool
	// Enabled overrides Cloud and Local when it is set.
	Enabled *bool
	// CostTargetTokens lowers the context window when it is set.
	CostTargetTokens *int64
}

// PromptUsageHints holds the tokens each section used. Zero means that the section is unused.
type PromptUsageHints struct {
	System          int64
	Plan            int64
	PortalKnowledge int64
	Memory          int64
	Skills          int64
	LoopHistory     int64
}

// PromptBudgetInput holds the facts that the budget depends on. The caller resolves the context window,
// including any fallback for a model that has none, and classifies the model as local or not.
type PromptBudgetInput struct {
	Model               string
	ContextWindowTokens int64
	Local               bool
	Policy              PromptBudgetPolicy
	Hints               PromptUsageHints
	// TaskType and ReferencedFiles come from the request analysis. An empty TaskType and zero files adjust nothing.
	TaskType        leaf.TaskType
	ReferencedFiles int
}

// PromptBudgetSections holds the token budget of each prompt section.
type PromptBudgetSections struct {
	System          int64
	Plan            int64
	PortalKnowledge int64
	Memory          int64
	Skills          int64
	LoopHistory     int64
}

// PromptBudget is the allocated budget for one model.
type PromptBudget struct {
	Model              string
	TotalBudgetTokens  int64
	SafetyBufferTokens int64
	Sections           PromptBudgetSections
}

// breakdown lists the section budgets under the reference section names.
func (s PromptBudgetSections) breakdown() map[string]int {
	return map[string]int{
		sectionKeySystem: int(s.System), sectionKeyPlan: int(s.Plan), sectionKeyPortal: int(s.PortalKnowledge),
		sectionKeyMemory: int(s.Memory), sectionKeySkills: int(s.Skills), sectionKeyLoopHistory: int(s.LoopHistory),
	}
}

// exceededBudgetError builds the reference error for an estimate above the window.
func exceededBudgetError(model string, window, estimated int64, sections PromptBudgetSections) error {
	return &ContextBudgetExceededError{
		Message: fmt.Sprintf(
			"Budget exceeded for %s: estimated %d > %d context window (%d sections)",
			model, estimated, window, budgetSectionCount,
		),
		Model: model, ContextWindow: int(window), EstimatedTokens: int(estimated),
		SectionBreakdown: sections.breakdown(),
	}
}

// sectionWeights holds the weight of each section in the order that the sums use.
type sectionWeights struct {
	system, plan, portal, memory, skills, loopHistory float64
}

func (w sectionWeights) sum() float64 {
	return w.system + w.plan + w.portal + w.memory + w.skills + w.loopHistory
}

func baseSectionWeights() sectionWeights {
	base := leaf.SectionBaseWeights()
	return sectionWeights{
		system: base[sectionKeySystem], plan: base[sectionKeyPlan], portal: base[sectionKeyPortal],
		memory: base[sectionKeyMemory], skills: base[sectionKeySkills], loopHistory: base[sectionKeyLoopHistory],
	}
}

// AllocatePromptBudget computes the section budgets for one model.
// A relaxed policy gives every section the whole window. An enforced policy keeps a safety buffer,
// applies request-adaptive weights and section floors, and gives the unused sections to the others.
// It returns a ContextBudgetExceededError when the estimated usage is above the window.
func AllocatePromptBudget(input PromptBudgetInput) (PromptBudget, error) {
	if err := validatePromptBudgetInput(input); err != nil {
		return PromptBudget{}, err
	}
	total := input.ContextWindowTokens
	if target := input.Policy.CostTargetTokens; target != nil {
		total = min(total, *target)
	}
	if !PromptBudgetEnforced(input.Policy, input.Local) {
		return relaxedPromptBudget(input.Model, total), nil
	}
	safety := floorTokens(float64(total) * leaf.SafetyBufferRatio)
	sections := weightedSections(total-safety, adjustedWeights(input.TaskType, input.ReferencedFiles))
	applySectionFloors(&sections)
	applySurplus(&sections, input.Hints)
	estimated := max(sumSections(sections), sumHints(input.Hints))
	if estimated > total {
		return PromptBudget{}, exceededBudgetError(input.Model, total, estimated, sections)
	}
	return PromptBudget{
		Model: input.Model, TotalBudgetTokens: total, SafetyBufferTokens: safety, Sections: sections,
	}, nil
}

// PromptBudgetEnforced reports whether policy enforces the prompt budget for a cloud or local model.
// The Enabled override wins over the Cloud and Local switches.
func PromptBudgetEnforced(policy PromptBudgetPolicy, local bool) bool {
	if policy.Enabled != nil {
		return *policy.Enabled
	}
	if local {
		return policy.Local
	}
	return policy.Cloud
}

func validatePromptBudgetInput(input PromptBudgetInput) error {
	if input.Model == "" {
		return fmt.Errorf("%w: model is empty", ErrInvalidPromptBudgetInput)
	}
	counts := []int64{
		input.ContextWindowTokens, input.Hints.System, input.Hints.Plan, input.Hints.PortalKnowledge,
		input.Hints.Memory, input.Hints.Skills, input.Hints.LoopHistory,
	}
	if target := input.Policy.CostTargetTokens; target != nil {
		counts = append(counts, *target)
	}
	for _, count := range counts {
		if count < 0 || count >= maxBudgetTokens {
			return fmt.Errorf("%w: a token count is negative or too large", ErrInvalidPromptBudgetInput)
		}
	}
	if input.ContextWindowTokens == 0 || (input.Policy.CostTargetTokens != nil && *input.Policy.CostTargetTokens == 0) {
		return fmt.Errorf("%w: the window and the cost target must be positive", ErrInvalidPromptBudgetInput)
	}
	if input.ReferencedFiles < 0 {
		return fmt.Errorf("%w: file count is negative", ErrInvalidPromptBudgetInput)
	}
	return nil
}

func relaxedPromptBudget(model string, total int64) PromptBudget {
	return PromptBudget{
		Model: model, TotalBudgetTokens: total,
		Sections: PromptBudgetSections{total, total, total, total, total, total},
	}
}

func floorTokens(value float64) int64 { return int64(math.Floor(value)) }

func weightedSections(usable int64, w sectionWeights) PromptBudgetSections {
	share := func(weight float64) int64 { return floorTokens(float64(usable) * weight) }
	return PromptBudgetSections{
		System: share(w.system), Plan: share(w.plan), PortalKnowledge: share(w.portal),
		Memory: share(w.memory), Skills: share(w.skills), LoopHistory: share(w.loopHistory),
	}
}

func applySectionFloors(sections *PromptBudgetSections) {
	floors := leaf.SectionFloors()
	sections.System = max(sections.System, int64(floors[sectionKeySystem]))
	sections.Plan = max(sections.Plan, int64(floors[sectionKeyPlan]))
}

// applySurplus moves the budget of each unused section to the plan, portal knowledge and system sections.
func applySurplus(sections *PromptBudgetSections, hints PromptUsageHints) {
	var surplus int64
	if hints.Memory == 0 {
		surplus += sections.Memory
		sections.Memory = 0
	}
	if hints.Skills == 0 {
		surplus += sections.Skills
		sections.Skills = 0
	}
	if hints.LoopHistory == 0 {
		surplus += sections.LoopHistory
		sections.LoopHistory = 0
	}
	if surplus > 0 {
		sections.Plan += floorTokens(float64(surplus) * leaf.SurplusPlanRatio)
		sections.PortalKnowledge += floorTokens(float64(surplus) * leaf.SurplusPortalKnowledgeRatio)
		sections.System += floorTokens(float64(surplus) * leaf.SurplusSystemRatio)
	}
}

func sumSections(s PromptBudgetSections) int64 {
	return s.System + s.Plan + s.PortalKnowledge + s.Memory + s.Skills + s.LoopHistory
}

func sumHints(h PromptUsageHints) int64 {
	return h.System + h.Plan + h.PortalKnowledge + h.Memory + h.Skills + h.LoopHistory
}

// adjustedWeights applies the request-adaptive weights, normalizes them and clamps them to the ratio floors.
func adjustedWeights(task leaf.TaskType, referencedFiles int) sectionWeights {
	w := baseSectionWeights()
	switch task {
	case leaf.TaskTypeFeature, leaf.TaskTypeRefactor:
		w.plan += leaf.AdjustmentPlanBoost
		w.portal -= leaf.AdjustmentPortalKnowledgeReduction
	case leaf.TaskTypeAnalysis, leaf.TaskTypeDocs:
		w.portal += leaf.AdjustmentPortalKnowledgeBoost
		w.plan -= leaf.AdjustmentPlanReduction
	default:
	}
	if referencedFiles > leaf.AdjustmentFileCountThreshold {
		w.portal += leaf.AdjustmentPortalKnowledgeBoost
		w.skills -= leaf.AdjustmentPortalKnowledgeBoost
	}
	w = normalizedWeights(w)
	ratioFloors := leaf.SectionWeightRatioFloors()
	w.system = math.Max(w.system, ratioFloors[sectionKeySystem])
	w.plan = math.Max(w.plan, ratioFloors[sectionKeyPlan])
	return normalizedWeights(w)
}

// normalizedWeights divides each weight by the sum and rounds to four decimals.
// It does nothing when the sum is within the epsilon of one.
func normalizedWeights(w sectionWeights) sectionWeights {
	sum := w.sum()
	if math.Abs(sum-1.0) <= leaf.AdjustmentEpsilon {
		return w
	}
	return sectionWeights{
		system: toFixedFour(w.system / sum), plan: toFixedFour(w.plan / sum), portal: toFixedFour(w.portal / sum),
		memory: toFixedFour(w.memory / sum), skills: toFixedFour(w.skills / sum),
		loopHistory: toFixedFour(w.loopHistory / sum),
	}
}

// toFixedFour rounds a value to four decimals the way the reference does. It rounds the exact binary value
// half up and returns the nearest double of the decimal result.
func toFixedFour(value float64) float64 {
	if value < 0 {
		return -toFixedFour(-value)
	}
	exact := new(big.Rat).SetFloat64(value)
	if exact == nil {
		return value
	}
	scaled := exact.Mul(exact, big.NewRat(weightRounding, 1))
	scaled.Add(scaled, big.NewRat(1, halfDenominator))
	whole := new(big.Int).Div(scaled.Num(), scaled.Denom())
	rounded, _ := new(big.Rat).SetFrac(whole, big.NewInt(weightRounding)).Float64()
	return rounded
}

// ContextBudgetExceededError reports that the estimated tokens exceed the context window of a model.
type ContextBudgetExceededError struct {
	Message          string
	Model            string
	ContextWindow    int
	EstimatedTokens  int
	SectionBreakdown map[string]int
}

// Name returns the kind name of the error.
func (*ContextBudgetExceededError) Name() string { return "ContextBudgetExceededError" }

// Error returns the message.
func (e *ContextBudgetExceededError) Error() string { return e.Message }

// Is reports whether target is a ContextBudgetExceededError.
func (*ContextBudgetExceededError) Is(target error) bool {
	_, ok := target.(*ContextBudgetExceededError)
	return ok
}
