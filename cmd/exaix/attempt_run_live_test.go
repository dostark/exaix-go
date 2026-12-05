//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

// TestLiveStandaloneWorkerSandboxed runs one probe attempt in a real container when EXA_LIVE_OCI_IMAGE is set.
// A host without rootless Podman checks the unsupported_profile refusal instead.
func TestLiveStandaloneWorkerSandboxed(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		return
	}
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	root := shortTempDir(t)
	writeResolverFixture(t, filepath.Join(root, "Blueprints"))
	d := startAttemptDaemonAt(t, binary, root)
	defer d.stop()

	got := d.run(t, "--image", image, "--task", "probe", "--role", resolverRole, "--lang", "go", "-o", "json")
	out := decodeAttemptRunJSON(t, got)
	if verify := runExactl(t, binary, "log", "verify", "--db", d.journal); verify.code != wantOK {
		t.Fatalf("log verify = %+v", verify)
	}
	if !hostHasRootlessPodman(t) {
		if got.code != exitFailure || out.Category != daemon.AttemptCategoryRefused ||
			out.Reason != attempt.ReasonUnsupportedProfile {
			t.Fatalf("attempt run = %+v (%+v), want refused unsupported_profile", got, out)
		}
		return
	}
	if got.code != wantOK || out.Category != daemon.AttemptCategoryCompleted || out.StagedFiles != 1 {
		t.Fatalf("attempt run = %+v (%+v), want completed with probe.json staged", got, out)
	}
	assertLiveAttemptRows(t, d.attemptRows(t), out)
	assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman),
		[]attempt.CheckResult{{AttemptID: out.AttemptID}})
}

func assertLiveAttemptRows(t *testing.T, rows []daemonActivityRow, out attemptRunJSON) {
	t.Helper()
	actions := actionsOf(rows)
	want := []string{
		daemon.EventAttemptQualified, daemon.EventAttemptStarted, daemon.EventAttemptIPCDenied,
		daemon.EventAttemptFinished,
	}
	if !slices.Equal(actions, want) {
		t.Fatalf("attempt rows = %v, want %v", actions, want)
	}
	for _, row := range rows {
		if row.TraceID != out.TraceID {
			t.Fatalf("row %s trace = %q, want %q", row.ActionType, row.TraceID, out.TraceID)
		}
	}
	if !strings.Contains(rows[2].Payload, attempt.IPCReasonUnauthorized) {
		t.Fatalf("attempt.ipc.denied payload = %s, want unauthorized", rows[2].Payload)
	}
	if !strings.Contains(rows[1].Payload, `"skills":["style","go-rules"]`) {
		t.Fatalf("attempt.started payload = %s, want the default and go skills", rows[1].Payload)
	}
}

// hostHasRootlessPodman reports whether a trusted podman binary runs rootless on this host.
func hostHasRootlessPodman(t *testing.T) bool {
	t.Helper()
	podman, found := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !found {
		return false
	}
	// #nosec G204 -- The binary resolves from the trusted system directories.
	out, err := exec.CommandContext(t.Context(), podman, "info", "--format", "{{.Host.Security.Rootless}}").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}
