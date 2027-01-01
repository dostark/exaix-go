package daemon_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func newExternalController(
	t *testing.T, journal daemon.RunJournal, spy *continuationSpy,
) (*daemon.RunController, *memoryRunStore) {
	t.Helper()
	return newExternalGateController(t, journal, spy, nil)
}

func newExternalGateController(
	t *testing.T, journal daemon.RunJournal, spy *continuationSpy, gate *daemon.IntakeGate,
) (*daemon.RunController, *memoryRunStore) {
	t.Helper()
	store := &memoryRunStore{files: map[string][]byte{}}
	nextID := 0
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requestFiles{raw: controllerRequest}, Journal: journal, Gate: gate,
		Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), store)
		},
		Continue: spy.ContinueAdmitted, TenantID: "solo-local", PrincipalID: "user-1",
		AdapterID: "workspace-request-watcher", Model: "mock/model", Blueprint: "coder",
		WorkflowVer: "1.0.0", QueueSize: 4,
		NewID: func() (string, error) {
			nextID++
			return fmt.Sprintf("00000000-0000-4000-8000-%012d", nextID), nil
		},
		Clock:  func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return controller, store
}

func externalRequest() daemon.ExternalIngressRequest {
	return daemon.ExternalIngressRequest{
		TenantID: "solo-local", PrincipalID: "operator-1",
		AdapterID: "telegram-phone-bridge", ExternalEventID: "update-7",
		SenderClaim: "mallory-claim", Text: "Fix the parser.",
	}
}

func TestFixPermanentExternalAdmissionClassification(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		err  error
		want bool
	}{
		"nil":         {err: nil, want: false},
		"plain infra": {err: errors.New("journal unavailable"), want: false},
		"wrapped infra journal": {
			err:  fmt.Errorf("check external ingress key: %w", errors.New("journal unavailable")),
			want: false,
		},
		"wrapped infra mint": {
			err:  fmt.Errorf("mint external trace id: %w", errors.New("entropy unavailable")),
			want: false,
		},
		"empty request refusal": {
			err:  &l0.AdmitError{Reason: l0.AdmitReasonRequestEmpty},
			want: true,
		},
		"invalid request refusal": {
			err:  &l0.AdmitError{Reason: l0.AdmitReasonInvalidRequest},
			want: true,
		},
		"synthesized source parse failure": {
			err: fmt.Errorf("parse synthesized request: %w",
				&l0.RequestFileError{Category: l0.RequestFileErrorFrontmatterInvalid}),
			want: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := daemon.IsPermanentExternalAdmissionError(tc.err); got != tc.want {
				t.Fatalf("IsPermanentExternalAdmissionError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestRunControllerAdmitExternalIngressAdmitsOnce(t *testing.T) {
	journal := newRecordingJournal()
	spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 2)}
	controller, store := newExternalController(t, journal, spy)

	result, err := controller.AdmitExternalIngress(t.Context(), externalRequest())
	if err != nil {
		t.Fatal(err)
	}
	if result.Duplicate {
		t.Fatalf("first external admission = %+v, want admitted", result)
	}
	assertExternalProvenance(t, result)
	requireContinuation(t, spy, true)
	assertExternalSourceSlot(t, result, store)

	again, err := controller.AdmitExternalIngress(t.Context(), externalRequest())
	if err != nil {
		t.Fatal(err)
	}
	if !again.Duplicate {
		t.Fatalf("redelivery = %+v, want durable duplicate drop", again)
	}
	requireContinuation(t, spy, false)
}

func TestRunControllerAdmitExternalIngressDuplicateSkipsGateAndPublish(t *testing.T) {
	journal := newRecordingJournal()
	spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 2)}
	provider := &gateProvider{content: validAssessmentResponse}
	gate := daemon.NewIntakeGate(schemas.QualityGateConfig{
		Enabled: true, Mode: leaf.QualityGateLLM, AutoEnrich: true, MaxClarificationRounds: 2,
		Thresholds: schemas.QualityGateThresholds{Minimum: 20, Enrichment: 50, Proceed: 70},
	}, provider)
	controller, store := newExternalGateController(t, journal, spy, gate)

	result, err := controller.AdmitExternalIngress(t.Context(), externalRequest())
	if err != nil {
		t.Fatal(err)
	}
	if result.Duplicate {
		t.Fatalf("first external admission = %+v, want admitted", result)
	}
	if calls := len(provider.recordedCalls()); calls != 1 {
		t.Fatalf("gate provider calls after first admission = %d, want 1", calls)
	}
	filesAfterFirst := len(store.files)

	duplicate := externalRequest()
	duplicate.Text = "A different text for the same event."
	again, err := controller.AdmitExternalIngress(t.Context(), duplicate)
	if err != nil {
		t.Fatalf("duplicate admission error = %v, want Duplicate result", err)
	}
	if !again.Duplicate {
		t.Fatalf("redelivery with differing text = %+v, want durable duplicate drop", again)
	}
	if calls := len(provider.recordedCalls()); calls != 1 {
		t.Fatalf("gate provider calls after duplicate = %d, want exactly 1 (duplicate must not re-screen)", calls)
	}
	if got := len(store.files); got != filesAfterFirst {
		t.Fatalf("run store files after duplicate = %d, want %d (no second run published)", got, filesAfterFirst)
	}
}

