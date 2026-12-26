package daemon_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	gateFile      = "request-12345678.md"
	gateRequestID = "request-12345678"
	vagueBody     = "Why?"
	technicalBody = "Add an API endpoint that returns JSON for every order."
	clearBody     = "Update src/parser.go to parse JSON and verify that the API returns the expected result."
)

type intakeFixture struct {
	journal     *admissionJournal
	store       *memoryRunStore
	logs        bytes.Buffer
	cfg         schemas.QualityGateConfig
	provider    daemon.ProviderBroker
	id          int
	clockOffset time.Duration
	frontmatter string
	files       *clarifyFiles
}

func newIntakeFixture() *intakeFixture {
	return &intakeFixture{
		journal: newRecordingJournal(), store: &memoryRunStore{files: map[string][]byte{}},
		cfg: schemas.QualityGateConfig{
			Enabled: true, Mode: leaf.QualityGateHeuristic, AutoEnrich: true,
			MaxClarificationRounds: 2,
			Thresholds:             schemas.QualityGateThresholds{Minimum: 20, Enrichment: 50, Proceed: 70},
		},
	}
}

const validAssessmentResponse = `{"score":72,"level":"good","issues":[],"recommendation":"proceed"}`

// gateProvider answers the gate's admitted completions from a script and records every call.
type gateProvider struct {
	mu      sync.Mutex
	calls   []daemon.AdmittedCompletion
	content string
	replies map[string]string
	err     error
}

