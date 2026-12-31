//go:build linux

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

type recoveryStepStub struct{}

func (recoveryStepStub) ExecuteStep(
	context.Context, leaf.RunID, int, schemas.ApprovalGrant,
) (daemon.StepOutcome, error) {
	return daemon.StepOutcome{}, nil
}

func (recoveryStepStub) CommitAcceptedStep(
	context.Context, leaf.RunID, int, schemas.ApprovalGrant, daemon.StepOutcome,
) (daemon.CommitStepOutcome, error) {
	return daemon.CommitStepOutcome{}, nil
}

func (recoveryStepStub) IssueEffectIntent(
	context.Context, leaf.RunID, int, schemas.ApprovalGrant, daemon.StepOutcome,
) (daemon.EffectIntentState, error) {
	return daemon.EffectIntentState{}, nil
}

func (recoveryStepStub) ReconcilePendingEffect(
	context.Context, leaf.RunID,
) (daemon.ReconcileOutcome, error) {
	return daemon.ReconcileOutcome{}, nil
}

type recoverySkillStub struct{}

func (recoverySkillStub) LoadSkills(
	context.Context, daemon.SkillLoadRequest,
) (daemon.SkillLoadResult, error) {
	return daemon.SkillLoadResult{}, nil
}

func recoveryTokens(context.Context, string) (*l0.PlanTokenSummary, error) {
	//nolint:nilnil // no usage rows is a valid empty result.
	return nil, nil
}

func recoveryAttempt(context.Context, daemon.PlanAttemptSpec) (daemon.PlanAttemptResult, error) {
	return daemon.PlanAttemptResult{
		Category: daemon.AttemptCategoryCompleted,
		Reply: []byte(`{"envelope":{"schema_version":1,"outcome":"code_delivery","summary":"Plan",` +
			`"criteria":[],"subtasks":[{"id":"s1","tier":"workhorse","owned_globs":[],"goal":"One"}]},` +
			`"plan":{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}}`),
	}, nil
}

type recoveryStoreSnapshot struct {
	setup *planningSetup
	files daemonRequestFiles
	runs  daemon.RunDirectoryFactory
	logs  *bytes.Buffer
}

func newRecoveryStoreSnapshot(t *testing.T) recoveryStoreSnapshot {
	t.Helper()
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
	s.journal.SetRunSlotReader(daemon.NewEffectSlotReader(runs))
	return recoveryStoreSnapshot{setup: s, files: files, runs: runs, logs: &bytes.Buffer{}}
}

func publishRecoveryRequestSlots(
	t *testing.T, s *planningSetup, runs daemon.RunDirectoryFactory,
	runID leaf.RunID, requestID leaf.RequestID,
) {
	t.Helper()
	source := []byte("---\ntrace_id: " + string(runID) + "\nagent_role: coder\n---\n\nDo it.\n")
	requestBytes, err := schemas.EncodeFactoryRequest(schemas.FactoryRequest{
		RequestID: requestID, Deliverable: leaf.DeliverableCodeChange, Objective: "Do it.",
		Scope: schemas.RequestScope{},
		Ingress: schemas.IngressProvenance{
			Source: leaf.IngressLocal, SourceRef: string(requestID) + ".md",
			ExternalEventID: string(requestID) + ".md", SenderClaim: "local-operator",
		},
		Requester: schemas.RunRequesterClaim{Subject: "local-operator"},
	})
	if err != nil {
		t.Fatal(err)
	}
	publishRunSlot(t, runs, runID, l1.RunSlotRequest, "source", source)
	publishRunSlot(t, runs, runID, l1.RunSlotRequest, "ingress", requestBytes)
	digest := daemon.PlanReplyDigest(source)
	payload, err := json.Marshal(map[string]any{
		"ingress_key": string(digest), "run_id": string(runID),
		"request_id": string(requestID), "file_sha256": string(digest),
	})
	if err != nil {
		t.Fatal(err)
	}
	target := string(requestID) + ".md"
	if _, err = s.journal.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "recovery-ingress-admission", TraceID: string(runID), Actor: "system",
		ActionType: daemon.EventFactoryIngressAdmitted, Target: &target, Payload: payload,
		Timestamp: time.Now().UTC(),
	}}); err != nil {
		t.Fatal(err)
	}
}

func newRecoveryStoreContinuation(
	t *testing.T, s *planningSetup, runs daemon.RunDirectoryFactory,
	files daemonRequestFiles, logs *bytes.Buffer,
) *daemon.PlanContinuation {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	continuation, err := daemon.NewPlanContinuation(daemon.PlanContinuationConfig{
		Journal: s.journal, Runs: runs, Blueprints: wiringBlueprintSource{},
		Skills: recoverySkillStub{}, Attempts: recoveryAttempt, Tokens: recoveryTokens,
		Views: files.WritePlanView,
		Image: wiringWorkerImage, Model: "mock", PolicyRevision: "gen-1",
		ConfigSource: fixedPlanningConfig(daemon.PlanningConfigSnapshot{Generation: "gen-1"}),
		Clock:        time.Now, NewID: newUUIDv4, Logger: logger,
		Revisions: s.journal.Store, Recovery: s.journal.Store,
	})
	if err != nil {
		t.Fatalf("NewPlanContinuation: %v", err)
	}
	return continuation
}

