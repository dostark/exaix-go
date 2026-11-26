//layercheck:host-test reads and writes real files through scoped capabilities

package l1_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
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
	roots := platform.NewScopedRoots()
	t.Cleanup(func() { _ = roots.Close() })
	grant := platform.RootGrant{
		Tenant: "tenant-a", Resource: "agent", RootID: "agent-root",
		Operations: []platform.Operation{
			platform.OperationRead, platform.OperationWrite, platform.OperationPublish,
		},
		Generation: access.Generation, Profile: platform.QualifiedProfile("private-fixture"),
	}
	if err := roots.Activate(grant, filepath.Dir(fixture.path)); err != nil {
		t.Fatal(err)
	}
	request := platform.AccessRequest{Tenant: "tenant-a", Resource: "agent", Generation: access.Generation}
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
