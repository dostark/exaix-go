package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	documentedLockAdd      = "exactl config lock add guardrail.screen_timeout_ms --reason managed"
	documentedLockRemove   = "exactl config lock remove guardrail.screen_timeout_ms"
	documentedRollback     = "exactl config rollback guardrail.screen_timeout_ms 1"
	documentedMemorySearch = "exactl memory search config -o json"
	documentedMemoryDelete = "exactl memory delete 00000000-0000-4000-8000-000000000002 --reason operator_requested"
	documentedLearningID   = "00000000-0000-4000-8000-000000000002"
)

func TestDocumentedAdminCommands(t *testing.T) {
	binary := buildBinary(t)
	assertAdminDocsContent(t)
	root := configWorkspace(t)
	explicit := filepath.Join(root, inputName)
	runDocumentedConfigCommands(t, binary, root, explicit)
	runDocumentedMemoryCommands(t, binary, root, explicit)
}

func readAdminDoc(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertAdminDocsContent(t *testing.T) {
	t.Helper()
	configDoc := readAdminDoc(t, filepath.Join("..", "..", "docs", "config.md"))
	memoryDoc := readAdminDoc(t, filepath.Join("..", "..", "docs", "memory.md"))
	inventoryDoc := readAdminDoc(t, filepath.Join("..", "..", "port", "inventory", "README.md"))
	readme := readAdminDoc(t, filepath.Join("..", "..", "README.md"))
	assertDocContains(t, "docs/config.md", configDoc, []string{
		documentedLockAdd, documentedLockRemove, documentedRollback,
		"The operator-supplied path.", "`EXA_CONFIG_PATH`", "`exa.config.toml`",
		"`leaf.ActorTypeUser`", "`leaf.ActorTypeService`", "`leaf.ActorTypeMcpClient`",
		"`leaf.ActorTypeSystem`", "`leaf.ActorTypeAgent`", "`config store error: actor_refused`",
		"`config_overrides`", "`config_mcp_blocklist`", "`config_locked_keys`",
		"`llm.usage`", "`provider.call.settled`", "`request.portal.bound`",
		"`estimate`", "`released`", "`unknown`",
	})
	assertDocContains(t, "docs/memory.md", memoryDoc, []string{
		documentedMemorySearch, documentedMemoryDelete,
		"`operator`", "`operator-verified`", "`run-derived`", "`imported`", "`untrusted`",
		"`exactl memory rebuild-index`", "tombstone", "not indexed", "never returns the deleted entry",
		"Memory/Projects", "Memory/Execution", "Memory/Global",
	})
	assertDocContains(t, "README.md", readme, []string{
		"docs/config.md", "docs/memory.md", "exactl cost report",
	})
	assertInventoryRowsDocumented(t, inventoryDoc)
}

func assertDocContains(t *testing.T, name, doc string, values []string) {
	t.Helper()
	for _, value := range values {
		if !strings.Contains(doc, value) {
			t.Errorf("%s omits %q", name, value)
		}
	}
}

func assertInventoryRowsDocumented(t *testing.T, inventoryDoc string) {
	t.Helper()
	path := filepath.Join("..", "..", "port", "inventory", "storage_tables.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var inventory struct {
		Entries []struct {
			Database string `json:"database"`
			Table    string `json:"table"`
			Class    string `json:"class"`
		} `json:"entries"`
	}
	if err = json.Unmarshal(data, &inventory); err != nil {
		t.Fatal(err)
	}
	if len(inventory.Entries) == 0 {
		t.Fatal("storage_tables.json has no rows")
	}
	for _, entry := range inventory.Entries {
		for _, value := range []string{entry.Database, entry.Table, entry.Class} {
			if !strings.Contains(inventoryDoc, "`"+value+"`") {
				t.Errorf("port/inventory/README.md omits storage row value %q", value)
			}
		}
	}
}

func runDocumentedConfig(t *testing.T, binary, root, explicit, command string) result {
	t.Helper()
	args := strings.Fields(command)
	if len(args) < 3 || args[0] != "exactl" || args[1] != "config" {
		t.Fatalf("not a documented config command: %q", command)
	}
	return runConfigAt(t, binary, root, explicit, args[2:]...)
}

func runDocumentedConfigCommands(t *testing.T, binary, root, explicit string) {
	t.Helper()
	if got := runConfigAt(t, binary, root, explicit, "set", queryTestKey, "2500"); got.code != wantOK {
		t.Fatalf("seed config set = %+v", got)
	}
	if got := runDocumentedConfig(t, binary, root, explicit, documentedLockAdd); got.code != wantOK {
		t.Fatalf("documented lock add = %+v", got)
	}
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "set", queryTestKey, "3000"),
		result{code: exitFailure, stderr: "config store error: key_locked\n"})
	if got := runDocumentedConfig(t, binary, root, explicit, documentedLockRemove); got.code != wantOK {
		t.Fatalf("documented lock remove = %+v", got)
	}
	if got := runConfigAt(t, binary, root, explicit, "set", queryTestKey, "3000"); got.code != wantOK {
		t.Fatalf("second config set = %+v", got)
	}
	if got := runDocumentedConfig(t, binary, root, explicit, documentedRollback); got.code != wantOK {
		t.Fatalf("documented rollback = %+v", got)
	}
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "get", queryTestKey),
		result{stdout: "2500\n"})
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "rollback", queryTestKey, "999"),
		result{code: exitConfigKeyNotFound, stderr: configKeyNotFound + "\n"})
	if usage := runConfigAt(t, binary, root, explicit, "lock", "add"); usage.code != exitUsage {
		t.Fatalf("lock add without a key = %+v", usage)
	}
}

