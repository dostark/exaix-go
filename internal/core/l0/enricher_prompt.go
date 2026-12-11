package l0

import (
	"fmt"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	enricherBodyPlaceholder   = "{body}"
	enricherIssuesPlaceholder = "{issues}"
)

// enricherPromptTemplate is the kept LLM enricher prompt. The body and the issue list replace their placeholders once.
const enricherPromptTemplate = `You are improving a task request to make it more actionable for an AI agent.

## Original Request

{body}

## Issues Found

{issues}

## Your Task

Rewrite the request body to be:

1. **Specific** — Include concrete requirements, not vague wishes
2. **Structured** — Use numbered lists or clear sections where appropriate
3. **Bounded** — Define what is in scope and what is not
4. **Testable** — Include acceptance criteria or expected outcomes
5. **Contextual** — Reference relevant files, APIs, or systems where known

## Rules

- Preserve the original intent exactly. Do not add requirements the user did not imply.
- Do not pad with unnecessary boilerplate.
- Do not add explanatory commentary — output ONLY the improved request body.

Respond with ONLY the improved request body text.`

// EnricherPrompt returns the kept enricher prompt with one literal substitution of the body and the issue list.
// Only template placeholders are replaced, so a body that holds a placeholder or a JavaScript replacement pattern
// stays literal (D-275-16).
func EnricherPrompt(body string, issues []schemas.RequestQualityIssue) string {
	beforeBody, rest, _ := strings.Cut(enricherPromptTemplate, enricherBodyPlaceholder)
	between, afterIssues, _ := strings.Cut(rest, enricherIssuesPlaceholder)
	return beforeBody + body + between + formatEnricherIssues(issues) + afterIssues
}

func formatEnricherIssues(issues []schemas.RequestQualityIssue) string {
	lines := make([]string, 0, len(issues))
	for index, issue := range issues {
		lines = append(lines, fmt.Sprintf("%d. [%s] %s\n   Suggestion: %s", index+1,
			strings.ToUpper(string(issue.Severity)), issue.Description, issue.Suggestion))
	}
	return strings.Join(lines, "\n")
}
