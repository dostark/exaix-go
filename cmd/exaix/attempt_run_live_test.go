//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/platform/workerconfine"
)

const livePlanFixtureJSON = `{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}`

// TestLiveStandaloneWorkerSandboxed runs probe, complete and plan in a real container when
// EXA_LIVE_OCI_IMAGE is set. A host without rootless Podman checks the unsupported_profile refusal instead.
func TestLiveStandaloneWorkerSandboxed(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		return
	}
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	if !hostHasRootlessPodman(t) {
		root := shortTempDir(t)
		writeResolverFixture(t, filepath.Join(root, "Blueprints"))
		d := startAttemptDaemonAt(t, binary, root)
		defer d.stop()
		got := d.run(t, "--image", image, "--task", "probe", "--role", resolverRole, "--lang", "go", "-o", "json")
		out := decodeAttemptRunJSON(t, got)
		if got.code != exitFailure || out.Category != daemon.AttemptCategoryRefused ||
			out.Reason != attempt.ReasonUnsupportedProfile {
			t.Fatalf("attempt run = %+v (%+v), want refused unsupported_profile", got, out)
		}
		return
	}
	unsetSelectionEnv(t)
	liveStandaloneWorkerTasks(t, binary, image)
}

func liveStandaloneWorkerTasks(t *testing.T, binary, image string) {
	t.Helper()
	tmpRoot := shortTempDir(t)
	t.Setenv("TMPDIR", tmpRoot)
	root := shortTempDir(t)
	writeResolverFixture(t, filepath.Join(root, "Blueprints"))
	writePlanBlueprint(t, root, leaf.DefaultAgentRole)
	fixture := newProviderFixture(t, liveFixtureModel, livePlanFixtureJSON)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	d := startAttemptDaemonConfig(t, binary, root, liveRootlessWorkerConfig(fixture.server.URL, image))
	defer d.stop()
	plan := planDaemon{attemptDaemon: d, root: root}

	probeOut := runLiveAttempt(t, d, image)
	if probeOut.Category != daemon.AttemptCategoryCompleted || probeOut.StagedFiles != 1 {
		t.Fatalf("probe = %+v, want completed with probe.json staged", probeOut)
	}
	completeGot := d.run(t, append(completionArgsFor(t, image, livePrompt), "-o", "json")...)
	completeOut := decodeAttemptRunJSON(t, completeGot)
	if completeGot.code != wantOK || completeOut.Category != daemon.AttemptCategoryCompleted ||
		completeOut.StagedFiles != 1 || completeOut.Completion == nil ||
		completeOut.Completion.Content != livePlanFixtureJSON {
		t.Fatalf("complete = %+v (%+v), want completed local-test fixture", completeGot, completeOut)
	}
	created := plan.createRequest(t, livePlanRequestText, leaf.DefaultAgentRole)
	plan.waitPlanned(t)
	assertLivePlanReceipt(t, plan, created)
	rows := d.attemptRows(t)
	planTrace, planAttemptID := liveTaskAttempt(t, rows, daemon.AttemptTaskPlan)
	assertLiveAttemptRows(t, liveTraceRows(rows, probeOut.TraceID), probeOut)
	assertLiveSeccompFinished(t, rows, probeOut.TraceID)
	assertLiveSeccompFinished(t, rows, completeOut.TraceID)
	assertLiveSeccompFinished(t, rows, planTrace)
	landlockABI, profileDigest := liveAttemptFinishedEvidence(t, rows, probeOut.TraceID)
	d.stop()
	verify := runExactl(t, binary, "log", "verify", "--db", d.journal)
	verifyRows, _ := assertLiveVerifyReport(t, verify, 0, checkpointPinNone)
	rows = d.attemptRows(t)
	assertNoAttemptLeft(t, d, tmpRoot)
	assertOwnedByEffectiveUser(t, tmpRoot)
	assertOwnedByEffectiveUser(t, root)
	binaryBytes, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	binaryDigest := sha256.Sum256(binaryBytes)
	journalRows := readDaemonActivityRows(t, d.journal)
	distro, kernel, podmanVersion := liveHostProfile(t)
	probeRowID, probeFinishedID := liveTaskFinishedRow(t, rows, probeOut.TraceID)
	completeRowID, completeFinishedID := liveTaskFinishedRow(t, rows, completeOut.TraceID)
	planRowID, planFinishedID := liveTaskFinishedRow(t, rows, planTrace)
	receipt := fmt.Sprintf("receipt: image=%s binary_sha256=%x host=%s/%s go=%s tasks=probe,complete,plan "+
		"pre_landlock_captures=proc_mountinfo+proc_net_dev "+
		"attempt_ids=probe:%s,complete:%s,plan:%s "+
		"attempt_finished_rows=probe:%d/%s,complete:%d/%s,plan:%d/%s "+
		"distro=%q kernel=%s podman_version=%q landlock_abi=%d abi6_signal_scoping=%t "+
		"abi9_unix_socket_scoping=%t seccomp_profile_sha256=%s journal_rows=%d verified_rows=%d log_verify=ok",
		image, binaryDigest, runtime.GOOS, runtime.GOARCH, runtime.Version(),
		probeOut.AttemptID, completeOut.AttemptID, planAttemptID,
		probeRowID, probeFinishedID, completeRowID, completeFinishedID, planRowID, planFinishedID,
		distro, kernel, podmanVersion, landlockABI, landlockABI >= 6, landlockABI >= 9,
		profileDigest, len(journalRows), verifyRows)
	assertLiveReceipt(t, receipt)
	t.Log(receipt)
}

