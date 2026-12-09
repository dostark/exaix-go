package schemas

const (
	// Config keys.
	keyTimeoutSec           = "timeout_sec"
	keyMaxIterations        = "max_iterations"
	keyInjectAciDocs        = "inject_aci_docs"
	keyAciDocPromptMaxChars = "aci_doc_prompt_max_chars"
	keyConvergence          = "convergence"
	keyToolsEnabled         = "tools_enabled"
	keyMaxToolRounds        = "max_tool_rounds"
	keyMaxToolResultTokens  = "max_tool_result_tokens"
	keyMaxToolCallsPerRound = "max_tool_calls_per_round"
	keyPlanningImage        = "image"

	// Defaults.
	defaultPlanningToolsEnabled = false

	// Agents.
	defaultAgentAciMaxChars   = 12000
	minAgentAciMaxChars       = 1000
	maxAgentAciMaxChars       = 50000
	defaultAgentMaxIterations = 10
	maxAgentIterations        = 100
	defaultAgentTimeoutSec    = 60
	minAgentTimeoutSec        = 1
	maxAgentTimeoutSec        = 300

	// Planning.
	defaultPlanningMaxCallsRound = 3
	maxPlanningMaxCalls          = 20

	// Convergence.
	keyQualityExitThreshold     = "quality_exit_threshold"
	keyMinImprovementDelta      = "min_improvement_delta"
	keyOscillationWindow        = "oscillation_window"
	keyBaseMaxIterations        = "base_max_iterations"
	keyComplexityScaleFactor    = "complexity_scale_factor"
	keyAbsoluteMaxIterations    = "absolute_max_iterations"
	keyScoreEveryNIterations    = "score_every_n_iterations"
	defaultConvergenceQuality   = 85
	maxConvergenceQuality       = 100
	defaultConvergenceDelta     = 3
	maxConvergenceDelta         = 20
	defaultConvergenceWindow    = 2
	minConvergenceWindow        = 2
	maxConvergenceWindow        = 4
	defaultConvergenceScale     = 1.0
	maxConvergenceScale         = 3
	defaultConvergenceAbsolute  = 12
	maxConvergenceAbsolute      = 20
	defaultConvergenceScoreN    = 1
	maxConvergenceScoreN        = 5
	defaultPlanningMaxResTokens = 2000
	minPlanningMaxResTokens     = 256
	maxPlanningMaxResTokens     = 50000
	defaultPlanningMaxRounds    = 2
	minPlanningMaxRounds        = 1
	maxPlanningMaxRounds        = 10
)

func defaultAgentsConfig() AgentsConfig {
	return AgentsConfig{
		DefaultModel:         defaultAgentModelName,
		TimeoutSec:           defaultAgentTimeoutSec,
		MaxIterations:        defaultAgentMaxIterations,
		InjectAciDocs:        false,
		AciDocPromptMaxChars: defaultAgentAciMaxChars,
		Convergence:          defaultAgentConvergenceConfig(),
	}
}

func defaultAgentConvergenceConfig() AgentConvergenceConfig {
	return AgentConvergenceConfig{
		QualityExitThreshold: defaultConvergenceQuality, MinImprovementDelta: defaultConvergenceDelta,
		OscillationWindow: defaultConvergenceWindow, BaseMaxIterations: defaultAgentMaxIterations,
		ComplexityScaleFactor: defaultConvergenceScale, AbsoluteMaxIterations: defaultConvergenceAbsolute,
		ScoreEveryNIterations: defaultConvergenceScoreN,
	}
}

