package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// ExecutionPathAccessDeniedMessage is the refusal text for a path outside the allowed work roots.
	ExecutionPathAccessDeniedMessage = "Access denied: path is outside the allowed directories"
	// ExecutionPathTraversalMessage is the refusal text for a path with traversal or unsafe segments.
	ExecutionPathTraversalMessage = "Access denied: Path traversal detected"
)

const (
	toolParamContent            = "content"
	toolParamSearch             = "search"
	toolParamReplace            = "replace"
	toolParamTo                 = "to"
	toolParamSource             = "source"
	toolParamDestination        = "destination"
	toolParamOverwrite          = "overwrite"
	toolParamCommand            = "command"
	toolParamArgs               = "args"
	toolParamCwd                = "cwd"
	readFileRequiresPath        = "read_file requires 'path' string param"
	writeFileRequiresParams     = "write_file requires 'path' and 'content' string params"
	createDirectoryRequiresPath = "create_directory requires 'path' string param"
	deleteFileRequiresPath      = "delete_file requires 'path' string param"
	searchFilesRequiresPattern  = "search_files requires 'pattern' string param"
	searchTextRequiresPattern   = "search_text requires 'pattern' string param"
	moveFileRequiresParams      = "move_file requires 'from' and 'to' string params — the retired " +
		"{source, destination} shape is no longer accepted"
	copyFileRequiresParams  = "copy_file requires 'source' and 'destination' string params"
	patchFileRequiresPath   = "patch_file requires 'path' string param"
	patchFileRequiresParams = "patch_file requires 'search' and 'replace' string params — the retired " +
		"{patches: [...]} array shape is no longer accepted"
	readFileExecutionDescription = "Return the full text content of a file at the given path. Use when you " +
		"need to read or analyze file contents; for searching within files use search_text; for finding " +
		"files by pattern use search_files. Returns file text as a string in data.content."
	writeFileExecutionDescription = "Write or overwrite a file with the given content. Use when you need to " +
		"create or replace a file in full; for targeted in-place edits use patch_file. Returns data.path " +
		"(resolved absolute path) on success. Fails if path is outside allowed roots."
	listDirectoryExecutionDescription = "List files and directories at the given path. Use when you need " +
		"to explore a directory or verify a file exists; for pattern-matching files use search_files. " +
		"Returns data.entries as an array of { name, isDirectory } objects."
	createDirectoryExecutionDescription = "Create a directory and all required parent directories. Use " +
		"when you need to ensure a path exists before writing or moving files into it. Returns data.path " +
		"(resolved absolute path) on success. Fails if path is outside allowed roots."
	deleteFileExecutionDescription = "Permanently remove a file at the given path. Use when you need to " +
		"delete a file; this action is irreversible. Returns data.path on success. Fails if the file does " +
		"not exist or the path is outside allowed roots."
	moveFileExecutionDescription = "Move or rename a file from one path to another. Use when you need to " +
		"relocate or rename a file; for duplicating a file without removing the original use copy_file. " +
		"Returns data.from and data.to on success. Fails if destination exists and overwrite is false."
	copyFileExecutionDescription = "Copy a file from source to destination, leaving the original in " +
		"place. Use when you need to duplicate a file; for renaming or relocating without keeping the " +
		"original use move_file. Returns data.source and data.destination on success. Fails if destination " +
		"exists and overwrite is false."
	patchFileExecutionDescription = "Apply a targeted search-and-replace patch to an existing file without " +
		"full replacement. Use for targeted edits to a file; for complete file replacement use write_file. " +
		"Returns data.path on success. Fails if the search string is not found, or found more than once " +
		"(ambiguous)."
	runCommandExecutionDescription = "Execute one allowed command with validated arguments in a disposable " +
		"offline command container. Shell operators are not used. Returns data.output and data.exitCode."
	overwriteDescription    = "Overwrite existing file (default: false)"
	runCommandRequiresParam = "run_command requires 'command' string param"
)

// CoreExecutionOptions selects optional core execution tools. Pass one value; more than one entry
// refuses the optional tools.
type CoreExecutionOptions struct {
	RunCommandEnabled bool
}

func runCommandOptionEnabled(options []CoreExecutionOptions) bool {
	return len(options) == 1 && options[0].RunCommandEnabled
}

// ErrUnsupportedExecutionTool reports a plan or call naming a tool outside the core execution offer.
var ErrUnsupportedExecutionTool = errors.New("unsupported_execution_tool")

// PlanParamError reports a plan parameter value that has no strict JSON form.
type PlanParamError struct {
	Kind schemas.ValueKind
}

// Error returns the unsupported value kind.
func (e *PlanParamError) Error() string {
	return fmt.Sprintf("unsupported plan parameter kind %q", e.Kind)
}