func requireNoScreeningRows(t *testing.T, journal *admissionJournal) {
	t.Helper()
	forbidden := []string{
		daemon.EventRequestQualityAssessed, daemon.EventRequestQualityGateFailed,
		daemon.EventRequestQualityEnriched, l1.ActionRequestClarificationRequested,
		l1.ActionRequestClarificationAnswered, l1.ActionRequestClarificationExhausted,
		l1.ActionRequestQualityRejected,
	}
	if slices.ContainsFunc(journal.inputs, func(row l1.JournalInput) bool {
		return slices.Contains(forbidden, row.ActionType)
	}) {
		t.Fatalf("unavailable external screen committed rows %v, want none", gateActions(journal.inputs))
	}
}

func TestAdmitExternalIngressGateUnavailableIsRetryableAndRecovers(t *testing.T) {
	journal := newRecordingJournal()
	spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 4)}
	provider := &gateProvider{err: errors.New("provider down")}
	gate := daemon.NewIntakeGate(schemas.QualityGateConfig{
		Enabled: true, Mode: leaf.QualityGateLLM, AutoEnrich: true, MaxClarificationRounds: 2,
		Thresholds: schemas.QualityGateThresholds{Minimum: 20, Enrichment: 50, Proceed: 70},
	}, provider)
	controller, _ := newExternalGateController(t, journal, spy, gate)
	req := externalRequest()

	if _, err := controller.AdmitExternalIngress(t.Context(), req); err == nil {
		t.Fatal("gate-unavailable admission error = nil, want retryable infrastructure error")
	} else if daemon.IsPermanentExternalAdmissionError(err) {
		t.Fatalf("gate-unavailable admission error = %v, want non-permanent", err)
	}
	requireNoScreeningRows(t, journal)
	requireContinuation(t, spy, false)

	provider.mu.Lock()
	provider.err = nil
	provider.content = validAssessmentResponse
	provider.mu.Unlock()
	result, err := controller.AdmitExternalIngress(t.Context(), req)
	if err != nil {
		t.Fatalf("recovered admission error = %v, want admitted", err)
	}
	if result.Duplicate {
		t.Fatalf("recovered admission = %+v, want admitted exactly once", result)
	}
	assertExternalProvenance(t, result)
	requireContinuation(t, spy, true)

	again, err := controller.AdmitExternalIngress(t.Context(), req)
	if err != nil {
		t.Fatalf("redelivery error = %v, want durable duplicate drop", err)
	}
	if !again.Duplicate {
		t.Fatalf("redelivery = %+v, want duplicate", again)
	}
	requireContinuation(t, spy, false)
	if calls := len(provider.recordedCalls()); calls != 2 {
		t.Fatalf("gate provider calls = %d, want 2 (failed screen plus recovered screen)", calls)
	}
}

