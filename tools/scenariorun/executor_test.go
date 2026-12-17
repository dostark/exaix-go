package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	fakeExactlScript = "#!/bin/sh\nprintf '%s' \"$FAKE_STDOUT\"\n" +
		"printf '%s' \"$FAKE_STDERR\" >&2\nexit \"${FAKE_EXIT:-0}\"\n"
	stepRecordMsg   = "scenario.step"
	testTrace       = "0a1b2c3d-0000-4000-8000-000000000001"
	otherTrace      = "0a1b2c3d-0000-4000-8000-000000000002"
	testRequestID   = "request-0a1b2c3d"
	planFile        = "Workspace/Plans/request-0a1b2c3d_plan.md"
	planText        = "---\ntrace_id: x\n---\n## Execution Steps\n## Step 1\n"
	textRequestLine = "request.created Workspace/Requests/" + testRequestID + ".md (trace_id=" + testTrace +
		", outcome=created)\n"
)

// fakeBin writes a placeholder exaix and a scripted exactl beside it and returns the exaix path.
func fakeBin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeExecutable(t, dir, runtimeProgramName)
	if err := os.WriteFile(filepath.Join(dir, controllerProgramName), []byte(fakeExactlScript), execMode); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, runtimeProgramName)
}

// newTestSandbox prepares a sandbox from the base pack with the host environment.
func newTestSandbox(t *testing.T) (*Sandbox, SandboxOptions) {
	t.Helper()
	scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()))
	opts := sandboxOptions(t, writePack(t, basePack()), scenario, &bytes.Buffer{})
	opts.BaseEnv = append(opts.BaseEnv, os.Environ()...)
	sb, err := PrepareSandbox(t.Context(), opts)
	if err != nil {
		t.Fatalf("PrepareSandbox: %v", err)
	}
	return sb, opts
}

// newTestExecutor returns an executor over a fresh sandbox with its log buffer.
func newTestExecutor(t *testing.T, bin string) (*StepExecutor, *Sandbox, *bytes.Buffer) {
	t.Helper()
	sb, opts := newTestSandbox(t)
	return executorFor(t, sb, opts, bin)
}

func executorFor(t *testing.T, sb *Sandbox, opts SandboxOptions, bin string) (*StepExecutor, *Sandbox, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	executor, err := NewStepExecutor(t.Context(), sb, bin, opts.Scenario.ID, logger)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	return executor, sb, &logs
}

// stepsOf decodes the steps of a scenario whose steps block is the given YAML.
func stepsOf(t *testing.T, steps string) []ScenarioStep {
	t.Helper()
	text := `schema_version: "1.0.0"
id: "executor-case"
title: "Executor case"
pack: "smoke"
tags: ["smoke"]
request_fixture: "` + testFixture + `"
mode_support: ["auto"]
portals: []
steps:
` + steps
	return decodeTestScenario(t, text).Steps
}

func fakeExactlStep(id, command string, args []string, env map[string]string) ScenarioStep {
	return ScenarioStep{ID: id, Type: StepExactl, Command: command, Args: args, Env: env}
}

func assertObservation(t *testing.T, got StepObservation, exit int, infra string) {
	t.Helper()
	if got.ExitCode != exit || got.InfraReason != infra {
		t.Errorf("step %s = exit %d infra %q (stdout %q stderr %q), want exit %d infra %q",
			got.StepID, got.ExitCode, got.InfraReason, got.Stdout, got.Stderr, exit, infra)
	}
}

