package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyLimit       = "limit"
	keyContentList = "content"
	keyIsError     = "isError"
	keyText        = "text"

	// Names.
	contentTypeText       = "text"
	contentTypeStructured = "exaix_structured_data"

	// MCP server.
	defaultMCPQueryLimit = 50

	// Other.
	defaultGitLogMax = 50
	// MCP.
	mcpToolArgsCount = 20
)

// MCPContent is one content item of a tool response.
type MCPContent struct {
	Type string
	Text string
	Data Value
}

// MCPToolResponse is the response of an MCP tool call.
type MCPToolResponse struct {
	Content []MCPContent
	IsError Field[bool]
}

func gitStatusFormats() []string {
	return []string{
		string(leaf.GitStatusShort), string(leaf.GitStatusPorcelain), string(leaf.GitStatusLong),
	}
}

func gitLogFormats() []string {
	return []string{
		string(leaf.GitLogOneline), string(leaf.GitLogShort), string(leaf.GitLogFull),
		string(leaf.GitLogFuller), string(leaf.GitLogCustom),
	}
}

func gitWorktreeActions() []string {
	return []string{
		string(leaf.GitWorktreeAdd), string(leaf.GitWorktreeList), string(leaf.GitWorktreeRemove),
		string(leaf.GitWorktreePrune), string(leaf.GitWorktreeLock), string(leaf.GitWorktreeUnlock),
	}
}

func planStatusValues() []string {
	return []string{
		string(leaf.PlanStatusReview), string(leaf.PlanStatusApproved), string(leaf.PlanStatusActive),
		string(leaf.PlanStatusCompleted), string(leaf.PlanStatusFailed), string(leaf.PlanStatusError),
		string(leaf.PlanStatusRejected), string(leaf.PlanStatusNeedsRevision), string(leaf.PlanStatusPending),
		string(leaf.PlanStatusAmendmentPending),
	}
}

func symbolKinds() []string {
	return []string{"function", "class", "interface", "const", "type", "enum"}
}

func mcpToolSpecs() map[string]mcpToolSpec {
	pathOnly := mcpToolSpec{hasPortal: true, fields: []argField{reqText(keyPath)}}
	return map[string]mcpToolSpec{
		"ReadFile":        pathOnly,
		"DeleteFile":      pathOnly,
		"CreateDirectory": pathOnly,
		"WriteFile":       {hasPortal: true, fields: []argField{reqText(keyPath), reqRaw("content")}},
		"ListDirectory":   {hasPortal: true, fields: []argField{defText(keyPath, "")}},
		"SearchFiles":     {hasPortal: true, fields: []argField{reqText("pattern"), defText(keyPath, "")}},
		"PatchFile": {
			hasPortal: true, fields: []argField{reqText(keyPath), reqText("search"), reqRaw("replace")},
		},
		"MoveFile":   {hasPortal: true, fields: []argField{reqText("from"), reqText("to")}},
		"RunCommand": {hasPortal: true, fields: []argField{reqText("command"), optTextList("args")}},
		"GitCreateBranch": {hasPortal: true, fields: []argField{
			branchField("branch"), optText("track"), defBool("force", false),
		}},
		"GitCommit": {hasPortal: true, fields: []argField{
			reqText("message"), optTextList("files"), defBool("amend", false), defBool("signoff", false),
		}},
		"GitStatus": {hasPortal: true, fields: []argField{
			choiceArg("format", string(leaf.GitStatusPorcelain), false, gitStatusFormats()),
			defBool("include_untracked", true),
		}},
		"GitLog": {hasPortal: true, fields: []argField{
			optText("ref"), defInt("max_count", defaultGitLogMax, 1), defInt("skip", 0, 0), optText("since"),
			optText("until"), optText("author"), optText("grep"), optText(keyPath), defBool("no_merges", false),
			defBool("reverse", false), defBool("decorate", false),
			choiceArg("format", string(leaf.GitLogOneline), false, gitLogFormats()), optText("custom_format"),
		}},
		"GitWorktree": {hasPortal: true, fields: []argField{
			choiceArg("action", "", true, gitWorktreeActions()), optText(keyPath), optText("ref"), optText("branch"),
			defBool("detach", false), defBool("force", false), defBool("lock", false), optText(keyReason),
			defBool("porcelain", false), defBool("dry_run", false), defBool("verbose", false), optText("expire"),
		}, refine: requireWorktreePath},
		"CreateRequest": {fields: []argField{
			reqText(keyDescription), defText("agent", "default"), defText("assigned_agent_role", "default"),
			optTextList(keyContext),
		}},
		"ListPlans":    {fields: []argField{choiceArg(keyStatus, "", false, planStatusValues())}},
		"ApprovePlan":  {fields: []argField{reqText("plan_id")}},
		"QueryJournal": {fields: []argField{optText(keyTraceID), defInt(keyLimit, defaultMCPQueryLimit, 1)}},
		"PortalSymbols": {hasPortal: true, fields: []argField{
			optNonEmptyText(keyName), choiceArg("kind", "", false, symbolKinds()), defInt(
				keyLimit, defaultMCPQueryLimit, 1,
			),
		}},
		"QuerySymbolReferences": {hasPortal: true, fields: []argField{
			reqText("symbol"), choiceArg("direction", "references", false, []string{"references", "referenced_by"}),
			defInt(keyLimit, defaultMCPQueryLimit, 1),
		}},
	}
}

