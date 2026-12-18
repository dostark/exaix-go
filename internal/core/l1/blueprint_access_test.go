//layercheck:host-test reads and writes real files through scoped capabilities

package l1_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const accessFileName = "agent.md"

func accessGrant() l1.BlueprintAccessGrant {
	return l1.BlueprintAccessGrant{
		Tenant: "tenant-a", Role: "agent-a", Generation: 3, Read: true, Write: true,
		Tools: []string{
			"git_commit", "git_create_branch", "git_info", "list_directory",
			"read_file", "search_files", "search_memory", "search_text", "write_file",
		},
	}
}

type accessFixture struct {
	path string
}

func newAccessFixture(t *testing.T) accessFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), accessFileName)
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	return accessFixture{path: path}
}

func openAccessConsumer(t *testing.T, access l1.BlueprintAccess, fixture accessFixture) *l1.BlueprintAccessConsumer {
	t.Helper()
	return openAccessConsumerAtGeneration(t, access, fixture, access.Generation)
}

func openAccessConsumerAtGeneration(
	t *testing.T, access l1.BlueprintAccess, fixture accessFixture, generation uint64,
) *l1.BlueprintAccessConsumer {
	t.Helper()
	roots := platform.NewScopedRoots()
	t.Cleanup(func() { _ = roots.Close() })
	grant := platform.RootGrant{
		Tenant: "tenant-a", Resource: "agent", RootID: "agent-root",
		Operations: []platform.Operation{
			platform.OperationRead, platform.OperationWrite, platform.OperationPublish,
		},
		Generation: generation, Profile: platform.QualifiedProfile("private-fixture"),
	}
	if err := roots.Activate(grant, filepath.Dir(fixture.path)); err != nil {
		t.Fatal(err)
	}
	request := platform.AccessRequest{Tenant: "tenant-a", Resource: "agent", Generation: generation}
	reader, err := roots.Reader(request)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := roots.Writer(request, accessFileName)
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := l1.NewBlueprintAccessConsumer(access, reader, writer)
	if err != nil {
		t.Fatal(err)
	}
	return consumer
}

func TestBlueprintAccessEmptyBaseKeepsNoTools(t *testing.T) {
	grant := accessGrant()
	declared := loadAccessBlueprint(t,
		"---\ncapabilities: [write_file]\npermitted_tools: [read_file, write_file]\n---\nBody", grant.Role)
	for _, tools := range [][]string{nil, {}} {
		grant.Tools = tools
		for _, loaded := range []*l1.LoadedBlueprint{nil, declared} {
			access, err := l1.ResolveBlueprintAccess(loaded, grant)
			if err != nil || len(access.PermittedTools) != 0 || access.Write {
				t.Errorf("access = %+v, error = %v; want no tools or writes", access, err)
			}
		}
	}
}

func TestBlueprintAccessStaleWriterIsDenied(t *testing.T) {
	grant := accessGrant()
	loaded := loadAccessBlueprint(t, "---\npermitted_tools: [write_file]\n---\nBody", grant.Role)
	access, err := l1.ResolveBlueprintAccess(loaded, grant)
	if err != nil || !access.Write {
		t.Fatalf("access = %+v, error = %v; want write at generation %d", access, err, grant.Generation)
	}
	fixture := newAccessFixture(t)
	consumer := openAccessConsumerAtGeneration(t, access, fixture, grant.Generation-1)
	if writeErr := consumer.Write(t.Context(), []byte("changed")); !l1.IsBlueprintAccessError(writeErr) {
		t.Errorf("write error = %v, want a denial", writeErr)
	}
	after, err := os.ReadFile(fixture.path)
	if err != nil || string(after) != "original" {
		t.Fatalf("file = %q, %v; want unchanged", after, err)
	}
}

func TestCoreL1GoSpecCasesRemainCovered(t *testing.T) {
	t.Run("config startup precedence", checkStartupSourcePrecedence)
	t.Run("effective Blueprint access", checkEffectiveBlueprintAccess)
}