func (p *gateProvider) Complete(
	_ context.Context, call daemon.AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	p.mu.Lock()
	p.calls = append(p.calls, call)
	content := p.content
	if reply, ok := p.replies[call.Task]; ok {
		content = reply
	}
	p.mu.Unlock()
	if p.err != nil {
		return attempt.ProviderCompletion{}, p.err
	}
	return attempt.ProviderCompletion{
		Model: "gate-fixture", Content: content, FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func (p *gateProvider) CompleteRound(
	_ context.Context, call daemon.AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	content := p.content
	if reply, ok := p.replies[call.Task]; ok {
		content = reply
	}
	if p.err != nil {
		return l0.ProviderRoundResponse{}, p.err
	}
	return l0.ProviderRoundResponse{
		Model: "gate-fixture", Content: content, FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func (p *gateProvider) recordedCalls() []daemon.AdmittedCompletion {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

func requireGateRow(t *testing.T, rows []l1.JournalInput, action string) l1.JournalInput {
	t.Helper()
	for _, row := range rows {
		if row.ActionType == action {
			return row
		}
	}
	t.Fatalf("missing %s in %v", action, gateActions(rows))
	return l1.JournalInput{}
}

func requireNoAssessedRow(t *testing.T, rows []l1.JournalInput) {
	t.Helper()
	if slices.ContainsFunc(rows, func(row l1.JournalInput) bool {
		return row.ActionType == daemon.EventRequestQualityAssessed
	}) {
		t.Fatalf("unexpected %s in %v", daemon.EventRequestQualityAssessed, gateActions(rows))
	}
}

func gateActions(rows []l1.JournalInput) []string {
	actions := make([]string, 0, len(rows))
	for _, row := range rows {
		actions = append(actions, row.ActionType)
	}
	return actions
}

func decodeFailedRow(t *testing.T, row l1.JournalInput) (reason, cause string) {
	t.Helper()
	var payload struct {
		Reason string `json:"reason"`
		Cause  string `json:"cause"`
	}
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		t.Fatalf("failed row %s: %v", row.Payload, err)
	}
	return payload.Reason, payload.Cause
}

// detect starts a new controller over the same files and journal, then drains one detection.
// With a clarify file store, the body is written to it first.
func (f *intakeFixture) detect(t *testing.T, body string) []l1.JournalInput {
	t.Helper()
	request := strings.Replace(controllerRequest, "agent_role: coder", "agent_role: coder"+f.frontmatter, 1)
	content := strings.Replace(request, "Do it.", body, 1)
	if f.files != nil {
		f.files.set([]byte(content))
		return f.drain(t, f.files)
	}
	return f.drain(t, requestFiles{raw: content})
}

// redetect drains one detection of the current clarify store file.
func (f *intakeFixture) redetect(t *testing.T) []l1.JournalInput {
	t.Helper()
	return f.drain(t, f.files)
}

func (f *intakeFixture) controller(t *testing.T, files daemon.RequestFileStore) *daemon.RunController {
	t.Helper()
	var replacer func(context.Context, string, []byte, leaf.Digest) error
	if store, ok := files.(*clarifyFiles); ok {
		replacer = store.ReplaceRequestFile
	}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: files, Journal: f.journal, Replacer: replacer, OwnerUID: clarifyOwnerUID,
		Gate:     daemon.NewIntakeGate(f.cfg, f.provider),
		Runs:     func(id leaf.RunID) (*l1.RunDirectory, error) { return l1.NewRunDirectory(string(id), f.store) },
		TenantID: "solo-local", PrincipalID: "user-1", AdapterID: "workspace-request-watcher",
		Model: "mock/model", Blueprint: "coder",
		WorkflowVer: "1.0.0", NewID: func() (string, error) { f.id++; return fmt.Sprintf("row-%d", f.id), nil },
		Clock:  func() time.Time { return time.Unix(0, 0).UTC().Add(f.clockOffset) },
		Logger: slog.New(slog.NewJSONHandler(&f.logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return controller
}

func (f *intakeFixture) drain(t *testing.T, files daemon.RequestFileStore) []l1.JournalInput {
	t.Helper()
	start := len(f.journal.inputs)
	controller := f.controller(t, files)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controller.Start(ctx)
	if err := controller.HandleDetected(ctx, gateFile); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	cancel()
	if err := controller.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f.journal.inputs[start:]
}

// clarify sends one request.clarify operation from the owner peer unless req names another peer.
func (f *intakeFixture) clarify(t *testing.T, req daemon.ControlRequest) (daemon.ControlResponse, []l1.JournalInput) {
	t.Helper()
	var files daemon.RequestFileStore = requestFiles{}
	if f.files != nil {
		files = f.files
	}
	start := len(f.journal.inputs)
	req.Version, req.Op = daemon.ControlProtocolVersion, daemon.ControlOpRequestClarify
	if req.Peer == (daemon.PeerIdentity{}) {
		req.Peer = daemon.PeerIdentity{UID: clarifyOwnerUID}
	}
	resp := f.controller(t, files).Clarify(t.Context(), req)
	return resp, f.journal.inputs[start:]
}

func requireGateRows(t *testing.T, rows []l1.JournalInput, actions ...string) {
	t.Helper()
	got := make([]string, 0, len(rows))
	for _, r := range rows {
		got = append(got, r.ActionType)
	}
	if !slices.Equal(got, actions) {
		t.Fatalf("rows %v, want %v", got, actions)
	}
}

func checkGateStop(t *testing.T, block bool, event, msg string) {
	t.Helper()
	f := newIntakeFixture()
	f.cfg.BlockUnactionable = block
	rows := f.detect(t, vagueBody)
	requireGateRows(t, rows, "request.quality_assessed", event)
	var record l1.RequestClarificationRecord
	if err := json.Unmarshal(rows[1].Payload, &record); err != nil || record.RequestID != gateRequestID ||
		record.Round != 1 || len(record.FileSHA256) != 64 || rows[1].TraceID != planningTraceID {
		t.Fatalf("record %+v: %v", record, err)
	}
	if !block && (len(record.Questions) == 0 || record.Questions[0].ID != "q1-1" || record.Questions[0].Text == "") {
		t.Fatal(record)
	}
	checkGateLog(t, f, msg, record)
	if len(f.store.files) != 0 || len(f.journal.events) != 0 {
		t.Fatal("stopped request produced a run")
	}
}

func checkGateLog(t *testing.T, f *intakeFixture, msg string, record l1.RequestClarificationRecord) {
	t.Helper()
	var log struct {
		Msg, Reason string
		RequestID   string      `json:"request_id"`
		FileSHA256  leaf.Digest `json:"file_sha256"`
		Round       int
	}
	if err := json.Unmarshal(f.logs.Bytes(), &log); err != nil || log.Msg != msg || log.Reason == "" ||
		log.RequestID != gateRequestID ||
		log.FileSHA256 != record.FileSHA256 || log.Round != 1 {
		t.Fatalf("log %s: %v", f.logs.String(), err)
	}
}

func TestVagueRequestHeld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checkGateStop(t, false, l1.ActionRequestClarificationRequested, "request.held")
	})
}

func TestBlockUnactionableRefuses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checkGateStop(t, true, l1.ActionRequestQualityRejected, "request.rejected")
	})
}

func TestHeldStateTransitions(t *testing.T) {
	for _, tc := range []struct {
		name, action, reason string
		block                bool
	}{
		{"held", l1.ActionRequestClarificationRequested, "clarification_pending", false},
		{"rejected", l1.ActionRequestQualityRejected, "quality_rejected", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newIntakeFixture()
				f.cfg.BlockUnactionable = tc.block
				requireGateRows(t, f.detect(t, vagueBody), "request.quality_assessed", tc.action)
				requireSkippedReason(t, f.detect(t, vagueBody), tc.reason)
				f.detect(t, clearBody)
				if len(f.journal.events) != 1 {
					t.Fatal("new revision did not enter admission")
				}
				requireSkippedReason(t, f.detect(t, clearBody), "duplicate_ingress")
				requireGateRows(t, f.detect(t, vagueBody))
				if !strings.Contains(f.logs.String(), "run_publish_failed") {
					t.Fatal(f.logs.String())
				}
			})
		})
	}
	t.Run("answered", func(t *testing.T) { synctest.Test(t, checkAnswered) })
	t.Run("exhausted", func(t *testing.T) { synctest.Test(t, checkExhausted) })
	t.Run("fallback question", func(t *testing.T) { synctest.Test(t, checkFallbackQuestion) })
	t.Run("journal failure", func(t *testing.T) { synctest.Test(t, checkJournalFailure) })
}

