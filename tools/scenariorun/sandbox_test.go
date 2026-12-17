package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const (
	testImage       = "registry.example/planner@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testOtherImage  = "registry.example/other@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	testFixture     = "fixtures/request.md"
	testFixtureText = "# Plan the parser\n"
	testCellConfig  = "configs/mock.toml"
	testAgentPath   = "Blueprints/Agents/default.md"
	testAgentText   = "---\nagent_id: default\n---\n"
	testConfigText  = "[system]\nroot = \".\"\n\n[watcher]\ndebounce_ms = 200\n\n[ai]\nprovider = \"mock\"\n"
	testPortalAlias = "fixture-portal"
	testPortalSrc   = "fixtures/portal"
	testPortalFile  = "fixtures/portal/README.md"
	sandboxReadyMsg = "scenario.sandbox.ready"
	debugLevelText  = "DEBUG"
	fileMode        = 0o600
	dirMode         = 0o750
	execMode        = 0o700
)

// scenarioYAML returns a decodable mock-cell scenario with the given extra top-level lines and portals.
func scenarioYAML(fixture, portals, extra, submitArgs string) string {
	return `schema_version: "1.0.0"
id: "sandbox-case"
title: "Sandbox case"
pack: "smoke"
tags: ["smoke"]
request_fixture: "` + fixture + `"
mode_support: ["auto"]
portals: ` + portals + `
` + extra + `matrix:
  cells:
    - tool: "exactl"
      provider: "mock"
      config: "` + testCellConfig + `"
      requires_bin: "true"
steps:
  - id: "start-daemon"
    type: "exactl"
    command: "daemon"
    args: ["start"]
  - id: "submit"
    type: "exactl"
    command: "request"
    args: [` + submitArgs + `]
`
}

func defaultSubmitArgs() string { return `"create", "--file", "$REQUEST_FIXTURE"` }

func decodeTestScenario(t *testing.T, text string) ScenarioFile {
	t.Helper()
	scenario, err := DecodeScenario([]byte(text))
	if err != nil {
		t.Fatalf("decode scenario: %v", err)
	}
	return scenario
}

// writePack writes an export pack of regular files and returns its directory.
func writePack(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), fileMode); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func basePack() map[string]string {
	return map[string]string{
		testFixture:    testFixtureText,
		testCellConfig: testConfigText,
		testAgentPath:  testAgentText,
	}
}

func sandboxOptions(t *testing.T, pack string, scenario ScenarioFile, logs *bytes.Buffer) SandboxOptions {
	t.Helper()
	cell := MatrixCell{}
	if scenario.Matrix != nil {
		cell = scenario.Matrix.Cells[0]
	}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return SandboxOptions{
		WorkDir:       t.TempDir(),
		ExportDir:     pack,
		Scenario:      scenario,
		Cell:          cell,
		PlanningImage: testImage,
		BaseEnv:       []string{"PATH=/usr/bin:/bin", "HOME=/home/runner"},
		Logger:        logger,
	}
}

func readSeededConfig(t *testing.T, sb *Sandbox) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(sb.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := toml.Unmarshal(raw, &config); err != nil {
		t.Fatalf("seeded config is not valid TOML: %v\n%s", err, raw)
	}
	return config
}

func tableValue(t *testing.T, config map[string]any, path ...string) any {
	t.Helper()
	var value any = config
	for _, segment := range path {
		table, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("%v: %q is not inside a table", path, segment)
		}
		value = table[segment]
	}
	return value
}

func assertUnder(t *testing.T, root, path, label string) {
	t.Helper()
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		t.Fatalf("%s %q is outside the sandbox root %q", label, path, root)
	}
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s holds %d entries, want none", dir, len(entries))
	}
}

func readyRecord(t *testing.T, logs *bytes.Buffer) map[string]any {
	t.Helper()
	for line := range strings.Lines(logs.String()) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if record[slog.MessageKey] == sandboxReadyMsg {
			return record
		}
	}
	t.Fatalf("no %s record in %s", sandboxReadyMsg, logs.String())
	return nil
}

func rejectedReason(t *testing.T, err error) string {
	t.Helper()
	var infra *InfrastructureError
	if !errors.As(err, &infra) {
		t.Fatalf("error %v is not an infrastructure error", err)
	}
	return infra.Reason
}