// CoreExecutionToolNames returns the core execution tool names in offer order.
func CoreExecutionToolNames(options ...CoreExecutionOptions) []string {
	names := []string{
		string(leaf.ToolReadFile),
		string(leaf.ToolWriteFile),
		string(leaf.ToolListDirectory),
		string(leaf.ToolSearchFiles),
		string(leaf.ToolCreateDirectory),
		string(leaf.ToolGrepSearch),
		string(leaf.ToolMoveFile),
		string(leaf.ToolCopyFile),
		string(leaf.ToolDeleteFile),
		string(leaf.ToolPatchFile),
	}
	if runCommandOptionEnabled(options) {
		names = append(names, string(leaf.ToolRunCommand))
	}
	return names
}

func coreExecutionToolDef(
	name, description string,
	properties map[string]ToolParameterSchema,
	required []string,
	scope leaf.ToolSideEffectScope,
) Tool {
	return Tool{
		Name:        name,
		Description: description,
		Parameters: ToolSchema{
			Type:       schemaTypeObject,
			Properties: properties,
			Required:   required,
		},
		SideEffectScope: new(scope),
	}
}

type coreToolCatalog struct {
	tools  []Tool
	byName map[string]Tool
}

//nolint:gochecknoglobals // Immutable core execution tool catalog initialized once.
var coreExecutionCatalog = sync.OnceValue(func() coreToolCatalog {
	tools := []Tool{
		readFileExecutionTool(),
		writeFileExecutionTool(),
		listDirectoryExecutionTool(),
		searchFilesToolDef(),
		createDirectoryExecutionTool(),
		searchTextToolDef(),
		moveFileExecutionTool(),
		copyFileExecutionTool(),
		deleteFileExecutionTool(),
		patchFileExecutionTool(),
		runCommandExecutionTool(),
	}
	byName := make(map[string]Tool, len(tools))
	for index := range tools {
		tools[index].AciDoc = executionAciDocs[tools[index].Name]
		byName[tools[index].Name] = tools[index]
	}
	return coreToolCatalog{tools: tools, byName: byName}
})

// CoreExecutionTools returns the execution tools with pinned schemas and scopes, in offer order.
func CoreExecutionTools(options ...CoreExecutionOptions) []Tool {
	tools := coreExecutionCatalog().tools
	out := make([]Tool, 0, len(tools))
	for _, tool := range tools {
		if tool.Name == string(leaf.ToolRunCommand) && !runCommandOptionEnabled(options) {
			continue
		}
		out = append(out, tool)
	}
	return out
}

func readFileExecutionTool() Tool {
	return coreExecutionToolDef(
		string(leaf.ToolReadFile),
		readFileExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamPath: toolParamSchema(schemaTypeString, "Path to the file to read"),
		},
		[]string{toolParamPath},
		leaf.ToolSideEffectNone,
	)
}

func writeFileExecutionTool() Tool {
	return coreExecutionToolDef(
		string(leaf.ToolWriteFile),
		writeFileExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamPath:    toolParamSchema(schemaTypeString, "Path to the file to write"),
			toolParamContent: toolParamSchema(schemaTypeString, "Content to write to the file"),
		},
		[]string{toolParamPath, toolParamContent},
		leaf.ToolSideEffectPortal,
	)
}

func listDirectoryExecutionTool() Tool {
	return coreExecutionToolDef(
		string(leaf.ToolListDirectory),
		listDirectoryExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamPath: toolParamSchema(
				schemaTypeString,
				"Path to the directory to list (optional, defaults to the workspace root)",
			),
		},
		[]string{},
		leaf.ToolSideEffectNone,
	)
}

func createDirectoryExecutionTool() Tool {
	return coreExecutionToolDef(
		string(leaf.ToolCreateDirectory),
		createDirectoryExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamPath: toolParamSchema(schemaTypeString, "Path to the directory to create"),
		},
		[]string{toolParamPath},
		leaf.ToolSideEffectPortal,
	)
}

func moveFileExecutionTool() Tool {
	return coreExecutionToolDef(
		string(leaf.ToolMoveFile),
		moveFileExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamFrom:      toolParamSchema(schemaTypeString, "Source path"),
			toolParamTo:        toolParamSchema(schemaTypeString, "Destination path"),
			toolParamOverwrite: toolParamSchema(schemaTypeBoolean, overwriteDescription),
		},
		[]string{toolParamFrom, toolParamTo},
		leaf.ToolSideEffectPortal,
	)
}