func requireSkippedReason(t *testing.T, rows []l1.JournalInput, reason string) {
	t.Helper()
	requireGateRows(t, rows, daemon.EventRequestSkipped)
	var p struct{ Reason string }
	if err := json.Unmarshal(rows[0].Payload, &p); err != nil || p.Reason != reason {
		t.Fatalf("skip %s: %v", rows[0].Payload, err)
	}
}

func TestHeldRequestDoesNotCreateFactoryArtifacts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.detect(t, vagueBody)
		f.detect(t, vagueBody)
		requireGateRows(t, f.journal.inputs, "request.quality_assessed", l1.ActionRequestClarificationRequested,
			daemon.EventRequestSkipped)
		if len(f.journal.events) != 0 || len(f.journal.admitted) != 0 || len(f.store.files) != 0 {
			t.Fatal("held request created artifacts")
		}
	})
}

func TestIntakeRetriesAfterAdmissionRollback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.journal.failAdmission = errors.New("admission commit failed")
		f.detect(t, clearBody)
		if len(f.store.files) == 0 || len(f.journal.events) != 0 {
			t.Fatal("expected immutable files before admission")
		}
		original := maps.Clone(f.store.files)
		f.clockOffset = time.Second
		f.journal.failAdmission = nil
		f.detect(t, clearBody)
		if len(f.journal.events) != 1 || !maps.EqualFunc(original, f.store.files, bytes.Equal) {
			t.Fatalf("retry changed published bytes or failed to admit: %s", f.logs.String())
		}
		requireSkippedReason(t, f.detect(t, clearBody), "duplicate_ingress")
	})
}

func TestIntakeRetryReusesStoredEnrichment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		firstText := "Update the API endpoint and verify the JSON response for every order."
		provider := &gateProvider{replies: map[string]string{daemon.AttemptTaskEnrichment: firstText}}
		f.provider = provider
		f.journal.failAdmission = errors.New("admission commit failed")
		f.detect(t, technicalBody)
		firstCalls := len(provider.recordedCalls())
		if firstCalls == 0 || len(f.journal.events) != 0 {
			t.Fatalf("first attempt: %d calls, %d events", firstCalls, len(f.journal.events))
		}
		f.journal.failAdmission = nil
		f.clockOffset = time.Second
		provider.mu.Lock()
		provider.replies[daemon.AttemptTaskEnrichment] = "A different enrichment of the same request."
		provider.mu.Unlock()
		rows := f.detect(t, technicalBody)
		if len(f.journal.events) != 1 {
			t.Fatalf("retry did not admit the run: %v %s", gateActions(rows), f.logs.String())
		}
		if calls := len(provider.recordedCalls()); calls != firstCalls {
			t.Fatalf("retry called the provider again: %d calls after %d", calls, firstCalls)
		}
		if slices.ContainsFunc(rows, func(row l1.JournalInput) bool {
			return row.ActionType == daemon.EventRequestQualityAssessed ||
				row.ActionType == daemon.EventRequestQualityEnriched
		}) {
			t.Fatalf("retry wrote new assessment rows: %v", gateActions(rows))
		}
		assertEnrichmentSlots(t, f.store, technicalBody+"\n", firstText)
	})
}

func TestIntakeRetryRefusesUndecodableQuality(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.journal.failAdmission = errors.New("admission commit failed")
		f.detect(t, clearBody)
		for name := range f.store.files {
			if strings.Contains(name, "quality") {
				delete(f.store.files, name)
			}
		}
		run, err := l1.NewRunDirectory(planningTraceID, f.store)
		if err != nil {
			t.Fatal(err)
		}
		slot, err := l1.NewRunSlot(l1.RunSlotRequest, "quality")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = run.PublishRunContent(t.Context(), slot, []byte(`{"score":70}`)); err != nil {
			t.Fatal(err)
		}
		f.journal.failAdmission = nil
		f.logs.Reset()
		rows := f.detect(t, clearBody)
		if len(f.journal.events) != 0 || len(rows) != 0 ||
			!strings.Contains(f.logs.String(), `"reason":"run_publish_failed"`) {
			t.Fatalf("undecodable stored assessment: rows %v, %d events, logs %s",
				gateActions(rows), len(f.journal.events), f.logs.String())
		}
	})
}

func TestHybridUsesModelAssessment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateHybrid
		f.provider = &gateProvider{
			content: `{"score":80,"level":"good","issues":[],"recommendation":"proceed"}`,
		}
		rows := f.detect(t, technicalBody)
		if slices.ContainsFunc(rows, func(row l1.JournalInput) bool {
			return row.ActionType == daemon.EventRequestQualityGateFailed
		}) {
			t.Fatal("successful hybrid assessment wrote a failure row")
		}
		assessed := requireGateRow(t, rows, daemon.EventRequestQualityAssessed)
		var payload struct {
			Mode  leaf.QualityGateMode `json:"mode"`
			Score int
		}
		if err := json.Unmarshal(assessed.Payload, &payload); err != nil || payload.Mode != leaf.QualityGateHybrid ||
			payload.Score != 80 {
			t.Fatalf("assessment %s: %v", assessed.Payload, err)
		}
		if len(f.journal.events) != 1 {
			t.Fatal("hybrid model assessment did not admit the request")
		}
	})
}