func TestPrepareSandboxSeedsConfigAndRejectsTraversal(t *testing.T) {
	overrides := `workspace_config:
  "watcher.debounce_ms": 5
  "rate_limiting.max_cost_per_day": 2.5
  "ai.mock.strategy": "recorded"
  "memory.root_hint": "$WORKSPACE_ROOT/memory"
  "new_table.flags": [true, false]
`
	scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", overrides, defaultSubmitArgs()))
	var logs bytes.Buffer
	opts := sandboxOptions(t, writePack(t, basePack()), scenario, &logs)
	sb, err := PrepareSandbox(t.Context(), opts)
	if err != nil {
		t.Fatalf("PrepareSandbox: %v", err)
	}
	config := readSeededConfig(t, sb)
	checks := []struct {
		path []string
		want any
	}{
		{[]string{"watcher", "debounce_ms"}, int64(5)},
		{[]string{"rate_limiting", "max_cost_per_day"}, 2.5},
		{[]string{"ai", "provider"}, "mock"},
		{[]string{"ai", "mock", "strategy"}, "recorded"},
		{[]string{"memory", "root_hint"}, sb.workspaceRoot + "/memory"},
		{[]string{"system", "root"}, "."},
	}
	for _, check := range checks {
		if got := tableValue(t, config, check.path...); got != check.want {
			t.Errorf("%v = %#v (%T), want %#v", check.path, got, got, check.want)
		}
	}
	flags, ok := tableValue(t, config, "new_table", "flags").([]any)
	if !ok || !slices.Equal(flags, []any{true, false}) {
		t.Errorf("new_table.flags = %#v", flags)
	}
	assertSeededFiles(t, sb)
	record := readyRecord(t, &logs)
	if record[slog.LevelKey] != debugLevelText || record["scenario_id"] != scenario.ID {
		t.Errorf("ready record = %v", record)
	}
	wantOverrides := []any{
		"ai.mock.strategy", "memory.root_hint", "new_table.flags", "rate_limiting.max_cost_per_day",
		"watcher.debounce_ms",
	}
	if got, _ := record["overrides"].([]any); !slices.Equal(got, wantOverrides) {
		t.Errorf("ready record overrides = %v, want %v", record["overrides"], wantOverrides)
	}
	if got, ok := record["portals"].([]any); !ok || len(got) != 0 {
		t.Errorf("ready record portals = %#v, want an empty list", record["portals"])
	}
	t.Run("rejections", testSandboxRejections)
}

func assertSeededFiles(t *testing.T, sb *Sandbox) {
	t.Helper()
	agent, err := os.ReadFile(filepath.Join(sb.workspaceRoot, filepath.FromSlash(testAgentPath)))
	if err != nil || string(agent) != testAgentText {
		t.Errorf("staged Blueprint = %q, %v", agent, err)
	}
	fixture, err := os.ReadFile(sb.Vars()[varRequestFixture])
	if err != nil || string(fixture) != testFixtureText {
		t.Errorf("staged fixture = %q, %v", fixture, err)
	}
	for name, path := range map[string]string{
		"config": sb.configPath, "workspace": sb.workspaceRoot, varRequestFixture: sb.Vars()[varRequestFixture],
		varRepoRoot: sb.Vars()[varRepoRoot],
	} {
		assertUnder(t, sb.rootDir, path, name)
	}
	if sb.Vars()[varWorkspaceRoot] != sb.workspaceRoot || sb.Vars()[varCellProvider] != "mock" {
		t.Errorf("sandbox vars = %v", sb.Vars())
	}
}