func checkStartupSourcePrecedence(t *testing.T) {
	t.Helper()
	registry := l1.NewConfigRegistry()
	const key = "sample.setting"
	const envKey = "EXA_SAMPLE_SETTING"
	err := registry.Register(l1.ConfigDefinition{
		Key: key, Description: "Sample setting", EnvKey: envKey, Value: l1.TextValue("registered"),
		Sources: l1.SourceExplicitOverride | l1.SourceBootEnvironment | l1.SourceAuthoredTOML,
	})
	if err != nil {
		t.Fatal(err)
	}
	explicit := "explicit"
	sources := l1.ConfigSources{
		Overrides:   []l1.ConfigOverride{{Key: key, Value: &explicit}},
		Environment: fakeEnv{envKey: "environment"},
		TOML:        map[string]l1.ConfigValue{key: l1.TextValue("toml")},
	}
	for _, want := range []string{"explicit", "environment", "toml", "registered"} {
		got, resolveErr := registry.Resolve(key, sources)
		if resolveErr != nil || got.Kind != l1.ConfigValueText || got.Text != want {
			t.Fatalf("resolved value = %+v, error = %v; want %q", got, resolveErr, want)
		}
		switch want {
		case "explicit":
			sources.Overrides = nil
		case "environment":
			sources.Environment = nil
		case "toml":
			sources.TOML = nil
		}
	}
}

func checkEffectiveBlueprintAccess(t *testing.T) {
	t.Helper()
	grant := accessGrant()
	grant.Tools = []string{"read_file"}
	loaded := loadAccessBlueprint(t, "---\npermitted_tools: [git_info, read_file]\n---\nBody", grant.Role)
	access, err := l1.ResolveBlueprintAccess(loaded, grant)
	if err != nil || !access.ReadOnly || access.Write || !slices.Equal(access.PermittedTools, grant.Tools) {
		t.Fatalf("access = %+v, error = %v; want the granted read tool only", access, err)
	}
	fixture := newAccessFixture(t)
	consumer := openAccessConsumer(t, access, fixture)
	if got, readErr := consumer.Read(t.Context(), accessFileName); readErr != nil || string(got) != "original" {
		t.Fatalf("read = %q, %v; want the original bytes", got, readErr)
	}
	if writeErr := consumer.Write(t.Context(), []byte("changed")); !l1.IsBlueprintAccessError(writeErr) {
		t.Errorf("write error = %v, want a denial", writeErr)
	}
}

func loadAccessBlueprint(t *testing.T, content, role string) *l1.LoadedBlueprint {
	t.Helper()
	source := &memorySource{key: role, files: map[string]string{role: content}}
	loaded, err := l1.LoadBlueprint(t.Context(), source, role, "")
	if err != nil {
		t.Fatal(err)
	}
	return &loaded
}

func TestMissingBlueprintDefaultsToReadOnly(t *testing.T) {
	grant := accessGrant()
	cases := []struct {
		name    string
		content string
	}{
		{"yaml omitted", "---\nname: Agent A\n---\nBody"},
		{"explicit empty", "---\nname: Agent A\npermitted_tools: []\n---\nBody"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			access, err := l1.ResolveBlueprintAccess(loadAccessBlueprint(t, tt.content, grant.Role), grant)
			if err != nil {
				t.Fatal(err)
			}
			checkReadOnlyAccess(t, access, grant)
		})
	}
	t.Run("missing blueprint", func(t *testing.T) {
		access, err := l1.ResolveBlueprintAccess(nil, grant)
		if err != nil {
			t.Fatal(err)
		}
		checkReadOnlyAccess(t, access, grant)
	})
	t.Run("valid explicit declaration", func(t *testing.T) {
		content := "---\nname: Agent A\npermitted_tools:\n  - read_file\n  - git_info\n---\nBody"
		access, err := l1.ResolveBlueprintAccess(loadAccessBlueprint(t, content, grant.Role), grant)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(access.PermittedTools, []string{"git_info", "read_file"}) {
			t.Errorf("tools = %v, want the canonical declared set", access.PermittedTools)
		}
		if !access.ReadOnly || access.Write {
			t.Errorf("access = %+v, want read-only", access)
		}
	})
	t.Run("malformed declaration", func(t *testing.T) {
		content := "---\nname: Agent A\npermitted_tools:\n  - not_a_tool\n---\nBody"
		source := &memorySource{key: grant.Role, files: map[string]string{grant.Role: content}}
		_, err := l1.LoadBlueprint(t.Context(), source, grant.Role, "")
		if _, ok := errors.AsType[*l1.BlueprintRejectedError](err); !ok {
			t.Fatalf("error = %v, want a typed loader rejection", err)
		}
	})
}

