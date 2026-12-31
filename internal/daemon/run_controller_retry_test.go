package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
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

// planningTraceID is the UUID trace of the requests in the daemon planning tests.
const planningTraceID = "11111111-1111-4111-8111-111111111111"

const retryRequest = "---\ntrace_id: " + planningTraceID + "\nagent_role: coder\n---\n\nDo it.\n"

const validPlanBody = `{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}`

const validPlanReply = `{"envelope":{"schema_version":1,"outcome":"code_delivery","summary":"Do it.",` +
	`"criteria":[],"subtasks":[{"id":"s1","tier":"workhorse","owned_globs":[],"goal":"One"}]},` +
	`"plan":` + validPlanBody + `}`

type queuedPlanAttempts struct {
	mu      sync.Mutex
	replies []daemon.PlanAttemptResult
	calls   int
	prompts []string
}

func (q *queuedPlanAttempts) RunPlanAttempt(
	_ context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls++
	q.prompts = append(q.prompts, spec.Prompt)
	if len(q.replies) == 0 {
		return daemon.PlanAttemptResult{Category: daemon.AttemptCategoryFailed, Reason: "attempt_failed"}, nil
	}
	result := q.replies[0]
	q.replies = q.replies[1:]
	return result, nil
}

func (q *queuedPlanAttempts) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.calls
}

func completedReply(reply string) daemon.PlanAttemptResult {
	return daemon.PlanAttemptResult{Category: daemon.AttemptCategoryCompleted, Reply: []byte(reply)}
}

func retryAdmitted(t *testing.T) daemon.AdmittedIngress {
	t.Helper()
	return retryAdmittedFrom(t, retryRequest)
}

func retryAdmittedFrom(t *testing.T, raw string) daemon.AdmittedIngress {
	t.Helper()
	parsed, err := l0.ParseRequestFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(raw))
	admitted, err := l0.BuildAdmittedRun(parsed, l0.LocalIngressFacts{
		TenantID: "solo-local", PrincipalID: "user-1", AdapterID: "workspace-request-watcher",
		Filename: "request-12345678.md", FileSHA256: leaf.Digest(hex.EncodeToString(sum[:])),
		Model: "mock/model", Blueprint: "coder", WorkflowVer: "1.0.0",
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

type retryHarness struct {
	journal  *admissionJournal
	views    *viewSpy
	attempts *queuedPlanAttempts
	store    *memoryRunStore
	cont     *daemon.PlanContinuation
}

func newRetryHarness(
	t *testing.T, replies ...daemon.PlanAttemptResult,
) retryHarness {
	t.Helper()
	return newRetryHarnessWith(t, nil, replies...)
}

func newRetryHarnessWith(
	t *testing.T, configure func(*daemon.PlanContinuationConfig), replies ...daemon.PlanAttemptResult,
) retryHarness {
	t.Helper()
	journal := newRecordingAdmissionJournal()
	seeded := retryAdmittedFrom(t, retryRequest)
	journal.events = []l1.FactoryJournalEntry{{
		Event: schemas.FactoryEvent{
			Type: schemas.FactoryEventRunStateChanged, RecordID: planningTraceID,
			ContentDigest: daemon.PlanReplyDigest(seeded.RunJSON),
			RunState:      schemas.Set(leaf.RunStatePlanning),
		},
	}}
	admissionPayload, err := json.Marshal(map[string]any{
		"ingress_key": seeded.IngressKey, "run_id": string(seeded.RunID),
		"request_id": string(seeded.RequestID), "file_sha256": string(seeded.RequestSHA256),
	})
	if err != nil {
		t.Fatal(err)
	}
	target := "request-12345678.md"
	journal.inputs = append(journal.inputs, l1.JournalInput{
		ID: "retry-ingress-admission", TraceID: string(seeded.RunID), Actor: "system",
		ActionType: daemon.EventFactoryIngressAdmitted, Target: &target, Payload: admissionPayload,
		Timestamp: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
	})
	views := &viewSpy{seen: make(chan struct{}), journal: journal}
	attempts := &queuedPlanAttempts{replies: replies}
	store := &memoryRunStore{files: map[string][]byte{}}
	nextID := 0
	newID := func() (string, error) { nextID++; return "row-" + string(rune('0'+nextID)), nil }
	cfg := daemon.PlanContinuationConfig{
		Journal: journal, Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), store)
		},
		Blueprints: fakeBlueprintSource{role: "coder", content: "You are a planner."},
		Skills:     &fakeSkills{}, Attempts: attempts.RunPlanAttempt,
		Tokens: (fakeTokens{}).RunTokenSummary, Views: views.WritePlanView,
		Image: "registry.example/planner@sha256:" +
			"1111111111111111111111111111111111111111111111111111111111111111",
		Model: "mock/model", PolicyRevision: "gen-1", NewID: newID,
		Clock:     func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) },
		Logger:    slog.New(slog.DiscardHandler),
		Revisions: admissionRevisionReader{journal: journal},
	}
	if configure != nil {
		configure(&cfg)
	}
	cont, err := daemon.NewPlanContinuation(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return retryHarness{journal: journal, views: views, attempts: attempts, store: store, cont: cont}
}

