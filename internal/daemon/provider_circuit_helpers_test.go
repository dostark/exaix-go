package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func circuitEpoch() time.Time {
	return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
}

type circuitFakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newCircuitFakeClock(now time.Time) *circuitFakeClock {
	return &circuitFakeClock{now: now}
}

func (c *circuitFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *circuitFakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

func (c *circuitFakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

type circuitToggleUsage struct {
	journal *providerTestJournal
	fail    atomic.Bool
}

func (u *circuitToggleUsage) DailyUsage(
	ctx context.Context, day string, from, to time.Time,
) (l0.DailyUsage, error) {
	if u.fail.Load() {
		return l0.DailyUsage{}, errors.New("usage unavailable")
	}
	return u.journal.DailyUsage(ctx, day, from, to)
}

type circuitHarness struct {
	t         *testing.T
	kind      l0.RouteKind
	clock     *circuitFakeClock
	usage     *circuitToggleUsage
	journal   *providerTestJournal
	logs      *logBuffer
	sender    *fakeProviderSender
	broker    daemon.ProviderBroker
	model     string
	attempts  int
	failNewID *atomic.Bool
}

func newCircuitHarness(t *testing.T, kind l0.RouteKind) *circuitHarness {
	t.Helper()
	return newCircuitHarnessWithClock(t, kind, newCircuitFakeClock(circuitEpoch()))
}

func newCircuitHarnessWithClock(
	t *testing.T, kind l0.RouteKind, clock *circuitFakeClock,
) *circuitHarness {
	t.Helper()
	journal := &providerTestJournal{}
	logs := &logBuffer{}
	sender := &fakeProviderSender{}
	usage := &circuitToggleUsage{journal: journal}
	cfg := circuitBrokerConfig(t, kind, journal, usage, sender, logs, clock)
	var failNewID atomic.Bool
	originalNewID := cfg.NewID
	cfg.NewID = func() (string, error) {
		if failNewID.Load() {
			return "", errors.New("new row id unavailable")
		}
		return originalNewID()
	}
	providerInstance, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}
	return &circuitHarness{
		t: t, kind: kind, clock: clock, usage: usage, journal: journal, logs: logs,
		sender: sender, broker: providerInstance, model: cfg.RoutePlan.Chain[0].Model,
		failNewID: &failNewID,
	}
}

func circuitBrokerConfig(
	t *testing.T, kind l0.RouteKind, journal *providerTestJournal, usage *circuitToggleUsage,
	sender *fakeProviderSender, logs *logBuffer, clock *circuitFakeClock,
) daemon.ProviderConfig {
	t.Helper()
	cfg := decodeCircuitRouteConfig(t, kind)
	base := validProviderConfig(journal, sender, logs)
	base.Config = cfg
	base.Usage = usage.DailyUsage
	base.Clock = clock.Now
	base.Wait = (&recordedWait{}).wait
	env := l0.NewSelectionEnv(func(string) (string, bool) { return "", false })
	plan, err := l0.ResolveProviderRoutePlan(cfg, env)
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	base.RoutePlan = plan
	base.Selection = l0.PrimarySelection(plan, cfg.AI, env)
	return base
}

func decodeCircuitRouteConfig(t *testing.T, kind l0.RouteKind) schemas.Config {
	t.Helper()
	raw := circuitOpenRouterConfig()
	if kind == l0.RouteKindCompatibleChat {
		raw = circuitDeepSeekConfig()
	}
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

func circuitOpenRouterConfig() string {
	return `[system]
root = "."
allow_net = ["openrouter.ai"]

[ai]
provider = "openrouter"
model = "openai/gpt-4o-mini"
max_tokens = 50000

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[ai_retry]
max_attempts = 1
retry_after_max_ms = 3000

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
`
}

func circuitDeepSeekConfig() string {
	return `[system]
root = "."
allow_net = ["api.deepseek.com"]

[ai]
provider = "openai-chat"
model = "deepseek-flash"
max_tokens = 50000

[ai.compatible]
profile = "deepseek"

[ai_retry]
max_attempts = 1
retry_after_max_ms = 3000

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "internal"
`
}

func (h *circuitHarness) nextCall() daemon.AdmittedCompletion {
	h.attempts++
	return daemon.AdmittedCompletion{
		AttemptID: fmt.Sprintf("circuit-attempt-%d", h.attempts),
		TraceID:   fmt.Sprintf("circuit-trace-%d", h.attempts),
		Mode:      attempt.WorkerModeSandboxed,
		Prompt:    "summarize fixture",
	}
}

func (h *circuitHarness) call() error {
	h.t.Helper()
	_, err := h.broker.Complete(h.t.Context(), h.nextCall())
	return err
}

func awaitCircuitSignal(t *testing.T, what string, signal <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatalf("%s timed out", what)
	}
}

func awaitCircuitProbe(t *testing.T, done <-chan error) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		t.Fatal("probe call did not finish")
		return nil
	}
}

