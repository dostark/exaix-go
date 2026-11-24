package schemas

import (
	"reflect"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const workflowConfigSchema = "config.ConfigSchema"

// TestDecodeConfigKeepsProviderAndWorkflowValues checks authored values of the provider and workflow sections.
// The generated reference test covers every leaf. This test names the contracts a reader looks up.
func TestDecodeConfigKeepsProviderAndWorkflowValues(t *testing.T) {
	t.Parallel()

	cfg := mustDecodeConfig(t, []byte(workflowConfigDoc))
	assertProviderValues(t, cfg)
	assertWorkflowValues(t, cfg)
}

const workflowConfigDoc = `
max_flow_retry_cost_usd = 1.5

[system]
root = "."

[provider_strategy.budgets]
openai = 2.5
anthropic = 0

[ai_retry]
max_attempts = 4

[ai_retry.providers.openai]
max_attempts = 2
backoff_base_ms = 500

[providers.openai]
cost_tier = "paid"
timeout_ms = 5000

[quality_gate.thresholds]
proceed = 80

[amendment]
on_timeout = "approve"

[budget]
cost_target_tokens_per_request = 6000

[agents.convergence]
oscillation_window = 3

[memory.embedding]
dimension = 1024
chunkSize = 10
`

func assertProviderValues(t *testing.T, cfg Config) {
	t.Helper()
	wantBudgets := map[string]float64{"openai": 2.5, "anthropic": 0}
	if !reflect.DeepEqual(cfg.ProviderStrategy.Budgets, wantBudgets) {
		t.Errorf("provider budgets = %v, want %v", cfg.ProviderStrategy.Budgets, wantBudgets)
	}
	wantRetry := AIRetryConfig{
		MaxAttempts: 4, BackoffBaseMs: defaultAIRetryBackoffBaseMs,
		TimeoutPerRequestMs: defaultAIRetryTimeoutPerReqMs, RetryAfterMaxMs: defaultAIRetryAfterMaxMs,
		Providers: map[string]AIRetryProviderOverride{"openai": {MaxAttempts: 2, BackoffBaseMs: 500}},
	}
	if !reflect.DeepEqual(cfg.AIRetry, wantRetry) {
		t.Errorf("ai_retry = %+v, want %+v", cfg.AIRetry, wantRetry)
	}
	wantProvider := ProviderOverride{CostTier: Set(leaf.ProviderCostTier("paid")), TimeoutMs: Set(5000.0)}
	if got := cfg.Providers["openai"]; !reflect.DeepEqual(got, wantProvider) {
		t.Errorf("providers.openai = %+v, want %+v", got, wantProvider)
	}
}

func assertWorkflowValues(t *testing.T, cfg Config) {
	t.Helper()
	if got := cfg.QualityGate.Thresholds; got != (QualityGateThresholds{Minimum: 20, Enrichment: 50, Proceed: 80}) {
		t.Errorf("quality gate thresholds = %+v, want the authored proceed value and the default others", got)
	}
	if cfg.Amendment.OnTimeout != "approve" || cfg.Amendment.ExpiryMs != defaultAmendmentExpiryMs {
		t.Errorf("amendment = %+v", cfg.Amendment)
	}
	if cfg.Budget == nil || cfg.Budget.CostTargetTokensPerRequest != Set(6000) {
		t.Errorf("budget = %+v, want the authored token target", cfg.Budget)
	}
	if cfg.MaxFlowRetryCostUSD != Set(1.5) {
		t.Errorf("max_flow_retry_cost_usd = %+v, want 1.5", cfg.MaxFlowRetryCostUSD)
	}
	got := cfg.Agents.Convergence
	if got.OscillationWindow != 3 || got.QualityExitThreshold != defaultConvergenceQuality {
		t.Errorf("agents.convergence = %+v", got)
	}
	embedding := cfg.Memory.Embedding
	if embedding == nil || embedding.Dimension != 1024 || embedding.ChunkSize != Set(10) ||
		embedding.Provider != leaf.ProviderOllama || embedding.Model != defaultEmbeddingModel {
		t.Errorf("memory.embedding = %+v", embedding)
	}
}

func TestDecodeConfigOmitsOptionalWorkflowSections(t *testing.T) {
	t.Parallel()

	cfg := mustDecodeConfig(t, []byte("[system]\nroot = \".\"\n"))
	if cfg.Budget != nil || cfg.Memory.Embedding != nil || !cfg.MaxFlowRetryCostUSD.IsAbsent() ||
		cfg.ProviderStrategy.Budgets != nil {
		t.Errorf("an omitted optional section must stay absent: %+v", cfg)
	}
}

// TestDecodeConfigRejectsInvalidWorkflowValues pins the issue path and code of each rejection. The paths
// come from the pinned TypeScript decoder.
func TestDecodeConfigRejectsInvalidWorkflowValues(t *testing.T) {
	t.Parallel()

	const head = "[system]\nroot = \".\"\n"
	cases := map[string]struct {
		toml string
		path string
		code IssueCode
	}{
		"provider budget negative": {
			head + "[provider_strategy.budgets]\nopenai = -1\n",
			"provider_strategy.budgets.openai", IssueTooSmall,
		},
		"retry attempts above limit": {
			head + "[ai_retry]\nmax_attempts = 11\n",
			"ai_retry.max_attempts", IssueTooBig,
		},
		"retry override incomplete": {
			head + "[ai_retry.providers.openai]\nmax_attempts = 2\n",
			"ai_retry.providers.openai.backoff_base_ms", IssueInvalidType,
		},
		"timeout override below": {
			head + "[ai_timeout.providers]\nopenai = 10\n",
			"ai_timeout.providers.openai", IssueTooSmall,
		},
		"provider cost tier": {
			head + "[providers.openai]\ncost_tier = \"gold\"\n",
			"providers.openai.cost_tier", IssueInvalidValue,
		},
		"provider rate limit zero": {
			head + "[providers.openai]\nrate_limit_rpm = 0\n",
			"providers.openai.rate_limit_rpm", IssueTooSmall,
		},
		"mock delay above limit": {
			head + "[mock]\ndelay_ms = 6000\n",
			"mock.delay_ms", IssueTooBig,
		},
		"rate limit calls zero": {
			head + "[rate_limiting]\nmax_calls_per_minute = 0\n",
			"rate_limiting.max_calls_per_minute", IssueTooSmall,
		},
		"quality gate mode": {
			head + "[quality_gate]\nmode = \"magic\"\n",
			"quality_gate.mode", IssueInvalidValue,
		},
		"quality gate threshold": {
			head + "[quality_gate.thresholds]\nproceed = 101\n",
			"quality_gate.thresholds.proceed", IssueTooBig,
		},
		"amendment timeout action": {
			head + "[amendment]\non_timeout = \"wait\"\n",
			"amendment.on_timeout", IssueInvalidValue,
		},
		"amendment expiry zero": {
			head + "[amendment]\nexpiryMs = 0\n",
			"amendment.expiryMs", IssueTooSmall,
		},
		"budget target below floor": {
			head + "[budget]\ncost_target_tokens_per_request = 100\n",
			"budget.cost_target_tokens_per_request", IssueTooSmall,
		},
		"flow retry cost negative": {
			"max_flow_retry_cost_usd = -0.5\n" + head,
			"max_flow_retry_cost_usd", IssueTooSmall,
		},
		"analysis threshold": {
			head + "[request_analysis]\nactionability_threshold = 101\n",
			"request_analysis.actionability_threshold", IssueTooBig,
		},
		"routing policy path empty": {
			head + "[routing]\npolicy_path = \"\"\n",
			"routing.policy_path", IssueTooSmall,
		},
		"tokenizer backend": {
			head + "[tokenizer]\nbackend = \"gpu\"\n",
			"tokenizer.backend", IssueInvalidValue,
		},
		"portal knowledge tokens": {
			head + "[portal_knowledge]\nmax_tokens = 99\n",
			"portal_knowledge.max_tokens", IssueTooSmall,
		},
		"portal knowledge mode": {
			head + "[portal_knowledge]\ndefault_mode = \"x\"\n",
			"portal_knowledge.default_mode", IssueInvalidValue,
		},
		"memory delay zero": {
			head + "[memory.auto_approve]\ndelay_hours = 0\n",
			"memory.auto_approve.delay_hours", IssueTooSmall,
		},
		"memory source unknown": {
			head + "[memory.auto_approve]\nsources_allowed = [\"BOGUS\"]\n",
			"memory.auto_approve.sources_allowed[0]", IssueInvalidValue,
		},
		"embedding dimension zero": {
			head + "[memory.embedding]\ndimension = 0\n",
			"memory.embedding.dimension", IssueTooSmall,
		},
		"embedding chunk above limit": {
			head + "[memory.embedding]\nchunkSize = 101\n",
			"memory.embedding.chunkSize", IssueTooBig,
		},
		"convergence window": {
			head + "[agents.convergence]\noscillation_window = 5\n",
			"agents.convergence.oscillation_window", IssueTooBig,
		},
		"execution flag type": {
			head + "[execution]\nnative_tools_enabled = \"yes\"\n",
			"execution.native_tools_enabled", IssueInvalidType,
		},
		"mcp default role type": {
			head + "[mcp_defaults]\nagent_role = 5\n",
			"mcp_defaults.agent_role", IssueInvalidType,
		},
		"endpoint value type": {
			head + "[ai_endpoints]\nopenai = 5\n",
			"ai_endpoints.openai", IssueInvalidType,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertValidationIssueAt(t, workflowConfigSchema, tc.toml, tc.path, tc.code)
		})
	}
}
