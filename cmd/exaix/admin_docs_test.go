package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/configstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	documentedConfigSet     = "exactl config set guardrail.screen_timeout_ms 2500"
	documentedConfigHistory = "exactl config history guardrail.screen_timeout_ms"
	documentedLockAdd       = "exactl config lock add guardrail.screen_timeout_ms --reason managed"
	documentedLockRemove    = "exactl config lock remove guardrail.screen_timeout_ms"
	documentedRollback      = "exactl config rollback guardrail.screen_timeout_ms 1"
	documentedBlockAdd      = `exactl config block add "guardrail.*" --reason fixed`
	documentedBlockRemove   = `exactl config block remove "guardrail.*"`
	documentedMemorySearch  = "exactl memory search config -o json"
	documentedMemoryDelete  = "exactl memory delete 00000000-0000-4000-8000-000000000002 --reason operator_requested"
	documentedLearningID    = "00000000-0000-4000-8000-000000000002"
	documentedExecutionID   = "00000000-0000-4000-8000-000000000001"
)

func TestDocumentedAdminCommands(t *testing.T) {
	binary := buildBinary(t)
	assertAdminDocsContent(t)
	root := configWorkspace(t)
	explicit := filepath.Join(root, inputName)
	runDocumentedConfigCommands(t, binary, root, explicit)
	runDocumentedMemoryCommands(t, binary, root, explicit)
	runDocumentedCostCommands(t, binary)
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
	toolingDoc := readAdminDoc(t, filepath.Join("..", "..", "docs", "tooling.md"))
	inventoryDoc := readAdminDoc(t, filepath.Join("..", "..", "port", "inventory", "README.md"))
	readme := readAdminDoc(t, filepath.Join("..", "..", "README.md"))
	assertDocContains(t, "docs/config.md", configDoc, documentedConfigExamples())
	assertDocContains(t, "docs/memory.md", memoryDoc, documentedMemoryExamples())
	assertDocContains(t, "docs/tooling.md", toolingDoc, documentedToolingExamples())
	assertDocContains(t, "README.md", readme, documentedReadmeExamples())
	assertInventoryRowsDocumented(t, inventoryDoc)
}

func documentedConfigExamples() []string {
	return []string{
		documentedConfigSet, documentedConfigHistory, documentedLockAdd, documentedLockRemove,
		documentedRollback, `exactl config block add "ai.*" --reason managed`,
		`exactl config block remove "ai.*"`, "exactl cost report",
		"exactl cost report --trace trace-1 --portal demo --model mock-1 --since 2026-01-01",
		"exactl cost report --group-by model",
		"The operator-supplied path.", "`EXA_CONFIG_PATH`", "`exa.config.toml`",
		"`leaf.ActorTypeUser`", "`leaf.ActorTypeService`", "`leaf.ActorTypeMcpClient`",
		"`leaf.ActorTypeSystem`", "`leaf.ActorTypeAgent`", "`config store error: actor_refused`",
		"`config_overrides`", "`config_mcp_blocklist`", "`config_locked_keys`",
		"`llm.usage`", "`provider.call.settled`", "`request.portal.bound`",
		"`estimate`", "`released`", "`unknown`",
	}
}

func documentedMemoryExamples() []string {
	return []string{
		"exactl memory search config",
		"exactl memory search config --portal demo --tag storage --limit 10",
		documentedMemorySearch,
		"exactl memory project list", "exactl memory project show demo -o json",
		"exactl memory execution list --portal demo --limit 10",
		"exactl memory execution show 00000000-0000-4000-8000-000000000001 -o json",
		"exactl memory global show -o json", "exactl memory global learnings -o json",
		"exactl memory global stats -o json", "exactl memory rebuild-index",
		"exactl memory rebuild-index -o json",
		documentedMemoryDelete,
		"exactl memory delete 00000000-0000-4000-8000-000000000002 -o json",
		"`operator`", "`operator-verified`", "`run-derived`", "`imported`", "`untrusted`",
		"`exactl memory rebuild-index`", "tombstone", "not indexed", "never returns the deleted entry",
		"Memory/Projects", "Memory/Execution", "Memory/Global",
	}
}

