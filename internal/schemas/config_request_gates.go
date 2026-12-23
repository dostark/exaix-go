package schemas

import (
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyThreshold = "threshold"
)

const (
	keyCostTargetTokensPerRequest = "cost_target_tokens_per_request"
	keyAutoEnrich                 = "auto_enrich"
	keyBlockUnactionable          = "block_unactionable"
	keyMaxClarificationRound      = "max_clarification_rounds"
	keyThresholds                 = "thresholds"
	keyMinimum                    = "minimum"
	keyEnrichment                 = "enrichment"
	keyProceed                    = "proceed"
	keyExpiryMs                   = "expiryMs"
	keyHitlTimeoutMs              = "hitl_timeout_ms"
	keyOnTimeout                  = "on_timeout"
	keyActionabilityLevel         = "actionability_threshold"
	keyInferCriteria              = "infer_acceptance_criteria"
	keyPersistAnalysis            = "persist_analysis"
	keyBackend                    = "backend"
	keySummarizationModel         = "summarization_model"
	keyMilestoneStreaming         = "milestone_streaming_enabled"
	keyMilestoneJournalPath       = "milestone_journal_path"
	keyNativeToolsEnabled         = "native_tools_enabled"
	keyPolicyPath                 = "policy_path"
	keyExperimentSalt             = "experiment_salt"
	keyEnableDynamicRouting       = "enable_dynamic_routing"

	defaultQualityGateEnabled       = true
	defaultMaxClarificationRounds   = 5
	minMaxClarificationRounds       = 1
	maxMaxClarificationRounds       = 20
	defaultQualityGateMinimum       = 20
	defaultQualityGateEnrichment    = 50
	defaultQualityGateProceed       = 70
	maxQualityGateThreshold         = 100
	defaultAmendmentThreshold       = 60
	maxAmendmentThreshold           = 100
	defaultAmendmentExpiryMs        = 86400000
	defaultAmendmentHitlTimeoutMs   = 300000
	defaultAmendmentOnTimeout       = "abort"
	defaultRequestAnalysisThreshold = 60
	maxRequestAnalysisThreshold     = 100
	defaultRoutingPolicyPath        = ".exaix/routing.policy.yaml"
	defaultRoutingExperimentSalt    = "exaix-routing-experiments"
	defaultMilestoneStreaming       = true
)

// amendmentTimeoutActions lists the values that amendment.on_timeout accepts.
func amendmentTimeoutActions() []string { return []string{"abort", "reject", "approve"} }

// MCPDefaultsConfig holds the [mcp_defaults] configuration block.
type MCPDefaultsConfig struct {
	AgentRole string
}

// QualityGateThresholds holds the [quality_gate.thresholds] scores from 0 to 100.
type QualityGateThresholds struct {
	Minimum    int
	Enrichment int
	Proceed    int
}

// QualityGateConfig holds the [quality_gate] configuration block.
type QualityGateConfig struct {
	Enabled                bool
	Mode                   leaf.QualityGateMode
	AutoEnrich             bool
	BlockUnactionable      bool
	MaxClarificationRounds int
	Thresholds             QualityGateThresholds
}

// AmendmentConfig holds the [amendment] configuration block.
type AmendmentConfig struct {
	Enabled       bool
	Threshold     float64
	ExpiryMs      int
	HitlTimeoutMs int
	OnTimeout     string
}

// BudgetConfig holds the optional [budget] configuration block.
type BudgetConfig struct {
	CostTargetTokensPerRequest Field[int]
}

// RequestAnalysisConfig holds the [request_analysis] configuration block.
type RequestAnalysisConfig struct {
	Enabled                 bool
	Mode                    leaf.AnalysisMode
	ActionabilityThreshold  int
	InferAcceptanceCriteria bool
	PersistAnalysis         bool
}

// RoutingConfig holds the [routing] configuration block.
type RoutingConfig struct {
	Enabled              bool
	PolicyPath           string
	ExperimentSalt       string
	EnableDynamicRouting bool
}

// TokenizerConfig holds the [tokenizer] configuration block.
type TokenizerConfig struct {
	Backend leaf.TokenizerBackend
}

