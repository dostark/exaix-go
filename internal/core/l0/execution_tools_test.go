package l0

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func coreToolByName(t *testing.T, tools []Tool, name string) Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %q is absent", name)
	return Tool{}
}

func assertCoreToolSchema(
	t *testing.T,
	tool Tool,
	wantDescription string,
	wantProperties map[string]string,
	wantRequired []string,
) {
	t.Helper()
	if tool.Description != wantDescription {
		t.Errorf("%s description = %q, want %q", tool.Name, tool.Description, wantDescription)
	}
	if tool.Parameters.Type != schemaTypeObject {
		t.Errorf("%s parameters type = %q, want %q", tool.Name, tool.Parameters.Type, schemaTypeObject)
	}
	if len(tool.Parameters.Properties) != len(wantProperties) {
		t.Errorf("%s properties = %v, want %v", tool.Name, tool.Parameters.Properties, wantProperties)
	}
	for name, wantDescription := range wantProperties {
		property, ok := tool.Parameters.Properties[name]
		if !ok {
			t.Errorf("%s property %q is absent", tool.Name, name)
			continue
		}
		wantType := schemaTypeString
		if name == "overwrite" || name == "case_sensitive" {
			wantType = schemaTypeBoolean
		}
		if property.Type != wantType {
			t.Errorf("%s property %q type = %q, want %q", tool.Name, name, property.Type, wantType)
		}
		if property.Description == nil || *property.Description != wantDescription {
			t.Errorf("%s property %q description = %v, want %q",
				tool.Name, name, property.Description, wantDescription)
		}
	}
	if !slices.Equal(tool.Parameters.Required, wantRequired) {
		t.Errorf("%s required = %v, want %v", tool.Name, tool.Parameters.Required, wantRequired)
	}
}

func TestExecutionToolsAreTheTenCanonicalSchemas(t *testing.T) {
	t.Parallel()

	names := CoreExecutionToolNames()
	wantNames := []string{
		"read_file", "write_file", "list_directory", "search_files", "create_directory",
		"search_text", "move_file", "copy_file", "delete_file", "patch_file",
	}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("CoreExecutionToolNames() = %v, want %v", names, wantNames)
	}
	tools := CoreExecutionTools()
	if len(tools) != len(wantNames) {
		t.Fatalf("CoreExecutionTools() has %d tools, want %d", len(tools), len(wantNames))
	}
	wantScopes := []leaf.ToolSideEffectScope{
		leaf.ToolSideEffectNone, leaf.ToolSideEffectPortal, leaf.ToolSideEffectNone,
		leaf.ToolSideEffectNone, leaf.ToolSideEffectPortal, leaf.ToolSideEffectNone,
		leaf.ToolSideEffectPortal, leaf.ToolSideEffectPortal, leaf.ToolSideEffectPortal,
		leaf.ToolSideEffectPortal,
	}
	for index, name := range wantNames {
		tool := tools[index]
		if tool.Name != name {
			t.Errorf("tool %d name = %q, want %q", index, tool.Name, name)
		}
		if tool.SideEffectScope == nil || *tool.SideEffectScope != wantScopes[index] {
			t.Errorf("%s side-effect scope = %v, want %q", name, tool.SideEffectScope, wantScopes[index])
		}
		if got := IsExecutionWriteTool(name); got != (wantScopes[index] == leaf.ToolSideEffectPortal) {
			t.Errorf("IsExecutionWriteTool(%q) = %v", name, got)
		}
	}
	assertCoreToolSchema(t, coreToolByName(t, tools, "read_file"),
		"Return the full text content of a file at the given path. Use when you need to read or analyze "+
			"file contents; for searching within files use search_text; for finding files by pattern use "+
			"search_files. Returns file text as a string in data.content.",
		map[string]string{"path": "Path to the file to read"},
		[]string{"path"},
	)
	assertCoreToolSchema(t, coreToolByName(t, tools, "write_file"),
		"Write or overwrite a file with the given content. Use when you need to create or replace a file "+
			"in full; for targeted in-place edits use patch_file. Returns data.path (resolved absolute path) "+
			"on success. Fails if path is outside allowed roots.",
		map[string]string{
			"path":    "Path to the file to write",
			"content": "Content to write to the file",
		},
		[]string{"path", "content"},
	)
	assertCoreToolSchema(t, coreToolByName(t, tools, "list_directory"),
		"List files and directories at the given path. Use when you need to explore a directory or verify "+
			"a file exists; for pattern-matching files use search_files. Returns data.entries as an array of "+
			"{ name, isDirectory } objects.",
		map[string]string{
			"path": "Path to the directory to list (optional, defaults to the workspace root)",
		},
		[]string{},
	)
	assertCoreToolSchema(t, coreToolByName(t, tools, "create_directory"),
		"Create a directory and all required parent directories. Use when you need to ensure a path exists "+
			"before writing or moving files into it. Returns data.path (resolved absolute path) on success. "+
			"Fails if path is outside allowed roots.",
		map[string]string{"path": "Path to the directory to create"},
		[]string{"path"},
	)
	assertCoreToolSchema(t, coreToolByName(t, tools, "delete_file"),
		"Permanently remove a file at the given path. Use when you need to delete a file; this action is "+
			"irreversible. Returns data.path on success. Fails if the file does not exist or the path is "+
			"outside allowed roots.",
		map[string]string{"path": "Path to file to delete"},
		[]string{"path"},
	)
	assertRemainingToolSchemas(t, tools)
}