func TestHybridFallsBackToHeuristic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateHybrid
		f.cfg.AutoEnrich = false
		provider := &gateProvider{err: errors.New("provider down")}
		f.provider = provider
		rows := f.detect(t, technicalBody)
		failed := requireGateRow(t, rows, daemon.EventRequestQualityGateFailed)
		if reason, cause := decodeFailedRow(t, failed); reason != "assessment_unavailable" ||
			cause != "provider_error" {
			t.Fatalf("failed row = %q %q", reason, cause)
		}
		assessed := requireGateRow(t, rows, daemon.EventRequestQualityAssessed)
		var payload struct {
			Mode  leaf.QualityGateMode `json:"mode"`
			Score int
		}
		if err := json.Unmarshal(assessed.Payload, &payload); err != nil || payload.Mode != leaf.QualityGateHybrid ||
			payload.Score != 60 {
			t.Fatalf("assessment %s: %v", assessed.Payload, err)
		}
		if calls := provider.recordedCalls(); len(calls) != 1 {
			t.Fatalf("provider calls = %d, want 1", len(calls))
		}
		if len(f.journal.events) != 1 {
			t.Fatal("hybrid fallback did not admit the enrichable request")
		}
	})
}

func TestLLMModeHoldsOnFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateLLM
		f.provider = &gateProvider{err: errors.New("provider down")}
		rows := f.detect(t, clearBody)
		failed := requireGateRow(t, rows, daemon.EventRequestQualityGateFailed)
		if reason, cause := decodeFailedRow(t, failed); reason != "assessment_unavailable" ||
			cause != "provider_error" {
			t.Fatalf("failed row = %q %q", reason, cause)
		}
		requireNoAssessedRow(t, rows)
		held := requireGateRow(t, rows, l1.ActionRequestClarificationRequested)
		var record l1.RequestClarificationRecord
		if err := json.Unmarshal(held.Payload, &record); err != nil || len(record.Questions) != 1 ||
			record.Questions[0].ID != "q1-1" {
			t.Fatalf("held record %s: %v", held.Payload, err)
		}
		if !strings.Contains(f.logs.String(), `"msg":"request.held"`) ||
			!strings.Contains(f.logs.String(), "clarification_pending") {
			t.Fatal(f.logs.String())
		}
		if len(f.store.files) != 0 || len(f.journal.events) != 0 {
			t.Fatal("unavailable assessment admitted a run")
		}
	})
}

func TestAssessorParseFailureIsUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateLLM
		f.provider = &gateProvider{content: "not a json object"}
		rows := f.detect(t, clearBody)
		failed := requireGateRow(t, rows, daemon.EventRequestQualityGateFailed)
		if reason, cause := decodeFailedRow(t, failed); reason != "assessment_unavailable" ||
			cause != "response_invalid" {
			t.Fatalf("failed row = %q %q", reason, cause)
		}
		requireNoAssessedRow(t, rows)
		requireGateRow(t, rows, l1.ActionRequestClarificationRequested)
		if len(f.store.files) != 0 || len(f.journal.events) != 0 {
			t.Fatal("malformed assessment admitted a run")
		}
	})
}

func TestDeniedSpendIsUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		refusal, ok := attempt.NewProviderError(leaf.ProviderScopeDenied)
		if !ok {
			t.Fatal("scope_denied is not a declared provider reason")
		}
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateLLM
		f.provider = &gateProvider{err: refusal}
		rows := f.detect(t, clearBody)
		failed := requireGateRow(t, rows, daemon.EventRequestQualityGateFailed)
		if reason, cause := decodeFailedRow(t, failed); reason != "assessment_unavailable" ||
			cause != string(leaf.ProviderScopeDenied) {
			t.Fatalf("failed row = %q %q", reason, cause)
		}
		requireNoAssessedRow(t, rows)
		requireGateRow(t, rows, l1.ActionRequestClarificationRequested)
		if len(f.store.files) != 0 || len(f.journal.events) != 0 {
			t.Fatal("denied spend admitted a run")
		}
	})
}

func TestOversizedIntakePromptIsUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateLLM
		provider := &gateProvider{content: validAssessmentResponse}
		f.provider = provider
		rows := f.detect(t, strings.Repeat("a", leaf.MaxPlanningPromptBytes))
		failed := requireGateRow(t, rows, daemon.EventRequestQualityGateFailed)
		if reason, cause := decodeFailedRow(t, failed); reason != "assessment_unavailable" ||
			cause != "prompt_too_large" {
			t.Fatalf("failed row = %q %q", reason, cause)
		}
		if calls := provider.recordedCalls(); len(calls) != 0 {
			t.Fatalf("provider calls = %d, want 0", len(calls))
		}
		requireNoAssessedRow(t, rows)
		requireGateRow(t, rows, l1.ActionRequestClarificationRequested)
		if len(f.store.files) != 0 || len(f.journal.events) != 0 {
			t.Fatal("oversized prompt admitted a run")
		}
	})
}