// ExecutionConfig holds the [execution] configuration block.
type ExecutionConfig struct {
	SummarizationModel        Field[string]
	MilestoneStreamingEnabled bool
	MilestoneJournalPath      Field[string]
	NativeToolsEnabled        bool
}

func defaultQualityGateConfig() QualityGateConfig {
	return QualityGateConfig{
		Enabled: defaultQualityGateEnabled, Mode: leaf.QualityGateHybrid, AutoEnrich: true,
		MaxClarificationRounds: defaultMaxClarificationRounds,
		Thresholds: QualityGateThresholds{
			Minimum: defaultQualityGateMinimum, Enrichment: defaultQualityGateEnrichment,
			Proceed: defaultQualityGateProceed,
		},
	}
}

func defaultAmendmentConfig() AmendmentConfig {
	return AmendmentConfig{
		Threshold: defaultAmendmentThreshold, ExpiryMs: defaultAmendmentExpiryMs,
		HitlTimeoutMs: defaultAmendmentHitlTimeoutMs, OnTimeout: defaultAmendmentOnTimeout,
	}
}

func defaultRequestAnalysisConfig() RequestAnalysisConfig {
	return RequestAnalysisConfig{
		Enabled: true, Mode: leaf.AnalysisModeHybrid, ActionabilityThreshold: defaultRequestAnalysisThreshold,
		InferAcceptanceCriteria: true, PersistAnalysis: true,
	}
}

func defaultTokenizerConfig() TokenizerConfig { return TokenizerConfig{Backend: leaf.TokenizerAuto} }

func defaultExecutionConfig() ExecutionConfig {
	return ExecutionConfig{MilestoneStreamingEnabled: defaultMilestoneStreaming}
}

func defaultRoutingConfig() RoutingConfig {
	return RoutingConfig{
		Enabled: true, PolicyPath: defaultRoutingPolicyPath, ExperimentSalt: defaultRoutingExperimentSalt,
	}
}

func decodeMCPDefaultsConfig(
	val Value, out MCPDefaultsConfig, base Path, issues []Issue,
) (MCPDefaultsConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyAgentRole}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.AgentRole, issues = optionalStringDefault(kept, keyAgentRole, out.AgentRole, base, issues)
	return out, issues
}

func decodeQualityGateConfig(
	val Value, out QualityGateConfig, base Path, issues []Issue,
) (QualityGateConfig, []Issue) {
	known := []string{
		keyEnabled, keyMode, keyAutoEnrich, keyBlockUnactionable, keyMaxClarificationRound, keyThresholds,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.Mode, issues = optionalEnumDefault(kept, keyMode, out.Mode, leaf.ParseQualityGateMode, base, issues)
	out.AutoEnrich, issues = optionalBool(kept, keyAutoEnrich, out.AutoEnrich, base, issues)
	out.BlockUnactionable, issues = optionalBool(kept, keyBlockUnactionable, out.BlockUnactionable, base, issues)
	out.MaxClarificationRounds, issues = optionalIntDefault(
		kept, keyMaxClarificationRound, out.MaxClarificationRounds,
		rangeInt(minMaxClarificationRounds, maxMaxClarificationRounds), base, issues,
	)
	out.Thresholds, issues = decodeConfigBlock(
		kept, keyThresholds, out.Thresholds, base, issues, decodeQualityThresholds,
	)
	return out, issues
}

func decodeQualityThresholds(
	val Value, out QualityGateThresholds, base Path, issues []Issue,
) (QualityGateThresholds, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyMinimum, keyEnrichment, keyProceed}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	bounds := rangeInt(0, maxQualityGateThreshold)
	out.Minimum, issues = optionalIntDefault(kept, keyMinimum, out.Minimum, bounds, base, issues)
	out.Enrichment, issues = optionalIntDefault(kept, keyEnrichment, out.Enrichment, bounds, base, issues)
	out.Proceed, issues = optionalIntDefault(kept, keyProceed, out.Proceed, bounds, base, issues)
	return out, issues
}

