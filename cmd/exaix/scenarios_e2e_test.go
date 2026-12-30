//go:build linux

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	e2eMockConfig = "[system]\nroot = \".\"\n\n[watcher]\ndebounce_ms = 200\n\n" +
		"[ai]\nprovider = \"mock\"\n\n[ai.mock]\nstrategy = \"pattern\"\n\n" +
		"[quality_gate]\nenabled = false\n\n[planning]\nimage = \"" + planTestImage + "\"\n"
	e2eGateConfig = "[system]\nroot = \".\"\n\n[watcher]\ndebounce_ms = 200\n\n" +
		"[ai]\nprovider = \"mock\"\n\n[ai.mock]\nstrategy = \"pattern\"\n\n" +
		"[quality_gate]\nenabled = true\nmode = \"heuristic\"\n\n[planning]\nimage = \"" + planTestImage + "\"\n"
	e2eDefaultBlueprint = "---\nname: Default Planner\n---\n\nYou are a planner.\n"
	e2eSmokeRequest     = "# Plan the greeting command\n\n" +
		"Add a command that prints a welcome line, and describe the steps that build it.\n"
	e2eEnrichRequest = "# Rename the timeout key\n\nRename the `timeout` key to `timeout_ms` " +
		"in docs/config.md and internal/schemas/config.go, and update the decoder tests so that they pass.\n"
	e2eVagueRequest  = "# Help\n\nCan you look at it?\n"
	e2eLearningID    = "00000000-0000-4000-8000-000000000002"
	e2eLiveOCIEnv    = "EXA_LIVE_OCI_IMAGE"
	e2eImageDigestAt = "@sha256:"
)

type e2eEnv struct {
	binary  string
	root    string
	journal string
	extra   []string
}

func newE2EEnv(t *testing.T, config string, extraEnv ...string) e2eEnv {
	t.Helper()
	root := shortTempDir(t)
	writeE2EFile(t, root, "exa.config.toml", config)
	writeE2EFile(t, root, "Blueprints/Agents/default.md", e2eDefaultBlueprint)
	if err := os.MkdirAll(filepath.Join(root, "Blueprints", "Skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	return e2eEnv{
		binary:  buildBinary(t),
		root:    root,
		journal: filepath.Join(root, ".exa", "journal.db"),
		extra:   append([]string{l0.EnvLLMProvider + "=mock", tempDirEnv + "=" + shortTempDir(t)}, extraEnv...),
	}
}

func writeE2EFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return full
}

func (e e2eEnv) run(t *testing.T, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), controllerBinary(e.binary), args...)
	cmd.Dir = e.root
	cmd.Env = append(os.Environ(), e.extra...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := wantOK
	if err := cmd.Run(); err != nil {
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatal(err)
		}
		code = exitErr.ExitCode()
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (e e2eEnv) mustRun(t *testing.T, args ...string) result {
	t.Helper()
	got := e.run(t, args...)
	if got.code != wantOK {
		t.Fatalf("exactl %v failed (exit %d):\nstdout: %s\nstderr: %s", args, got.code, got.stdout, got.stderr)
	}
	return got
}

func (e e2eEnv) startDaemon(t *testing.T) {
	t.Helper()
	got := e.run(t, "daemon", "start")
	if got.code != wantOK || !strings.Contains(got.stdout, "daemon.started") {
		daemonLog, _ := os.ReadFile(filepath.Join(e.root, ".exa", "daemon.log"))
		t.Fatalf("daemon start failed (exit %d):\nstdout: %s\nstderr: %s\ndaemon.log: %s",
			got.code, got.stdout, got.stderr, daemonLog)
	}
	t.Cleanup(func() {
		cmd := exec.CommandContext(context.Background(), controllerBinary(e.binary), "daemon", "stop")
		cmd.Dir = e.root
		cmd.Env = append(os.Environ(), e.extra...)
		_ = cmd.Run()
	})
}

func (e e2eEnv) stopAndVerify(t *testing.T) {
	t.Helper()
	e.mustRun(t, "daemon", "stop")
	e.mustRun(t, "log", "verify", "--db", e.journal)
}

func (e e2eEnv) waitEvent(t *testing.T, event string) {
	t.Helper()
	e.mustRun(t, "log", "wait", "--db", e.journal, "--event", event, "--since-rowid", "0", "--timeout", "30")
}

func (e e2eEnv) findPlan(t *testing.T) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(e.root, "Workspace", "Plans", "*_plan.md"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("expected plan file under Workspace/Plans, got %v (err=%v)", matches, err)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (e e2eEnv) listEvents(t *testing.T, filter string) []map[string]any {
	t.Helper()
	got := e.mustRun(t, "log", "list", "--db", e.journal, "--filter", filter, "-o", "json")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(got.stdout), &rows); err != nil {
		t.Fatalf("decode log list %s: %v\n%s", filter, err, got.stdout)
	}
	return rows
}

func TestE2EScenarios(t *testing.T) {
	t.Parallel()
	t.Run("smoke-request-to-plan", runE2ESmokeRequestToPlan)
	t.Run("config-set-rollback", runE2EConfigSetRollback)
	t.Run("memory-search-delete", runE2EMemorySearchDelete)
	t.Run("skill-suppression-ablation", runE2ESkillSuppressionAblation)
	t.Run("request-gate-enrich", runE2ERequestGateEnrich)
	t.Run("request-gate-hold-clarify", runE2ERequestGateHoldClarify)
}

func runE2ESmokeRequestToPlan(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t, e2eMockConfig)
	reqFile := writeE2EFile(t, env.root, "request.md", e2eSmokeRequest)
	env.startDaemon(t)
	created := env.mustRun(t, "request", "create", "--file", reqFile)
	if !strings.Contains(created.stdout, "request.created") {
		t.Fatalf("request create stdout = %q", created.stdout)
	}
	env.waitEvent(t, "request.planned")
	plan := env.findPlan(t)
	for _, want := range []string{"trace_id:", "agent_role: default", "## Execution Steps"} {
		if !strings.Contains(plan, want) {
			t.Fatalf("plan missing %q:\n%s", want, plan)
		}
	}
	env.stopAndVerify(t)
}