func newRecoveryStoreScheduler(
	t *testing.T, s *planningSetup, runs daemon.RunDirectoryFactory,
	continuation daemon.PlanningRecovery, logs *bytes.Buffer,
) *daemon.StepScheduler {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	store := s.journal.Store
	rt := daemon.ExecutionRuntime{
		Journal: store, Runs: runs, Clock: time.Now, NewID: newUUIDv4, Logger: logger,
	}
	config := fixedPlanningConfig(daemon.PlanningConfigSnapshot{Generation: "gen-1"})
	parks, err := daemon.NewParkWriter(daemon.ParkWriterConfig{
		ExecutionRuntime: rt, Config: config,
	})
	if err != nil {
		t.Fatal(err)
	}
	handoff, err := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
		ExecutionRuntime: rt, Approvals: store, Scanner: store,
	})
	if err != nil {
		t.Fatal(err)
	}
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: rt, Parks: parks, State: store, Progress: store,
		Revisions: store, Recovery: continuation, Handoff: handoff,
		Executor: recoveryStepStub{}, Runtime: wiringReclaimer{},
		Portals: store, ActivePortals: wiringActivePortals{instance: seedInstanceA},
		Git: &wiringGitResolver{git: &wiringPortalGit{}}, Config: config,
	})
	if err != nil {
		t.Fatalf("NewStepScheduler: %v", err)
	}
	return scheduler
}

func appendRecoveryStoreStates(
	t *testing.T, store *journalstore.Store, runID leaf.RunID,
	digest leaf.Digest, states ...leaf.RunState,
) {
	t.Helper()
	_, err := store.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		events, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		entries := make([]l1.FactoryJournalEntry, 0, len(states))
		for index, state := range states {
			event, transitionErr := l0.TransitionRunState(runID, digest, events, state)
			if transitionErr != nil {
				return transitionErr
			}
			events = append(events, event)
			entries = append(entries, l1.FactoryJournalEntry{
				Envelope: l1.JournalEnvelope{
					ID: fmt.Sprintf("recovery-state-%d", index), TraceID: string(runID),
					Actor: "system", Timestamp: time.Now().UTC(),
				},
				Event: event,
			})
		}
		return tx.AppendFactoryEvents(runID, entries)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDaemonStartupRecoveryReRendersSQLiteSnapshotViewDeterministically(t *testing.T) {
	t.Parallel()
	snapshot := newRecoveryStoreSnapshot(t)
	s := snapshot.setup
	seedPlanRun(t, s, snapshot.runs)
	publishRecoveryRequestSlots(t, s, snapshot.runs, planControllerRunID, planControllerRequest)
	continuation := newRecoveryStoreContinuation(t, s, snapshot.runs, snapshot.files, snapshot.logs)
	scheduler := newRecoveryStoreScheduler(t, s, snapshot.runs, continuation, snapshot.logs)
	if err := scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("first Reconcile: %v", err)
	}
	viewPath := filepath.Join(s.root, "Workspace", "Plans", planControllerView)
	first, err := os.ReadFile(viewPath)
	if err != nil {
		t.Fatalf("read recovered view: %v", err)
	}
	secondScheduler := newRecoveryStoreScheduler(t, s, snapshot.runs, continuation, snapshot.logs)
	if err = secondScheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	second, err := os.ReadFile(viewPath)
	if err != nil {
		t.Fatalf("read second view: %v", err)
	}
	if len(first) == 0 || !bytes.Equal(first, second) {
		t.Fatalf("re-rendered view differs: first=%d bytes second=%d bytes", len(first), len(second))
	}
	if !strings.Contains(strings.Join(strings.Fields(snapshot.logs.String()), ""), `"msg":"run.recovered"`) {
		t.Fatalf("logs lack run.recovered: %s", snapshot.logs.String())
	}
}