func testSandboxRejections(t *testing.T) {
	portalArgs := `"create", "--portal", "` + testPortalAlias + `", "--file", "$REQUEST_FIXTURE"`
	usedPortal := func(source string) string {
		return `[{alias: "` + testPortalAlias + `", source_path: "` + source + `"}]`
	}
	cases := []struct {
		name     string
		scenario string
		pack     func(dir string) error
	}{
		{name: "fixture traversal", scenario: scenarioYAML("../escape.md", "[]", "", defaultSubmitArgs())},
		{name: "absolute fixture", scenario: scenarioYAML("/etc/hostname", "[]", "", defaultSubmitArgs())},
		{name: "portal traversal", scenario: scenarioYAML(testFixture, usedPortal("../outside"), "", portalArgs)},
		{name: "absolute portal", scenario: scenarioYAML(testFixture, usedPortal("/etc"), "", portalArgs)},
		{
			name: "fixture symlink", scenario: scenarioYAML("fixtures/link.md", "[]", "", defaultSubmitArgs()),
			pack: func(dir string) error { return plantSymlink("/etc/hostname", dir, "fixtures/link.md") },
		},
		{
			name: "blueprint symlink", scenario: scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()),
			pack: func(dir string) error { return plantSymlink("/etc/hostname", dir, "Blueprints/Agents/x.md") },
		},
		{
			name: "portal symlink", scenario: scenarioYAML(testFixture, usedPortal(testPortalSrc), "", portalArgs),
			pack: func(dir string) error { return plantSymlink("/etc", dir, "fixtures/portal/etc") },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pack := writePack(t, basePack())
			if tc.pack != nil {
				if err := tc.pack(pack); err != nil {
					t.Fatalf("plant: %v", err)
				}
			}
			var logs bytes.Buffer
			opts := sandboxOptions(t, pack, decodeTestScenario(t, tc.scenario), &logs)
			sb, err := PrepareSandbox(t.Context(), opts)
			if err == nil {
				t.Fatalf("PrepareSandbox accepted %s at %s", tc.name, sb.rootDir)
			}
			if reason := rejectedReason(t, err); reason != ReasonSandboxPathRejected {
				t.Errorf("reason = %q, want %q (%v)", reason, ReasonSandboxPathRejected, err)
			}
			assertEmptyDir(t, opts.WorkDir)
		})
	}
}

// plantSymlink creates the slash path name under dir as a symlink to target.
func plantSymlink(target, dir, name string) error {
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	return os.Symlink(target, path)
}

// writeExecutable plants an executable file in dir.
func writeExecutable(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), execMode); err != nil {
		t.Fatal(err)
	}
}

func envMap(env []string) map[string]string {
	values := map[string]string{}
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		values[key] = value
	}
	return values
}

func TestBuildCleanEnvRemovesDenoAndProviderKeys(t *testing.T) {
	denoDir, toolDir, inertDir := t.TempDir(), t.TempDir(), t.TempDir()
	writeExecutable(t, denoDir, denoCommand)
	writeExecutable(t, toolDir, "podman")
	if err := os.WriteFile(filepath.Join(inertDir, denoCommand), []byte("text"), fileMode); err != nil {
		t.Fatal(err)
	}
	base := []string{
		"PATH=" + strings.Join([]string{denoDir, toolDir, inertDir}, string(os.PathListSeparator)),
		"HOME=/home/runner",
		"DEEPSEEK_API_KEY=deepseek-secret",
		"OPENAI_API_KEY=openai-secret",
		"EXA_LIVE_OCI_IMAGE=" + testImage,
		"EXA_CONFIG_PATH=/host/exa.config.toml",
		"EXA_LLM_PROVIDER=openai-chat",
	}
	configPath := filepath.Join(t.TempDir(), "exa.config.toml")
	mock := envMap(BuildCleanEnv(base, MatrixCell{Tool: StepExactl, Provider: providerMock}, configPath))
	wantPath := toolDir + string(os.PathListSeparator) + inertDir
	if mock[envPath] != wantPath {
		t.Errorf("PATH = %q, want %q", mock[envPath], wantPath)
	}
	for _, stripped := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "EXA_LIVE_OCI_IMAGE"} {
		if value, found := mock[stripped]; found {
			t.Errorf("%s survived a mock cell: %q", stripped, value)
		}
	}
	if mock[envLLMProvider] != providerMock || mock[envConfigPath] != configPath || mock["HOME"] != "/home/runner" {
		t.Errorf("mock env = %v", mock)
	}
	live := envMap(BuildCleanEnv(base, MatrixCell{Tool: "live", Provider: "openai-chat"}, configPath))
	if live["DEEPSEEK_API_KEY"] != "deepseek-secret" || live[envLLMProvider] != "openai-chat" {
		t.Errorf("live env = %v", live)
	}
	if _, found := live["EXA_LIVE_OCI_IMAGE"]; found {
		t.Error("EXA_LIVE_OCI_IMAGE reached a live cell")
	}
}

