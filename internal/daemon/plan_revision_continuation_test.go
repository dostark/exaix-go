package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type admissionRevisionReader struct {
	journal *admissionJournal
}

func (r admissionRevisionReader) PlanRevisions(
	_ context.Context, runID leaf.RunID,
) ([]l1.PlanRevisionState, error) {
	r.journal.mu.Lock()
	defer r.journal.mu.Unlock()
	states := []l1.PlanRevisionState{}
	for _, input := range r.journal.inputs {
		if input.TraceID != string(runID) ||
			(input.ActionType != daemon.EventPlanParsed && input.ActionType != daemon.EventPlanCreated) {
			continue
		}
		state, err := l1.DecodePlanRevisionState(input.Payload, schemas.DefaultLimits())
		if err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, nil
}

func publishRevisionSlots(
	t *testing.T, store *memoryRunStore, admitted daemon.AdmittedIngress, source []byte,
) {
	t.Helper()
	directory, err := l1.NewRunDirectory(string(admitted.RunID), store)
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range []struct {
		kind, item string
		data       []byte
	}{
		{l1.RunSlotRequest, "source", source},
		{l1.RunSlotRequest, "ingress", admitted.RequestJSON},
		{l1.RunSlotRun, "definition", admitted.RunJSON},
	} {
		value, slotErr := l1.NewRunSlot(slot.kind, slot.item)
		if slotErr != nil {
			t.Fatal(slotErr)
		}
		if _, slotErr = directory.PublishRunContent(t.Context(), value, slot.data); slotErr != nil {
			t.Fatal(slotErr)
		}
	}
}

func seedRevisionOne(t *testing.T, journal *admissionJournal, runID leaf.RunID) {
	t.Helper()
	seedRevision(t, journal, runID, 1)
}

func seedRevision(t *testing.T, journal *admissionJournal, runID leaf.RunID, revision int) {
	t.Helper()
	payload, err := json.Marshal(l1.PlanRevisionState{
		RunID: runID, PlanDigest: leaf.Digest(strings.Repeat("a", 64)), PlanRevision: revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = journal.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "plan-revision-" + string(rune('0'+revision)), TraceID: string(runID), Actor: "system",
		ActionType: daemon.EventPlanParsed, Payload: payload, Timestamp: planClockValue(),
	}})
	if err != nil {
		t.Fatal(err)
	}
}

// TestFixPlanRevisionContinuationRefusesRecordedRevisionOutsideAwaitingState verifies the idempotent path checks
// the folded run state before it returns success.
func TestFixPlanRevisionContinuationRefusesRecordedRevisionOutsideAwaitingState(t *testing.T) {
	admitted := retryAdmitted(t)
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		journal, _ := cfg.Journal.(*admissionJournal)
		cfg.Revisions = admissionRevisionReader{journal: journal}
	}, completedReply(validPlanReply))
	publishRevisionSlots(t, h.store, admitted, []byte(retryRequest))
	seedRevisionOne(t, h.journal, admitted.RunID)
	seedRevision(t, h.journal, admitted.RunID, 2)
	if err := h.cont.ContinueRevision(t.Context(), admitted.RunID, 2, "split step two"); err == nil {
		t.Fatal("ContinueRevision succeeded for a recorded revision while the run is still planning")
	}
	if h.attempts.count() != 0 {
		t.Fatalf("attempts = %d, want none", h.attempts.count())
	}
}

// TestFixPlanRevisionContinuationCommitsBookkeepingAtomicallyAndRetries verifies a failed append or state commit
// leaves no revision row and that a retry publishes the revision once.
func TestFixPlanRevisionContinuationCommitsBookkeepingAtomicallyAndRetries(t *testing.T) {
	failures := map[string]func(*admissionJournal){
		"append plan.created": func(j *admissionJournal) {
			j.failAppendAction = daemon.EventPlanCreated
		},
		"commit state transition": func(j *admissionJournal) {
			j.failAdmission = errors.New("commit failed")
		},
	}
	for name, fail := range failures {
		t.Run(name, func(t *testing.T) { assertRevisionFailureAndRetry(t, fail) })
	}
}

func newRevisionContinuationHarness(t *testing.T) (daemon.AdmittedIngress, retryHarness) {
	t.Helper()
	admitted := retryAdmitted(t)
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		journal, _ := cfg.Journal.(*admissionJournal)
		cfg.Revisions = admissionRevisionReader{journal: journal}
	}, completedReply(validPlanReply), completedReply(validPlanReply))
	publishRevisionSlots(t, h.store, admitted, []byte(retryRequest))
	seedRevisionOne(t, h.journal, admitted.RunID)
	return admitted, h
}

func assertRevisionFailureAndRetry(t *testing.T, fail func(*admissionJournal)) {
	t.Helper()
	admitted, h := newRevisionContinuationHarness(t)
	fail(h.journal)
	if err := h.cont.ContinueRevision(
		t.Context(), admitted.RunID, 2, "split step two",
	); err == nil {
		t.Fatal("ContinueRevision succeeded despite a journal failure")
	}
	assertNoRevisionCommitted(t, h.journal, admitted.RunID)
	h.journal.failAppendAction = ""
	h.journal.failAdmission = nil
	if err := h.cont.ContinueRevision(
		t.Context(), admitted.RunID, 2, "split step two",
	); err != nil {
		t.Fatalf("retry ContinueRevision: %v", err)
	}
	if got := lastRunState(t, h.journal); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state after retry = %q, want awaiting_plan_approval", got)
	}
	for _, action := range []string{daemon.EventPlanParsed, daemon.EventPlanCreated} {
		if !hasRevisionActionRow(t, h.journal, admitted.RunID, action, 2) {
			t.Errorf("no revision 2 %s row", action)
		}
	}
}