func assertLiveReceipt(t *testing.T, receipt string) {
	t.Helper()
	for _, want := range []string{
		"tasks=probe,complete,plan",
		"pre_landlock_captures=proc_mountinfo+proc_net_dev",
		"log_verify=ok",
	} {
		if !strings.Contains(receipt, want) {
			t.Fatalf("live receipt %q lacks %q", receipt, want)
		}
	}
}

// liveHostProfile returns the distribution, kernel and Podman version for the qualification receipt.
func liveHostProfile(t *testing.T) (distro, kernel, podmanVersion string) {
	t.Helper()
	distro, kernel, podmanVersion = "unknown", "unknown", "unknown"
	if data, err := os.ReadFile("/etc/os-release"); err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			if value, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
				distro = strings.Trim(value, `"`)
			}
		}
	}
	if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernel = strings.TrimSpace(string(data))
	}
	podman, found := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !found {
		return distro, kernel, podmanVersion
	}
	// #nosec G204 -- The binary resolves from the trusted system directories.
	if out, err := exec.CommandContext(t.Context(), podman, "--version").Output(); err == nil {
		podmanVersion = strings.TrimSpace(string(out))
	}
	return distro, kernel, podmanVersion
}

// liveTaskFinishedRow returns the SQLite rowid and UUID of one task's attempt.finished row.
func liveTaskFinishedRow(t *testing.T, rows []daemonActivityRow, traceID string) (rowid int64, id string) {
	t.Helper()
	for _, row := range rows {
		if row.TraceID == traceID && row.ActionType == daemon.EventAttemptFinished {
			return row.RowID, row.ID
		}
	}
	t.Fatalf("no attempt.finished row for trace %s", traceID)
	return 0, ""
}

// liveTraceRows returns the rows that carry traceID.
func liveTraceRows(rows []daemonActivityRow, traceID string) []daemonActivityRow {
	var out []daemonActivityRow
	for _, row := range rows {
		if row.TraceID == traceID {
			out = append(out, row)
		}
	}
	return out
}

func liveRootlessWorkerConfig(origin, image string) string {
	config := strings.Replace(completeConfig(origin, true),
		`max_classification = "internal"`, `max_classification = "restricted"`, 1)
	return config + fmt.Sprintf(
		"[quality_gate]\nenabled = false\n[request_analysis]\nenabled = false\n[planning]\nimage = %q\n", image)
}

