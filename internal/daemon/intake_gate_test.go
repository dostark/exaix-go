package daemon_test

import (
	"bytes"
	"context"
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
	err     error
}

func (p *gateProvider) Complete(
	_ context.Context, call daemon.AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	p.mu.Lock()
	p.calls = append(p.calls, call)
	p.mu.Unlock()
	if p.err != nil {
		return attempt.ProviderCompletion{}, p.err
	}
	return attempt.ProviderCompletion{
		Model: "gate-fixture", Content: p.content, FinishReason: leaf.ProviderFinishStop,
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
func (f *intakeFixture) detect(t *testing.T, body string) []l1.JournalInput {
	t.Helper()
	start := len(f.journal.inputs)
	request := strings.Replace(controllerRequest, "agent_role: coder", "agent_role: coder"+f.frontmatter, 1)
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requestFiles{raw: strings.Replace(request, "Do it.", body, 1)}, Journal: f.journal,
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
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controller.Start(ctx)
	if err = controller.HandleDetected(ctx, gateFile); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	cancel()
	if err = controller.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f.journal.inputs[start:]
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

func checkExhausted(t *testing.T) {
	t.Helper()
	f := newIntakeFixture()
	f.cfg.MaxClarificationRounds = 1
	rows := f.detect(t, vagueBody)
	requireGateRows(t, rows, "request.quality_assessed", l1.ActionRequestClarificationRequested)
	answered := rows[1]
	answered.ActionType = l1.ActionRequestClarificationAnswered
	f.journal.inputs = append(f.journal.inputs, answered)
	requireGateRows(t, f.detect(t, "How?"), "request.quality_assessed", l1.ActionRequestClarificationExhausted)
	requireSkippedReason(t, f.detect(t, "How?"), "clarification_exhausted")
	if len(f.store.files) != 0 {
		t.Fatal("published exhausted request")
	}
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