func TestRunControllerRetriesInvalidPlanUpToLimit(t *testing.T) {
	t.Run("second reply is valid", assertRetrySucceeds)
	t.Run("three invalid replies fail", assertRetryExhausts)
}

func assertRetrySucceeds(t *testing.T) {
	h := newRetryHarness(t, completedReply("not a plan"), completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
		t.Fatal(err)
	}
	if h.attempts.count() != 2 {
		t.Fatalf("attempts = %d, want 2", h.attempts.count())
	}
	if countAction(h.journal.actions(), daemon.EventPlanValidationRetry) != 1 {
		t.Fatalf("retry rows = %v", h.journal.actions())
	}
	select {
	case <-h.views.seen:
	default:
		t.Fatal("a valid retry did not write the plan view")
	}
	if got := lastRunState(t, h.journal); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("state = %q", got)
	}
}

func assertRetryExhausts(t *testing.T) {
	oversized := strings.Repeat("x", leaf.MaxPlanningPromptBytes)
	h := newRetryHarness(t,
		completedReply("not a plan"), completedReply(oversized), completedReply("bad again"))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
		t.Fatal(err)
	}
	if h.attempts.count() != 3 {
		t.Fatalf("attempts = %d, want 3", h.attempts.count())
	}
	for index, prompt := range h.attempts.prompts {
		if len(prompt) > leaf.MaxPlanningPromptBytes {
			t.Fatalf("prompt %d has %d bytes, above the planner bound", index, len(prompt))
		}
	}
	actions := h.journal.actions()
	if got := countAction(actions, daemon.EventPlanValidationRetry); got != 2 {
		t.Fatalf("retry rows = %d, want 2 for two resubmissions", got)
	}
	for _, want := range []string{daemon.EventPlanValidationFailed, daemon.EventRequestFailed} {
		if countAction(actions, want) != 1 {
			t.Fatalf("missing %s in %v", want, actions)
		}
	}
	if got := lastRunState(t, h.journal); got != leaf.RunStateFailed {
		t.Fatalf("state = %q, want failed", got)
	}
	select {
	case <-h.views.seen:
		t.Fatal("an exhausted retry loop wrote a plan view")
	default:
	}
}

//nolint:gocognit // The test checks both legacy rejection and the raw Surface A success path.
func TestRunControllerRequiresSurfaceAPlanReply(t *testing.T) {
	legacy := `<thought>Reasoning.</thought><content>` + validPlanBody + `</content>`
	t.Run("legacy wrapper fails validation", func(t *testing.T) {
		h := newRetryHarness(t, completedReply(legacy), completedReply(legacy), completedReply(legacy))
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
			t.Fatal(err)
		}
		if got := lastRunState(t, h.journal); got != leaf.RunStateFailed {
			t.Fatalf("state = %q, want failed", got)
		}
		if countAction(h.journal.actions(), daemon.EventPlanValidationFailed) != 1 {
			t.Fatalf("actions = %v, want plan_validation_failed", h.journal.actions())
		}
		if len(h.attempts.prompts) != 3 {
			t.Fatalf("attempts = %d, want 3", len(h.attempts.prompts))
		}
		if !strings.Contains(h.attempts.prompts[0], `"envelope"`) ||
			strings.Contains(h.attempts.prompts[0], "<content>") {
			t.Errorf("first prompt does not ask for the Surface A envelope")
		}
		for index := 1; index < len(h.attempts.prompts); index++ {
			if !strings.Contains(h.attempts.prompts[index], `"envelope"`) ||
				!strings.Contains(h.attempts.prompts[index], `"plan"`) {
				t.Errorf("retry prompt %d does not require the Surface A envelope and plan members", index)
			}
		}
	})
	t.Run("raw Surface A reply reaches awaiting plan approval", func(t *testing.T) {
		h := newRetryHarness(t, completedReply(validPlanReply))
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
			t.Fatal(err)
		}
		if got := lastRunState(t, h.journal); got != leaf.RunStateAwaitingPlanApproval {
			t.Fatalf("state = %q, want awaiting_plan_approval", got)
		}
		select {
		case <-h.views.seen:
		default:
			t.Fatal("a Surface A plan reply did not write the plan view")
		}
	})
}

