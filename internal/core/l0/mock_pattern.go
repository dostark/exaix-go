package l0

import (
	"regexp"
	"strings"
)

// Kept pattern sources in RE2. A folded pattern is lower case and matches the ASCII-lowered prompt.
// That equals the kept case-insensitive match, because every kept pattern is ASCII.
// The line start class lists the kept line terminators, and the space class lists the kept white space.
const (
	mockLineStart = `(?:^|[\n\r\x{2028}\x{2029}])`
	mockSpace     = `[\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}` +
		`\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
	mockAmendmentSource  = `plan amendment specialist`
	mockDriftSource      = `simulate_drift_trigger|\(amended\)|corrected refactor|verify the fix`
	mockIntentSource     = `intent analyzer`
	mockToolsSource      = mockLineStart + `AVAILABLE TOOLS:`
	mockExecutionSource  = `executing a plan|performing step|action required:|step [0-9]+|execution context`
	mockImplementSource  = `implement|add|create`
	mockBugSource        = `fix|bug|error|issue`
	mockFallbackSource   = `.*`
	mockPlanMarkerSource = `executing a plan|performing step|action required:|execution context|current step:`
	mockFlowHeaderSource = mockLineStart + `##` + mockSpace + `+Step [0-9]+`
	mockWriteSource      = `write|create|add|implement|modify|update`
	mockReadSource       = `read|analyze|review|check`

	mockAgentRoleMarker      = "AGENT ROLE: "
	mockToolsMarker          = "AVAILABLE TOOLS:"
	mockIntentMarker         = "request intent analyzer"
	mockIntentAnalysisMarker = "intent analysis"
	mockExecutionContext     = "## Execution Context (SYSTEM CONTROLLED)"
	mockCorrectedRefactor    = "Corrected Refactor"
	mockVerifyTheFix         = "Verify the fix"
	mockAmendedMarker        = "(amended)"
)

// MockPattern is one kept pattern: an RE2 expression and the reply it builds from the prompt.
type MockPattern struct {
	Source string
	Expr   *regexp.Regexp
	// Fold matches the expression against the ASCII-lowered prompt.
	Fold  bool
	Reply func(prompt string) string
}

// DefaultMockPatterns returns the kept ordered pattern table. The last pattern matches every prompt.
func DefaultMockPatterns() []MockPattern {
	return []MockPattern{
		mockPattern(mockAmendmentSource, true, constantReply(mockAmendmentReply)),
		mockPattern(mockDriftSource, true, driftReply),
		mockPattern(mockIntentSource, true, constantReply(mockIntentReply)),
		mockPattern(mockToolsSource, false, constantReply(mockReactCompleteReply)),
		mockPattern(mockExecutionSource, true, executionReply),
		// The kept reply adds a drift marker, but the drift pattern above always takes such a prompt first.
		mockPattern(mockImplementSource, true, constantReply(mockImplementationReply)),
		mockPattern(mockBugSource, true, constantReply(mockBugFixReply)),
		mockPattern(mockFallbackSource, false, constantReply(mockFallbackReply)),
	}
}

func mockPattern(source string, fold bool, reply func(string) string) MockPattern {
	return MockPattern{Source: source, Expr: regexp.MustCompile(source), Fold: fold, Reply: reply}
}

func constantReply(reply string) func(string) string {
	return func(string) string { return reply }
}

// matchMockPattern returns the reply of the first matching pattern.
func matchMockPattern(patterns []MockPattern, prompt string) (string, bool) {
	lowered := asciiLower(prompt)
	for _, pattern := range patterns {
		subject := prompt
		if pattern.Fold {
			subject = lowered
		}
		if pattern.Expr.MatchString(subject) {
			return pattern.Reply(prompt), true
		}
	}
	return "", false
}

func asciiLower(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, text)
}

func foldedMatch(source, prompt string) bool {
	return regexp.MustCompile(source).MatchString(asciiLower(prompt))
}

func driftReply(prompt string) string {
	if strings.Contains(prompt, mockIntentMarker) || strings.Contains(prompt, mockIntentAnalysisMarker) {
		return mockDriftIntentReply
	}
	react := isMockReActPrompt(prompt)
	if !strings.Contains(prompt, mockExecutionContext) && !react {
		return mockDriftPlanningReply
	}
	amended := strings.Contains(prompt, mockCorrectedRefactor) || strings.Contains(prompt, mockVerifyTheFix) ||
		strings.Contains(prompt, mockAmendedMarker)
	switch {
	case react && amended:
		return mockDriftReactAmendedReply
	case react:
		return mockDriftReactReply
	case amended:
		return mockDriftExecutionAmendedReply
	default:
		return mockDriftExecutionReply
	}
}

func executionReply(prompt string) string {
	switch {
	case !foldedMatch(mockPlanMarkerSource, prompt) && regexp.MustCompile(mockFlowHeaderSource).MatchString(prompt):
		return mockFlowStepReply
	case isMockReActPrompt(prompt):
		return mockReactCompleteReply
	case foldedMatch(mockWriteSource, prompt):
		return mockExecutionWriteReply
	case foldedMatch(mockReadSource, prompt):
		return mockExecutionReadReply
	default:
		return mockExecutionGenericReply
	}
}

func isMockReActPrompt(prompt string) bool {
	return strings.Contains(prompt, mockAgentRoleMarker) && strings.Contains(prompt, mockToolsMarker)
}