func circuitSuccessResult(model string) daemon.ProviderHTTPResult {
	return daemon.ProviderHTTPResult{
		StatusCode: providerTestStatusOK, Stage: daemon.ProviderSendStagePostWrite,
		Result: l0.CompatibleChatResult{
			Model: model, Content: "verified completion", FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18},
		},
	}
}

func (h *circuitHarness) sendResult(result daemon.ProviderHTTPResult) error {
	h.sender.onSend = func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		return result, nil
	}
	return h.call()
}

func (h *circuitHarness) sendError(err error) error {
	h.sender.onSend = func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{}, err
	}
	return h.call()
}

func (h *circuitHarness) sendPreDialFailure() error {
	return h.sendError(&daemon.ProviderSendError{
		Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
	})
}

func (h *circuitHarness) sendStatus(status int, body []byte, retryAfter time.Duration) error {
	return h.sendResult(daemon.ProviderHTTPResult{
		StatusCode: status, RawErrorBody: body, RetryAfter: retryAfter,
		Stage: daemon.ProviderSendStagePostWrite,
	})
}

func (h *circuitHarness) sendSuccess() error {
	return h.sendResult(circuitSuccessResult(h.model))
}

func (h *circuitHarness) openWithPreDial(t *testing.T) {
	t.Helper()
	for i := range l0.CircuitDefaultFailureThreshold {
		err := h.sendPreDialFailure()
		assertProviderReason(t, err, leaf.ProviderErrorReason)
		if i < l0.CircuitDefaultFailureThreshold-1 && len(h.circuitRows(t)) != 0 {
			t.Fatalf("circuit rows after %d failures = %+v, want none", i+1, h.circuitRows(t))
		}
	}
	h.assertCircuitRowCount(t, daemon.EventProviderCircuitOpened, 1)
}

func (h *circuitHarness) circuitRows(t *testing.T) []circuitRow {
	t.Helper()
	return h.journal.circuitRows(t)
}

func (h *circuitHarness) assertCircuitRowCount(t *testing.T, event string, want int) {
	t.Helper()
	if got := countAction(h.journal.actions(), event); got != want {
		t.Fatalf("%s rows = %d, want %d; actions = %v", event, got, want, h.journal.actions())
	}
}

func (h *circuitHarness) assertNoCircuitRows(t *testing.T) {
	t.Helper()
	if rows := h.circuitRows(t); len(rows) != 0 {
		t.Fatalf("circuit rows = %+v, want none", rows)
	}
}

func (h *circuitHarness) deniedReasons(t *testing.T) []leaf.ProviderReason {
	t.Helper()
	return h.journal.deniedReasons(t)
}

func (h *circuitHarness) allowedCount() int {
	return countAction(h.journal.actions(), daemon.EventEgressAllowed)
}

