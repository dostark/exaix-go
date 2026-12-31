package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type recordedPlanView struct {
	filename string
	data     []byte
}

type recordingPlanViews struct {
	mu     sync.Mutex
	writes []recordedPlanView
	err    error
}

func (v *recordingPlanViews) WritePlanView(ctx context.Context, filename string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return v.err
	}
	v.writes = append(v.writes, recordedPlanView{filename: filename, data: append([]byte(nil), data...)})
	return nil
}

func (v *recordingPlanViews) setError(err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.err = err
}

func (v *recordingPlanViews) snapshot() []recordedPlanView {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]recordedPlanView(nil), v.writes...)
}

type recoveryPlanReader struct{ journal *planJournal }

func (r recoveryPlanReader) PlanRevisions(
	ctx context.Context, runID leaf.RunID,
) ([]l1.PlanRevisionState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.journal.mu.Lock()
	defer r.journal.mu.Unlock()
	return findRevisions(r.journal.rows, runID)
}

func (r recoveryPlanReader) PlanRevisedByRun(
	ctx context.Context, runID leaf.RunID,
) (l1.PlanRevisedState, bool, error) {
	if err := ctx.Err(); err != nil {
		return l1.PlanRevisedState{}, false, err
	}
	r.journal.mu.Lock()
	defer r.journal.mu.Unlock()
	for _, row := range reverseRows(r.journal.rows) {
		if row.ActionType != daemon.EventPlanRevised || row.TraceID != string(runID) {
			continue
		}
		state, err := l1.DecodePlanRevisedState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return l1.PlanRevisedState{}, false, err
		}
		if state.RunID != runID {
			return l1.PlanRevisedState{}, false, l1.ErrJournalRowMismatch
		}
		return state, true, nil
	}
	return l1.PlanRevisedState{}, false, nil
}

func (r recoveryPlanReader) PlanRevisionCommittedAt(
	ctx context.Context, runID leaf.RunID,
) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	r.journal.mu.Lock()
	defer r.journal.mu.Unlock()
	for _, row := range reverseRows(r.journal.rows) {
		if row.TraceID != string(runID) ||
			(row.ActionType != daemon.EventPlanParsed && row.ActionType != daemon.EventPlanCreated) {
			continue
		}
		state, err := l1.DecodePlanRevisionState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return time.Time{}, err
		}
		if state.RunID != runID {
			return time.Time{}, l1.ErrJournalRowMismatch
		}
		return row.Timestamp.UTC(), nil
	}
	return time.Time{}, &l1.RunDirectoryError{Category: l1.RunErrorMissing}
}

func reverseRows(rows []l1.JournalInput) []l1.JournalInput {
	out := make([]l1.JournalInput, 0, len(rows))
	for _, row := range slices.Backward(rows) {
		out = append(out, row)
	}
	return out
}

func recoveryRequestSource(runID leaf.RunID) []byte {
	return []byte("---\ntrace_id: " + string(runID) + "\nagent_role: coder\n---\n\nDo it.\n")
}

func publishRecoveryAdmission(
	t *testing.T, f *planFixture, source []byte,
) {
	t.Helper()
	parsed, err := l0.ParseRequestFile(string(source))
	if err != nil {
		t.Fatal(err)
	}
	tenant := leaf.TenantID("local")
	if f.run.Requester.Tenant.IsSet() {
		tenant = f.run.Requester.Tenant.Value
	}
	if !f.run.Requester.Tenant.IsSet() {
		f.run.Requester.Tenant = schemas.Set(tenant)
		f.replaceSlot(l1.RunSlotRun, "definition", f.encodeRun(f.run))
	}
	sum := sha256.Sum256(source)
	admitted, err := l0.BuildAdmittedRun(parsed, l0.LocalIngressFacts{
		TenantID: tenant, PrincipalID: f.run.Requester.Subject, AdapterID: "workspace-request-watcher",
		Filename: string(f.run.RequestID) + ".md", FileSHA256: leaf.Digest(hex.EncodeToString(sum[:])),
		Model: f.run.Agent.Model, Blueprint: f.run.Agent.Blueprint, WorkflowVer: f.run.WorkflowVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	if admitted.RunID != f.run.RunID || admitted.FactoryRequest.RequestID != f.run.RequestID {
		t.Fatalf("admitted run %q request %q, want %q and %q",
			admitted.RunID, admitted.FactoryRequest.RequestID, f.run.RunID, f.run.RequestID)
	}
	f.publish(l1.RunSlotRequest, "source", source)
	f.publish(l1.RunSlotRequest, "ingress", admitted.RequestJSON)
	recordRecoveryAdmissionRow(t, f, admitted, string(f.run.RequestID)+".md")
}

func recordRecoveryAdmissionRow(
	t *testing.T, f *planFixture, admitted l0.AdmittedRun, filename string,
) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"ingress_key": admitted.IngressKey, "run_id": string(admitted.RunID),
		"request_id":  string(admitted.FactoryRequest.RequestID),
		"file_sha256": string(admitted.FileSHA256),
	})
	if err != nil {
		t.Fatal(err)
	}
	target := filename
	runRaw, err := f.directory().ReadRunContent(
		t.Context(), l1.RunSlot{Kind: l1.RunSlotRun, Item: "definition"},
	)
	if err != nil {
		t.Fatal(err)
	}
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	f.journal.rows = append(f.journal.rows, l1.JournalInput{
		ID: "recovery-ingress-admission", TraceID: string(admitted.RunID), Actor: "system",
		ActionType: daemon.EventFactoryIngressAdmitted, Target: &target, Payload: payload,
		Timestamp: planClockValue(),
	})
	runDigest := daemon.PlanReplyDigest(runRaw)
	for index := range f.journal.events {
		event := &f.journal.events[index]
		if event.Type == schemas.FactoryEventRunStateChanged && event.RecordID == string(f.run.RunID) {
			event.ContentDigest = runDigest
			return
		}
	}
	t.Fatal("no run state event for admission digest")
}

