//go:build linux

package main

import (
	"bytes"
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

const (
	liveProbeTag = "exaix_liveprobe"
	// The log wait tool maximum, so each wait ends on its event and not on a test budget.
	liveEventWait       = "3600"
	heldWorkerCount     = 2
	triggerDaemonStop   = "daemon_stop"
	triggerInterrupt    = "client_interrupt"
	procCmdlineGlob     = "/proc/[0-9]*/cmdline"
	attemptDirGlob      = "exaix-attempt-*"
	cmdlineArgSeparator = "\x00"
)

// TestLiveWorkerCancellationRemovesContainer cancels a held probe worker by a daemon stop and by a client interrupt.
// The held build starts one child process, so the test also checks that descendants are gone.
func TestLiveWorkerCancellationRemovesContainer(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		return
	}
	if !hostHasRootlessPodman(t) {
		t.Skip("worker cancellation needs rootless Podman")
	}
	binary := buildTaggedPrograms(t, liveProbeTag, cgoDisabled)
	for _, trigger := range []string{triggerDaemonStop, triggerInterrupt} {
		t.Run(trigger, func(t *testing.T) {
			tmp := shortTempDir(t)
			t.Setenv("TMPDIR", tmp)
			root := shortTempDir(t)
			writeResolverFixture(t, filepath.Join(root, "Blueprints"))
			d := startAttemptDaemonAt(t, binary, root)
			var stdout, stderr bytes.Buffer
			client := startHeldAttempt(t, d, image, &stdout, &stderr)
			waitForEvent(t, d, daemon.EventAttemptIPCDenied)
			if got := heldWorkerProcesses(t); got != heldWorkerCount {
				t.Fatalf("held worker processes = %d, want the probe and its child", got)
			}
			cancelHeldAttempt(t, d, client, trigger, &stdout, &stderr)
			assertCancelledAttemptGone(t, d, tmp)
		})
	}
}

// startHeldAttempt starts exactl attempt run in the background.
func startHeldAttempt(t *testing.T, d attemptDaemon, image string, stdout, stderr *bytes.Buffer) *exec.Cmd {
	t.Helper()
	// #nosec G204 -- The controller is the program this test built.
	client := exec.CommandContext(t.Context(), controllerBinary(d.binary), "attempt", "run", "--config", d.config,
		"--image", image, "--task", "probe", "--role", resolverRole, "--lang", "go", "-o", "json")
	client.Stdout, client.Stderr = stdout, stderr
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	return client
}

// waitForEvent waits for the first journal row with the action.
func waitForEvent(t *testing.T, d attemptDaemon, action string) {
	t.Helper()
	got := runExactl(t, d.binary, "log", "wait", "--db", d.journal, "--event", action,
		"--since-rowid", "0", "--timeout", liveEventWait)
	if got.code != wantOK {
		t.Fatalf("%s wait: %+v", action, got)
	}
}

// cancelHeldAttempt cancels the attempt by the trigger and checks the client answer.
// A daemon stop answers cancelled. An interrupted client has no answer, so the journal row is the evidence.
func cancelHeldAttempt(t *testing.T, d attemptDaemon, client *exec.Cmd, trigger string, stdout, stderr *bytes.Buffer) {
	t.Helper()
	if trigger == triggerDaemonStop {
		d.stop()
		_ = client.Wait()
		out := decodeAttemptRunJSON(t, result{stdout: stdout.String(), stderr: stderr.String()})
		if out.Category != daemon.AttemptCategoryCancelled {
			t.Fatalf("attempt run = %+v (stderr %q), want cancelled", out, stderr.String())
		}
		return
	}
	if err := client.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := client.Wait(); err == nil {
		t.Fatalf("interrupted client exited 0, stdout %q", stdout.String())
	}
	waitForEvent(t, d, daemon.EventAttemptFinished)
	d.stop()
}

// assertCancelledAttemptGone checks the journal, the container, the processes and the attempt directory.
func assertCancelledAttemptGone(t *testing.T, d attemptDaemon, tmp string) {
	t.Helper()
	rows := d.attemptRows(t)
	want := []string{
		daemon.EventAttemptQualified, daemon.EventAttemptStarted, daemon.EventAttemptIPCDenied,
		daemon.EventAttemptFinished,
	}
	if !slices.Equal(actionsOf(rows), want) {
		t.Fatalf("attempt rows = %v, want %v", actionsOf(rows), want)
	}
	for _, row := range rows {
		if row.TraceID != rows[0].TraceID {
			t.Fatalf("row %s trace = %q, want %q", row.ActionType, row.TraceID, rows[0].TraceID)
		}
	}
	if !strings.Contains(rows[len(rows)-1].Payload, `"category":"cancelled"`) {
		t.Fatalf("attempt.finished payload = %s, want category cancelled", rows[len(rows)-1].Payload)
	}
	if verify := runExactl(t, d.binary, "log", "verify", "--db", d.journal); verify.code != wantOK {
		t.Fatalf("log verify = %+v", verify)
	}
	assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman),
		[]attempt.CheckResult{{AttemptID: attemptIDOf(t, rows[0])}})
	if got := heldWorkerProcesses(t); got != 0 {
		t.Fatalf("held worker processes after cancellation = %d, want 0", got)
	}
	left, err := filepath.Glob(filepath.Join(tmp, attemptDirGlob))
	if err != nil || len(left) != 0 {
		t.Fatalf("attempt directories left = %v (%v), want none", left, err)
	}
}

// attemptIDOf reads the attempt ID that a journal row targets.
func attemptIDOf(t *testing.T, row daemonActivityRow) string {
	t.Helper()
	if row.Target == nil || *row.Target == "" {
		t.Fatalf("row %s has no attempt target", row.ActionType)
	}
	return *row.Target
}

// heldWorkerProcesses counts host processes that run the worker executable as a probe.
func heldWorkerProcesses(t *testing.T) int {
	t.Helper()
	want := strings.Join([]string{attempt.ContainerExecutable, agentWord, agentProbeWord}, cmdlineArgSeparator) +
		cmdlineArgSeparator
	paths, err := filepath.Glob(procCmdlineGlob)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, path := range paths {
		if raw, readErr := os.ReadFile(path); readErr == nil && string(raw) == want { // #nosec G304 -- procfs.
			count++
		}
	}
	return count
}
