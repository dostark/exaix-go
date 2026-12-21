//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	wantReadyTimeout   = 124
	startedEvent       = "daemon.started"
	alreadyEvent       = "daemon.already_running"
	plainDaemonConfig  = "[system]\nroot = \".\"\n"
	badPlanImageConfig = plainDaemonConfig + "[planning]\nimage = \"not-a-digest\"\n"
	stubScriptMode     = 0o700
)

var startedLine = regexp.MustCompile(`^daemon\.started pid=(\d+) instance_id=([0-9a-f-]{36})\n$`)

type startJSONOutput struct {
	Event      string `json:"event"`
	PID        int    `json:"pid"`
	InstanceID string `json:"instance_id"`
	Status     string `json:"status"`
}

type startRecord struct {
	Level  string `json:"level"`
	Msg    string `json:"msg"`
	Reason string `json:"reason"`
	Log    string `json:"log"`
}

func decodeStartJSON(t *testing.T, raw string) startJSONOutput {
	t.Helper()
	var out startJSONOutput
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode start JSON %q: %v", raw, err)
	}
	return out
}

// startFailure decodes the one daemon.start record that a failed start writes to stderr.
func startFailure(t *testing.T, stderr string) startRecord {
	t.Helper()
	var record startRecord
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &record); err != nil {
		t.Fatalf("stderr %q is not one daemon.start record: %v", stderr, err)
	}
	if record.Msg != "daemon.start" || record.Level != "INFO" {
		t.Fatalf("stderr record = %+v, want an INFO daemon.start record", record)
	}
	return record
}

