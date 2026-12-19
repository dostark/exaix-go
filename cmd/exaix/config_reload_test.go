//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/configstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

func startPlanDaemonConfigAtPath(
	t *testing.T, root, configPath, config string,
) planDaemon {
	t.Helper()
	binary := buildFakeOCIBinary(t)
	dir := filepath.Dir(binary)
	for name, data := range map[string]string{
		fakePodmanName: fakePodmanScript, "run-plan-agent": fakePlanAgent,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	writePlanBlueprint(t, root, leaf.DefaultAgentRole)
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	writeConfigText(t, configPath, config)
	proc, scanner := startDaemonProcess(t, binary, "--config", configPath)
	startup := waitForDaemonStarting(t, scanner)
	if len(startup) == 0 {
		t.Fatal("daemon did not log its startup")
	}
	journal := filepath.Join(root, ".exa", "journal.db")
	ready := runExactl(t, binary, "log", "wait", "--db", journal, "--event", "daemon.ready",
		"--since-rowid", "0", "--timeout", "10")
	if ready.code != wantOK {
		t.Fatalf("daemon readiness wait: %+v", ready)
	}
	logs := new(strings.Builder)
	var logsMu sync.Mutex
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for scanner.Scan() {
			logsMu.Lock()
			logs.WriteString(scanner.Text())
			logs.WriteByte('\n')
			logsMu.Unlock()
		}
	}()
	daemonRun := attemptDaemon{
		binary: binary, config: configPath, journal: journal, startup: startup, logs: logs,
		stop: func() {
			_ = proc.Process.Signal(syscall.SIGTERM)
			_ = proc.Wait()
			<-drained
		},
	}
	return planDaemon{attemptDaemon: daemonRun, root: root}
}

func waitForConfigEventSince(t *testing.T, d planDaemon, event string, since int64) {
	t.Helper()
	got := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", event, "--since-rowid", strconv.FormatInt(since, 10), "--timeout", "30")
	if got.code != wantOK {
		for _, row := range readDaemonActivityRows(t, d.journal) {
			t.Logf("%s %s %s", row.TraceID, row.ActionType, row.Payload)
		}
		t.Logf("daemon logs:\n%s", d.logs.String())
		t.Fatalf("%s wait = %+v", event, got)
	}
}

func daemonStatusSnapshot(t *testing.T, d planDaemon) statusJSONOutput {
	t.Helper()
	got := runExactl(t, d.binary, "daemon", "status", "--config", d.config, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("daemon status = %+v", got)
	}
	return decodeStatusJSON(t, got.stdout)
}

func sendDaemonSignal(t *testing.T, d planDaemon, signal syscall.Signal) {
	t.Helper()
	snap := daemonStatusSnapshot(t, d)
	if snap.PID == nil || *snap.PID <= 0 {
		t.Fatalf("daemon status has no pid: %+v", snap)
	}
	if err := syscall.Kill(*snap.PID, signal); err != nil {
		t.Fatalf("signal %v: %v", signal, err)
	}
}

func configFileGeneration(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func configRowsWithAction(t *testing.T, d planDaemon, action string) []daemonActivityRow {
	t.Helper()
	var rows []daemonActivityRow
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == action {
			rows = append(rows, row)
		}
	}
	return rows
}

