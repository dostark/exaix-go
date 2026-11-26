package l1

import "github.com/dostark/exaix-go/internal/schemas"

const (
	// BudgetCostTargetKey names the cost-target override key.
	BudgetCostTargetKey = "budget.cost_target_tokens_per_request"

	defaultCloudBudgetEnforcement = true
	defaultLocalBudgetEnforcement = true
)

// BudgetOverrideReader reads one persisted configuration override.
// Stage 4 supplies the store; this phase exercises the reader with a fake.
type BudgetOverrideReader interface {
	// GetInt returns the override value and whether the key is present.
	GetInt(key string) (int, bool)
}

// EffectiveBudgetPolicy is the resolved prompt-budget policy of one startup.
type EffectiveBudgetPolicy struct {
	// Cloud reports whether enforcement applies to cloud providers.
	Cloud bool
	// Local reports whether enforcement applies to local providers.
	Local bool
	// Enabled is the authored enforcement switch. It stays absent when the file omits it.
	Enabled schemas.Field[bool]
	// CostTargetTokens is the authored cost target. The override wins over the file.
	CostTargetTokens schemas.Field[int]
}

// ResolveEffectiveBudgetPolicy combines the file, the legacy section and the override reader.
// The override wins over [budget], which wins over the legacy camelCase field.
func ResolveEffectiveBudgetPolicy(config schemas.Config, overrides BudgetOverrideReader) EffectiveBudgetPolicy {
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
	if overrides != nil {
		if value, found := overrides.GetInt(BudgetCostTargetKey); found {
			policy.CostTargetTokens = schemas.Set(value)
		}
	}
	return policy
}