func assertRemainingToolSchemas(t *testing.T, tools []Tool) {
	t.Helper()
	assertCoreToolSchema(t, coreToolByName(t, tools, "search_files"),
		"Find files matching a glob pattern (e.g. '**/*.ts') under a directory. Use when you need to locate "+
			"files by name pattern; for searching file contents use search_text; for listing all items use "+
			"list_directory. Returns data.files as an array of absolute file paths.",
		map[string]string{
			"pattern": "Glob pattern to match (e.g., '*.ts', '**/*.md')",
			"path":    "Directory to search in (optional, defaults to the workspace root)",
		},
		[]string{"pattern"},
	)
	assertCoreToolSchema(t, coreToolByName(t, tools, "search_text"),
		"Search files under a directory for a string or regex pattern and return line-level matches. Use for "+
			"code and text search within the workspace; prefer over read_file when scanning many files for a "+
			"specific pattern. Returns an array of { file, line, content } match objects up to the configured "+
			"max_results limit.",
		map[string]string{
			"pattern":        "Regex or literal string to search for",
			"path":           "Root directory to search in (relative to workspace or portal)",
			"case_sensitive": "Case sensitive search (default: true)",
		},
		[]string{"pattern", "path"},
	)
	assertCoreToolSchema(t, coreToolByName(t, tools, "move_file"),
		"Move or rename a file from one path to another. Use when you need to relocate or rename a file; for "+
			"duplicating a file without removing the original use copy_file. Returns data.from and data.to on "+
			"success. Fails if destination exists and overwrite is false.",
		map[string]string{
			"from": "Source path", "to": "Destination path", "overwrite": "Overwrite existing file (default: false)",
		},
		[]string{"from", "to"},
	)
	assertCoreToolSchema(t, coreToolByName(t, tools, "copy_file"),
		"Copy a file from source to destination, leaving the original in place. Use when you need to duplicate "+
			"a file; for renaming or relocating without keeping the original use move_file. Returns data.source "+
			"and data.destination on success. Fails if destination exists and overwrite is false.",
		map[string]string{
			"source": "Source path", "destination": "Destination path",
			"overwrite": "Overwrite existing file (default: false)",
		},
		[]string{"source", "destination"},
	)
	assertCoreToolSchema(t, coreToolByName(t, tools, "patch_file"),
		"Apply a targeted search-and-replace patch to an existing file without full replacement. Use for "+
			"targeted edits to a file; for complete file replacement use write_file. Returns data.path on "+
			"success. Fails if the search string is not found, or found more than once (ambiguous).",
		map[string]string{
			"path":    "Path to file to patch",
			"search":  "Exact string to find in the file (including whitespace/indentation). Must match exactly once.",
			"replace": "Replacement string. Use empty string to delete the matched section.",
		},
		[]string{"path", "search", "replace"},
	)
}

func testCorePlan(steps ...schemas.PlanStep) schemas.Plan {
	return schemas.Plan{Steps: schemas.Set(steps)}
}

func testPlanStep(step int, tools ...string) schemas.PlanStep {
	actions := make([]schemas.PlanAction, len(tools))
	for index, tool := range tools {
		actions[index] = testToolAction(tool)
	}
	return schemas.PlanStep{
		Step: step, Title: "step", Description: "step", Actions: schemas.Set(actions),
	}
}

func assertCorePlansAccepted(t *testing.T) {
	t.Helper()
	corePlan := testCorePlan(
		testPlanStep(1, "read_file", "write_file", "list_directory"),
		testPlanStep(2, "create_directory", "delete_file"),
		testPlanStep(3, "search_files", "search_text", "move_file", "copy_file", "patch_file"),
	)
	if err := ValidateCoreExecutionPlan(corePlan); err != nil {
		t.Errorf("core plan refused: %v", err)
	}
	aliasPlan := testCorePlan(testPlanStep(1,
		"read", "write", "ls", "mkdir", "rm", "glob", "edit", "mv", "cp", "grep",
	))
	if err := ValidateCoreExecutionPlan(aliasPlan); err != nil {
		t.Errorf("canonical aliases refused: %v", err)
	}
	if err := ValidateCoreExecutionPlan(testCorePlan(testPlanStep(1))); err != nil {
		t.Errorf("step without actions refused: %v", err)
	}
}

