package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	daemonStartWord           = "start"
	daemonStartSyntax         = "exactl daemon start [--config <path>] [--ready-timeout <sec>] [-o <text|json>]"
	readyTimeoutFlag          = "--ready-timeout"
	defaultDaemonReadyTimeout = 30 * time.Second
	readyPollInterval         = 100 * time.Millisecond
	exitReadyTimeout          = 124
	recordDaemonStart         = "daemon.start"
	eventDaemonStarted        = "daemon.started"
	eventDaemonAlreadyRunning = "daemon.already_running"
	startOutcomeFailed        = "failed"
	reasonReadyTimeout        = "ready_timeout"
	reasonInterrupted         = "interrupted"
	journalReasonPrefix       = "journal_"
	startFieldOutcome         = "outcome"
	startFieldReason          = "reason"
	startFieldLog             = "log"
	startFieldPID             = "pid"
)

// errExitedBeforeReady reports a spawned daemon that exited before it journaled daemon.ready.
var errExitedBeforeReady = errors.New("daemon_exited_before_ready")

// errInstanceUnverified reports a running daemon whose instance has no daemon.ready row in this journal.
var errInstanceUnverified = errors.New("instance_unverified")

type daemonStartOptions struct {
	configPath   string
	output       string
	readyTimeout time.Duration
	timeoutSet   bool
}

type daemonStartOutput struct {
	Event      string `json:"event"`
	PID        int    `json:"pid"`
	InstanceID string `json:"instance_id"`
	Status     string `json:"status"`
}

// startTarget is the resolved configuration and workspace of one start.
type startTarget struct {
	configPath string
	root       string
	runtimeDir string
}

func daemonStartWords() []string { return []string{daemonWord, daemonStartWord} }

func isDaemonStart(args []string) bool {
	words := daemonStartWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func parseDaemonStartOptions(args []string) (daemonStartOptions, bool) {
	opts := daemonStartOptions{readyTimeout: defaultDaemonReadyTimeout}
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if !opts.set(option, value) {
			return daemonStartOptions{}, false
		}
		args = rest
	}
	return opts, true
}

func (o *daemonStartOptions) set(option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&o.configPath, value)
	case configOutputShort, configOutputLong:
		return (value == configText || value == configJSON) && setLogValue(&o.output, value)
	case readyTimeoutFlag:
		seconds, err := strconv.Atoi(value)
		if o.timeoutSet || err != nil || seconds < 1 || seconds > maxWaitSeconds {
			return false
		}
		o.readyTimeout, o.timeoutSet = time.Duration(seconds)*time.Second, true
		return true
	default:
		return false
	}
}

// runDaemonStart starts a detached daemon for the workspace and waits until it journals daemon.ready.
func runDaemonStart(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseDaemonStartOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+daemonStartSyntax, exitUsage)
	}
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stopSignals()

	target, err := resolveStartTarget(ctx, opts.configPath)
	if err != nil {
		return failStart(logger, configQueryCategory(ctx, err), nil, exitFailure)
	}
	probe := &journalProbe{root: target.root, runtimeDir: target.runtimeDir}
	defer probe.close()
	if snap, running, err := existingDaemon(ctx, probe); err != nil || running {
		if err != nil {
			reason, code := startFailureReason(ctx, err)
			return failStart(logger, reason, nil, code)
		}
		return writeDaemonStart(stdout, opts.output, eventDaemonAlreadyRunning, snap)
	}
	return spawnAndWait(ctx, target, opts, probe, stdout, logger)
}

func resolveStartTarget(ctx context.Context, explicit string) (startTarget, error) {
	dir, err := os.Getwd()
	if err != nil {
		return startTarget{}, err
	}
	selection := l1.StartupConfigSelection{
		ExplicitPath: explicit,
		StartupDir:   dir,
		Environment:  platform.SnapshotBootEnvironment(l1.EnvConfigPath),
	}
	selected, _ := selection.Select()
	configPath, err := filepath.Abs(selected)
	if err != nil {
		return startTarget{}, err
	}
	loadCtx, cancel := context.WithTimeout(ctx, configCheckTimeout)
	defer cancel()
	startup, configDir, err := loadDaemonStartupConfig(loadCtx, configPath, rand.Text(), nil)
	if err != nil {
		return startTarget{}, err
	}
	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		return startTarget{}, err
	}
	return startTarget{configPath: configPath, root: root, runtimeDir: startup.Config.Paths.Runtime}, nil
}

// existingDaemon reports a running daemon whose instance has a daemon.ready row in this workspace's journal.
func existingDaemon(ctx context.Context, probe readyProbe) (daemon.StatusSnapshot, bool, error) {
	snap, answered, err := probe.status(ctx)
	if err != nil || !answered || snap.Status != daemon.WireStatusRunning {
		return daemon.StatusSnapshot{}, false, err
	}
	if snap.PID == nil || snap.InstanceID == nil || *snap.InstanceID == "" {
		return daemon.StatusSnapshot{}, false, errInstanceUnverified
	}
	known, err := probe.instanceReady(ctx, *snap.InstanceID)
	if err != nil {
		return daemon.StatusSnapshot{}, false, err
	}
	if !known {
		return daemon.StatusSnapshot{}, false, errInstanceUnverified
	}
	return snap, true, nil
}

