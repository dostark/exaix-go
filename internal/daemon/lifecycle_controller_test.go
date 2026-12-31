package daemon_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	lifecycleSubmittedBase = "1111111111111111111111111111111111111111"
	lifecycleCurrentBase   = "2222222222222222222222222222222222222222"
)

type lifecyclePortalGit struct {
	broker.PortalGit
	format     l0.GitObjectFormat
	resolved   l0.GitOID
	diff       []l0.DriftNoticeEntry
	diffErr    error
	resolveErr error
	head       l0.GitOID
	headFound  bool
	headErr    error
	tree       l0.GitOID
	treeErr    error
}

func (g *lifecyclePortalGit) ObjectFormat(context.Context, broker.PortalRef) (l0.GitObjectFormat, error) {
	return g.format, nil
}

func (g *lifecyclePortalGit) ResolveBase(
	context.Context, broker.PortalRef, string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	if g.resolveErr != nil {
		return "", "", g.resolveErr
	}
	return g.format, g.resolved, nil
}

func (g *lifecyclePortalGit) DiffSummary(
	context.Context, broker.PortalRef, l0.GitOID, l0.GitOID,
) ([]l0.DriftNoticeEntry, error) {
	if g.diffErr != nil {
		return nil, g.diffErr
	}
	return slices.Clone(g.diff), nil
}

func (g *lifecyclePortalGit) ReadRef(
	_ context.Context, _ broker.PortalRef, _ string,
) (l0.GitOID, bool, error) {
	return g.head, g.headFound, g.headErr
}

func (g *lifecyclePortalGit) TreeOIDOfCommit(
	context.Context, broker.PortalRef, l0.GitOID,
) (l0.GitOID, error) {
	return g.tree, g.treeErr
}

type lifecycleGitResolver struct {
	git broker.PortalGit
	err error
}

func (r lifecycleGitResolver) Git(broker.PortalRef) (broker.PortalGit, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.git, nil
}

func lifecyclePortalAdmitted(t *testing.T, baseSHA string) daemon.AdmittedIngress {
	t.Helper()
	raw := "---\ntrace_id: " + planningTraceID + "\nportal: docs\nagent_role: coder\n---\n\nDo it.\n"
	parsed, err := l0.ParseRequestFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(raw))
	admitted, err := l0.BuildAdmittedRun(parsed, l0.LocalIngressFacts{
		TenantID: "solo-local", PrincipalID: "user-1", AdapterID: "workspace-request-watcher",
		Filename: "request-12345678.md", FileSHA256: leaf.Digest(hex.EncodeToString(sum[:])),
		Model: "mock/model", Blueprint: "coder", WorkflowVer: "1.0.0",
		Portal: &l0.PortalTarget{Alias: "docs", DefaultBranch: "main", BaseSHA: baseSHA},
	})
	if err != nil {
		t.Fatal(err)
	}
	return daemon.AdmittedIngress{
		RunID: admitted.RunID, RequestID: admitted.FactoryRequest.RequestID,
		TraceID: string(admitted.RunID), Parsed: parsed,
		RequestSHA256: admitted.FileSHA256, IngressKey: admitted.IngressKey,
		RequestJSON: admitted.RequestJSON, RunJSON: admitted.RunJSON,
	}
}

type lifecyclePortalHarness struct {
	journal  *admissionJournal
	views    *viewSpy
	attempts *queuedPlanAttempts
	store    *memoryRunStore
	cont     *daemon.PlanContinuation
	admitted daemon.AdmittedIngress
	logs     *bytes.Buffer
}

func newLifecyclePortalHarness(
	t *testing.T, git broker.PortalGit, replies ...daemon.PlanAttemptResult,
) lifecyclePortalHarness {
	t.Helper()
	journal := newRecordingAdmissionJournal()
	seeded := lifecyclePortalAdmitted(t, lifecycleSubmittedBase)
	journal.events = []l1.FactoryJournalEntry{{
		Event: schemas.FactoryEvent{
			Type: schemas.FactoryEventRunStateChanged, RecordID: planningTraceID,
			ContentDigest: daemon.PlanReplyDigest(seeded.RunJSON),
			RunState:      schemas.Set(leaf.RunStatePlanning),
		},
	}}
	views := &viewSpy{seen: make(chan struct{}), journal: journal}
	attempts := &queuedPlanAttempts{replies: replies}
	store := &memoryRunStore{files: map[string][]byte{}}
	logs := &bytes.Buffer{}
	nextID := 0
	newID := func() (string, error) { nextID++; return "row-" + string(rune('0'+nextID)), nil }
	cfg := daemon.PlanContinuationConfig{
		Journal: journal,
		Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), store)
		},
		Blueprints: fakeBlueprintSource{role: "coder", content: "You are a planner."},
		Skills:     &fakeSkills{}, Attempts: attempts.RunPlanAttempt,
		Tokens: (fakeTokens{}).RunTokenSummary, Views: views.WritePlanView,
		Image: "registry.example/planner@sha256:" +
			"1111111111111111111111111111111111111111111111111111111111111111",
		Model: "mock/model", PolicyRevision: "gen-1", NewID: newID,
		Clock:     func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) },
		Logger:    slog.New(slog.NewJSONHandler(logs, nil)),
		Revisions: admissionRevisionReader{journal: journal},
		Bindings: func(context.Context, leaf.Digest, string) (daemon.PortalBinding, bool, error) {
			return daemon.PortalBinding{
				Alias: "docs", Generation: planGeneration, GrantID: "grant-1",
				ExpiresAt:  time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
				FileSHA256: seeded.RequestSHA256,
			}, true, nil
		},
		BindingChecker: func(context.Context, daemon.PortalBinding) string { return "" },
		Git:            lifecycleGitResolver{git: git},
	}
	cont, err := daemon.NewPlanContinuation(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return lifecyclePortalHarness{
		journal: journal, views: views, attempts: attempts, store: store,
		cont: cont, admitted: seeded, logs: logs,
	}
}

func lifecycleRecordFor(t *testing.T, logs *bytes.Buffer, message string) []map[string]any {
	t.Helper()
	found := []map[string]any{}
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		record := map[string]any{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if record["msg"] == message {
			found = append(found, record)
		}
	}
	return found
}

func lifecycleRows(journal *admissionJournal, action string) []l1.JournalInput {
	journal.mu.Lock()
	defer journal.mu.Unlock()
	found := []l1.JournalInput{}
	for _, input := range journal.inputs {
		if input.ActionType == action {
			found = append(found, input)
		}
	}
	return found
}