func assertUnsupportedCoreToolsRefused(t *testing.T) {
	t.Helper()
	deferred := []string{
		"run_command", "fetch_url", "git_info", "run_deno_task", "query_relationships", "find_dependents",
		"query_symbols", "get_module_dependencies", "remember_fact", "search_memory",
	}
	for _, tool := range deferred {
		err := ValidateCoreExecutionPlan(testCorePlan(testPlanStep(1, tool)))
		if !errors.Is(err, ErrUnsupportedExecutionTool) {
			t.Errorf("plan tool %q error = %v, want ErrUnsupportedExecutionTool", tool, err)
		}
		actionErr := ValidateCoreExecutionAction(schemas.PlanAction{Tool: tool})
		if !errors.Is(actionErr, ErrUnsupportedExecutionTool) {
			t.Errorf("action tool %q error = %v, want ErrUnsupportedExecutionTool", tool, actionErr)
		}
	}
	for _, action := range []schemas.PlanAction{{Tool: ""}, {Tool: "not_a_tool"}} {
		if err := ValidateCoreExecutionAction(action); !errors.Is(err, ErrUnsupportedExecutionTool) {
			t.Errorf("action tool %q error = %v, want ErrUnsupportedExecutionTool", action.Tool, err)
		}
	}
}

func assertInvalidCoreStepNumberingRefused(t *testing.T) {
	t.Helper()
	invalidSteps := map[string]schemas.Plan{
		"absent steps":  {Steps: schemas.Absent[[]schemas.PlanStep]()},
		"empty steps":   testCorePlan(),
		"duplicate 1":   testCorePlan(testPlanStep(1), testPlanStep(1)),
		"gap":           testCorePlan(testPlanStep(1), testPlanStep(3)),
		"out of order":  testCorePlan(testPlanStep(2), testPlanStep(1)),
		"zero step":     testCorePlan(testPlanStep(0)),
		"negative step": testCorePlan(testPlanStep(-1)),
	}
	for name, plan := range invalidSteps {
		if err := ValidateCoreExecutionPlan(plan); err == nil {
			t.Errorf("%s plan was accepted", name)
		}
	}
}

func assertCorePlanStepCap(t *testing.T) {
	t.Helper()
	atCap := make([]schemas.PlanStep, 0, schemas.MaxPlanSteps)
	for index := range schemas.MaxPlanSteps {
		atCap = append(atCap, testPlanStep(index+1))
	}
	if err := ValidateCoreExecutionPlan(testCorePlan(atCap...)); err != nil {
		t.Errorf("plan at schemas.MaxPlanSteps refused: %v", err)
	}
	overCap := append(slices.Clone(atCap), testPlanStep(schemas.MaxPlanSteps+1))
	if err := ValidateCoreExecutionPlan(testCorePlan(overCap...)); err == nil {
		t.Errorf("plan with one step more than schemas.MaxPlanSteps was accepted")
	}
}

func TestValidateCoreExecutionPlanRefusesDeferredTool(t *testing.T) {
	t.Parallel()

	assertCorePlansAccepted(t)
	assertUnsupportedCoreToolsRefused(t)
	assertInvalidCoreStepNumberingRefused(t)
	assertCorePlanStepCap(t)
}

func testToolParam(key, raw string) ToolParam {
	return ToolParam{Key: key, Value: json.RawMessage(raw)}
}

func assertToolParamsEqual(t *testing.T, label string, got, want ToolParams) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s params = %v, want %v", label, got, want)
		return
	}
	for index := range got {
		if got[index].Key != want[index].Key ||
			!bytes.Equal(bytes.TrimSpace(got[index].Value), bytes.TrimSpace(want[index].Value)) {
			t.Errorf("%s param %d = %s %s, want %s %s", label, index, got[index].Key, got[index].Value,
				want[index].Key, want[index].Value)
		}
	}
}

func assertCoreToolAliasesCanonicalize(t *testing.T) {
	t.Helper()
	toolAliases := []struct {
		alias string
		want  string
	}{
		{"read", "read_file"},
		{"read_text_file", "read_file"},
		{"write", "write_file"},
		{"create_file", "write_file"},
		{"list_dir", "list_directory"},
		{"ls", "list_directory"},
		{"list", "list_directory"},
		{"mkdir", "create_directory"},
		{"delete", "delete_file"},
		{"rm", "delete_file"},
		{"remove_file", "delete_file"},
	}
	for _, tc := range toolAliases {
		params := ToolParams{testToolParam("file_path", `"a.txt"`)}
		if tc.want == "write_file" {
			params = append(params, testToolParam("content", `"text"`))
		}
		got, err := CanonicalizeCoreExecutionCall(tc.alias, params)
		if err != nil {
			t.Errorf("CanonicalizeCoreExecutionCall(%q): %v", tc.alias, err)
			continue
		}
		if got.Name != tc.want || got.RequestedName != tc.alias || !got.Rewritten {
			t.Errorf("alias %q = %+v, want canonical %q", tc.alias, got, tc.want)
		}
		if len(got.Params) != len(params) || got.Params[0].Key != "path" {
			t.Errorf("alias %q params = %v, want first key path", tc.alias, got.Params)
		}
		if len(got.RenamedParams) != 1 || got.RenamedParams[0] != (RenamedParam{From: "file_path", To: "path"}) {
			t.Errorf("alias %q renamed = %v", tc.alias, got.RenamedParams)
		}
	}
}