func TestRunControllerParksOnBudgetAndPolicyRefusal(t *testing.T) {
	for name, reason := range map[string]string{
		"budget":              leaf.CostBudgetReasonExceeded,
		"destination":         string(leaf.ProviderDestinationUnregistered),
		"classification":      string(leaf.ProviderClassificationDenied),
		"pricing unavailable": leaf.CostBudgetReasonPricingUnavailable,
	} {
		t.Run(name, func(t *testing.T) {
			h := newRetryHarness(t, daemon.PlanAttemptResult{
				Category: daemon.AttemptCategoryFailed, Reason: reason,
			})
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
				t.Fatal(err)
			}
			event := lastRunEvent(t, h.journal)
			if event.RunState.Value != leaf.RunStateParked || !event.EscalationID.IsSet() ||
				!event.EscalationDigest.IsSet() {
				t.Fatalf("park event = %+v", event)
			}
			assertEscalationMatches(t, h, event)
			if expectsSecurity(reason) && countAction(h.journal.actions(), l1.JournalActionSecurityEvaluated) != 1 {
				t.Fatalf("security rows = %v", h.journal.actions())
			}
			select {
			case <-h.views.seen:
				t.Fatal("a parked run wrote a plan view")
			default:
			}
		})
	}
}

func expectsSecurity(reason string) bool {
	return reason == string(leaf.ProviderDestinationUnregistered) ||
		reason == string(leaf.ProviderClassificationDenied)
}

func TestRunControllerStateTriggerMatrix(t *testing.T) {
	t.Run("missing blueprint", func(t *testing.T) {
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			cfg.Blueprints = fakeBlueprintSource{role: "other", content: "x"}
		}, completedReply(validPlanReply))
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
			t.Fatal(err)
		}
		if got := lastRunState(t, h.journal); got != leaf.RunStateFailed {
			t.Fatalf("state = %q, want failed", got)
		}
	})
	cases := map[string]struct {
		prepare func(*retryHarness)
		ctx     func() (context.Context, context.CancelFunc)
		state   leaf.RunState
	}{
		"unqualified image": {
			prepare: func(h *retryHarness) {
				h.attempts.replies = []daemon.PlanAttemptResult{{
					Category: daemon.AttemptCategoryRefused, Reason: daemon.AttemptReasonBackendUnqualified,
				}}
			},
			state: leaf.RunStateFailed,
		},
		"quarantine": {
			prepare: func(h *retryHarness) {
				h.attempts.replies = []daemon.PlanAttemptResult{{
					Category: daemon.AttemptCategoryQuarantined, Reason: daemon.AttemptReasonStagingViolation,
				}}
			},
			state: leaf.RunStateFailed,
		},
		"journal failure before attempt": {
			prepare: func(h *retryHarness) { h.journal.fail = errors.New("journal down") },
			state:   leaf.RunStatePlanning,
		},
		"daemon stop mid-attempt": {
			prepare: func(h *retryHarness) {
				h.attempts.replies = []daemon.PlanAttemptResult{{
					Category: daemon.AttemptCategoryCancelled,
				}}
			},
			ctx:   canceledContext,
			state: leaf.RunStatePlanning,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newRetryHarness(t, completedReply(validPlanReply))
			tc.prepare(&h)
			ctx := t.Context()
			if tc.ctx != nil {
				var cancel context.CancelFunc
				ctx, cancel = tc.ctx()
				defer cancel()
			}
			_ = h.cont.ContinueAdmitted(ctx, retryAdmitted(t))
			if got := lastRunState(t, h.journal); got != tc.state {
				t.Fatalf("state = %q, want %q", got, tc.state)
			}
		})
	}
}

func canceledContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx, cancel
}

func countAction(actions []string, want string) int {
	count := 0
	for _, action := range actions {
		if action == want {
			count++
		}
	}
	return count
}

func lastRunEvent(t *testing.T, journal *admissionJournal) schemas.FactoryEvent {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	if len(journal.events) == 0 {
		t.Fatal("no factory events")
	}
	return journal.events[len(journal.events)-1].Event
}