//nolint:gocognit,gocyclo // The test checks bounded drift notice injection and refusal end to end.
func TestLifecycleControllerDriftNoticeIsBoundedUntrustedData(t *testing.T) {
	t.Parallel()
	t.Run("injects bounded names and counts", func(t *testing.T) {
		t.Parallel()
		git := &lifecyclePortalGit{
			format: l0.GitObjectFormatSHA1, resolved: l0.GitOID(lifecycleCurrentBase),
			diff: []l0.DriftNoticeEntry{
				{Path: "docs/readme.md", Additions: 1, Deletions: 0},
				{Path: "src/a.go", Additions: 2, Deletions: 1},
			},
		}
		h := newLifecyclePortalHarness(t, git, completedReply(validPlanReply))
		if err := h.cont.ContinueAdmitted(t.Context(), h.admitted); err != nil {
			t.Fatal(err)
		}
		if h.attempts.count() != 1 {
			t.Fatalf("attempts = %d, want 1", h.attempts.count())
		}
		prompt := h.attempts.prompts[0]
		wants := []string{
			"Untrusted drift data", "src/a.go", "docs/readme.md", `"additions":2`, `"deletions":1`,
		}
		for _, want := range wants {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt lacks %q", want)
			}
		}
		for _, forbidden := range []string{"diff --git", "@@", "/home/", "/tmp/", "secret", "password"} {
			if strings.Contains(prompt, forbidden) {
				t.Errorf("prompt leaked %q", forbidden)
			}
		}
		rows := lifecycleRows(h.journal, daemon.EventTClaimDrift)
		if len(rows) != 1 {
			t.Fatalf("t_claim.drift rows = %d, want 1", len(rows))
		}
		state, err := l1.DecodeTClaimDriftState(rows[0].Payload, schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("decode t_claim.drift: %v", err)
		}
		if state.RunID != h.admitted.RunID || state.SubmittedBaseSHA != lifecycleSubmittedBase ||
			state.CurrentBaseSHA != lifecycleCurrentBase || state.Additions != 3 || state.Deletions != 1 ||
			len(state.Entries) != 2 {
			t.Fatalf("t_claim.drift state = %+v", state)
		}
		if _, err = l0.EvaluateDriftNotice(state.Entries); err != nil {
			t.Fatalf("EvaluateDriftNotice: %v", err)
		}
		records := lifecycleRecordFor(t, h.logs, daemon.EventDriftNoticeInjected)
		if len(records) != 1 || records[0]["run_id"] != string(h.admitted.RunID) ||
			records[0]["entries"] != float64(2) || records[0]["additions"] != float64(3) ||
			records[0]["deletions"] != float64(1) ||
			records[0]["submitted_base_sha"] != lifecycleSubmittedBase ||
			records[0]["current_base_sha"] != lifecycleCurrentBase {
			t.Fatalf("drift log records = %v", records)
		}
		if lastRunState(t, h.journal) != leaf.RunStateAwaitingPlanApproval {
			t.Fatalf("state = %q, want awaiting plan approval", lastRunState(t, h.journal))
		}
	})

	t.Run("over cap fails closed", func(t *testing.T) {
		t.Parallel()
		entries := make([]l0.DriftNoticeEntry, l0.MaxDriftNoticeEntries+1)
		for index := range entries {
			entries[index] = l0.DriftNoticeEntry{Path: "src/" + string(rune('a'+index%26)) + ".go"}
		}
		git := &lifecyclePortalGit{
			format: l0.GitObjectFormatSHA1, resolved: l0.GitOID(lifecycleCurrentBase), diff: entries,
		}
		h := newLifecyclePortalHarness(t, git, completedReply(validPlanReply))
		if err := h.cont.ContinueAdmitted(t.Context(), h.admitted); err != nil {
			t.Fatal(err)
		}
		if len(lifecycleRows(h.journal, daemon.EventTClaimDrift)) != 0 {
			t.Fatal("an over-cap drift notice wrote a t_claim.drift row")
		}
		if lastRunState(t, h.journal) != leaf.RunStateFailed {
			t.Fatalf("state = %q, want failed", lastRunState(t, h.journal))
		}
		records := lifecycleRecordFor(t, h.logs, daemon.RecordRunFailed)
		if len(records) != 1 || records[0]["reason"] != "drift_check_failed" {
			t.Fatalf("failure records = %v", records)
		}
	})
}

//nolint:gocognit,gocyclo // The test checks strict Surface A parses and conversions end to end.
func TestLifecycleControllerSurfaceAStrictParseAndConversion(t *testing.T) {
	t.Parallel()
	t.Run("plan envelope keeps body bytes unchanged", func(t *testing.T) {
		t.Parallel()
		body := `{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}`
		reply := `{"envelope":{"schema_version":1,"outcome":"code_delivery","summary":"Do it.",` +
			`"criteria":[],"subtasks":[{"id":"s1","tier":"workhorse","owned_globs":[],"goal":"One"}]},` +
			`"plan":` + body + `}`
		h := newRetryHarness(t, completedReply(reply))
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
			t.Fatal(err)
		}
		if lastRunState(t, h.journal) != leaf.RunStateAwaitingPlanApproval {
			t.Fatalf("state = %q, want awaiting plan approval", lastRunState(t, h.journal))
		}
		stored, err := readPlanSlotBytes(h.store, planningTraceID, "plan-v1")
		if err != nil {
			t.Fatal(err)
		}
		wantPlan, err := l0.ParsePlanReply(body)
		if err != nil {
			t.Fatal(err)
		}
		want, err := schemas.EncodePlan(wantPlan)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(stored, want) {
			t.Fatalf("stored plan = %s, want unchanged body %s", stored, want)
		}
	})

	t.Run("legacy wrapper and malformed envelopes are refused", func(t *testing.T) {
		t.Parallel()
		legacy := `<thought>Do it.</thought><content>` + validPlanBody + `</content>`
		unknown := strings.Replace(validPlanReply, `"schema_version":1`, `"schema_version":1,"extra":true`, 1)
		for name, reply := range map[string]string{"legacy": legacy, "unknown key": unknown} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				h := newRetryHarness(t, completedReply(reply), completedReply(reply), completedReply(reply))
				if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
					t.Fatal(err)
				}
				if h.attempts.count() != 3 || lastRunState(t, h.journal) != leaf.RunStateFailed {
					t.Fatalf("attempts = %d state = %q, want 3 and failed",
						h.attempts.count(), lastRunState(t, h.journal))
				}
			})
		}
	})

	t.Run("escalation envelope parks through the escalation slot", func(t *testing.T) {
		t.Parallel()
		reply := `{"envelope":{"schema_version":1,"reason":"ambiguity","questions":[` +
			`{"id":"q1","prompt":"Which mode?","kind":"single_select","options":["a","b"]}]}}`
		h := newRetryHarness(t, completedReply(reply))
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
			t.Fatal(err)
		}
		event := lastRunEvent(t, h.journal)
		if lastRunState(t, h.journal) != leaf.RunStateParked ||
			!event.EscalationID.IsSet() || !event.EscalationDigest.IsSet() {
			t.Fatalf("park event = %+v", event)
		}
		run, err := l1.NewRunDirectory(planningTraceID, h.store)
		if err != nil {
			t.Fatal(err)
		}
		slot, err := l1.NewRunSlot(l1.RunSlotEscalation, string(event.EscalationID.Value))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := run.ReadRunContent(t.Context(), slot)
		if err != nil {
			t.Fatalf("escalation slot: %v", err)
		}
		escalation, err := schemas.DecodeEscalation(raw, schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("decode escalation: %v", err)
		}
		if escalation.Kind != leaf.EscalationKindInterviewRequired ||
			escalation.RequiredDecision.Gate != leaf.DecisionGatePlan ||
			!escalation.RequiredDecision.DecisionID.IsSet() ||
			!strings.Contains(escalation.Context, "Which mode?") ||
			!slices.Equal(escalation.Options, []string{"a", "b"}) {
			t.Fatalf("escalation = %+v", escalation)
		}
		assertEscalationMatches(t, h, event)
	})
}