func liveTaskAttempt(t *testing.T, rows []daemonActivityRow, task string) (traceID, attemptID string) {
	t.Helper()
	for _, row := range rows {
		if row.ActionType != daemon.EventAttemptStarted {
			continue
		}
		var payload struct {
			AttemptID string `json:"attempt_id"`
			Task      string `json:"task"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err == nil && payload.Task == task {
			return row.TraceID, payload.AttemptID
		}
	}
	t.Fatalf("no attempt.started row for task %s", task)
	return "", ""
}

func liveAttemptFinishedEvidence(
	t *testing.T, rows []daemonActivityRow, traceID string,
) (landlockABI int, profileDigest string) {
	t.Helper()
	for _, row := range rows {
		if row.TraceID != traceID || row.ActionType != daemon.EventAttemptFinished {
			continue
		}
		var payload struct {
			LandlockABI          int    `json:"landlock_abi"`
			SeccompProfileSHA256 string `json:"seccomp_profile_sha256"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatalf("attempt.finished payload %q: %v", row.Payload, err)
		}
		return payload.LandlockABI, payload.SeccompProfileSHA256
	}
	t.Fatalf("no attempt.finished row for trace %s", traceID)
	return 0, ""
}

func assertOwnedByEffectiveUser(t *testing.T, root string) {
	t.Helper()
	wantUID := uint32(os.Geteuid())
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			t.Fatalf("no ownership metadata for %s", path)
		}
		if stat.Uid != wantUID {
			t.Fatalf("%s is owned by uid %d, want effective uid %d", path, stat.Uid, wantUID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestLiveWorkerRunsUnderSeccompProfile runs probe and completion under the embedded worker profile.
func TestLiveWorkerRunsUnderSeccompProfile(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		t.Skip(liveOCIImageEnv + " is unset")
	}
	if !hostHasRootlessPodman(t) {
		t.Skip("rootless Podman is unavailable")
	}
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	root := shortTempDir(t)
	writeResolverFixture(t, filepath.Join(root, "Blueprints"))
	fixture := newProviderFixture(t, liveFixtureModel, liveFixtureContent)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	d := startAttemptDaemonConfig(t, binary, root, completeConfig(fixture.server.URL, true))
	defer d.stop()
	probeGot := d.run(t, "--image", image, "--task", "probe", "--role", resolverRole, "--lang", "go", "-o", "json")
	probeOut := decodeAttemptRunJSON(t, probeGot)
	if probeGot.code != wantOK || probeOut.Category != daemon.AttemptCategoryCompleted || probeOut.StagedFiles != 1 {
		t.Fatalf("profile probe = %+v (%+v), want completed with probe.json staged", probeGot, probeOut)
	}
	assertLiveSeccompFinished(t, d.attemptRows(t), probeOut.TraceID)
	completeGot := d.run(t, append(completionArgsFor(t, image, livePrompt), "-o", "json")...)
	completeOut := decodeAttemptRunJSON(t, completeGot)
	if completeGot.code != wantOK || completeOut.Category != daemon.AttemptCategoryCompleted ||
		completeOut.StagedFiles != 1 || completeOut.Completion == nil ||
		completeOut.Completion.Content != liveFixtureContent {
		t.Fatalf("profile completion = %+v (%+v), want completed completion artifact", completeGot, completeOut)
	}
	assertLiveSeccompFinished(t, d.attemptRows(t), completeOut.TraceID)
	if verify := runExactl(t, binary, "log", "verify", "--db", d.journal); verify.code != wantOK {
		t.Fatalf("log verify = %+v", verify)
	}
	assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman), []attempt.CheckResult{
		{AttemptID: probeOut.AttemptID}, {AttemptID: completeOut.AttemptID},
	})
}