func decodeAgentConvergenceConfig(
	val Value, out AgentConvergenceConfig, base Path, issues []Issue,
) (AgentConvergenceConfig, []Issue) {
	known := []string{
		keyQualityExitThreshold, keyMinImprovementDelta, keyOscillationWindow, keyBaseMaxIterations,
		keyComplexityScaleFactor, keyAbsoluteMaxIterations, keyScoreEveryNIterations,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.QualityExitThreshold, issues = optionalFloatDefault(
		kept, keyQualityExitThreshold, out.QualityExitThreshold, rangeFloat(0, maxConvergenceQuality), base, issues,
	)
	out.MinImprovementDelta, issues = optionalFloatDefault(
		kept, keyMinImprovementDelta, out.MinImprovementDelta, rangeFloat(0, maxConvergenceDelta), base, issues,
	)
	out.OscillationWindow, issues = optionalIntDefault(
		kept, keyOscillationWindow, out.OscillationWindow, rangeInt(minConvergenceWindow, maxConvergenceWindow),
		base, issues,
	)
	out.BaseMaxIterations, issues = optionalIntDefault(
		kept, keyBaseMaxIterations, out.BaseMaxIterations, rangeInt(1, maxAgentIterations), base, issues,
	)
	out.ComplexityScaleFactor, issues = optionalFloatDefault(
		kept, keyComplexityScaleFactor, out.ComplexityScaleFactor, rangeFloat(0, maxConvergenceScale), base, issues,
	)
	out.AbsoluteMaxIterations, issues = optionalIntDefault(
		kept, keyAbsoluteMaxIterations, out.AbsoluteMaxIterations, rangeInt(1, maxConvergenceAbsolute), base, issues,
	)
	out.ScoreEveryNIterations, issues = optionalIntDefault(
		kept, keyScoreEveryNIterations, out.ScoreEveryNIterations, rangeInt(1, maxConvergenceScoreN), base, issues,
	)
	return out, issues
}

func decodeAgentsConfig(val Value, fallback AgentsConfig, base Path, issues []Issue) (AgentsConfig, []Issue) {
	known := []string{
		keyDefaultModel, keyTimeoutSec, keyMaxIterations,
		keyInjectAciDocs, keyAciDocPromptMaxChars, keyConvergence,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.DefaultModel, issues = optionalStringDefault(kept, keyDefaultModel, out.DefaultModel, base, issues)
	out.TimeoutSec, issues = optionalFloatDefault(
		kept, keyTimeoutSec, out.TimeoutSec, rangeFloat(minAgentTimeoutSec, maxAgentTimeoutSec), base, issues,
	)
	out.MaxIterations, issues = optionalFloatDefault(
		kept, keyMaxIterations, out.MaxIterations, rangeFloat(1, maxAgentIterations), base, issues,
	)
	out.InjectAciDocs, issues = optionalBool(kept, keyInjectAciDocs, out.InjectAciDocs, base, issues)
	out.AciDocPromptMaxChars, issues = optionalFloatDefault(
		kept, keyAciDocPromptMaxChars, out.AciDocPromptMaxChars, rangeFloat(minAgentAciMaxChars, maxAgentAciMaxChars),
		base, issues,
	)
	out.Convergence, issues = decodeConfigBlock(
		kept, keyConvergence, out.Convergence, base, issues, decodeAgentConvergenceConfig,
	)
	return out, issues
}

func defaultPlanningConfig() PlanningConfig {
	return PlanningConfig{
		Image:                "",
		ToolsEnabled:         defaultPlanningToolsEnabled,
		MaxToolRounds:        defaultPlanningMaxRounds,
		MaxToolResultTokens:  defaultPlanningMaxResTokens,
		MaxToolCallsPerRound: defaultPlanningMaxCallsRound,
	}
}

func decodePlanningConfig(val Value, fallback PlanningConfig, base Path, issues []Issue) (PlanningConfig, []Issue) {
	known := []string{
		keyPlanningImage, keyToolsEnabled, keyMaxToolRounds, keyMaxToolResultTokens, keyMaxToolCallsPerRound,
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Image, issues = optionalStringDefault(kept, keyPlanningImage, out.Image, base, issues)
	out.ToolsEnabled, issues = optionalBool(kept, keyToolsEnabled, out.ToolsEnabled, base, issues)
	out.MaxToolRounds, issues = optionalFloatDefault(
		kept, keyMaxToolRounds, out.MaxToolRounds, rangeFloat(minPlanningMaxRounds, maxPlanningMaxRounds), base, issues,
	)
	out.MaxToolResultTokens, issues = optionalFloatDefault(
		kept, keyMaxToolResultTokens, out.MaxToolResultTokens,
		rangeFloat(minPlanningMaxResTokens, maxPlanningMaxResTokens), base, issues,
	)
	out.MaxToolCallsPerRound, issues = optionalFloatDefault(
		kept, keyMaxToolCallsPerRound, out.MaxToolCallsPerRound, rangeFloat(1, maxPlanningMaxCalls), base, issues,
	)
	return out, issues
}

// AgentsConfig holds the [agents] configuration block.
type AgentsConfig struct {
	DefaultModel         string
	TimeoutSec           float64
	MaxIterations        float64
	InjectAciDocs        bool
	AciDocPromptMaxChars float64
	Convergence          AgentConvergenceConfig
}

// AgentConvergenceConfig holds the [agents.convergence] reflexive-loop settings.
type AgentConvergenceConfig struct {
	QualityExitThreshold  float64
	MinImprovementDelta   float64
	OscillationWindow     int
	BaseMaxIterations     int
	ComplexityScaleFactor float64
	AbsoluteMaxIterations int
	ScoreEveryNIterations int
}

// PlanningConfig holds the [planning] configuration block.
type PlanningConfig struct {
	Image                string
	ToolsEnabled         bool
	MaxToolRounds        float64
	MaxToolResultTokens  float64
	MaxToolCallsPerRound float64
}
