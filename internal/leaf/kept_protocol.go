package leaf

// SymbolReferenceEdgeKind names the graph edge kind between symbol references.
const SymbolReferenceEdgeKind = "symbol_references_symbol"

// GitLogFormat selects the output format for Git log queries.
type GitLogFormat string

// GitLogFormat values match the kept reference strings.
const (
	GitLogOneline GitLogFormat = "oneline"
	GitLogShort   GitLogFormat = "short"
	GitLogFull    GitLogFormat = "full"
	GitLogFuller  GitLogFormat = "fuller"
	GitLogCustom  GitLogFormat = "custom"
)

// ParseGitLogFormat validates a GitLogFormat string.
func ParseGitLogFormat(raw string) (GitLogFormat, error) {
	return parseEnum("git log format", raw,
		GitLogOneline, GitLogShort, GitLogFull, GitLogFuller, GitLogCustom,
	)
}

// GitStatusFormat selects the output format for Git status queries.
type GitStatusFormat string

// GitStatusFormat values match the kept reference strings.
const (
	GitStatusShort     GitStatusFormat = "short"
	GitStatusPorcelain GitStatusFormat = "porcelain"
	GitStatusLong      GitStatusFormat = "long"
)

// ParseGitStatusFormat validates a GitStatusFormat string.
func ParseGitStatusFormat(raw string) (GitStatusFormat, error) {
	return parseEnum("git status format", raw, GitStatusShort, GitStatusPorcelain, GitStatusLong)
}

// GitWorktreeAction names a Git worktree subcommand.
type GitWorktreeAction string

// GitWorktreeAction values match the kept reference strings.
const (
	GitWorktreeAdd    GitWorktreeAction = "add"
	GitWorktreeList   GitWorktreeAction = "list"
	GitWorktreeRemove GitWorktreeAction = "remove"
	GitWorktreePrune  GitWorktreeAction = "prune"
	GitWorktreeLock   GitWorktreeAction = "lock"
	GitWorktreeUnlock GitWorktreeAction = "unlock"
)

// ParseGitWorktreeAction validates a GitWorktreeAction string.
func ParseGitWorktreeAction(raw string) (GitWorktreeAction, error) {
	return parseEnum("git worktree action", raw,
		GitWorktreeAdd, GitWorktreeList, GitWorktreeRemove,
		GitWorktreePrune, GitWorktreeLock, GitWorktreeUnlock,
	)
}

// JSONSchemaType names a JSON Schema primitive type.
type JSONSchemaType string

// JSONSchemaType values match the kept reference strings.
const (
	JSONSchemaString  JSONSchemaType = "string"
	JSONSchemaNumber  JSONSchemaType = "number"
	JSONSchemaBoolean JSONSchemaType = "boolean"
	JSONSchemaObject  JSONSchemaType = "object"
	JSONSchemaArray   JSONSchemaType = "array"
	JSONSchemaNull    JSONSchemaType = "null"
)

// ParseJSONSchemaType validates a JSONSchemaType string.
func ParseJSONSchemaType(raw string) (JSONSchemaType, error) {
	return parseEnum("JSON schema type", raw,
		JSONSchemaString, JSONSchemaNumber, JSONSchemaBoolean,
		JSONSchemaObject, JSONSchemaArray, JSONSchemaNull,
	)
}

// MCPToolName identifies an agent-accessible MCP tool.
type MCPToolName string

