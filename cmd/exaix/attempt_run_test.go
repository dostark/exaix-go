//go:build linux

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	attemptRunImage = "registry.example/worker@sha256:" +
		"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	fakePodmanName    = "podman"
	fakeWorkerRuns    = "worker-runs"
	fakeTamperSwitch  = "tamper"
	fakeHangSwitch    = "hang"
	cgoEnabled        = "1"
	attemptRowsPrefix = "attempt."
	processExitProbe  = 250 * time.Millisecond

	// The stop timeout is above the longest drain that the daemon allows while an attempt runs.
	daemonStopMargin  = 5 * time.Second
	daemonStopTimeout = daemonDrainLimit + attempt.DefaultCleanupTimeout +
		daemon.ProviderTerminalAuditBudget + daemonStopMargin
)

// fakePodmanScript passes every qualification probe by matching the probe script text.
// As the worker it records the run, plants a link in /staging when the tamper switch exists, and exits 1.
// The hang switch makes the worker wait until the daemon cancels it.
// The execute-step branch accepts the fifth /work mount and forwards to the agent wrapper.
const fakePodmanScript = `#!/bin/sh
PATH=/usr/bin:/bin
export PATH
dir=$(dirname "$0")
worker_args() {
	case " $* " in
	*" --userns=keep-id"*|*" keep-id:"*)
		printf 'keep_id_refused\n' >&2
		exit 125 ;;
	esac
	network= seccomp= assets= staging= socket= agent= envfile= mounts=0
	while [ "$#" -gt 3 ]; do
		case "$1" in
		--network=none) network=none ;;
		--security-opt=seccomp=*) seccomp=${1#--security-opt=seccomp=} ;;
		--env-file) shift; envfile=$1 ;;
		--mount) mounts=$((mounts + 1)) ;;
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
	[ "$network" = none ] && [ "$mounts" -eq 4 ] && [ "$agent" = "$dir/exaix" ] &&
		[ -n "$seccomp" ] && [ -f "$seccomp" ] && [ "${seccomp##*/}" = seccomp.json ] &&
		[ -d "$assets" ] && [ -d "$staging" ] && [ -S "$socket" ] && [ -f "$envfile" ] ||
		{ printf 'worker_args_refused\n' >&2; exit 125; }
	printf 'worker\n' >> "$dir/worker-runs"
}
execute_step_args() {
	case " $* " in
	*" --userns=keep-id"*|*" keep-id:"*)
		printf 'keep_id_refused\n' >&2
		exit 125 ;;
	esac
	network= seccomp= assets= staging= work= socket= agent= envfile= mounts=0
	while [ "$#" -gt 3 ]; do
		case "$1" in
		--network=none) network=none ;;
		--security-opt=seccomp=*) seccomp=${1#--security-opt=seccomp=} ;;
		--env-file) shift; envfile=$1 ;;
		--mount) mounts=$((mounts + 1)) ;;
		type=bind,source=*,target=/assets,readonly)
			assets=${1#type=bind,source=}; assets=${assets%,target=/assets,readonly} ;;
		type=bind,source=*,target=/staging)
			staging=${1#type=bind,source=}; staging=${staging%,target=/staging} ;;
		type=bind,source=*,target=/work)
			work=${1#type=bind,source=}; work=${work%,target=/work} ;;
		type=bind,source=*,target=/run/exaix/worker.sock)
			socket=${1#type=bind,source=}; socket=${socket%,target=/run/exaix/worker.sock} ;;
		type=bind,source=*,target=/opt/exaix/bin/exaix,readonly)
			agent=${1#type=bind,source=}; agent=${agent%,target=/opt/exaix/bin/exaix,readonly} ;;
		esac
		shift
	done
	[ "$network" = none ] && [ "$mounts" -eq 5 ] && [ "$agent" = "$dir/exaix" ] &&
		[ -n "$seccomp" ] && [ -f "$seccomp" ] && [ "${seccomp##*/}" = seccomp.json ] &&
		[ -d "$assets" ] && [ -d "$staging" ] && [ -d "$work" ] &&
		[ -S "$socket" ] && [ -f "$envfile" ] ||
		{ printf 'worker_args_refused\n' >&2; exit 125; }
}
case "$1" in
info)
	printf '%s\n' '{"version":{"Version":"5.0.0"},"host":{"os":"linux","arch":"amd64","kernel":"6.6",` +
	`"cgroupVersion":"v2","security":{"rootless":true,"seccompEnabled":true}}}'
	exit 0 ;;
inspect)
	printf 'Error: no such container\n' >&2
	exit 125 ;;
rm)
	printf 'rm %s\n' "$*" >> "$dir/rm-runs"
	if [ -f "$dir/block-reclaim" ]; then
		printf 'blocked\n' > "$dir/reclaim-signal"
		command -v timeout >/dev/null 2>&1 || {
			printf 'reclaim_timeout_missing\n' >&2
			exit 125
		}
		timeout 15 head -n 1 "$dir/reclaim-release" >/dev/null 2>&1 || {
			printf 'reclaim_release_failed\n' >&2
			exit 125
		}
	fi
	exit 0 ;;
unshare)
	printf '%s\n' "$*" >> "$dir/unshare-runs"
	case "$*" in *" -printf "*) printf 'end\0' ;; esac
	exit 0 ;;
run) ;;
*)
	exit 125 ;;
esac
case "$*" in
*"/opt/exaix/bin/exaix agent execute-step"*)
	execute_step_args "$@"
	exec "$dir/run-execute-step-agent" "$@" ;;
*"/opt/exaix/bin/exaix agent complete"*)
	worker_args "$@"
	exec "$dir/run-completion-agent" "$@" ;;
*"/opt/exaix/bin/exaix agent plan"*)
	worker_args "$@"
	exec "$dir/run-plan-agent" "$@" ;;
*"/opt/exaix/bin/exaix agent probe"*)
	worker_args "$@"
	staging=""
	for arg in "$@"; do
		case "$arg" in
		type=bind,source=*,target=/staging)
			staging=${arg#type=bind,source=}
			staging=${staging%,target=/staging} ;;
		esac
	done
	if [ -f "$dir/tamper" ]; then ln -s /etc/passwd "$staging/escape"; fi
	if [ -f "$dir/hang" ]; then exec sleep 60; fi
	exit 1 ;;
*exaix-ro-probe*) exit 1 ;;
*/dev/tcp/*) exit 1 ;;
*clean*) printf 'clean\n'; exit 0 ;;
*/proc/self/status*)
	printf 'CapEff:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t2\n'
	exit 0 ;;
*EXAIX_READY*)
	printf 'EXAIX_READY\n'
	exec sleep 60 ;;
*exaix-probe*) printf 'ok\n'; exit 0 ;;
esac
exit 1
`