func TestAdmitExternalIngressHybridFailureCauseIsRetryable(t *testing.T) {
	t.Run("failure cause is retryable", func(t *testing.T) {
		journal := newRecordingJournal()
		spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 2)}
		provider := &gateProvider{err: errors.New("provider down")}
		gate := daemon.NewIntakeGate(schemas.QualityGateConfig{
			Enabled: true, Mode: leaf.QualityGateHybrid, AutoEnrich: true, MaxClarificationRounds: 2,
			Thresholds: schemas.QualityGateThresholds{Minimum: 20, Enrichment: 50, Proceed: 70},
		}, provider)
		controller, _ := newExternalGateController(t, journal, spy, gate)
		req := externalRequest()
		req.Text = "Fix the thing please soon."

		if _, err := controller.AdmitExternalIngress(t.Context(), req); err == nil {
			t.Fatal("hybrid failure-cause admission error = nil, want retryable infrastructure error")
		} else if daemon.IsPermanentExternalAdmissionError(err) {
			t.Fatalf("hybrid failure-cause admission error = %v, want non-permanent", err)
		}
		requireNoScreeningRows(t, journal)
		requireContinuation(t, spy, false)
		if calls := len(provider.recordedCalls()); calls != 1 {
			t.Fatalf("gate provider calls = %d, want 1 hybrid fallback attempt", calls)
		}
	})
	t.Run("deterministic clarify stays permanent", func(t *testing.T) {
		journal := newRecordingJournal()
		spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 2)}
		provider := &gateProvider{err: errors.New("provider down")}
		gate := daemon.NewIntakeGate(schemas.QualityGateConfig{
			Enabled: true, Mode: leaf.QualityGateHybrid, AutoEnrich: true, MaxClarificationRounds: 2,
			Thresholds: schemas.QualityGateThresholds{Minimum: 20, Enrichment: 50, Proceed: 70},
		}, provider)
		controller, _ := newExternalGateController(t, journal, spy, gate)
		req := externalRequest()
		req.Text = "Why?"

		if _, err := controller.AdmitExternalIngress(t.Context(), req); err == nil {
			t.Fatal("deterministic clarify admission error = nil, want permanent refusal")
		} else if !daemon.IsPermanentExternalAdmissionError(err) {
			t.Fatalf("deterministic clarify admission error = %v, want permanent", err)
		}
		if !slices.ContainsFunc(journal.inputs, func(row l1.JournalInput) bool {
			return row.ActionType == l1.ActionRequestClarificationRequested
		}) {
			t.Fatalf("deterministic clarify rows = %v, want clarification-requested row", gateActions(journal.inputs))
		}
		requireContinuation(t, spy, false)
		if calls := len(provider.recordedCalls()); calls != 0 {
			t.Fatalf("gate provider calls = %d, want 0 (heuristic short-circuit)", calls)
		}
	})
}

