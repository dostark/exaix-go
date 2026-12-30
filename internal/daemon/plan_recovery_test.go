package daemon_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestRecoverPlanningResumesInitialPlanning(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning}
	})
	removePlanRevisionRowsForRecovery(t, f)
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	views := &recordingPlanViews{}
	attempts := &queuedPlanAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	cont := newRecoveryContinuation(t, f, views, attempts)

	if err := cont.RecoverPlanning(t.Context(), f.run.RunID); err != nil {
		t.Fatalf("RecoverPlanning: %v", err)
	}
	if attempts.count() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts.count())
	}
	if got := lastParkRunState(f); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q, want awaiting_plan_approval", got)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.directory().ReadRunContent(t.Context(), slot); err != nil {
		t.Fatalf("plan-v1 slot: %v", err)
	}
	if views := views.snapshot(); len(views) != 1 ||
		views[0].filename != string(f.run.RequestID)+"_plan.md" {
		t.Fatalf("written views = %+v, want one plan view", views)
	}
}

func TestRecoverPlanningResumesPendingRevisionWithFeedback(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStatePlanning,
		}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	appendRecoveryRevisedRow(t, f)
	views := &recordingPlanViews{}
	attempts := &queuedPlanAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	cont := newRecoveryContinuation(t, f, views, attempts)

	if err := cont.RecoverPlanning(t.Context(), f.run.RunID); err != nil {
		t.Fatalf("RecoverPlanning: %v", err)
	}
	if attempts.count() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts.count())
	}
	if len(attempts.prompts) != 1 || !strings.Contains(attempts.prompts[0], "split step two") {
		t.Fatalf("prompt lacks revision feedback: %v", attempts.prompts)
	}
	item, err := l1.PlanSlotItemForRevision(2)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.directory().ReadRunContent(t.Context(), slot); err != nil {
		t.Fatalf("plan-v2 slot: %v", err)
	}
	if got := lastParkRunState(f); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q, want awaiting_plan_approval", got)
	}
}

func TestRecoverPlanningRefusesConflictingOrphanPlanSlot(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStatePlanning,
		}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	appendRecoveryRevisedRow(t, f)
	orphanPlan := schemas.Plan{
		Description: "Orphaned plan",
		Steps: schemas.Set([]schemas.PlanStep{{
			Step: 1, Title: "Orphan", Description: "Orphan step.",
		}}),
	}
	orphanRaw, err := schemas.EncodePlan(orphanPlan)
	if err != nil {
		t.Fatal(err)
	}
	f.publish(l1.RunSlotPlan, "plan-v2", orphanRaw)
	views := &recordingPlanViews{}
	attempts := &queuedPlanAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	cont := newRecoveryContinuation(t, f, views, attempts)

	err = cont.RecoverPlanning(t.Context(), f.run.RunID)
	if reason, ok := runContentRefusalForTest(err); !ok ||
		reason != daemon.PlanReasonRunContentUnrecoverable {
		t.Fatalf("RecoverPlanning error = %v, want %s", err, daemon.PlanReasonRunContentUnrecoverable)
	}
	states, err := recoveryPlanReader{journal: f.journal}.PlanRevisions(t.Context(), f.run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range states {
		if state.PlanRevision >= 2 {
			t.Fatalf("revision committed from conflicting orphan slot: %+v", state)
		}
	}
	if writes := views.snapshot(); len(writes) != 0 {
		t.Fatalf("views written = %+v, want none", writes)
	}
}

func TestRecoverPlanningAcceptsMatchingOrphanPlanSlot(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStatePlanning,
		}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	appendRecoveryRevisedRow(t, f)
	replyPlan, err := l0.ParsePlanReply(validPlanReply)
	if err != nil {
		t.Fatal(err)
	}
	matchingRaw, err := schemas.EncodePlan(replyPlan)
	if err != nil {
		t.Fatal(err)
	}
	matchingDigest := daemon.PlanReplyDigest(matchingRaw)
	f.publish(l1.RunSlotPlan, "plan-v2", matchingRaw)
	views := &recordingPlanViews{}
	attempts := &queuedPlanAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	cont := newRecoveryContinuation(t, f, views, attempts)

	if err = cont.RecoverPlanning(t.Context(), f.run.RunID); err != nil {
		t.Fatalf("RecoverPlanning: %v", err)
	}
	states, err := recoveryPlanReader{journal: f.journal}.PlanRevisions(t.Context(), f.run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, state := range states {
		if state.PlanRevision == 2 && state.PlanDigest == matchingDigest {
			found = true
		}
	}
	if !found {
		t.Fatalf("revisions = %+v, want revision 2 with digest %s", states, matchingDigest)
	}
}