func documentedToolingExamples() []string {
	return []string{
		"$ exactl config check-file internal/core/l1/testdata/reference/config-explicit-root/exa.config.toml",
		"$ exactl config check-file internal/core/l1/testdata/reference/config-explicit-root-alternate/exa.config.toml",
		"$ exactl config check-file internal/core/l1/testdata/reference/config-invalid-field/exa.config.toml",
		"exactl config get guardrail.screen_timeout_ms --config settings/exa.config.toml",
		"exactl config get guardrail.screen_timeout_ms --config ./exa.config.toml -o json",
		"exactl config get planning.max_tool_rounds --config settings/exa.config.toml",
		"exactl config history guardrail.screen_timeout_ms --limit 2",
		"exactl config history guardrail.screen_timeout_ms -n 2 -o json",
		"exactl config set guardrail.screen_timeout_ms 2500 --config settings/exa.config.toml",
		"exactl config set planning.tools_enabled true --config settings/exa.config.toml -o json",
		"exactl config unset guardrail.screen_timeout_ms --config settings/exa.config.toml",
		"exactl config rollback guardrail.screen_timeout_ms 1",
		"exactl config compact", "exactl config compact --recover",
		"exactl config lock add guardrail.screen_timeout_ms --reason managed",
		"exactl config lock list -o json",
		"exactl config lock remove guardrail.screen_timeout_ms",
		`exactl config block add "guardrail.*" --reason fixed`,
		"exactl config block list",
		`exactl config block remove "guardrail.*"`,
	}
}

func documentedReadmeExamples() []string {
	return []string{
		"docs/config.md", "docs/memory.md", "exactl config check-file", "exactl config get",
		"exactl config set", "exactl config unset", "exactl config history", "exactl config rollback",
		"exactl config compact", "exactl config lock add|remove|list",
		"exactl config block add|remove|list", "exactl memory search",
		"exactl memory rebuild-index", "exactl memory project|execution|global",
		"exactl memory delete", "exactl cost report",
	}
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

func runDocumentedExactl(t *testing.T, binary, dir, explicit string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(t.Context(), controllerBinary(binary), args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "EXA_CONFIG_PATH="+explicit)
	command.Stdout, command.Stderr = &stdout, &stderr
	code := wantOK
	if err := command.Run(); err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func runDocumentedConfig(t *testing.T, binary, root, explicit, command string) result {
	t.Helper()
	args := strings.Fields(command)
	if len(args) < 3 || args[0] != "exactl" || args[1] != "config" {
		t.Fatalf("not a documented config command: %q", command)
	}
	return runConfigAt(t, binary, root, explicit, args[2:]...)
}

func runDocumentedMemory(t *testing.T, binary, root, explicit, command string) result {
	t.Helper()
	args := strings.Fields(command)
	if len(args) < 3 || args[0] != "exactl" || args[1] != "memory" {
		t.Fatalf("not a documented memory command: %q", command)
	}
	return runMemoryAt(t, binary, root, explicit, args[1:]...)
}

func runDocumentedConfigCommands(t *testing.T, binary, root, explicit string) {
	t.Helper()
	runDocumentedConfigCheckFile(t, binary, root, explicit)
	runDocumentedConfigQueryFlow(t, binary, root, explicit)
	runDocumentedConfigRuleFlow(t, binary, root, explicit)
	runDocumentedConfigCompactFlow(t, binary, root, explicit)
}

func runDocumentedConfigCheckFile(t *testing.T, binary, root, explicit string) {
	t.Helper()
	valid := filepath.Join("..", "..", "internal", "core", "l1", "testdata", "reference",
		"config-explicit-root", "exa.config.toml")
	valid, err := filepath.Abs(valid)
	if err != nil {
		t.Fatal(err)
	}
	positive := runDocumentedExactl(t, binary, root, explicit, "config", "check-file", valid)
	if positive.code != wantOK || !strings.Contains(positive.stdout, `"valid":true`) ||
		!strings.Contains(positive.stdout, `"logLevel":"debug"`) {
		t.Fatalf("documented config check-file = %+v", positive)
	}
	invalid := filepath.Join("..", "..", "internal", "core", "l1", "testdata", "reference",
		"config-invalid-field", "exa.config.toml")
	invalid, err = filepath.Abs(invalid)
	if err != nil {
		t.Fatal(err)
	}
	refused := runDocumentedExactl(t, binary, root, explicit, "config", "check-file", invalid)
	if refused.code != wantInvalid || !strings.Contains(refused.stdout+refused.stderr, `"valid":false`) ||
		!strings.Contains(refused.stdout+refused.stderr, "invalid_value") {
		t.Fatalf("documented config check-file refusal = %+v", refused)
	}
}

func runDocumentedConfigQueryFlow(t *testing.T, binary, root, explicit string) {
	t.Helper()
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "get", queryTestKey),
		result{stdout: "10000\n"})
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "get", "unregistered.key"),
		result{code: exitConfigKeyNotFound, stderr: configKeyNotFound + "\n"})
	if got := runDocumentedConfig(t, binary, root, explicit, documentedConfigSet); got.code != wantOK {
		t.Fatalf("documented config set = %+v", got)
	}
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "set", queryTestKey, "5"),
		result{code: wantInvalid, stderr: "config value error: out_of_range\n"})
	if got := runConfigAt(t, binary, root, explicit,
		"set", "planning.tools_enabled", "true", "-o", "json"); got.code != wantOK {
		t.Fatalf("documented boolean config set = %+v", got)
	}
	history := runDocumentedConfig(t, binary, root, explicit, documentedConfigHistory)
	if history.code != wantOK || !strings.Contains(history.stdout, "2500") {
		t.Fatalf("documented config history = %+v", history)
	}
	if got := runConfigAt(t, binary, root, explicit, "history", queryTestKey, "--limit", "0"); got.code != exitUsage {
		t.Fatalf("config history invalid limit = %+v", got)
	}
}