func assertCommonCoreParamAliasesCanonicalize(t *testing.T) {
	t.Helper()
	commonAliases := []string{
		"file_path", "filePath", "filepath", "target_file", "absolute_path", "dir_path", "directory", "folder",
	}
	for _, alias := range commonAliases {
		got, err := CanonicalizeCoreExecutionCall("read_file", ToolParams{testToolParam(alias, `"p.txt"`)})
		if err != nil {
			t.Errorf("common alias %q: %v", alias, err)
			continue
		}
		if got.Name != "read_file" || len(got.Params) != 1 || got.Params[0].Key != "path" {
			t.Errorf("common alias %q params = %+v", alias, got)
		}
	}
}

func assertCanonicalCoreParamWins(t *testing.T) {
	t.Helper()
	canonicalWins := []ToolParams{
		{testToolParam("file_path", `"alias.txt"`), testToolParam("path", `"canonical.txt"`)},
		{testToolParam("path", `"canonical.txt"`), testToolParam("file_path", `"alias.txt"`)},
	}
	for index, params := range canonicalWins {
		got, err := CanonicalizeCoreExecutionCall("read_file", params)
		if err != nil {
			t.Fatalf("canonical conflict %d: %v", index, err)
		}
		if len(got.Params) != 1 || got.Params[0].Key != "path" ||
			string(got.Params[0].Value) != `"canonical.txt"` {
			t.Errorf("canonical conflict %d params = %v", index, got.Params)
		}
		if !slices.Equal(got.DroppedParams, []string{"file_path"}) {
			t.Errorf("canonical conflict %d dropped = %v", index, got.DroppedParams)
		}
	}
	plain, err := CanonicalizeCoreExecutionCall("read_file", ToolParams{testToolParam("path", `"a.txt"`)})
	if err != nil {
		t.Fatalf("canonical call: %v", err)
	}
	if plain.Name != "read_file" || plain.Rewritten || len(plain.RenamedParams) != 0 || len(plain.DroppedParams) != 0 {
		t.Errorf("canonical call = %+v, want unchanged", plain)
	}
}

func assertUnsupportedCoreCallsRefuse(t *testing.T) {
	t.Helper()
	for _, name := range []string{"run_command", "fetch_url", "unknown_tool"} {
		if _, err := CanonicalizeCoreExecutionCall(name, nil); !errors.Is(err, ErrUnsupportedExecutionTool) {
			t.Errorf("CanonicalizeCoreExecutionCall(%q) error = %v, want ErrUnsupportedExecutionTool", name, err)
		}
	}
}

func TestCoreToolAliasesCanonicalizeBeforeExecution(t *testing.T) {
	t.Parallel()

	assertCoreToolAliasesCanonicalize(t)
	assertCommonCoreParamAliasesCanonicalize(t)
	assertCanonicalCoreParamWins(t)
	assertUnsupportedCoreCallsRefuse(t)
}