func assertLiveSeccompFinished(t *testing.T, rows []daemonActivityRow, traceID string) {
	t.Helper()
	landlockABI, profileDigest := liveAttemptFinishedEvidence(t, rows, traceID)
	wantDigest := string(platform.SeccompProfileSHA256())
	if landlockABI < workerconfine.MinLandlockABI || profileDigest != wantDigest {
		t.Fatalf("attempt.finished evidence = landlock_abi %d, profile %q; want >= %d and %q",
			landlockABI, profileDigest, workerconfine.MinLandlockABI, wantDigest)
	}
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
			awaitAttemptRow(t, d, 0, daemon.EventAttemptIPCDenied)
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

// awaitAttemptRow waits after rowID for want or for a row that ends the attempt, and then requires want.
// Waiting for the end rows too makes a wrong outcome fail at once instead of waiting for the tool limit.
func awaitAttemptRow(t *testing.T, d attemptDaemon, rowID int, want string) {
	t.Helper()
	args := []string{
		"log", "wait", "--db", d.journal, "--since-rowid", strconv.Itoa(rowID), "--timeout", liveEventWait,
		"--event", want,
	}
	ends := []string{daemon.EventAttemptRefused, daemon.EventAttemptFinished, daemon.EventAttemptQuarantined}
	for _, end := range ends {
		if end != want {
			args = append(args, "--event", end)
		}
	}
	if got := runExactl(t, d.binary, args...); got.code != wantOK {
		t.Fatalf("%s wait: %+v", want, got)
	}
	rows := d.attemptRows(t)
	if last := rows[len(rows)-1]; last.ActionType != want {
		t.Fatalf("attempt row = %+v, want %s", last, want)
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
	awaitAttemptRow(t, d, 0, daemon.EventAttemptFinished)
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
		[]attempt.CheckResult{{AttemptID: attemptIDOf(t, rows)}})
	if got := heldWorkerProcesses(t); got != 0 {
		t.Fatalf("held worker processes after cancellation = %d, want 0", got)
	}
	left, err := filepath.Glob(filepath.Join(tmp, attemptDirGlob))
	if err != nil || len(left) != 0 {
		t.Fatalf("attempt directories left = %v (%v), want none", left, err)
	}
}

// attemptIDOf reads the attempt ID from the first attempt.started row.
// The attempt.qualified and attempt.refused rows target the word attempt, not an attempt ID.
func attemptIDOf(t *testing.T, rows []daemonActivityRow) string {
	t.Helper()
	for _, row := range rows {
		if row.ActionType == daemon.EventAttemptStarted && row.Target != nil && *row.Target != "" {
			return *row.Target
		}
	}
	t.Fatalf("no attempt.started row with an attempt ID in %v", actionsOf(rows))
	return ""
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

const (
	backendLostMarker = "backend-lost"
	backendLostStderr = "Error: unable to connect to Podman socket"
	backendLostExit   = 125
	containerNameStem = "exaix-attempt-"
)

// TestLiveBackendLossStopsAdmission puts a Podman shim in the trusted program directory.
// The shim runs the real Podman until a marker file exists, and then answers like a lost backend.
func TestLiveBackendLossStopsAdmission(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		return
	}
	if !hostHasRootlessPodman(t) {
		t.Skip("backend loss needs rootless Podman")
	}
	held := buildTaggedPrograms(t, fakeOCITag+","+liveProbeTag, cgoDisabled)
	marker := filepath.Join(shortTempDir(t), backendLostMarker)
	writePodmanShim(t, held, marker)
	t.Run("lost_before_admission", func(t *testing.T) {
		tmp := shortTempDir(t)
		t.Setenv("TMPDIR", tmp)
		d := startLiveAttemptDaemon(t, held, shortTempDir(t))
		defer d.stop()
		setBackendLost(t, marker, true)
		defer setBackendLost(t, marker, false)
		refused := runLiveAttempt(t, d, image)
		if !slices.Equal(actionsOf(d.attemptRows(t)), []string{daemon.EventAttemptRefused}) {
			t.Fatalf("attempt rows = %v, want one attempt.refused", actionsOf(d.attemptRows(t)))
		}
		assertRefusedLost(t, refused)
		assertNoAttemptLeft(t, d, tmp)
	})
	t.Run("lost_during_run", func(t *testing.T) {
		lostDuringRun(t, held, marker, image)
	})
}

// lostDuringRun loses the backend while a held worker runs, then restores it and runs again.
func lostDuringRun(t *testing.T, held, marker, image string) {
	t.Helper()
	tmp := shortTempDir(t)
	t.Setenv("TMPDIR", tmp)
	root := shortTempDir(t)
	d := startLiveAttemptDaemon(t, held, root)
	t.Cleanup(func() { removeAttemptContainers(t, d) })
	var stdout, stderr bytes.Buffer
	client := startHeldAttempt(t, d, image, &stdout, &stderr)
	awaitAttemptRow(t, d, 0, daemon.EventAttemptIPCDenied)
	setBackendLost(t, marker, true)
	interruptClient(t, client, &stdout)
	awaitAttemptRow(t, d, 0, daemon.EventAttemptQuarantined)
	first := d.attemptRows(t)
	last := first[len(first)-1]
	if !strings.Contains(last.Payload, daemon.AttemptReasonCleanupFailed) {
		t.Fatalf("attempt.quarantined payload = %s, want cleanup_failed", last.Payload)
	}
	kept, err := filepath.Glob(filepath.Join(tmp, attemptDirGlob))
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept attempt directories = %v (%v), want one", kept, err)
	}
	assertRefusedLost(t, runLiveAttempt(t, d, image))
	setBackendLost(t, marker, false)
	readmitHeldAttempt(t, d, image)
	d.stop()
	recoverQuarantinedAttempt(t, attemptIDOf(t, first), kept[0])
	completeAfterRestart(t, root, image)
	assertNoAttemptLeft(t, d, tmp)
}