func checkReadOnlyAccess(t *testing.T, access l1.BlueprintAccess, grant l1.BlueprintAccessGrant) {
	t.Helper()
	if !access.Read || access.Write || !access.ReadOnly {
		t.Fatalf("access = %+v, want read without write", access)
	}
	if access.Tenant != grant.Tenant || access.Role != grant.Role || access.Generation != grant.Generation {
		t.Errorf("identity = %+v, want the grant identity", access)
	}
	if !slices.Equal(access.PermittedTools, l1.DefaultReadOnlyTools()) {
		t.Errorf("tools = %v, want the default read-only set", access.PermittedTools)
	}
	if _, err := l1.NewBlueprintAccessConsumer(access, nil, nil); err == nil {
		t.Fatal("a consumer without a reader must fail closed")
	}
	fixture := newAccessFixture(t)
	consumer := openAccessConsumer(t, access, fixture)
	content, err := consumer.Read(t.Context(), accessFileName)
	if err != nil || string(content) != "original" {
		t.Fatalf("read = %q, %v; want the original bytes", content, err)
	}
	if writeErr := consumer.Write(t.Context(), []byte("changed")); !l1.IsBlueprintAccessError(writeErr) {
		t.Fatalf("write error = %v, want a denial", writeErr)
	}
	after, err := os.ReadFile(fixture.path)
	if err != nil || string(after) != "original" {
		t.Fatalf("file = %q, %v; want unchanged", after, err)
	}
}

func TestBlueprintAccessCannotWidenGrant(t *testing.T) {
	grant := accessGrant()
	grant.Write = false
	content := "---\nname: Agent A\npermitted_tools:\n  - write_file\n---\nBody"
	access, err := l1.ResolveBlueprintAccess(loadAccessBlueprint(t, content, grant.Role), grant)
	if err != nil {
		t.Fatal(err)
	}
	if access.Write {
		t.Fatalf("access = %+v, want the base write denial kept", access)
	}
	if access.Generation != grant.Generation || access.Role != grant.Role {
		t.Errorf("identity = %+v, want the grant identity", access)
	}
	other := loadAccessBlueprint(t, "---\nname: Other\n---\nBody", "agent-b")
	if _, mismatchErr := l1.ResolveBlueprintAccess(other, grant); !l1.IsBlueprintAccessError(mismatchErr) {
		t.Fatalf("error = %v, want a role mismatch", mismatchErr)
	}
	fixture := newAccessFixture(t)
	consumer := openAccessConsumer(t, access, fixture)
	if writeErr := consumer.Write(t.Context(), []byte("changed")); !l1.IsBlueprintAccessError(writeErr) {
		t.Fatalf("write error = %v, want a denial", writeErr)
	}
	after, err := os.ReadFile(fixture.path)
	if err != nil || string(after) != "original" {
		t.Fatalf("file = %q, %v; want unchanged", after, err)
	}
}

func TestBlueprintAccessResolvesCanonicalGrepSearch(t *testing.T) {
	grant := accessGrant()
	cases := []struct {
		name    string
		content string
	}{
		{"grep_search alias", "---\nname: Agent A\npermitted_tools: [grep_search]\n---\nBody"},
		{"search_text canonical", "---\nname: Agent A\npermitted_tools: [search_text]\n---\nBody"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			loaded := loadAccessBlueprint(t, tt.content, grant.Role)
			access, err := l1.ResolveBlueprintAccess(loaded, grant)
			if err != nil {
				t.Fatalf("ResolveBlueprintAccess() error = %v; want nil", err)
			}
			want := []string{"search_text"}
			if !slices.Equal(access.PermittedTools, want) {
				t.Errorf("PermittedTools = %v; want %v", access.PermittedTools, want)
			}
		})
	}
}

func TestBlueprintAccessStaleReaderIsDenied(t *testing.T) {
	grant := accessGrant()
	loaded := loadAccessBlueprint(t, "---\npermitted_tools: [read_file]\n---\nBody", grant.Role)
	access, err := l1.ResolveBlueprintAccess(loaded, grant)
	if err != nil {
		t.Fatal(err)
	}
	fixture := newAccessFixture(t)
	consumer := openAccessConsumerAtGeneration(t, access, fixture, grant.Generation-1)
	if got, readErr := consumer.Read(t.Context(), accessFileName); !l1.IsBlueprintAccessError(readErr) || got != nil {
		t.Fatalf("Read() = %q, %v; want stale-generation denial", got, readErr)
	}
}

