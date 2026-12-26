package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const wakeInstance = "cccccccc-0000-4000-8000-000000000003"

func openWakePortal(t *testing.T, journal *journalstore.Store, target string) *daemonPortalAdapter {
	t.Helper()
	startup := l1.StartupConfig{Config: schemas.Config{
		Portals: []schemas.PortalPermissions{{Alias: "app", TargetPath: target}},
	}}
	portal, err := openDaemonPortalWithGitTrustedDirs(
		startup, wakeInstance, journal, nil, time.Now, testGitTrustedDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = portal.Close() })
	return portal
}

// wakeControl hands the control handler of a running daemon to the test.
type wakeControl chan daemon.Handler

func (c wakeControl) Serve(ctx context.Context, handler daemon.Handler) error {
	c <- handler
	<-ctx.Done()
	return nil
}

func (wakeControl) Close() error { return nil }

// runWakeDaemon runs the daemon lifecycle over the portal and scheduler and returns its ready handler.
func runWakeDaemon(
	t *testing.T, portal *daemonPortalAdapter, scheduler *daemon.StepScheduler,
) daemon.Handler {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	control, done := make(wakeControl, 1), make(chan error, 1)
	go func() {
		_, err := daemon.Run(ctx, daemon.Startup{
			InstanceID: wakeInstance, Control: control, Portal: portal.broker, ExecutionScheduler: scheduler,
			Clock: time.Now, NewID: newUUIDv4, DrainLimit: 5 * time.Second,
		})
		done <- err
	}()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("daemon.Run: %v", err)
		}
	})
	handler := <-control
	waitWakeCondition(t, "the daemon is not ready", func() bool {
		status := handler.HandleControl(ctx, daemon.ControlRequest{Op: daemon.ControlOpStatus})
		return status.Status != nil && status.Status.Status == daemon.WireStatusRunning
	})
	return handler
}

func waitWakeCondition(t *testing.T, failure string, done func() bool) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	timeout := time.After(5 * time.Second)
	for !done() {
		select {
		case <-ticker.C:
		case <-timeout:
			t.Fatal(failure)
		}
	}
}

// parkFailureSignal is a log writer that reports the first failed park.
type parkFailureSignal chan struct{}

func (s parkFailureSignal) Write(line []byte) (int, error) {
	if strings.Contains(string(line), daemon.RecordExecutionParkFailed) {
		select {
		case s <- struct{}{}:
		default:
		}
	}
	return len(line), nil
}

func (h *executionWiringHarness) actionCounts(t *testing.T) map[string]int {
	t.Helper()
	rows, err := h.store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, row := range rows {
		counts[row.ActionType]++
	}
	return counts
}

//nolint:gocognit,gocyclo // The test follows one run through a refused and an accepted activation.
func TestPortalActivationWakesScheduler(t *testing.T) {
	activate := daemon.ControlRequest{Op: daemon.ControlOpPortalActivate, Portal: "app"}

	t.Run("only a successful activation resumes the run", func(t *testing.T) {
		h := newExecutionWiringHarness(t)
		h.seedApprovedRun(t)
		// The stopped daemon process bound the run to the real target of this test.
		target := filepath.Join(t.TempDir(), "app")
		if _, err := h.store.AppendInputs(t.Context(), []l1.JournalInput{
			portalActivatedInput(t, seedInstanceB, target, 1),
			portalReboundInput(t, planControllerRunID, "app", target, 1),
		}); err != nil {
			t.Fatal(err)
		}
		portal := openWakePortal(t, h.store, target)
		h.portals = portal.broker
		used, release := make(chan broker.PortalRef, 1), make(chan struct{})
		h.git.onResolve = func(
			_ context.Context, ref broker.PortalRef, _ string,
		) (l0.GitObjectFormat, l0.GitOID, error) {
			used <- ref
			<-release
			return "", "", errors.New("git resolve blocked")
		}
		res := h.resources()
		drained := make(parkFailureSignal, 1)
		res.Logger = slog.New(slog.NewJSONHandler(drained, nil))
		execution, err := openExecution(res)
		if err != nil {
			t.Fatal(err)
		}
		handler := runWakeDaemon(t, portal, execution.scheduler)
		waitWakeCondition(t, "the run does not wait for its portal", func() bool {
			return h.actionCounts(t)[daemon.EventExecutionPortalWaiting] == 1
		})
		if reply := handler.HandleControl(t.Context(), activate); reply.OK || reply.Reason != "activation_failed" {
			t.Fatalf("activation of a missing target = %+v", reply)
		}
		// The worker takes the lowest run ID first, so the failure of an unknown last run proves that it
		// has no other work.
		execution.scheduler.Notify("ffffffff-ffff-4fff-8fff-ffffffffffff")
		select {
		case <-drained:
		case <-time.After(5 * time.Second):
			t.Fatal("the worker did not reach the unknown run")
		}
		if counts := h.actionCounts(t); counts[daemon.EventExecutionPortalWaiting] != 1 {
			t.Fatalf("journal actions = %v, want no wake by a refused activation", counts)
		}
		if err = os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		reply := handler.HandleControl(t.Context(), activate)
		if !reply.OK || reply.Result == nil || reply.Result.Generation == nil {
			t.Fatalf("activation = %+v", reply)
		}
		// The reply came while the resumed run is still in its first Git call.
		select {
		case ref := <-used:
			if ref.Generation != *reply.Result.Generation || ref.RepositoryID != "portal/app" {
				t.Fatalf("Git ref = %+v, want generation %d", ref, *reply.Result.Generation)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the activation did not wake the scheduler")
		}
		counts := h.actionCounts(t)
		close(release)
		if counts[daemon.EventExecutionPortalWaiting] != 1 || counts[daemon.EventExecutionPortalRebound] != 2 ||
			counts[daemon.EventExecutionSchedulerResume] != 1 {
			t.Fatalf("journal actions = %v, want one wait, one new rebound row and one resume", counts)
		}
		binding, found, err := h.store.RunPortalBinding(t.Context(), planControllerRunID)
		if err != nil || !found || binding.InstanceID != wakeInstance || binding.Retired ||
			binding.Generation != *reply.Result.Generation {
			t.Fatalf("binding = %+v, %v, %v, want this process", binding, found, err)
		}
	})

	t.Run("a daemon without execution activates", func(t *testing.T) {
		h := newExecutionWiringHarness(t)
		portal := openWakePortal(t, h.store, t.TempDir())
		if reply := runWakeDaemon(t, portal, nil).HandleControl(t.Context(), activate); !reply.OK {
			t.Fatalf("activation = %+v", reply)
		}
	})
}