type circuitRow struct {
	AttemptID     string              `json:"attempt_id"`
	TraceID       string              `json:"trace_id"`
	DestinationID string              `json:"destination_id"`
	ProviderID    string              `json:"provider_id"`
	Model         string              `json:"model"`
	FromState     leaf.CircuitState   `json:"from_state"`
	ToState       leaf.CircuitState   `json:"to_state"`
	Cause         leaf.ProviderReason `json:"cause"`
	FailureCount  int                 `json:"failure_count"`
	OpenUntil     time.Time           `json:"open_until"`
	RetryAfterMs  int64               `json:"retry_after_ms"`
}

func (j *providerTestJournal) circuitRows(t *testing.T) []circuitRow {
	t.Helper()
	j.mu.Lock()
	records := append([]l1.JournalActivity(nil), j.records...)
	j.mu.Unlock()
	var rows []circuitRow
	for _, rec := range records {
		if rec.ActionType != daemon.EventProviderCircuitOpened &&
			rec.ActionType != daemon.EventProviderCircuitHalfOpened &&
			rec.ActionType != daemon.EventProviderCircuitClosed &&
			rec.ActionType != daemon.EventProviderCircuitCooldown {
			continue
		}
		var row circuitRow
		if err := json.Unmarshal([]byte(rec.Payload), &row); err != nil {
			t.Fatalf("decode %s payload: %v", rec.ActionType, err)
		}
		rows = append(rows, row)
	}
	return rows
}

func (j *providerTestJournal) deniedReasons(t *testing.T) []leaf.ProviderReason {
	t.Helper()
	j.mu.Lock()
	records := append([]l1.JournalActivity(nil), j.records...)
	j.mu.Unlock()
	var reasons []leaf.ProviderReason
	for _, rec := range records {
		if rec.ActionType != daemon.EventEgressDenied {
			continue
		}
		var payload struct {
			Reason leaf.ProviderReason `json:"reason"`
		}
		if err := json.Unmarshal([]byte(rec.Payload), &payload); err != nil {
			t.Fatalf("decode denied payload: %v", err)
		}
		reasons = append(reasons, payload.Reason)
	}
	return reasons
}

func (h *circuitHarness) circuitRow(t *testing.T, event string) circuitRow {
	t.Helper()
	h.journal.mu.Lock()
	records := append([]l1.JournalActivity(nil), h.journal.records...)
	h.journal.mu.Unlock()
	var found []circuitRow
	for _, rec := range records {
		if rec.ActionType != event {
			continue
		}
		var row circuitRow
		if err := json.Unmarshal([]byte(rec.Payload), &row); err != nil {
			t.Fatalf("decode %s payload: %v", event, err)
		}
		found = append(found, row)
	}
	if len(found) != 1 {
		t.Fatalf("%s rows = %d, want 1; actions = %v", event, len(found), h.journal.actions())
	}
	return found[0]
}

func assertCircuitRow(
	t *testing.T, row circuitRow, from, to leaf.CircuitState, cause leaf.ProviderReason,
	failureCount int, openUntil time.Time,
) {
	t.Helper()
	if row.FromState != from || row.ToState != to || row.Cause != cause ||
		row.FailureCount != failureCount {
		t.Fatalf("circuit row = %+v, want from=%s to=%s cause=%q count=%d",
			row, from, to, cause, failureCount)
	}
	if openUntil.IsZero() {
		if !row.OpenUntil.IsZero() {
			t.Fatalf("circuit row open_until = %v, want zero", row.OpenUntil)
		}
	} else if !row.OpenUntil.Equal(openUntil) {
		t.Fatalf("circuit row open_until = %v, want %v", row.OpenUntil, openUntil)
	}
	if row.AttemptID == "" || row.TraceID == "" || row.DestinationID == "" ||
		row.ProviderID == "" || row.Model == "" {
		t.Fatalf("circuit row identity missing: %+v", row)
	}
}
