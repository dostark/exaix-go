//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const planTestBlueprint = "---\nname: Default Planner\n---\n\nYou are a planner.\n"

const fakePlanAgent = `#!/bin/sh
set -eu
dir=$(dirname "$0")
assets= staging= socket= agent= envfile= network= seccomp=
while [ "$#" -gt 3 ]; do
	case "$1" in
		--network=none) network=none ;;
		--security-opt=seccomp=*) seccomp=${1#--security-opt=seccomp=} ;;
		--userns=keep-id*) exit 9 ;;
		--env-file) shift; envfile=$1 ;;
		type=bind,source=*,target=/assets,readonly)
			assets=${1#type=bind,source=}; assets=${assets%,target=/assets,readonly} ;;
		type=bind,source=*,target=/staging)
			staging=${1#type=bind,source=}; staging=${staging%,target=/staging} ;;
		type=bind,source=*,target=/run/exaix/worker.sock)
			socket=${1#type=bind,source=}; socket=${socket%,target=/run/exaix/worker.sock} ;;
		type=bind,source=*,target=/opt/exaix/bin/exaix,readonly)
			agent=${1#type=bind,source=}; agent=${agent%,target=/opt/exaix/bin/exaix,readonly} ;;
	esac
	shift
done
[ "$#" -eq 3 ] && [ "$1" = "/opt/exaix/bin/exaix" ] && [ "$2" = agent ] && [ "$3" = plan ]
[ "$network" = none ] && [ "$agent" = "$dir/exaix" ]
[ -n "$seccomp" ] && [ -f "$seccomp" ] && [ "${seccomp##*/}" = seccomp.json ]
[ -d "$assets" ] && [ -d "$staging" ] && [ -S "$socket" ] && [ -f "$envfile" ]
token= timeout=
while IFS= read -r line; do
	case "$line" in
		EXA_ATTEMPT_TOKEN=*) [ -z "$token" ]; token=${line#*=} ;;
		EXA_ATTEMPT_COMPLETE_TIMEOUT_MS=*) [ -z "$timeout" ]; timeout=${line#*=} ;;
		*) exit 7 ;;
	esac
done < "$envfile"
[ -n "$token" ] && [ -n "$timeout" ]
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
printf '36 35 0:41 / / ro,relatime - tmpfs none ro\n' > "$fixture/mountinfo"
printf '36 35 0:42 / %s ro,relatime - tmpfs none ro\n' "$assets" >> "$fixture/mountinfo"
printf 'Inter-|   Receive\n' > "$fixture/dev"
printf ' face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop\n' >> "$fixture/dev"
printf '  lo: 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16\n' >> "$fixture/dev"
env -i EXA_FAKE_OCI_ASSETS="$assets" EXA_FAKE_OCI_SOCKET="$socket" EXA_FAKE_OCI_STAGING="$staging" \
	EXA_FAKE_OCI_MOUNTINFO="$fixture/mountinfo" EXA_FAKE_OCI_NETDEV="$fixture/dev" \
	EXA_ATTEMPT_TOKEN="$token" EXA_ATTEMPT_COMPLETE_TIMEOUT_MS="$timeout" "$agent" agent plan
`

type planDaemon struct {
	attemptDaemon
	root string
}

func startPlanDaemon(t *testing.T) planDaemon {
	t.Helper()
	return startPlanDaemonAt(t, shortTempDir(t))
}

func startPlanDaemonAt(t *testing.T, root string) planDaemon {
	t.Helper()
	return startPlanDaemonConfig(t, root, planDaemonConfig(planTestImage))
}

func planDaemonConfig(image string) string {
	return fmt.Sprintf(`[system]
root = "."
[ai]
provider = "mock"
[ai.mock]
strategy = "pattern"
[quality_gate]
enabled = false
[planning]
image = %q
`, image)
}

func startPlanDaemonConfig(t *testing.T, root, config string) planDaemon {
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
	return planDaemon{attemptDaemon: startAttemptDaemonConfig(t, binary, root, config), root: root}
}

