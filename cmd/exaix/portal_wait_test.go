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
		portal.scheduler = execution.scheduler
		if err = execution.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if reply := portal.HandlePortal(t.Context(), activate); reply.OK || reply.Reason != "activation_failed" {
			t.Fatalf("activation of a missing target = %+v", reply)
		}
		// The worker takes the lowest run ID first, so the failure of an unknown last run proves that it
		// has no other work.
		execution.scheduler.Notify("ffffffff-ffff-4fff-8fff-ffffffffffff")
		execution.scheduler.Start(t.Context())
		defer func() { _ = execution.scheduler.Wait(t.Context()) }()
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
		reply := portal.HandlePortal(t.Context(), activate)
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
		if reply := portal.HandlePortal(t.Context(), activate); !reply.OK {
			t.Fatalf("activation = %+v", reply)
		}
	})
}