func TestInvalidUTF8IntakePromptIsUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateLLM
		provider := &gateProvider{content: validAssessmentResponse}
		f.provider = provider
		rows := f.detect(t, "Fix the API \xff byte")
		failed := requireGateRow(t, rows, daemon.EventRequestQualityGateFailed)
		if reason, cause := decodeFailedRow(t, failed); reason != "assessment_unavailable" ||
			cause != "prompt_invalid" {
			t.Fatalf("failed row = %q %q", reason, cause)
		}
		if calls := provider.recordedCalls(); len(calls) != 0 {
			t.Fatalf("provider calls = %d, want 0", len(calls))
		}
		requireNoAssessedRow(t, rows)
		requireGateRow(t, rows, l1.ActionRequestClarificationRequested)
		if len(f.store.files) != 0 || len(f.journal.events) != 0 {
			t.Fatal("invalid UTF-8 prompt admitted a run")
		}
	})
}

func TestEnrichmentKeepsOriginal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateHeuristic
		originalBody := technicalBody + "\n"
		enrichedText := "Update the API endpoint and verify the JSON response for every order."
		provider := &gateProvider{replies: map[string]string{daemon.AttemptTaskEnrichment: enrichedText}}
		f.provider = provider
		rows := f.detect(t, technicalBody)
		assertEnrichmentRow(t, requireGateRow(t, rows, daemon.EventRequestQualityEnriched), originalBody, enrichedText)
		assertEnrichmentSlots(t, f.store, originalBody, enrichedText)
		assertEnrichmentCall(t, provider.recordedCalls(), originalBody)
	})
}

func assertEnrichmentRow(t *testing.T, row l1.JournalInput, originalBody, enrichedText string) {
	t.Helper()
	var record struct {
		RequestID      string `json:"request_id"`
		FileSHA256     string `json:"file_sha256"`
		Round          int
		OriginalSHA256 string `json:"original_sha256"`
		EnrichedSHA256 string `json:"enriched_sha256"`
		Diff           struct {
			OriginalBytes int `json:"original_bytes"`
			EnrichedBytes int `json:"enriched_bytes"`
			OriginalLines int `json:"original_lines"`
			EnrichedLines int `json:"enriched_lines"`
		}
	}
	if err := json.Unmarshal(row.Payload, &record); err != nil || record.RequestID != gateRequestID ||
		record.Round != 1 || record.FileSHA256 == "" || len(record.OriginalSHA256) != 64 ||
		len(record.EnrichedSHA256) != 64 || record.Diff.OriginalBytes != len(originalBody) ||
		record.Diff.EnrichedBytes != len(enrichedText) || record.Diff.OriginalLines != 1 ||
		record.Diff.EnrichedLines != 1 {
		t.Fatalf("enriched row %+v: %v", record, err)
	}
	originalSum := sha256.Sum256([]byte(originalBody))
	enrichedSum := sha256.Sum256([]byte(enrichedText))
	if record.OriginalSHA256 != hex.EncodeToString(originalSum[:]) ||
		record.EnrichedSHA256 != hex.EncodeToString(enrichedSum[:]) {
		t.Fatalf("enriched hashes do not bind the bodies: %+v", record)
	}
}

func assertEnrichmentSlots(t *testing.T, store *memoryRunStore, originalBody, enrichedText string) {
	t.Helper()
	run, err := l1.NewRunDirectory(planningTraceID, store)
	if err != nil {
		t.Fatal(err)
	}
	ingressSlot, err := l1.NewRunSlot(l1.RunSlotRequest, "ingress")
	if err != nil {
		t.Fatal(err)
	}
	ingress, err := run.ReadRunContent(t.Context(), ingressSlot)
	if err != nil {
		t.Fatalf("ingress slot: %v", err)
	}
	request, err := schemas.DecodeFactoryRequest(ingress, schemas.DefaultLimits())
	if err != nil || request.Objective != strings.TrimSpace(originalBody) {
		t.Fatalf("authoritative objective = %q, %v", request.Objective, err)
	}
	enrichedSlot, err := l1.NewRunSlot(l1.RunSlotRequest, "enriched")
	if err != nil {
		t.Fatal(err)
	}
	enriched, err := run.ReadRunContent(t.Context(), enrichedSlot)
	if err != nil || string(enriched) != enrichedText {
		t.Fatalf("enriched slot = %q, %v", enriched, err)
	}
}