// MCPToolName values match the kept reference strings.
const (
	MCPToolReadFile              MCPToolName = "read_file"
	MCPToolWriteFile             MCPToolName = "write_file"
	MCPToolRunCommand            MCPToolName = "run_command"
	MCPToolListDirectory         MCPToolName = "list_directory"
	MCPToolSearchFiles           MCPToolName = "search_files"
	MCPToolCreateDirectory       MCPToolName = "create_directory"
	MCPToolPatchFile             MCPToolName = "patch_file"
	MCPToolDeleteFile            MCPToolName = "delete_file"
	MCPToolMoveFile              MCPToolName = "move_file"
	MCPToolGitCreateBranch       MCPToolName = "git_create_branch"
	MCPToolGitCommit             MCPToolName = "git_commit"
	MCPToolGitStatus             MCPToolName = "git_status"
	MCPToolGitLog                MCPToolName = "git_log"
	MCPToolGitWorktree           MCPToolName = "git_worktree"
	MCPToolRequestCreate         MCPToolName = "exaix_request_create"
	MCPToolPlanList              MCPToolName = "exaix_plan_list"
	MCPToolPlanApprove           MCPToolName = "exaix_plan_approve"
	MCPToolLogList               MCPToolName = "exaix_log_list"
	MCPToolConfigGet             MCPToolName = "exaix_config_get"
	MCPToolConfigSet             MCPToolName = "exaix_config_set"
	MCPToolConfigValidate        MCPToolName = "exaix_config_validate"
	MCPToolConfigDiff            MCPToolName = "exaix_config_diff"
	MCPToolConfigGetProvenance   MCPToolName = "exaix_config_get_provenance"
	MCPToolConfigApply           MCPToolName = "exaix_config_apply"
	MCPToolPortalSymbols         MCPToolName = "query_symbols"
	MCPToolQuerySymbolReferences MCPToolName = "query_symbol_references"
)

// ParseMCPToolName validates an MCPToolName string.
func ParseMCPToolName(raw string) (MCPToolName, error) {
	return parseEnum("MCP tool name", raw,
		MCPToolReadFile, MCPToolWriteFile, MCPToolRunCommand, MCPToolListDirectory,
		MCPToolSearchFiles, MCPToolCreateDirectory, MCPToolPatchFile, MCPToolDeleteFile,
		MCPToolMoveFile, MCPToolGitCreateBranch, MCPToolGitCommit, MCPToolGitStatus,
		MCPToolGitLog, MCPToolGitWorktree, MCPToolRequestCreate, MCPToolPlanList,
		MCPToolPlanApprove, MCPToolLogList, MCPToolConfigGet, MCPToolConfigSet,
		MCPToolConfigValidate, MCPToolConfigDiff, MCPToolConfigGetProvenance,
		MCPToolConfigApply, MCPToolPortalSymbols, MCPToolQuerySymbolReferences,
	)
}

// MCPTransportType selects the transport protocol for an MCP server.
type MCPTransportType string

// MCPTransportType values match the kept reference strings.
const (
	MCPTransportStdio MCPTransportType = "stdio"
	MCPTransportSSE   MCPTransportType = "sse"
)

// ParseMCPTransportType validates an MCPTransportType string.
func ParseMCPTransportType(raw string) (MCPTransportType, error) {
	return parseEnum("MCP transport type", raw, MCPTransportStdio, MCPTransportSSE)
}

// SystemCommand names an allowlisted external binary in portal knowledge schemas.
type SystemCommand string

// SystemCommand values match the kept reference strings.
const (
	SystemCommandDeno   SystemCommand = "deno"
	SystemCommandGit    SystemCommand = "git"
	SystemCommandNPM    SystemCommand = "npm"
	SystemCommandNode   SystemCommand = "node"
	SystemCommandExactl SystemCommand = "exactl"
	SystemCommandLS     SystemCommand = "ls"
	SystemCommandGrep   SystemCommand = "grep"
)

// ParseSystemCommand validates a SystemCommand string.
func ParseSystemCommand(raw string) (SystemCommand, error) {
	return parseEnum("system command", raw,
		SystemCommandDeno, SystemCommandGit, SystemCommandNPM,
		SystemCommandNode, SystemCommandExactl, SystemCommandLS, SystemCommandGrep,
	)
}

// ToolErrorCode classifies a structured tool execution error.
type ToolErrorCode string

// ToolErrorCode values match the kept reference strings.
const (
	ToolErrorPermissionDenied ToolErrorCode = "PERMISSION_DENIED"
	ToolErrorNotFound         ToolErrorCode = "NOT_FOUND"
	ToolErrorPathTraversal    ToolErrorCode = "PATH_TRAVERSAL"
	ToolErrorInvalidArgs      ToolErrorCode = "INVALID_ARGS"
	ToolErrorCommandBlocked   ToolErrorCode = "COMMAND_BLOCKED"
	ToolErrorExecutionFailed  ToolErrorCode = "EXECUTION_FAILED"
)

