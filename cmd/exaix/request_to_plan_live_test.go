//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/schemas"
)

const livePlanRequestText = "Implement the live login page with tests."

// TestLiveRequestToPlanMockInRealOCI runs the full request-to-plan slice in a real rootless container with the
// mock provider. It checks the view, the request, run and plan objects with their digests and kept decoders, the
// state folded from the persisted events, the journal chain, and that a restart neither replans nor breaks the
// chain. A host without a digest-pinned image or rootless Podman skips; the fake-OCI suite keeps the coverage.
func TestLiveRequestToPlanMockInRealOCI(t *testing.T) {
	image := liveCompletionImage(t)
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	binary := buildBinary(t)
	root := shortTempDir(t)
	writePlanBlueprint(t, root, leaf.DefaultAgentRole)
	d := planDaemon{attemptDaemon: startAttemptDaemonConfig(t, binary, root, planDaemonConfig(image)), root: root}
	defer d.stop()
	created := d.createRequest(t, livePlanRequestText, leaf.DefaultAgentRole)
	d.waitPlanned(t)
	assertLivePlanReceipt(t, d, created)
	attemptsBefore := countPlanAttempts(t, d)
	d.stop()
	restarted := planDaemon{attemptDaemon: startAttemptDaemonConfig(t, binary, root,
		planDaemonConfig(image)), root: root}
	defer restarted.stop()
	wait := runExactl(t, restarted.binary, "log", "wait", "--db", restarted.journal,
		"--event", daemon.EventRequestSkipped, "--since-rowid", "0", "--timeout", "15")
	if wait.code != wantOK || countPlanAttempts(t, restarted) != attemptsBefore {
		t.Fatalf("restart reprocessed the live request: %+v", wait)
	}
	assertLiveJournalVerifies(t, restarted.attemptDaemon)
	if state := persistedRunState(t, restarted, created.TraceID); state != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("persisted state after restart = %s", state)
	}
	t.Logf("receipt: image=%s trace=%s subject=%q attempts=%d state=%s log_verify=ok restart=skipped",
		image, created.TraceID, created.Subject, attemptsBefore, leaf.RunStateAwaitingPlanApproval)
}

// TestLiveRequestToPlanDeepSeek runs the same slice against DeepSeek. It is a paid run and needs the explicit
// EXA_LIVE_DEEPSEEK=1 opt-in, a digest-pinned image, rootless Podman and the daemon's DEEPSEEK_API_KEY. The key
// is given only to the daemon, and the journal must not contain it.
func TestLiveRequestToPlanDeepSeek(t *testing.T) {
	requireLiveDeepSeekOptIn(t)
	image := liveCompletionImage(t)
	key := os.Getenv(credential.EnvDeepSeekAPIKey)
	if key == "" {
		t.Fatal("the daemon binding " + credential.EnvDeepSeekAPIKey + " is unset")
	}
	binary := buildBinary(t)
	root := shortTempDir(t)
	writePlanBlueprint(t, root, leaf.DefaultAgentRole)
	config := publicProviderConfig(liveDeepSeekProfile, liveDeepSeekHost, liveDeepSeekHost, liveDeepSeekHost) +
		liveOneAttemptRetry + fmt.Sprintf("[planning]\nimage = %q\n", image)
	d := planDaemon{attemptDaemon: startAttemptDaemonConfig(t, binary, root, config), root: root}
	defer d.stop()
	t.Setenv(credential.EnvDeepSeekAPIKey, "")
	if err := os.Unsetenv(credential.EnvDeepSeekAPIKey); err != nil {
		t.Fatal(err)
	}
	created := d.createRequest(t, livePlanRequestText, leaf.DefaultAgentRole)
	d.waitPlanned(t)
	assertLivePlanReceipt(t, d, created)
	d.stop()
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if strings.Contains(row.Payload, key) {
			t.Fatalf("the provider credential is in the journal row %s", row.ActionType)
		}
	}
	t.Logf("receipt: provider=deepseek image=%s trace=%s state=%s log_verify=ok",
		image, created.TraceID, leaf.RunStateAwaitingPlanApproval)
}

// TestPlanningDeepSeekRequiresExplicitOptIn proves that a configured key and image never start the paid leg
// without EXA_LIVE_DEEPSEEK=1, so no provider send can happen.
func TestPlanningDeepSeekRequiresExplicitOptIn(t *testing.T) {
	t.Setenv(credential.EnvDeepSeekAPIKey, "dummy-only")
	t.Setenv(liveOCIImageEnv, "docker.io/library/alpine@sha256:"+strings.Repeat("0", sha256.Size*2))
	for _, value := range []string{"", "0", "true", "yes", " 1", "1 "} {
		t.Setenv(liveDeepSeekEnv, value)
		started := false
		t.Run(fmt.Sprintf("opt-in %q", value), func(t *testing.T) {
			requireLiveDeepSeekOptIn(t)
			started = true
		})
		if started {
			t.Fatalf("EXA_LIVE_DEEPSEEK=%q started the paid planning leg", value)
		}
	}
}