//nolint:gocyclo // The signal test runs the in-flight block, SIGHUP and next request in one flow.
func TestConfigReloadSignalAppliesFromNextRound(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startToolsSliceDaemonWith(t, false, map[string]string{"README.md": "alpha\n"},
		[]map[string]any{{
			"id": "call_1", "name": "read_file", "input": map[string]any{"path": "README.md"},
		}})
	defer d.stop()

	binaryDir := filepath.Dir(d.binary)
	realAgent := filepath.Join(binaryDir, "real-plan-agent")
	if err := os.WriteFile(realAgent, []byte(fakePlanAgent), fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(binaryDir, "ga-gate")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nset -eu\ndir=$(dirname \"$0\")\nread _ < \"$dir/ga-gate\"\n" +
		"exec \"$dir/real-plan-agent\" \"$@\"\n"
	agentPath := filepath.Join(binaryDir, "run-plan-agent")
	if err := os.WriteFile(agentPath, []byte(wrapper), fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}

	firstTrace := "11111111-1111-4111-8111-111111111111"
	cursor := journalHeadRowID(t, d.journal)
	first := createPortalRequest(t, d, "docs", firstTrace, toolsSliceBody)
	if first.code != wantOK {
		t.Fatalf("first portal request = %+v", first)
	}
	waitForConfigEventSince(t, d, daemon.EventAttemptStarted, cursor)

	before := configFileGeneration(t, d.config)
	reloaded := strings.Replace(mustReadFile(t, d.config), "tools_enabled = false", "tools_enabled = true", 1)
	if reloaded == mustReadFile(t, d.config) {
		t.Fatal("config did not contain the tools_enabled toggle")
	}
	writeConfigText(t, d.config, reloaded)
	sendDaemonSignal(t, d, syscall.SIGHUP)
	waitForConfigEventSince(t, d, daemon.EventConfigReloadApplied, cursor)
	if after := configFileGeneration(t, d.config); after == before {
		t.Fatal("config file bytes did not change")
	}

	writer, err := os.OpenFile(gate, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	waitForConfigEventSince(t, d, daemon.EventRequestPlanned, cursor)

	firstTraceRows := traceRows(t, d, firstTrace)
	if traceHasAction(firstTraceRows, daemon.EventPlanningToolLoopCompleted) ||
		traceHasAction(firstTraceRows, "dynamic_tool_call") {
		t.Fatalf("in-flight run changed its snapshot:\n%+v", firstTraceRows)
	}
	if err := os.WriteFile(agentPath, []byte(fakePlanAgent), fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}

	secondTrace := "22222222-2222-4222-8222-222222222222"
	cursor = journalHeadRowID(t, d.journal)
	second := createPortalRequest(t, d, "docs", secondTrace, toolsSliceBody)
	if second.code != wantOK {
		t.Fatalf("second portal request = %+v", second)
	}
	waitForConfigEventSince(t, d, daemon.EventRequestPlanned, cursor)
	secondRows := traceRows(t, d, secondTrace)
	if !traceHasAction(secondRows, daemon.EventPlanningToolLoopCompleted) ||
		!traceHasAction(secondRows, "dynamic_tool_call") {
		t.Fatalf("next run did not use reloaded tools_enabled:\n%+v", secondRows)
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func traceHasAction(rows []daemonActivityRow, action string) bool {
	for _, row := range rows {
		if row.ActionType == action {
			return true
		}
	}
	return false
}

//nolint:gocyclo // The control test verifies the CLI output, journal row, status and next analysis in one flow.
func TestConfigReloadControlOpAppliesFromNextRound(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	config := disabledAnalysisConfig(planDaemonConfig(planTestImage))
	d := startPlanDaemonConfig(t, shortTempDir(t), config)
	defer d.stop()
	initialGeneration := configFileGeneration(t, d.config)
	first := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole)
	d.waitPlanned(t)
	if rows, _, _ := analysisRowsInTrace(t, d, first.TraceID); len(rows) != 0 {
		t.Fatalf("first request analyzed with disabled config: %+v", rows)
	}

	updated := strings.Replace(config, "[request_analysis]\nenabled = false\n",
		"[request_analysis]\nenabled = true\n", 1)
	if updated == config {
		t.Fatal("config did not contain the analysis block")
	}
	writeConfigText(t, d.config, updated)
	newGeneration := configFileGeneration(t, d.config)
	got := runExactl(t, d.binary, "config", "reload", "--config", d.config, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("config reload = %+v", got)
	}
	var output configReloadOutput
	if err := json.Unmarshal([]byte(got.stdout), &output); err != nil {
		t.Fatalf("decode reload output %q: %v", got.stdout, err)
	}
	if output.Event != daemon.EventConfigReloadApplied || output.Status != configReloadStatus ||
		output.Generation != newGeneration {
		t.Fatalf("reload output = %+v, want generation %s", output, newGeneration)
	}
	appliedRows := configRowsWithAction(t, d, daemon.EventConfigReloadApplied)
	if len(appliedRows) != 1 {
		t.Fatalf("config.reload.applied rows = %d, want 1", len(appliedRows))
	}
	var payload struct {
		PreviousGeneration string `json:"previous_generation"`
		Generation         string `json:"generation"`
	}
	if err := json.Unmarshal([]byte(appliedRows[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.PreviousGeneration != initialGeneration || payload.Generation != newGeneration ||
		appliedRows[0].TraceID == "" {
		t.Fatalf("config.reload.applied row = %+v payload = %+v", appliedRows[0], payload)
	}
	if status := daemonStatusSnapshot(t, d); status.ConfigGeneration == nil ||
		*status.ConfigGeneration != newGeneration {
		t.Fatalf("status generation = %v, want %s", status.ConfigGeneration, newGeneration)
	}

	cursor := journalHeadRowID(t, d.journal)
	second := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole)
	waitForConfigEventSince(t, d, daemon.EventRequestAnalyzed, cursor)
	waitForConfigEventSince(t, d, daemon.EventRequestPlanned, cursor)
	rows, skipped, _ := analysisRowsInTrace(t, d, second.TraceID)
	if len(rows) != 1 || skipped != 0 {
		t.Fatalf("second request analysis rows = %+v, skipped = %d", rows, skipped)
	}
}

//nolint:gocyclo // The invalid-reload test verifies the failed row, last good status and next planned run in one flow.
func TestConfigReloadInvalidConfigKeepsDaemonHealthy(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPlanDaemonConfig(t, shortTempDir(t), planDaemonConfig(planTestImage))
	defer d.stop()
	initialGeneration := configFileGeneration(t, d.config)
	initial := daemonStatusSnapshot(t, d)
	if initial.PID == nil || initial.ConfigGeneration == nil || *initial.ConfigGeneration != initialGeneration {
		t.Fatalf("initial status = %+v, want generation %s", initial, initialGeneration)
	}
	pid := *initial.PID
	first := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole)
	d.waitPlanned(t)
	if first.RequestID == "" {
		t.Fatalf("first request = %+v", first)
	}

	writeConfigText(t, d.config, "[system\nroot = \"")
	cursor := journalHeadRowID(t, d.journal)
	if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
		t.Fatalf("signal SIGHUP: %v", err)
	}
	waitForConfigEventSince(t, d, daemon.EventConfigReloadFailed, cursor)
	failedRows := configRowsWithAction(t, d, daemon.EventConfigReloadFailed)
	if len(failedRows) != 1 {
		t.Fatalf("config.reload.failed rows = %d, want 1", len(failedRows))
	}
	var failed struct {
		Reason     string `json:"reason"`
		Generation string `json:"generation"`
	}
	if err := json.Unmarshal([]byte(failedRows[0].Payload), &failed); err != nil {
		t.Fatal(err)
	}
	if failed.Reason == "" || failed.Generation != initialGeneration || failedRows[0].TraceID == "" {
		t.Fatalf("config.reload.failed row = %+v payload = %+v", failedRows[0], failed)
	}
	traceID := "33333333-3333-4333-8333-333333333333"
	_, content, err := l0.FormatRequestFile(l0.RequestCreateInput{
		Description: analysisSliceSimpleBody, AgentRole: leaf.DefaultAgentRole,
		Source: l0.RequestSourceFile, CreatedBy: "operator", TraceID: traceID,
		CreatedAt: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	requestDir := filepath.Join(d.root, "Workspace", "Requests")
	if err := os.MkdirAll(requestDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cursor = journalHeadRowID(t, d.journal)
	requestPath := filepath.Join(requestDir, "request-"+traceID[:8]+".md")
	if err := os.WriteFile(requestPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForConfigEventSince(t, d, daemon.EventRequestPlanned, cursor)
	writeConfigText(t, d.config, planDaemonConfig(planTestImage))
	if status := daemonStatusSnapshot(t, d); status.ConfigGeneration == nil ||
		*status.ConfigGeneration != initialGeneration {
		t.Fatalf("generation after planning = %v, want %s", status.ConfigGeneration, initialGeneration)
	}
}

func TestConfigReloadRelativeRootOutsideWorkingDir(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	base := shortTempDir(t)
	configDir := filepath.Join(base, "config")
	root := filepath.Join(configDir, "work")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "exa.config.toml")
	config := fmt.Sprintf(`[system]
root = "work"
[ai]
provider = "mock"
[ai.mock]
strategy = "pattern"
[quality_gate]
enabled = false
[request_analysis]
enabled = false
[planning]
image = %q
`, planTestImage)
	d := startPlanDaemonConfigAtPath(t, root, configPath, config)
	defer d.stop()
	created := d.createRequest(t, analysisSliceSimpleBody, leaf.DefaultAgentRole)
	d.waitPlanned(t)
	planPath := filepath.Join(root, "Workspace", "Plans", created.RequestID+"_plan.md")
	if _, err := os.Stat(planPath); err != nil {
		t.Fatalf("plan view under resolved workspace root: %v", err)
	}

	initialGeneration := configFileGeneration(t, configPath)
	updated := strings.Replace(config, "[request_analysis]\nenabled = false\n",
		"[request_analysis]\nenabled = true\n", 1)
	if updated == config {
		t.Fatal("config did not contain analysis block")
	}
	writeConfigText(t, configPath, updated)
	newGeneration := configFileGeneration(t, configPath)
	got := runExactl(t, d.binary, "config", "reload", "--config", configPath, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("config reload = %+v", got)
	}
	appliedRows := configRowsWithAction(t, d, daemon.EventConfigReloadApplied)
	if len(appliedRows) != 1 {
		t.Fatalf("config.reload.applied rows = %d, want 1", len(appliedRows))
	}
	var payload struct {
		PreviousGeneration string `json:"previous_generation"`
		Generation         string `json:"generation"`
	}
	if err := json.Unmarshal([]byte(appliedRows[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.PreviousGeneration != initialGeneration || payload.Generation != newGeneration {
		t.Fatalf("reload payload = %+v, generations %s -> %s", payload, initialGeneration, newGeneration)
	}
	if status := daemonStatusSnapshot(t, d); status.ConfigGeneration == nil ||
		*status.ConfigGeneration != newGeneration {
		t.Fatalf("status generation = %v, want %s", status.ConfigGeneration, newGeneration)
	}
}

func TestConfigReloadAppliesConfigDBOverride(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "exa.toml")
	writeConfigText(t, configPath,
		"[system]\nroot = \".\"\n[planning]\ntools_enabled = false\n")
	logger := slog.New(slog.DiscardHandler)
	plain, err := loadDaemonStartupConfigAtPath(
		t.Context(), configPath, l1.ConfigSourceDefaultFile, "trace", logger,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Config.Planning.ToolsEnabled {
		t.Fatal("plain startup enabled planning tools")
	}
	writeBoolOverride(t, root, "planning.tools_enabled", true)
	source := openReloadablePlanningConfig(plain, configPath, root, nil, logger)
	if err = source.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	current := source.Current()
	if !current.Config.Planning.ToolsEnabled {
		t.Fatal("reload did not apply the config.db override")
	}
	if current.Generation == plain.Generation {
		t.Fatal("reload generation did not include the config.db override")
	}
	if current.Generation == configFileGeneration(t, configPath) {
		t.Fatal("reload generation equals the TOML-only generation")
	}
}

func writeBoolOverride(t *testing.T, root, key string, value bool) {
	t.Helper()
	writer, err := configstore.OpenWrite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	_, setErr := writer.Set(t.Context(), key, schemas.Value{Kind: schemas.KindBool, Bool: value},
		leaf.ActorTypeUser, configstore.WriteOptions{})
	closeErr := writer.Close()
	if setErr != nil {
		t.Fatal(setErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
}

//nolint:gocyclo // The retry test verifies commit, failed reload, retry and status in one flow.
func TestBuiltBinaryReloadFailureRetryAppliesOverride(t *testing.T) {
	binary := buildBinary(t)
	root := t.TempDir()
	configPath := filepath.Join(root, "exa.toml")
	validConfig := "[system]\nroot = \".\"\n[ai]\nprovider = \"mock\"\n" +
		"[ai.mock]\nstrategy = \"pattern\"\n[quality_gate]\nenabled = false\n" +
		"[planning]\ntools_enabled = false\n"
	writeConfigText(t, configPath, validConfig)
	started := runExactl(t, binary, "daemon", "start", "--config", configPath, "-o", "json")
	if started.code != wantOK {
		t.Fatalf("daemon start = %+v", started)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopAdminDaemon(binary, configPath)
			stopped = true
		}
	}
	t.Cleanup(stop)
	initialGeneration := adminFileDigest(t, configPath)
	if got := adminStatusGeneration(t, binary, configPath); got != initialGeneration {
		t.Fatalf("initial generation = %s, want %s", got, initialGeneration)
	}
	writeConfigText(t, configPath, "[system\nroot = \"")
	writerConfig := filepath.Join(root, "writer.toml")
	writeConfigText(t, writerConfig, "[system]\nroot = \".\"\n")
	committed := runConfigAt(t, binary, root, writerConfig, "set", "planning.tools_enabled", "true")
	if committed.code != wantInvalid || !strings.Contains(committed.stderr, "config reload error") {
		t.Fatalf("committed write with failed reload = %+v", committed)
	}
	updated := configJournalRows(t, root, configUpdatedAction)
	if len(updated) != 1 || updated[0].Target != "planning.tools_enabled" {
		t.Fatalf("config.updated rows = %+v, want one committed write", updated)
	}
	failed := configJournalRows(t, root, daemon.EventConfigReloadFailed)
	if len(failed) == 0 {
		t.Fatal("config.reload.failed row missing")
	}
	if got := adminStatusGeneration(t, binary, writerConfig); got != initialGeneration {
		t.Fatalf("generation after failed reload = %s, want %s", got, initialGeneration)
	}
	expectConfigResult(t, runConfigAt(t, binary, root, writerConfig, "get", "planning.tools_enabled"),
		result{stdout: "true\n"})
	writeConfigText(t, configPath, validConfig)
	reloaded := runExactl(t, binary, "config", "reload", "--config", configPath, "-o", "json")
	if reloaded.code != wantOK {
		t.Fatalf("retry reload = %+v", reloaded)
	}
	var output configReloadOutput
	if err := json.Unmarshal([]byte(reloaded.stdout), &output); err != nil {
		t.Fatalf("decode reload output %q: %v", reloaded.stdout, err)
	}
	if output.Event != daemon.EventConfigReloadApplied || output.Status != configReloadStatus ||
		output.Generation == "" || output.Generation == initialGeneration {
		t.Fatalf("retry reload output = %+v, want a generation with the override", output)
	}
	if got := adminStatusGeneration(t, binary, configPath); got != output.Generation {
		t.Fatalf("generation after retry = %s, want %s", got, output.Generation)
	}
	assertReloadGenerationJournaled(t, root, output.Generation)
	stop()
}
