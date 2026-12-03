//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const wantStopTimeout = 124

type stopJSONOutput struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Status string `json:"status"`
}

func decodeStopJSON(t *testing.T, raw string) stopJSONOutput {
	t.Helper()
	var out stopJSONOutput
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode stop JSON %q: %v", raw, err)
	}
	return out
}

func TestDaemonStopsAndReleasesWorkspace(t *testing.T) {
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	journalPath := filepath.Join(root, ".exa", "journal.db")
	sockPath := filepath.Join(root, ".exa", "daemon.sock")

	for iter := range 20 {
		proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
		waitForDaemonReadyLog(t, scanner)

		stopRes := runExaix(t, binary, "exactl", "daemon", "stop", "--config", cfgPath, "-o", "json")
		if stopRes.code != wantOK {
			t.Fatalf("iter %d stop: code=%d stdout=%q stderr=%q", iter, stopRes.code, stopRes.stdout, stopRes.stderr)
		}
		parsed := decodeStopJSON(t, stopRes.stdout)
		if parsed.ID != "daemon" || parsed.Action != "stop" || parsed.Status != "stopped" {
			t.Fatalf("iter %d stop json=%+v", iter, parsed)
		}
		for scanner.Scan() {
		}
		if err := proc.Wait(); err != nil {
			t.Fatalf("iter %d daemon exit: %v", iter, err)
		}
		if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
			t.Fatalf("iter %d socket still exists after stop: %v", iter, err)
		}
	}

	assertOperatorStopRows(t, journalPath)
}

func assertOperatorStopRows(t *testing.T, journalPath string) {
	t.Helper()
	rows := readDaemonActivityRows(t, journalPath)
	if len(rows) < 4 {
		t.Fatalf("expected lifecycle rows, got %d", len(rows))
	}
	lastStopping := rows[len(rows)-2]
	lastStopped := rows[len(rows)-1]
	pStopping := assertLifecycleRow(t, lastStopping, "daemon.stopping", lastStopped.TraceID)
	if pStopping["reason"] != "operator" || pStopping["op"] != "stop" ||
		pStopping["authn_method"] != "so_peercred_uid" {
		t.Fatalf("unexpected operator stopping payload: %v", pStopping)
	}
	pStopped := assertLifecycleRow(t, lastStopped, "daemon.stopped", lastStopped.TraceID)
	if pStopped["reason"] != "operator" {
		t.Fatalf("unexpected operator stopped payload: %v", pStopped)
	}
}

func waitForDaemonReadyLog(t *testing.T, scanner *bufio.Scanner) {
	t.Helper()
	for scanner.Scan() {
		var entry daemonLogLine
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		if entry.Msg == "daemon.state" && entry.State == "ready" {
			return
		}
	}
	t.Fatal("daemon exited before ready")
}