// requireLiveDeepSeekOptIn skips unless EXA_LIVE_DEEPSEEK is exactly "1". It runs before any key is read.
func requireLiveDeepSeekOptIn(t *testing.T) {
	t.Helper()
	if os.Getenv(liveDeepSeekEnv) != liveOptIn {
		t.Skip(liveDeepSeekEnv + " is not " + liveOptIn)
	}
}

// assertLivePlanReceipt checks the view, the three run objects and the folded state of one planned request.
func assertLivePlanReceipt(t *testing.T, d planDaemon, created requestCreateOutput) {
	t.Helper()
	view := d.planView(t, created.RequestID)
	for _, want := range []string{
		"agent_role: " + leaf.DefaultAgentRole, "trace_id: " + created.TraceID, "subject: " + created.Subject,
		"## Execution Steps", "## Step 1",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("live plan view missing %q:\n%s", want, view)
		}
	}
	request, err := schemas.DecodeFactoryRequest(readSlotObject(t, d, created.TraceID, l1SlotRequest()),
		schemas.DefaultLimits())
	if err != nil || string(request.RequestID) != created.RequestID {
		t.Fatalf("request object = %+v, %v", request.RequestID, err)
	}
	run, err := schemas.DecodeRun(readSlotObject(t, d, created.TraceID, l1SlotRun()), schemas.DefaultLimits())
	if err != nil || string(run.RunID) != created.TraceID {
		t.Fatalf("run object = %+v, %v", run.RunID, err)
	}
	plan := readSlotObject(t, d, created.TraceID, l1SlotPlan())
	if digest := stateDigest(t, d, created.TraceID); digest != sha256Hex(plan) {
		t.Fatalf("the plan slot digest %s differs from the journaled digest %s", sha256Hex(plan), digest)
	}
	if _, err := schemas.DecodePlan(plan, schemas.DefaultLimits()); err != nil {
		t.Fatalf("live plan object does not decode: %v", err)
	}
	if state := persistedRunState(t, d, created.TraceID); state != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("persisted state = %s", state)
	}
	assertLiveJournalVerifies(t, d.attemptDaemon)
	if _, err := os.Stat(filepath.Join(d.root, ".exa", "runs", "runs")); !os.IsNotExist(err) {
		t.Fatalf("a doubled runs directory exists: %v", err)
	}
}

// liveRunSlot names one slot descriptor of a run directory.
type liveRunSlot struct{ kind, item string }

func l1SlotRequest() liveRunSlot { return liveRunSlot{kind: "request", item: "ingress"} }
func l1SlotRun() liveRunSlot     { return liveRunSlot{kind: "run", item: "definition"} }
func l1SlotPlan() liveRunSlot    { return liveRunSlot{kind: "plan", item: daemon.PlanSlotItem} }

// readSlotObject reads one slot descriptor and its object from disk and checks the run, size and SHA-256 digest.
func readSlotObject(t *testing.T, d planDaemon, runID string, slot liveRunSlot) []byte {
	t.Helper()
	dir := filepath.Join(d.root, ".exa", "runs", strings.ToLower(runID))
	raw, err := os.ReadFile(filepath.Join(dir, "slots", slot.kind, slot.item))
	if err != nil {
		t.Fatal(err)
	}
	var descriptor struct {
		RunID  string `json:"run_id"`
		Kind   string `json:"kind"`
		Item   string `json:"item"`
		Digest string `json:"digest"`
		Size   int    `json:"size"`
	}
	if decodeErr := json.Unmarshal(raw, &descriptor); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	data, err := os.ReadFile(filepath.Join(dir, "objects", descriptor.Digest))
	if err != nil {
		t.Fatal(err)
	}
	if descriptor.RunID != strings.ToLower(runID) || descriptor.Kind != slot.kind || descriptor.Item != slot.item ||
		descriptor.Size != len(data) || descriptor.Digest != sha256Hex(data) {
		t.Fatalf("slot %s/%s descriptor %+v does not match its %d-byte object", slot.kind, slot.item,
			descriptor, len(data))
	}
	return data
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// persistedRunState folds the journaled factory events of one run with the production rule.
func persistedRunState(t *testing.T, d planDaemon, traceID string) leaf.RunState {
	t.Helper()
	var events []schemas.FactoryEvent
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID != traceID || row.ActionType != string(schemas.FactoryEventRunStateChanged) {
			continue
		}
		event, err := schemas.DecodeFactoryEvent([]byte(row.Payload), schemas.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	state, err := l0.FoldRunState(leaf.RunID(strings.ToLower(traceID)), events)
	if err != nil {
		t.Fatalf("fold of %d events: %v", len(events), err)
	}
	return state
}