func runDocumentedConfigRuleFlow(t *testing.T, binary, root, explicit string) {
	t.Helper()
	if got := runDocumentedConfig(t, binary, root, explicit, documentedLockAdd); got.code != wantOK {
		t.Fatalf("documented lock add = %+v", got)
	}
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "set", queryTestKey, "3000"),
		result{code: exitFailure, stderr: "config store error: key_locked\n"})
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "unset", queryTestKey),
		result{code: exitFailure, stderr: "config store error: key_locked\n"})
	if got := runConfigAt(t, binary, root, explicit, "lock", "list", "-o", "json"); got.code != wantOK ||
		!strings.Contains(got.stdout, queryTestKey) {
		t.Fatalf("documented lock list = %+v", got)
	}
	assertDocumentedUsage(t, runConfigAt(t, binary, root, explicit, "lock", "add"))
	assertDocumentedUsage(t, runConfigAt(t, binary, root, explicit, "lock", "list", "extra"))
	if got := runDocumentedConfig(t, binary, root, explicit, documentedLockRemove); got.code != wantOK {
		t.Fatalf("documented lock remove = %+v", got)
	}
	assertDocumentedUsage(t, runConfigAt(t, binary, root, explicit, "lock", "remove"))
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
	if got := runConfigAt(t, binary, root, explicit, "unset", queryTestKey); got.code != wantOK {
		t.Fatalf("documented config unset = %+v", got)
	}
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "get", queryTestKey),
		result{stdout: "10000\n"})
	runDocumentedConfigBlockFlow(t, binary, root, explicit)
}

func runDocumentedConfigBlockFlow(t *testing.T, binary, root, explicit string) {
	t.Helper()
	if got := runConfigAt(t, binary, root, explicit, "block", "add", "guardrail.*",
		"--reason", "fixed"); got.code != wantOK {
		t.Fatalf("documented block add = %+v", got)
	}
	expectConfigResult(t, runConfigAt(t, binary, root, explicit, "set", queryTestKey, "3000"),
		result{code: exitFailure, stderr: "config store error: path_blocked\n"})
	if got := runConfigAt(t, binary, root, explicit, "block", "list"); got.code != wantOK ||
		!strings.Contains(got.stdout, "guardrail.*") {
		t.Fatalf("documented block list = %+v", got)
	}
	assertDocumentedUsage(t, runConfigAt(t, binary, root, explicit, "block", "add"))
	assertDocumentedUsage(t, runConfigAt(t, binary, root, explicit, "block", "list", "extra"))
	if got := runConfigAt(t, binary, root, explicit, "block", "remove", "guardrail.*"); got.code != wantOK {
		t.Fatalf("documented block remove = %+v", got)
	}
	assertDocumentedUsage(t, runConfigAt(t, binary, root, explicit, "block", "remove"))
}

