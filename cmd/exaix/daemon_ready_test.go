//go:build linux

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

func TestDaemonReadyMeansReady(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	runtimeRel := "rt-ready"
	cfgPath := writeDaemonConfig(t, root,
		"[system]\nroot = \".\"\n"+
			"[paths]\nruntime = \""+runtimeRel+"\"\nworkspace = \"Workspace\"\nrequests = \"Requests\"\n"+
			"[watcher]\ndebounce_ms = 50\nstability_check = true\n",
	)
	journalPath := filepath.Join(root, runtimeRel, "journal.db")
	if _, err := os.Stat(filepath.Dir(journalPath)); !os.IsNotExist(err) {
		t.Fatalf("runtime dir should not exist before start: %v", err)
	}

	// Start log wait BEFORE the daemon and BEFORE the runtime directory exists.
	waitCmd := exec.CommandContext(
		t.Context(), controllerBinary(binary), "log", "wait",
		"--db", journalPath,
		"--event", "daemon.ready",
		"--since-rowid", "0",
		"--timeout", "10",
	)
	var waitOut, waitErr strings.Builder
	waitCmd.Stdout = &waitOut
	waitCmd.Stderr = &waitErr
	if err := waitCmd.Start(); err != nil {
		t.Fatal(err)
	}

	proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
	if err := waitCmd.Wait(); err != nil {
		t.Fatalf("log wait daemon.ready failed: %v; stdout=%q stderr=%q", err, waitOut.String(), waitErr.String())
	}
	if !strings.Contains(waitOut.String(), "daemon.ready") {
		t.Fatalf("unexpected log wait stdout: %q", waitOut.String())
	}

	// Immediately after daemon.ready, status must print Running ✓.
	status := runExactl(t, binary, "daemon", "status", "--config", cfgPath)
	if status.code != wantOK || !strings.Contains(status.stdout, "Status: Running ✓") {
		t.Fatalf("status after daemon.ready: code=%d stdout=%q stderr=%q", status.code, status.stdout, status.stderr)
	}

	// A file written now must be detected.
	cursor := journalHeadRowID(t, journalPath)
	reqPath := filepath.Join(root, "Workspace", "Requests", "after-ready.md")
	if err := os.WriteFile(reqPath, []byte("ready-req"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileWait := runExactl(
		t, binary, "log", "wait",
		"--db", journalPath,
		"--event", "file.detected",
		"--since-rowid", strconv.FormatInt(cursor, 10),
		"--timeout", "10",
	)
	if fileWait.code != wantOK || !strings.Contains(fileWait.stdout, "file.detected") {
		t.Fatalf("file.detected wait: code=%d stdout=%q stderr=%q", fileWait.code, fileWait.stdout, fileWait.stderr)
	}

	stopDaemonProcess(t, proc, scanner)
}

type blockingReadyJournal struct {
	mu              sync.Mutex
	events          []string
	readyEntered    chan struct{}
	releaseReady    chan struct{}
	failReady       error
	stoppingEntered chan struct{}
	releaseStopping chan struct{}
}

func (j *blockingReadyJournal) EnsureSchema(_ context.Context) error { return nil }

func (j *blockingReadyJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	for _, in := range inputs {
		if err := j.gate(in.ActionType); err != nil {
			return l1.JournalAck{}, err
		}
		j.mu.Lock()
		j.events = append(j.events, in.ActionType)
		j.mu.Unlock()
	}
	return l1.JournalAck{Rows: len(inputs)}, nil
}

// gate holds the ready and stopping appends until the test releases them.
func (j *blockingReadyJournal) gate(action string) error {
	switch action {
	case daemon.EventDaemonReady:
		passGate(j.readyEntered, j.releaseReady)
		return j.failReady
	case daemon.EventDaemonStopping:
		passGate(j.stoppingEntered, j.releaseStopping)
	}
	return nil
}

func passGate(entered, release chan struct{}) {
	if entered != nil {
		close(entered)
	}
	if release != nil {
		<-release
	}
}

func (j *blockingReadyJournal) recorded() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, len(j.events))
	copy(out, j.events)
	return out
}