func TestExpandVarsReplacesAllTokens(t *testing.T) {
	vars := map[string]string{
		varWorkspaceRoot:   "/sb/workspace",
		varRequestFixture:  "/sb/inputs/request.md",
		varCellProvider:    "mock",
		varRepoRoot:        "/sb/repo-root",
		varJournalBaseline: "7",
		varStepBaseline:    "9",
		varRequestID:       "request-0a1b2c3d",
	}
	text := "$WORKSPACE_ROOT|$REQUEST_FIXTURE|$CELL_PROVIDER|$REPO_ROOT|$JOURNAL_BASELINE|$STEP_BASELINE|$REQUEST_ID"
	want := "/sb/workspace|/sb/inputs/request.md|mock|/sb/repo-root|7|9|request-0a1b2c3d"
	if got := ExpandVars(text, vars); got != want {
		t.Errorf("ExpandVars = %q, want %q", got, want)
	}
	for _, kept := range []string{"$HOME", "$WORKSPACE_ROOTS", "$TRACE_ID", "$", "$lower"} {
		if got := ExpandVars(kept, vars); got != kept {
			t.Errorf("ExpandVars(%q) = %q, want it unchanged", kept, got)
		}
	}
	if got := ExpandVars("$REQUEST_ID", map[string]string{}); got != "$REQUEST_ID" {
		t.Errorf("an unset $REQUEST_ID expanded to %q", got)
	}
}

func TestPrepareSandboxSeedsDefaultSystemRootWithoutCellConfig(t *testing.T) {
	files := basePack()
	delete(files, testCellConfig)
	text := scenarioYAML(testFixture, "[]", "", defaultSubmitArgs())
	start, end := strings.Index(text, "matrix:\n"), strings.Index(text, "steps:\n")
	if start < 0 || end <= start {
		t.Fatal("test scenario lacks a matrix block")
	}
	scenario := decodeTestScenario(t, text[:start]+text[end:])
	var logs bytes.Buffer
	sb, err := PrepareSandbox(t.Context(), sandboxOptions(t, writePack(t, files), scenario, &logs))
	if err != nil {
		t.Fatalf("PrepareSandbox: %v", err)
	}
	if got := tableValue(t, readSeededConfig(t, sb), systemTable, systemRootKey); got != "." {
		t.Fatalf("system.root = %#v, want %q", got, ".")
	}
}

func TestPrepareSandboxSeedsBaselineGateDefaults(t *testing.T) {
	scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()))
	var logs bytes.Buffer
	sb, err := PrepareSandbox(t.Context(), sandboxOptions(t, writePack(t, basePack()), scenario, &logs))
	if err != nil {
		t.Fatalf("PrepareSandbox: %v", err)
	}
	config := readSeededConfig(t, sb)
	for _, table := range []string{requestAnalysisKey, qualityGateKey} {
		if got, isBool := tableValue(t, config, table, enabledKey).(bool); !isBool || got {
			t.Errorf("%s.enabled = %#v, want false", table, got)
		}
	}
}

func TestPrepareSandboxSeedsPlanningImage(t *testing.T) {
	planningOverride := `workspace_config:
  "planning.image": "` + testOtherImage + `"
`
	cases := []struct{ name, extra, config string }{
		{name: "cell config without planning", config: testConfigText},
		{
			name:   "cell config with planning",
			config: testConfigText + "\n[planning]\nimage = \"" + testOtherImage + "\"\n",
		},
		{name: "override sets another image", extra: planningOverride, config: testConfigText},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := basePack()
			files[testCellConfig] = tc.config
			scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", tc.extra, defaultSubmitArgs()))
			var logs bytes.Buffer
			sb, err := PrepareSandbox(t.Context(), sandboxOptions(t, writePack(t, files), scenario, &logs))
			if err != nil {
				t.Fatalf("PrepareSandbox: %v", err)
			}
			if got := tableValue(t, readSeededConfig(t, sb), "planning", "image"); got != testImage {
				t.Errorf("planning.image = %#v, want %q", got, testImage)
			}
		})
	}
	t.Run("missing image", func(t *testing.T) {
		scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()))
		var logs bytes.Buffer
		opts := sandboxOptions(t, writePack(t, basePack()), scenario, &logs)
		opts.PlanningImage = ""
		sb, err := PrepareSandbox(t.Context(), opts)
		if err == nil {
			t.Fatalf("PrepareSandbox prepared %s without an image", sb.rootDir)
		}
		var infra *InfrastructureError
		if !errors.As(err, &infra) || infra.Reason != ReasonPlanningImageMissing {
			t.Errorf("error = %#v, want %s", err, ReasonPlanningImageMissing)
		}
		assertEmptyDir(t, opts.WorkDir)
	})
}

