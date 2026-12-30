//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planControllerRunID   = leaf.RunID("11111111-2222-4333-8444-555555555555")
	planControllerRequest = leaf.RequestID("request-11111111")
	planControllerView    = "request-11111111_plan.md"
)

// seedPlanRun stores what a planned portal run leaves behind and returns the stored plan digest.
func seedPlanRun(t *testing.T, s *planningSetup, runs daemon.RunDirectoryFactory) leaf.Digest {
	t.Helper()
	run, err := schemas.EncodeRun(schemas.Run{
		RunID: planControllerRunID, RequestID: planControllerRequest, Deliverable: leaf.DeliverableCodeChange,
		Requester:     schemas.RunRequesterClaim{Subject: "local-operator"},
		Agent:         schemas.RunAgent{Blueprint: "coder", Model: "mock", Version: "1.0.0"},
		Repository:    schemas.RunRepository{ID: "portal/app", BaseRef: "main", BaseSHA: strings.Repeat("0", 40)},
		WorkingBranch: "feat/request-11111111", WorkflowVersion: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := schemas.EncodePlan(schemas.Plan{
		Description: "Change one file.",
		Steps:       schemas.Set([]schemas.PlanStep{{Step: 1, Title: "Edit", Description: "Edit the file."}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	publishPlanSlot(t, runs, l1.RunSlotRun, "definition", run)
	publishPlanSlot(t, runs, l1.RunSlotRequest, "source",
		[]byte("---\ntrace_id: "+string(planControllerRunID)+"\nagent_role: coder\n---\n\nDo it.\n"))
	publishPlanSlot(t, runs, l1.RunSlotPlan, daemon.PlanSlotItem, plan)
	digest := daemon.PlanReplyDigest(plan)
	seedPlanJournal(t, s, digest, daemon.PlanReplyDigest(run))
	return digest
}

func publishPlanSlot(t *testing.T, runs daemon.RunDirectoryFactory, kind, item string, data []byte) {
	t.Helper()
	publishRunSlot(t, runs, planControllerRunID, kind, item, data)
}

func publishRunSlot(
	t *testing.T, runs daemon.RunDirectoryFactory, runID leaf.RunID, kind, item string, data []byte,
) {
	t.Helper()
	directory, err := runs(runID)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(kind, item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = directory.PublishRunContent(t.Context(), slot, data); err != nil {
		t.Fatal(err)
	}
}

func seedPlanJournal(t *testing.T, s *planningSetup, digest, runDigest leaf.Digest) {
	t.Helper()
	submission, err := json.Marshal(map[string]any{
		"alias": "app", "generation": 1, "grant_id": "grant-portal-1", "expires_at": "2030-01-01T00:00:00Z",
		"file_sha256": string(digest), "request_id": string(planControllerRequest),
		"trace_id": string(planControllerRunID),
	})
	if err != nil {
		t.Fatal(err)
	}
	activated := portalActivatedInput(t, seedInstanceA, "/app", 1)
	_, err = s.journal.AppendInputs(t.Context(), []l1.JournalInput{activated, {
		ID: "portal-row", TraceID: string(planControllerRunID), Actor: "local-operator",
		ActionType: daemon.EventRequestPortalBound, Payload: submission, Timestamp: time.Now(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	seedPlanStatesWithRunDigest(t, s.journal, planControllerRunID, digest, runDigest)
}

// seedPlanStates appends the state events that leave a run in awaiting_plan_approval with this plan.
func seedPlanStates(t *testing.T, journal *checkpointedJournal, runID leaf.RunID, digest leaf.Digest) {
	t.Helper()
	seedPlanStatesWithRunDigest(t, journal, runID, digest, digest)
}

func seedPlanStatesWithRunDigest(
	t *testing.T, journal *checkpointedJournal, runID leaf.RunID,
	digest, runDigest leaf.Digest,
) {
	t.Helper()
	_, err := journal.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		events := []schemas.FactoryEvent{}
		entries := []l1.FactoryJournalEntry{}
		for _, state := range []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval} {
			eventDigest := digest
			if state == leaf.RunStatePlanning {
				eventDigest = runDigest
			}
			event, transitionErr := l0.TransitionRunState(runID, eventDigest, events, state)
			if transitionErr != nil {
				return transitionErr
			}
			events = append(events, event)
			entries = append(entries, l1.FactoryJournalEntry{Event: event, Envelope: l1.JournalEnvelope{
				ID: "state-" + string(runID) + "-" + string(state), Actor: "system", Timestamp: time.Now(),
			}})
		}
		if appendErr := tx.AppendFactoryEvents(runID, entries); appendErr != nil {
			return appendErr
		}
		revisionPayload, marshalErr := json.Marshal(l1.PlanRevisionState{
			RunID: runID, PlanDigest: digest, PlanRevision: 1,
		})
		if marshalErr != nil {
			return marshalErr
		}
		return tx.AppendInputs([]l1.JournalInput{{
			ID: "plan-revision-" + string(runID), TraceID: string(runID), Actor: "system",
			ActionType: daemon.EventPlanParsed, Payload: revisionPayload, Timestamp: time.Now(),
		}})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The controller runs against the real journal store, run root and view roots, whose contracts the
// package fakes repeat.
func TestPlanControllerOverDaemonStores(t *testing.T) {
	t.Parallel()
	s := newPlanningSetup(t)
	files, err := openPlanningFiles(s.root, s.startup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(files.Close)
	runRoot, cleanup, err := openPlanningRunRoot(s.root, s.startup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	runs := func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runRoot)
	}
	store := s.journal.Store
	digest := seedPlanRun(t, s, runs)
	const stale = "grant-aaaaaaaa-0000-4000-8000-000000000000"
	publishPlanSlot(t, runs, l1.RunSlotGrant, stale, []byte("leftover"))
	source := []byte("---\nstatus: review\n---\n\nPlan.\n")
	if err = files.plansRoot.WriteFile(planControllerView, source, 0o600); err != nil {
		t.Fatal(err)
	}
	controller, err := daemon.NewPlanController(daemon.PlanControllerConfig{
		Journal: store, Store: store, Runs: runs,
		PublishApproved: files.PublishApproved, Clock: time.Now, NewID: newUUIDv4,
		Logger: slog.New(slog.DiscardHandler),
		Config: func() daemon.PlanningConfigSnapshot {
			return daemon.PlanningConfigSnapshot{
				Config: schemas.Config{Portals: []schemas.PortalPermissions{{Alias: "app"}}},
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	approveAndShow(t, controller, digest)
	requireOneGrantAndView(t, runs, files)
}

func approveAndShow(t *testing.T, controller *daemon.PlanController, digest leaf.Digest) {
	t.Helper()
	req := daemon.ControlRequest{Version: daemon.ControlProtocolVersion, RunID: planControllerRunID}
	before := controller.Show(t.Context(), req)
	if !before.OK || before.Plan.State != leaf.RunStateAwaitingPlanApproval || before.Plan.ApprovalGrantID != "" {
		t.Fatalf("show = %+v", before)
	}
	req.PlanDigest, req.RequestID = digest, "approve-1"
	approved := controller.Approve(t.Context(), req)
	if !approved.OK || approved.Plan.ApprovalGrantID == "" {
		t.Fatalf("approve = %+v", approved)
	}
	for name, resp := range map[string]daemon.ControlResponse{
		"replay": controller.Approve(t.Context(), req), "show": controller.Show(t.Context(), req),
	} {
		if !resp.OK || !reflect.DeepEqual(resp.Plan, approved.Plan) {
			t.Errorf("%s = %+v %+v, want %+v", name, resp, resp.Plan, approved.Plan)
		}
	}
	req.RequestID = "approve-2"
	if resp := controller.Approve(t.Context(), req); resp.OK || resp.Reason != daemon.PlanReasonStateConflict {
		t.Errorf("second approval = %+v", resp)
	}
}

func requireOneGrantAndView(t *testing.T, runs daemon.RunDirectoryFactory, files daemonRequestFiles) {
	t.Helper()
	directory, err := runs(planControllerRunID)
	if err != nil {
		t.Fatal(err)
	}
	slots, err := directory.ListRunContent(t.Context(), l1.RunSlotGrant)
	if err != nil || len(slots) != 1 || strings.Contains(slots[0].Item, "aaaaaaaa") {
		t.Errorf("grant slots = %v %v", slots, err)
	}
	view, err := files.activeRoot.ReadFile(planControllerView)
	if err != nil || !strings.Contains(string(view), "status: approved") {
		t.Errorf("active view = %q %v", view, err)
	}
	if _, err = files.plansRoot.Stat(planControllerView); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("plans source = %v", err)
	}
}

func TestApprovalHookReturnsHandoffError(t *testing.T) {
	t.Parallel()
	if approvalHook(nil) != nil {
		t.Error("a daemon without execution has an approval hook")
	}
	s := newPlanningSetup(t)
	files, err := openPlanningFiles(s.root, s.startup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(files.Close)
	runRoot, cleanup, err := openPlanningRunRoot(s.root, s.startup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	runs := func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runRoot)
	}
	store := s.journal.Store
	digest := seedPlanRun(t, s, runs)
	if err = files.plansRoot.WriteFile(
		planControllerView, []byte("---\nstatus: review\n---\n\nPlan.\n"), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	noIDs := errors.New("no IDs at /home/operator")
	handoff, err := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
		Journal: store, Runs: runs, Clock: time.Now, Logger: logger,
		NewID:     func() (string, error) { return "", noIDs },
		Approvals: store, Scanner: store,
	})
	if err != nil {
		t.Fatal(err)
	}
	controller, err := newDaemonPlanController(
		s.journal, runs, files, fixedPlanningConfig(daemon.PlanningConfigSnapshot{
			Config: schemas.Config{Portals: []schemas.PortalPermissions{{Alias: "app"}}},
		}), 0, logger, planControllerOptions{execution: daemonExecution{handoff: handoff}},
	)
	if err != nil {
		t.Fatal(err)
	}
	approved := controller.Approve(t.Context(), daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, RunID: planControllerRunID,
		PlanDigest: digest, RequestID: "approve-1",
	})
	if !approved.OK {
		t.Fatalf("a handoff error failed the approval: %+v", approved)
	}
	records := scenarioLogRecords(logs.String(), daemon.RecordExecutionHandoffFailed)
	if len(records) != 1 || records[0]["run_id"] != string(planControllerRunID) ||
		records[0]["reason"] != "handoff_failed" {
		t.Fatalf("handoff failure records = %v, want one with the reason", records)
	}
	if hookErr := approvalHook(handoff)(t.Context(), planControllerRunID); !errors.Is(hookErr, noIDs) {
		t.Fatalf("approval hook = %v, want the handoff error", hookErr)
	}
}

// fixedPlanningConfig returns a planning config source that never changes.
func fixedPlanningConfig(snapshot daemon.PlanningConfigSnapshot) func() daemon.PlanningConfigSnapshot {
	return func() daemon.PlanningConfigSnapshot { return snapshot }
}