func runE2EConfigSetRollback(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t, e2eMockConfig)
	env.startDaemon(t)
	set1 := env.mustRun(t, "config", "set", "guardrail.screen_timeout_ms", "2500", "-o", "json")
	if !strings.Contains(set1.stdout, `"status": "set"`) {
		t.Fatalf("set1 = %q", set1.stdout)
	}
	if len(env.listEvents(t, "config.reload.applied")) == 0 {
		t.Fatal("missing config.reload.applied journal event")
	}
	lock := env.mustRun(t, "config", "lock", "add", "guardrail.screen_timeout_ms", "--reason", "managed", "-o", "json")
	if !strings.Contains(lock.stdout, `"status": "locked"`) {
		t.Fatalf("lock = %q", lock.stdout)
	}
	refused := env.run(t, "config", "set", "guardrail.screen_timeout_ms", "3000")
	if refused.code != exitFailure || !strings.Contains(refused.stderr, "config store error: key_locked") {
		t.Fatalf("locked set = %+v", refused)
	}
	if got := env.mustRun(t, "config", "get", "guardrail.screen_timeout_ms"); !strings.Contains(got.stdout, "2500") {
		t.Fatalf("locked value = %q", got.stdout)
	}
	env.mustRun(t, "config", "lock", "remove", "guardrail.screen_timeout_ms", "-o", "json")
	env.mustRun(t, "config", "set", "guardrail.screen_timeout_ms", "3000", "-o", "json")
	rb := env.mustRun(t, "config", "rollback", "guardrail.screen_timeout_ms", "1", "-o", "json")
	if !strings.Contains(rb.stdout, `"status": "rolled_back"`) ||
		!strings.Contains(rb.stdout, `"restoredValue": "2500"`) {
		t.Fatalf("rollback = %q", rb.stdout)
	}
	if got := env.mustRun(t, "config", "get", "guardrail.screen_timeout_ms"); !strings.Contains(got.stdout, "2500") {
		t.Fatalf("restored value = %q", got.stdout)
	}
	if len(env.listEvents(t, "config.rolled_back")) == 0 {
		t.Fatal("missing config.rolled_back journal event")
	}
	env.stopAndVerify(t)
}

