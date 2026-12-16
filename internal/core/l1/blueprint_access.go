package l1

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
)

// BlueprintAccessGrant is the trusted host grant for one role and generation.
type BlueprintAccessGrant struct {
	Tenant     string
	Role       string
	Generation uint64
	Read       bool
	Write      bool
	Tools      []string
}

// BlueprintAccess is the effective access of one loaded Blueprint.
type BlueprintAccess struct {
	Tenant         string
	Role           string
	Generation     uint64
	Read           bool
	Write          bool
	Capabilities   []string
	PermittedTools []string
	ReadOnly       bool
}

// BlueprintAccessError reports a refused access resolution with a bounded category.
type BlueprintAccessError struct {
	Category string
}

// Error returns the category and no authored value.
func (e *BlueprintAccessError) Error() string { return "blueprint access: " + e.Category }

// DefaultReadOnlyTools is the read-only tool set of a Blueprint with no declaration.
func DefaultReadOnlyTools() []string {
	return sortedUnique([]string{
		string(leaf.ToolReadFile), string(leaf.ToolListDirectory), string(leaf.ToolSearchFiles),
		string(leaf.ToolGrepSearch), string(leaf.ToolGitInfo), string(leaf.ToolSearchMemory),
	})
}

// ResolveBlueprintAccess intersects the loaded declaration with the trusted base grant.
// A missing Blueprint or an empty or omitted declaration uses the granted subset of the default read-only set.
// A declaration can only narrow the base grant; it cannot create a role, generation or operation.
func ResolveBlueprintAccess(loaded *LoadedBlueprint, grant BlueprintAccessGrant) (BlueprintAccess, error) {
	access := BlueprintAccess{
		Tenant: grant.Tenant, Role: grant.Role, Generation: grant.Generation,
		Read: grant.Read, Write: grant.Write,
	}
	if loaded == nil {
		return withDefaultTools(access, grant, nil), nil
	}
	if loaded.AgentRole != "" && loaded.AgentRole != grant.Role {
		return BlueprintAccess{}, &BlueprintAccessError{Category: "role_mismatch"}
	}
	declaredTools := loaded.Frontmatter.PermittedTools
	if !declaredTools.IsSet() || len(declaredTools.Value) == 0 {
		return withDefaultTools(access, grant, loaded.Capabilities), nil
	}
	tools, err := canonicalTools(declaredTools.Value)
	if err != nil {
		return BlueprintAccess{}, err
	}
	access.PermittedTools = intersect(tools, grant.Tools)
	access.Capabilities = sortedUnique(loaded.Capabilities)
	access.ReadOnly = l0.IsReadOnlyAgentCapabilities(nil, access.PermittedTools)
	if access.ReadOnly {
		access.Write = false
	}
	return access, nil
}

func withDefaultTools(access BlueprintAccess, grant BlueprintAccessGrant, capabilities []string) BlueprintAccess {
	access.Capabilities = sortedUnique(capabilities)
	access.PermittedTools = intersect(DefaultReadOnlyTools(), grant.Tools)
	access.ReadOnly = true
	access.Write = false
	return access
}

// canonicalTools maps interpreted declarations to canonical leaf tool identifiers.
func canonicalTools(tools []string) ([]string, error) {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		canonical, ok := canonicalTool(tool)
		if !ok {
			return nil, &BlueprintAccessError{Category: "invalid_declaration"}
		}
		out = append(out, canonical)
	}
	return sortedUnique(out), nil
}

func canonicalTool(tool string) (string, bool) {
	trimmed := strings.TrimSpace(tool)
	aliases := map[string]string{
		"read": string(leaf.ToolReadFile), "read_file": string(leaf.ToolReadFile),
		"list": string(leaf.ToolListDirectory), "list_directory": string(leaf.ToolListDirectory),
		"search": string(leaf.ToolSearchFiles), "search_files": string(leaf.ToolSearchFiles),
		"grep": string(leaf.ToolGrepSearch), "grep_search": string(leaf.ToolGrepSearch),
		"search_text": string(leaf.ToolGrepSearch),
		"git_info":    string(leaf.ToolGitInfo), "git_status": string(leaf.ToolGitInfo),
		"git_log": string(leaf.MCPToolGitLog), "search_memory": string(leaf.ToolSearchMemory),
		"write": string(leaf.ToolWriteFile), "write_file": string(leaf.ToolWriteFile),
		"patch_file": string(leaf.ToolPatchFile), "fetch_url": string(leaf.ToolFetchURL),
		"query_relationships":     string(leaf.ToolQueryRelationships),
		"find_dependents":         string(leaf.ToolWhoDependsOn),
		"query_symbols":           string(leaf.ToolQuerySymbols),
		"get_module_dependencies": string(leaf.ToolGetModuleDependencies),
		"create_directory":        string(leaf.ToolCreateDirectory), "run_command": string(leaf.ToolRunCommand),
		"run_deno_task": string(leaf.ToolDenoTask), "move_file": string(leaf.ToolMoveFile),
		"git_commit": string(leaf.ToolGitCommit), "git_create_branch": string(leaf.ToolGitCreateBranch),
	}
	name, ok := aliases[strings.ToLower(trimmed)]
	return name, ok
}

func intersect(items, base []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if slices.Contains(base, item) {
			out = append(out, item)
		}
	}
	return sortedUnique(out)
}

// BlueprintAccessConsumer applies the effective access to one scoped reader and writer.
type BlueprintAccessConsumer struct {
	access BlueprintAccess
	reader *platform.RootReader
	writer *platform.RootWriter
}

// NewBlueprintAccessConsumer binds the effective access to the host capabilities.
func NewBlueprintAccessConsumer(
	access BlueprintAccess, reader *platform.RootReader, writer *platform.RootWriter,
) (*BlueprintAccessConsumer, error) {
	if reader == nil {
		return nil, &BlueprintAccessError{Category: "missing_reader"}
	}
	return &BlueprintAccessConsumer{access: access, reader: reader, writer: writer}, nil
}

// Read returns one file when the effective access permits a read.
func (c *BlueprintAccessConsumer) Read(ctx context.Context, name string) ([]byte, error) {
	if !c.access.Read || !platform.ReaderMatchesScope(c.reader, c.access.Tenant, c.access.Generation) {
		return nil, &BlueprintAccessError{Category: "denied_read"}
	}
	return c.reader.Read(ctx, name)
}

// Write replaces one file when the effective access permits a write.
func (c *BlueprintAccessConsumer) Write(ctx context.Context, content []byte) error {
	if !c.access.Write || c.writer == nil ||
		!platform.WriterMatchesScope(c.writer, c.access.Tenant, c.access.Generation) {
		return &BlueprintAccessError{Category: "denied_write"}
	}
	return c.writer.Replace(ctx, content)
}

// IsBlueprintAccessError reports whether err is a refused blueprint access.
func IsBlueprintAccessError(err error) bool {
	var rejected *BlueprintAccessError
	return errors.As(err, &rejected)
}