func journalRows(t *testing.T, path, action string) int {
	t.Helper()
	reader, err := journalstore.OpenQuery(t.Context(), path, journalstore.QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	filter := journalstore.ActivityFilter{ActionType: action, Limit: journalstore.MaxListLimit}
	rows, err := reader.List(t.Context(), filter, journalstore.ListOptions{DisplayOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

func journalHead(t *testing.T, path string) int64 {
	t.Helper()
	reader, err := journalstore.OpenQuery(t.Context(), path, journalstore.QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	head, err := reader.HeadSequence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return head
}

// stopOnCleanup stops whichever daemon owns the workspace when the test ends.
func stopOnCleanup(t *testing.T, binary, cfgPath string) {
	t.Helper()
	t.Cleanup(func() {
		// t.Context is canceled before cleanups run, so the stop needs a context of its own.
		stop := exec.CommandContext(context.WithoutCancel(t.Context()), controllerBinary(binary),
			"daemon", "stop", "--config", cfgPath)
		_ = stop.Run()
	})
}

func startDaemon(t *testing.T, binary, cfgPath string) (pid int, instanceID string) {
	t.Helper()
	res := runExactl(t, binary, "daemon", "start", "--config", cfgPath)
	match := startedLine.FindStringSubmatch(res.stdout)
	if res.code != wantOK || match == nil {
		t.Fatalf("start: code=%d stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
	}
	pid, err := strconv.Atoi(match[1])
	if err != nil {
		t.Fatal(err)
	}
	return pid, match[2]
}

// assertStatus checks that status reports the running daemon with this PID and instance.
func assertStatus(t *testing.T, binary, cfgPath string, pid int, instanceID string) {
	t.Helper()
	status := decodeStatusJSON(t, runExactl(t, binary, "daemon", "status", "--config", cfgPath, "-o", "json").stdout)
	if status.Status != daemon.WireStatusRunning || status.PID == nil || *status.PID != pid ||
		status.InstanceID == nil || *status.InstanceID != instanceID {
		t.Fatalf("status = %+v, want running pid %d instance %s", status, pid, instanceID)
	}
}

// assertAlreadyRunning checks that start reports the running daemon in both formats and starts no other.
func assertAlreadyRunning(t *testing.T, binary, cfgPath string, pid int, instanceID string) {
	t.Helper()
	journalPath := filepath.Join(filepath.Dir(cfgPath), ".exa", "journal.db")
	starting := journalRows(t, journalPath, daemon.EventDaemonStarting)
	again := runExactl(t, binary, "daemon", "start", "--config", cfgPath)
	if again.code != wantOK || again.stdout != alreadyEvent+" pid="+strconv.Itoa(pid)+"\n" {
		t.Fatalf("second start: code=%d stdout=%q stderr=%q", again.code, again.stdout, again.stderr)
	}
	jsonAgain := runExactl(t, binary, "daemon", "start", "--config", cfgPath, "-o", "json")
	want := startJSONOutput{Event: alreadyEvent, PID: pid, InstanceID: instanceID, Status: daemon.WireStatusRunning}
	if got := decodeStartJSON(t, jsonAgain.stdout); jsonAgain.code != wantOK || got != want {
		t.Fatalf("JSON second start: code=%d output=%+v", jsonAgain.code, got)
	}
	if after := journalRows(t, journalPath, daemon.EventDaemonStarting); after != starting {
		t.Fatalf("a running daemon got a second start: daemon.starting rows %d -> %d", starting, after)
	}
}

func stopDaemon(t *testing.T, binary, cfgPath string) {
	t.Helper()
	if res := runExactl(t, binary, "daemon", "stop", "--config", cfgPath); res.code != wantOK {
		t.Fatalf("stop: code=%d stderr=%q", res.code, res.stderr)
	}
}

func TestExactlDaemonStartStatusStopLifecycle(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, plainDaemonConfig)
	journalPath := filepath.Join(root, ".exa", "journal.db")
	stopOnCleanup(t, binary, cfgPath)

	pid, instanceID := startDaemon(t, binary, cfgPath)
	assertStatus(t, binary, cfgPath, pid, instanceID)
	if info, err := os.Stat(filepath.Join(root, ".exa", "daemon.log")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("daemon.log: %v %v", info, err)
	}
	assertAlreadyRunning(t, binary, cfgPath, pid, instanceID)
	stopDaemon(t, binary, cfgPath)

	restart := runExactl(t, binary, "daemon", "start", "--config", cfgPath, "-o", "json")
	started := decodeStartJSON(t, restart.stdout)
	if restart.code != wantOK || started.Event != startedEvent || started.Status != daemon.WireStatusRunning ||
		started.PID == pid || started.InstanceID == instanceID {
		t.Fatalf("restart: code=%d output=%+v stderr=%q", restart.code, started, restart.stderr)
	}
	assertStatus(t, binary, cfgPath, started.PID, started.InstanceID)
	stopDaemon(t, binary, cfgPath)
	stopped := decodeStatusJSON(t, runExactl(t, binary, "daemon", "status", "--config", cfgPath, "-o", "json").stdout)
	if stopped.Status != daemon.WireStatusStopped {
		t.Fatalf("status after stop = %+v", stopped)
	}
	if res := runExactl(t, binary, "log", "verify", "--db", journalPath); res.code != wantOK {
		t.Fatalf("log verify: code=%d stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
	}
}

// A daemon without its plan controller answers bad_request, so not_found proves that the owner wired it.
func TestDaemonServesPlanShow(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, plainDaemonConfig)
	stopOnCleanup(t, binary, cfgPath)
	startDaemon(t, binary, cfgPath)

	conn := dialUnixContext(t, filepath.Join(root, ".exa", "daemon.sock"))
	defer func() { _ = conn.Close() }()
	frame := `{"v":1,"op":"plan.show","run_id":"` + string(planControllerRunID) + `"}`
	if _, err := fmt.Fprintln(conn, frame); err != nil {
		t.Fatal(err)
	}
	var resp daemon.ControlResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.Reason != daemon.PlanReasonNotFound {
		t.Fatalf("plan.show of an unknown run = %+v, want not_found", resp)
	}
	stopDaemon(t, binary, cfgPath)
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestExactlDaemonStartFailsFastOnBadConfig(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	t.Run("child exits before ready", func(t *testing.T) { assertChildExitFailsFast(t, binary) })
	t.Run("config does not load", func(t *testing.T) { assertRefusedConfigSpawnsNothing(t, binary) })
	for _, args := range [][]string{
		{"--ready-timeout", "0"},
		{"--ready-timeout", "3601"},
		{"--ready-timeout", "soon"},
		{"-o", "yaml"},
		{"--force"},
		{"--ready-timeout", "5", "--ready-timeout", "6"},
	} {
		t.Run("usage "+strings.Join(args, " "), func(t *testing.T) {
			res := runExactl(t, binary, append([]string{"daemon", "start"}, args...)...)
			if res.code != wantUsage || !strings.Contains(res.stderr, "usage: exactl daemon start") {
				t.Fatalf("code=%d stderr=%q", res.code, res.stderr)
			}
		})
	}
}

// assertChildExitFailsFast starts a daemon that refuses its planning image after the config loads.
func assertChildExitFailsFast(t *testing.T, binary string) {
	t.Helper()
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, badPlanImageConfig)
	// The wait must end on the child's exit, so the readiness limit is never the reason it returns.
	res := runExactl(t, binary, "daemon", "start", "--config", cfgPath, "--ready-timeout", "3600")
	record := startFailure(t, res.stderr)
	if res.code != wantInvalid || res.stdout != "" || record.Reason != "daemon_exited_before_ready" {
		t.Fatalf("code=%d stdout=%q record=%+v", res.code, res.stdout, record)
	}
	logData, err := os.ReadFile(record.Log)
	if err != nil || !strings.Contains(string(logData), "plan_image_invalid") {
		t.Fatalf("daemon.log %q (%v) lacks the child's refusal", logData, err)
	}
}

// assertRefusedConfigSpawnsNothing checks that a config that does not load fails before any child starts.
func assertRefusedConfigSpawnsNothing(t *testing.T, binary string) {
	t.Helper()
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "not toml [[\n")
	res := runExactl(t, binary, "daemon", "start", "--config", cfgPath)
	record := startFailure(t, res.stderr)
	if res.code != wantInvalid || record.Reason == "" || record.Log != "" {
		t.Fatalf("code=%d record=%+v", res.code, record)
	}
	if _, err := os.Stat(filepath.Join(root, ".exa")); !os.IsNotExist(err) {
		t.Fatalf("a refused config created the runtime directory: %v", err)
	}
}

// foreignDaemonStub is an exaix stand-in that records its PID, starts the real daemon as a separate
// process, and then never becomes ready itself.
func foreignDaemonStub(t *testing.T, realBinary string) (stub, pidFile string) {
	t.Helper()
	dir := t.TempDir()
	if err := linkOrCopy(sharedBinary(t), filepath.Join(dir, controllerProgram)); err != nil {
		t.Fatal(err)
	}
	pidFile = filepath.Join(dir, "stub.pid")
	body := "#!/bin/sh\n" +
		"echo $$ > '" + pidFile + "'\n" +
		"'" + realBinary + "' daemon --config \"$3\" > '" + filepath.Join(dir, "foreign.log") + "' 2>&1 &\n" +
		"exec sleep infinity\n"
	stub = filepath.Join(dir, runtimeProgram)
	if err := os.WriteFile(stub, []byte(body), stubScriptMode); err != nil {
		t.Fatal(err)
	}
	return stub, pidFile
}

func TestDaemonStartIgnoresAnotherInstancesReadyRow(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, plainDaemonConfig)
	journalPath := filepath.Join(root, ".exa", "journal.db")
	stopOnCleanup(t, binary, cfgPath)

	_, staleInstance := startDaemon(t, binary, cfgPath)
	if res := runExactl(t, binary, "daemon", "stop", "--config", cfgPath); res.code != wantOK {
		t.Fatalf("stop: code=%d stderr=%q", res.code, res.stderr)
	}
	head := journalHead(t, journalPath)

	stub, pidFile := foreignDaemonStub(t, binary)
	res := runExactl(t, stub, "daemon", "start", "--config", cfgPath, "--ready-timeout", "1")
	record := startFailure(t, res.stderr)
	if res.code != wantReadyTimeout || res.stdout != "" || record.Reason != "ready_timeout" {
		t.Fatalf("code=%d stdout=%q record=%+v", res.code, res.stdout, record)
	}
	pidText, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	stubPID, err := strconv.Atoi(strings.TrimSpace(string(pidText)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(stubPID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the timed-out child %d still exists: %v", stubPID, err)
	}

	since := strconv.FormatInt(head, 10)
	if wait := runExactl(t, binary, "log", "wait", "--db", journalPath, "--event", daemon.EventDaemonReady,
		"--since-rowid", since); wait.code != wantOK {
		t.Fatalf("the unrelated daemon never became ready: code=%d stderr=%q", wait.code, wait.stderr)
	}
	status := decodeStatusJSON(t, runExactl(t, binary, "daemon", "status", "--config", cfgPath, "-o", "json").stdout)
	if status.Status != daemon.WireStatusRunning || status.PID == nil || *status.PID == stubPID ||
		status.InstanceID == nil || *status.InstanceID == staleInstance {
		t.Fatalf("the unrelated daemon is not reachable after the timeout: %+v", status)
	}
}

// scriptedProbe answers the readiness probes from fixed sequences.
type scriptedProbe struct {
	ready      []bool
	statuses   []daemon.StatusSnapshot
	known      map[string]bool
	readyCalls int
	calls      int
}

func (p *scriptedProbe) readyAfter(_ context.Context, _ int64) (bool, error) {
	ready := p.ready[min(p.readyCalls, len(p.ready)-1)]
	p.readyCalls++
	return ready, nil
}

func (p *scriptedProbe) status(_ context.Context) (daemon.StatusSnapshot, bool, error) {
	snap := p.statuses[min(p.calls, len(p.statuses)-1)]
	p.calls++
	return snap, true, nil
}

func (p *scriptedProbe) instanceReady(_ context.Context, instanceID string) (bool, error) {
	return p.known[instanceID], nil
}

func runningSnapshot(pid int, instanceID string) daemon.StatusSnapshot {
	return daemon.StatusSnapshot{Status: daemon.WireStatusRunning, PID: &pid, InstanceID: &instanceID}
}

func TestDaemonStartWaitAcceptsOnlyItsOwnChild(t *testing.T) {
	const own, foreign = 42, 77
	probe := &scriptedProbe{
		ready: []bool{false, true},
		statuses: []daemon.StatusSnapshot{
			{Status: daemon.WireStatusStarting},
			runningSnapshot(foreign, "foreign"),
			runningSnapshot(own, "unjournaled"),
			runningSnapshot(own, "own"),
		},
		known: map[string]bool{"foreign": true, "own": true},
	}
	pauses := 0
	count := func(context.Context, <-chan struct{}) { pauses++ }
	wait := readyWait{probe: probe, pid: own, exited: make(chan struct{}), pause: count}
	snap, err := wait.run(t.Context())
	if err != nil || *snap.PID != own || *snap.InstanceID != "own" {
		t.Fatalf("run = %+v, %v; want the own child", snap, err)
	}
	if pauses != len(probe.statuses) {
		t.Fatalf("pauses = %d, want one before readiness and one after each rejected answer", pauses)
	}
}

func TestDaemonStartWaitStopsOnExitAndCancel(t *testing.T) {
	t.Parallel()
	never := &scriptedProbe{ready: []bool{false}, statuses: []daemon.StatusSnapshot{{}}}
	exited := make(chan struct{})
	close(exited)
	wait := readyWait{probe: never, pid: 1, exited: exited, pause: func(context.Context, <-chan struct{}) {}}
	if _, err := wait.run(t.Context()); !errors.Is(err, errExitedBeforeReady) {
		t.Fatalf("exited child: err = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	wait.exited = make(chan struct{})
	if _, err := wait.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait: err = %v", err)
	}
}