type attemptRunJSON struct {
	AttemptID   string                      `json:"attempt_id"`
	Category    string                      `json:"category"`
	Reason      string                      `json:"reason"`
	StagedFiles int                         `json:"staged_files"`
	StagedBytes int64                       `json:"staged_bytes"`
	KeptDir     string                      `json:"kept_dir"`
	TraceID     string                      `json:"trace_id"`
	Completion  *attempt.ProviderCompletion `json:"completion"`
}

type attemptDaemon struct {
	binary, config, journal string
	startup                 []daemonLogLine
	logs                    *strings.Builder
	stop                    func()
	proc                    *exec.Cmd
	drained                 <-chan struct{}
}

func startAttemptDaemon(t *testing.T, withPodman bool) attemptDaemon {
	t.Helper()
	binary := buildFakeOCIBinary(t)
	if withPodman {
		script := filepath.Join(filepath.Dir(binary), fakePodmanName)
		if err := os.WriteFile(script, []byte(fakePodmanScript), fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	return startAttemptDaemonAt(t, binary, shortTempDir(t))
}

// startAttemptDaemonAt starts the daemon of binary on a workspace root and waits for daemon.ready.
func startAttemptDaemonAt(t *testing.T, binary, root string) attemptDaemon {
	t.Helper()
	return startAttemptDaemonConfig(t, binary, root, "[system]\nroot = \".\"\n")
}

func startAttemptDaemonConfig(t *testing.T, binary, root, config string) attemptDaemon {
	t.Helper()
	return startAttemptDaemonEnvSince(t, nil, binary, root, config, 0)
}

// startAttemptDaemonEnvSince starts the daemon with env and waits for its daemon.ready row after sinceRowID.
// A nil env is the environment of the test.
func startAttemptDaemonEnvSince(
	t *testing.T, env []string, binary, root, config string, sinceRowID int64,
) attemptDaemon {
	t.Helper()
	cfg := writeDaemonConfig(t, root, config)
	proc, scanner := startDaemonProcessEnv(t, env, binary, "--config", cfg)
	startup := waitForDaemonStarting(t, scanner)
	if len(startup) == 0 {
		t.Fatal("daemon did not log its startup")
	}
	journal := filepath.Join(root, ".exa", "journal.db")
	ready := runExactl(t, binary, "log", "wait", "--db", journal, "--event", "daemon.ready",
		"--since-rowid", strconv.FormatInt(sinceRowID, 10), "--timeout", "10")
	if ready.code != wantOK {
		t.Fatalf("daemon readiness wait: %+v", ready)
	}
	logs := new(strings.Builder)
	var logsMu sync.Mutex
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for scanner.Scan() {
			logsMu.Lock()
			logs.WriteString(scanner.Text())
			logs.WriteByte('\n')
			logsMu.Unlock()
		}
	}()
	var stopOnce sync.Once
	return attemptDaemon{
		binary: binary, config: cfg, journal: journal, startup: startup, logs: logs,
		proc: proc, drained: drained,
		stop: func() {
			stopOnce.Do(func() { stopAttemptDaemon(t, proc, drained) })
		},
	}
}

// stopAttemptDaemon asks the daemon to stop, then bounds both the exit wait and the log drain.
func stopAttemptDaemon(t *testing.T, proc *exec.Cmd, drained <-chan struct{}) {
	t.Helper()
	if proc.Process == nil {
		return
	}
	_ = proc.Process.Signal(syscall.SIGTERM)
	waited := make(chan struct{})
	go func() {
		_ = proc.Wait()
		close(waited)
	}()
	if !waitForClose(waited) {
		t.Errorf("daemon did not stop within %s", daemonStopTimeout)
		_ = proc.Process.Kill()
		_ = waitForClose(waited)
	}
	if drained != nil && !waitForClose(drained) {
		t.Errorf("daemon log did not close within %s", daemonStopTimeout)
	}
}

func waitForClose(done <-chan struct{}) bool {
	timer := time.NewTimer(daemonStopTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

type descendantProcess struct {
	pid   int
	pgid  int
	start uint64
}

type procStat struct {
	ppid  int
	pgid  int
	start uint64
}

// readProcStat returns the process identity fields from the Linux proc tree.
func readProcStat(pid int) (procStat, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, false
	}
	return parseProcStat(raw)
}

func parseProcStat(raw []byte) (procStat, bool) {
	closeIndex := bytes.LastIndexByte(raw, ')')
	if closeIndex < 0 || closeIndex+1 >= len(raw) {
		return procStat{}, false
	}
	fields := strings.Fields(string(raw[closeIndex+1:]))
	// After the comm field, fields[0] is state (field 3), fields[1] ppid (4),
	// fields[2] pgrp (5), and fields[19] starttime (22).
	const (
		ppidField      = 1
		pgidField      = 2
		startTimeField = 19
	)
	if len(fields) <= startTimeField {
		return procStat{}, false
	}
	ppid, err := strconv.Atoi(fields[ppidField])
	if err != nil {
		return procStat{}, false
	}
	pgid, err := strconv.Atoi(fields[pgidField])
	if err != nil {
		return procStat{}, false
	}
	start, err := strconv.ParseUint(fields[startTimeField], 10, 64)
	if err != nil {
		return procStat{}, false
	}
	return procStat{ppid: ppid, pgid: pgid, start: start}, true
}

// processDescendants lists every live child of root with its process group and start time.
func processDescendants(root int) []descendantProcess {
	table := map[int]procStat{}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		pid, parseErr := strconv.Atoi(entry.Name())
		if parseErr != nil {
			continue
		}
		if stat, ok := readProcStat(pid); ok {
			table[pid] = stat
		}
	}
	pids := descendantPIDs(root, table)
	out := make([]descendantProcess, 0, len(pids))
	for _, pid := range pids {
		stat := table[pid]
		out = append(out, descendantProcess{pid: pid, pgid: stat.pgid, start: stat.start})
	}
	return out
}

func descendantPIDs(root int, table map[int]procStat) []int {
	var pids []int
	seen := map[int]bool{root: true}
	frontier := []int{root}
	for len(frontier) > 0 {
		parent := frontier[0]
		frontier = frontier[1:]
		for pid, stat := range table {
			if stat.ppid != parent || seen[pid] {
				continue
			}
			seen[pid] = true
			pids = append(pids, pid)
			frontier = append(frontier, pid)
		}
	}
	return pids
}

func sameProcessStart(pid int, wantStart uint64) bool {
	stat, ok := readProcStat(pid)
	return ok && stat.start == wantStart
}

// killVerifiedPID signals pid only while it is still the process with wantStart.
func killVerifiedPID(pid int, wantStart uint64, sig syscall.Signal) error {
	if !sameProcessStart(pid, wantStart) {
		return nil
	}
	err := syscall.Kill(pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// killVerifiedGroup signals process group pgid only while its leader is the process with leaderStart.
func killVerifiedGroup(pgid int, leaderStart uint64, sig syscall.Signal) error {
	if !sameProcessStart(pgid, leaderStart) {
		return nil
	}
	err := syscall.Kill(-pgid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func descendantGroups(descendants []descendantProcess, ownGroup int) map[int]uint64 {
	starts := make(map[int]uint64, len(descendants))
	for _, child := range descendants {
		starts[child.pid] = child.start
	}
	groups := map[int]uint64{}
	for _, child := range descendants {
		leaderStart, ok := starts[child.pgid]
		if child.pgid > 0 && child.pgid != ownGroup && ok {
			groups[child.pgid] = leaderStart
		}
	}
	return groups
}

func killDescendants(descendants []descendantProcess, ownGroup int) []error {
	var killErrors []error
	for pgid, leaderStart := range descendantGroups(descendants, ownGroup) {
		if err := killVerifiedGroup(pgid, leaderStart, syscall.SIGKILL); err != nil {
			killErrors = append(killErrors, fmt.Errorf("kill process group %d: %w", pgid, err))
		}
	}
	for _, child := range descendants {
		if err := killVerifiedPID(child.pid, child.start, syscall.SIGKILL); err != nil {
			killErrors = append(killErrors, fmt.Errorf("kill descendant %d: %w", child.pid, err))
		}
	}
	return killErrors
}

// kill terminates the daemon abruptly without a stop drain, as a host crash would.
// It kills the daemon first to stop new children, then kills every recorded descendant
// process group and process after a start time check, so no unrelated reused PID is signalled.
func (d attemptDaemon) kill(t *testing.T) {
	t.Helper()
	if d.proc == nil || d.proc.Process == nil {
		t.Fatal("daemon process is unavailable")
	}
	descendants := processDescendants(d.proc.Process.Pid)
	var killErrors []error
	if err := d.proc.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		killErrors = append(killErrors, fmt.Errorf("kill daemon: %w", err))
	}
	killErrors = append(killErrors, killDescendants(descendants, syscall.Getpgrp())...)
	_ = d.proc.Wait()
	if d.drained != nil {
		_ = waitForClose(d.drained)
	}
	if len(killErrors) > 0 {
		t.Errorf("kill daemon: %v", errors.Join(killErrors...))
	}
}

func TestKillVerifiedProcessRejectsDifferentStartTime(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var waitErr error
	waited := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(waited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-waited
	})
	stat, ok := readProcStat(cmd.Process.Pid)
	if !ok || stat.start == 0 {
		t.Fatalf("readProcStat(%d) = %+v, ok=%v, want a start time", cmd.Process.Pid, stat, ok)
	}
	if sameProcessStart(cmd.Process.Pid, stat.start+1) {
		t.Fatalf("sameProcessStart(%d, %d) = true, want false", cmd.Process.Pid, stat.start+1)
	}
	if err := killVerifiedPID(cmd.Process.Pid, stat.start+1, syscall.SIGKILL); err != nil {
		t.Fatalf("killVerifiedPID with another start time = %v, want nil", err)
	}
	if err := killVerifiedGroup(cmd.Process.Pid, stat.start+1, syscall.SIGKILL); err != nil {
		t.Fatalf("killVerifiedGroup with another start time = %v, want nil", err)
	}
	probe := time.NewTimer(processExitProbe)
	defer probe.Stop()
	select {
	case <-waited:
		t.Fatalf("process %d exited after another start time: %v", cmd.Process.Pid, waitErr)
	case <-probe.C:
	}
	if err := killVerifiedGroup(cmd.Process.Pid, stat.start, syscall.SIGKILL); err != nil {
		t.Fatalf("killVerifiedGroup with the same start time = %v, want nil", err)
	}
	<-waited
	if waitErr == nil {
		t.Fatalf("process %d exit = nil, want SIGKILL", cmd.Process.Pid)
	}
}

func (d attemptDaemon) run(t *testing.T, args ...string) result {
	t.Helper()
	return runExactl(t, d.binary, append([]string{"attempt", "run", "--config", d.config}, args...)...)
}

func (d attemptDaemon) attemptRows(t *testing.T) []daemonActivityRow {
	t.Helper()
	var rows []daemonActivityRow
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if strings.HasPrefix(row.ActionType, attemptRowsPrefix) {
			rows = append(rows, row)
		}
	}
	return rows
}

func (d attemptDaemon) workerRuns(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(d.binary), fakeWorkerRuns))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

func (d attemptDaemon) workerIsolation(t *testing.T) string {
	t.Helper()
	status := runExactl(t, d.binary, "daemon", "status", "--config", d.config, "-o", "json")
	snap := decodeStatusJSON(t, status.stdout)
	if snap.Capabilities == nil {
		t.Fatalf("status has no capabilities: %+v", status)
	}
	return snap.Capabilities.WorkerIsolation
}

func decodeAttemptRunJSON(t *testing.T, got result) attemptRunJSON {
	t.Helper()
	var out attemptRunJSON
	if err := json.Unmarshal([]byte(got.stdout), &out); err != nil {
		t.Fatalf("attempt run JSON: %v (%+v)", err, got)
	}
	return out
}

func actionsOf(rows []daemonActivityRow) []string {
	actions := make([]string, 0, len(rows))
	for _, row := range rows {
		actions = append(actions, row.ActionType)
	}
	return actions
}

// removeKeptAttempt gives the owner write access to every directory, then removes the kept tree. The user namespace
// of Podman removes a tree that still belongs to the user of a real worker container.
func removeKeptAttempt(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(path, fakeOCIDirMode)
		}
		return nil
	})
	err := os.RemoveAll(dir)
	podman, found := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if errors.Is(err, fs.ErrPermission) && found {
		// t.Context is canceled before cleanups run.
		// #nosec G204 -- The binary resolves from the trusted system directories.
		remove := exec.CommandContext(context.WithoutCancel(t.Context()), podman, "unshare", "rm", "-rf", "--", dir)
		err = remove.Run()
	}
	if err != nil {
		t.Errorf("remove %s: %v", dir, err)
	}
}

