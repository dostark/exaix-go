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
	defaultPlanningMaxResTokens  = 2000
	minPlanningMaxResTokens      = 256
	maxPlanningMaxResTokens      = 50000
	defaultPlanningMaxRounds     = 2
	minPlanningMaxRounds         = 1
	maxPlanningMaxRounds         = 10
)

func defaultAgentsConfig() AgentsConfig {
	return AgentsConfig{
		DefaultModel:         defaultAgentModelName,
		TimeoutSec:           defaultAgentTimeoutSec,
		MaxIterations:        defaultAgentMaxIterations,
		InjectAciDocs:        false,
		AciDocPromptMaxChars: defaultAgentAciMaxChars,
	}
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
	out.TimeoutSec, issues = optionalIntDefault(
		kept, keyTimeoutSec, out.TimeoutSec, rangeInt(minAgentTimeoutSec, maxAgentTimeoutSec), base, issues,
	)
	out.MaxIterations, issues = optionalIntDefault(
		kept, keyMaxIterations, out.MaxIterations, rangeInt(1, maxAgentIterations), base, issues,
	)
	out.InjectAciDocs, issues = optionalBool(kept, keyInjectAciDocs, out.InjectAciDocs, base, issues)
	out.AciDocPromptMaxChars, issues = optionalIntDefault(
		kept, keyAciDocPromptMaxChars, out.AciDocPromptMaxChars, rangeInt(minAgentAciMaxChars, maxAgentAciMaxChars),
		base, issues,
	)
	return out, issues
}

func defaultPlanningConfig() PlanningConfig {
	return PlanningConfig{
		ToolsEnabled:         defaultPlanningToolsEnabled,
		MaxToolRounds:        defaultPlanningMaxRounds,
		MaxToolResultTokens:  defaultPlanningMaxResTokens,
		MaxToolCallsPerRound: defaultPlanningMaxCallsRound,
	}
}

func decodePlanningConfig(val Value, fallback PlanningConfig, base Path, issues []Issue) (PlanningConfig, []Issue) {
	known := []string{keyToolsEnabled, keyMaxToolRounds, keyMaxToolResultTokens, keyMaxToolCallsPerRound}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.ToolsEnabled, issues = optionalBool(kept, keyToolsEnabled, out.ToolsEnabled, base, issues)
	out.MaxToolRounds, issues = optionalIntDefault(
		kept, keyMaxToolRounds, out.MaxToolRounds, rangeInt(minPlanningMaxRounds, maxPlanningMaxRounds), base, issues,
	)
	out.MaxToolResultTokens, issues = optionalIntDefault(
		kept, keyMaxToolResultTokens, out.MaxToolResultTokens,
		rangeInt(minPlanningMaxResTokens, maxPlanningMaxResTokens), base, issues,
	)
	out.MaxToolCallsPerRound, issues = optionalIntDefault(
		kept, keyMaxToolCallsPerRound, out.MaxToolCallsPerRound, rangeInt(1, maxPlanningMaxCalls), base, issues,
	)
	return out, issues
}

// AgentsConfig holds the [agents] configuration block.
type AgentsConfig struct {
	DefaultModel         string
	TimeoutSec           int
	MaxIterations        int
	InjectAciDocs        bool
	AciDocPromptMaxChars int
}

// PlanningConfig holds the [planning] configuration block.
type PlanningConfig struct {
	ToolsEnabled         bool
	MaxToolRounds        int
	MaxToolResultTokens  int
	MaxToolCallsPerRound int
}