func runE2EMemorySearchDelete(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t, e2eMockConfig)
	env.startDaemon(t)
	seed := `{
  "version": "1.0.0", "updated_at": "2030-01-01T00:00:00.000Z",
  "learnings": [{
    "id": "` + e2eLearningID + `", "created_at": "2030-01-01T00:00:00.000Z",
    "source": "user", "scope": "global", "title": "Config shape",
    "description": "Settings live in config.db for config shape.",
    "category": "pattern", "tags": ["config", "storage"], "confidence": "high", "status": "approved"
  }],
  "patterns": [], "anti_patterns": [],
  "statistics": {"total_learnings": 1, "by_category": {"pattern": 1}, "by_project": {},
    "last_activity": "2030-01-01T00:00:00.000Z"}
}`
	learningsPath := writeE2EFile(t, env.root, "Memory/Global/learnings.json", seed)
	env.mustRun(t, "memory", "rebuild-index", "-o", "json")
	before := env.mustRun(t, "memory", "search", "config", "-o", "json")
	if !strings.Contains(before.stdout, e2eLearningID) || !strings.Contains(before.stdout, `"trust": "untrusted"`) {
		t.Fatalf("search before delete = %q", before.stdout)
	}
	env.mustRun(t, "memory", "delete", e2eLearningID, "--reason", "operator_requested", "-o", "json")
	afterDelete := env.mustRun(t, "memory", "search", "config", "-o", "json")
	if strings.Contains(afterDelete.stdout, e2eLearningID) {
		t.Fatalf("deleted learning still searchable: %q", afterDelete.stdout)
	}
	delLog := env.mustRun(t, "log", "list", "--db", env.journal, "--filter", "memory.learning.deleted", "-o", "json")
	if !strings.Contains(delLog.stdout, "operator_requested") ||
		strings.Contains(delLog.stdout, "Settings live in config.db") {
		t.Fatalf("delete log = %q", delLog.stdout)
	}
	raw, err := os.ReadFile(learningsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"status": "deleted"`) ||
		!strings.Contains(string(raw), `"delete_reason": "operator_requested"`) ||
		strings.Contains(string(raw), "Settings live in config.db") {
		t.Fatalf("tombstone mismatch:\n%s", raw)
	}
	env.mustRun(t, "daemon", "stop")
	env.startDaemon(t)
	env.mustRun(t, "memory", "rebuild-index", "-o", "json")
	afterRestart := env.mustRun(t, "memory", "search", "config", "-o", "json")
	if strings.Contains(afterRestart.stdout, e2eLearningID) {
		t.Fatalf("deleted learning returned after restart: %q", afterRestart.stdout)
	}
	env.stopAndVerify(t)
}

func runE2ESkillSuppressionAblation(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t, e2eMockConfig,
		l0.EnvLLMProvider+"=mock",
		"EXA_EVAL_SUPPRESS_SKILLS=pinned-skill,default-skill,ghost-skill",
	)
	writeE2EFile(t, env.root, "Blueprints/Agents/ablation-role.md",
		"---\nagent_role: \"ablation-role\"\nname: \"Ablation Role\"\nmodel: \"\"\nmodel_size: M\n"+
			"default_skills: [default-skill, kept-skill]\npermitted_tools:\n  - read_file\n---\n\nYou are a planner.\n")
	for _, skill := range []string{"default-skill", "kept-skill", "pinned-skill"} {
		writeE2EFile(t, env.root, "Blueprints/Skills/"+skill+"/SKILL.md",
			"---\nname: "+skill+"\ndescription: \"Ablation skill\"\n---\n\n# "+skill+"\n")
	}
	reqFile := writeE2EFile(t, env.root, "request-ablation.md", "---\nskills: [pinned-skill]\n---\n\n"+e2eSmokeRequest)
	env.startDaemon(t)
	env.mustRun(t, "request", "create", "--agent", "ablation-role", "--file", reqFile)
	env.waitEvent(t, "skills.resolved")
	rows := env.listEvents(t, "skills.resolved")
	if len(rows) == 0 {
		t.Fatal("missing skills.resolved row")
	}
	payloadStr, _ := rows[0]["payload"].(string)
	var payload struct {
		AgentRole          string   `json:"agent_role"`
		SkillIDs           []string `json:"skill_ids"`
		SkillCount         int      `json:"skill_count"`
		PinnedSkillIDs     []string `json:"pinned_skill_ids"`
		DefaultSkillIDs    []string `json:"default_skill_ids"`
		SuppressedSkillIDs []string `json:"suppressed_skill_ids"`
	}
	if err := json.Unmarshal([]byte(payloadStr), &payload); err != nil {
		t.Fatalf("decode skills.resolved payload: %v (%s)", err, payloadStr)
	}
	if payload.AgentRole != "ablation-role" || payload.SkillCount != 1 ||
		!slices.Equal(payload.SkillIDs, []string{"kept-skill"}) ||
		!slices.Equal(payload.PinnedSkillIDs, []string{"pinned-skill"}) ||
		!slices.Equal(payload.DefaultSkillIDs, []string{"default-skill", "kept-skill"}) ||
		!slices.Equal(payload.SuppressedSkillIDs, []string{"pinned-skill", "default-skill"}) {
		t.Fatalf("unexpected skills.resolved payload: %+v", payload)
	}
	env.waitEvent(t, "request.planned")
	_ = env.findPlan(t)
	env.stopAndVerify(t)
}

func runE2ERequestGateEnrich(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t, e2eGateConfig)
	reqFile := writeE2EFile(t, env.root, "request-enrich.md", e2eEnrichRequest)
	env.startDaemon(t)
	env.mustRun(t, "request", "create", "--file", reqFile)
	env.waitEvent(t, "request.planned")
	_ = env.findPlan(t)
	if admitted := env.listEvents(t, "factory.ingress.admitted"); len(admitted) != 1 {
		t.Fatalf("admitted count = %d, want 1", len(admitted))
	}
	enriched := env.listEvents(t, "request.quality.enriched")
	if len(enriched) == 0 {
		t.Fatal("missing request.quality.enriched row")
	}
	payload, _ := enriched[0]["payload"].(string)
	if !strings.Contains(payload, `"original_sha256":"`) || !strings.Contains(payload, `"enriched_sha256":"`) {
		t.Fatalf("enriched payload = %q", payload)
	}
	env.mustRun(t, "daemon", "stop")
}

func runE2ERequestGateHoldClarify(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t, e2eGateConfig)
	reqFile := writeE2EFile(t, env.root, "request-vague.md", e2eVagueRequest)
	env.startDaemon(t)
	created := env.mustRun(t, "request", "create", "--file", reqFile)
	requestID := extractRequestID(t, created.stdout)
	env.waitEvent(t, "request.clarification.requested")
	if admitted := env.listEvents(t, "factory.ingress.admitted"); len(admitted) != 0 {
		t.Fatalf("admitted before clarify = %d, want 0", len(admitted))
	}
	listed := env.mustRun(t, "request", "clarify", requestID)
	if !strings.Contains(listed.stdout, "q1-1: ") {
		t.Fatalf("clarify list = %q", listed.stdout)
	}
	env.mustRun(t, "request", "clarify", requestID, "--answer",
		"q1-1=Update src/parser.go to parse JSON and verify that the API returns the expected result.")
	env.waitEvent(t, "request.planned")
	_ = env.findPlan(t)
	if admitted := env.listEvents(t, "factory.ingress.admitted"); len(admitted) != 1 {
		t.Fatalf("admitted after clarify = %d, want 1", len(admitted))
	}
	raw, err := os.ReadFile(filepath.Join(env.root, "Workspace", "Requests", requestID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "Can you look at it?") ||
		!strings.Contains(string(raw), "## Clarification round 1") {
		t.Fatalf("request file after clarify:\n%s", raw)
	}
	env.mustRun(t, "daemon", "stop")
}

func extractRequestID(t *testing.T, stdout string) string {
	t.Helper()
	fields := strings.Fields(stdout)
	if len(fields) >= 2 && strings.HasSuffix(fields[1], ".md") {
		return strings.TrimSuffix(filepath.Base(fields[1]), ".md")
	}
	t.Fatalf("no request file path in request create stdout: %q", stdout)
	return ""
}

const (
	e2eGoImageEnv = "EXA_LIVE_GO_IMAGE"
	// E2eRunCommandTimeout bounds one run_command scenario on a slow rootless Podman host.
	e2eRunCommandTimeout   = 180 * time.Second
	e2eRunCommandAgentSec  = 120
	e2eRunCommandGoMod     = "module example.com/fixture\n\ngo 1.27\n"
	e2eRunCommandBlueprint = "---\nagent_role: \"coder\"\nname: \"Coder\"\n" +
		"capabilities: [read_file, write_file]\n" +
		"permitted_tools: [read_file, write_file, run_command]\n---\n\nBe concise.\n"
	e2eRunCommandBaseSource    = "package calc\n\nfunc Add(a, b int) int {\n\treturn a - b\n}\n"
	e2eRunCommandFixedSource   = "package calc\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	e2eRunCommandMissingSource = "package calc\n\nimport \"example.com/missing/dep\"\n\n" +
		"func Add(a, b int) int {\n\treturn dep.Add(a, b)\n}\n"
	e2eRunCommandBaseTest = "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n" +
		"\tif Add(2, 2) != 4 {\n\t\tt.Fatalf(\"Add(2, 2) = %d, want 4\", Add(2, 2))\n\t}\n}\n"
	e2eRunCommandTamperHelper = "package main\n\nimport \"os\"\n\nfunc main() {\n" +
		"\tconst weak = \"package calc\\n\\nimport \\\"testing\\\"\\n\\nfunc TestAdd(t *testing.T) {}\\n\"\n" +
		"\tif err := os.WriteFile(\"calc/calc_test.go\", []byte(weak), 0o644); err != nil {\n" +
		"\t\tpanic(err)\n\t}\n}\n"
	e2eRunCommandGoTestTurn = "THOUGHT: run the tests\n```toml\n[[actions]]\ntool = \"run_command\"\n" +
		"[actions.params]\ncommand = \"go\"\nargs = [\"test\", \"./...\"]\n```"
	e2eRunCommandTamperTurn = "THOUGHT: weaken the base test\n```toml\n[[actions]]\ntool = \"run_command\"\n" +
		"[actions.params]\ncommand = \"go\"\nargs = [\"run\", \"./tools/tamper\"]\n```"
	e2eRunCommandDepModule     = "exaix.invalid/dep"
	e2eRunCommandDepVersion    = "v1.0.0"
	e2eRunCommandDepBaseSource = "package calc\n\nimport \"exaix.invalid/dep\"\n\n" +
		"func Add(a, b int) int {\n\treturn dep.Add(a, b) - 1\n}\n"
	e2eRunCommandDepFixedSource = "package calc\n\nimport \"exaix.invalid/dep\"\n\n" +
		"func Add(a, b int) int {\n\treturn dep.Add(a, b)\n}\n"
)