// ParseToolErrorCode validates a ToolErrorCode string.
func ParseToolErrorCode(raw string) (ToolErrorCode, error) {
	return parseEnum("tool error code", raw,
		ToolErrorPermissionDenied, ToolErrorNotFound, ToolErrorPathTraversal,
		ToolErrorInvalidArgs, ToolErrorCommandBlocked, ToolErrorExecutionFailed,
	)
}

// ToolName identifies a canonical built-in agent tool.
type ToolName string

// ToolName values match the kept reference strings.
const (
	ToolReadFile              ToolName = "read_file"
	ToolWriteFile             ToolName = "write_file"
	ToolListDirectory         ToolName = "list_directory"
	ToolSearchFiles           ToolName = "search_files"
	ToolCreateDirectory       ToolName = "create_directory"
	ToolRunCommand            ToolName = "run_command"
	ToolFetchURL              ToolName = "fetch_url"
	ToolGrepSearch            ToolName = "search_text"
	ToolMoveFile              ToolName = "move_file"
	ToolCopyFile              ToolName = "copy_file"
	ToolDeleteFile            ToolName = "delete_file"
	ToolGitInfo               ToolName = "git_info"
	ToolDenoTask              ToolName = "run_deno_task"
	ToolPatchFile             ToolName = "patch_file"
	ToolGitCommit             ToolName = "git_commit"
	ToolGitCreateBranch       ToolName = "git_create_branch"
	ToolGitCheckout           ToolName = "git_checkout"
	ToolGitMerge              ToolName = "git_merge"
	ToolGitPush               ToolName = "git_push"
	ToolGitPull               ToolName = "git_pull"
	ToolGitStash              ToolName = "git_stash"
	ToolQueryRelationships    ToolName = "query_relationships"
	ToolWhoDependsOn          ToolName = "find_dependents"
	ToolQuerySymbols          ToolName = "query_symbols"
	ToolQuerySymbolReferences ToolName = "query_symbol_references"
	ToolGetModuleDependencies ToolName = "get_module_dependencies"
	ToolRememberFact          ToolName = "remember_fact"
	ToolSearchMemory          ToolName = "search_memory"
	ToolListAvailableTools    ToolName = "list_available_tools"
)

// ParseToolName validates a ToolName string.
func ParseToolName(raw string) (ToolName, error) {
	return parseEnum("tool name", raw,
		ToolReadFile, ToolWriteFile, ToolListDirectory, ToolSearchFiles, ToolCreateDirectory,
		ToolRunCommand, ToolFetchURL, ToolGrepSearch, ToolMoveFile, ToolCopyFile, ToolDeleteFile,
		ToolGitInfo, ToolDenoTask, ToolPatchFile, ToolGitCommit, ToolGitCreateBranch,
		ToolGitCheckout, ToolGitMerge, ToolGitPush, ToolGitPull, ToolGitStash,
		ToolQueryRelationships, ToolWhoDependsOn, ToolQuerySymbols, ToolQuerySymbolReferences,
		ToolGetModuleDependencies, ToolRememberFact, ToolSearchMemory, ToolListAvailableTools,
	)
}

// ToolSideEffectScope classifies the boundary affected by a tool call.
type ToolSideEffectScope string

// ToolSideEffectScope values match the kept reference strings.
const (
	ToolSideEffectNone    ToolSideEffectScope = "none"
	ToolSideEffectPortal  ToolSideEffectScope = "portal"
	ToolSideEffectGit     ToolSideEffectScope = "git"
	ToolSideEffectNetwork ToolSideEffectScope = "network"
	ToolSideEffectSystem  ToolSideEffectScope = "system"
)

// ParseToolSideEffectScope validates a ToolSideEffectScope string.
func ParseToolSideEffectScope(raw string) (ToolSideEffectScope, error) {
	return parseEnum("tool side-effect scope", raw,
		ToolSideEffectNone, ToolSideEffectPortal, ToolSideEffectGit,
		ToolSideEffectNetwork, ToolSideEffectSystem,
	)
}