func shippedPlanningDeclarations() [][]string {
	return [][]string{
		{"read_file", "search_text"},
		{
			"list_directory", "search_text", "query_relationships", "find_dependents",
			"query_symbols", "get_module_dependencies", "fetch_url", "git_info",
		},
		{"list_directory", "search_files", "git_status", "git_log"},
		{"list_directory", "search_files", "patch_file", "write_file"},
		{"write_file", "patch_file", "search_files", "run_command", "list_directory", "create_directory"},
		{"list_directory", "search_text", "fetch_url", "git_info"},
		{"list_directory", "fetch_url"},
		{"list_directory", "run_command", "search_text", "run_deno_task", "fetch_url", "git_info"},
		{"list_directory", "search_text", "fetch_url", "git_info"},
		{"list_directory", "search_text", "fetch_url", "git_info", "run_deno_task", "patch_file"},
		{"list_directory", "search_files", "patch_file", "write_file"},
		{"list_directory", "search_text", "fetch_url", "git_info", "move_file", "run_deno_task"},
		{"write_file", "list_directory", "fetch_url", "search_text", "git_info"},
		{"write_file", "list_directory", "run_command", "search_text", "run_deno_task", "patch_file", "git_info"},
	}
}

func permittedToolsBlueprint(tools []string) string {
	return "---\nname: Agent A\npermitted_tools:\n  - " + strings.Join(tools, "\n  - ") + "\n---\nBody"
}

//nolint:gocyclo,gocognit // The declaration replay checks every shipped tool list.
func TestPlanningBlueprintDeclarations(t *testing.T) {
	catalog := []string{
		"read_file", "list_directory", "search_files", "search_text", "git_info",
		"query_relationships", "find_dependents", "query_symbols", "get_module_dependencies", "search_memory",
	}
	const generation = uint64(1)<<40 + 7
	catalogSet := map[string]bool{}
	for _, tool := range catalog {
		catalogSet[tool] = true
	}
	for _, declared := range shippedPlanningDeclarations() {
		grant := l1.BlueprintAccessGrant{
			Tenant: "tenant-a", Role: "agent-a", Generation: generation, Read: true, Tools: catalog,
		}
		loaded := loadAccessBlueprint(t, permittedToolsBlueprint(declared), grant.Role)
		access, err := l1.ResolveBlueprintAccess(loaded, grant)
		if err != nil {
			t.Fatalf("declared %v: %#v %v", declared, err, err)
		}
		if access.Generation != generation || access.Write || !access.Read || !access.ReadOnly {
			t.Fatalf("declared %v: access = %+v", declared, access)
		}
		for _, tool := range access.PermittedTools {
			if !catalogSet[tool] {
				t.Fatalf("declared %v: granted non-catalog tool %q", declared, tool)
			}
		}
		if slices.Contains(access.PermittedTools, "fetch_url") || slices.Contains(access.PermittedTools, "write_file") {
			t.Fatalf("declared %v: write or fetch tool was offered", declared)
		}
	}
	grant := l1.BlueprintAccessGrant{
		Tenant: "tenant-a", Role: "agent-a", Generation: generation, Read: true, Tools: catalog,
	}
	if _, err := l1.ResolveBlueprintAccess(
		loadAccessBlueprint(t, "---\nagent_role: other\n---\nBody", grant.Role), grant,
	); !l1.IsBlueprintAccessError(err) {
		t.Fatalf("role mismatch error = %v", err)
	}
	unknown := &l1.LoadedBlueprint{AgentRole: grant.Role, Frontmatter: schemas.RuntimeBlueprintFrontmatter{
		PermittedTools: schemas.Set([]string{"not_a_tool"}),
	}}
	if _, err := l1.ResolveBlueprintAccess(unknown, grant); !l1.IsBlueprintAccessError(err) {
		t.Fatalf("unknown tool error = %v", err)
	}
	empty := grant
	empty.Tools = nil
	readBlueprint := loadAccessBlueprint(t, "---\npermitted_tools: [read_file]\n---\nBody", grant.Role)
	access, err := l1.ResolveBlueprintAccess(readBlueprint, empty)
	if err != nil || len(access.PermittedTools) != 0 || access.Write {
		t.Fatalf("empty grant access = %+v, err = %v", access, err)
	}
	alias := loadAccessBlueprint(t, "---\npermitted_tools: [git_status]\n---\nBody", grant.Role)
	access, err = l1.ResolveBlueprintAccess(alias, grant)
	if err != nil || !slices.Equal(access.PermittedTools, []string{"git_info"}) {
		t.Fatalf("git_status alias access = %+v, err = %v", access, err)
	}
}