func assertExternalProvenance(t *testing.T, result daemon.ExternalIngressResult) {
	t.Helper()
	request, err := schemas.DecodeFactoryRequest(result.Admitted.RequestJSON, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if request.Ingress.Source != leaf.IngressCommunication ||
		request.Ingress.SourceRef != "telegram-phone-bridge" ||
		request.Ingress.ExternalEventID != "update-7" ||
		request.Ingress.SenderClaim != "mallory-claim" {
		t.Fatalf("provenance = %+v", request.Ingress)
	}
	if request.Requester.Subject != "operator-1" ||
		request.Requester.Tenant.Value != "solo-local" ||
		request.Trust != leaf.ContentTrustUntrusted {
		t.Fatalf("requester/trust = %+v %q", request.Requester, request.Trust)
	}
}

func requireContinuation(t *testing.T, spy *continuationSpy, want bool) {
	t.Helper()
	select {
	case <-spy.admitted:
		if !want {
			t.Fatal("continuation was not expected here")
		}
	default:
		if want {
			t.Fatal("continuation was not called after external admission")
		}
	}
}

func assertExternalSourceSlot(
	t *testing.T, result daemon.ExternalIngressResult, store *memoryRunStore,
) {
	t.Helper()
	directory, err := l1.NewRunDirectory(string(result.Admitted.RunID), store)
	if err != nil {
		t.Fatal(err)
	}
	sourceSlot, err := l1.NewRunSlot(l1.RunSlotRequest, "source")
	if err != nil {
		t.Fatal(err)
	}
	source, err := directory.ReadRunContent(t.Context(), sourceSlot)
	if err != nil {
		t.Fatal(err)
	}
	if parsed, parseErr := l0.ParseRequestFile(string(source)); parseErr != nil ||
		parsed.Frontmatter.TraceID != string(result.Admitted.RunID) {
		t.Fatalf("synthesized source = %q, %v", source, parseErr)
	}
}

func publishCommunicationAdmission(t *testing.T, f *planFixture) {
	t.Helper()
	source := []byte("---\ntrace_id: " + string(f.run.RunID) + "\n---\n\nDo it.\n")
	parsed, err := l0.ParseRequestFile(string(source))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(source)
	tenant := f.run.Requester.Tenant.Value
	admitted, err := l0.BuildAdmittedCommunicationRun(parsed, l0.CommunicationIngressFacts{
		TenantID: tenant, PrincipalID: f.run.Requester.Subject,
		AdapterID: "telegram-phone-bridge", ExternalEventID: "update-7",
		SenderClaim:   "operator-claim",
		ContentSHA256: leaf.Digest(hex.EncodeToString(sum[:])),
		Model:         f.run.Agent.Model, Blueprint: f.run.Agent.Blueprint,
		WorkflowVer: f.run.WorkflowVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.publish(l1.RunSlotRequest, "source", source)
	f.publish(l1.RunSlotRequest, "ingress", admitted.RequestJSON)
	f.replaceSlot(l1.RunSlotRun, "definition", admitted.RunJSON)
	recordRecoveryAdmissionRow(t, f, admitted, "telegram-phone-bridge")
}

func communicationFixture(t *testing.T) *planFixture {
	t.Helper()
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning}
		s.tenant = "solo-local"
		s.repository = workspaceRepository()
	})
	removePlanRevisionRowsForRecovery(t, f)
	return f
}

func TestCommunicationRunRecoversAfterRestart(t *testing.T) {
	f := communicationFixture(t)
	publishCommunicationAdmission(t, f)
	views := &recordingPlanViews{}
	attempts := &queuedPlanAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	cont := newRecoveryContinuation(t, f, views, attempts)

	if err := cont.RecoverPlanning(t.Context(), f.run.RunID); err != nil {
		t.Fatalf("RecoverPlanning: %v", err)
	}
	if attempts.count() != 1 {
		t.Fatalf("attempts = %d, want 1 recovered planning attempt", attempts.count())
	}
}

func TestCommunicationRecoveryRefusesTamperedProvenance(t *testing.T) {
	f := communicationFixture(t)
	publishCommunicationAdmission(t, f)
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, "ingress")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.directory().ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatal(err)
	}
	request, err := schemas.DecodeFactoryRequest(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	request.Ingress.ExternalEventID = "update-tampered"
	tampered, err := schemas.EncodeFactoryRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	f.replaceSlot(l1.RunSlotRequest, "ingress", tampered)
	views := &recordingPlanViews{}
	attempts := &queuedPlanAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	cont := newRecoveryContinuation(t, f, views, attempts)

	err = cont.RecoverPlanning(t.Context(), f.run.RunID)
	if reason, ok := runContentRefusalForTest(err); !ok ||
		reason != daemon.PlanReasonRunContentUnrecoverable {
		t.Fatalf("RecoverPlanning error = %v, want %s", err, daemon.PlanReasonRunContentUnrecoverable)
	}
	if attempts.count() != 0 {
		t.Fatalf("attempts = %d, want 0 on tampered provenance", attempts.count())
	}
}
