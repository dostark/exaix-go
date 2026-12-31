package daemon_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func alterRecoveryRequestSource(t *testing.T, f *planFixture) {
	t.Helper()
	altered := []byte("---\ntrace_id: " + string(f.run.RunID) +
		"\nagent_role: coder\n---\n\nDelete everything.\n")
	f.replaceSlot(l1.RunSlotRequest, "source", altered)
}

func alterRecoveryRequestIngress(t *testing.T, f *planFixture) {
	t.Helper()
	raw, err := f.directory().ReadRunContent(
		t.Context(), l1.RunSlot{Kind: l1.RunSlotRequest, Item: "ingress"},
	)
	if err != nil {
		t.Fatal(err)
	}
	request, err := schemas.DecodeFactoryRequest(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	request.Objective = "Delete everything."
	altered, err := schemas.EncodeFactoryRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	f.replaceSlot(l1.RunSlotRequest, "ingress", altered)
}

func alterRecoveryRunDefinition(t *testing.T, f *planFixture) {
	t.Helper()
	run := f.run
	run.WorkingBranch = "factory/evil"
	f.replaceSlot(l1.RunSlotRun, "definition", f.encodeRun(run))
}

func alterRecoveryRequestIngressFields(
	t *testing.T, f *planFixture, mutate func(*schemas.IngressProvenance),
) {
	t.Helper()
	raw, err := f.directory().ReadRunContent(
		t.Context(), l1.RunSlot{Kind: l1.RunSlotRequest, Item: "ingress"},
	)
	if err != nil {
		t.Fatal(err)
	}
	request, err := schemas.DecodeFactoryRequest(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	mutate(&request.Ingress)
	altered, err := schemas.EncodeFactoryRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	f.replaceSlot(l1.RunSlotRequest, "ingress", altered)
}

func assertRecoveryRefusesTamperedContent(
	t *testing.T, mutate func(t *testing.T, f *planFixture),
) {
	t.Helper()
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	mutate(t, f)
	views := &recordingPlanViews{}
	cont := newRecoveryContinuation(t, f, views, &queuedPlanAttempts{})
	err := cont.RenderPlanView(t.Context(), f.run.RunID)
	if reason, ok := runContentRefusalForTest(err); !ok ||
		reason != daemon.PlanReasonRunContentUnrecoverable {
		t.Fatalf("RenderPlanView error = %v, want %s", err,
			daemon.PlanReasonRunContentUnrecoverable)
	}
	if writes := views.snapshot(); len(writes) != 0 {
		t.Fatalf("view writes = %+v, want none", writes)
	}
}

func TestSecurityRecoveryRefusesTamperedAdmissionSlots(t *testing.T) {
	cases := map[string]func(t *testing.T, f *planFixture){
		"swapped request source":  alterRecoveryRequestSource,
		"swapped request ingress": alterRecoveryRequestIngress,
		"swapped run definition":  alterRecoveryRunDefinition,
		"mismatched trace id with rewritten admission digest": func(t *testing.T, f *planFixture) {
			t.Helper()
			other := leaf.RunID("aaaaaaaa-1111-4111-8111-111111111111")
			altered := []byte("---\ntrace_id: " + string(other) +
				"\nagent_role: coder\n---\n\nDo it.\n")
			updateRecoveryAdmissionRow(t, f, func(payload map[string]any) {
				payload["file_sha256"] = string(daemon.PlanReplyDigest(altered))
			})
			f.replaceSlot(l1.RunSlotRequest, "source", altered)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			assertRecoveryRefusesTamperedContent(t, mutate)
		})
	}
}

func TestSecurityRecoveryRefusesTamperedIngressFields(t *testing.T) {
	cases := map[string]func(t *testing.T, f *planFixture){
		"signature_ref": func(t *testing.T, f *planFixture) {
			t.Helper()
			alterRecoveryRequestIngressFields(t, f, func(ingress *schemas.IngressProvenance) {
				ingress.SignatureRef = schemas.Set("receipt-1")
			})
		},
		"parent_trace_ids": func(t *testing.T, f *planFixture) {
			t.Helper()
			alterRecoveryRequestIngressFields(t, f, func(ingress *schemas.IngressProvenance) {
				ingress.ParentTraceIDs = []string{"trace-1"}
			})
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			assertRecoveryRefusesTamperedContent(t, mutate)
		})
	}
}

func TestRecoveryParksTamperedAdmissionSlot(t *testing.T) {
	cases := map[string]func(t *testing.T, f *planFixture){
		"swapped request source":  alterRecoveryRequestSource,
		"swapped request ingress": alterRecoveryRequestIngress,
		"swapped run definition":  alterRecoveryRunDefinition,
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) {
				s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
			})
			publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
			mutate(t, f)
			r := newRecoverySchedulerFixture(t, f)
			r.reconcile(t)
			if got := lastParkRunState(f); got != leaf.RunStateParked {
				t.Fatalf("state = %q, want parked", got)
			}
			if _, err := schemas.DecodeEscalation(
				mustEscalation(t, f, daemon.PlanReasonRunContentUnrecoverable), schemas.DefaultLimits(),
			); err != nil {
				t.Fatalf("escalation: %v", err)
			}
			if writes := r.views.snapshot(); len(writes) != 0 {
				t.Fatalf("view writes = %+v, want none", writes)
			}
			assertRunRecovered(t, r.recoveredRecords(), leaf.RunStateParked,
				daemon.PlanReasonRunContentUnrecoverable)
		})
	}
}

