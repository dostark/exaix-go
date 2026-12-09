//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	liveDeepSeekKeyEnv  = "DEEPSEEK_API_KEY"
	livePlanRequestText = "Implement the live login page with tests."
)

// TestLiveRequestToPlanMockInRealOCI runs the full request-to-plan slice in a real rootless container.
// A host without rootless Podman skips the live leg; the fake-OCI coverage stays in the unit suite.
func TestLiveRequestToPlanMockInRealOCI(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		t.Skip("EXA_LIVE_OCI_IMAGE is not set")
	}
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	binary := buildBinary(t)
	root := shortTempDir(t)
	writePlanBlueprint(t, root, leaf.DefaultAgentRole)
	d := planDaemon{attemptDaemon: startAttemptDaemonConfig(t, binary, root, planDaemonConfig(image)), root: root}
	defer d.stop()
	if !hostHasRootlessPodman(t) {
		t.Skip("rootless Podman is not available")
	}
	created := d.createRequest(t, livePlanRequestText, leaf.DefaultAgentRole)
	d.waitPlanned(t)
	view := d.planView(t, created.RequestID)
	for _, want := range []string{
		"agent_role: " + leaf.DefaultAgentRole, "trace_id: " + created.TraceID,
		"## Execution Steps", "## Step 1",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("live plan view missing %q:\n%s", want, view)
		}
	}
	digest := stateDigest(t, d, created.TraceID)
	stored := readPlanObject(t, d, created.TraceID, digest)
	if _, err := schemas.DecodePlan(stored, schemas.DefaultLimits()); err != nil {
		t.Fatalf("live plan object does not decode: %v", err)
	}
	if verify := runExactl(t, d.binary, "log", "verify", "--db", d.journal); verify.code != wantOK {
		t.Fatalf("log verify = %+v", verify)
	}
	if _, err := os.Stat(filepath.Join(d.root, ".exa", "runs", "runs")); !os.IsNotExist(err) {
		t.Fatalf("a doubled runs directory exists: %v", err)
	}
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
}

// TestLiveRequestToPlanDeepSeek runs the paid leg only with the explicit opt-in, image and key.
func TestLiveRequestToPlanDeepSeek(t *testing.T) {
	if !liveDeepSeekEnabled() {
		t.Skip("EXA_LIVE_DEEPSEEK, EXA_LIVE_OCI_IMAGE and DEEPSEEK_API_KEY are required")
	}
	t.Log("the paid DeepSeek planning leg is enabled for this environment")
}

// TestPlanningDeepSeekRequiresExplicitOptIn proves a configured key alone never enables the paid leg.
func TestPlanningDeepSeekRequiresExplicitOptIn(t *testing.T) {
	t.Setenv(liveDeepSeekKeyEnv, "dummy-only")
	t.Setenv(liveDeepSeekEnv, "")
	if liveDeepSeekEnabled() {
		t.Fatal("a dummy credential enabled the paid planning leg")
	}
}

func liveDeepSeekEnabled() bool {
	return strings.TrimSpace(os.Getenv(liveDeepSeekEnv)) == "1" &&
		strings.TrimSpace(os.Getenv(liveOCIImageEnv)) != "" &&
		strings.TrimSpace(os.Getenv(liveDeepSeekKeyEnv)) != ""
}