func TestDaemonStartupRecoveryResumesSQLiteSnapshotRevisionBeforeSlot(t *testing.T) {
	t.Parallel()
	snapshot := newRecoveryStoreSnapshot(t)
	s := snapshot.setup
	digest := seedPlanRun(t, s, snapshot.runs)
	publishRecoveryRequestSlots(t, s, snapshot.runs, planControllerRunID, planControllerRequest)
	revised, err := json.Marshal(l1.PlanRevisedState{
		RunID: planControllerRunID, RequestID: planControllerRequest, ReplayRequestID: "revise-1",
		PlanDigest: digest, PlanRevision: 1, RevisedBy: "uid:1000",
		RevisedAt: "2026-12-20T10:00:00.000Z", Feedback: "split step two",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.journal.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "revise-row", TraceID: string(planControllerRunID), Actor: "system",
		ActionType: daemon.EventPlanRevised, Payload: revised, Timestamp: time.Now().UTC(),
	}}); err != nil {
		t.Fatal(err)
	}
	appendRecoveryStoreStates(t, s.journal.Store, planControllerRunID, digest, leaf.RunStatePlanning)
	continuation := newRecoveryStoreContinuation(t, s, snapshot.runs, snapshot.files, snapshot.logs)
	scheduler := newRecoveryStoreScheduler(t, s, snapshot.runs, continuation, snapshot.logs)
	if err = scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	events, err := s.journal.RunEvents(t.Context(), planControllerRunID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := l0.FoldRunState(planControllerRunID, events)
	if err != nil || state != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q, %v; want awaiting_plan_approval", state, err)
	}
	directory, err := snapshot.runs(planControllerRunID)
	if err != nil {
		t.Fatal(err)
	}
	item, err := l1.PlanSlotItemForRevision(2)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = directory.ReadRunContent(t.Context(), slot); err != nil {
		t.Fatalf("plan-v2 slot: %v", err)
	}
	if !strings.Contains(snapshot.logs.String(), `"reason":"planning_resumed"`) {
		t.Fatalf("logs lack planning_resumed: %s", snapshot.logs.String())
	}
}

func TestDaemonStartupRecoveryParksCorruptSQLiteSnapshotSlot(t *testing.T) {
	t.Parallel()
	snapshot := newRecoveryStoreSnapshot(t)
	s := snapshot.setup
	digest := seedPlanRun(t, s, snapshot.runs)
	publishRecoveryRequestSlots(t, s, snapshot.runs, planControllerRunID, planControllerRequest)
	appendRecoveryStoreStates(t, s.journal.Store, planControllerRunID, digest,
		leaf.RunStateExecuting, leaf.RunStateHandover)
	descriptor := filepath.Join(s.root, s.startup.Config.Paths.Runtime, planningRunsResource,
		string(planControllerRunID), "slots", l1.RunSlotPlan, daemon.PlanSlotItem)
	if err := os.Remove(descriptor); err != nil {
		t.Fatal(err)
	}
	continuation := newRecoveryStoreContinuation(t, s, snapshot.runs, snapshot.files, snapshot.logs)
	scheduler := newRecoveryStoreScheduler(t, s, snapshot.runs, continuation, snapshot.logs)
	if err := scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	events, err := s.journal.RunEvents(t.Context(), planControllerRunID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := l0.FoldRunState(planControllerRunID, events)
	if err != nil || state != leaf.RunStateParked {
		t.Fatalf("state = %q, %v; want parked", state, err)
	}
	var escalationID string
	for _, event := range events {
		if event.Type == schemas.FactoryEventRunStateChanged && event.EscalationID.IsSet() {
			escalationID = string(event.EscalationID.Value)
		}
	}
	if escalationID == "" {
		t.Fatal("park event has no escalation id")
	}
	slot, err := l1.NewRunSlot(l1.RunSlotEscalation, escalationID)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := snapshot.runs(planControllerRunID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := directory.ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatal(err)
	}
	escalation, err := schemas.DecodeEscalation(raw, schemas.DefaultLimits())
	if err != nil || escalation.Context != daemon.PlanReasonRunContentUnrecoverable {
		t.Fatalf("escalation = %+v, %v; want %s", escalation, err, daemon.PlanReasonRunContentUnrecoverable)
	}
}

func TestDaemonBootRefusesBrokenJournalChainWithoutAppendingRows(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	mkdirChmod(t, filepath.Join(root, ".exa"), 0o700)
	journalPath := filepath.Join(root, ".exa", "journal.db")
	store, err := journalstore.Open(journalPath, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	ack, err := store.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "seed-row", TraceID: "seed-trace", Actor: "system", ActionType: "seed.row",
		Payload: []byte("{}"), Timestamp: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
	}})
	if err != nil || ack.Rows != 1 {
		t.Fatalf("seed append = %+v, %v", ack, err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(),
		"UPDATE activity SET payload = ? WHERE id = ?", `{"tampered":true}`, "seed-row"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	before := readDaemonActivityRows(t, journalPath)
	got := runExaix(t, binary, "daemon", "--config", cfgPath)
	if got.code != wantInvalid || !strings.Contains(got.stderr, daemonErrorPrefix+"journal_failed") ||
		!strings.Contains(got.stderr, `"stop_reason":"journal_failed"`) {
		t.Fatalf("broken chain boot = %+v, want journal_failed journal refusal", got)
	}
	after := readDaemonActivityRows(t, journalPath)
	if len(after) != len(before) {
		t.Fatalf("broken chain boot appended rows: before=%d after=%d", len(before), len(after))
	}
	assertNoSocket(t, root)
}