func decodeAmendmentConfig(val Value, out AmendmentConfig, base Path, issues []Issue) (AmendmentConfig, []Issue) {
	known := []string{keyEnabled, keyThreshold, keyExpiryMs, keyHitlTimeoutMs, keyOnTimeout}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.Threshold, issues = optionalFloatDefault(
		kept, keyThreshold, out.Threshold, rangeFloat(0, maxAmendmentThreshold), base, issues,
	)
	out.ExpiryMs, issues = optionalIntDefault(kept, keyExpiryMs, out.ExpiryMs, minInt(1), base, issues)
	out.HitlTimeoutMs, issues = optionalIntDefault(kept, keyHitlTimeoutMs, out.HitlTimeoutMs, minInt(1), base, issues)
	out.OnTimeout, issues = optionalStringDefault(kept, keyOnTimeout, out.OnTimeout, base, issues)
	if v, ok := kept[keyOnTimeout]; ok && v.Kind == KindString && !slices.Contains(amendmentTimeoutActions(), v.Text) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyOnTimeout)), Code: IssueInvalidValue,
			Message: "expected one of " + strings.Join(amendmentTimeoutActions(), ", "),
		})
	}
	return out, issues
}

func decodeBudgetConfigValue(val Value, base Path) (BudgetConfig, error) {
	kept, issues := decodeObjectKeys(val, []string{keyCostTargetTokensPerRequest}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return BudgetConfig{}, &ValidationError{Issues: issues}
	}
	var out BudgetConfig
	out.CostTargetTokensPerRequest, issues = optionalIntField(
		kept, keyCostTargetTokensPerRequest, minInt(minCostTargetTokensPerRequest), base, issues,
	)
	if len(issues) > 0 {
		return BudgetConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequestAnalysisConfig(
	val Value, out RequestAnalysisConfig, base Path, issues []Issue,
) (RequestAnalysisConfig, []Issue) {
	known := []string{keyEnabled, keyMode, keyActionabilityLevel, keyInferCriteria, keyPersistAnalysis}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.Mode, issues = optionalEnumDefault(kept, keyMode, out.Mode, leaf.ParseAnalysisMode, base, issues)
	out.ActionabilityThreshold, issues = optionalIntDefault(
		kept, keyActionabilityLevel, out.ActionabilityThreshold, rangeInt(0, maxRequestAnalysisThreshold), base, issues,
	)
	out.InferAcceptanceCriteria, issues = optionalBool(
		kept, keyInferCriteria, out.InferAcceptanceCriteria, base, issues,
	)
	out.PersistAnalysis, issues = optionalBool(kept, keyPersistAnalysis, out.PersistAnalysis, base, issues)
	return out, issues
}

func decodeRoutingConfig(val Value, out RoutingConfig, base Path, issues []Issue) (RoutingConfig, []Issue) {
	known := []string{keyEnabled, keyPolicyPath, keyExperimentSalt, keyEnableDynamicRouting}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.PolicyPath, issues = optionalNonEmptyString(kept, keyPolicyPath, out.PolicyPath, base, issues)
	out.ExperimentSalt, issues = optionalNonEmptyString(kept, keyExperimentSalt, out.ExperimentSalt, base, issues)
	out.EnableDynamicRouting, issues = optionalBool(
		kept, keyEnableDynamicRouting, out.EnableDynamicRouting, base, issues,
	)
	return out, issues
}

func decodeTokenizerConfig(val Value, out TokenizerConfig, base Path, issues []Issue) (TokenizerConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyBackend}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.Backend, issues = optionalEnumDefault(kept, keyBackend, out.Backend, leaf.ParseTokenizerBackend, base, issues)
	return out, issues
}

func decodeExecutionConfig(val Value, out ExecutionConfig, base Path, issues []Issue) (ExecutionConfig, []Issue) {
	known := []string{keySummarizationModel, keyMilestoneStreaming, keyMilestoneJournalPath, keyNativeToolsEnabled}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.SummarizationModel, issues = optionalStringField(kept, keySummarizationModel, base, issues)
	out.MilestoneStreamingEnabled, issues = optionalBool(
		kept, keyMilestoneStreaming, out.MilestoneStreamingEnabled, base, issues,
	)
	out.MilestoneJournalPath, issues = optionalStringField(kept, keyMilestoneJournalPath, base, issues)
	out.NativeToolsEnabled, issues = optionalBool(kept, keyNativeToolsEnabled, out.NativeToolsEnabled, base, issues)
	return out, issues
}