func requireWorktreePath(args map[string]Value, base Path) []Issue {
	action := args["action"].Text
	needsPath := action == string(leaf.GitWorktreeAdd) || action == string(leaf.GitWorktreeRemove) ||
		action == string(leaf.GitWorktreeLock) || action == string(leaf.GitWorktreeUnlock)
	if needsPath && args[keyPath].Text == "" {
		return []Issue{{
			Path: base.Append(KeySeg(keyPath)), Code: IssueCustom,
			Message: "Path is required for action '" + action + "'",
		}}
	}
	return nil
}

func registerMCPDecoders(registry map[string]Decoder) {
	for name, spec := range mcpToolSpecs() {
		registry["mcp."+name+"ToolArgsSchema"] = structuredDecoder(decodeMCPToolArgs(spec))
	}
	registry["mcp.MCPConfigSchema"] = structuredDecoder(decodeMCPConfigValue)
	registry["mcp.MCPToolResponseSchema"] = structuredDecoder(decodeMCPToolResponseValue)
}

func decodeMCPContentValue(val Value, base Path) (MCPContent, error) {
	if val.Kind != KindMap {
		return MCPContent{}, &ValidationError{
			Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}},
		}
	}
	tp := base.Append(KeySeg(keyType))
	switch val.Fields[keyType].Text {
	case contentTypeText:
		text, issues := requireString(val.Fields, keyText, base, nil)
		if len(issues) > 0 {
			return MCPContent{}, &ValidationError{Issues: issues}
		}
		return MCPContent{Type: contentTypeText, Text: text}, nil
	case contentTypeStructured:
		data, ok := val.Fields[keyData]
		if !ok {
			return MCPContent{}, &ValidationError{Issues: []Issue{{
				Path: base.Append(KeySeg(keyData)), Code: IssueInvalidType, Message: msgRequired,
			}}}
		}
		return MCPContent{Type: contentTypeStructured, Data: data}, nil
	default:
		return MCPContent{}, &ValidationError{Issues: []Issue{{
			Path: tp, Code: IssueInvalidValue, Message: "expected one of text, exaix_structured_data",
		}}}
	}
}

func decodeMCPToolResponseValue(val Value, base Path) (MCPToolResponse, error) {
	kept, issues := decodeObjectKeys(val, []string{keyContentList, keyIsError}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MCPToolResponse{}, &ValidationError{Issues: issues}
	}
	var out MCPToolResponse
	out.Content, issues = decodeRequiredList(kept, keyContentList, base, decodeMCPContentValue, issues)
	out.IsError, issues = optionalBoolField(kept, keyIsError, base, issues)
	if len(issues) > 0 {
		return MCPToolResponse{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