func TestTaggedProgramsShareOneBuild(t *testing.T) {
	t.Parallel()
	first := buildFakeOCIBinary(t)
	second := buildFakeOCIBinary(t)
	if filepath.Dir(first) == filepath.Dir(second) {
		t.Fatalf("two tests got the same directory %s", filepath.Dir(first))
	}
	want, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{second, filepath.Join(filepath.Dir(second), controllerProgram)} {
		got, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(want, got) {
			t.Fatalf("%s is a separate build of %s", path, first)
		}
		dir, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if dir.Mode().Perm() != fakeOCIDirMode {
			t.Fatalf("%s mode = %v, want %v", filepath.Dir(path), dir.Mode().Perm(), os.FileMode(fakeOCIDirMode))
		}
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestAttemptRunUsageAndExitCodes(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "absent.toml")
	base := []string{"attempt", "run", "--config", missing}
	usage := map[string][]string{
		"no image":       {},
		"unpinned image": {"--image", "registry.example/worker:latest"},
		"unknown lang":   {"--image", attemptRunImage, "--lang", "rust"},
		"unknown task":   {"--image", attemptRunImage, "--task", "build"},
		"timeout below":  {"--image", attemptRunImage, "--timeout", "4s"},
		"timeout above":  {"--image", attemptRunImage, "--timeout", "601s"},
		"bad timeout":    {"--image", attemptRunImage, "--timeout", "soon"},
		"unknown flag":   {"--image", attemptRunImage, "--portal", "docs"},
		"bad output":     {"--image", attemptRunImage, "-o", "yaml"},
		"repeated image": {"--image", attemptRunImage, "--image", attemptRunImage},
		"missing value":  {"--image", attemptRunImage, "--role"},
	}
	for name, args := range usage {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := runController(append(base, args...), &stdout, &stderr)
			if code != exitUsage || !strings.Contains(stderr.String(), attemptRunSyntax) || stdout.Len() != 0 {
				t.Fatalf("code=%d stdout=%q stderr=%q, want usage", code, stdout.String(), stderr.String())
			}
		})
	}
	var stdout, stderr bytes.Buffer
	valid := slices.Concat(base, []string{
		"--image", attemptRunImage, "--task", "probe", "--role", "coder", "--lang", "go",
		"--timeout", "90s", "-o", "json",
	})
	if code := runController(valid, &stdout, &stderr); code != exitFailure {
		t.Fatalf("valid options with a missing config: code=%d stderr=%q, want 1", code, stderr.String())
	}
	if !strings.Contains(controllerUsage, attemptRunSyntax) {
		t.Fatal("controller usage does not list exactl attempt run")
	}
}

