package l0

import (
	"slices"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

func writeToolNames() []string {
	return []string{string(leaf.ToolWriteFile), string(leaf.ToolGitCommit), string(leaf.ToolGitCreateBranch)}
}

// RequiresGitTracking reports whether the legacy capabilities or the permitted tools grant a write tool.
func RequiresGitTracking(capabilities, permittedTools []string) bool {
	return grantsWriteTool(capabilities) || grantsWriteTool(permittedTools)
}

func grantsWriteTool(tools []string) bool {
	writeTools := writeToolNames()
	return slices.ContainsFunc(tools, func(tool string) bool { return slices.Contains(writeTools, tool) })
}

// IsReadOnlyAgentCapabilities reports whether the capabilities and permitted tools grant no write tool.
func IsReadOnlyAgentCapabilities(capabilities, permittedTools []string) bool {
	return !RequiresGitTracking(capabilities, permittedTools)
}

// EstimateTokens estimates the tokens of text from its length and the character ratio.
func EstimateTokens(text string) int {
	length := utf8.RuneCountInString(text)
	return (length + leaf.TokenEstimationCharsPerToken - 1) / leaf.TokenEstimationCharsPerToken
}

// Tokenizer counts the tokens of a text for a model.
type Tokenizer interface {
	CountTokens(text, model string) (int, error)
}