func TestCoreToolParamErrorExact(t *testing.T) {
	t.Parallel()

	const (
		readMsg   = "read_file requires 'path' string param"
		writeMsg  = "write_file requires 'path' and 'content' string params"
		createMsg = "create_directory requires 'path' string param"
		deleteMsg = "delete_file requires 'path' string param"
		searchMsg = "search_files requires 'pattern' string param"
		textMsg   = "search_text requires 'pattern' string param"
		moveMsg   = "move_file requires 'from' and 'to' string params — the retired {source, destination} shape " +
			"is no longer accepted"
		copyMsg  = "copy_file requires 'source' and 'destination' string params"
		patchMsg = "patch_file requires 'search' and 'replace' string params — the retired {patches: [...]} " +
			"array shape is no longer accepted"
		patchPathMsg = "patch_file requires 'path' string param"
	)
	pathParam := ToolParams{testToolParam("path", `"a.txt"`)}
	contentParam := ToolParams{testToolParam("content", `"text"`)}
	bothParams := append(append(ToolParams{}, pathParam...), contentParam...)
	numericPath := ToolParams{testToolParam("path", `42`)}
	var validThenNull, nullThenValid ToolParams
	for raw, target := range map[string]*ToolParams{
		`{"path":"a.txt","path":null}`: &validThenNull,
		`{"path":null,"path":"a.txt"}`: &nullThenValid,
	} {
		if err := json.Unmarshal([]byte(raw), target); err != nil {
			t.Fatalf("unmarshal duplicate params %s: %v", raw, err)
		}
	}
	tests := []struct {
		name    string
		tool    string
		params  ToolParams
		wantMsg string
		wantErr bool
	}{
		{"read missing", "read_file", nil, readMsg, true},
		{"read present", "read_file", pathParam, "", false},
		{"read numeric path", "read_file", numericPath, readMsg, true},
		{"read null path", "read_file", ToolParams{testToolParam("path", `null`)}, readMsg, true},
		{"read duplicate string then null", "read_file", validThenNull, readMsg, true},
		{"read duplicate null then string", "read_file", nullThenValid, readMsg, true},
		{"write missing", "write_file", nil, writeMsg, true},
		{"write only path", "write_file", pathParam, writeMsg, true},
		{"write only content", "write_file", contentParam, writeMsg, true},
		{"write null path", "write_file", ToolParams{
			testToolParam("path", `null`), testToolParam("content", `"text"`),
		}, writeMsg, true},
		{"write null content", "write_file", ToolParams{
			testToolParam("path", `"a.txt"`), testToolParam("content", `null`),
		}, writeMsg, true},
		{"write present", "write_file", bothParams, "", false},
		{"create missing", "create_directory", nil, createMsg, true},
		{"create null path", "create_directory", ToolParams{testToolParam("path", `null`)}, createMsg, true},
		{"create present", "create_directory", pathParam, "", false},
		{"delete missing", "delete_file", nil, deleteMsg, true},
		{"delete null path", "delete_file", ToolParams{testToolParam("path", `null`)}, deleteMsg, true},
		{"delete present", "delete_file", pathParam, "", false},
		{"list optional", "list_directory", nil, "", false},
		{"search files missing", "search_files", nil, searchMsg, true},
		{"search files present", "search_files", ToolParams{testToolParam("pattern", `"*.go"`)}, "", false},
		{"search text missing", "search_text", pathParam, textMsg, true},
		{"search text without path", "search_text", ToolParams{testToolParam("pattern", `"x"`)}, "", false},
		{"move one path", "move_file", ToolParams{testToolParam("from", `"a"`)}, moveMsg, true},
		{"move present", "move_file", ToolParams{
			testToolParam("from", `"a"`), testToolParam("to", `"b"`),
		}, "", false},
		{"copy one path", "copy_file", ToolParams{testToolParam("destination", `"a"`)}, copyMsg, true},
		{"copy present", "copy_file", ToolParams{
			testToolParam("source", `"a"`), testToolParam("destination", `"b"`),
		}, "", false},
		{"patch without path", "patch_file", ToolParams{
			testToolParam("search", `"a"`), testToolParam("replace", `""`),
		}, patchPathMsg, true},
		{"patch array shape", "patch_file", ToolParams{
			testToolParam("path", `"a"`), testToolParam("patches", `[]`),
		}, patchMsg, true},
		{"patch present", "patch_file", ToolParams{
			testToolParam("path", `"a"`), testToolParam("search", `"a"`), testToolParam("replace", `""`),
		}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotMsg, gotErr := CoreExecutionToolParamError(tt.tool, tt.params)
			if gotMsg != tt.wantMsg || gotErr != tt.wantErr {
				t.Errorf("CoreExecutionToolParamError(%q) = (%q, %v), want (%q, %v)",
					tt.tool, gotMsg, gotErr, tt.wantMsg, tt.wantErr)
			}
		})
	}
}

