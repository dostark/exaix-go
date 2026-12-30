package l0

import (
	jsonv2 "encoding/json/v2"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// This limit bounds the guidance text of one tool.
	aciFragmentMaxRunes  = 4096
	aciFragmentSeparator = "\n\n"

	aciExampleFile     = "src/example.ts"
	aciExampleGreeting = "src/greeting.ts"
	aciExamplePackage  = "packages/core"
)

// AciExample is one worked call of a tool.
type AciExample struct {
	Input             map[string]any
	Output, Rationale string
}

// AciAntiExample is one wrong call of a tool.
type AciAntiExample struct {
	Input    map[string]any
	WhyWrong string
}

// AciDoc is the guidance that tells a model when and how to use one tool.
type AciDoc struct {
	Summary, WhenToUse, WhenNotToUse string
	Example                          AciExample
	AntiExample                      AciAntiExample
}

// RenderAciDocFragments renders the guidance of the visible tools in catalog order. A fragment that does not
// fit in maxRunes is left out whole, and a later smaller one can still fit. The bound does not count the
// separators. The function reports truncated when it leaves out a fragment.
func RenderAciDocFragments(tools []Tool, visible []string, maxRunes int) (text string, truncated bool) {
	fragments := make([]string, 0, len(tools))
	used := 0
	for _, tool := range tools {
		if tool.AciDoc == nil || tool.SideEffectScope == nil || !slices.Contains(visible, tool.Name) {
			continue
		}
		fragment := aciFragment(tool.Name, *tool.AciDoc, *tool.SideEffectScope)
		size := utf8.RuneCountInString(fragment)
		if size > aciFragmentMaxRunes || used+size > maxRunes {
			truncated = true
			continue
		}
		used += size
		fragments = append(fragments, fragment)
	}
	return strings.Join(fragments, aciFragmentSeparator), truncated
}

func aciFragment(name string, doc AciDoc, scope leaf.ToolSideEffectScope) string {
	return strings.Join([]string{
		"### " + name,
		"Summary: " + aciJSON(doc.Summary),
		"When to use: " + aciJSON(doc.WhenToUse),
		"When NOT to use: " + aciJSON(doc.WhenNotToUse),
		"Side effects: " + string(scope),
		"Example input: " + aciJSON(doc.Example.Input),
		"Example output: " + aciJSON(doc.Example.Output),
		"Example rationale: " + aciJSON(doc.Example.Rationale),
		"Anti-example input (do NOT do this): " + aciJSON(doc.AntiExample.Input),
		"Anti-example why wrong: " + aciJSON(doc.AntiExample.WhyWrong),
	}, "\n")
}

// aciJSON quotes a document value, so its line breaks and quotation marks cannot change the prompt structure.
func aciJSON(value any) string {
	raw, _ := jsonv2.Marshal(value, jsonv2.Deterministic(true)) // the documents hold only JSON values
	return string(raw)
}