func updateRecoveryAdmissionRow(
	t *testing.T, f *planFixture, edit func(map[string]any),
) {
	t.Helper()
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	for index := range f.journal.rows {
		row := &f.journal.rows[index]
		if row.ActionType != daemon.EventFactoryIngressAdmitted {
			continue
		}
		payload := map[string]any{}
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		edit(payload)
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		row.Payload = raw
		return
	}
	t.Fatal("no ingress admission row")
}

func appendRecoveryRevisedRow(t *testing.T, f *planFixture) {
	t.Helper()
	state := l1.PlanRevisedState{
		RunID: f.run.RunID, RequestID: f.run.RequestID, ReplayRequestID: "revise-request-1",
		PlanDigest: f.planDigest, PlanRevision: 1, RevisedBy: planSubject,
		RevisedAt: "2026-03-04T05:06:07.891Z", Feedback: "split step two",
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = l1.DecodePlanRevisedState(raw, schemas.DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	f.journal.rows = append(f.journal.rows, l1.JournalInput{
		ID: "plan-revised-1", TraceID: string(f.run.RunID),
		Actor: "system", ActionType: daemon.EventPlanRevised, Payload: raw,
		Timestamp: planClockValue(),
	})
}

func newRecoveryContinuation(
	t *testing.T, f *planFixture, views *recordingPlanViews, attempts *queuedPlanAttempts,
) *daemon.PlanContinuation {
	t.Helper()
	reader := recoveryPlanReader{journal: f.journal}
	continuation, err := daemon.NewPlanContinuation(daemon.PlanContinuationConfig{
		Journal: f.journal, Runs: fixtureRunDirectory(f),
		Blueprints: fakeBlueprintSource{role: "coder", content: "You are a planner."},
		Skills:     &fakeSkills{}, Attempts: attempts.RunPlanAttempt,
		Tokens: (fakeTokens{}).RunTokenSummary,
		Views:  views.WritePlanView,
		Image: "registry.example/planner@sha256:" +
			"1111111111111111111111111111111111111111111111111111111111111111",
		Model: "mock/model", PolicyRevision: "gen-1",
		ConfigSource: daemon.StaticPlanningConfig(l1.StartupConfig{Generation: "gen-1"}),
		Clock:        planClockValue, NewID: f.newID,
		Logger:    slog.New(slog.NewJSONHandler(f.logs, nil)),
		Revisions: reader, Recovery: reader,
	})
	if err != nil {
		t.Fatalf("NewPlanContinuation: %v", err)
	}
	return continuation
}

func removePlanRevisionRowsForRecovery(t *testing.T, f *planFixture) {
	t.Helper()
	f.journal.removeRows(daemon.EventPlanParsed)
	f.journal.removeRows(daemon.EventPlanCreated)
	f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
}

func recoveryStateEventsCount(f *planFixture) int {
	return len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
}

func viewText(t *testing.T, view recordedPlanView) string {
	t.Helper()
	if !strings.HasSuffix(view.filename, "_plan.md") {
		t.Fatalf("view filename = %q, want _plan.md suffix", view.filename)
	}
	return string(view.data)
}
