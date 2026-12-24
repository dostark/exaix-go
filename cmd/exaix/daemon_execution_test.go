//go:build linux

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

var (
	_ daemonExecutionJournal = (*journalstore.Store)(nil)
	_ daemonExecutionJournal = (*checkpointedJournal)(nil)
)

func readSource(t *testing.T, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

//nolint:gocognit,gocyclo // The test checks each required wiring point.
func TestBuiltDaemonWiresExecutionScheduler(t *testing.T) {
	t.Run("openExecution returns zero for absent image or attempts", func(t *testing.T) {
		execution, err := openExecution(executionResources{})
		if err != nil || execution.handoff != nil || execution.scheduler != nil {
			t.Fatalf("zero execution = %+v, err=%v", execution, err)
		}
	})

	t.Run("planning constructs execution and wires the approved hook", func(t *testing.T) {
		s := newPlanningSetup(t)
		s.config = staticPlanningSource{snapshot: daemon.PlanningConfigSnapshot{
			Config: schemas.Config{
				Portals: []schemas.PortalPermissions{{Alias: "app"}},
				Agents:  schemas.AgentsConfig{DefaultModel: "mock", MaxIterations: 10, TimeoutSec: 60},
			},
			Generation: "gen-1",
		}}
		planning, err := s.open()
		if err != nil {
			t.Fatalf("openDaemonPlanning: %v", err)
		}
		if planning.planControl == nil || planning.controller == nil || planning.execution.handoff == nil ||
			planning.execution.scheduler == nil || planning.close == nil {
			t.Fatalf("planning wiring = %+v", planning)
		}
		digest := seedPlanRun(t, s, planning.runs)
		shown := planning.planControl.Show(t.Context(), daemon.ControlRequest{
			Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanShow,
			RunID: planControllerRunID, Peer: daemon.PeerIdentity{UID: s.owner},
		})
		if !shown.OK || shown.Plan == nil || shown.Plan.State != leaf.RunStateAwaitingPlanApproval {
			t.Fatalf("plan show = %+v", shown)
		}
		approved := planning.planControl.Approve(t.Context(), daemon.ControlRequest{
			Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanApprove,
			RunID: planControllerRunID, PlanDigest: digest, RequestID: "approve-wire-1",
			Peer: daemon.PeerIdentity{UID: s.owner},
		})
		if !approved.OK || approved.Plan == nil {
			t.Fatalf("plan approve = %+v", approved)
		}
		if approved.Plan.State != leaf.RunStateExecuting {
			t.Fatalf("approved state = %q, want executing after OnApproved handoff", approved.Plan.State)
		}
		store, ok := s.journal.(*journalstore.Store)
		if !ok {
			t.Fatalf("journal type = %T", s.journal)
		}
		events, err := store.RunEvents(t.Context(), planControllerRunID)
		if err != nil {
			t.Fatal(err)
		}
		state, err := l0.FoldRunState(planControllerRunID, events)
		if err != nil || state != leaf.RunStateExecuting {
			t.Fatalf("journal state = %q, %v, want executing", state, err)
		}
		planning.close()
		planning.close()
	})

	t.Run("shared park writer, scheduler placement and lifecycle wiring", func(t *testing.T) {
		execution := readSource(t, "daemon_execution.go")
		for _, want := range []string{
			"daemon.NewParkWriter(daemon.ParkWriterConfig{",
			"Parks: parks,", "daemon.NewExecutionHandoff(",
			"daemon.NewStepExecutor(daemon.StepExecutorConfig{",
			"daemon.NewStepScheduler(daemon.StepSchedulerConfig{",
			"return daemonExecution{handoff: handoff, scheduler: scheduler}",
		} {
			if !strings.Contains(execution, want) {
				t.Errorf("daemon_execution.go omits %q", want)
			}
		}
		if strings.Count(execution, "Parks: parks,") != 2 {
			t.Errorf("openExecution does not inject one shared Parks into both configs")
		}
		if strings.Count(execution, "daemon.NewParkWriter(") != 1 {
			t.Errorf("openExecution creates more than one ParkWriter")
		}
		planningSource := readSource(t, "daemon_planning.go")
		if !strings.Contains(planningSource, "openExecution(executionResources{") ||
			!strings.Contains(planningSource, "OnApproved: approvalHook(") ||
			!strings.Contains(planningSource, "newDaemonPlanController(") ||
			!strings.Contains(planningSource, "Broker: portal.broker") ||
			!strings.Contains(planningSource, "OnApproved") {
			t.Errorf("daemon_planning.go misses execution or OnApproved wiring")
		}
		openIndex := strings.Index(planningSource, "execution, err := openExecution(executionResources{")
		if openIndex < 0 ||
			!strings.Contains(planningSource[openIndex:], "planControl, err := newDaemonPlanController(") {
			t.Errorf("openExecution is not called before the plan controller")
		}
		daemonSource := readSource(t, "daemon.go")
		if !strings.Contains(daemonSource, "layer.planning") ||
			!strings.Contains(daemonSource, "ExecutionScheduler: planning.execution.scheduler") ||
			!strings.Contains(daemonSource, "defer planning.close()") ||
			!strings.Contains(daemonSource, "PlanControl:") {
			t.Errorf("daemon.go misses planning seam, scheduler assignment or close ownership")
		}
		serviceSource := readSource(t, "../../internal/daemon/service.go")
		for _, want := range []string{
			"ExecutionScheduler *StepScheduler",
			"startup.ExecutionScheduler.Start(ctx)",
			"startup.ExecutionScheduler.Reconcile(ctx)",
			"waitScheduler(teardownCtx, \"finish_lifecycle\")",
			"waitScheduler(teardownCtx, \"stop_on_signal\")",
			"waitScheduler(teardownCtx, \"abort_start\")",
		} {
			if !strings.Contains(serviceSource, want) {
				t.Errorf("service.go omits %q", want)
			}
		}
		if strings.Index(serviceSource, "waitScheduler(teardownCtx, \"finish_lifecycle\")") >
			strings.Index(serviceSource, "EventDaemonStopped, reason, false") {
			t.Errorf("scheduler wait is not before daemon.stopped")
		}
	})

	t.Run("handoff config seam carries the notification hook", func(t *testing.T) {
		execution := readSource(t, "daemon_execution.go")
		if !strings.Contains(execution, "Notify: func(runID leaf.RunID)") ||
			!strings.Contains(execution, "scheduler.Notify(runID)") {
			t.Errorf("openExecution does not wire scheduler notification")
		}
	})
}
