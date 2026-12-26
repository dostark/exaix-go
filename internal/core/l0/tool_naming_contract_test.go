package l0

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func testMCPOnlyToolNames() []string {
	return []string{string(leaf.MCPToolGitStatus), string(leaf.MCPToolGitLog), string(leaf.MCPToolGitWorktree)}
}

func testSharedToolOperations() []string {
	return []string{
		string(leaf.MCPToolReadFile), string(leaf.MCPToolWriteFile), string(leaf.MCPToolRunCommand),
		string(leaf.MCPToolListDirectory), string(leaf.MCPToolSearchFiles), string(leaf.MCPToolCreateDirectory),
		string(leaf.MCPToolPatchFile), string(leaf.MCPToolDeleteFile), string(leaf.MCPToolMoveFile),
		string(leaf.MCPToolGitCreateBranch), string(leaf.MCPToolGitCommit),
		string(leaf.MCPToolPortalSymbols), string(leaf.MCPToolQuerySymbolReferences),
	}
}

func testToolNameVerbs() []string {
	return []string{
		string(leaf.ActionKindRead), string(leaf.ActionKindWrite), "list", "search", "create", "run", "fetch",
		"move", "copy", string(leaf.PermissionActionDelete), "patch", "find", "query", "get", "remember",
		string(leaf.PortalOperationGit), "exaix",
	}
}

func TestCanonicalToolNamesFollowVerbPolicy(t *testing.T) {
	snakeCase := regexp.MustCompile(`^[a-z]+(_[a-z]+)+$`)
	verbs := testToolNameVerbs()

	checkName := func(source, name string) {
		t.Helper()
		if !snakeCase.MatchString(name) {
			t.Errorf("%s tool name %q is not lowercase snake_case", source, name)
			return
		}
		prefix, _, _ := strings.Cut(name, "_")
		if !slices.Contains(verbs, prefix) {
			t.Errorf("%s tool name %q has verb %q outside testToolNameVerbs()", source, name, prefix)
		}
	}

	for _, name := range leaf.NativeToolNames() {
		checkName("NativeToolNames", name)
	}
	for _, name := range testSharedToolOperations() {
		checkName("SharedToolOperations", name)
	}
	for _, name := range testMCPOnlyToolNames() {
		checkName("McpOnlyToolNames", name)
	}
}

func TestToolAliasesNeverShadowCanonicalNames(t *testing.T) {
	for alias, entry := range leaf.ToolAliases() {
		if isCanonicalToolName(alias) {
			t.Errorf("tool alias %q shadows a canonical ToolName or McpToolName", alias)
		}
		target := entry["canonical"]
		if !isCanonicalToolName(target) {
			t.Errorf("tool alias %q maps to non-canonical target %q", alias, target)
		}
		if got := CanonicalizeToolName(alias); got != target {
			t.Errorf("CanonicalizeToolName(%q) = %q, want %q", alias, got, target)
		}
	}
}

func TestRetiredToolNamesAreRejected(t *testing.T) {
	for retired, replacement := range leaf.RetiredToolRenames() {
		if !IsRejectedNativeToolName(retired) {
			t.Errorf("IsRejectedNativeToolName(%q) = false, want true", retired)
		}
		if !isCanonicalToolName(replacement) {
			t.Errorf("RetiredToolRenames[%q] target %q is not canonical", retired, replacement)
		}
		if hint, ok := RetiredToolRenameHint(retired); !ok || !strings.Contains(hint, replacement) {
			t.Errorf("RetiredToolRenameHint(%q) = (%q, %v), want hint containing %q", retired, hint, ok, replacement)
		}
	}
	for _, retired := range retiredNativeNames() {
		if !IsRejectedNativeToolName(retired) {
			t.Errorf("IsRejectedNativeToolName(%q) = false, want true", retired)
		}
	}
}

func TestNativeToolVariantsAreRejected(t *testing.T) {
	for _, native := range leaf.NativeToolNames() {
		for _, variant := range []string{strings.ToUpper(native), " " + native + " "} {
			if !IsRejectedNativeToolName(variant) {
				t.Errorf("IsRejectedNativeToolName(%q) = false, want true", variant)
			}
			if got := CanonicalizeToolName(variant); got != variant {
				t.Errorf("CanonicalizeToolName(%q) = %q, want unchanged variant", variant, got)
			}
		}
	}
}

func TestSharedToolOperationsExistInBothCatalogs(t *testing.T) {
	for _, canonical := range testSharedToolOperations() {
		if _, err := leaf.ParseToolName(canonical); err != nil {
			t.Errorf("SharedToolOperations entry %q failed leaf.ParseToolName: %v", canonical, err)
		}
		if _, err := leaf.ParseMCPToolName(canonical); err != nil {
			t.Errorf("SharedToolOperations entry %q failed leaf.ParseMCPToolName: %v", canonical, err)
		}
	}
}