func TestAttemptRunRefusedWithoutWorkerIsolation(t *testing.T) {
	t.Parallel()
	d := startAttemptDaemon(t, false)
	defer d.stop()
	if got := d.workerIsolation(t); got != daemon.ControlUnavailable {
		t.Fatalf("worker_isolation = %q, want %q", got, daemon.ControlUnavailable)
	}
	got := d.run(t, "--image", attemptRunImage, "-o", "json")
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Category != daemon.AttemptCategoryRefused ||
		out.Reason != daemon.AttemptReasonIsolationUnavailable ||
		!strings.Contains(got.stderr, daemon.AttemptReasonIsolationUnavailable) {
		t.Fatalf("attempt run = %+v (%+v), want refused worker_isolation_unavailable", got, out)
	}
	if out.TraceID == "" {
		t.Fatalf("attempt run = %+v, want a trace ID", out)
	}
	assertAttemptRows(t, d.attemptRows(t), []string{daemon.EventAttemptRefused}, out)
}

func TestAttemptRunJournalsLifecycleThroughDaemon(t *testing.T) {
	t.Parallel()
	d := startAttemptDaemon(t, true)
	defer d.stop()
	if got := d.workerIsolation(t); got != daemon.ControlEnabled {
		t.Fatalf("worker_isolation = %q, want %q", got, daemon.ControlEnabled)
	}
	got := d.run(t, "--image", attemptRunImage, "--timeout", "30s", "-o", "json")
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Category != daemon.AttemptCategoryFailed || out.AttemptID == "" ||
		out.TraceID == "" || out.KeptDir != "" {
		t.Fatalf("attempt run = %+v (%+v), want a failed worker exit", got, out)
	}
	want := []string{daemon.EventAttemptQualified, daemon.EventAttemptStarted, daemon.EventAttemptFinished}
	assertAttemptRows(t, d.attemptRows(t), want, out)
	if runs := d.workerRuns(t); runs != 1 {
		t.Fatalf("worker runs = %d, want 1", runs)
	}

	withheld := d.runWithJournalLocked(t)
	if withheld.code != exitFailure || !strings.Contains(withheld.stderr, daemon.AttemptReasonJournalUnavailable) {
		t.Fatalf("attempt run with a locked journal = %+v, want journal_unavailable", withheld)
	}
	if runs := d.workerRuns(t); runs != 1 {
		t.Fatalf("worker runs = %d after a failed attempt.started append, want 1", runs)
	}
	if after := actionsOf(d.attemptRows(t)); len(after) != len(want) {
		t.Fatalf("attempt rows after the withheld run = %v, want %v", after, want)
	}
}

