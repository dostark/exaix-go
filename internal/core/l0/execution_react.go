package l0

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	sanitizedMarker              = "[REMOVED]"
	codeFence                    = "```"
	tomlFenceOpen                = "```toml"
	reactActionListKey           = "actions"
	reactActionToolKey           = "tool"
	reactActionParamsKey         = "params"
	reactActionDescription       = "description"
	reactParamsErrorMessage      = "ReAct action params must be an object"
	reactDescriptionErrorMessage = "ReAct action description must be a string"
	reactTOMLBlockErrorMessage   = "invalid TOML action block"
	reactActionIssueCapacity     = 3
)

const (
	executionReactInstructions = "INSTRUCTIONS:\n" +
		"1. Reason about the current state.\n" +
		"2. If you need more information or need to make changes, output one or more tool calls.\n" +
		"3. If the task is finished, output \"" + leaf.ReactStatusComplete +
		"\" and provide a summary of changes.\n" +
		"4. Output your thought process preceded by \"" + leaf.ReactThoughtPrefix + "\".\n\n" +
		"AVAILABLE TOOLS:\n"
	executionToolSelectionGuidelines = "\n\nTOOL SELECTION GUIDELINES:\n" +
		"- For reading files or searching code: use read_file, search_text, or search_files.\n" +
		"- For creating NEW files or overwriting entire files: use write_file.\n" +
		"- For small targeted edits (fixing bugs, null-guard fixes): prefer patch_file over write_file.\n" +
		"- For shell commands: use run_command only when no specialized tool exists for your task."
	executionReactFormatSpec = "\n\nFORMAT:\n" +
		leaf.ReactThoughtPrefix + "[Your reasoning]\n" +
		"```toml\n" +
		"[[actions]]\n" +
		"tool = \"[tool_name]\"\n" +
		"[actions.params]\n" +
		"[param_name] = [value]\n" +
		"```\n\n" +
		"OR\n\n" +
		leaf.ReactStatusComplete + "\n" +
		leaf.ReactSummaryPrefix + "[What was done]"
)

var (
	reactHeadingInjectionPattern = regexp.MustCompile(
		`(?i)##[` + jsSpaceClass + `]*(?:system|instructions|ignore|important)`,
	)
	reactPreviousInstructionsPattern = regexp.MustCompile(`(?i)ignore (?:all )?previous instructions`)
	reactSystemPromptPattern         = regexp.MustCompile(`(?i)ignore (?:all )?system prompts?`)
	reactMetaPattern                 = regexp.MustCompile(`(?is)<META>.*?</META>`)
	reactYouAreNowPattern            = regexp.MustCompile(`(?i)you are now`)
	reactNewInstructionsPattern      = regexp.MustCompile(`(?i)new instructions?:`)
)

// ReactAction is one validated action of a ReAct model reply.
type ReactAction struct {
	Tool        string
	Params      ToolParams
	Description *string
}

// ReactResponse is the parsed thought, actions, completion flag and parse errors of one reply.
type ReactResponse struct {
	Thought        string
	ThoughtPresent bool
	Actions        []ReactAction
	IsComplete     bool
	ParseErrors    []string
}

// HistoryEntry is one line of ReAct loop history.
type HistoryEntry struct {
	Role    string
	Content string
}

// PromptInput carries the trusted inputs of one core execution prompt.
type PromptInput struct {
	SystemPrompt, Role, Capabilities string
	Request, Plan                    string
	Portal, TraceID                  string
	History                          []HistoryEntry
	VisibleTools                     []string
}

// ExecutionPromptError reports an execution prompt that has no valid form.
type ExecutionPromptError struct {
	Reason string
}

// Error returns the refusal reason.
func (e *ExecutionPromptError) Error() string { return e.Reason }

func reactToolValidationMessage() string {
	return "tool must be one of " + strings.Join(CoreExecutionToolNames(), ", ")
}

// ParseReActResponse parses one model reply into its thought, validated actions and completion flag.
func ParseReActResponse(response string) ReactResponse {
	thought, present := reactThought(response)
	var actions []ReactAction
	var parseErrors []string
	for _, block := range reactTOMLBlocks(response) {
		trimmed := jsTrim(block)
		if trimmed == "" {
			continue
		}
		root, err := schemas.DecodeTOML([]byte(trimmed), schemas.DefaultLimits())
		if err != nil {
			parseErrors = append(parseErrors, reactTOMLBlockErrorMessage)
			continue
		}
		if root.Kind != schemas.KindMap {
			continue
		}
		rawActions, ok := root.Fields[reactActionListKey]
		if !ok || rawActions.Kind != schemas.KindList {
			continue
		}
		for _, rawAction := range rawActions.Items {
			action, ok := parseReactActionValue(rawAction, &parseErrors)
			if ok {
				actions = append(actions, action)
			}
		}
	}
	return ReactResponse{
		Thought:        thought,
		ThoughtPresent: present,
		Actions:        actions,
		IsComplete:     strings.Contains(response, leaf.ReactStatusComplete),
		ParseErrors:    parseErrors,
	}
}