// rootOverride returns workspace_config lines that set one key to a quoted value.
func rootOverride(key, value string) string {
	return "workspace_config:\n  \"" + key + "\": \"" + value + "\"\n"
}

func TestSeedConfigRefusesWorkspaceEscape(t *testing.T) {
	host := t.TempDir()
	cases := []struct{ name, key, value string }{
		{name: "absolute system root", key: "system.root", value: host},
		{name: "relative system root", key: "system.root", value: "../.."},
		{name: "runtime traversal", key: "paths.runtime", value: "../x"},
		{name: "other paths key", key: "paths.memory", value: host},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			extra := rootOverride(tc.key, tc.value)
			scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", extra, defaultSubmitArgs()))
			var logs bytes.Buffer
			opts := sandboxOptions(t, writePack(t, basePack()), scenario, &logs)
			sb, err := PrepareSandbox(t.Context(), opts)
			if err == nil {
				t.Fatalf("PrepareSandbox accepted %s = %q at %s", tc.key, tc.value, sb.rootDir)
			}
			infra, ok := errors.AsType[*InfrastructureError](err)
			if !ok || infra.Reason != ReasonSandboxPathRejected || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("error = %v, want %s naming %s", err, ReasonSandboxPathRejected, tc.key)
			}
			assertEmptyDir(t, opts.WorkDir)
			assertEmptyDir(t, host)
		})
	}
	t.Run("other override kept", func(t *testing.T) {
		extra := "workspace_config:\n  \"quality_gate.enabled\": false\n"
		scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", extra, defaultSubmitArgs()))
		var logs bytes.Buffer
		sb, err := PrepareSandbox(t.Context(), sandboxOptions(t, writePack(t, basePack()), scenario, &logs))
		if err != nil {
			t.Fatalf("PrepareSandbox: %v", err)
		}
		config := readSeededConfig(t, sb)
		if got, isBool := tableValue(t, config, "quality_gate", "enabled").(bool); !isBool || got {
			t.Errorf("quality_gate.enabled = %#v, want false", got)
		}
		if got := tableValue(t, config, "system", "root"); got != "." {
			t.Errorf("system.root = %#v, want the cell value %q", got, ".")
		}
	})
}

func TestPrepareSandboxStopsOnCancelledContext(t *testing.T) {
	scenario := decodeTestScenario(t, scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()))
	var logs bytes.Buffer
	opts := sandboxOptions(t, writePack(t, basePack()), scenario, &logs)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	sb, err := PrepareSandbox(ctx, opts)
	if err == nil {
		t.Fatalf("PrepareSandbox staged %s under a cancelled context", sb.rootDir)
	}
	if infra, ok := errors.AsType[*InfrastructureError](err); !ok || infra.Reason != InfraInterrupted {
		t.Errorf("error = %v, want %s", err, InfraInterrupted)
	}
	assertEmptyDir(t, opts.WorkDir)
}

func recordedScenario(t *testing.T, id string) (ScenarioFile, smokeCase) {
	t.Helper()
	fixture := readReference[smokeFixture](t, "ci_smoke_cases.json")
	index := slices.IndexFunc(fixture.Cases, func(c smokeCase) bool { return c.ID == id })
	if index < 0 {
		t.Fatalf("no recorded case %s", id)
	}
	return decodeTestScenario(t, fixture.Cases[index].YAML), fixture.Cases[index]
}