func runDocumentedConfigCompactFlow(t *testing.T, binary, root, explicit string) {
	t.Helper()
	if got := runConfigAt(t, binary, root, explicit, "set", queryTestKey, "2500"); got.code != wantOK {
		t.Fatalf("config set before compact = %+v", got)
	}
	if got := runConfigAt(t, binary, root, explicit, "compact", "-o", "json"); got.code != wantOK ||
		!strings.Contains(got.stdout, `"action": "compact"`) {
		t.Fatalf("documented config compact = %+v", got)
	}
	if got := runConfigAt(t, binary, root, explicit, "compact", "--recover", "-o", "json"); got.code != wantOK {
		t.Fatalf("documented config compact --recover = %+v", got)
	}
	assertDocumentedUsage(t, runConfigAt(t, binary, root, explicit, "compact", "unexpected"))
}

func assertDocumentedUsage(t *testing.T, got result) {
	t.Helper()
	if got.code != exitUsage || !strings.HasPrefix(got.stderr, "usage: ") {
		t.Fatalf("documented refusal = %+v, want usage exit 2", got)
	}
}

func runDocumentedMemoryCommands(t *testing.T, binary, root, explicit string) {
	t.Helper()
	copyMemoryTree(t, filepath.Join("..", "..", "internal", "platform", "memorystore", "testdata", "memory"),
		filepath.Join(root, "Memory"))
	runDocumentedMemoryRebuild(t, binary, root, explicit)
	runDocumentedMemorySearch(t, binary, root, explicit)
	runDocumentedMemoryViews(t, binary, root, explicit)
	runDocumentedMemoryDelete(t, binary, root, explicit)
}

func runDocumentedMemoryRebuild(t *testing.T, binary, root, explicit string) {
	t.Helper()
	rebuild := runMemoryAt(t, binary, root, explicit, "memory", "rebuild-index", "-o", "json")
	if rebuild.code != wantOK || !strings.Contains(rebuild.stdout, `"status": "rebuilt"`) {
		t.Fatalf("documented memory rebuild = %+v", rebuild)
	}
	text := runMemoryAt(t, binary, root, explicit, "memory", "rebuild-index")
	if text.code != wantOK {
		t.Fatalf("documented text memory rebuild = %+v", text)
	}
	if usage := runMemoryAt(t, binary, root, explicit, "memory", "rebuild-index", "extra"); usage.code != exitUsage {
		t.Fatalf("memory rebuild refusal = %+v", usage)
	}
}

func runDocumentedMemorySearch(t *testing.T, binary, root, explicit string) {
	t.Helper()
	search := runDocumentedMemory(t, binary, root, explicit, documentedMemorySearch)
	if search.code != wantOK || !strings.Contains(search.stdout, documentedLearningID) {
		t.Fatalf("documented memory search = %+v", search)
	}
	table := runMemoryAt(t, binary, root, explicit, "memory", "search", "config")
	if table.code != wantOK || !strings.Contains(table.stdout, "Config shape") {
		t.Fatalf("documented memory search table = %+v", table)
	}
	filtered := runMemoryAt(t, binary, root, explicit, "memory", "search", "config",
		"--portal", "demo", "--tag", "storage", "--limit", "10")
	if filtered.code != wantOK {
		t.Fatalf("documented filtered memory search = %+v", filtered)
	}
	if usage := runMemoryAt(t, binary, root, explicit, "memory", "search"); usage.code != exitUsage {
		t.Fatalf("memory search without a query = %+v", usage)
	}
}