func publishSyntheticRecoveryAdmission(
	t *testing.T, f *planFixture, source []byte, requestID string,
) {
	t.Helper()
	filename := requestID + ".md"
	parsed, err := l0.ParseRequestFile(string(source))
	if err != nil {
		t.Fatal(err)
	}
	var scope schemas.RequestScope
	if parsed.Frontmatter.Scope != nil {
		scope = schemas.RequestScope{
			Includes: parsed.Frontmatter.Scope.Include, Excludes: parsed.Frontmatter.Scope.Exclude,
		}
	}
	request := schemas.FactoryRequest{
		RequestID: leaf.RequestID(requestID), Deliverable: f.run.Deliverable,
		Objective: strings.TrimSpace(parsed.Body), Scope: scope,
		Ingress: schemas.IngressProvenance{
			Source: leaf.IngressLocal, SourceRef: filename, ExternalEventID: filename,
			SenderClaim: string(f.run.Requester.Subject),
		},
		Requester: f.run.Requester,
	}
	requestRaw, err := schemas.EncodeFactoryRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	f.publish(l1.RunSlotRequest, "source", source)
	f.publish(l1.RunSlotRequest, "ingress", requestRaw)
	runRaw, err := f.directory().ReadRunContent(
		t.Context(), l1.RunSlot{Kind: l1.RunSlotRun, Item: "definition"},
	)
	if err != nil {
		t.Fatal(err)
	}
	fileDigest := daemon.PlanReplyDigest(source)
	payload, err := json.Marshal(map[string]any{
		"ingress_key": string(fileDigest), "run_id": string(f.run.RunID),
		"request_id": requestID, "file_sha256": string(fileDigest),
	})
	if err != nil {
		t.Fatal(err)
	}
	target := filename
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	f.journal.rows = append(f.journal.rows, l1.JournalInput{
		ID: "synthetic-ingress-admission", TraceID: string(f.run.RunID), Actor: "system",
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

//nolint:gocognit // The test checks matching, empty and mismatched portal base cases.
func TestPortalSubmissionRequiresMatchingSubmittedBaseSHA(t *testing.T) {
	cases := map[string]struct {
		base       string
		wantReason string
	}{
		"matching":   {planBaseSHA, ""},
		"empty":      {"", daemon.PlanReasonApprovalBindingMissing},
		"mismatched": {strings.Repeat("2", 40), daemon.PlanReasonApprovalBindingMissing},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.bindSubmission(map[string]any{"submitted_base_sha": tc.base})
			if tc.wantReason == "" {
				if shown := f.show(); !shown.OK || shown.Plan == nil || shown.Plan.BaseRevision != planBaseSHA {
					t.Fatalf("show = %+v, want base revision %s", shown, planBaseSHA)
				}
				if result := f.approved(); result.State != leaf.RunStateAwaitingPlanApproval {
					t.Fatalf("state = %q, want awaiting_plan_approval", result.State)
				}
				return
			}
			rows := len(f.journal.rows)
			events := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			assertRefused(t, f.show(), tc.wantReason, "")
			assertRefused(t, f.approve(), tc.wantReason, "")
			if got := decisionRowCount(f); got != 0 {
				t.Errorf("decision rows = %d, want none", got)
			}
			if len(f.journal.rows) != rows {
				t.Errorf("rows = %d, want %d", len(f.journal.rows), rows)
			}
			if got := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)); got != events {
				t.Errorf("state events = %d, want %d", got, events)
			}
			f.assertNoApproval()
		})
	}
}

func TestRenderRecoveredPlanViewRefusesHostileRequestIDs(t *testing.T) {
	cases := map[string]string{
		"parent traversal": "../x",
		"slash":            "a/b",
		"backslash":        `a\b`,
		"dot":              ".",
		"two dots":         "..",
		"c1 control":       "bad\u0085id",
		"over length":      strings.Repeat("a", 121),
	}
	for name, requestID := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) {
				s.requestID = leaf.RequestID(requestID)
				s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
			})
			publishSyntheticRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID), requestID)
			views := &recordingPlanViews{}
			cont := newRecoveryContinuation(t, f, views, &queuedPlanAttempts{})
			if err := cont.RenderPlanView(t.Context(), f.run.RunID); err != nil {
				t.Fatalf("RenderPlanView: %v", err)
			}
			if writes := views.snapshot(); len(writes) != 0 {
				t.Fatalf("view writes = %+v, want none for hostile request ID %q", writes, requestID)
			}
			records := f.records(daemon.RecordPlanViewWriteFailed)
			if len(records) != 1 || records[0]["reason"] != daemon.PlanViewReasonInvalidRequest {
				t.Fatalf("view failure records = %v, want one invalid_request", records)
			}
		})
	}
}