func assertEnrichmentCall(t *testing.T, calls []daemon.AdmittedCompletion, originalBody string) {
	t.Helper()
	if len(calls) != 1 || calls[0].Task != daemon.AttemptTaskEnrichment ||
		calls[0].CallSite == nil || calls[0].CallSite.CallIndex != 1 ||
		calls[0].Prompt != l0.EnricherPrompt(originalBody, nil) {
		t.Fatalf("enrichment calls = %+v", calls)
	}
}

func TestEnricherPromptMatchesKept(t *testing.T) {
	issues := []schemas.RequestQualityIssue{{
		Type: schemas.RequestQualityIssueMissingContext, Description: "The request names no file.",
		Severity: schemas.RequestQualitySeverityMajor, Suggestion: "Name the parser file.",
	}}
	assessment := `{"score":60,"level":"acceptable","issues":[{"type":"missing_context",` +
		`"description":"The request names no file.","severity":"major","suggestion":"Name the parser file."}],` +
		`"recommendation":"auto-enrich"}`
	for _, test := range []struct {
		name string
		body string
	}{
		{"ordinary", "Update the uploader so the progress bar stops at the end."},
		{"dollar-ampersand", "Fix the parser and keep $& in the error message."},
		{"issues-placeholder", "Fix the parser and keep {issues} literal in the prompt."},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newIntakeFixture()
				f.cfg.Mode = leaf.QualityGateLLM
				provider := &gateProvider{replies: map[string]string{
					daemon.AttemptTaskQualityAssessment: assessment,
					daemon.AttemptTaskEnrichment:        "Enriched request body.",
				}}
				f.provider = provider
				body := test.body + "\n"
				f.detect(t, test.body)
				calls := provider.recordedCalls()
				if len(calls) != 2 || calls[1].Task != daemon.AttemptTaskEnrichment ||
					calls[1].CallSite == nil || calls[1].CallSite.CallIndex != 1 {
					t.Fatalf("calls = %+v", calls)
				}
				want := l0.EnricherPrompt(body, issues)
				if calls[1].Prompt != want {
					t.Fatalf("enricher prompt is not the literal substitution")
				}
				if test.name != "ordinary" && !strings.Contains(calls[1].Prompt, body) {
					t.Fatalf("D-275-16 body changed the literal enricher substitution")
				}
			})
		})
	}
}

func TestOversizedEnricherPromptKeepsOriginal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.cfg.Mode = leaf.QualityGateLLM
		huge := strings.Repeat("a", leaf.MaxPlanningPromptBytes)
		assessment := `{"score":60,"level":"acceptable","issues":[{"type":"missing_context",` +
			`"description":"The request names no file.","severity":"major","suggestion":"` + huge + `"}],` +
			`"recommendation":"auto-enrich"}`
		provider := &gateProvider{replies: map[string]string{
			daemon.AttemptTaskQualityAssessment: assessment,
			daemon.AttemptTaskEnrichment:        "never used",
		}}
		f.provider = provider
		rows := f.detect(t, clearBody)
		if slices.ContainsFunc(rows, func(row l1.JournalInput) bool {
			return row.ActionType == daemon.EventRequestQualityEnriched
		}) {
			t.Fatal("an oversized enricher prompt wrote an enriched row")
		}
		if calls := provider.recordedCalls(); len(calls) != 1 ||
			calls[0].Task != daemon.AttemptTaskQualityAssessment {
			t.Fatalf("provider calls = %+v", calls)
		}
		run, err := l1.NewRunDirectory(planningTraceID, f.store)
		if err != nil {
			t.Fatal(err)
		}
		enrichedSlot, err := l1.NewRunSlot(l1.RunSlotRequest, "enriched")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = run.ReadRunContent(t.Context(), enrichedSlot); err == nil {
			t.Fatal("an oversized enricher prompt published a slot")
		}
	})
}

func TestAssessorPromptMatchesKept(t *testing.T) {
	cfg := schemas.QualityGateConfig{
		Enabled: true, Mode: leaf.QualityGateLLM, AutoEnrich: true, MaxClarificationRounds: 2,
		Thresholds: schemas.QualityGateThresholds{Minimum: 20, Enrichment: 50, Proceed: 70},
	}
	for _, body := range []string{"", vagueBody, clearBody, technicalBody} {
		t.Run("ordinary-"+body, func(t *testing.T) {
			call := evaluateAssessorCall(t, cfg, body)
			if call.Prompt != l0.AssessorPrompt(body) {
				t.Fatalf("prompt is not the literal assessor substitution")
			}
		})
	}
	for _, test := range []struct {
		name string
		body string
	}{
		{"dollar-ampersand", "Fix the parser and keep $& in the error message."},
		{"dollar-dollar", "Fix the report so it prints $$ instead of the matched text."},
		{"dollar-backtick", "Document $` in the prompt template guide."},
		{"dollar-quote", "Document $' in the prompt template guide."},
		{"request-text-placeholder", "Replace {requestText} only once in the template."},
		{"replacement-mix", "Keep $&, $$, $`, $' and {requestText} literal in the assessor prompt."},
	} {
		t.Run(test.name, func(t *testing.T) {
			call := evaluateAssessorCall(t, cfg, test.body)
			if call.Prompt != l0.AssessorPrompt(test.body) || !strings.Contains(call.Prompt, test.body) {
				t.Fatalf("D-275-16 body changed the literal assessor substitution")
			}
		})
	}
}

