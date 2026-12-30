package daemon_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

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
	payload, err := json.Marshal(l1.PlanRevisionState{
		RunID: runID, PlanDigest: leaf.Digest(strings.Repeat("a", 64)), PlanRevision: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = journal.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "plan-revision-1", TraceID: string(runID), Actor: "system",
		ActionType: daemon.EventPlanParsed, Payload: payload, Timestamp: planClockValue(),
	}})
	if err != nil {
		t.Fatal(err)
	}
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