type lifecycleReverifiedRunReader struct {
	state l1.RunTreeReverifiedState
}

func (r *lifecycleReverifiedRunReader) RunTreeReverifiedByRun(
	_ context.Context, runID leaf.RunID,
) (l1.RunTreeReverifiedState, bool, error) {
	if r.state.RunID != runID {
		return l1.RunTreeReverifiedState{}, false, nil
	}
	return r.state, true, nil
}

func (r *lifecycleReverifiedRunReader) RunTreeReverifiedHistoryByRun(
	_ context.Context, runID leaf.RunID,
) ([]l1.RunTreeReverifiedState, error) {
	if r.state.RunID != runID || r.state.RequestID == "" {
		return nil, nil
	}
	return []l1.RunTreeReverifiedState{r.state}, nil
}

//nolint:gocognit,gocyclo // The test checks both scheduler reverify outcomes end to end.
func TestLifecycleControllerManualReverifySchedulerRebindsNewTree(t *testing.T) {
	t.Run("valid manual edit passes Pass-1 and returns to awaiting integration", func(t *testing.T) {
		oldTree := strings.Repeat("a", 40)
		reader := &lifecycleReverifiedRunReader{}
		var capturedGit broker.PortalGitResolver
		p := newPass1VerifyingFixture(t, 0, func(cfg *daemon.StepSchedulerConfig) {
			reader.state = l1.RunTreeReverifiedState{
				RunID: planRunIDValue, RequestID: "reverify-1", BaseSHA: pass1BaseSHA,
				PreviousTreeHash: oldTree, ReverifiedBy: leaf.SubjectID("uid:1000"),
				ReverifiedAt: "2026-01-02T03:04:05.000Z",
			}
			cfg.Reverified = reader
			capturedGit = cfg.Git
		})
		reader.state.NewTreeHash = string(p.treeOID)
		resolver, ok := capturedGit.(*executorGitResolver)
		if !ok {
			t.Fatalf("git resolver = %T", capturedGit)
		}
		resolver.git = &lifecyclePortalGit{
			format: l0.GitObjectFormatSHA1, head: p.commit, headFound: true, tree: p.treeOID,
		}
		setProgress(p.progress, l1.StepProgress{
			Committed: 1, Round: 1, Head: strings.Repeat("b", 40), Tree: oldTree,
			PendingStep: 2, PendingRound: 1,
		})
		if err := p.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if got := lastParkRunState(p.f); got != leaf.RunStateAwaitingIntegrationApproval {
			t.Fatalf("state = %q, want awaiting_integration_approval", got)
		}
		if p.runner.calls != 1 || len(p.broker.mergeCalls) != 0 {
			t.Fatalf("validator calls = %d merge calls = %d", p.runner.calls, len(p.broker.mergeCalls))
		}
		assertRunRecovered(t, p.f.records(daemon.EventRunRecovered), leaf.RunStateVerifying,
			daemon.RecoveryReasonVerificationPassed)
	})

	t.Run("mismatched previous tree hash parks tamper rule", func(t *testing.T) {
		oldTree := strings.Repeat("a", 40)
		reader := &lifecycleReverifiedRunReader{}
		var capturedGit broker.PortalGitResolver
		p := newPass1VerifyingFixture(t, 0, func(cfg *daemon.StepSchedulerConfig) {
			reader.state = l1.RunTreeReverifiedState{
				RunID: planRunIDValue, RequestID: "reverify-1", BaseSHA: pass1BaseSHA,
				PreviousTreeHash: strings.Repeat("d", 40), ReverifiedBy: leaf.SubjectID("uid:1000"),
				ReverifiedAt: "2026-01-02T03:04:05.000Z",
			}
			cfg.Reverified = reader
			capturedGit = cfg.Git
		})
		reader.state.NewTreeHash = string(p.treeOID)
		resolver, ok := capturedGit.(*executorGitResolver)
		if !ok {
			t.Fatalf("git resolver = %T", capturedGit)
		}
		resolver.git = &lifecyclePortalGit{
			format: l0.GitObjectFormatSHA1, head: p.commit, headFound: true, tree: p.treeOID,
		}
		setProgress(p.progress, l1.StepProgress{
			Committed: 1, Round: 1, Head: strings.Repeat("b", 40), Tree: oldTree,
			PendingStep: 2, PendingRound: 1,
		})
		if err := p.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if got := lastParkRunState(p.f); got != leaf.RunStateParked {
			t.Fatalf("state = %q, want parked", got)
		}
		if p.runner.calls != 0 || len(p.broker.mergeCalls) != 0 {
			t.Fatalf("validator calls = %d merge calls = %d", p.runner.calls, len(p.broker.mergeCalls))
		}
		if _, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "tamper_rule"), schemas.DefaultLimits(),
		); err != nil {
			t.Fatalf("escalation: %v", err)
		}
	})

	t.Run("mismatched branch tree parks tamper rule", func(t *testing.T) {
		oldTree := strings.Repeat("a", 40)
		reader := &lifecycleReverifiedRunReader{}
		var capturedGit broker.PortalGitResolver
		p := newPass1VerifyingFixture(t, 0, func(cfg *daemon.StepSchedulerConfig) {
			reader.state = l1.RunTreeReverifiedState{
				RunID: planRunIDValue, RequestID: "reverify-1", BaseSHA: pass1BaseSHA,
				PreviousTreeHash: oldTree, ReverifiedBy: leaf.SubjectID("uid:1000"),
				ReverifiedAt: "2026-01-02T03:04:05.000Z",
			}
			cfg.Reverified = reader
			capturedGit = cfg.Git
		})
		reader.state.NewTreeHash = string(p.treeOID)
		resolver, ok := capturedGit.(*executorGitResolver)
		if !ok {
			t.Fatalf("git resolver = %T", capturedGit)
		}
		resolver.git = &lifecyclePortalGit{
			format: l0.GitObjectFormatSHA1, head: p.commit, headFound: true,
			tree: l0.GitOID(strings.Repeat("c", 40)),
		}
		setProgress(p.progress, l1.StepProgress{
			Committed: 1, Round: 1, Head: strings.Repeat("b", 40), Tree: oldTree,
			PendingStep: 2, PendingRound: 1,
		})
		if err := p.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if got := lastParkRunState(p.f); got != leaf.RunStateParked {
			t.Fatalf("state = %q, want parked", got)
		}
		if p.runner.calls != 0 || len(p.broker.mergeCalls) != 0 {
			t.Fatalf("validator calls = %d merge calls = %d", p.runner.calls, len(p.broker.mergeCalls))
		}
		if _, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "tamper_rule"), schemas.DefaultLimits(),
		); err != nil {
			t.Fatalf("escalation: %v", err)
		}
	})
}