func evaluateAssessorCall(t *testing.T, cfg schemas.QualityGateConfig, body string) daemon.AdmittedCompletion {
	t.Helper()
	provider := &gateProvider{content: validAssessmentResponse}
	gate := daemon.NewIntakeGate(cfg, provider)
	if _, err := gate.Evaluate(t.Context(), daemon.IntakeRequest{
		RequestID: gateRequestID, TraceID: planningTraceID, Body: body,
		FileSHA256: leaf.Digest(strings.Repeat("a", 64)), Round: 1,
	}); err != nil {
		t.Fatal(err)
	}
	calls := provider.recordedCalls()
	if len(calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(calls))
	}
	call := calls[0]
	if call.AttemptID != "intake-"+gateRequestID+"-1" || call.TraceID != planningTraceID ||
		call.Task != daemon.AttemptTaskQualityAssessment || call.Mode != attempt.WorkerModeSandboxed ||
		call.Classification != leaf.DataClassificationInternal || call.CallSite == nil ||
		call.CallSite.StepID != "intake" {
		t.Fatalf("admitted call = %+v", call)
	}
	return call
}

// checkExhausted answers round 1 with a text that still scores clarify under a one-round limit.
func checkExhausted(t *testing.T) {
	t.Helper()
	f := heldFixture(t)
	f.cfg.MaxClarificationRounds = 1
	if resp, _ := f.clarify(t, daemon.ControlRequest{
		RequestID: gateRequestID, Answers: answer("q1-1", "How?"),
	}); !resp.OK || resp.Round != 1 {
		t.Fatalf("answer %+v", resp)
	}
	requireGateRows(t, f.redetect(t), "request.quality_assessed", l1.ActionRequestClarificationExhausted)
	requireSkippedReason(t, f.redetect(t), "clarification_exhausted")
	f.files.set(append(f.files.get(), []byte("- note: Why?\n")...))
	requireGateRows(t, f.redetect(t), "request.quality_assessed", l1.ActionRequestClarificationExhausted)
	if resp, rows := f.clarify(t, daemon.ControlRequest{
		RequestID: gateRequestID, Answers: answer("q2-1", "x"),
	}); resp.Reason != "not_held" || len(rows) != 1 {
		t.Fatalf("clarify exhausted %+v", resp)
	}
	if len(f.store.files) != 0 || len(f.journal.events) != 0 {
		t.Fatal("published exhausted request")
	}
}

// checkAnswered covers the Answered state: the old bytes are held again, the round is not consumed twice,
// and the answered revision enters intake as round 2.
func checkAnswered(t *testing.T) {
	t.Helper()
	f := heldFixture(t)
	held := f.files.get()
	resp, rows := f.clarify(t, daemon.ControlRequest{RequestID: gateRequestID, Answers: answer("q1-1", clearBody)})
	if !resp.OK || resp.Round != 1 {
		t.Fatalf("answer %+v", resp)
	}
	requireGateRows(t, rows, l1.ActionRequestClarificationAnswered)
	answered := f.files.get()
	if !bytes.HasPrefix(answered, held) ||
		!strings.HasSuffix(string(answered), "\n## Clarification round 1\n\n- q1-1: "+clearBody+"\n") {
		t.Fatalf("answered file %q", answered)
	}
	f.files.set(held)
	requireSkippedReason(t, f.redetect(t), "clarification_pending")
	if resp, _ = f.clarify(t, daemon.ControlRequest{
		RequestID: gateRequestID, Answers: answer("q1-1", clearBody),
	}); resp.Reason != "stale_round" {
		t.Fatalf("repeated answer %+v", resp)
	}
	f.files.set(answered)
	f.redetect(t)
	if len(f.journal.events) != 1 {
		t.Fatalf("answered revision not admitted: %s", f.logs.String())
	}
	requireSkippedReason(t, f.redetect(t), "duplicate_ingress")
}

func checkFallbackQuestion(t *testing.T) {
	t.Helper()
	f := newIntakeFixture()
	f.cfg.Thresholds.Enrichment = 65
	rows := f.detect(t, technicalBody)
	requireGateRows(t, rows, "request.quality_assessed", l1.ActionRequestClarificationRequested)
	var record l1.RequestClarificationRecord
	if err := json.Unmarshal(rows[1].Payload, &record); err != nil || len(record.Questions) != 1 ||
		record.Questions[0].ID != "q1-1" ||
		!strings.HasPrefix(record.Questions[0].Text, "Describe the change") {
		t.Fatal(record, err)
	}
}