// Immutable ACI guidance table for the core execution tools.
//
//nolint:gochecknoglobals // Immutable ACI guidance table initialized once.
var executionAciDocs = map[string]*AciDoc{
	string(leaf.ToolReadFile): {
		Summary: "Reads the complete text content of exactly one file at a known path.",
		WhenToUse: "Use when you already know a file's path and need to see or analyze its full content, " +
			"e.g. before editing it or to answer a question about its contents.",
		WhenNotToUse: "Do not use to locate files by name or pattern (use search_files) or to find a " +
			"string across many files (use search_text) — read_file takes exactly one literal path and has no " +
			"glob or pattern support.",
		Example: AciExample{
			Input:  map[string]any{toolParamPath: aciExampleFile},
			Output: "export function example(): string {\n  return \"ok\";\n}\n",
			Rationale: "The caller already knows the exact path from a prior list_directory or " +
				"search_files call and needs the file's full text before patching it.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{toolParamPath: "src/**/*.ts", "recursive": true},
			WhyWrong: "read_file's only parameter is a single literal `path`; there is no `recursive` " +
				"option, and a glob pattern like 'src/**/*.ts' will fail to resolve as a literal file path — " +
				"use search_files to resolve the glob to concrete paths first, then read_file once per match.",
		},
	},
	string(leaf.ToolWriteFile): {
		Summary: "Writes new content to a file, creating it if missing or replacing it entirely if it " +
			"exists.",
		WhenToUse: "Use when creating a brand-new file or intentionally replacing a file's entire content " +
			"with fully-known text.",
		WhenNotToUse: "Do not use for small, targeted edits to an existing file — use patch_file, which " +
			"fails loudly if its search text doesn't match exactly once rather than silently discarding " +
			"unrelated existing content.",
		Example: AciExample{
			Input: map[string]any{
				toolParamPath:    aciExampleGreeting,
				toolParamContent: "export function greet(name: string): string {\n  return `Hello, ${name}!`;\n}\n",
			},
			Output: aciExampleGreeting,
			Rationale: "Creating a brand-new file with fully-known content is exactly write_file's " +
				"purpose; there is no existing content to preserve.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{toolParamPath: aciExampleGreeting},
			WhyWrong: "write_file requires both path and content; omitting content leaves nothing to " +
				"write and the call fails validation instead of guessing or truncating the file.",
		},
	},
	string(leaf.ToolListDirectory): {
		Summary: "Lists the file and subdirectory names at a given path, one directory level deep.",
		WhenToUse: "Use to explore a directory's structure or confirm a file or directory exists before " +
			"acting on it.",
		WhenNotToUse: "Do not use to find files by name pattern across a directory tree — use " +
			"search_files, which supports glob matching and recurses; list_directory only lists one literal " +
			"directory's immediate contents.",
		Example: AciExample{
			Input: map[string]any{toolParamPath: "packages/core/src"},
			Output: "{\"entries\":[{\"name\":\"types\",\"isDirectory\":true}," +
				"{\"name\":\"index.ts\",\"isDirectory\":false}]}",
			Rationale: "Confirms what exists directly under packages/core/src before deciding whether to " +
				"read_file a specific entry.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{toolParamPath: aciExamplePackage, toolParamPattern: "**/*.ts"},
			WhyWrong: "list_directory has no `pattern` parameter — glob matching belongs to " +
				"search_files; list_directory only lists the literal directory named by `path`, one level deep.",
		},
	},
	string(leaf.ToolSearchFiles): {
		Summary: "Finds files whose path matches a glob pattern under a directory.",
		WhenToUse: "Use when you know a file naming pattern but not the exact path, e.g. finding all test " +
			"files.",
		WhenNotToUse: "Do not use to search inside file contents for a string or regex — use search_text " +
			"instead; search_files only matches file names/paths against a glob, never file contents.",
		Example: AciExample{
			Input:  map[string]any{toolParamPattern: "**/*_test.ts", toolParamPath: aciExamplePackage},
			Output: "{\"files\":[\"packages/core/tests/foo_test.ts\",\"packages/core/tests/bar_test.ts\"]}",
			Rationale: "Locates every test file under packages/core by name pattern without needing to " +
				"already know each one's exact path.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{toolParamPath: aciExamplePackage, "glob": "*.ts"},
			WhyWrong: "search_files' glob-pattern parameter is named `pattern`, not `glob` — this omits " +
				"the required `pattern` field entirely.",
		},
	},
	string(leaf.ToolCreateDirectory): {
		Summary: "Creates a directory and any missing parent directories at the given path.",
		WhenToUse: "Use before writing or moving files into a directory that may not exist yet; safe to " +
			"call even if the directory already exists.",
		WhenNotToUse: "Do not use to create a file — create_directory only creates directories; use " +
			"write_file to create a file's content.",
		Example: AciExample{
			Input:     map[string]any{toolParamPath: "packages/newmodule/src"},
			Output:    "packages/newmodule/src",
			Rationale: "Ensures the full parent chain exists before write_file targets a file inside it.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{},
			WhyWrong: "create_directory requires a path; omitting it leaves the tool with no target and " +
				"it fails validation instead of defaulting to a location.",
		},
	},
	string(leaf.ToolGrepSearch): {
		Summary: "Searches file contents under a directory for a string or regex pattern, returning " +
			"line-level matches.",
		WhenToUse: "Use to find where a specific string, function name, or pattern appears across many " +
			"files, without knowing which file contains it.",
		WhenNotToUse: "Do not use to find files by name — use search_files; search_text only matches file " +
			"contents, and a wide, unbounded `path` on a common pattern can return far more matches than " +
			"useful.",
		Example: AciExample{
			Input: map[string]any{toolParamPattern: "function greet", toolParamPath: "src"},
			Output: "[{\"file\":\"src/greeting.ts\",\"line\":1,\"content\":\"export function greet(name: " +
				"string): string {\"}]",
			Rationale: "Locates the exact file and line defining `greet` without first needing to know " +
				"which file it lives in.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{toolParamPattern: "greeting.ts"},
			WhyWrong: "search_text requires both pattern and path — path bounds the search to a " +
				"directory; omitting it leaves the tool with no root to scan.",
		},
	},
	string(leaf.ToolMoveFile): {
		Summary:   "Moves or renames a file from one path to another, removing the source.",
		WhenToUse: "Use to relocate or rename a file while keeping its content unchanged.",
		WhenNotToUse: "Do not use to duplicate a file while keeping the original in place — use " +
			"copy_file; move_file always removes the source path.",
		Example: AciExample{
			Input:  map[string]any{"from": "src/old_name.ts", "to": "src/new_name.ts"},
			Output: "{\"from\":\"src/old_name.ts\",\"to\":\"src/new_name.ts\"}",
			Rationale: "Renames a file in place after choosing a clearer name, without a separate delete " +
				"step.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{"from": "src/a.ts"},
			WhyWrong: "move_file requires both from and to — to is missing entirely, leaving no " +
				"destination.",
		},
	},
	string(leaf.ToolCopyFile): {
		Summary: "Copies a file to a new destination path, leaving the original file in place.",
		WhenToUse: "Use to duplicate a file — e.g. creating a variant or backup — without removing the " +
			"source.",
		WhenNotToUse: "Do not use for a pure rename or relocation where the original should no longer " +
			"exist — use move_file, which avoids leaving an orphaned duplicate behind.",
		Example: AciExample{
			Input:  map[string]any{"source": "config/default.json", "destination": "config/staging.json"},
			Output: "{\"source\":\"config/default.json\",\"destination\":\"config/staging.json\"}",
			Rationale: "Creates a staging-specific config by duplicating the default one, to be edited " +
				"independently.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{"source": "config/default.json"},
			WhyWrong: "copy_file requires both source and destination; omitting destination gives the " +
				"tool nowhere to write the copy.",
		},
	},
	string(leaf.ToolDeleteFile): {
		Summary: "Permanently removes a single file at the given path.",
		WhenToUse: "Use only when a specific file is confirmed no longer needed and its removal is " +
			"intentional and irreversible.",
		WhenNotToUse: "Do not use to empty a file's content while keeping it in place — use write_file " +
			"with empty content; delete_file removes the file entry itself.",
		Example: AciExample{
			Input:  map[string]any{toolParamPath: "src/deprecated_helper.ts"},
			Output: "src/deprecated_helper.ts",
			Rationale: "Removes a file already confirmed (via search_text) to have zero remaining " +
				"references, after its logic was migrated elsewhere.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{toolParamPath: []any{"src/a.tmp", "src/b.tmp"}},
			WhyWrong: "delete_file's path parameter is a single literal file path (a string), not an " +
				"array — there is no batch-delete parameter; resolve matches with search_files first and " +
				"delete each one individually.",
		},
	},
	string(leaf.ToolPatchFile): {
		Summary: "Applies a targeted search-and-replace patch to an existing file without rewriting its " +
			"full content.",
		WhenToUse: "Use for small, targeted edits to an existing file — e.g. fixing a bug or refactoring " +
			"one line — when the search string is unique in the file.",
		WhenNotToUse: "Do not use to create a new file or replace a file's entire content — use " +
			"write_file; patch_file requires the search string to already exist exactly once and fails if it's " +
			"missing or ambiguous.",
		Example: AciExample{
			Input: map[string]any{
				toolParamPath: aciExampleGreeting,
				"search":      "return `Hello, ${name}!`;",
				"replace":     "return `Hi there, ${name}!`;",
			},
			Output: aciExampleGreeting,
			Rationale: "Changes one specific line's wording without touching the rest of the file, " +
				"keeping the diff minimal and reviewable.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{toolParamPath: aciExampleGreeting, "search": "return"},
			WhyWrong: "patch_file requires path, search, AND replace — replace is missing, leaving " +
				"nothing to substitute.",
		},
	},
	string(leaf.ToolRunCommand): {
		Summary: "Runs one allowlisted command with an explicit argument vector and no shell in an offline " +
			"command container.",
		WhenToUse: "Use to run one allowlisted build, test or inspection command, such as `go test ./...`, " +
			"with a string `args` array and an optional relative `cwd` when you need real command output.",
		WhenNotToUse: "Do not use for a shell pipeline, command substitution or shell builtin — run_command " +
			"starts one allowlisted program directly with `args`; use file tools for reading and editing files.",
		Example: AciExample{
			Input: map[string]any{
				toolParamCommand: "go",
				toolParamArgs:    []string{"test", "./..."},
				toolParamCwd:     "packages/core",
			},
			Output: "{\"exit_code\":0,\"stdout\":\"ok  github.com/example/core\\n\"," +
				"\"stderr\":\"\",\"truncated\":false}",
			Rationale: "Runs the Go test suite offline from the relative working directory and returns the " +
				"bounded exit code and output for the next step.",
		},
		AntiExample: AciAntiExample{
			Input: map[string]any{
				toolParamCommand: "sh",
				toolParamArgs:    []string{"-c", "go test ./... && go vet ./..."},
			},
			WhyWrong: "run_command takes one allowlisted program with a string `args` array and no shell; a " +
				"shell like `sh -c`, shell operators like `&&` or a shell trap are refused with " +
				"`program_not_allowed`. Call `go` with `args: [\"test\", \"./...\"]` instead.",
		},
	},
}