func waitUntilEventRecorded(t *testing.T, journal *blockingReadyJournal, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if slices.Contains(journal.recorded(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("event %q not recorded in time (got %+v)", want, journal.recorded())
}

func sendStopAsync(ctx context.Context, rtDir *daemonhost.RuntimeDir, instanceID string) <-chan error {
	done := make(chan error, 1)
	go func() {
		c, dialErr := rtDir.Dial(ctx)
		if dialErr != nil {
			done <- dialErr
			return
		}
		defer func() { _ = c.Close() }()
		resp, stopErr := c.Stop(ctx, instanceID, 3*time.Second)
		if stopErr != nil {
			done <- stopErr
			return
		}
		if !resp.OK {
			done <- errors.New(resp.Reason)
			return
		}
		done <- nil
	}()
	return done
}

func assertUnauthorizedStopRefused(t *testing.T, rtDir *daemonhost.RuntimeDir, wrongOwner uint32) {
	t.Helper()
	endpoint2, err := rtDir.Listen(wrongOwner)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = endpoint2.Close() }()
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	j2 := &blockingReadyJournal{readyEntered: make(chan struct{})}
	done2 := make(chan error, 1)
	go func() {
		_, runErr := daemon.Run(ctx2, daemon.Startup{
			InstanceID:       "55555555-5555-4555-8555-555555555555",
			ConfigGeneration: "gen-5",
			ConfigSource:     l1.ConfigSourceExplicitFile,
			Journal:          j2,
			Control:          endpoint2,
			Clock:            time.Now,
			NewID:            newUUIDv4,
			PID:              os.Getpid(),
		})
		done2 <- runErr
	}()
	<-j2.readyEntered
	c3, err := rtDir.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	unauthResp, err := c3.Stop(t.Context(), "55555555-5555-4555-8555-555555555555", time.Second)
	_ = c3.Close()
	if err != nil || unauthResp.OK || unauthResp.Reason != daemon.ControlReasonUnauthorized {
		t.Fatalf("unauthorized stop: resp=%+v err=%v", unauthResp, err)
	}
	cancel2()
	if err := <-done2; err != nil {
		t.Fatalf("daemon2.Run: %v", err)
	}
}

func TestDaemonStopRefusals(t *testing.T) {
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
	defer endpoint.ReleaseStopHold()
	defer func() { _ = endpoint.Close() }()

	releaseWatch := make(chan struct{})
	watcher := &blockingWatcher{release: releaseWatch, started: make(chan struct{})}
	journal := &blockingReadyJournal{readyEntered: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := daemon.Run(ctx, daemon.Startup{
			InstanceID:       "44444444-4444-4444-8444-444444444444",
			ConfigGeneration: "gen-4",
			ConfigSource:     l1.ConfigSourceExplicitFile,
			Journal:          journal,
			Control:          endpoint,
			Watcher:          watcher,
			Clock:            time.Now,
			NewID:            newUUIDv4,
			DrainLimit:       2 * time.Second,
			PID:              os.Getpid(),
		})
		done <- runErr
	}()
	<-journal.readyEntered
	<-watcher.started

	client1, err := rtDir.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	staleResp, err := client1.Stop(t.Context(), "wrong-instance-id", 2*time.Second)
	_ = client1.Close()
	if err != nil || staleResp.OK || staleResp.Reason != daemon.ControlReasonStaleInstance {
		t.Fatalf("stale stop: resp=%+v err=%v", staleResp, err)
	}

	stopDone := sendStopAsync(t.Context(), rtDir, "44444444-4444-4444-8444-444444444444")

	waitUntilEventRecorded(t, journal, daemon.EventDaemonStopping)
	c2, err := rtDir.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	resp2, err := c2.Stop(t.Context(), "44444444-4444-4444-8444-444444444444", time.Second)
	_ = c2.Close()
	if err != nil || resp2.OK || resp2.Reason != daemon.ControlReasonStopping {
		t.Fatalf("second stop during teardown: resp=%+v err=%v", resp2, err)
	}

	close(releaseWatch)
	if err := <-done; err != nil {
		t.Fatalf("daemon.Run: %v", err)
	}
	endpoint.ReleaseStopHold()
	if err := <-stopDone; err != nil {
		t.Fatalf("first stop failed: %v", err)
	}

	assertUnauthorizedStopRefused(t, rtDir, euid+1)
}

func TestDaemonStopNotRunning(t *testing.T) {
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")

	textRes := runExaix(t, binary, "exactl", "daemon", "stop", "--config", cfgPath)
	if textRes.code != wantOK || textRes.stdout != "" {
		t.Fatalf("text not_running: code=%d stdout=%q stderr=%q", textRes.code, textRes.stdout, textRes.stderr)
	}

	jsonRes := runExaix(t, binary, "exactl", "daemon", "stop", "--config", cfgPath, "-o", "json")
	if jsonRes.code != wantOK {
		t.Fatalf("json not_running: code=%d stderr=%q", jsonRes.code, jsonRes.stderr)
	}
	parsed := decodeStopJSON(t, jsonRes.stdout)
	if parsed.ID != "daemon" || parsed.Action != "stop" || parsed.Status != "not_running" {
		t.Fatalf("unexpected not_running json: %+v", parsed)
	}
}

type blockingWatcher struct {
	started chan struct{}
	release chan struct{}
}

func (w *blockingWatcher) Baseline(_ context.Context) error { return nil }

func (w *blockingWatcher) Run(_ context.Context, _ func(daemon.WatchChange) error) error {
	if w.started != nil {
		close(w.started)
	}
	<-w.release
	return nil
}

func TestDaemonDrainLimit(t *testing.T) {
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
	defer endpoint.ReleaseStopHold()
	defer func() { _ = endpoint.Close() }()

	releaseWatch := make(chan struct{})
	defer close(releaseWatch)
	watcher := &blockingWatcher{started: make(chan struct{}), release: releaseWatch}
	journal := &blockingReadyJournal{readyEntered: make(chan struct{})}

	done := make(chan error, 1)
	go func() {
		_, runErr := daemon.Run(t.Context(), daemon.Startup{
			InstanceID:       "66666666-6666-4666-8666-666666666666",
			ConfigGeneration: "gen-6",
			ConfigSource:     l1.ConfigSourceExplicitFile,
			Journal:          journal,
			Control:          endpoint,
			Watcher:          watcher,
			Clock:            time.Now,
			NewID:            newUUIDv4,
			DrainLimit:       250 * time.Millisecond,
			PID:              os.Getpid(),
		})
		done <- runErr
	}()
	<-journal.readyEntered
	<-watcher.started

	client, err := rtDir.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	_, stopErr := client.Stop(t.Context(), "66666666-6666-4666-8666-666666666666", 150*time.Millisecond)
	if !errors.Is(stopErr, daemonhost.ErrStopTimeout) {
		t.Fatalf("client.Stop err=%v, want ErrStopTimeout", stopErr)
	}
	if code := mapStopErrorExit(stopErr); code != wantStopTimeout {
		t.Fatalf("exit code=%d, want %d", code, wantStopTimeout)
	}

	runErr := <-done
	if runErr == nil {
		t.Fatal("expected daemon.Run to fail on drain limit")
	}
	for _, ev := range journal.recorded() {
		if ev == daemon.EventDaemonStopped {
			t.Fatalf("daemon.stopped must not be written when drain limit expires: %+v", journal.recorded())
		}
	}
}