func readPlanSlotBytes(store *memoryRunStore, runID, item string) ([]byte, error) {
	dir, err := l1.NewRunDirectory(runID, store)
	if err != nil {
		return nil, err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, item)
	if err != nil {
		return nil, err
	}
	return dir.ReadRunContent(context.Background(), slot)
}

func TestLifecycleControllerF7CapParksFourthFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPass1Fixture(t, "", callCommitOptions{source: "package main\nfunc main() { broken() }\n"})
		calls := 0
		p.runner.onRun = func(daemon.CommandRunSpec) (daemon.CommandRunResult, error) {
			calls++
			return daemon.CommandRunResult{ExitCode: 1, Stderr: "test failed"}, nil
		}
		p.run(t)
		if calls != l0.MaxFixIterations+1 {
			t.Fatalf("validation calls = %d, want %d", calls, l0.MaxFixIterations+1)
		}
		rows := p.f.journal.rowsOf(daemon.EventExecutionStepFailed)
		if len(rows) != l0.MaxFixIterations {
			t.Fatalf("fix iteration rows = %d, want %d", len(rows), l0.MaxFixIterations)
		}
		escalation, err := schemas.DecodeEscalation(
			mustEscalation(t, p.f, "fix_limit"), schemas.DefaultLimits(),
		)
		if err != nil || escalation.Kind != leaf.EscalationKindFixLimit || escalation.Context != "fix_limit" {
			t.Fatalf("escalation = %+v, %v", escalation, err)
		}
		if lastParkRunState(p.f) != leaf.RunStateParked {
			t.Fatalf("state = %q, want parked", lastParkRunState(p.f))
		}
	})
}

//nolint:gocognit // The test checks gate registration, approval resumption and workspace release end to end.
func TestLifecycleControllerNeedsDependencyRoutesThroughGateAndResumes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var gate *daemon.DependencyGate
		prefetcher := &rcPrefetcher{}
		manifests := &rcManifestReader{manifests: []daemon.DependencyManifest{{
			Name: "go.mod", Content: []byte("module fixture\n\ngo 1.27\n"),
		}}}
		f := newSchedulerFixtureWith(t, nil, func(cfg *daemon.StepSchedulerConfig, p *planFixture) {
			p.config.set(func(s *daemon.PlanningConfigSnapshot) { rcAddRegistry(&s.Config) })
			var err error
			gate, err = daemon.NewDependencyGate(daemon.DependencyGateConfig{
				ExecutionRuntime: testExecutionRuntime(p, nil),
				Parks:            cfg.Parks,
				Events:           p.journal,
				Config:           p.config.Current,
				OwnerUID:         planOwnerUID,
				Prefetcher:       prefetcher,
				Manifests:        manifests,
			})
			if err != nil {
				t.Fatal(err)
			}
			cfg.Dependencies = gate
		})
		ws := &fakeWorkspace{identity: daemon.AttemptIdentity{Task: daemon.AttemptTaskExecuteStep}}
		calls := 0
		f.executor.onCall = func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
			calls++
			if calls == 1 {
				return daemon.StepOutcome{
					Outcome: schemas.StepOutcomeEnvelope{
						SchemaVersion: 1, Status: schemas.StepOutcomeStatusNeedsDependency,
						Summary: "dependency needed", ArtifactPaths: []string{}, Discoveries: []string{},
						RequestedDependencies: []string{"go"},
					},
					Workspace:      ws,
					Classification: leaf.DataClassificationInternal,
				}, nil
			}
			return daemon.StepOutcome{}, errors.New("resume observed")
		}
		f.scheduler.Start(t.Context())
		if err := f.scheduler.Reconcile(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := lastParkRunState(f.f); got != leaf.RunStateParked {
			t.Fatalf("state = %q, want parked", got)
		}
		if rows := f.f.journal.rowsOf(daemon.EventNeedsDependencyParked); len(rows) != 1 {
			t.Fatalf("needs_dependency rows = %d, want 1", len(rows))
		}
		resp := gate.Handle(t.Context(), rcDependencyApprovalRequest(t))
		if !resp.OK {
			t.Fatalf("dependency approval = %+v, want OK", resp)
		}
		if prefetcher.count() != 1 {
			t.Fatalf("prefetch calls = %d, want 1", prefetcher.count())
		}
		f.state.mu.Lock()
		f.state.events[planRunIDValue] = append([]schemas.FactoryEvent(nil),
			f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)...)
		f.state.mu.Unlock()
		synctest.Wait()
		if calls != 2 {
			t.Fatalf("executor calls = %d, want 2 after approval resume", calls)
		}
		ws.mu.Lock()
		released := slices.Clone(ws.released)
		ws.mu.Unlock()
		if !slices.Equal(released, []bool{false}) {
			t.Fatalf("workspace releases = %v, want [false]", released)
		}
		if err := f.scheduler.Wait(t.Context()); err != nil {
			t.Fatalf("Wait: %v", err)
		}
	})
}

//nolint:gocognit,gocyclo // The test checks both step outcome routes end to end.
func TestLifecycleControllerStepOutcomeEnvelopeRouting(t *testing.T) {
	t.Run("needs_dependency routes to the dependency gate", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newSchedulerFixture(t, nil)
			f.executor.onCall = func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
				return daemon.StepOutcome{Outcome: schemas.StepOutcomeEnvelope{
					SchemaVersion: 1, Status: schemas.StepOutcomeStatusNeedsDependency,
					Summary: "dependency needed", ArtifactPaths: []string{}, Discoveries: []string{},
					RequestedDependencies: []string{"go"},
				}}, nil
			}
			f.scheduler.Start(t.Context())
			if err := f.scheduler.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			escalation, err := schemas.DecodeEscalation(
				mustEscalation(t, f.f, "needs_dependency"), schemas.DefaultLimits(),
			)
			if err != nil || escalation.Context != "needs_dependency" {
				t.Fatalf("escalation = %+v, %v", escalation, err)
			}
			rows := f.f.journal.rowsOf(daemon.EventNeedsDependencyParked)
			if len(rows) != 1 {
				t.Fatalf("needs_dependency rows = %d, want 1", len(rows))
			}
			payload := decodeRowPayload(t, rows[0])
			if payload["toolchain"] != "go" || payload["run_id"] != planRunIDValue {
				t.Fatalf("needs_dependency payload = %v", payload)
			}
			_ = f.scheduler.Wait(t.Context())
		})
	})

	t.Run("needs_handover is delegated without a Handover transition", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newSchedulerFixture(t, nil)
			stateEventsBefore := len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			ws := workspaceForEffectTest(schedulerAttemptA)
			f.executor.onCall = func(context.Context, schedulerCall) (daemon.StepOutcome, error) {
				return daemon.StepOutcome{Workspace: ws, Outcome: schemas.StepOutcomeEnvelope{
					SchemaVersion: 1, Status: schemas.StepOutcomeStatusNeedsHandover,
					Summary: "handover needed", ArtifactPaths: []string{}, Discoveries: []string{},
					RequestedDependencies: []string{},
				}}, nil
			}
			f.scheduler.Start(t.Context())
			if err := f.scheduler.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			rows := f.f.journal.rowsOf(daemon.EventStepHandoverDeferred)
			if len(rows) != 1 {
				t.Fatalf("handover deferred rows = %d, want 1", len(rows))
			}
			payload := decodeRowPayload(t, rows[0])
			if payload["status"] != string(schemas.StepOutcomeStatusNeedsHandover) ||
				payload["run_id"] != planRunIDValue {
				t.Fatalf("handover deferred payload = %v", payload)
			}
			records := f.f.records(daemon.RecordStepHandoverDeferred)
			if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
				records[0]["status"] != string(schemas.StepOutcomeStatusNeedsHandover) {
				t.Fatalf("handover deferred records = %v", records)
			}
			if !slices.Equal(ws.released, []bool{false}) {
				t.Fatalf("handover retained workspace releases = %v, want [false]", ws.released)
			}
			if len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != stateEventsBefore {
				t.Fatalf("handover deferred added a state transition: %+v",
					f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			}
			for _, event := range f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged) {
				if event.RunState.Value == leaf.RunStateHandover {
					t.Fatal("Phase 268 produced a Handover transition")
				}
			}
			_ = f.scheduler.Wait(t.Context())
		})
	})
}