func spawnAndWait(
	ctx context.Context, target startTarget, opts daemonStartOptions, probe *journalProbe,
	stdout io.Writer, logger *slog.Logger,
) int {
	baseline, err := probe.head(ctx)
	if err != nil {
		reason, code := startFailureReason(ctx, err)
		return failStart(logger, reason, nil, code)
	}
	self, err := os.Executable()
	if err != nil {
		return failStart(logger, daemonhost.ErrSpawnFailed.Error(), nil, exitFailure)
	}
	spawned, err := daemonhost.SpawnDetached(ctx, daemonhost.SpawnOptions{
		Executable: filepath.Join(filepath.Dir(self), runtimeProgram),
		ConfigPath: target.configPath,
		Root:       target.root,
		RuntimeDir: target.runtimeDir,
		Env:        os.Environ(),
	})
	if err != nil {
		reason, code := startFailureReason(ctx, err)
		return failStart(logger, reason, nil, code)
	}
	readyCtx, cancel := context.WithTimeout(ctx, opts.readyTimeout)
	defer cancel()
	wait := readyWait{probe: probe, pid: spawned.PID, exited: spawned.Exited, baseline: baseline, pause: pauseForReady}
	snap, err := wait.run(readyCtx)
	if err != nil {
		stopCtx, cancelStop := context.WithTimeout(context.WithoutCancel(ctx), daemonStopLimit)
		_ = spawned.Stop(stopCtx)
		cancelStop()
		reason, code := startFailureReason(ctx, err)
		return failStart(logger, reason, spawned, code)
	}
	return writeDaemonStart(stdout, opts.output, eventDaemonStarted, snap)
}

// startFailureReason maps a start failure to its reason and exit status. The context is the signal context.
func startFailureReason(ctx context.Context, err error) (reason string, code int) {
	switch {
	case errors.Is(err, errExitedBeforeReady):
		return errExitedBeforeReady.Error(), exitFailure
	case ctx.Err() != nil:
		return reasonInterrupted, exitFailure
	case errors.Is(err, context.DeadlineExceeded):
		return reasonReadyTimeout, exitReadyTimeout
	case errors.Is(err, daemonhost.ErrSpawnFailed):
		return daemonhost.ErrSpawnFailed.Error(), exitFailure
	case errors.Is(err, errInstanceUnverified):
		return errInstanceUnverified.Error(), exitFailure
	}
	if _, ok := errors.AsType[*journalstore.StoreError](err); ok {
		return journalReasonPrefix + string(journalstore.KindOf(err)), exitFailure
	}
	return daemonHostReason(err), exitFailure
}

// failStart writes the daemon.start failure record. A spawned child adds its PID and log path.
func failStart(logger *slog.Logger, reason string, spawned *daemonhost.SpawnedDaemon, code int) int {
	attrs := []any{startFieldOutcome, startOutcomeFailed, startFieldReason, reason}
	if spawned != nil {
		attrs = append(attrs, startFieldPID, spawned.PID, startFieldLog, spawned.LogPath)
	}
	logger.Info(recordDaemonStart, attrs...)
	return code
}

func writeDaemonStart(out io.Writer, format, event string, snap daemon.StatusSnapshot) int {
	if format == configJSON {
		return writeConfigJSON(out, daemonStartOutput{
			Event: event, PID: *snap.PID, InstanceID: *snap.InstanceID, Status: snap.Status,
		})
	}
	line := fmt.Sprintf("%s pid=%d", event, *snap.PID)
	if event == eventDaemonStarted {
		line += " instance_id=" + *snap.InstanceID
	}
	return writeLine(out, line, exitOK)
}

// readyProbe reads the workspace journal and the control socket.
type readyProbe interface {
	readyAfter(ctx context.Context, baseline int64) (bool, error)
	status(ctx context.Context) (daemon.StatusSnapshot, bool, error)
	instanceReady(ctx context.Context, instanceID string) (bool, error)
}

// readyWait waits until the spawned child itself is running and journaled daemon.ready.
// A ready row or a status answer from another instance never ends the wait.
type readyWait struct {
	probe    readyProbe
	pid      int
	exited   <-chan struct{}
	baseline int64
	pause    func(ctx context.Context, exited <-chan struct{})
}

func (w readyWait) run(ctx context.Context) (daemon.StatusSnapshot, error) {
	for {
		select {
		case <-w.exited:
			return daemon.StatusSnapshot{}, errExitedBeforeReady
		default:
		}
		if err := ctx.Err(); err != nil {
			return daemon.StatusSnapshot{}, err
		}
		snap, own, err := w.check(ctx)
		if err != nil || own {
			return snap, err
		}
		w.pause(ctx, w.exited)
	}
}