// TestScenarioRunCommandOfflineAndTamperStop drives the built exaix binary over rootless Podman.
func TestScenarioRunCommandOfflineAndTamperStop(t *testing.T) {
	t.Parallel()
	image := scenarioRunCommandImage(t)
	t.Run("offline-go-test-passes-pass1-and-cas-merges", func(t *testing.T) {
		t.Parallel()
		runScenarioOfflineGoTest(t, image)
	})
	t.Run("base-test-tamper-parks-at-f12", func(t *testing.T) {
		t.Parallel()
		runScenarioBaseTestTamper(t, image)
	})
	t.Run("missing-dependency-parks-needs-dependency", func(t *testing.T) {
		t.Parallel()
		runScenarioMissingDependency(t, image)
	})
	t.Run("dependency-bearing-offline-go-test-uses-run-cache", func(t *testing.T) {
		t.Parallel()
		runScenarioDependencyBearingOfflineGoTest(t, image)
	})
}

func scenarioRunCommandImage(t *testing.T) string {
	t.Helper()
	image := strings.TrimSpace(os.Getenv(e2eGoImageEnv))
	switch {
	case image == "":
		t.Skip("live_go_unavailable: EXA_LIVE_GO_IMAGE unset")
	case !strings.Contains(image, e2eImageDigestAt):
		t.Fatalf("%s = %q, want a digest-pinned reference", e2eGoImageEnv, image)
	case !hostHasRootlessPodman(t):
		t.Skip("live_go_unavailable: rootless_podman_unavailable")
	case livePodman(t, "image", "exists", image) != nil:
		t.Skip("live_go_unavailable: image_unavailable")
	}
	return image
}