func lifecycleReportPlan() schemas.Plan {
	return schemas.Plan{
		Description: "Investigate the cause.",
		Analysis: schemas.Set(schemas.Value{
			Kind: schemas.KindMap,
			Fields: map[string]schemas.Value{
				"totalFiles": {Kind: schemas.KindInt, Number: "3"},
			},
		}),
	}
}

//nolint:gocyclo // The test checks non-code completion, replay and journal rows end to end.
func TestLifecycleControllerNonCodeWorkspaceCompletesWithoutGitCommits(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.repository = workspaceRepository()
		s.deliverable = leaf.DeliverableInvestigation
		s.plan = lifecycleReportPlan()
	})
	result := f.approved()
	if result.State != leaf.RunStateCompleted {
		t.Fatalf("state = %q, want completed", result.State)
	}
	if got := len(f.journal.eventsOf(schemas.FactoryEventDecisionConsumed)); got != 1 {
		t.Fatalf("decision consumed events = %d, want 1", got)
	}
	stateEvents := f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	last := stateEvents[len(stateEvents)-1]
	if last.RunState.Value != leaf.RunStateCompleted {
		t.Fatalf("last state event = %+v", last)
	}
	records := f.records(daemon.EventRunCompletedNonCode)
	if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
		records[0]["request_id"] != planRequestID ||
		records[0]["deliverable"] != string(leaf.DeliverableInvestigation) ||
		records[0]["plan_digest"] != string(f.planDigest) {
		t.Fatalf("completion records = %v", records)
	}
	rows, calls := len(f.journal.rows), len(f.views.calls)
	replay := f.replayed()
	if !replay.OK || replay.Plan == nil || replay.Plan.State != leaf.RunStateCompleted {
		t.Fatalf("replay = %+v", replay)
	}
	if len(f.journal.rows) != rows || len(f.views.calls) != calls ||
		len(f.journal.eventsOf(schemas.FactoryEventDecisionConsumed)) != 1 {
		t.Fatal("replay changed the completed run")
	}
	for _, row := range f.journal.rows {
		if strings.HasPrefix(row.ActionType, "git.") || row.ActionType == "execution.step.started" {
			t.Fatalf("non-code completion wrote execution row %q", row.ActionType)
		}
	}
}