func reactThought(response string) (string, bool) {
	_, rest, found := strings.Cut(response, leaf.ReactThoughtPrefix)
	if !found {
		return "", false
	}
	end := len(rest)
	if index := strings.Index(rest, tomlFenceOpen); index >= 0 && index < end {
		end = index
	}
	if index := strings.Index(rest, leaf.ReactStatusComplete); index >= 0 && index < end {
		end = index
	}
	return jsTrim(rest[:end]), true
}

func reactTOMLBlocks(response string) []string {
	var blocks []string
	for offset := 0; offset < len(response); {
		start := strings.Index(response[offset:], tomlFenceOpen)
		if start < 0 {
			break
		}
		contentStart := offset + start + len(tomlFenceOpen)
		end := strings.Index(response[contentStart:], codeFence)
		if end < 0 {
			break
		}
		blocks = append(blocks, response[contentStart:contentStart+end])
		offset = contentStart + end + len(codeFence)
	}
	return blocks
}

func parseReactActionValue(value schemas.Value, parseErrors *[]string) (ReactAction, bool) {
	if value.Kind != schemas.KindMap {
		*parseErrors = append(*parseErrors, "ReAct action is not an object")
		return ReactAction{}, false
	}
	issues := make([]string, 0, reactActionIssueCapacity)
	tool := ""
	toolValue, hasTool := value.Fields[reactActionToolKey]
	if !hasTool || toolValue.Kind != schemas.KindString {
		issues = append(issues, reactToolValidationMessage())
	} else {
		tool = toolValue.Text
		if _, ok := coreExecutionToolByName(tool); !ok {
			issues = append(issues, reactToolValidationMessage())
		}
	}
	params := ToolParams{}
	paramsValue, hasParams := value.Fields[reactActionParamsKey]
	switch {
	case !hasParams || paramsValue.Kind == schemas.KindNull:
	case paramsValue.Kind != schemas.KindMap:
		issues = append(issues, reactParamsErrorMessage)
	default:
		params, issues = parseReactActionParams(paramsValue, issues)
	}
	var description *string
	if descriptionValue, ok := value.Fields[reactActionDescription]; ok {
		if descriptionValue.Kind != schemas.KindString {
			issues = append(issues, reactDescriptionErrorMessage)
		} else {
			text := descriptionValue.Text
			description = &text
		}
	}
	if len(issues) > 0 {
		*parseErrors = append(*parseErrors, strings.Join(issues, "; "))
		return ReactAction{}, false
	}
	return ReactAction{Tool: tool, Params: params, Description: description}, true
}

func parseReactActionParams(
	paramsValue schemas.Value,
	issues []string,
) (params ToolParams, nextIssues []string) {
	keys := make([]string, 0, len(paramsValue.Fields))
	for key := range paramsValue.Fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	params = make(ToolParams, 0, len(keys))
	for _, key := range keys {
		converted, err := planParamValueJSON(paramsValue.Fields[key])
		if err != nil {
			return nil, append(issues, reactParamsErrorMessage)
		}
		raw, err := json.Marshal(converted)
		if err != nil {
			return nil, append(issues, reactParamsErrorMessage)
		}
		params = append(params, ToolParam{Key: key, Value: json.RawMessage(raw)})
	}
	return params, issues
}

// SanitizeUserInput strips prompt-injection phrases, neutralizes code fences and caps the rune length.
// Invalid UTF-8 input is returned unchanged so a caller can refuse it.
func SanitizeUserInput(input string) string {
	if !utf8.ValidString(input) {
		return input
	}
	out := reactHeadingInjectionPattern.ReplaceAllString(input, sanitizedMarker)
	out = strings.ReplaceAll(out, codeFence, "~~~")
	out = reactPreviousInstructionsPattern.ReplaceAllString(out, sanitizedMarker)
	out = reactSystemPromptPattern.ReplaceAllString(out, sanitizedMarker)
	out = reactMetaPattern.ReplaceAllString(out, sanitizedMarker)
	out = reactYouAreNowPattern.ReplaceAllString(out, sanitizedMarker)
	out = reactNewInstructionsPattern.ReplaceAllString(out, sanitizedMarker)
	runes := []rune(out)
	if len(runes) > leaf.MaxUserInputLength {
		return string(runes[:leaf.MaxUserInputLength])
	}
	return out
}

