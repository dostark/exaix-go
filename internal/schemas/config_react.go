package schemas

import "github.com/dostark/exaix-go/internal/leaf"

const (
	keyReact                     = "react"
	keyToolResultHistoryMaxChars = "tool_result_history_max_chars"

	minReactResultChars = 200
	maxReactResultChars = 100000
	minReactTokens      = 100
	maxReactTokens      = 100000
	maxReactTemperature = 2.0
)

// ReactConfig holds the [react] section: the values of each model turn of an execution step.
type ReactConfig struct {
	ToolResultHistoryMaxChars int
	Temperature               float64
	MaxTokens                 int
}

func defaultReactConfig() ReactConfig {
	return ReactConfig{
		ToolResultHistoryMaxChars: leaf.ReactToolResultHistoryMax,
		Temperature:               leaf.ReactDefaultTemperature,
		MaxTokens:                 leaf.ReactDefaultMaxTokens,
	}
}

func decodeReactConfig(val Value, fallback ReactConfig, base Path, issues []Issue) (ReactConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(
		val, []string{keyToolResultHistoryMaxChars, keyTemperature, keyMaxTokens}, UnknownKeysStrict, base,
	)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.ToolResultHistoryMaxChars, issues = optionalIntDefault(
		kept, keyToolResultHistoryMaxChars, out.ToolResultHistoryMaxChars,
		rangeInt(minReactResultChars, maxReactResultChars), base, issues,
	)
	out.Temperature, issues = optionalFloatDefault(
		kept, keyTemperature, out.Temperature, rangeFloat(0, maxReactTemperature), base, issues,
	)
	out.MaxTokens, issues = optionalIntDefault(
		kept, keyMaxTokens, out.MaxTokens, rangeInt(minReactTokens, maxReactTokens), base, issues,
	)
	return out, issues
}