func TestExecuteExactlAndFileSteps(t *testing.T) {
	executor, sb, logs := newTestExecutor(t, fakeBin(t))
	ctx := t.Context()
	ran := executor.Execute(ctx, fakeExactlStep("hello", "status", []string{"$CELL_PROVIDER"}, map[string]string{
		"FAKE_STDOUT": "hello $WORKSPACE_ROOT", "FAKE_EXIT": "3", "FAKE_STDERR": "warn",
	}))
	assertObservation(t, ran, 3, "")
	if ran.Stdout != "hello "+sb.workspaceRoot || ran.Stderr != "warn" {
		t.Errorf("exactl output = %q / %q", ran.Stdout, ran.Stderr)
	}
	steps := stepsOf(t, `  - id: "write"
    type: "write-file"
    path: "`+planFile+`"
    content: "---\ntrace_id: x\n---\n## Execution Steps\n"
  - id: "append"
    type: "write-file"
    path: "`+planFile+`"
    content: "## Step 1\n"
    append: true
  - id: "wait"
    type: "wait-for-file"
    args: ["**/Plans/*_plan.md"]
  - id: "contains"
    type: "file-contains"
    file_pattern: "Workspace/Plans/*_plan.md"
    output_criteria:
      - id: "steps"
        kind: "text-matches"
        matches: ["## step 1"]
        flags: "i"
  - id: "json"
    type: "json-assert"
    file_pattern: "**/*_plan.md"
  - id: "remove"
    type: "remove-files"
    args: ["**/*_plan.md"]
`)
	for _, step := range steps {
		assertObservation(t, executor.Execute(ctx, step), 0, "")
	}
	planPath := filepath.Join(sb.workspaceRoot, filepath.FromSlash(planFile))
	if _, err := os.Stat(planPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("remove-files left the plan: %v", err)
	}
	expired, cancel := context.WithDeadline(ctx, time.Now())
	defer cancel()
	assertObservation(t, executor.Execute(expired, steps[2]), 1, InfraStepTimeout)
	unsupported := stepsOf(t, `  - id: "count"
    type: "journal-assert"
    action_type: "plan.detected"
    expect_count: 2
`)
	assertObservation(t, executor.Execute(ctx, unsupported[0]), 1, InfraStepFieldUnsupported)
	t.Run("journal-assert", testJournalAssert)
	assertStepRecord(t, logs, "hello", string(StepStatusFailed))
	assertStepRecord(t, logs, "wait", string(StepStatusPassed))
}

func assertStepRecord(t *testing.T, logs *bytes.Buffer, stepID, status string) {
	t.Helper()
	for line := range strings.Lines(logs.String()) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record[slog.MessageKey] != stepRecordMsg || record["step_id"] != stepID {
			continue
		}
		_, timed := record["duration_ms"].(float64)
		if record[slog.LevelKey] != "INFO" || record["status"] != status || record["scenario_id"] != "sandbox-case" ||
			record["type"] == nil || !timed {
			t.Errorf("step record = %v, want status %s", record, status)
		}
		return
	}
	t.Errorf("no %s record for %s", stepRecordMsg, stepID)
}

// appendEvents writes events to the sandbox journal, creating it on first use.
func appendEvents(t *testing.T, sb *Sandbox, inputs ...l1.JournalInput) {
	t.Helper()
	path := filepath.Join(sb.workspaceRoot, defaultRuntimeDir, journalFile)
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		t.Fatal(err)
	}
	store, err := journalstore.Open(path, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AppendInputs(t.Context(), inputs); err != nil {
		t.Fatal(err)
	}
}