// writePodmanShim writes a podman shim beside binary that runs the trusted Podman until marker exists.
func writePodmanShim(t *testing.T, binary, marker string) {
	t.Helper()
	podman, found := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !found {
		t.Fatal("no trusted podman")
	}
	script := fmt.Sprintf("#!/bin/sh\nif [ -e %q ]; then\n  echo %q >&2\n  exit %d\nfi\nexec %q \"$@\"\n",
		marker, backendLostStderr, backendLostExit, podman)
	shim := filepath.Join(filepath.Dir(binary), fakePodmanName)
	if err := os.WriteFile(shim, []byte(script), fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
}

// setBackendLost creates or removes the shim marker.
func setBackendLost(t *testing.T, marker string, lost bool) {
	t.Helper()
	if !lost {
		if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return
	}
	if err := os.WriteFile(marker, nil, fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
}

// startLiveAttemptDaemon writes the resolver fixture under root and starts the daemon there.
func startLiveAttemptDaemon(t *testing.T, binary, root string) attemptDaemon {
	t.Helper()
	writeResolverFixture(t, filepath.Join(root, "Blueprints"))
	return startAttemptDaemonAt(t, binary, root)
}

// runLiveAttempt runs one probe attempt to its answer.
func runLiveAttempt(t *testing.T, d attemptDaemon, image string) attemptRunJSON {
	t.Helper()
	return decodeAttemptRunJSON(t, d.run(t, "--image", image, "--task", "probe", "--role", resolverRole,
		"--lang", "go", "-o", "json"))
}

// assertRefusedLost checks the refusal of an attempt on a lost backend.
func assertRefusedLost(t *testing.T, out attemptRunJSON) {
	t.Helper()
	if out.Category != daemon.AttemptCategoryRefused || out.Reason != attempt.ReasonUnsupportedProfile {
		t.Fatalf("attempt run = %+v, want refused unsupported_profile", out)
	}
}

// interruptClient sends an interrupt to exactl and waits for its exit.
func interruptClient(t *testing.T, client *exec.Cmd, stdout *bytes.Buffer) {
	t.Helper()
	if err := client.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := client.Wait(); err == nil {
		t.Fatalf("interrupted client exited 0, stdout %q", stdout.String())
	}
}

// readmitHeldAttempt shows that a restored backend admits a new attempt, and then cancels it.
func readmitHeldAttempt(t *testing.T, d attemptDaemon, image string) {
	t.Helper()
	since := len(readDaemonActivityRows(t, d.journal))
	var stdout, stderr bytes.Buffer
	client := startHeldAttempt(t, d, image, &stdout, &stderr)
	awaitAttemptRow(t, d, since, daemon.EventAttemptIPCDenied)
	interruptClient(t, client, &stdout)
	awaitAttemptRow(t, d, since, daemon.EventAttemptFinished)
	rows := d.attemptRows(t)
	if last := rows[len(rows)-1]; !strings.Contains(last.Payload, `"category":"cancelled"`) {
		t.Fatalf("readmitted attempt ended %+v, want cancelled", last)
	}
}

// recoverQuarantinedAttempt follows the guide: force-remove the container, then the kept directory.
func recoverQuarantinedAttempt(t *testing.T, attemptID, kept string) {
	t.Helper()
	podman, _ := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	argv := strings.Fields(strings.ReplaceAll(documentedContainerRemoval, attemptIDPlaceholder, attemptID))
	// #nosec G204 -- The binary resolves from the trusted system directories.
	remove := exec.CommandContext(t.Context(), podman, argv[1:]...)
	if out, err := remove.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", documentedContainerRemoval, err, out)
	}
	for _, command := range documentedRecoveryCommands() {
		argv := strings.Fields(strings.ReplaceAll(command, keptDirPlaceholder, kept))
		// #nosec G204 -- The commands are the documented recovery commands.
		if out, err := exec.CommandContext(t.Context(), argv[0], argv[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", command, err, out)
		}
	}
}

// completeAfterRestart starts a normal build on the same root and runs one attempt to completion.
func completeAfterRestart(t *testing.T, root, image string) {
	t.Helper()
	d := startAttemptDaemonAt(t, buildBinary(t), root)
	defer d.stop()
	out := runLiveAttempt(t, d, image)
	if out.Category != daemon.AttemptCategoryCompleted || out.StagedFiles != 1 {
		t.Fatalf("attempt after restore = %+v, want completed", out)
	}
	if verify := runExactl(t, d.binary, "log", "verify", "--db", d.journal); verify.code != wantOK {
		t.Fatalf("log verify = %+v", verify)
	}
}

// assertNoAttemptLeft checks that no attempt container or directory remains.
func assertNoAttemptLeft(t *testing.T, d attemptDaemon, tmp string) {
	t.Helper()
	for _, row := range d.attemptRows(t) {
		if row.ActionType == daemon.EventAttemptStarted {
			assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman),
				[]attempt.CheckResult{{AttemptID: *row.Target}})
		}
	}
	left, err := filepath.Glob(filepath.Join(tmp, attemptDirGlob))
	if err != nil || len(left) != 0 {
		t.Fatalf("attempt directories left = %v (%v), want none", left, err)
	}
}

// removeAttemptContainers force-removes the containers of every journaled attempt, so a failed run leaves none.
func removeAttemptContainers(t *testing.T, d attemptDaemon) {
	t.Helper()
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == daemon.EventAttemptStarted && row.Target != nil {
			removeContainer(t, containerNameStem+*row.Target)
		}
	}
}

// removeContainer force-removes one container with the trusted Podman.
func removeContainer(t *testing.T, name string) {
	t.Helper()
	podman, found := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !found {
		t.Fatal("no trusted podman")
	}
	// #nosec G204 -- The binary resolves from the trusted system directories.
	_ = exec.CommandContext(context.WithoutCancel(t.Context()), podman, "rm", "-f", "--ignore", name).Run()
}