func runDocumentedMemoryViews(t *testing.T, binary, root, explicit string) {
	t.Helper()
	projectList := runMemoryAt(t, binary, root, explicit, "memory", "project", "list", "-o", "json")
	if projectList.code != wantOK || !strings.Contains(projectList.stdout, "demo") {
		t.Fatalf("documented memory project list = %+v", projectList)
	}
	assertDocumentedUsage(t, runMemoryAt(t, binary, root, explicit,
		"memory", "project", "list", "extra"))
	projectShow := runMemoryAt(t, binary, root, explicit, "memory", "project", "show", "demo", "-o", "json")
	if projectShow.code != wantOK || !strings.Contains(projectShow.stdout, "Demo portal overview.") {
		t.Fatalf("documented memory project show = %+v", projectShow)
	}
	expectMemoryMissing(t, runMemoryAt(t, binary, root, explicit,
		"memory", "project", "show", "missing", "-o", "json"))
	executionList := runMemoryAt(t, binary, root, explicit, "memory", "execution", "list",
		"--portal", "demo", "--limit", "10", "-o", "json")
	if executionList.code != wantOK || !strings.Contains(executionList.stdout, documentedExecutionID) {
		t.Fatalf("documented memory execution list = %+v", executionList)
	}
	assertDocumentedUsage(t, runMemoryAt(t, binary, root, explicit,
		"memory", "execution", "list", "--limit", "0"))
	executionShow := runMemoryAt(t, binary, root, explicit, "memory", "execution", "show",
		documentedExecutionID, "-o", "json")
	if executionShow.code != wantOK || !strings.Contains(executionShow.stdout, "Updated the config writer.") {
		t.Fatalf("documented memory execution show = %+v", executionShow)
	}
	expectMemoryMissing(t, runMemoryAt(t, binary, root, explicit,
		"memory", "execution", "show", "00000000-0000-4000-8000-000000000099", "-o", "json"))
	runDocumentedMemoryGlobal(t, binary, root, explicit)
}

func runDocumentedMemoryGlobal(t *testing.T, binary, root, explicit string) {
	t.Helper()
	show := runMemoryAt(t, binary, root, explicit, "memory", "global", "show", "-o", "json")
	if show.code != wantOK || !strings.Contains(show.stdout, `"version": "1.0.0"`) {
		t.Fatalf("documented memory global show = %+v", show)
	}
	learnings := runMemoryAt(t, binary, root, explicit, "memory", "global", "learnings", "-o", "json")
	if learnings.code != wantOK || !strings.Contains(learnings.stdout, documentedLearningID) {
		t.Fatalf("documented memory global learnings = %+v", learnings)
	}
	stats := runMemoryAt(t, binary, root, explicit, "memory", "global", "stats", "-o", "json")
	if stats.code != wantOK || !strings.Contains(stats.stdout, `"statistics"`) {
		t.Fatalf("documented memory global stats = %+v", stats)
	}
	missingRoot := t.TempDir()
	missingExplicit := filepath.Join(missingRoot, inputName)
	writeStartup(t, missingExplicit, ".")
	for _, subcommand := range []string{"show", "learnings", "stats"} {
		expectMemoryMissing(t, runMemoryAt(t, binary, missingRoot, missingExplicit,
			"memory", "global", subcommand, "-o", "json"))
	}
}

func expectMemoryMissing(t *testing.T, got result) {
	t.Helper()
	if got.code != memoryNotFoundExit || got.stderr != memoryNotFound+"\n" {
		t.Fatalf("memory refusal = %+v, want exit %d %q", got, memoryNotFoundExit, memoryNotFound)
	}
}