func (w readyWait) check(ctx context.Context) (daemon.StatusSnapshot, bool, error) {
	ready, err := w.probe.readyAfter(ctx, w.baseline)
	if err != nil || !ready {
		return daemon.StatusSnapshot{}, false, err
	}
	snap, answered, err := w.probe.status(ctx)
	if err != nil || !answered || !ownRunningChild(snap, w.pid) {
		return daemon.StatusSnapshot{}, false, err
	}
	known, err := w.probe.instanceReady(ctx, *snap.InstanceID)
	if err != nil || !known {
		return daemon.StatusSnapshot{}, false, err
	}
	return snap, true, nil
}

func ownRunningChild(snap daemon.StatusSnapshot, pid int) bool {
	return snap.Status == daemon.WireStatusRunning && snap.PID != nil && *snap.PID == pid &&
		snap.InstanceID != nil && *snap.InstanceID != ""
}

func pauseForReady(ctx context.Context, exited <-chan struct{}) {
	timer := time.NewTimer(readyPollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-exited:
	case <-timer.C:
	}
}

// journalProbe opens the journal once it exists and asks the control socket for status.
type journalProbe struct {
	root       string
	runtimeDir string
	reader     *journalstore.QueryStore
}

// journal returns the open journal. It reports false while the runtime directory or the journal does not exist yet.
func (p *journalProbe) journal(ctx context.Context) (*journalstore.QueryStore, bool, error) {
	if p.reader != nil {
		return p.reader, true, nil
	}
	rtDir, err := daemonhost.OpenExistingRuntimeDir(p.root, p.runtimeDir)
	if errors.Is(err, daemonhost.ErrNotRunning) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	path := rtDir.JournalPath()
	exists, err := rtDir.JournalExists()
	_ = rtDir.Close()
	if err != nil || !exists {
		return nil, false, err
	}
	reader, err := journalstore.OpenQuery(ctx, path, journalstore.QueryOptions{AllowEmpty: true})
	switch {
	case err == nil:
		p.reader = reader
		return reader, true, nil
	case errors.Is(err, journalstore.ErrEmpty), retryableJournal(err):
		return nil, false, nil
	default:
		return nil, false, err
	}
}

func retryableJournal(err error) bool {
	kind := journalstore.KindOf(err)
	return kind == journalstore.StoreNotFound || kind == journalstore.StoreBusy
}

func (p *journalProbe) head(ctx context.Context) (int64, error) {
	reader, found, err := p.journal(ctx)
	if err != nil || !found {
		return 0, err
	}
	return reader.HeadSequence(ctx)
}

func (p *journalProbe) readyAfter(ctx context.Context, baseline int64) (bool, error) {
	reader, found, err := p.journal(ctx)
	if err != nil || !found {
		return false, err
	}
	_, ready, err := reader.FirstEvent(ctx, journalstore.EventQuery{
		Actions: []string{daemon.EventDaemonReady}, SinceRowID: &baseline,
	})
	if retryableJournal(err) {
		return false, nil
	}
	return ready, err
}

func (p *journalProbe) instanceReady(ctx context.Context, instanceID string) (bool, error) {
	reader, found, err := p.journal(ctx)
	if err != nil || !found {
		return false, err
	}
	rows, err := reader.List(ctx, journalstore.ActivityFilter{
		TraceID: instanceID, ActionType: daemon.EventDaemonReady, Limit: 1,
	}, journalstore.ListOptions{DisplayOnly: true})
	return len(rows) > 0, err
}

// status asks the control socket. A missing socket or a daemon that does not answer yet is no answer.
func (p *journalProbe) status(ctx context.Context) (daemon.StatusSnapshot, bool, error) {
	rtDir, err := daemonhost.OpenExistingRuntimeDir(p.root, p.runtimeDir)
	if errors.Is(err, daemonhost.ErrNotRunning) {
		return daemon.StatusSnapshot{}, false, nil
	}
	if err != nil {
		return daemon.StatusSnapshot{}, false, err
	}
	defer func() { _ = rtDir.Close() }()
	client, err := rtDir.Dial(ctx)
	if errors.Is(err, daemonhost.ErrNotRunning) {
		return daemon.StatusSnapshot{}, false, nil
	}
	if err != nil {
		return daemon.StatusSnapshot{}, false, err
	}
	defer func() { _ = client.Close() }()
	resp, err := client.Status(ctx)
	if errors.Is(err, daemonhost.ErrControlUnavailable) || (err == nil && (!resp.OK || resp.Status == nil)) {
		return daemon.StatusSnapshot{}, false, nil
	}
	if err != nil {
		return daemon.StatusSnapshot{}, false, err
	}
	return *resp.Status, true, nil
}

func (p *journalProbe) close() {
	if p.reader != nil {
		_ = p.reader.Close()
	}
}