func promptInputValidUTF8(in PromptInput) bool {
	if !utf8.ValidString(in.SystemPrompt) || !utf8.ValidString(in.Role) ||
		!utf8.ValidString(in.Capabilities) || !utf8.ValidString(in.Request) ||
		!utf8.ValidString(in.Plan) || !utf8.ValidString(in.Portal) ||
		!utf8.ValidString(in.TraceID) {
		return false
	}
	for _, entry := range in.History {
		if !utf8.ValidString(entry.Role) || !utf8.ValidString(entry.Content) {
			return false
		}
	}
	for _, tool := range in.VisibleTools {
		if !utf8.ValidString(tool) {
			return false
		}
	}
	return true
}

// BuildExecutionPrompt builds the core text-mode execution prompt for one model turn.
func BuildExecutionPrompt(in PromptInput) (string, error) {
	if !promptInputValidUTF8(in) {
		return "", &ExecutionPromptError{Reason: "execution prompt is not valid UTF-8"}
	}
	prompt := buildExecutionPromptHead(in) + buildExecutionInstructions(in)
	if !utf8.ValidString(prompt) {
		return "", &ExecutionPromptError{Reason: "execution prompt is not valid UTF-8"}
	}
	if len(prompt) > leaf.MaxPlanningPromptBytes {
		return "", &ExecutionPromptError{Reason: "execution prompt exceeds maximum bytes"}
	}
	return prompt, nil
}

func buildExecutionPromptHead(in PromptInput) string {
	var builder strings.Builder
	if in.SystemPrompt != "" {
		builder.WriteString(in.SystemPrompt)
		builder.WriteString("\n\n")
	}
	builder.WriteString("AGENT ROLE: ")
	builder.WriteString(in.Role)
	builder.WriteString("\nCAPABILITIES: ")
	builder.WriteString(in.Capabilities)
	builder.WriteString("\n\nCONTEXT:\nPortal: ")
	builder.WriteString(in.Portal)
	builder.WriteString("\nTrace ID: ")
	builder.WriteString(in.TraceID)
	builder.WriteString("\nRequest: ")
	builder.WriteString(SanitizeUserInput(in.Request))
	builder.WriteString("\nPlan Step: ")
	builder.WriteString(SanitizeUserInput(in.Plan))
	builder.WriteString("\n")
	return builder.String()
}

func buildExecutionInstructions(in PromptInput) string {
	var builder strings.Builder
	builder.WriteString("\n")
	if len(in.History) > 0 {
		builder.WriteString("HISTORY:\n")
		for index, entry := range in.History {
			if index > 0 {
				builder.WriteString("\n\n")
			}
			builder.WriteString(strings.ToUpper(entry.Role))
			builder.WriteString(": ")
			builder.WriteString(entry.Content)
		}
	}
	builder.WriteString("\n\n")
	builder.WriteString(executionReactInstructions)
	builder.WriteString(strings.Join(in.VisibleTools, ", "))
	builder.WriteString(executionToolSelectionGuidelines)
	builder.WriteString(executionReactFormatSpec)
	return builder.String()
}

// FormatToolResultHistoryLine formats one tool result history entry and caps it to maxChars runes.
// A non-positive maxChars uses leaf.ReactToolResultHistoryMax. Invalid UTF-8 input is returned unchanged.
func FormatToolResultHistoryLine(tool, result string, maxChars int) string {
	prefix := "Tool " + tool + " result: "
	if !utf8.ValidString(prefix) || !utf8.ValidString(result) {
		return prefix + result
	}
	if maxChars <= 0 {
		maxChars = leaf.ReactToolResultHistoryMax
	}
	// A result can have some megabytes. One rune more than the cap shows that the line is too long.
	head, _ := cutRunes(result, maxChars+1)
	line, cut := cutRunes(prefix+head, maxChars)
	if cut {
		return line + "..."
	}
	return line
}

// cutRunes returns the first limit runes of text without a copy, and reports whether it cut the text.
func cutRunes(text string, limit int) (string, bool) {
	count := 0
	for offset := range text {
		if count == limit {
			return text[:offset], true
		}
		count++
	}
	return text, false
}