func runDocumentedMemoryDelete(t *testing.T, binary, root, explicit string) {
	t.Helper()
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

func runDocumentedCostCommands(t *testing.T, binary string) {
	t.Helper()
	root := t.TempDir()
	explicit := filepath.Join(root, inputName)
	writeStartup(t, explicit, ".")
	cost := 0.012
	writeCostJournal(t, root, []costTestEntry{
		costPortalEntry("trace-1", "demo", 0),
		costUsageEntry("trace-1", "mock", "mock-1", [3]int64{1000, 500, 1500}, &cost, 0),
		costSettledEntry("trace-1", "mock", l0.SettlementCharged, 0),
	})
	report := runDocumentedExactl(t, binary, root, explicit, "cost", "report", "--config", explicit)
	if report.code != wantOK || report.stderr != "" {
		t.Fatalf("documented cost report = %+v", report)
	}
	for _, want := range []string{"Timestamp", "trace-1", "Total Cost:", "Total Tokens:"} {
		if !strings.Contains(report.stdout, want) {
			t.Fatalf("cost report lacks %q:\n%s", want, report.stdout)
		}
	}
	filtered := runDocumentedExactl(t, binary, root, explicit, "cost", "report",
		"--trace", "trace-1", "--portal", "demo", "--model", "mock-1", "--since", "2026-01-01",
		"--config", explicit)
	if filtered.code != wantOK || !strings.Contains(filtered.stdout, "trace-1") {
		t.Fatalf("documented filtered cost report = %+v", filtered)
	}
	grouped := runDocumentedExactl(t, binary, root, explicit, "cost", "report",
		"--group-by", "model", "--config", explicit)
	if grouped.code != wantOK || !strings.Contains(grouped.stdout, "Group") ||
		!strings.Contains(grouped.stdout, "mock-1") {
		t.Fatalf("documented grouped cost report = %+v", grouped)
	}
	refused := runDocumentedExactl(t, binary, root, explicit, "cost", "report",
		"--group-by", "invalid", "--config", explicit)
	if refused.code != exitUsage || !strings.HasPrefix(refused.stderr, "usage: ") {
		t.Fatalf("cost report refusal = %+v", refused)
	}
}

func TestDocumentedSetsMatchCode(t *testing.T) {
	memoryDoc := readAdminDoc(t, filepath.Join("..", "..", "docs", "memory.md"))
	configDoc := readAdminDoc(t, filepath.Join("..", "..", "docs", "config.md"))
	toolingDoc := readAdminDoc(t, filepath.Join("..", "..", "docs", "tooling.md"))
	memoryCategories := []string{
		memoryCategoryPath,
		memoryCategoryLarge,
		memoryCategoryEntry,
		memoryCategoryStore,
		memoryCategoryAudit,
		l1.ConfigFailureCategory(context.Canceled),
		l1.ConfigFailureCategory(context.DeadlineExceeded),
	}
	for _, category := range memoryCategories {
		if !strings.Contains(memoryDoc, "`"+category+"`") {
			t.Errorf("docs/memory.md omits memory failure category %q", category)
		}
	}
	trustLabels := []schemas.MemoryTrust{
		schemas.MemoryTrustOperator,
		schemas.MemoryTrustOperatorVerified,
		schemas.MemoryTrustRunDerived,
		schemas.MemoryTrustImported,
		schemas.MemoryTrustUntrusted,
	}
	for _, label := range trustLabels {
		if !strings.Contains(memoryDoc, "`"+string(label)+"`") {
			t.Errorf("docs/memory.md omits memory trust label %q", label)
		}
	}
	storeKinds := []configstore.ErrorKind{
		configstore.NotFound,
		configstore.NotRegular,
		configstore.Symlink,
		configstore.OpenFailed,
		configstore.NotConfigStore,
		configstore.SchemaRefused,
		configstore.InvalidRow,
		configstore.ResultTooLarge,
		configstore.Canceled,
		configstore.DeadlineExceeded,
		configstore.Busy,
		configstore.ActorRefused,
		configstore.UnknownKey,
		configstore.InvalidValue,
		configstore.HeadMoved,
		configstore.RateLimited,
		configstore.HistoryNotFound,
		configstore.RecoveryRefused,
		configstore.KeyLocked,
		configstore.PathBlocked,
	}
	for _, kind := range storeKinds {
		text := "`" + string(kind) + "`"
		if !strings.Contains(configDoc, text) {
			t.Errorf("docs/config.md omits configuration store error kind %q", kind)
		}
		if !strings.Contains(toolingDoc, text) {
			t.Errorf("docs/tooling.md omits configuration store error kind %q", kind)
		}
	}
}