func writePlanBlueprint(t *testing.T, root, role string) {
	t.Helper()
	agents := filepath.Join(root, "Blueprints", "Agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, role+".md"), []byte(planTestBlueprint), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Blueprints", "Skills"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// createRequest runs request create with the body and role, and with any extra flags.
func (d planDaemon) createRequest(t *testing.T, body, role string, extra ...string) requestCreateOutput {
	t.Helper()
	input := filepath.Join(d.root, "request-input.md")
	if err := os.WriteFile(input, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	args := append([]string{
		"request", "create", "--config", d.config,
		"--file", input, "--agent", role, "-o", "json",
	}, extra...)
	got := runExactl(t, d.binary, args...)
	if got.code != wantOK {
		t.Fatalf("request create = %+v", got)
	}
	var output requestCreateOutput
	if err := json.Unmarshal([]byte(got.stdout), &output); err != nil {
		t.Fatalf("request create JSON: %v (%+v)", err, got)
	}
	return output
}

func (d planDaemon) waitPlanned(t *testing.T) {
	t.Helper()
	got := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", daemon.EventRequestPlanned, "--since-rowid", "0", "--timeout", "30")
	if got.code != wantOK {
		for _, row := range readDaemonActivityRows(t, d.journal) {
			t.Logf("%s %s %s", row.TraceID, row.ActionType, row.Payload)
		}
		t.Fatalf("request.planned wait = %+v", got)
	}
}

func (d planDaemon) planView(t *testing.T, requestID string) string {
	t.Helper()
	path := filepath.Join(d.root, "Workspace", "Plans", requestID+"_plan.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRequestCreateToPlanViewMockPattern(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	defer d.stop()
	created := d.createRequest(t, "Implement the login page with tests.", leaf.DefaultAgentRole)
	d.waitPlanned(t)
	view := d.planView(t, created.RequestID)
	// The frontmatter subject is the request subject; the heading is the plan's own title.
	if created.Subject == "" {
		t.Fatalf("the receipt has no subject: %+v", created)
	}
	for _, want := range []string{
		"agent_role: " + leaf.DefaultAgentRole, "subject: " + created.Subject, "# Implementation Plan",
		"trace_id: " + created.TraceID, "## Execution Steps", "## Step 1",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("plan view missing %q:\n%s", want, view)
		}
	}
	assertStoredPlan(t, d, created.TraceID)
}

func TestSoloPlanUsesRequestedRoleAndTrace(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	defer d.stop()
	writePlanBlueprint(t, d.root, "coder")
	created := d.createRequest(t, "Implement the login page with tests.", "coder")
	d.waitPlanned(t)
	view := d.planView(t, created.RequestID)
	if !strings.Contains(view, "agent_role: coder") ||
		!strings.Contains(view, "trace_id: "+created.TraceID) {
		t.Fatalf("view role/trace mismatch:\n%s", view)
	}
	if !strings.Contains(view, "## Step 1") {
		t.Fatalf("view has no first plan step:\n%s", view)
	}
	usage := usageTrace(t, d, created.TraceID)
	if usage == 0 {
		t.Fatal("the plan trace has no acknowledged usage")
	}
}

func TestRequestPlanningUsesConfiguredImage(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	defer d.stop()
	// An image-like frontmatter field is stripped; the configured image still selects the worker.
	input := filepath.Join(d.root, "request-input.md")
	body := "---\nimage: alpine:3.21\n---\n\nImplement the login page."
	if err := os.WriteFile(input, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got := runExactl(t, d.binary, "request", "create", "--config", d.config,
		"--file", input, "--agent", leaf.DefaultAgentRole, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("request create = %+v", got)
	}
	d.waitPlanned(t)
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType != daemon.EventAttemptStarted {
			continue
		}
		var payload struct {
			ImageDigest string `json:"image_digest"`
			Task        string `json:"task"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Task == daemon.AttemptTaskPlan {
			if payload.ImageDigest != planTestImage {
				t.Fatalf("planning image = %q, want %q", payload.ImageDigest, planTestImage)
			}
			return
		}
	}
	t.Fatal("no planning attempt started")
}

func TestPlanningUnavailableWithoutConfiguredImage(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	binary := buildFakeOCIBinary(t)
	dir := filepath.Dir(binary)
	for name, data := range map[string]string{
		fakePodmanName: fakePodmanScript, "run-plan-agent": fakePlanAgent,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	root := shortTempDir(t)
	writePlanBlueprint(t, root, leaf.DefaultAgentRole)
	d := planDaemon{
		attemptDaemon: startAttemptDaemonConfig(t, binary, root,
			"[system]\nroot = \".\"\n[ai]\nprovider = \"mock\"\n[ai.mock]\nstrategy = \"pattern\"\n"+
				"[quality_gate]\nenabled = false\n"),
		root: root,
	}
	defer d.stop()
	status := runExactl(t, d.binary, "daemon", "status", "--config", d.config, "-o", "json")
	if !strings.Contains(status.stdout, `"request_planning": "unavailable"`) {
		t.Fatalf("status = %+v", status)
	}
	d.createRequest(t, "Implement the login page.", leaf.DefaultAgentRole)
	wait := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", daemon.EventRequestSkipped, "--since-rowid", "0", "--timeout", "10")
	if wait.code != wantOK {
		t.Fatalf("request.skipped wait = %+v", wait)
	}
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == daemon.EventAttemptStarted {
			t.Fatalf("an attempt started without a configured image: %s", row.Payload)
		}
	}
}

func TestPlanningRefusesUnpinnedImage(t *testing.T) {
	t.Parallel()
	binary := buildFakeOCIBinary(t)
	root := shortTempDir(t)
	writePlanBlueprint(t, root, leaf.DefaultAgentRole)
	config := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n[planning]\nimage = \"alpine:3.21\"\n")
	got := runDaemonFails(t, binary, config)
	if got.code != exitFailure || !strings.Contains(got.stderr, "daemon error: plan_image_invalid") {
		t.Fatalf("unpinned image = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(root, ".exa", "daemon.sock")); !os.IsNotExist(err) {
		t.Fatalf("a control socket exists: %v", err)
	}
}

func TestStoredPlanBytesDecodeAndMatchDigest(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	defer d.stop()
	created := d.createRequest(t, "Implement the login page with tests.", leaf.DefaultAgentRole)
	d.waitPlanned(t)
	digest := stateDigest(t, d, created.TraceID)
	stored := readPlanObject(t, d, created.TraceID, digest)
	sum := sha256.Sum256(stored)
	if hex.EncodeToString(sum[:]) != digest {
		t.Fatalf("plan digest = %s, want %s", hex.EncodeToString(sum[:]), digest)
	}
	if _, err := schemas.DecodePlan(stored, schemas.DefaultLimits()); err != nil {
		t.Fatalf("stored plan does not decode: %v", err)
	}
}

const planTestImage = "registry.example/planner@sha256:" +
	"1111111111111111111111111111111111111111111111111111111111111111"

func assertStoredPlan(t *testing.T, d planDaemon, traceID string) {
	t.Helper()
	digest := stateDigest(t, d, traceID)
	if stored := readPlanObject(t, d, traceID, digest); len(stored) == 0 {
		t.Fatal("stored plan is empty")
	}
}

func stateDigest(t *testing.T, d planDaemon, _ string) string {
	t.Helper()
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType != "factory.run.state_changed" {
			continue
		}
		var payload struct {
			State         string `json:"state"`
			ContentDigest string `json:"content_digest"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.State == string(leaf.RunStateAwaitingPlanApproval) {
			return payload.ContentDigest
		}
	}
	t.Fatal("no awaiting_plan_approval transition")
	return ""
}

func readPlanObject(t *testing.T, d planDaemon, runID, digest string) []byte {
	t.Helper()
	path := filepath.Join(d.root, ".exa", "runs", strings.ToLower(runID), "objects", digest)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func usageTrace(t *testing.T, d planDaemon, traceID string) int {
	t.Helper()
	count := 0
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID == traceID && row.ActionType == l0.CompatibleUsageRecorded {
			count++
		}
	}
	return count
}

func runDaemonFails(t *testing.T, binary, config string) result {
	t.Helper()
	var stdout, stderr strings.Builder
	cmd := exec.CommandContext(t.Context(), binary, "daemon", "--config", config)
	cmd.Env = privateTempEnv(t, nil)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := wantOK
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestPlanningSkipsUnportedGatesFromRealConfig(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPlanDaemonConfig(t, shortTempDir(t), planDaemonConfig(planTestImage)+"tools_enabled = true\n")
	defer d.stop()
	created := d.createRequest(t, "Implement the login page with tests.", leaf.DefaultAgentRole)
	d.waitPlanned(t)
	seen := map[string]bool{}
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID == created.TraceID {
			if strings.HasPrefix(row.ActionType, "request.quality") {
				t.Fatalf("disabled gate emitted %s", row.ActionType)
			}
			seen[row.ActionType] = true
		}
	}
	for _, want := range []string{
		daemon.EventRequestAnalyzed,
		daemon.EventRequestPlanned,
	} {
		if !seen[want] {
			t.Errorf("the request trace lacks %s", want)
		}
	}
}