func copyFileExecutionTool() Tool {
	return coreExecutionToolDef(
		string(leaf.ToolCopyFile),
		copyFileExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamSource:      toolParamSchema(schemaTypeString, "Source path"),
			toolParamDestination: toolParamSchema(schemaTypeString, "Destination path"),
			toolParamOverwrite:   toolParamSchema(schemaTypeBoolean, overwriteDescription),
		},
		[]string{toolParamSource, toolParamDestination},
		leaf.ToolSideEffectPortal,
	)
}

func deleteFileExecutionTool() Tool {
	return coreExecutionToolDef(
		string(leaf.ToolDeleteFile),
		deleteFileExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamPath: toolParamSchema(schemaTypeString, "Path to file to delete"),
		},
		[]string{toolParamPath},
		leaf.ToolSideEffectPortal,
	)
}

func patchFileExecutionTool() Tool {
	return coreExecutionToolDef(
		string(leaf.ToolPatchFile),
		patchFileExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamPath: toolParamSchema(schemaTypeString, "Path to file to patch"),
			toolParamSearch: toolParamSchema(
				schemaTypeString,
				"Exact string to find in the file (including whitespace/indentation). Must match exactly once.",
			),
			toolParamReplace: toolParamSchema(
				schemaTypeString, "Replacement string. Use empty string to delete the matched section.",
			),
		},
		[]string{toolParamPath, toolParamSearch, toolParamReplace},
		leaf.ToolSideEffectPortal,
	)
}

func runCommandExecutionTool() Tool {
	items := toolParamSchema(schemaTypeString, "One command argument")
	return coreExecutionToolDef(
		string(leaf.ToolRunCommand),
		runCommandExecutionDescription,
		map[string]ToolParameterSchema{
			toolParamCommand: toolParamSchema(schemaTypeString, "Allowed command program to execute"),
			toolParamArgs: {
				Type:        schemaTypeArray,
				Description: new("Command arguments"),
				Items:       &items,
			},
			toolParamCwd: toolParamSchema(schemaTypeString, "Working directory relative to the workspace root"),
		},
		[]string{toolParamCommand},
		leaf.ToolSideEffectSystem,
	)
}

func coreExecutionToolByName(name string) (Tool, bool) {
	return coreExecutionToolByNameFor(name, nil)
}

func coreExecutionToolByNameFor(name string, options []CoreExecutionOptions) (Tool, bool) {
	tool, ok := coreExecutionCatalog().byName[CanonicalizeToolName(name)]
	if !ok {
		return Tool{}, false
	}
	if tool.Name == string(leaf.ToolRunCommand) && !runCommandOptionEnabled(options) {
		return Tool{}, false
	}
	return tool, true
}

// ValidateCoreExecutionAction reports whether an action names one of the core execution tools.
func ValidateCoreExecutionAction(action schemas.PlanAction, options ...CoreExecutionOptions) error {
	if _, ok := coreExecutionToolByNameFor(action.Tool, options); !ok {
		return ErrUnsupportedExecutionTool
	}
	return nil
}

// ValidateCoreExecutionPlan validates the steps, action tools and writes of a persisted plan for the
// fixed ten core file tools. It refuses run_command plan actions.
func ValidateCoreExecutionPlan(plan schemas.Plan) error {
	if !plan.Steps.IsSet() || len(plan.Steps.Value) == 0 {
		return &PlanApprovalError{Reason: PlanApprovalReasonUnsupportedExecutionPlan}
	}
	steps := plan.Steps.Value
	if len(steps) > schemas.MaxPlanSteps {
		return invalidInput("plan has more than %d steps", schemas.MaxPlanSteps)
	}
	for index, step := range steps {
		if step.Step != index+1 {
			return invalidInput("plan step %d is out of order at position %d", step.Step, index+1)
		}
		if !step.Actions.IsSet() {
			continue
		}
		for _, action := range step.Actions.Value {
			if err := validatePersistedAction(action); err != nil {
				return err
			}
		}
	}
	return nil
}

func validatePersistedAction(action schemas.PlanAction) error {
	if err := ValidateCoreExecutionAction(action); err != nil {
		return err
	}
	return validatePlanWriteWith(action)
}

// CanonicalizeCoreExecutionCall canonicalizes a core tool name and its parameter aliases.
func CanonicalizeCoreExecutionCall(
	name string, params ToolParams, options ...CoreExecutionOptions,
) (CanonicalizedToolCall, error) {
	tool, ok := coreExecutionToolByNameFor(name, options)
	if !ok {
		return CanonicalizedToolCall{}, ErrUnsupportedExecutionTool
	}
	return CanonicalizeToolCall(name, params, toolParamNames(tool)), nil
}