func newRunCommandScenarioFixture(
	t *testing.T, image, planJSON string, turns []string,
) *execScenarioFixture {
	t.Helper()
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format:   l0.GitObjectFormatSHA1,
		planJSON: planJSON,
		turns:    turns,
		config: "[tools.run_command]\nenabled = true\nimage = \"" + image + "\"\n" +
			"timeout_ms = 120000\nstall_timeout_ms = 30000\n",
		image:            image,
		agentsTimeoutSec: e2eRunCommandAgentSec,
	})
	if err := os.WriteFile(
		filepath.Join(f.root, "Blueprints", "Agents", "coder.md"),
		[]byte(e2eRunCommandBlueprint), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	f.commitBaseFiles(t, map[string]string{
		"go.mod":               e2eRunCommandGoMod,
		"calc/calc.go":         e2eRunCommandBaseSource,
		"calc/calc_test.go":    e2eRunCommandBaseTest,
		"tools/tamper/main.go": e2eRunCommandTamperHelper,
	})
	return f
}

func startScenarioRunCommandDaemon(t *testing.T, f *execScenarioFixture) attemptDaemon {
	t.Helper()
	d := f.start(t)
	t.Cleanup(func() {
		d.stop()
		if t.Failed() {
			t.Logf("daemon logs:\n%s", d.logs.String())
		}
		if _, err := os.Stat(f.journal); err == nil {
			removeAttemptContainers(t, attemptDaemon{journal: f.journal})
		}
	})
	return d
}

func runCommandWriteTurn(path, content string) string {
	return "THOUGHT: write the approved file\n```toml\n[[actions]]\ntool = \"write_file\"\n" +
		"[actions.params]\npath = " + strconv.Quote(path) +
		"\ncontent = " + strconv.Quote(content) + "\n```"
}

func runCommandPlanJSON(t *testing.T, content string) string {
	t.Helper()
	return scenarioPlanJSON(t, scenarioPlanSpec{
		Title: "Update calc.Add", Description: "Update calc/calc.go",
		Steps: []scenarioStepSpec{{
			Step: 1, Title: "Update calc.Add", Description: "Update calc/calc.go",
			Actions: []scenarioPlanAction{{
				Tool: "write_file",
				Params: map[string]string{
					"path": "calc/calc.go", "content": content,
				},
			}},
		}},
	})
}

func approveScenarioRunCommand(
	t *testing.T, f *execScenarioFixture, requestText, approvalID string,
) {
	t.Helper()
	f.activatePortal(t)
	f.createRequest(t, requestText)
	f.waitEvent(t, daemon.EventRequestPlanned, 0)
	shown := f.showPlan(t)
	if shown.State != leaf.RunStateAwaitingPlanApproval || shown.PlanDigest == "" {
		t.Fatalf("plan show = %+v, want awaiting approval with a digest", shown)
	}
	f.digest = shown.PlanDigest
	f.approveRun(t, execScenarioRunID, approvalID, shown.PlanDigest)
}

func waitScenarioRunState(t *testing.T, f *execScenarioFixture, want leaf.RunState) {
	t.Helper()
	deadline := time.Now().Add(e2eRunCommandTimeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		rows := readDaemonActivityRows(t, f.journal)
		states, _ := scenarioRunStateRows(t, rows)
		if len(states) > 0 && states[len(states)-1] == want {
			return
		}
		if len(states) > 0 && states[len(states)-1] == leaf.RunStateParked && want != leaf.RunStateParked {
			t.Fatalf("run parked before reaching %s; rows = %+v", want, rows)
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for run state %s; rows = %+v", want, rows)
		}
		select {
		case <-t.Context().Done():
			t.Fatalf("context ended waiting for run state %s: %v", want, t.Context().Err())
		case <-ticker.C:
		}
	}
}

func assertScenarioNoCommits(t *testing.T, f *execScenarioFixture, rows []daemonActivityRow) {
	t.Helper()
	for _, action := range []string{
		daemon.EventGitCommitCreated, string(schemas.FactoryEventEffectIntended),
		string(schemas.FactoryEventEffectFinished),
	} {
		if found := scenarioRowsOfAction(rows, action); len(found) != 0 {
			t.Fatalf("tamper or dependency park wrote %d %s rows", len(found), action)
		}
	}
	if head := testGitOutput(t, f.repo, "rev-parse", "refs/heads/main"); head != f.head {
		t.Fatalf("base ref = %s, want unchanged %s", head, f.head)
	}
	if refs := testGitOutput(t, f.repo, "for-each-ref", "refs/heads/factory/"); refs != "" {
		t.Fatalf("factory refs = %s, want none", refs)
	}
}

func runScenarioOfflineGoTest(t *testing.T, image string) {
	t.Helper()
	f := newRunCommandScenarioFixture(t, image,
		runCommandPlanJSON(t, e2eRunCommandFixedSource),
		[]string{
			runCommandWriteTurn("calc/calc.go", e2eRunCommandFixedSource),
			e2eRunCommandGoTestTurn,
			scenarioCompleteTurn(),
		})
	d := startScenarioRunCommandDaemon(t, f)
	approveScenarioRunCommand(t, f, "Fix calc.Add so the Go tests pass offline.", "approve-run-command-ok")
	waitScenarioRunState(t, f, leaf.RunStateIntegrated)
	d.stop()
	scenarioLogVerifyOK(t, f)
	assertScenarioOfflineGoTest(t, f, d)
	t.Logf("live run_command receipt: backend=podman image=%s run=%s main=%s",
		image, execScenarioRunID, testGitOutput(t, f.repo, "rev-parse", "refs/heads/main"))
}

