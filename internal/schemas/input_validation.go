package schemas

import (
	"regexp"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyProviderField = "provider"
	keyTemperature2  = "temperature"
	keyBaseURL2      = "base_url"
	keyCompatible2   = "compatible"

	// Patterns.
	safeNamePattern     = `^[a-zA-Z0-9_-]+$`
	traceIDPattern      = `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`
	scriptTagPattern    = `(?is)<script[^>]*>.*?</script>`
	iframeTagPattern    = `(?is)<iframe[^>]*>.*?</iframe>`
	imageTagPattern     = `(?is)<img[^>]*>`
	badNameCharsPattern = `[<>:"|?*]`

	// Messages.
	msgTraceIDFormat   = "Invalid trace ID format"
	msgScriptTags      = "Script tags not allowed"
	msgIframeTags      = "Iframe tags not allowed"
	msgImageTags       = "Image tags not allowed"
	msgControlChars    = "Non-whitespace control characters not allowed"
	msgPathTraversal   = "Path traversal not allowed"
	msgSpecialChars    = "Special characters and control characters not allowed"
	msgModelRequired   = "Model is required for this provider"
	msgUnsupportedProv = "Provider must be a valid supported provider type"

	// Agents.
	maxAgentIDLength = 50

	// Other.
	maxModelNameLength   = 100
	maxModelTemperature  = 2
	minModelTimeoutMs    = 1000
	maxModelTimeoutMs    = 300000
	maxModelTokens       = 100000
	maxPlanContentLength = 50000
	maxUserRequestLength = 10000
	asciiDelete          = 127
	firstPrintableASCII  = 32

	// Portal context.
	// Input validation.
	maxPortalNameLength = 50
)

// ModelConfigMock holds the mock block of a validated model config.
type ModelConfigMock struct {
	Strategy     leaf.MockStrategy
	FixturesDir  Field[string]
	ErrorMessage Field[string]
	DelayMs      Field[int]
}

// ModelConfig is a model config that passed input validation.
type ModelConfig struct {
	Provider   string
	Model      Field[string]
	Temp       Field[float64]
	MaxTokens  Field[int]
	BaseURL    Field[string]
	TimeoutMs  Field[int]
	Mock       Field[ModelConfigMock]
	Compatible Field[CompatibleChatOverride]
}

func registerInputValidationDecoders(registry map[string]Decoder) {
	registry["input_validation.BlueprintNameSchema"] = stringRuleDecoder(blueprintNameIssues)
	registry["input_validation.PortalNameSchema"] = stringRuleDecoder(portalNameIssues)
	registry["input_validation.AgentIdSchema"] = stringRuleDecoder(agentIDIssues)
	registry["input_validation.TraceIdSchema"] = stringRuleDecoder(traceIDIssues)
	registry["input_validation.UserRequestSchema"] = stringRuleDecoder(userRequestIssues)
	registry["input_validation.PlanSchema"] = stringRuleDecoder(planTextIssues)
	registry["input_validation.ModelConfigSchema"] = structuredDecoder(decodeModelConfigValue)
}

// stringRuleDecoder builds a decoder for a bare JSON string that must pass check.
func stringRuleDecoder(check func(string, Path) []Issue) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeJSON(raw, limits)
		if err != nil {
			return nil, err
		}
		if val.Kind != KindString {
			return nil, &ValidationError{Issues: []Issue{{Code: IssueInvalidType, Message: msgExpectedString}}}
		}
		if issues := check(val.Text, nil); len(issues) > 0 {
			return nil, &ValidationError{Issues: issues}
		}
		return val.Text, nil
	}
}

func lengthIssues(s, label string, minLen, maxLen int, p Path) []Issue {
	n := utf16Length(s)
	switch {
	case n < minLen:
		return []Issue{{Path: p, Code: IssueTooSmall, Message: label + " cannot be empty"}}
	case n > maxLen:
		return []Issue{{Path: p, Code: IssueTooBig, Message: label + " too long (max " + itoa(maxLen) + " chars)"}}
	}
	return nil
}

func hasControlChars(s string, allowWhitespace bool) bool {
	for _, r := range s {
		whitespace := r == '\t' || r == '\n' || r == '\r'
		if r == asciiDelete || (r < firstPrintableASCII && (!allowWhitespace || !whitespace)) {
			return true
		}
	}
	return false
}

func safeNameIssues(s, label string, maxLen int, p Path) []Issue {
	issues := lengthIssues(s, label, 1, maxLen, p)
	if s != "" && !matchesPattern(safeNamePattern, s) {
		issues = append(issues, Issue{
			Path: p, Code: IssueInvalidString,
			Message: label + " can only contain letters, numbers, hyphens, and underscores",
		})
	}
	return issues
}

