//go:build linux

package main

import (
	"bufio"
	"context"
	"io"
	"net"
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

const startWindowInstance = "77777777-7777-4777-8777-777777777777"

type gatedStartWatcher struct {
	baselineEntered chan struct{}
	releaseBaseline chan struct{}
}

func (w *gatedStartWatcher) Baseline(ctx context.Context) error {
	close(w.baselineEntered)
	select {
	case <-w.releaseBaseline:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *gatedStartWatcher) Run(ctx context.Context, _ func(daemon.WatchChange) error) error {
	<-ctx.Done()
	return nil
}

func openTestEndpoint(t *testing.T) (string, *daemonhost.RuntimeDir, *daemonhost.Endpoint) {
	t.Helper()
	root := shortTempDir(t)
	rtDir, err := daemonhost.OpenRuntimeDir(root, ".exa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rtDir.Close() })
	euid, ok := daemonhost.EffectiveUID()
	if !ok {
		t.Fatal("cannot read effective UID")
	}
	endpoint, err := rtDir.Listen(euid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		endpoint.ReleaseStopHold()
		_ = endpoint.Close()
	})
	return filepath.Join(root, ".exa", "daemon.sock"), rtDir, endpoint
}

func readControlState(t *testing.T, rtDir *daemonhost.RuntimeDir) string {
	t.Helper()
	client, err := rtDir.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	resp, err := client.Status(t.Context())
	if err != nil || resp.Status == nil {
		t.Fatalf("status: resp=%+v err=%v", resp, err)
	}
	return resp.Status.Status
}

func assertStopRefusedAsStopping(t *testing.T, rtDir *daemonhost.RuntimeDir) {
	t.Helper()
	client, err := rtDir.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	resp, err := client.Stop(t.Context(), startWindowInstance, time.Second)
	if err != nil || resp.OK || resp.Reason != daemon.ControlReasonStopping {
		t.Fatalf("second stop: resp=%+v err=%v, want reason stopping", resp, err)
	}
}

// openAcceptedStop sends one stop, reads the accepted reply and reports end of file on the returned channel.
func openAcceptedStop(t *testing.T, sockPath string) (conn net.Conn, ended <-chan error) {
	t.Helper()
	conn = dialUnixContext(t, sockPath)
	t.Cleanup(func() { _ = conn.Close() })
	line := `{"v":1,"op":"stop","instance_id":"` + startWindowInstance + `"}` + "\n"
	if _, err := conn.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	reply, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(reply, `"ok":true`) {
		t.Fatalf("first stop reply=%q err=%v", reply, err)
	}
	endOfFile := make(chan error, 1)
	go func() {
		_, readErr := io.Copy(io.Discard, reader)
		endOfFile <- readErr
	}()
	return conn, endOfFile
}

func assertStateStopping(t *testing.T, rtDir *daemonhost.RuntimeDir) {
	t.Helper()
	if got := readControlState(t, rtDir); got != daemon.WireStatusStopping {
		t.Fatalf("status=%q, want stopping", got)
	}
}

func TestDaemonStopDuringStarting(t *testing.T) {
	sockPath, rtDir, endpoint := openTestEndpoint(t)
	watcher := &gatedStartWatcher{baselineEntered: make(chan struct{}), releaseBaseline: make(chan struct{})}
	journal := &blockingReadyJournal{stoppingEntered: make(chan struct{}), releaseStopping: make(chan struct{})}

	type outcome struct {
		reason daemon.StopReason
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		reason, runErr := daemon.Run(t.Context(), daemon.Startup{
			InstanceID:       startWindowInstance,
			ConfigGeneration: "gen-7",
			ConfigSource:     l1.ConfigSourceExplicitFile,
			Journal:          journal,
			Control:          endpoint,
			Watcher:          watcher,
			Clock:            time.Now,
			NewID:            newUUIDv4,
			PID:              os.Getpid(),
		})
		done <- outcome{reason, runErr}
	}()
	<-watcher.baselineEntered
	if got := readControlState(t, rtDir); got != daemon.WireStatusStarting {
		t.Fatalf("status=%q, want starting", got)
	}
	_, firstEnded := openAcceptedStop(t, sockPath)
	assertStateStopping(t, rtDir)
	assertStopRefusedAsStopping(t, rtDir)

	close(watcher.releaseBaseline)
	<-journal.stoppingEntered
	assertStateStopping(t, rtDir)
	assertStopRefusedAsStopping(t, rtDir)
	close(journal.releaseStopping)

	got := <-done
	if got.err != nil || got.reason != daemon.StopReasonOperator {
		t.Fatalf("daemon.Run: reason=%q err=%v, want operator", got.reason, got.err)
	}
	if events := journal.recorded(); slices.Contains(events, daemon.EventDaemonReady) ||
		!slices.Contains(events, daemon.EventDaemonStopped) {
		t.Fatalf("journal events=%v, want daemon.stopped and no daemon.ready", events)
	}
	select {
	case err := <-firstEnded:
		t.Fatalf("first stop connection ended before the hold release: %v", err)
	default:
	}
	endpoint.ReleaseStopHold()
	if err := <-firstEnded; err != nil {
		t.Fatalf("first stop connection: %v", err)
	}
}
