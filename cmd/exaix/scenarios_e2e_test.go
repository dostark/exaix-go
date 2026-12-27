//go:build linux

package main

import (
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
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/oci"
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
