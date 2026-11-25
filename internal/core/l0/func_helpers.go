package l0

import (
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

// DefaultContextItemDelimiter separates the context items that FitContextItems selects.
const DefaultContextItemDelimiter = "\n\n---\n\n"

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

// IsTrustedDogfoodCaller reports whether agentRole is a non-empty member of trustedAgentRoles.
func IsTrustedDogfoodCaller(agentRole string, trustedAgentRoles map[string]struct{}) bool {
	if agentRole == "" {
		return false
	}
	_, trusted := trustedAgentRoles[agentRole]
	return trusted
}

// EstimateTokens estimates the tokens of text from its length in UTF-16 code units and the character ratio.
func EstimateTokens(text string) int {
	length := utf16Length(text)
	return (length + leaf.TokenEstimationCharsPerToken - 1) / leaf.TokenEstimationCharsPerToken
}

// Tokenizer counts the tokens of a text for a model.
type Tokenizer interface {
	CountTokens(text, model string) (int, error)
}

// FitContextItemsResult is the selected items and the tokens that they use with their delimiters.
type FitContextItemsResult struct {
	Selected   []string
	UsedTokens int
}

// FitContextItems selects the items, in order, that fit budgetTokens with the delimiters between them.
// It skips an item that does not fit and never truncates one. A budget of zero selects nothing.
func FitContextItems(
	tokenizer Tokenizer, model string, items []string, budgetTokens int, delimiter string,
) (FitContextItemsResult, error) {
	if budgetTokens < 0 {
		return FitContextItemsResult{}, fmt.Errorf(
			"fitContextItems: budgetTokens must be a non-negative finite number, got %d", budgetTokens)
	}
	if budgetTokens == 0 || len(items) == 0 {
		return FitContextItemsResult{Selected: []string{}}, nil
	}
	delimiterTokens := 0
	if delimiter != "" {
		count, err := tokenizer.CountTokens(delimiter, model)
		if err != nil {
			return FitContextItemsResult{}, err
		}
		delimiterTokens = count
	}
	result := FitContextItemsResult{Selected: []string{}}
	for _, item := range items {
		itemTokens, err := tokenizer.CountTokens(item, model)
		if err != nil {
			return FitContextItemsResult{}, err
		}
		separator := 0
		if len(result.Selected) > 0 {
			separator = delimiterTokens
		}
		candidate := result.UsedTokens + separator + itemTokens
		if candidate > budgetTokens {
			continue
		}
		result.Selected = append(result.Selected, item)
		result.UsedTokens = candidate
	}
	return result, nil
}