// CoreExecutionToolParamError returns the exact missing-parameter message for a core tool call.
func CoreExecutionToolParamError(tool string, params ToolParams, options ...CoreExecutionOptions) (string, bool) {
	if CanonicalizeToolName(tool) == string(leaf.ToolRunCommand) && !runCommandOptionEnabled(options) {
		return "", false
	}
	missing := func(keys ...string) bool {
		return slices.ContainsFunc(keys, func(key string) bool { return !hasStringToolParam(params, key) })
	}
	message, invalid := "", false
	switch CanonicalizeToolName(tool) {
	case string(leaf.ToolReadFile):
		message, invalid = readFileRequiresPath, missing(toolParamPath)
	case string(leaf.ToolWriteFile):
		message, invalid = writeFileRequiresParams, missing(toolParamPath, toolParamContent)
	case string(leaf.ToolCreateDirectory):
		message, invalid = createDirectoryRequiresPath, missing(toolParamPath)
	case string(leaf.ToolDeleteFile):
		message, invalid = deleteFileRequiresPath, missing(toolParamPath)
	case string(leaf.ToolSearchFiles):
		message, invalid = searchFilesRequiresPattern, missing(toolParamPattern)
	case string(leaf.ToolGrepSearch):
		message, invalid = searchTextRequiresPattern, missing(toolParamPattern)
	case string(leaf.ToolMoveFile):
		message, invalid = moveFileRequiresParams, missing(toolParamFrom, toolParamTo)
	case string(leaf.ToolCopyFile):
		message, invalid = copyFileRequiresParams, missing(toolParamSource, toolParamDestination)
	case string(leaf.ToolPatchFile):
		message, invalid = patchFileRequiresParams, missing(toolParamSearch, toolParamReplace)
		if !invalid {
			message, invalid = patchFileRequiresPath, missing(toolParamPath)
		}
	case string(leaf.ToolRunCommand):
		message, invalid = runCommandRequiresParam, missing(toolParamCommand)
	}
	if !invalid {
		return "", false
	}
	return message, true
}

func hasStringToolParam(params ToolParams, key string) bool {
	found := false
	for _, param := range params {
		if param.Key != key {
			continue
		}
		found = true
		var value *string
		if json.Unmarshal(param.Value, &value) != nil || value == nil {
			return false
		}
	}
	return found
}

// PlanParamsJSON converts plan action parameters to strict JSON object bytes.
func PlanParamsJSON(params map[string]schemas.Value) (json.RawMessage, error) {
	fields := make(map[string]any, len(params))
	for key, value := range params {
		converted, err := planParamValueJSON(value)
		if err != nil {
			return nil, err
		}
		fields[key] = converted
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

func planParamValueJSON(value schemas.Value) (any, error) {
	switch value.Kind {
	case schemas.KindAbsent, schemas.KindNull:
		return json.RawMessage(jsonNullLiteral), nil
	case schemas.KindBool:
		return value.Bool, nil
	case schemas.KindInt, schemas.KindFloat:
		number, ok := strictJSONNumberToken(value.Number)
		if !ok {
			return nil, &PlanParamError{Kind: value.Kind}
		}
		return json.RawMessage(number), nil
	case schemas.KindString, schemas.KindDatetime, schemas.KindLocalDatetime, schemas.KindDate, schemas.KindTime:
		return value.Text, nil
	case schemas.KindList:
		items := make([]any, len(value.Items))
		for index, item := range value.Items {
			converted, err := planParamValueJSON(item)
			if err != nil {
				return nil, err
			}
			items[index] = converted
		}
		return items, nil
	case schemas.KindMap:
		fields := make(map[string]any, len(value.Fields))
		for key, field := range value.Fields {
			converted, err := planParamValueJSON(field)
			if err != nil {
				return nil, err
			}
			fields[key] = converted
		}
		return fields, nil
	default:
		return nil, &PlanParamError{Kind: value.Kind}
	}
}

func strictJSONNumberToken(raw string) (json.Number, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	var number json.Number
	if err := json.Unmarshal([]byte(trimmed), &number); err != nil || string(number) != trimmed {
		return "", false
	}
	return number, true
}

// CanonicalWorkPath validates an untrusted work-relative path and returns it in canonical form.
func CanonicalWorkPath(raw string) (string, bool) {
	if raw == "" || len(raw) > leaf.MaxPortalPathBytes || !utf8.ValidString(raw) {
		return "", false
	}
	if strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") {
		return "", false
	}
	for _, r := range raw {
		if isForbiddenUnicodeRune(r) {
			return "", false
		}
	}
	parts := strings.Split(raw, "/")
	if len(parts) > TreeDepthCap {
		return "", false
	}
	for _, segment := range parts {
		if segment == "" || segment == "." || segment == ".." || IsGitComponent(segment) {
			return "", false
		}
	}
	return raw, true
}

// ToolResult is the outcome of one tool call.
type ToolResult struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data,omitzero"`
	Error   *string         `json:"error,omitzero"`
}