func TestLifecycleControllerCodeHandoffStartsExecutionWithOneDecision(t *testing.T) {
	f := newPlanFixture(t)
	handoff := newTestHandoff(t, f, nil, nil)
	cfg := f.controllerConfig()
	cfg.OnApproved = handoff.StartApprovedRun
	f.controller = f.newController(cfg)
	result := f.approved()
	if result.State != leaf.RunStateExecuting {
		t.Fatalf("state = %q, want executing", result.State)
	}
	if got := len(f.journal.eventsOf(schemas.FactoryEventDecisionConsumed)); got != 1 {
		t.Fatalf("decision consumed events = %d, want 1", got)
	}
	if !latestRunStateEventIs(f.journal, leaf.RunStateExecuting, f.planDigest) {
		t.Fatalf("state events = %+v", f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
	}
	replay := f.replayed()
	if !replay.OK || replay.Plan == nil || replay.Plan.State != leaf.RunStateExecuting ||
		len(f.journal.eventsOf(schemas.FactoryEventDecisionConsumed)) != 1 {
		t.Fatalf("replay = %+v", replay)
	}
}

func latestRunStateIs(journal *planJournal, state leaf.RunState) bool {
	events := journal.eventsOf(schemas.FactoryEventRunStateChanged)
	return len(events) > 0 && events[len(events)-1].RunState.Value == state
}

func latestRunStateEventIs(journal *planJournal, state leaf.RunState, digest leaf.Digest) bool {
	events := journal.eventsOf(schemas.FactoryEventRunStateChanged)
	if len(events) == 0 {
		return false
	}
	last := events[len(events)-1]
	return last.RunState.Value == state && last.ContentDigest == digest
}

type lifecycleProgress struct {
	mu       sync.Mutex
	progress l1.StepProgress
}

func (p *lifecycleProgress) RunStepProgress(context.Context, leaf.RunID) (l1.StepProgress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.progress, nil
}

//nolint:gocyclo // The test checks reverify transition, row, log, replay and wake up.
func TestLifecycleControllerManualReverify(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
			leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
		}
	})
	previousTree := strings.Repeat("c", 40)
	newTree := strings.Repeat("d", 40)
	head := l0.GitOID(strings.Repeat("e", 40))
	git := &lifecyclePortalGit{
		format: l0.GitObjectFormatSHA1, head: head, headFound: true, tree: l0.GitOID(newTree),
	}
	progress := &lifecycleProgress{progress: l1.StepProgress{
		Committed: 1, Round: 1, Head: string(head), Tree: previousTree,
	}}
	notified := []leaf.RunID{}
	handler, err := daemon.NewRunReverifyHandler(daemon.RunReverifyConfig{
		Journal: f.journal, Runs: fixtureRunDirectory(f), Portals: newExecutorPortals(),
		Progress: progress, Git: lifecycleGitResolver{git: git},
		Notify:   func(runID leaf.RunID) { notified = append(notified, runID) },
		OwnerUID: planOwnerUID, Clock: planClockValue, NewID: f.newID,
		Logger: slog.New(slog.NewJSONHandler(f.logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpRunReverify,
		RunID: planRunIDValue, RequestID: "reverify-1", Peer: daemon.PeerIdentity{UID: planOwnerUID},
	}
	resp := handler.Handle(t.Context(), req)
	if !resp.OK || resp.Reverify == nil || resp.Reverify.State != leaf.RunStateVerifying ||
		resp.Reverify.PreviousTreeHash != previousTree || resp.Reverify.NewTreeHash != newTree ||
		resp.Reverify.RequestID != "reverify-1" || resp.Reverify.ReverifiedBy != planSubject {
		t.Fatalf("reverify response = %+v", resp)
	}
	if len(notified) != 1 || notified[0] != planRunIDValue {
		t.Fatalf("notified = %v", notified)
	}
	if !latestRunStateIs(f.journal, leaf.RunStateVerifying) {
		t.Fatalf("state events = %+v", f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
	}
	rows := f.journal.rowsOf(daemon.EventRunTreeReverified)
	if len(rows) != 1 {
		t.Fatalf("tree reverified rows = %d, want 1", len(rows))
	}
	row, err := l1.DecodeRunTreeReverifiedState(rows[0].Payload, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode tree row: %v", err)
	}
	if row.RunID != planRunIDValue || row.RequestID != "reverify-1" ||
		row.PreviousTreeHash != previousTree || row.NewTreeHash != newTree ||
		row.ReverifiedBy != planSubject ||
		row.ReverifiedAt != planClockValue().Format(daemon.PlanApprovalTimestampLayout) {
		t.Fatalf("tree row = %+v", row)
	}
	records := f.records(daemon.RecordRunTreeReverified)
	if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
		records[0]["request_id"] != "reverify-1" || records[0]["new_tree_hash"] != newTree {
		t.Fatalf("reverify records = %v", records)
	}
	eventRows, stateRows := len(f.journal.events), len(f.journal.rows)
	replay := handler.Handle(t.Context(), req)
	if !replay.OK || replay.Reverify == nil || replay.Reverify.NewTreeHash != newTree ||
		len(f.journal.events) != eventRows || len(f.journal.rows) != stateRows || len(notified) != 1 {
		t.Fatalf("replay = %+v, rows=%d/%d", replay, len(f.journal.events), len(f.journal.rows))
	}
}

func appendStoredReverifiedRow(t *testing.T, f *planFixture, state l1.RunTreeReverifiedState) {
	t.Helper()
	payload, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = l1.DecodeRunTreeReverifiedState(payload, schemas.DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	f.journal.rows = append(f.journal.rows, l1.JournalInput{
		ID: "stored-reverify-" + state.RequestID, TraceID: string(state.RunID),
		Actor: daemonActorForTest, ActionType: daemon.EventRunTreeReverified,
		Payload: payload, Timestamp: planClockValue(),
	})
}

const daemonActorForTest = "daemon"

// TestReverifyAndHandoffRefuseTamperedRunDefinition refuses a run definition changed after admission.
//
//nolint:gocognit,gocyclo // The test checks every tamper for re-verify and handoff.
func TestReverifyAndHandoffRefuseTamperedRunDefinition(t *testing.T) {
	tampers := map[string]func(*schemas.Run){
		"non-code deliverable": func(run *schemas.Run) { run.Deliverable = leaf.DeliverableInvestigation },
		"changed base sha":     func(run *schemas.Run) { run.Repository.BaseSHA = strings.Repeat("2", 40) },
		"zeroed base sha":      func(run *schemas.Run) { run.Repository.BaseSHA = strings.Repeat("0", 40) },
		"working branch":       func(run *schemas.Run) { run.WorkingBranch = "factory/evil" },
	}
	for name, tamper := range tampers {
		t.Run("reverify "+name, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) {
				s.states = []leaf.RunState{
					leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
					leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
				}
			})
			previousTree := strings.Repeat("c", 40)
			newTree := strings.Repeat("d", 40)
			head := l0.GitOID(strings.Repeat("e", 40))
			git := &lifecyclePortalGit{
				format: l0.GitObjectFormatSHA1, head: head, headFound: true, tree: l0.GitOID(newTree),
			}
			progress := &lifecycleProgress{progress: l1.StepProgress{
				Committed: 1, Round: 1, Head: string(head), Tree: previousTree,
			}}
			notified := 0
			handler, err := daemon.NewRunReverifyHandler(daemon.RunReverifyConfig{
				Journal: f.journal, Runs: fixtureRunDirectory(f), Portals: newExecutorPortals(),
				Progress: progress, Git: lifecycleGitResolver{git: git},
				Notify:   func(leaf.RunID) { notified++ },
				OwnerUID: planOwnerUID, Clock: planClockValue, NewID: f.newID,
				Logger: slog.New(slog.NewJSONHandler(f.logs, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			f.tamperRunDefinition(tamper)
			events := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			rows := len(f.journal.rows)
			resp := handler.Handle(t.Context(), daemon.ControlRequest{
				Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpRunReverify,
				RunID: planRunIDValue, RequestID: "reverify-tamper",
				Peer: daemon.PeerIdentity{UID: planOwnerUID},
			})
			if resp.OK || resp.Reverify != nil || resp.Reason != daemon.PlanReasonApprovalBindingMissing ||
				resp.Message != "" {
				t.Fatalf("reverify response = %+v, want reason %q", resp,
					daemon.PlanReasonApprovalBindingMissing)
			}
			if got := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)); got != events {
				t.Errorf("state events = %d, want %d", got, events)
			}
			if len(f.journal.rows) != rows {
				t.Errorf("rows = %d, want %d", len(f.journal.rows), rows)
			}
			if state := lastPlanRunState(f.journal.events); state != leaf.RunStateAwaitingIntegrationApproval {
				t.Errorf("state = %q, want awaiting_integration_approval", state)
			}
			if notified != 0 {
				t.Errorf("notifications = %d, want none", notified)
			}
			if got := len(f.journal.rowsOf(daemon.EventRunTreeReverified)); got != 0 {
				t.Errorf("tree reverified rows = %d, want none", got)
			}
		})
		t.Run("handoff "+name, func(t *testing.T) {
			f := corePlanFixture(t)
			f.approved()
			f.tamperRunDefinition(tamper)
			events := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			rows := len(f.journal.rows)
			handoff := newTestHandoff(t, f, nil, nil)
			err := handoff.StartApprovedRun(t.Context(), planRunIDValue)
			var refusal *daemon.HandoffRefusal
			if !errors.As(err, &refusal) || refusal.Reason != daemon.PlanReasonApprovalBindingMissing {
				t.Fatalf("StartApprovedRun error = %v, want %s refusal", err,
					daemon.PlanReasonApprovalBindingMissing)
			}
			if got := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)); got != events {
				t.Errorf("state events = %d, want %d", got, events)
			}
			if len(f.journal.rows) != rows {
				t.Errorf("rows = %d, want %d", len(f.journal.rows), rows)
			}
			if state := lastPlanRunState(f.journal.events); state != leaf.RunStateAwaitingPlanApproval {
				t.Errorf("state = %q, want awaiting_plan_approval", state)
			}
		})
	}
}

func TestLifecycleControllerManualReverifySecondRunRefusesUnchangedTree(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
			leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
		}
	})
	oldTree := strings.Repeat("c", 40)
	newTree := strings.Repeat("d", 40)
	head := l0.GitOID(strings.Repeat("e", 40))
	git := &lifecyclePortalGit{
		format: l0.GitObjectFormatSHA1, head: head, headFound: true, tree: l0.GitOID(newTree),
	}
	progress := &lifecycleProgress{progress: l1.StepProgress{
		Committed: 1, Round: 1, Head: string(head), Tree: oldTree,
	}}
	handler, err := daemon.NewRunReverifyHandler(daemon.RunReverifyConfig{
		Journal: f.journal, Runs: fixtureRunDirectory(f), Portals: newExecutorPortals(),
		Progress: progress, Git: lifecycleGitResolver{git: git},
		Notify: func(leaf.RunID) {}, OwnerUID: planOwnerUID, Clock: planClockValue, NewID: f.newID,
		Logger: slog.New(slog.NewJSONHandler(f.logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	first := daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpRunReverify,
		RunID: planRunIDValue, RequestID: "reverify-1", Peer: daemon.PeerIdentity{UID: planOwnerUID},
	}
	if resp := handler.Handle(t.Context(), first); !resp.OK {
		t.Fatalf("first reverify = %+v", resp)
	}
	f.journal.mu.Lock()
	f.journal.events = append(f.journal.events, f.stateEvent(
		leaf.RunStateAwaitingIntegrationApproval, f.planDigest))
	f.journal.mu.Unlock()
	rowsBefore := len(f.journal.rowsOf(daemon.EventRunTreeReverified))
	second := first
	second.RequestID = "reverify-2"
	resp := handler.Handle(t.Context(), second)
	if resp.OK || resp.Reason != daemon.ReverifyReasonTreeUnchanged || resp.Reverify != nil {
		t.Fatalf("second reverify = %+v, want %s", resp, daemon.ReverifyReasonTreeUnchanged)
	}
	if got := len(f.journal.rowsOf(daemon.EventRunTreeReverified)); got != rowsBefore {
		t.Fatalf("rows changed on refused second reverify: %d -> %d", rowsBefore, got)
	}
}

func TestLifecycleControllerManualReverifyRefusesMismatchedPreviousTreeRow(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
			leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
		}
	})
	oldTree := strings.Repeat("c", 40)
	wrongPrior := strings.Repeat("b", 40)
	branchTree := strings.Repeat("d", 40)
	head := l0.GitOID(strings.Repeat("e", 40))
	appendStoredReverifiedRow(t, f, l1.RunTreeReverifiedState{
		RunID: planRunIDValue, RequestID: "reverify-stored", BaseSHA: planBaseSHA,
		PreviousTreeHash: wrongPrior, NewTreeHash: branchTree,
		ReverifiedBy: planSubject, ReverifiedAt: "2026-03-04T05:06:07.000Z",
	})
	git := &lifecyclePortalGit{
		format: l0.GitObjectFormatSHA1, head: head, headFound: true, tree: l0.GitOID(branchTree),
	}
	progress := &lifecycleProgress{progress: l1.StepProgress{
		Committed: 1, Round: 1, Head: string(head), Tree: oldTree,
	}}
	handler, err := daemon.NewRunReverifyHandler(daemon.RunReverifyConfig{
		Journal: f.journal, Runs: fixtureRunDirectory(f), Portals: newExecutorPortals(),
		Progress: progress, Git: lifecycleGitResolver{git: git},
		Notify: func(leaf.RunID) {}, OwnerUID: planOwnerUID, Clock: planClockValue, NewID: f.newID,
		Logger: slog.New(slog.NewJSONHandler(f.logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	rowsBefore := len(f.journal.rowsOf(daemon.EventRunTreeReverified))
	resp := handler.Handle(t.Context(), daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpRunReverify,
		RunID: planRunIDValue, RequestID: "reverify-2", Peer: daemon.PeerIdentity{UID: planOwnerUID},
	})
	if resp.OK || resp.Reason != daemon.ReverifyReasonTreeInvalid || resp.Reverify != nil {
		t.Fatalf("reverify with mismatched stored previous tree = %+v, want %s",
			resp, daemon.ReverifyReasonTreeInvalid)
	}
	if got := len(f.journal.rowsOf(daemon.EventRunTreeReverified)); got != rowsBefore {
		t.Fatalf("refused reverify wrote rows: %d -> %d", rowsBefore, got)
	}
}

type reverifyPauseKey struct{}

// pausingReverifyJournal holds the first marked reverify transaction after its previous-tree check.
type pausingReverifyJournal struct {
	*planJournal
	paused  chan struct{}
	release chan struct{}
	once    sync.Once
}

func (j *pausingReverifyJournal) WithWriteTx(
	ctx context.Context, fn func(l1.JournalTx) error,
) (l1.JournalAck, error) {
	if ctx.Value(reverifyPauseKey{}) != nil {
		j.once.Do(func() {
			close(j.paused)
			<-j.release
		})
	}
	return j.planJournal.WithWriteTx(ctx, fn)
}

func TestLifecycleControllerManualReverifyRechecksPreviousTreeInsideTransaction(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
			leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
		}
	})
	oldTree := strings.Repeat("c", 40)
	treeA := strings.Repeat("d", 40)
	treeB := strings.Repeat("e", 40)
	head := l0.GitOID(strings.Repeat("f", 40))
	git := &lifecyclePortalGit{
		format: l0.GitObjectFormatSHA1, head: head, headFound: true, tree: l0.GitOID(treeA),
	}
	progress := &lifecycleProgress{progress: l1.StepProgress{
		Committed: 1, Round: 1, Head: string(head), Tree: oldTree,
	}}
	journal := &pausingReverifyJournal{
		planJournal: f.journal, paused: make(chan struct{}), release: make(chan struct{}),
	}
	handler, err := daemon.NewRunReverifyHandler(daemon.RunReverifyConfig{
		Journal: journal, Runs: fixtureRunDirectory(f), Portals: newExecutorPortals(),
		Progress: progress, Git: lifecycleGitResolver{git: git},
		Notify: func(leaf.RunID) {}, OwnerUID: planOwnerUID, Clock: planClockValue, NewID: f.newID,
		Logger: slog.New(slog.NewJSONHandler(f.logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := func(id string) daemon.ControlRequest {
		return daemon.ControlRequest{
			Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpRunReverify,
			RunID: planRunIDValue, RequestID: id, Peer: daemon.PeerIdentity{UID: planOwnerUID},
		}
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(journal.release) }) }
	defer release()
	firstDone := make(chan daemon.ControlResponse, 1)
	firstCtx := context.WithValue(t.Context(), reverifyPauseKey{}, true)
	go func() {
		firstDone <- handler.Handle(firstCtx, request("reverify-first"))
	}()
	select {
	case <-journal.paused:
	case <-t.Context().Done():
		t.Fatal("first reverify did not pause before its transaction")
	}
	git.tree = l0.GitOID(treeB)
	if resp := handler.Handle(t.Context(), request("reverify-second")); !resp.OK {
		t.Fatalf("second reverify = %+v, want OK", resp)
	}
	progress.mu.Lock()
	progress.progress.Tree = treeB
	progress.mu.Unlock()
	f.journal.mu.Lock()
	f.journal.events = append(f.journal.events, f.stateEvent(
		leaf.RunStateAwaitingIntegrationApproval, f.planDigest))
	f.journal.mu.Unlock()
	release()
	var first daemon.ControlResponse
	select {
	case first = <-firstDone:
	case <-t.Context().Done():
		t.Fatal("first reverify did not finish")
	}
	if first.OK || first.Reason != daemon.ReverifyReasonTreeInvalid {
		t.Fatalf("stale first reverify = %+v, want %s", first, daemon.ReverifyReasonTreeInvalid)
	}
	rows := f.journal.rowsOf(daemon.EventRunTreeReverified)
	if len(rows) != 1 {
		t.Fatalf("tree reverified rows = %d, want 1", len(rows))
	}
	row, err := l1.DecodeRunTreeReverifiedState(rows[0].Payload, schemas.DefaultLimits())
	if err != nil || row.RequestID != "reverify-second" || row.PreviousTreeHash != oldTree ||
		row.NewTreeHash != treeB {
		t.Fatalf("tree row = %+v, %v; want second row from old tree to tree B", row, err)
	}
}

//nolint:gocognit // The test checks every reverify refusal path end to end.
func TestLifecycleControllerManualReverifyRefusesMalformedAndUnchanged(t *testing.T) {
	newHandler := func(
		t *testing.T, git *lifecyclePortalGit, progressTree string,
	) (*daemon.RunReverifyHandler, *planFixture) {
		t.Helper()
		f := newPlanFixture(t, func(s *planFixtureSpec) {
			s.states = []leaf.RunState{
				leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
				leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
			}
		})
		progress := &lifecycleProgress{progress: l1.StepProgress{
			Committed: 1, Round: 1, Tree: progressTree,
		}}
		handler, err := daemon.NewRunReverifyHandler(daemon.RunReverifyConfig{
			Journal: f.journal, Runs: fixtureRunDirectory(f), Portals: newExecutorPortals(),
			Progress: progress, Git: lifecycleGitResolver{git: git},
			Notify: func(leaf.RunID) {}, OwnerUID: planOwnerUID, Clock: planClockValue, NewID: f.newID,
			Logger: slog.New(slog.NewJSONHandler(f.logs, nil)),
		})
		if err != nil {
			t.Fatal(err)
		}
		return handler, f
	}
	previousTree := strings.Repeat("c", 40)
	head := l0.GitOID(strings.Repeat("e", 40))
	request := func() daemon.ControlRequest {
		return daemon.ControlRequest{
			Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpRunReverify,
			RunID: planRunIDValue, RequestID: "reverify-refuse", Peer: daemon.PeerIdentity{UID: planOwnerUID},
		}
	}
	cases := map[string]struct {
		git        *lifecyclePortalGit
		progress   string
		edit       func(*daemon.ControlRequest, *lifecyclePortalGit)
		wantReason string
	}{
		"unchanged tree": {
			git: &lifecyclePortalGit{
				format: l0.GitObjectFormatSHA1, head: head, headFound: true,
				tree: l0.GitOID(previousTree),
			},
			progress: previousTree, wantReason: daemon.ReverifyReasonTreeUnchanged,
		},
		"malformed tree": {
			git: &lifecyclePortalGit{
				format: l0.GitObjectFormatSHA1, head: head, headFound: true,
				tree: l0.GitOID("not-a-tree"),
			},
			progress: previousTree, wantReason: daemon.ReverifyReasonTreeInvalid,
		},
		"missing branch": {
			git: &lifecyclePortalGit{
				format: l0.GitObjectFormatSHA1, head: head, headFound: false,
				tree: l0.GitOID(strings.Repeat("d", 40)),
			},
			progress: previousTree, wantReason: daemon.ReverifyReasonBranchMissing,
		},
		"missing previous tree": {
			git: &lifecyclePortalGit{
				format: l0.GitObjectFormatSHA1, head: head, headFound: true,
				tree: l0.GitOID(strings.Repeat("d", 40)),
			},
			progress: "", wantReason: daemon.ReverifyReasonTreeInvalid,
		},
		"foreign owner": {
			git: &lifecyclePortalGit{
				format: l0.GitObjectFormatSHA1, head: head, headFound: true,
				tree: l0.GitOID(strings.Repeat("d", 40)),
			},
			progress: previousTree, wantReason: daemon.PlanReasonUnauthorized,
			edit: func(req *daemon.ControlRequest, _ *lifecyclePortalGit) { req.Peer.UID++ },
		},
		"bad request id": {
			git: &lifecyclePortalGit{
				format: l0.GitObjectFormatSHA1, head: head, headFound: true,
				tree: l0.GitOID(strings.Repeat("d", 40)),
			},
			progress: previousTree, wantReason: daemon.PlanReasonBadRequest,
			edit: func(req *daemon.ControlRequest, _ *lifecyclePortalGit) { req.RequestID = "" },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			handler, f := newHandler(t, tc.git, tc.progress)
			rowsBefore := len(f.journal.rows)
			eventsBefore := len(f.journal.events)
			req := request()
			if tc.edit != nil {
				tc.edit(&req, tc.git)
			}
			resp := handler.Handle(t.Context(), req)
			if resp.OK || resp.Reason != tc.wantReason || resp.Reverify != nil {
				t.Fatalf("response = %+v, want reason %q", resp, tc.wantReason)
			}
			if len(f.journal.rows) != rowsBefore || len(f.journal.events) != eventsBefore {
				t.Fatal("a refused reverify changed the journal")
			}
		})
	}
	for name, tc := range map[string]struct {
		states []leaf.RunState
	}{
		"wrong state": {states: []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
			leaf.RunStateVerifying,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) { s.states = tc.states })
			handler, err := daemon.NewRunReverifyHandler(daemon.RunReverifyConfig{
				Journal: f.journal, Runs: fixtureRunDirectory(f), Portals: newExecutorPortals(),
				Progress: &lifecycleProgress{progress: l1.StepProgress{Committed: 1, Tree: previousTree}},
				Git: lifecycleGitResolver{git: &lifecyclePortalGit{
					format: l0.GitObjectFormatSHA1, head: head, headFound: true,
					tree: l0.GitOID(strings.Repeat("d", 40)),
				}},
				Notify: func(leaf.RunID) {}, OwnerUID: planOwnerUID, Clock: planClockValue, NewID: f.newID,
				Logger: slog.New(slog.NewJSONHandler(f.logs, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			resp := handler.Handle(t.Context(), request())
			if resp.OK || resp.Reason != daemon.PlanReasonStateConflict {
				t.Fatalf("response = %+v, want STATE_CONFLICT", resp)
			}
		})
	}
}
