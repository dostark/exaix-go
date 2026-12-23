package l1

import "github.com/dostark/exaix-go/internal/schemas"

const (
	// BudgetCostTargetKey names the cost-target override key.
	BudgetCostTargetKey = "budget.cost_target_tokens_per_request"

	defaultCloudBudgetEnforcement = true
	defaultLocalBudgetEnforcement = true
)

// EffectiveBudgetPolicy is the resolved prompt-budget policy of one startup.
type EffectiveBudgetPolicy struct {
	// Cloud reports whether enforcement applies to cloud providers.
	Cloud bool
	// Local reports whether enforcement applies to local providers.
	Local bool
	// Enabled is the authored enforcement switch. It stays absent when the file omits it.
	Enabled schemas.Field[bool]
	// CostTargetTokens is the authored cost target.
	CostTargetTokens schemas.Field[int]
}

// ResolveEffectiveBudgetPolicy combines the [budget] section and the legacy camelCase section.
// Persisted config.db overrides are merged into schemas.Config before resolution.
func ResolveEffectiveBudgetPolicy(config schemas.Config) EffectiveBudgetPolicy {
	policy := EffectiveBudgetPolicy{Cloud: defaultCloudBudgetEnforcement, Local: defaultLocalBudgetEnforcement}
	if config.BudgetEnforcement != nil {
		policy.Cloud = config.BudgetEnforcement.Cloud
		policy.Local = config.BudgetEnforcement.Local
		policy.Enabled = config.BudgetEnforcement.Enabled
		policy.CostTargetTokens = config.BudgetEnforcement.CostTargetTokens
	}
	if config.Budget != nil && config.Budget.CostTargetTokensPerRequest.IsSet() {
		policy.CostTargetTokens = config.Budget.CostTargetTokensPerRequest
	}
	return policy
}