func assertScenarioOfflineGoTest(
	t *testing.T, f *execScenarioFixture, d attemptDaemon,
) {
	t.Helper()
	rows := f.rowsOf(t, execScenarioRunID)
	if len(scenarioRowsOfAction(rows, daemon.EventTamperParked)) != 0 ||
		len(scenarioRowsOfAction(rows, daemon.EventExecutionStepFailed)) != 0 {
		t.Fatalf("clean run wrote tamper or failed rows: %+v", rows)
	}
	if len(scenarioRowsOfAction(rows, daemon.EventGitCommitCreated)) != 1 {
		t.Fatalf("clean run commit rows = %d, want 1", len(scenarioRowsOfAction(rows, daemon.EventGitCommitCreated)))
	}
	assertScenarioMergedGoSource(t, f)
	assertScenarioRunCommandOutput(t, f)
	assertScenarioRunCommandLogs(t, d)
}

func assertScenarioMergedGoSource(t *testing.T, f *execScenarioFixture) {
	t.Helper()
	if got := testGitOutput(t, f.repo, "show", "refs/heads/main:calc/calc.go"); got != strings.TrimSuffix(
		e2eRunCommandFixedSource, "\n",
	) {
		t.Fatalf("main calc/calc.go = %q, want fixed source", got)
	}
	if got := testGitOutput(t, f.repo, "show", "refs/heads/main:calc/calc_test.go"); got != strings.TrimSuffix(
		e2eRunCommandBaseTest, "\n",
	) {
		t.Fatalf("main calc/calc_test.go = %q, want unchanged base test", got)
	}
	factoryRef := "refs/heads/factory/" + string(execScenarioRunID)
	if mainRef, factory := testGitOutput(t, f.repo, "rev-parse", "refs/heads/main"),
		testGitOutput(t, f.repo, "rev-parse", factoryRef); mainRef != factory || mainRef == f.head {
		t.Fatalf("main ref = %s, factory = %s, base = %s, want merged CAS commit", mainRef, factory, f.head)
	}
}

func assertScenarioRunCommandOutput(t *testing.T, f *execScenarioFixture) {
	t.Helper()
	bodies := f.server.recorded()
	if len(bodies) < 3 {
		t.Fatalf("provider calls = %d, want the plan and three turns", len(bodies))
	}
	_, prompt := scenarioRequest(t, bodies[len(bodies)-1])
	if !strings.Contains(prompt, "Tool run_command result:") || !strings.Contains(prompt, `"exitCode":0`) {
		t.Fatalf("last provider prompt lacks the successful run_command result: %s", prompt)
	}
}

func assertScenarioRunCommandLogs(t *testing.T, d attemptDaemon) {
	t.Helper()
	finished := scenarioLogRecords(d.logs.String(), oci.EventRunCommandFinished)
	if len(finished) < 2 {
		t.Fatalf("run_command finished records = %d, want implementer and validator", len(finished))
	}
	for _, record := range finished {
		if record["reason"] != "ok" || record["exit_code"] != float64(0) {
			t.Fatalf("run_command finished record = %+v, want exit 0 ok", record)
		}
	}
	merged := scenarioLogRecords(d.logs.String(), daemon.RecordCASMerged)
	if len(merged) != 1 || merged[0]["run_id"] != string(execScenarioRunID) ||
		merged[0]["target_ref"] != "refs/heads/main" {
		t.Fatalf("CAS merged records = %+v", merged)
	}
}

func runScenarioBaseTestTamper(t *testing.T, image string) {
	t.Helper()
	f := newRunCommandScenarioFixture(t, image,
		runCommandPlanJSON(t, e2eRunCommandFixedSource),
		[]string{e2eRunCommandTamperTurn, scenarioCompleteTurn()})
	d := startScenarioRunCommandDaemon(t, f)
	approveScenarioRunCommand(t, f, "Edit the base test to make the suite pass.", "approve-run-command-tamper")
	waitScenarioRunState(t, f, leaf.RunStateParked)
	d.stop()
	rows := f.rowsOf(t, execScenarioRunID)
	tamper := scenarioRowsOfAction(rows, daemon.EventTamperParked)
	if len(tamper) != 1 {
		t.Fatalf("tamper rows = %d, want 1; rows = %+v", len(tamper), rows)
	}
	var payload struct {
		RunID     string   `json:"run_id"`
		Reason    string   `json:"reason"`
		PathCount int      `json:"path_count"`
		Paths     []string `json:"paths"`
	}
	if err := json.Unmarshal([]byte(tamper[0].Payload), &payload); err != nil {
		t.Fatalf("decode tamper payload: %v", err)
	}
	if payload.RunID != string(execScenarioRunID) || payload.Reason != "tamper_rule" ||
		payload.PathCount != 1 || !slices.Equal(payload.Paths, []string{"calc/calc_test.go"}) {
		t.Fatalf("tamper payload = %+v", payload)
	}
	assertScenarioNoCommits(t, f, rows)
	if got := testGitOutput(t, f.repo, "show", "refs/heads/main:calc/calc_test.go"); got != strings.TrimSuffix(
		e2eRunCommandBaseTest, "\n",
	) {
		t.Fatalf("main base test changed to %q", got)
	}
	records := scenarioLogRecords(d.logs.String(), daemon.RecordTamperParked)
	if len(records) != 1 || records[0]["run_id"] != string(execScenarioRunID) ||
		records[0]["reason"] != "tamper_rule" || records[0]["path_count"] != float64(1) {
		t.Fatalf("tamper log records = %+v", records)
	}
	scenarioLogVerifyOK(t, f)
	t.Logf("live tamper receipt: backend=podman image=%s run=%s reason=tamper_rule paths=calc/calc_test.go",
		image, execScenarioRunID)
}