func lastRunState(t *testing.T, journal *admissionJournal) leaf.RunState {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	state := leaf.RunStateQueued
	for _, entry := range journal.events {
		if entry.Event.RunState.IsSet() {
			state = entry.Event.RunState.Value
		}
	}
	return state
}

func assertEscalationMatches(t *testing.T, h retryHarness, event schemas.FactoryEvent) {
	t.Helper()
	run, err := l1.NewRunDirectory(planningTraceID, h.store)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotEscalation, string(event.EscalationID.Value))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := run.ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatalf("escalation slot: %v", err)
	}
	if daemon.PlanReplyDigest(stored) != event.EscalationDigest.Value {
		t.Fatalf("escalation digest = %q, event = %q",
			daemon.PlanReplyDigest(stored), event.EscalationDigest.Value)
	}
	if _, err := schemas.DecodeEscalation(stored, schemas.DefaultLimits()); err != nil {
		t.Fatalf("escalation does not decode: %v", err)
	}
}

func TestIngressGuardsAreIndependentlyObservable(t *testing.T) {
	// Admission commits the ingress row and the queued-to-planning transition in one transaction.
	// This test keeps the two predicates independent on purpose; production duplicates are redundant.
	firstJournal := newRecordingAdmissionJournal()
	firstSpy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 1)}
	first := newRunController(t, firstJournal, firstSpy, 4)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first.Start(ctx)
	if err := first.HandleDetected(ctx, "request-12345678.md"); err != nil {
		t.Fatal(err)
	}
	var admitted daemon.AdmittedIngress
	select {
	case admitted = <-firstSpy.admitted:
	case <-ctx.Done():
		t.Fatal("first admission did not complete")
	}

	t.Run("admission row only", func(t *testing.T) {
		journal := newRecordingAdmissionJournal()
		journal.admitted[admitted.IngressKey] = true
		spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 1)}
		controller := newRunController(t, journal, spy, 1)
		controller.Start(ctx)
		if err := controller.HandleDetected(ctx, "request-12345678.md"); err != nil {
			t.Fatal(err)
		}
		assertSkippedWithoutContinuation(ctx, t, journal, spy)
	})
	t.Run("occupied run transition only", func(t *testing.T) {
		journal := newRecordingAdmissionJournal()
		journal.events = []l1.FactoryJournalEntry{{
			Event: schemas.FactoryEvent{RecordID: string(admitted.RunID)},
		}}
		spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 1)}
		controller := newRunController(t, journal, spy, 1)
		controller.Start(ctx)
		if err := controller.HandleDetected(ctx, "request-12345678.md"); err != nil {
			t.Fatal(err)
		}
		assertSkippedWithoutContinuation(ctx, t, journal, spy)
	})
}

func assertSkippedWithoutContinuation(
	ctx context.Context, t *testing.T, journal *admissionJournal, spy *continuationSpy,
) {
	t.Helper()
	select {
	case <-journal.skipped:
	case <-spy.admitted:
		t.Fatal("a duplicate launched a continuation")
	case <-ctx.Done():
		t.Fatal("duplicate admission was not skipped")
	}
	select {
	case <-spy.admitted:
		t.Fatal("a duplicate launched a continuation")
	default:
	}
}

// TestRetryPromptFitsTokenBudget keeps a validation retry within the resolved cost target when the rejected reply
// alone is far larger than the budget.
func TestRetryPromptFitsTokenBudget(t *testing.T) {
	target := int64(6000)
	rejected := strings.Repeat("not a plan ", 200*1024/len("not a plan "))
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.BudgetPolicy = l0.PromptBudgetPolicy{Cloud: true, Local: true, CostTargetTokens: &target}
	}, completedReply(rejected), completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
		t.Fatal(err)
	}
	if h.attempts.count() != 2 {
		t.Fatalf("attempts = %d, want 2", h.attempts.count())
	}
	for index, prompt := range h.attempts.prompts {
		if tokens := int64(l0.EstimateTokens(prompt)); tokens > target || len(prompt) > leaf.MaxPlanningPromptBytes {
			t.Fatalf("prompt %d has %d tokens and %d bytes for a %d-token target", index, tokens, len(prompt), target)
		}
	}
	if !strings.Contains(h.attempts.prompts[1], l0.PlanFeedbackTruncatedMarker) {
		t.Fatal("the retry prompt did not cut the rejected reply")
	}
}