func TestRenderRecoveredPlanViewIsDeterministic(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
	})
	source := []byte("---\ntrace_id: " + string(f.run.RunID) +
		"\nagent_role: coder\nsubject: Keep the subject\n---\n\nDo it.\n")
	publishRecoveryAdmission(t, f, source)
	views := &recordingPlanViews{}
	cont := newRecoveryContinuation(t, f, views, &queuedPlanAttempts{})

	if err := cont.RenderPlanView(t.Context(), f.run.RunID); err != nil {
		t.Fatalf("first RenderPlanView: %v", err)
	}
	if err := cont.RenderPlanView(t.Context(), f.run.RunID); err != nil {
		t.Fatalf("second RenderPlanView: %v", err)
	}
	writes := views.snapshot()
	if len(writes) != 2 {
		t.Fatalf("view writes = %d, want 2", len(writes))
	}
	if writes[0].filename != string(f.run.RequestID)+"_plan.md" ||
		string(writes[0].data) != string(writes[1].data) {
		t.Fatalf("re-rendered views differ: %+v", writes)
	}
	text := viewText(t, writes[0])
	if !strings.Contains(text, "created_at: '2026-03-04T05:06:07.891Z'") ||
		!strings.Contains(text, "subject: Keep the subject") {
		t.Fatalf("view lacks deterministic timestamp or subject:\n%s", text)
	}
}

func TestRenderRecoveredPlanViewFailureLogsBoundedReasonAndKeepsState(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	views := &recordingPlanViews{}
	views.setError(errors.New("disk full at /home/secret/path"))
	cont := newRecoveryContinuation(t, f, views, &queuedPlanAttempts{})
	beforeEvents := recoveryStateEventsCount(f)

	if err := cont.RenderPlanView(t.Context(), f.run.RunID); err != nil {
		t.Fatalf("RenderPlanView on view failure: %v", err)
	}
	if got := recoveryStateEventsCount(f); got != beforeEvents {
		t.Fatalf("state events = %d, want %d", got, beforeEvents)
	}
	if got := lastParkRunState(f); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q, want awaiting_plan_approval", got)
	}
	records := f.records(daemon.RecordPlanViewWriteFailed)
	if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
		records[0]["request_id"] != string(f.run.RequestID) ||
		records[0]["reason"] != daemon.PlanViewReasonWriteFailed {
		t.Fatalf("view failure records = %v", records)
	}
	if strings.Contains(f.logs.String(), "/home/secret/path") {
		t.Fatalf("view failure log carries host text: %s", f.logs.String())
	}
}

func TestRenderRecoveredPlanViewRefusesMissingPlanSlot(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
	views := &recordingPlanViews{}
	cont := newRecoveryContinuation(t, f, views, &queuedPlanAttempts{})

	err := cont.RenderPlanView(t.Context(), f.run.RunID)
	if reason, ok := runContentRefusalForTest(err); !ok || reason != daemon.PlanReasonRunContentUnrecoverable {
		t.Fatalf("RenderPlanView error = %v, want %s", err, daemon.PlanReasonRunContentUnrecoverable)
	}
	if len(views.snapshot()) != 0 {
		t.Fatalf("views written = %d, want none", len(views.snapshot()))
	}
}

func runContentRefusalForTest(err error) (string, bool) {
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	if !ok || (runErr.Category != l1.RunErrorMissing && runErr.Category != l1.RunErrorCorrupt &&
		runErr.Category != l1.RunErrorTooLarge) {
		return "", false
	}
	return daemon.PlanReasonRunContentUnrecoverable, true
}