func runDocumentedMemory(t *testing.T, binary, root, explicit, command string) result {
	t.Helper()
	args := strings.Fields(command)
	if len(args) < 3 || args[0] != "exactl" || args[1] != "memory" {
		t.Fatalf("not a documented memory command: %q", command)
	}
	return runMemoryAt(t, binary, root, explicit, args[1:]...)
}

func runDocumentedMemoryCommands(t *testing.T, binary, root, explicit string) {
	t.Helper()
	copyMemoryTree(t, filepath.Join("..", "..", "internal", "platform", "memorystore", "testdata", "memory"),
		filepath.Join(root, "Memory"))
	if rebuild := runMemoryAt(t, binary, root, explicit, "memory", "rebuild-index"); rebuild.code != wantOK {
		t.Fatalf("memory rebuild = %+v", rebuild)
	}
	search := runDocumentedMemory(t, binary, root, explicit, documentedMemorySearch)
	if search.code != wantOK || !strings.Contains(search.stdout, documentedLearningID) {
		t.Fatalf("documented memory search = %+v", search)
	}
	if usage := runMemoryAt(t, binary, root, explicit, "memory", "search"); usage.code != exitUsage {
		t.Fatalf("memory search without a query = %+v", usage)
	}
	if deleted := runDocumentedMemory(t, binary, root, explicit, documentedMemoryDelete); deleted.code != wantOK {
		t.Fatalf("documented memory delete = %+v", deleted)
	}
	after := runDocumentedMemory(t, binary, root, explicit, documentedMemorySearch)
	if after.code != wantOK || strings.Contains(after.stdout, documentedLearningID) {
		t.Fatalf("documented memory search after delete = %+v", after)
	}
	expectMemoryDeleteRefusal(t, runMemoryAt(t, binary, root, explicit,
		"memory", "delete", "00000000-0000-4000-8000-000000000099"))
}

func expectMemoryDeleteRefusal(t *testing.T, got result) {
	t.Helper()
	if got.code != memoryNotFoundExit || got.stderr != memoryNotFound+"\n" {
		t.Fatalf("unknown memory delete = %+v", got)
	}
}
