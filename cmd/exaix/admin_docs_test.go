package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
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
	root := configWorkspace(t)
	explicit := filepath.Join(root, inputName)
	runDocumentedConfigCommands(t, binary, root, explicit)
	runDocumentedMemoryCommands(t, binary, root, explicit)
	runDocumentedCostCommands(t, binary)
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