func readFakeOCILog(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func assertFakeOCILifecycle(t *testing.T, d attemptDaemon) {
	t.Helper()
	dir := filepath.Dir(d.binary)
	unshare := readFakeOCILog(t, filepath.Join(dir, "unshare-runs"))
	if len(unshare) != 3 {
		t.Fatalf("unshare calls = %v, want handover, inspection and reclaim", unshare)
	}
	if !strings.Contains(unshare[0], "chown") || !strings.Contains(unshare[0], "65532:65532") {
		t.Fatalf("handover argv = %q, want chown to 65532:65532", unshare[0])
	}
	if !strings.Contains(unshare[1], "find") || !strings.Contains(unshare[1], "-printf") {
		t.Fatalf("inspection argv = %q, want trusted find ownership query", unshare[1])
	}
	if !strings.Contains(unshare[2], "chown") || !strings.Contains(unshare[2], "0:0") {
		t.Fatalf("reclaim argv = %q, want chown to 0:0", unshare[2])
	}
	if runs := d.workerRuns(t); runs != 1 {
		t.Fatalf("worker runs = %d, want 1", runs)
	}
}

func TestFakeOCIHarnessesUseWorkerLifecycle(t *testing.T) {
	t.Run("probe", func(t *testing.T) {
		d := startAttemptDaemon(t, true)
		defer d.stop()
		got := d.run(t, "--image", attemptRunImage, "-o", "json")
		out := decodeAttemptRunJSON(t, got)
		if got.code != exitFailure || out.Category != daemon.AttemptCategoryFailed {
			t.Fatalf("probe = %+v (%+v), want failed worker exit", got, out)
		}
		assertFakeOCILifecycle(t, d)
	})
}

// assertAttemptRows checks the row actions, the one trace ID and the attempt.started target.
func assertAttemptRows(t *testing.T, rows []daemonActivityRow, want []string, out attemptRunJSON) {
	t.Helper()
	if actions := actionsOf(rows); !slices.Equal(actions, want) {
		t.Fatalf("attempt rows = %v, want %v", actions, want)
	}
	for _, row := range rows {
		if row.TraceID != out.TraceID {
			t.Fatalf("row %s trace = %q, want %q", row.ActionType, row.TraceID, out.TraceID)
		}
		if row.ActionType == daemon.EventAttemptStarted && (row.Target == nil || *row.Target != out.AttemptID) {
			t.Fatalf("attempt.started target = %v, want %q", row.Target, out.AttemptID)
		}
	}
}

// runWithJournalLocked holds the journal write lock while one attempt runs.
func (d attemptDaemon) runWithJournalLocked(t *testing.T) result {
	t.Helper()
	holder, err := sql.Open("sqlite", d.journal)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close() }()
	conn, err := holder.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	got := d.run(t, "--image", attemptRunImage)
	if _, err := conn.ExecContext(t.Context(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAttemptRunQuarantinesTamperedStaging(t *testing.T) {
	t.Parallel()
	d := startAttemptDaemon(t, true)
	defer d.stop()
	tamper := filepath.Join(filepath.Dir(d.binary), fakeTamperSwitch)
	if err := os.WriteFile(tamper, nil, fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
	got := d.run(t, "--image", attemptRunImage, "-o", "json")
	out := decodeAttemptRunJSON(t, got)
	if out.KeptDir != "" {
		defer removeKeptAttempt(t, out.KeptDir)
	}
	if got.code != exitFailure || out.Category != daemon.AttemptCategoryQuarantined ||
		out.Reason != daemon.AttemptReasonStagingViolation || out.KeptDir == "" {
		t.Fatalf("attempt run = %+v (%+v), want quarantined with kept_dir", got, out)
	}
	assertQuarantined(t, d, out)
	text := d.run(t, "--image", attemptRunImage)
	if keptLine := attemptKeptLine(text.stdout); keptLine != "" {
		defer removeKeptAttempt(t, strings.TrimPrefix(keptLine, attemptKeptLabel))
	}
	if text.code != exitFailure || attemptKeptLine(text.stdout) == "" {
		t.Fatalf("text output = %+v, want a kept_dir line", text)
	}
}

// assertQuarantined checks the kept tree and the attempt.quarantined row.
func assertQuarantined(t *testing.T, d attemptDaemon, out attemptRunJSON) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(out.KeptDir, "staging", "escape")); err != nil {
		t.Fatalf("kept staging lost the planted link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(out.KeptDir, "token.env")); !os.IsNotExist(err) {
		t.Fatalf("kept directory still holds token.env: %v", err)
	}
	rows := d.attemptRows(t)
	last := rows[len(rows)-1]
	if last.ActionType != daemon.EventAttemptQuarantined || last.TraceID != out.TraceID ||
		!strings.Contains(last.Payload, daemon.AttemptReasonStagingViolation) ||
		strings.Contains(last.Payload, out.KeptDir) {
		t.Fatalf("last attempt row = %+v, want attempt.quarantined without the host path", last)
	}
}

func attemptKeptLine(stdout string) string {
	for line := range strings.SplitSeq(stdout, "\n") {
		if strings.HasPrefix(line, attemptKeptLabel) {
			return line
		}
	}
	return ""
}

// keptDirPlaceholder stands for the Kept: path in the documented recovery commands.
const keptDirPlaceholder = "'<kept_dir>'"

// documentedRecoveryCommands are the quarantine recovery commands of docs/attempt-isolation.md.
func documentedRecoveryCommands() []string {
	return []string{
		"find " + keptDirPlaceholder + " -type l",
		"chmod -R u+rwX " + keptDirPlaceholder,
		"rm -rf " + keptDirPlaceholder,
	}
}

// attemptIDPlaceholder stands for the Attempt: ID in the documented container removal.
const attemptIDPlaceholder = "<attempt_id>"

// documentedContainerRemoval removes the container of an attempt that a lost backend quarantined.
const documentedContainerRemoval = "podman rm -f exaix-attempt-" + attemptIDPlaceholder

// documentedStaticBuild is the build line that the README and the attempt guide give for program.
func documentedStaticBuild(program string) string {
	return "CGO_ENABLED=0 go build -o " + program + " ./cmd/exaix"
}

const (
	daemonTempPlaceholder = "<daemon-tmpdir>"
	keptNamePlaceholder   = "<kept-name>"
	// The export selects the temporary directory for the cleanup commands.
	documentedTempDirExport = `TMPDIR='` + daemonTempPlaceholder +
		`'; export TMPDIR="$(readlink -e "${TMPDIR:?}")"; echo "${TMPDIR:?}"`
	// The search selects the attempt directories below TMPDIR, except one kept name.
	orphanAttemptDirs = `find "${TMPDIR:?}" -mindepth 1 -maxdepth 1 -type d -name 'exaix-attempt-*' ! -name '` +
		keptNamePlaceholder + `'`
)

// documentedOrphanCommands list, unlock and remove the attempt directories that a stopped daemon left.
func documentedOrphanCommands() []string {
	return []string{
		orphanAttemptDirs,
		orphanAttemptDirs + " -exec chmod -R u+rwX {} +",
		orphanAttemptDirs + " -exec rm -rf {} +",
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestAttemptRunDocumentedCommands(t *testing.T) {
	t.Parallel()
	refusedLine := attemptRunErrPrefix + daemon.AttemptCategoryRefused + ": " + daemon.AttemptReasonIsolationUnavailable
	quarantinedLine := attemptRunErrPrefix + daemon.AttemptCategoryQuarantined + ": " +
		daemon.AttemptReasonStagingViolation
	notRunningLine := daemonControlErrPrefix + daemonhost.ErrNotRunning.Error()

	release := buildBinary(t)
	cfg := writeDaemonConfig(t, shortTempDir(t), "[system]\nroot = \".\"\n")
	for _, tc := range []documentedCommandCase{
		{
			name:           "documented usage on an unpinned image",
			args:           []string{"attempt", "run", "--image", "alpine:3.21"},
			wantExit:       exitUsage,
			wantStderrSubs: []string{attemptRunSyntax},
		},
		{
			name:           "documented refusal without a running daemon",
			args:           []string{"attempt", "run", "--config", cfg, "--image", attemptRunImage},
			wantExit:       exitFailure,
			wantStderrSubs: []string{notRunningLine},
		},
	} {
		t.Run(tc.name, func(t *testing.T) { runDocumentedCommandCase(t, release, tc) })
	}
	t.Run("documented refusal without worker isolation", func(t *testing.T) {
		d := startAttemptDaemon(t, false)
		defer d.stop()
		got := d.run(t, "--image", attemptRunImage)
		if got.code != exitFailure || !strings.Contains(got.stdout, "Category: refused") ||
			!strings.Contains(got.stderr, refusedLine) {
			t.Fatalf("attempt run = %+v, want the documented refusal", got)
		}
	})
	t.Run("documented quarantine recovery", func(t *testing.T) {
		replayQuarantineRecovery(t, quarantinedLine)
	})
	t.Run("documented static build", replayStaticBuild)
	t.Run("documented orphan cleanup", func(t *testing.T) {
		assertOrphanCommandsDocumented(t)
		for _, parent := range []string{"tmp", "exaix-attempt-parent"} {
			t.Run(parent, func(t *testing.T) { replayOrphanCleanup(t, parent) })
		}
		t.Run("no directory", refuseOrphanCleanupWithoutDirectory)
	})
}

// replayStaticBuild runs the documented build line into a temporary directory and checks the result is static.
func replayStaticBuild(t *testing.T) {
	out := filepath.Join(t.TempDir(), runtimeProgram)
	line := strings.Replace(documentedStaticBuild(runtimeProgram), "-o "+runtimeProgram, "-o "+out, 1)
	build := exec.CommandContext(t.Context(), "sh", "-c", line)
	build.Dir = filepath.Join("..", "..")
	build.Env = append(os.Environ(), "GOWORK=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", line, err, output)
	}
	if !staticExecutable(out) {
		t.Fatalf("%s built a dynamically linked program", line)
	}
}

// assertOrphanCommandsDocumented checks that the guide holds each cleanup command as one complete line.
func assertOrphanCommandsDocumented(t *testing.T) {
	t.Helper()
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "attempt-isolation.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range append(documentedOrphanCommands(), documentedTempDirExport) {
		if !strings.Contains(string(guide), "\n   "+command+"\n") {
			t.Errorf("the attempt guide lacks the command %q", command)
		}
	}
}

// replayOrphanCleanup runs the documented cleanup below parent with one locked orphan and one kept directory.
func replayOrphanCleanup(t *testing.T, parent string) {
	t.Helper()
	const keptName = "exaix-attempt-2222222222"
	tmp := filepath.Join(t.TempDir(), parent)
	orphan := filepath.Join(tmp, "exaix-attempt-1234567890")
	kept := filepath.Join(tmp, keptName)
	other := filepath.Join(tmp, "other")
	for _, dir := range []string{filepath.Join(orphan, "assets"), kept, other} {
		if err := os.MkdirAll(dir, fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(orphan, "assets"), probeReadOnlyMode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeKeptAttempt(t, orphan) })
	export := strings.Replace(documentedTempDirExport, daemonTempPlaceholder, tmp, 1)
	for i, command := range documentedOrphanCommands() {
		script := export + "\n" + strings.Replace(command, keptNamePlaceholder, keptName, 1)
		out, err := exec.CommandContext(t.Context(), "sh", "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
		if want := tmp + "\n" + orphan + "\n"; i == 0 && string(out) != want {
			t.Fatalf("listed %q, want only the orphan in %q", out, want)
		}
	}
	if _, err := os.Lstat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan after cleanup: %v", err)
	}
	for _, dir := range []string{kept, other} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("directory to keep after cleanup: %v", err)
		}
	}
}

// refuseOrphanCleanupWithoutDirectory checks that no command searches when TMPDIR names no directory.
func refuseOrphanCleanupWithoutDirectory(t *testing.T) {
	const (
		searched = "searched:"
		// The function replaces find, so a wrong command cannot reach the host temporary directory.
		stub = "find() { echo '" + searched + "' \"$@\"; }\n"
	)
	missing := filepath.Join(t.TempDir(), "missing")
	for name, setup := range map[string]string{
		"unset":             "unset TMPDIR",
		"empty":             "TMPDIR=",
		"exported empty":    strings.Replace(documentedTempDirExport, daemonTempPlaceholder, "", 1),
		"missing directory": strings.Replace(documentedTempDirExport, daemonTempPlaceholder, missing, 1),
	} {
		for _, command := range documentedOrphanCommands() {
			out, err := exec.CommandContext(t.Context(), "sh", "-c", stub+setup+"\n"+command).CombinedOutput()
			if err == nil || strings.Contains(string(out), searched) {
				t.Errorf("%s: %s = %v, %q, want an error and no search", name, command, err, out)
			}
		}
	}
}

// replayQuarantineRecovery quarantines one attempt, then runs the documented recovery commands on its Kept: path.
func replayQuarantineRecovery(t *testing.T, quarantinedLine string) {
	t.Helper()
	d := startAttemptDaemon(t, true)
	defer d.stop()
	if err := os.WriteFile(filepath.Join(filepath.Dir(d.binary), fakeTamperSwitch), nil, fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
	got := d.run(t, "--image", attemptRunImage)
	kept := strings.TrimPrefix(attemptKeptLine(got.stdout), attemptKeptLabel)
	if kept == "" || got.code != exitFailure || !strings.Contains(got.stderr, quarantinedLine) {
		t.Fatalf("attempt run = %+v, want the documented quarantine", got)
	}
	commands := documentedRecoveryCommands()
	outputs := make([]string, 0, len(commands))
	for _, command := range commands {
		argv := strings.Fields(command)
		for i, arg := range argv {
			if arg == keptDirPlaceholder {
				argv[i] = kept
			}
		}
		out, err := exec.CommandContext(t.Context(), argv[0], argv[1:]...).CombinedOutput()
		if err != nil {
			removeKeptAttempt(t, kept)
			t.Fatalf("%s: %v\n%s", command, err, out)
		}
		outputs = append(outputs, string(out))
	}
	if !strings.Contains(outputs[0], filepath.Join(kept, "staging", "escape")) {
		t.Fatalf("find listed %q, want the planted link", outputs[0])
	}
	if _, err := os.Lstat(kept); !os.IsNotExist(err) {
		t.Fatalf("kept directory after recovery: %v", err)
	}
	if verify := runExactl(t, d.binary, "log", "verify", "--db", d.journal); verify.code != exitOK {
		t.Fatalf("log verify after recovery = %+v", verify)
	}
}

func TestAttemptRunRefusedWithDynamicExecutable(t *testing.T) {
	t.Parallel()
	binary := buildFakeOCIBinaryCGO(t, cgoEnabled)
	script := filepath.Join(filepath.Dir(binary), fakePodmanName)
	if err := os.WriteFile(script, []byte(fakePodmanScript), fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
	d := startAttemptDaemonAt(t, binary, shortTempDir(t))
	defer d.stop()
	if !slices.ContainsFunc(d.startup, func(line daemonLogLine) bool {
		return line.Msg == recordAttemptsUnavailable && line.Reason == attemptReasonNotStatic
	}) {
		t.Fatalf("startup log %+v lacks %s with reason %s",
			d.startup, recordAttemptsUnavailable, attemptReasonNotStatic)
	}
	if got := d.workerIsolation(t); got != daemon.ControlUnavailable {
		t.Fatalf("worker_isolation = %q, want %q", got, daemon.ControlUnavailable)
	}
	got := d.run(t, "--image", attemptRunImage, "-o", "json")
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Reason != daemon.AttemptReasonIsolationUnavailable || d.workerRuns(t) != 0 {
		t.Fatalf("attempt run = %+v (%+v), want refused worker_isolation_unavailable and no worker", got, out)
	}
}

func TestDaemonStopCancelsRunningAttempt(t *testing.T) {
	tmp := shortTempDir(t)
	t.Setenv(tempDirEnv, tmp)
	binary := buildFakeOCIBinary(t)
	dir := filepath.Dir(binary)
	for name, data := range map[string]string{fakePodmanName: fakePodmanScript, fakeHangSwitch: ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	d := startAttemptDaemonAt(t, binary, shortTempDir(t))
	var stdout, stderr bytes.Buffer
	client := exec.CommandContext(t.Context(), controllerBinary(binary),
		"attempt", "run", "--config", d.config, "--image", attemptRunImage, "--timeout", "60s", "-o", "json")
	client.Stdout, client.Stderr = &stdout, &stderr
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	started := runExactl(t, binary, "log", "wait", "--db", d.journal, "--event", daemon.EventAttemptStarted,
		"--since-rowid", "0", "--timeout", "10")
	if started.code != wantOK {
		t.Fatalf("attempt.started wait: %+v", started)
	}
	d.stop()
	_ = client.Wait()
	out := decodeAttemptRunJSON(t, result{stdout: stdout.String(), stderr: stderr.String()})
	if out.Category != daemon.AttemptCategoryCancelled || out.KeptDir != "" {
		t.Fatalf("attempt run = %+v (stderr %q), want cancelled", out, stderr.String())
	}
	want := []string{daemon.EventAttemptQualified, daemon.EventAttemptStarted, daemon.EventAttemptFinished}
	rows := d.attemptRows(t)
	assertAttemptRows(t, rows, want, out)
	if !strings.Contains(rows[len(rows)-1].Payload, `"category":"cancelled"`) {
		t.Fatalf("attempt.finished payload = %s, want category cancelled", rows[len(rows)-1].Payload)
	}
	left, err := filepath.Glob(filepath.Join(tmp, "exaix-attempt-*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("attempt directories left = %v (%v), want none", left, err)
	}
}