func assertNoRevisionCommitted(t *testing.T, journal *admissionJournal, runID leaf.RunID) {
	t.Helper()
	if got := lastRunState(t, journal); got != leaf.RunStatePlanning {
		t.Fatalf("state after failure = %q, want planning", got)
	}
	states, err := admissionRevisionReader{journal: journal}.PlanRevisions(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range states {
		if state.PlanRevision >= 2 {
			t.Fatalf("revision row committed after failure: %+v", state)
		}
	}
}

func hasRevisionActionRow(
	t *testing.T, journal *admissionJournal, runID leaf.RunID, action string, revision int,
) bool {
	t.Helper()
	for _, input := range journal.inputs {
		if input.ActionType != action {
			continue
		}
		state, err := l1.DecodePlanRevisionState(input.Payload, schemas.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		if state.RunID == runID && state.PlanRevision == revision {
			return true
		}
	}
	return false
}

//nolint:gocognit,gocyclo // The test checks slots, strict rows, feedback and idempotence together.
func TestPlanContinuationRevisionPublishesNextRevisionWithFeedback(t *testing.T) {
	admitted := retryAdmitted(t)
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		journal, ok := cfg.Journal.(*admissionJournal)
		if !ok {
			t.Fatal("harness journal has another type")
		}
		cfg.Revisions = admissionRevisionReader{journal: journal}
	}, completedReply(validPlanReply))
	publishRevisionSlots(t, h.store, admitted, []byte(retryRequest))
	seedRevisionOne(t, h.journal, admitted.RunID)

	if err := h.cont.ContinueRevision(t.Context(), admitted.RunID, 2, "split step two"); err != nil {
		t.Fatalf("ContinueRevision: %v", err)
	}
	if h.attempts.count() != 1 {
		t.Fatalf("attempts = %d, want 1", h.attempts.count())
	}
	prompt := h.attempts.prompts[0]
	if !strings.Contains(prompt, "Do it.") || !strings.Contains(prompt, "split step two") {
		t.Fatalf("prompt lacks the request or revision feedback: %q", prompt)
	}
	directory, err := l1.NewRunDirectory(string(admitted.RunID), h.store)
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
	raw, err := directory.ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatalf("read plan-v2: %v", err)
	}
	plan, err := schemas.DecodePlan(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode plan-v2: %v", err)
	}
	digest := daemon.PlanReplyDigest(raw)
	if plan.Description != "Do it." {
		t.Errorf("plan description = %q", plan.Description)
	}
	states, err := admissionRevisionReader{journal: h.journal}.PlanRevisions(t.Context(), admitted.RunID)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{daemon.EventPlanParsed, daemon.EventPlanCreated} {
		found := false
		for _, state := range states {
			if state.PlanRevision == 2 && state.PlanDigest == digest {
				found = true
			}
		}
		if !found {
			t.Errorf("no revision 2 %s row for digest %s in %+v", action, digest, states)
		}
	}
	if got := lastRunState(t, h.journal); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q, want awaiting_plan_approval", got)
	}
	before := h.attempts.count()
	if err = h.cont.ContinueRevision(t.Context(), admitted.RunID, 2, "split step two"); err != nil {
		t.Fatalf("repeat ContinueRevision: %v", err)
	}
	if h.attempts.count() != before {
		t.Fatalf("repeat ContinueRevision planned again: attempts = %d", h.attempts.count())
	}
}

// TestFixNewPlanContinuationRequiresRevisions aligns the constructor with ContinueRevision.
func TestFixNewPlanContinuationRequiresRevisions(t *testing.T) {
	_, err := daemon.NewPlanContinuation(daemon.PlanContinuationConfig{
		Journal: newRecordingAdmissionJournal(),
		Runs: func(leaf.RunID) (*l1.RunDirectory, error) {
			return nil, errors.New("unused")
		},
		Blueprints: fakeBlueprintSource{}, Skills: &fakeSkills{},
		Attempts: func(context.Context, daemon.PlanAttemptSpec) (daemon.PlanAttemptResult, error) {
			return daemon.PlanAttemptResult{}, nil
		},
		Tokens: (fakeTokens{}).RunTokenSummary,
		Views:  func(context.Context, string, []byte) error { return nil },
		Image:  "registry.example/planner@sha256:" + strings.Repeat("a", 64),
		Clock:  func() time.Time { return time.Time{} },
		NewID:  func() (string, error) { return "id", nil },
	})
	if !errors.Is(err, daemon.ErrInvalidStartup) {
		t.Fatalf("error = %v, want ErrInvalidStartup", err)
	}
}

func TestPlanContinuationRevisionRequiresStoredSource(t *testing.T) {
	admitted := retryAdmitted(t)
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		journal, _ := cfg.Journal.(*admissionJournal)
		cfg.Revisions = admissionRevisionReader{journal: journal}
	}, completedReply(validPlanReply))
	directory, err := l1.NewRunDirectory(string(admitted.RunID), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ingressSlot, err := l1.NewRunSlot(l1.RunSlotRequest, "ingress")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = directory.PublishRunContent(t.Context(), ingressSlot, admitted.RequestJSON); err != nil {
		t.Fatal(err)
	}
	seedRevisionOne(t, h.journal, admitted.RunID)
	if err = h.cont.ContinueRevision(t.Context(), admitted.RunID, 2, "split step two"); err == nil {
		t.Fatal("ContinueRevision succeeded without request/source")
	}
	if h.attempts.count() != 0 {
		t.Fatalf("attempts = %d, want none", h.attempts.count())
	}
}