func TestDaemonStatusWaitsForReadyAppend(t *testing.T) {
	t.Parallel()
	root := shortTempDir(t)
	rtDir, err := daemonhost.OpenRuntimeDir(root, ".exa")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rtDir.Close() }()
	euid, ok := daemonhost.EffectiveUID()
	if !ok {
		t.Fatal("cannot read effective UID")
	}
	endpoint, err := rtDir.Listen(euid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = endpoint.Close() }()

	journal := &blockingReadyJournal{
		readyEntered: make(chan struct{}),
		releaseReady: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := daemon.Run(ctx, daemon.Startup{
			InstanceID:       "22222222-2222-4222-8222-222222222222",
			ConfigGeneration: "gen-2",
			ConfigSource:     l1.ConfigSourceExplicitFile,
			Journal:          journal,
			Control:          endpoint,
			Clock:            time.Now,
			NewID:            newUUIDv4,
			PID:              os.Getpid(),
		})
		done <- runErr
	}()

	<-journal.readyEntered

	statusCh := make(chan daemon.ControlResponse, 1)
	go func() {
		client, dialErr := rtDir.Dial(t.Context())
		if dialErr != nil {
			return
		}
		defer func() { _ = client.Close() }()
		resp, _ := client.Status(t.Context())
		statusCh <- resp
	}()

	select {
	case resp := <-statusCh:
		if resp.OK && resp.Status != nil && resp.Status.Status == daemon.WireStatusRunning {
			t.Fatalf("status returned running before daemon.ready acknowledged: %+v", resp)
		}
	case <-time.After(150 * time.Millisecond):
		// Expected: status waits while state lock is held by the ready append.
	}

	close(journal.releaseReady)
	resp := <-statusCh
	if !resp.OK || resp.Status == nil || resp.Status.Status != daemon.WireStatusRunning {
		t.Fatalf("status after ready ack: %+v, want running", resp)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon.Run: %v", err)
	}
}

func TestDaemonReadyAppendFailure(t *testing.T) {
	t.Parallel()
	root := shortTempDir(t)
	rtDir, err := daemonhost.OpenRuntimeDir(root, ".exa")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rtDir.Close() }()
	lock, err := rtDir.Lock()
	if err != nil {
		t.Fatal(err)
	}
	euid, ok := daemonhost.EffectiveUID()
	if !ok {
		t.Fatal("cannot read effective UID")
	}
	endpoint, err := rtDir.Listen(euid)
	if err != nil {
		_ = lock.Close()
		t.Fatal(err)
	}

	journal := &blockingReadyJournal{failReady: errors.New("write_failed")}
	_, runErr := daemon.Run(t.Context(), daemon.Startup{
		InstanceID:       "33333333-3333-4333-8333-333333333333",
		ConfigGeneration: "gen-3",
		ConfigSource:     l1.ConfigSourceExplicitFile,
		Journal:          journal,
		Control:          endpoint,
		Clock:            time.Now,
		NewID:            newUUIDv4,
		PID:              os.Getpid(),
	})
	_ = endpoint.Close()
	_ = lock.Close()

	if runErr == nil {
		t.Fatal("expected daemon.Run to fail when daemon.ready append fails")
	}
	events := journal.recorded()
	for _, ev := range events {
		if ev == daemon.EventDaemonReady {
			t.Fatalf("daemon.ready should not be recorded on failure: %+v", events)
		}
	}
	foundStartFailed := false
	for _, ev := range events {
		if ev == daemon.EventDaemonStartFailed {
			foundStartFailed = true
		}
	}
	if !foundStartFailed {
		t.Fatalf("expected daemon.start_failed in %+v", events)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".exa", "daemon.sock")); !os.IsNotExist(statErr) {
		t.Fatalf("socket left behind after ready failure: %v", statErr)
	}
	relock, err := rtDir.Lock()
	if err != nil {
		t.Fatalf("lock not free after ready failure: %v", err)
	}
	_ = relock.Close()
}