func blueprintNameIssues(s string, p Path) []Issue {
	issues := safeNameIssues(s, "Blueprint name", maxBlueprintNameLength, p)
	if strings.Contains(s, "..") {
		issues = append(issues, Issue{Path: p, Code: IssueCustom, Message: msgPathTraversal})
	}
	if matchesPattern(badNameCharsPattern, s) || hasControlChars(s, false) {
		issues = append(issues, Issue{Path: p, Code: IssueCustom, Message: msgSpecialChars})
	}
	return issues
}

func portalNameIssues(s string, p Path) []Issue {
	return safeNameIssues(s, "Portal name", maxPortalNameLength, p)
}

func agentIDIssues(s string, p Path) []Issue {
	issues := safeNameIssues(s, "Agent ID", maxAgentIDLength, p)
	if strings.Contains(s, "..") {
		issues = append(issues, Issue{Path: p, Code: IssueCustom, Message: msgPathTraversal})
	}
	return issues
}

func traceIDIssues(s string, p Path) []Issue {
	if !matchesPattern(traceIDPattern, s) {
		return []Issue{{Path: p, Code: IssueInvalidString, Message: msgTraceIDFormat}}
	}
	return nil
}

func userRequestIssues(s string, p Path) []Issue {
	issues := lengthIssues(s, "Request", 1, maxUserRequestLength, p)
	for _, rule := range []struct{ pattern, message string }{
		{scriptTagPattern, msgScriptTags}, {iframeTagPattern, msgIframeTags}, {imageTagPattern, msgImageTags},
	} {
		if regexp.MustCompile(rule.pattern).MatchString(s) {
			issues = append(issues, Issue{Path: p, Code: IssueCustom, Message: rule.message})
		}
	}
	if hasControlChars(s, true) {
		issues = append(issues, Issue{Path: p, Code: IssueCustom, Message: msgControlChars})
	}
	return issues
}

func planTextIssues(s string, p Path) []Issue {
	issues := lengthIssues(s, "Plan", 1, maxPlanContentLength, p)
	if regexp.MustCompile(scriptTagPattern).MatchString(s) {
		issues = append(issues, Issue{Path: p, Code: IssueCustom, Message: msgScriptTags})
	}
	if hasControlChars(s, true) {
		issues = append(issues, Issue{Path: p, Code: IssueCustom, Message: msgControlChars})
	}
	return issues
}

func isSupportedProvider(raw string) bool {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if _, err := leaf.ParseProviderType(normalized); err == nil {
		return true
	}
	return strings.HasPrefix(normalized, "gpt-") || strings.HasPrefix(normalized, "llama")
}

func decodeModelConfigMockValue(val Value, base Path) (ModelConfigMock, error) {
	known := []string{keyStrategy, keyFixturesDir, keyErrorMessage, keyDelayMs}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ModelConfigMock{}, &ValidationError{Issues: issues}
	}
	var out ModelConfigMock
	out.Strategy, issues = requireEnum(kept, keyStrategy, leaf.ParseMockStrategy, base, issues)
	out.FixturesDir, issues = optionalStringField(kept, keyFixturesDir, base, issues)
	out.ErrorMessage, issues = optionalStringField(kept, keyErrorMessage, base, issues)
	out.DelayMs, issues = optionalIntField(kept, keyDelayMs, minInt(1), base, issues)
	if len(issues) > 0 {
		return ModelConfigMock{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeModelConfigValue(val Value, base Path) (ModelConfig, error) {
	known := []string{
		keyProviderField, keyModel, keyTemperature2, keyMaxTokens, keyBaseURL2, keyTimeoutMs, keyMock, keyCompatible2,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ModelConfig{}, &ValidationError{Issues: issues}
	}
	var out ModelConfig
	out.Provider, issues = requireString(kept, keyProviderField, base, issues)
	if out.Provider != "" && !isSupportedProvider(out.Provider) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyProviderField)), Code: IssueCustom, Message: msgUnsupportedProv,
		})
	}
	out.Model, issues = optionalBounded(kept, keyModel, 1, maxModelNameLength, base, issues)
	out.Temp, issues = optionalFloatField(kept, keyTemperature2, rangeFloat(0, maxModelTemperature), base, issues)
	out.MaxTokens, issues = optionalIntField(kept, keyMaxTokens, rangeInt(1, maxModelTokens), base, issues)
	out.BaseURL, issues = optionalURLField(kept, keyBaseURL2, base, issues)
	out.TimeoutMs, issues = optionalIntField(
		kept, keyTimeoutMs, rangeInt(minModelTimeoutMs, maxModelTimeoutMs), base, issues,
	)
	out.Mock, issues = optionalDecoded(kept, keyMock, base, decodeModelConfigMockValue, issues)
	out.Compatible, issues = optionalDecoded(kept, keyCompatible2, base, decodeCompatibleChatOverrideValue, issues)
	if len(issues) == 0 && !out.Model.IsSet() && out.Provider != string(leaf.ProviderOpenAIChat) {
		issues = append(
			issues, Issue{Path: base.Append(KeySeg(keyModel)), Code: IssueCustom, Message: msgModelRequired},
		)
	}
	if len(issues) > 0 {
		return ModelConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