func TestExecutionWriteCallOf(t *testing.T) {
	t.Parallel()

	move := ExecutionWriteCall{Tool: "move_file", Source: "a", Target: "b"}
	forced := ExecutionWriteCall{Tool: "copy_file", Source: "a", Target: "b", Overwrite: true}
	tests := []struct {
		name, tool, params string
		want               ExecutionWriteCall
		wantOK, wantErr    bool
	}{
		{name: "read", tool: "read_file", params: `{"path":"a"}`},
		{name: "search with two aliases", tool: "search_text", params: `{"query":"a","regex":"b"}`},
		{
			name: "write", tool: "write_file", params: `{"path":"a","content":"x"}`,
			want: ExecutionWriteCall{Tool: "write_file", Target: "a"}, wantOK: true,
		},
		{
			name: "write alias", tool: "write", params: `{"file_path":"a","content":"x"}`,
			want: ExecutionWriteCall{Tool: "write_file", Target: "a"}, wantOK: true,
		},
		{
			name: "canonical key wins", tool: "write_file", params: `{"file_path":"b","path":"a","content":"x"}`,
			want: ExecutionWriteCall{Tool: "write_file", Target: "a"}, wantOK: true,
		},
		{
			name: "write overwrite is not a parameter", tool: "write_file", params: `{"path":"a","overwrite":true}`,
			want: ExecutionWriteCall{Tool: "write_file", Target: "a"}, wantOK: true,
		},
		{name: "move", tool: "move_file", params: `{"from":"a","to":"b"}`, want: move, wantOK: true},
		{
			name: "move alias", tool: "mv", params: `{"source":"a","destination":"b","overwrite":false}`,
			want: move, wantOK: true,
		},
		{
			name: "move null overwrite", tool: "mv", params: `{"from":"a","to":"b","overwrite":null}`,
			want: move, wantOK: true,
		},
		{
			name: "copy overwrite", tool: "cp", params: `{"from":"a","to":"b","overwrite":true}`,
			want: forced, wantOK: true,
		},
		{name: "two aliases", tool: "write_file", params: `{"file_path":"a","filepath":"b"}`, wantErr: true},
		{
			name: "two patch aliases", tool: "patch_file",
			params: `{"path":"a","old_string":"x","old_text":"y","replace":""}`, wantErr: true,
		},
		{name: "duplicate canonical key", tool: "delete_file", params: `{"path":"a","path":"b"}`, wantErr: true},
		{name: "missing path", tool: "delete_file", params: `{}`, wantErr: true},
		{name: "missing destination", tool: "copy_file", params: `{"source":"a"}`, wantErr: true},
		{name: "number path", tool: "write_file", params: `{"path":1}`, wantErr: true},
		{name: "text overwrite", tool: "move_file", params: `{"from":"a","to":"b","overwrite":"yes"}`, wantErr: true},
		{name: "unsupported tool", tool: "run_command", params: `{"path":"a"}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var params ToolParams
			if err := json.Unmarshal([]byte(tt.params), &params); err != nil {
				t.Fatal(err)
			}
			got, ok, err := ExecutionWriteCallOf(tt.tool, params)
			if got != tt.want || ok != tt.wantOK || (err != nil) != tt.wantErr {
				t.Fatalf("ExecutionWriteCallOf = %+v, %v, %v", got, ok, err)
			}
		})
	}
}

func TestPlanParamsJSONMapsEveryKind(t *testing.T) {
	t.Parallel()

	params := map[string]schemas.Value{
		"absent":         {Kind: schemas.KindAbsent},
		"null":           {Kind: schemas.KindNull},
		"bool":           {Kind: schemas.KindBool, Bool: true},
		"int":            {Kind: schemas.KindInt, Number: "-42"},
		"float":          {Kind: schemas.KindFloat, Number: "1.250e+2"},
		"string":         {Kind: schemas.KindString, Text: "héllo"},
		"datetime":       {Kind: schemas.KindDatetime, Text: "2026-01-02T03:04:05Z"},
		"local_datetime": {Kind: schemas.KindLocalDatetime, Text: "2026-01-02T03:04:05"},
		"date":           {Kind: schemas.KindDate, Text: "2026-01-02"},
		"time":           {Kind: schemas.KindTime, Text: "03:04:05"},
		"list": {
			Kind: schemas.KindList,
			Items: []schemas.Value{
				{Kind: schemas.KindInt, Number: "1"},
				{Kind: schemas.KindString, Text: "x"},
			},
		},
		"map": {
			Kind: schemas.KindMap,
			Fields: map[string]schemas.Value{
				"nested": {Kind: schemas.KindBool, Bool: false},
				"items": {
					Kind:  schemas.KindList,
					Items: []schemas.Value{{Kind: schemas.KindNull}},
				},
			},
		},
	}
	raw, err := PlanParamsJSON(params)
	if err != nil {
		t.Fatalf("PlanParamsJSON: %v", err)
	}
	want := `{"absent":null,"bool":true,"date":"2026-01-02","datetime":"2026-01-02T03:04:05Z",` +
		`"float":1.250e+2,"int":-42,"list":[1,"x"],"local_datetime":"2026-01-02T03:04:05",` +
		`"map":{"items":[null],"nested":false},"null":null,"string":"héllo","time":"03:04:05"}`
	if string(raw) != want {
		t.Errorf("PlanParamsJSON = %s, want %s", raw, want)
	}
	for name, input := range map[string]map[string]schemas.Value{
		"nil":   nil,
		"empty": {},
	} {
		empty, emptyErr := PlanParamsJSON(input)
		if emptyErr != nil || string(empty) != "{}" {
			t.Errorf("PlanParamsJSON(%s) = %s, %v, want {}", name, empty, emptyErr)
		}
	}
	_, err = PlanParamsJSON(map[string]schemas.Value{"bad": {Kind: schemas.ValueKind("bogus")}})
	if _, ok := errors.AsType[*PlanParamError](err); !ok {
		t.Errorf("unknown kind error = %v, want *PlanParamError", err)
	}
	invalidNumbers := []struct {
		kind schemas.ValueKind
		text string
	}{
		{schemas.KindInt, `"x"`},
		{schemas.KindInt, `"42"`},
		{schemas.KindInt, `true`},
		{schemas.KindInt, `null`},
		{schemas.KindInt, `01`},
		{schemas.KindInt, `+1`},
		{schemas.KindInt, `12abc`},
		{schemas.KindInt, ``},
		{schemas.KindInt, `{}`},
		{schemas.KindFloat, `"x"`},
		{schemas.KindFloat, `false`},
		{schemas.KindFloat, `null`},
		{schemas.KindFloat, `1e`},
		{schemas.KindFloat, `1.2.3`},
		{schemas.KindFloat, `[1]`},
		{schemas.KindFloat, `   `},
	}
	for _, tc := range invalidNumbers {
		_, badErr := PlanParamsJSON(map[string]schemas.Value{
			"bad": {Kind: tc.kind, Number: tc.text},
		})
		if _, ok := errors.AsType[*PlanParamError](badErr); !ok {
			t.Errorf("PlanParamsJSON(%v %q) error = %v, want *PlanParamError", tc.kind, tc.text, badErr)
		}
	}
}

func TestRunCommandToolGateNamesAndSchema(t *testing.T) {
	t.Parallel()

	enabled := CoreExecutionOptions{RunCommandEnabled: true}
	defaultNames := CoreExecutionToolNames()
	if slices.Contains(defaultNames, string(leaf.ToolRunCommand)) {
		t.Fatalf("default CoreExecutionToolNames = %v, must not include run_command", defaultNames)
	}
	enabledNames := CoreExecutionToolNames(enabled)
	if len(enabledNames) != len(defaultNames)+1 ||
		enabledNames[len(enabledNames)-1] != string(leaf.ToolRunCommand) {
		t.Fatalf("enabled CoreExecutionToolNames = %v, want %v plus run_command", enabledNames, defaultNames)
	}
	defaultTools := CoreExecutionTools()
	if slices.ContainsFunc(defaultTools, func(tool Tool) bool { return tool.Name == string(leaf.ToolRunCommand) }) {
		t.Fatalf("default CoreExecutionTools = %v, must not include run_command", defaultTools)
	}
	runCommand := coreToolByName(t, CoreExecutionTools(enabled), string(leaf.ToolRunCommand))
	if runCommand.SideEffectScope == nil || *runCommand.SideEffectScope != leaf.ToolSideEffectSystem {
		t.Errorf("run_command side-effect scope = %v, want %q", runCommand.SideEffectScope, leaf.ToolSideEffectSystem)
	}
	if !slices.Equal(runCommand.Parameters.Required, []string{"command"}) {
		t.Errorf("run_command required = %v, want [command]", runCommand.Parameters.Required)
	}
	if _, ok := runCommand.Parameters.Properties["command"]; !ok {
		t.Errorf("run_command properties = %v, want command", runCommand.Parameters.Properties)
	}
	if args, ok := runCommand.Parameters.Properties["args"]; !ok || args.Type != "array" ||
		args.Items == nil || args.Items.Type != schemaTypeString {
		t.Errorf("run_command args property = %+v, want array of strings", args)
	}
	if cwd, ok := runCommand.Parameters.Properties["cwd"]; !ok || cwd.Type != schemaTypeString {
		t.Errorf("run_command cwd property = %+v, want string", cwd)
	}
	assertCoreToolsRefuseMultipleOptions(t, enabled)
}

func assertCoreToolsRefuseMultipleOptions(t *testing.T, enabled CoreExecutionOptions) {
	t.Helper()
	disabled := CoreExecutionOptions{RunCommandEnabled: false}
	for _, tc := range multipleCoreOptions(enabled, disabled) {
		if names := CoreExecutionToolNames(tc.options...); slices.Contains(names, string(leaf.ToolRunCommand)) {
			t.Errorf("%s: CoreExecutionToolNames = %v, must not include run_command", tc.name, names)
		}
		if tools := CoreExecutionTools(tc.options...); slices.ContainsFunc(
			tools, func(tool Tool) bool { return tool.Name == string(leaf.ToolRunCommand) },
		) {
			t.Errorf("%s: CoreExecutionTools must not include run_command", tc.name)
		}
	}
}

type multipleCoreOptionCase struct {
	name    string
	options []CoreExecutionOptions
}

func multipleCoreOptions(enabled, disabled CoreExecutionOptions) []multipleCoreOptionCase {
	return []multipleCoreOptionCase{
		{"enabled then disabled", []CoreExecutionOptions{enabled, disabled}},
		{"disabled then enabled", []CoreExecutionOptions{disabled, enabled}},
		{"two enabled", []CoreExecutionOptions{enabled, enabled}},
	}
}

func TestRunCommandToolGateValidation(t *testing.T) {
	t.Parallel()

	enabled := CoreExecutionOptions{RunCommandEnabled: true}
	toolName := string(leaf.ToolRunCommand)
	action := schemas.PlanAction{Tool: toolName}
	if err := ValidateCoreExecutionAction(action); !errors.Is(err, ErrUnsupportedExecutionTool) {
		t.Errorf("default run_command action error = %v, want ErrUnsupportedExecutionTool", err)
	}
	if err := ValidateCoreExecutionAction(action, enabled); err != nil {
		t.Errorf("enabled run_command action error = %v, want nil", err)
	}
	plan := testCorePlan(testPlanStep(1, toolName))
	if err := ValidateCoreExecutionPlan(plan); !errors.Is(err, ErrUnsupportedExecutionTool) {
		t.Errorf("run_command plan error = %v, want ErrUnsupportedExecutionTool", err)
	}
	params := ToolParams{testToolParam("command", `"go"`), testToolParam("args", `["test"]`)}
	_, defaultErr := CanonicalizeCoreExecutionCall(toolName, params)
	if !errors.Is(defaultErr, ErrUnsupportedExecutionTool) {
		t.Errorf("default run_command canonicalize error = %v, want ErrUnsupportedExecutionTool", defaultErr)
	}
	canonical, err := CanonicalizeCoreExecutionCall(toolName, params, enabled)
	if err != nil || canonical.Name != toolName {
		t.Errorf("enabled run_command canonicalize = %+v, %v", canonical, err)
	}
	if msg, invalid := CoreExecutionToolParamError(toolName, nil, enabled); !invalid ||
		msg != "run_command requires 'command' string param" {
		t.Errorf("run_command missing command = (%q, %v), want exact refusal", msg, invalid)
	}
	if msg, invalid := CoreExecutionToolParamError(
		toolName, ToolParams{testToolParam("command", `"go"`)}, enabled,
	); invalid || msg != "" {
		t.Errorf("run_command present command = (%q, %v), want accepted", msg, invalid)
	}
	assertCoreActionRefusesMultipleOptions(t, enabled, toolName, action, params)
}

func assertCoreActionRefusesMultipleOptions(
	t *testing.T, enabled CoreExecutionOptions, toolName string, action schemas.PlanAction, params ToolParams,
) {
	t.Helper()
	disabled := CoreExecutionOptions{RunCommandEnabled: false}
	for _, tc := range multipleCoreOptions(enabled, disabled) {
		if err := ValidateCoreExecutionAction(action, tc.options...); !errors.Is(err, ErrUnsupportedExecutionTool) {
			t.Errorf("%s: run_command action error = %v, want ErrUnsupportedExecutionTool", tc.name, err)
		}
		if _, err := CanonicalizeCoreExecutionCall(toolName, params, tc.options...); !errors.Is(
			err, ErrUnsupportedExecutionTool,
		) {
			t.Errorf("%s: run_command canonicalize error = %v, want ErrUnsupportedExecutionTool", tc.name, err)
		}
		if msg, invalid := CoreExecutionToolParamError(toolName, nil, tc.options...); invalid || msg != "" {
			t.Errorf("%s: run_command missing command = (%q, %v), want no match", tc.name, msg, invalid)
		}
	}
}

func TestCanonicalWorkPathAcceptsSafeAndRejectsUnsafe(t *testing.T) {
	t.Parallel()

	longSafe := strings.Repeat("a", leaf.MaxPortalPathBytes)
	depthAtCap := strings.Repeat("d/", TreeDepthCap-1) + "f"
	depthOverCap := strings.Repeat("d/", TreeDepthCap) + "f"
	safe := []string{
		"a.txt", "dir/sub/file.txt", "a/ b.txt", ".gitignore", "foo/.github/file", "файл.txt", longSafe,
		depthAtCap,
	}
	for _, raw := range safe {
		got, ok := CanonicalWorkPath(raw)
		if !ok || got != raw {
			t.Errorf("CanonicalWorkPath(%q) = (%q, %v), want accepted", raw, got, ok)
		}
	}
	unsafe := []string{
		"", "/abs/path", `\abs\path`, `dir\file`, "a//b", "./a", "a/./b", "../a", "a/../b", ".",
		"..", "a/", "/", ".git/config", "a/.GIT/config", "a/.Git/file", "a/.git", "a\x00b",
		"a\nb", "a\tb", "a\x7fb", strings.Repeat("a", leaf.MaxPortalPathBytes+1),
		string([]byte{0xff, 'a'}),
		"a\u0085b", "a\u009bb", "a\u202eb", "a\u2028b", "a\u2029b", "a\u200bb",
		".git ", ".git.", "git~1", "a/.git /config", "a/.git./config", "a/git~1/config",
		depthOverCap,
	}
	for _, raw := range unsafe {
		if got, ok := CanonicalWorkPath(raw); ok {
			t.Errorf("CanonicalWorkPath(%q) = (%q, true), want refusal", raw, got)
		}
	}
}