func event(id, trace, action string) l1.JournalInput {
	return l1.JournalInput{
		ID: id, TraceID: trace, Actor: "test", ActionType: action,
		Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func testJournalAssert(t *testing.T) {
	ctx := t.Context()
	sb, opts := newTestSandbox(t)
	appendEvents(t, sb, event("old", testTrace, "plan.ready"))
	executor, _, _ := executorFor(t, sb, opts, fakeBin(t))
	appendEvents(t, sb, event("mine", testTrace, "plan.detected"), event("theirs", otherTrace, "request.failed"))
	created := executor.Execute(ctx, fakeExactlStep("submit", exactlRequestCommand, []string{"create"},
		map[string]string{"FAKE_STDOUT": textRequestLine}))
	assertObservation(t, created, 0, "")
	steps := stepsOf(t, `  - id: "mine"
    type: "journal-assert"
    action_type: "plan.detected"
    trace_scoped: true
  - id: "theirs"
    type: "journal-assert"
    action_types: ["request.failed"]
    trace_scoped: true
  - id: "before-baseline"
    type: "journal-assert"
    action_type: "plan.ready"
  - id: "any-trace"
    type: "journal-assert"
    action_types: ["request.failed", "plan.failed"]
`)
	want := []struct {
		exit   int
		stdout string
	}{{0, journalMatched}, {1, journalNoMatch}, {1, journalNoMatch}, {0, journalMatched}}
	for index, step := range steps {
		got := executor.Execute(ctx, step)
		assertObservation(t, got, want[index].exit, "")
		if got.Stdout != want[index].stdout {
			t.Errorf("%s stdout = %q, want %q", step.ID, got.Stdout, want[index].stdout)
		}
	}
}

func TestExecutorRefusesSandboxEscape(t *testing.T) {
	executor, sb, _ := newTestExecutor(t, fakeBin(t))
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.md")
	if err := os.WriteFile(victim, []byte("keep\n"), fileMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(sb.workspaceRoot, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(sb.workspaceRoot, "victim_plan.md")); err != nil {
		t.Fatal(err)
	}
	escape := filepath.Join("..", "..", filepath.Base(outside), "victim.md")
	cases := []ScenarioStep{
		{ID: "write-dotdot", Type: "write-file", Path: escape, Content: new("gone\n")},
		{ID: "write-absolute", Type: "write-file", Path: victim, Content: new("gone\n")},
		{ID: "write-symlink-dir", Type: "write-file", Path: "link/victim.md", Content: new("gone\n")},
		{ID: "write-symlink-file", Type: "write-file", Path: "victim_plan.md", Content: new("gone\n")},
		{ID: "remove-dotdot", Type: "remove-files", Args: []string{"../**/victim.md"}},
		{ID: "remove-absolute", Type: "remove-files", Args: []string{victim}},
	}
	for _, step := range cases {
		assertObservation(t, executor.Execute(t.Context(), step), 1, InfraSandboxPathRejected)
	}
	removeAll := ScenarioStep{ID: "remove-through-links", Type: "remove-files", Args: []string{"**/*.md"}}
	assertObservation(t, executor.Execute(t.Context(), removeAll), 0, "")
	if raw, err := os.ReadFile(victim); err != nil || string(raw) != "keep\n" {
		t.Errorf("the file outside the sandbox changed: %q, %v", raw, err)
	}
}

func TestRequestIDExtractionFromTextAndJSON(t *testing.T) {
	jsonLine := `{"event":"request.created","trace_id":"` + testTrace + `","request_id":"` + testRequestID +
		`","path":"Workspace/Requests/` + testRequestID + `.md","outcome":"created"}` + "\n"
	for name, output := range map[string]string{"text": textRequestLine, "json": jsonLine} {
		requestID, traceID, found := extractRequest(output)
		if !found || requestID != testRequestID || traceID != testTrace {
			t.Errorf("%s: extractRequest = %q, %q, %v", name, requestID, traceID, found)
		}
	}
	executor, _, _ := newTestExecutor(t, fakeBin(t))
	ctx := t.Context()
	create := fakeExactlStep("create", exactlRequestCommand, []string{"create"},
		map[string]string{"FAKE_STDOUT": "request.queued somewhere\n"})
	assertObservation(t, executor.Execute(ctx, create), 0, "")
	show := fakeExactlStep("show", exactlRequestCommand, []string{"show", "$REQUEST_ID"}, nil)
	assertObservation(t, executor.Execute(ctx, show), 1, InfraVariableUnset)
	scoped := ScenarioStep{ID: "scoped", Type: "journal-assert", ActionType: "plan.detected", TraceScoped: true}
	assertObservation(t, executor.Execute(ctx, scoped), 1, InfraVariableUnset)
	create.Env = map[string]string{"FAKE_STDOUT": jsonLine}
	assertObservation(t, executor.Execute(ctx, create), 0, "")
	show.Env = map[string]string{"FAKE_STDOUT": "$REQUEST_ID"}
	shown := executor.Execute(ctx, show)
	assertObservation(t, shown, 0, "")
	if shown.Stdout != testRequestID {
		t.Errorf("$REQUEST_ID expanded to %q", shown.Stdout)
	}
}

func TestRunnableCasesUseSupportedStepFields(t *testing.T) {
	fixture := readReference[smokeFixture](t, "ci_smoke_cases.json")
	checked := 0
	for _, recorded := range fixture.Cases {
		scenario, classification := classifyRecorded(t, recorded)
		if !classification.Runnable {
			continue
		}
		var cell MatrixCell
		if scenario.Matrix != nil && len(recorded.ActiveCells) > 0 {
			cell = scenario.Matrix.Cells[recorded.ActiveCells[0].Index]
		}
		for _, step := range StepsForCell(scenario.Steps, cell) {
			if field := unsupportedStepField(step); field != "" {
				t.Errorf("%s step %s: unsupported field %s", recorded.ID, step.ID, field)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no runnable step was checked")
	}
}

func TestAdaptExactlLogArgsAddsSandboxJournal(t *testing.T) {
	journal := "/sandbox/.exa/journal.db"
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "wait without db",
			args: []string{"log", "wait", "--event", "skills.resolved", "--timeout", "60"},
			want: []string{"log", "wait", "--event", "skills.resolved", "--timeout", "60", "--db", journal},
		},
		{
			name: "wait with db",
			args: []string{"log", "wait", "--db", "/other.db", "--event", "skills.resolved"},
			want: []string{"log", "wait", "--db", "/other.db", "--event", "skills.resolved"},
		},
		{
			name: "wait with attached db",
			args: []string{"log", "wait", "--db=/other.db", "--event", "skills.resolved"},
			want: []string{"log", "wait", "--db=/other.db", "--event", "skills.resolved"},
		},
		{
			name: "request create unchanged",
			args: []string{"request", "create", "--file", "request.md"},
			want: []string{"request", "create", "--file", "request.md"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := adaptExactlLogArgs(tc.args, journal)
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("adaptExactlLogArgs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNewStepExecutorNeedsExactlBesideBin(t *testing.T) {
	dir := t.TempDir()
	writeExecutable(t, dir, runtimeProgramName)
	scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()))
	var logs bytes.Buffer
	sb, err := PrepareSandbox(t.Context(), sandboxOptions(t, writePack(t, basePack()), scenario, &logs))
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewStepExecutor(t.Context(), sb, filepath.Join(dir, runtimeProgramName), scenario.ID, nil)
	if !errors.Is(err, ErrExactlMissing) {
		t.Fatalf("NewStepExecutor = %v, want %v", err, ErrExactlMissing)
	}
}

func TestStepEnvScrubsDenoFromStepPath(t *testing.T) {
	executor, sb, _ := newTestExecutor(t, fakeBin(t))
	denoDir, toolDir := t.TempDir(), t.TempDir()
	writeExecutable(t, denoDir, denoCommand)
	stepPath := strings.Join([]string{toolDir, denoDir, "$WORKSPACE_ROOT/bin", "/usr/bin"},
		string(os.PathListSeparator))
	env, err := executor.stepEnv(map[string]string{envPath: stepPath, "STEP_FLAG": "on"})
	if err != nil {
		t.Fatalf("stepEnv: %v", err)
	}
	want := strings.Join([]string{toolDir, sb.workspaceRoot + "/bin", "/usr/bin"}, string(os.PathListSeparator))
	values := envMap(env)
	if values[envPath] != want {
		t.Errorf("PATH = %q, want %q without the deno directory", values[envPath], want)
	}
	if lookPathIn(values[envPath], denoCommand) {
		t.Errorf("deno is reachable on the step PATH %q", values[envPath])
	}
	if values["STEP_FLAG"] != "on" {
		t.Errorf("STEP_FLAG = %q, want the step value", values["STEP_FLAG"])
	}
	paths := 0
	for _, entry := range env {
		if strings.HasPrefix(entry, envPath+"=") {
			paths++
		}
	}
	if paths != 1 {
		t.Errorf("env holds %d PATH entries, want one", paths)
	}
}
