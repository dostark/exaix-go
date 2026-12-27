package schemas

import (
	"errors"
	"testing"
)

func TestReactConfigDefaultsAndBounds(t *testing.T) {
	t.Parallel()

	const table = "[system]\n[react]\n"
	defaults := ReactConfig{ToolResultHistoryMaxChars: 4000, Temperature: 0.1, MaxTokens: 8192}
	with := func(edit func(*ReactConfig)) ReactConfig {
		out := defaults
		edit(&out)
		return out
	}
	for source, want := range map[string]ReactConfig{
		"[system]\n": defaults,
		table:        defaults,
		table + "tool_result_history_max_chars = 200\n": with(func(c *ReactConfig) {
			c.ToolResultHistoryMaxChars = 200
		}),
		table + "tool_result_history_max_chars = 100000\n": with(func(c *ReactConfig) {
			c.ToolResultHistoryMaxChars = 100000
		}),
		table + "temperature = 0\n":     with(func(c *ReactConfig) { c.Temperature = 0 }),
		table + "temperature = 2.0\n":   with(func(c *ReactConfig) { c.Temperature = 2 }),
		table + "max_tokens = 100\n":    with(func(c *ReactConfig) { c.MaxTokens = 100 }),
		table + "max_tokens = 100000\n": with(func(c *ReactConfig) { c.MaxTokens = 100000 }),
	} {
		if got := mustDecodeConfig(t, []byte(source)).React; got != want {
			t.Errorf("react of %q = %+v, want %+v", source, got, want)
		}
	}
	for _, tt := range []struct{ line, path string }{
		{"tool_result_history_max_chars = 199", "react.tool_result_history_max_chars"},
		{"tool_result_history_max_chars = 100001", "react.tool_result_history_max_chars"},
		{"tool_result_history_max_chars = 500.5", "react.tool_result_history_max_chars"},
		{"temperature = -0.01", "react.temperature"},
		{"temperature = 2.01", "react.temperature"},
		{"temperature = nan", "react.temperature"},
		{`temperature = "0.1"`, "react.temperature"},
		{"max_tokens = 99", "react.max_tokens"},
		{"max_tokens = 100001", "react.max_tokens"},
		{"max_tokens = 8192.5", "react.max_tokens"},
		{"max_tool_calls = 100", "react"},
	} {
		_, err := DecodeConfig([]byte(table+tt.line+"\n"), DefaultLimits())
		invalid, ok := errors.AsType[*ValidationError](err)
		if !ok || len(invalid.Issues) != 1 || invalid.Issues[0].Path.String() != tt.path {
			t.Errorf("%s error = %v, want one issue at %s", tt.line, err, tt.path)
		}
	}
	if _, err := DecodeConfig([]byte("react = 1\n[system]\n"), DefaultLimits()); err == nil {
		t.Error("a react value that is not a table was accepted")
	}
}