func checkJournalFailure(t *testing.T) {
	t.Helper()
	f := newIntakeFixture()
	f.journal.fail = errors.New("journal unavailable")
	requireGateRows(t, f.detect(t, clearBody))
	if len(f.store.files) != 0 || !strings.Contains(f.logs.String(), "clarification_state_unavailable") {
		t.Fatal(f.logs.String())
	}
}

func TestHeldDuplicateWritesOnlySkipWithMalformedScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.frontmatter = "\nscope: 42"
		rows := f.detect(t, vagueBody)
		requireGateRows(t, rows, daemon.EventFrontmatterScopeMalformed, daemon.EventRequestQualityAssessed,
			l1.ActionRequestClarificationRequested)
		requireSkippedReason(t, f.detect(t, vagueBody), "clarification_pending")
	})
}

func TestClarificationRoundLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := heldFixture(t)
		f.cfg.MaxClarificationRounds = 1
		if resp, _ := f.clarify(t, daemon.ControlRequest{
			RequestID: gateRequestID, Answers: answer("q1-1", "How?"),
		}); !resp.OK {
			t.Fatalf("answer %+v", resp)
		}
		rows := f.redetect(t)
		requireGateRows(t, rows, "request.quality_assessed", l1.ActionRequestClarificationExhausted)
		var record l1.RequestClarificationRecord
		if err := json.Unmarshal(rows[1].Payload, &record); err != nil || record.Round != 2 ||
			record.RequestID != gateRequestID || len(record.Questions) != 0 {
			t.Fatalf("exhausted record %+v: %v", record, err)
		}
		if len(f.store.files) != 0 || len(f.journal.events) != 0 || len(f.journal.admitted) != 0 {
			t.Fatal("exhausted request produced a run")
		}
	})
}

func TestReusedRequestNameStartsAtRoundOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := heldFixture(t)
		f.cfg.MaxClarificationRounds = 1
		if resp, _ := f.clarify(t, daemon.ControlRequest{
			RequestID: gateRequestID, Answers: answer("q1-1", "How?"),
		}); !resp.OK {
			t.Fatalf("answer %+v", resp)
		}
		requireGateRows(t, f.redetect(t), "request.quality_assessed", l1.ActionRequestClarificationExhausted)
		request := strings.Replace(controllerRequest, "Do it.", vagueBody, 1)
		f.files.set([]byte(strings.Replace(request, planningTraceID, "22222222-2222-4222-8222-222222222222", 1)))
		rows := f.redetect(t)
		requireGateRows(t, rows, "request.quality_assessed", l1.ActionRequestClarificationRequested)
		var record l1.RequestClarificationRecord
		if err := json.Unmarshal(rows[1].Payload, &record); err != nil || record.Round != 1 ||
			len(record.Questions) == 0 {
			t.Fatalf("new request under a reused name %+v: %v", record, err)
		}
		resp, _ := f.clarify(t, daemon.ControlRequest{RequestID: gateRequestID})
		if !resp.OK || resp.Round != 1 || len(resp.Questions) != len(record.Questions) {
			t.Fatalf("listing of the new request %+v", resp)
		}
		if resp, _ = f.clarify(t, daemon.ControlRequest{
			RequestID: gateRequestID, Answers: answer("q1-1", clearBody),
		}); !resp.OK || resp.Round != 1 {
			t.Fatalf("answer of the new request %+v", resp)
		}
	})
}

func TestAtMostFiveQuestionsPerRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newIntakeFixture()
		f.files = newClarifyFiles()
		f.cfg.Mode = leaf.QualityGateLLM
		severities := []string{"minor", "major", "blocker", "minor", "major", "blocker", "minor"}
		issues := make([]string, 0, len(severities))
		for index, severity := range severities {
			issues = append(issues, fmt.Sprintf(
				`{"type":"vague","description":"d%d","severity":%q,"suggestion":"s%d"}`, index, severity, index))
		}
		f.provider = &gateProvider{content: `{"score":30,"level":"poor","issues":[` + strings.Join(issues, ",") +
			`],"recommendation":"needs-clarification"}`}
		rows := f.detect(t, technicalBody)
		requireGateRows(t, rows, "request.quality_assessed", l1.ActionRequestClarificationRequested)
		var record l1.RequestClarificationRecord
		if err := json.Unmarshal(rows[1].Payload, &record); err != nil {
			t.Fatal(err)
		}
		want := []string{"s2", "s5", "s1", "s4", "s0"}
		resp, _ := f.clarify(t, daemon.ControlRequest{RequestID: gateRequestID})
		if len(record.Questions) != len(want) || len(resp.Questions) != len(want) {
			t.Fatalf("questions %+v listing %+v", record.Questions, resp.Questions)
		}
		for index, text := range want {
			id := fmt.Sprintf("q1-%d", index+1)
			if record.Questions[index].Text != text || record.Questions[index].ID != id ||
				resp.Questions[index] != (daemon.ClarifyQuestion{
					ID: id, Text: text, Severity: string(record.Questions[index].Severity),
				}) {
				t.Fatalf("question %d: %+v listing %+v", index, record.Questions[index], resp.Questions[index])
			}
		}
	})
}