func TestUnusedDeclaredPortalIsNotStaged(t *testing.T) {
	scenario, recorded := recordedScenario(t, "code-analyst-smoke")
	cell := scenario.Matrix.Cells[recorded.ActiveCells[0].Index]
	pack := writePack(t, map[string]string{
		scenario.RequestFixture: recorded.RequestFixture,
		cell.Config:             testConfigText,
		testAgentPath:           testAgentText,
	})
	var logs bytes.Buffer
	opts := sandboxOptions(t, pack, scenario, &logs)
	opts.Cell = cell
	sb, err := PrepareSandbox(t.Context(), opts)
	if err != nil {
		t.Fatalf("PrepareSandbox: %v", err)
	}
	want := []PortalStage{{Alias: "portal-exaix", Disposition: PortalDeclaredUnused}}
	if got := sb.portals; !slices.Equal(got, want) {
		t.Errorf("portals = %#v, want %#v", got, want)
	}
	if _, err := os.Stat(filepath.Join(sb.rootDir, sandboxPortalsDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a portal directory was staged: %v", err)
	}
	assertEmptyDir(t, sb.Vars()[varRepoRoot])
	record := readyRecord(t, &logs)
	if got, _ := record["portals"].([]any); !slices.Equal(got, []any{"portal-exaix:" + PortalDeclaredUnused}) {
		t.Errorf("ready record portals = %#v", record["portals"])
	}
}

// parentCheckoutRoot is the repository that holds this Go module.
func parentCheckoutRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// lookPathIn reports whether an executable named name sits in one of the PATH segments.
func lookPathIn(path, name string) bool {
	for _, dir := range filepath.SplitList(path) {
		info, err := os.Stat(filepath.Join(dir, name))
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&executableBits != 0 {
			return true
		}
	}
	return false
}

func TestStandalonePackCannotResolveParentSource(t *testing.T) {
	files := basePack()
	files[testPortalFile] = "portal fixture\n"
	portals := `[{alias: "` + testPortalAlias + `", source_path: "` + testPortalSrc + `"}]`
	args := `"create", "--portal", "` + testPortalAlias + `", "--file", "$REQUEST_FIXTURE"`
	scenario := decodeTestScenario(t, scenarioYAML(testFixture, portals, "", args))
	denoDir := t.TempDir()
	writeExecutable(t, denoDir, denoCommand)
	parent := parentCheckoutRoot(t)
	var logs bytes.Buffer
	opts := sandboxOptions(t, writePack(t, files), scenario, &logs)
	opts.BaseEnv = []string{
		"PATH=" + denoDir + string(os.PathListSeparator) + "/usr/bin",
		"EXA_ADDON_PATH=" + filepath.Join(parent, "addon"),
		"EXA_REPO_ROOT=" + parent,
	}
	sb, err := PrepareSandbox(t.Context(), opts)
	if err != nil {
		t.Fatalf("PrepareSandbox: %v", err)
	}
	env := envMap(sb.Env())
	if lookPathIn(env[envPath], denoCommand) {
		t.Errorf("deno is reachable on PATH %q", env[envPath])
	}
	for key, value := range env {
		if strings.Contains(value, parent) {
			t.Errorf("%s=%q names the parent checkout", key, value)
		}
	}
	repoRoot := sb.Vars()[varRepoRoot]
	assertEmptyDir(t, repoRoot)
	harness := ExpandVars("$REPO_ROOT/tests/scenario_framework/runner/main.ts", sb.Vars())
	if _, statErr := os.Stat(harness); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("the TypeScript harness resolves at %s: %v", harness, statErr)
	}
	for name, value := range sb.Vars() {
		if strings.Contains(value, parent) {
			t.Errorf("$%s=%q names the parent checkout", name, value)
		}
	}
	stages := sb.portals
	if len(stages) != 1 || stages[0].Disposition != PortalStaged {
		t.Fatalf("portals = %#v, want one staged portal", stages)
	}
	assertUnder(t, sb.rootDir, stages[0].Path, "portal")
	staged, err := os.ReadFile(filepath.Join(stages[0].Path, "README.md"))
	if err != nil || string(staged) != files[testPortalFile] {
		t.Errorf("staged portal file = %q, %v", staged, err)
	}
	fixture, err := os.ReadFile(sb.Vars()[varRequestFixture])
	if err != nil || string(fixture) != testFixtureText {
		t.Errorf("staged fixture = %q, %v", fixture, err)
	}
}