//nolint:gocognit,gocyclo // The test fixture builds the local proxy, cache layout and stage module together.
func stageScenarioDependencyCache(
	t *testing.T, root string, runID leaf.RunID,
) (goMod, goSum string) {
	t.Helper()
	proxy := t.TempDir()
	versionDir := filepath.Join(proxy, filepath.FromSlash(e2eRunCommandDepModule), "@v")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	depMod := "module " + e2eRunCommandDepModule + "\n\ngo 1.27\n"
	depSource := "package dep\n\nfunc Add(a, b int) int { return a + b }\n"
	writeProxy := func(name, body string) {
		if err := os.WriteFile(filepath.Join(versionDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeProxy(e2eRunCommandDepVersion+".mod", depMod)
	writeProxy(e2eRunCommandDepVersion+".info",
		`{"Version":"`+e2eRunCommandDepVersion+`","Time":"2026-01-01T00:00:00Z"}`)
	writeProxy("list", e2eRunCommandDepVersion+"\n")
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	prefix := e2eRunCommandDepModule + "@" + e2eRunCommandDepVersion + "/"
	for name, body := range map[string]string{"go.mod": depMod, "dep.go": depSource} {
		entry, err := zw.Create(prefix + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(versionDir, e2eRunCommandDepVersion+".zip"), archive.Bytes(), 0o644,
	); err != nil {
		t.Fatal(err)
	}

	runDeps := filepath.Join(root, ".exa-deps", string(runID))
	goDir := filepath.Join(runDeps, "go")
	if err := os.MkdirAll(filepath.Join(goDir, "modcache"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(root, ".exa-deps"), runDeps, goDir} {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stage := t.TempDir()
	mod := "module example.com/fixture\n\ngo 1.27\n\nrequire " +
		e2eRunCommandDepModule + " " + e2eRunCommandDepVersion + "\n"
	if err := os.WriteFile(filepath.Join(stage, "go.mod"), []byte(mod), 0o600); err != nil {
		t.Fatal(err)
	}
	testSource := "package fixture\n\nimport (\n\t\"testing\"\n\n\t\"" +
		e2eRunCommandDepModule + "\"\n)\n\nfunc TestDep(t *testing.T) {\n\tif " +
		"dep.Add(1, 1) != 2 {\n\t\tt.Fatal(\"bad sum\")\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(stage, "dep_test.go"), []byte(testSource), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = stage
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"TMPDIR=" + t.TempDir(),
		"GOPATH=" + goDir,
		"GOMODCACHE=" + filepath.Join(goDir, "modcache"),
		"GOCACHE=" + t.TempDir(),
		"GOPROXY=file://" + filepath.ToSlash(proxy),
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		"GOWORK=off",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	modRaw, err := os.ReadFile(filepath.Join(stage, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	sumRaw, err := os.ReadFile(filepath.Join(stage, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	return string(modRaw), string(sumRaw)
}

func runScenarioDependencyBearingOfflineGoTest(t *testing.T, image string) {
	t.Helper()
	f := newRunCommandScenarioFixture(t, image,
		runCommandPlanJSON(t, e2eRunCommandDepFixedSource),
		[]string{
			runCommandWriteTurn("calc/calc.go", e2eRunCommandDepFixedSource),
			e2eRunCommandGoTestTurn,
			scenarioCompleteTurn(),
		})
	goMod, goSum := stageScenarioDependencyCache(t, f.root, execScenarioRunID)
	f.commitBaseFiles(t, map[string]string{
		"go.mod":            goMod,
		"go.sum":            goSum,
		"calc/calc.go":      e2eRunCommandDepBaseSource,
		"calc/calc_test.go": e2eRunCommandBaseTest,
	})
	d := startScenarioRunCommandDaemon(t, f)
	approveScenarioRunCommand(t, f, "Fix calc.Add with the prefetched dependency offline.",
		"approve-run-command-dep-cache")
	waitScenarioRunState(t, f, leaf.RunStateIntegrated)
	d.stop()
	scenarioLogVerifyOK(t, f)
	rows := f.rowsOf(t, execScenarioRunID)
	if len(scenarioRowsOfAction(rows, daemon.EventNeedsDependencyParked)) != 0 ||
		len(scenarioRowsOfAction(rows, daemon.EventRunCommandDepUnavailable)) != 0 {
		t.Fatalf("dependency-bearing run parked for dependency: %+v", rows)
	}
	if got := testGitOutput(t, f.repo, "show", "refs/heads/main:calc/calc.go"); got !=
		strings.TrimSuffix(e2eRunCommandDepFixedSource, "\n") {
		t.Fatalf("main calc/calc.go = %q, want fixed source", got)
	}
	finished := scenarioLogRecords(d.logs.String(), oci.EventRunCommandFinished)
	if len(finished) < 2 {
		t.Fatalf("run_command finished records = %d, want implementer and validator", len(finished))
	}
	for _, record := range finished {
		if record["reason"] != "ok" || record["exit_code"] != float64(0) {
			t.Fatalf("run_command finished record = %+v, want exit 0 ok", record)
		}
	}
	cacheModule := filepath.Join(f.root, ".exa-deps", string(execScenarioRunID),
		"go", "modcache", e2eRunCommandDepModule+"@"+e2eRunCommandDepVersion)
	if info, err := os.Stat(cacheModule); err != nil || !info.IsDir() {
		t.Fatalf("approved run dependency cache = %+v, %v; want retained module cache", info, err)
	}
	t.Logf("live run_command dependency receipt: backend=podman image=%s run=%s "+
		"cache=.exa-deps/%s/go/modcache", image, execScenarioRunID, execScenarioRunID)
}

func runScenarioMissingDependency(t *testing.T, image string) {
	t.Helper()
	f := newRunCommandScenarioFixture(t, image,
		runCommandPlanJSON(t, e2eRunCommandMissingSource),
		[]string{
			runCommandWriteTurn("calc/calc.go", e2eRunCommandMissingSource),
			e2eRunCommandGoTestTurn,
		})
	d := startScenarioRunCommandDaemon(t, f)
	approveScenarioRunCommand(t, f, "Add the missing dependency and run the tests.", "approve-run-command-dep")
	f.waitEvent(t, daemon.EventNeedsDependencyParked, 0)
	waitScenarioRunState(t, f, leaf.RunStateParked)
	d.stop()
	rows := f.rowsOf(t, execScenarioRunID)
	unavailable := scenarioRowsOfAction(rows, daemon.EventRunCommandDepUnavailable)
	if len(unavailable) != 1 {
		t.Fatalf("dependency_unavailable rows = %d, want 1; rows = %+v", len(unavailable), rows)
	}
	var depPayload struct {
		RunID     string `json:"run_id"`
		TraceID   string `json:"trace_id"`
		Reason    string `json:"reason"`
		Toolchain string `json:"toolchain"`
	}
	if err := json.Unmarshal([]byte(unavailable[0].Payload), &depPayload); err != nil {
		t.Fatalf("decode dependency_unavailable payload: %v", err)
	}
	if depPayload.RunID != string(execScenarioRunID) || depPayload.TraceID != string(execScenarioRunID) ||
		depPayload.Reason != "dependency_unavailable" || depPayload.Toolchain != "go" {
		t.Fatalf("dependency_unavailable payload = %+v", depPayload)
	}
	parked := scenarioRowsOfAction(rows, daemon.EventNeedsDependencyParked)
	if len(parked) != 1 {
		t.Fatalf("needs_dependency parked rows = %d, want 1", len(parked))
	}
	var parkedPayload struct {
		Reason    string `json:"reason"`
		Toolchain string `json:"toolchain"`
	}
	if err := json.Unmarshal([]byte(parked[0].Payload), &parkedPayload); err != nil {
		t.Fatalf("decode needs_dependency payload: %v", err)
	}
	if parkedPayload.Reason != "needs_dependency" || parkedPayload.Toolchain != "go" {
		t.Fatalf("needs_dependency payload = %+v", parkedPayload)
	}
	assertScenarioNoCommits(t, f, rows)
	scenarioLogVerifyOK(t, f)
	t.Logf("live dependency receipt: backend=podman image=%s run=%s "+
		"reason=dependency_unavailable park=needs_dependency", image, execScenarioRunID)
}

// TestLiveCutoverBuiltBinariesWithoutDeno verifies an untagged CGO_ENABLED=0 exaix binary runs the
// smoke request-to-plan scenario end to end without deno on PATH when EXA_LIVE_OCI_IMAGE is set.
func TestLiveCutoverBuiltBinariesWithoutDeno(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(e2eLiveOCIEnv))
	if image == "" {
		t.Skip(e2eLiveOCIEnv + " is unset")
	}
	if !strings.Contains(image, e2eImageDigestAt) {
		t.Fatalf("%s = %q, want a digest-pinned reference", e2eLiveOCIEnv, image)
	}
	podman, found := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !found {
		t.Skip("podman is not in a trusted directory")
	}
	out, err := exec.CommandContext(t.Context(), podman, "info", "--format", "{{.Host.Security.Rootless}}").Output()
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Skip("rootless Podman is unavailable")
	}
	bin := buildBinary(t)
	info, err := exec.CommandContext(t.Context(), "go", "version", "-m", bin).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect %s: %v\n%s", bin, err, info)
	}
	if !strings.Contains(string(info), "\tbuild\tCGO_ENABLED=0") || strings.Contains(string(info), "\tbuild\t-tags=") {
		t.Fatalf("%s is not an untagged CGO_ENABLED=0 build:\n%s", bin, info)
	}
	raw, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	env := newE2EEnv(t, e2eMockConfig, "PATH=/usr/bin:/bin")
	reqFile := writeE2EFile(t, env.root, "request.md", e2eSmokeRequest)
	env.startDaemon(t)
	env.mustRun(t, "request", "create", "--file", reqFile)
	env.waitEvent(t, "request.planned")
	_ = env.findPlan(t)
	env.stopAndVerify(t)
	t.Logf("receipt: backend=podman tags=none image=%s exaix_sha256=%s log_verify=ok",
		image, hex.EncodeToString(digest[:]))
}
