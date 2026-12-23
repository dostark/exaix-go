package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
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

const providerTestStatusTooManyRequests = 429

type recordedWait struct {
	mu     sync.Mutex
	delays []time.Duration
	onWait func(ctx context.Context, call int, delay time.Duration) error
}

func (w *recordedWait) wait(ctx context.Context, delay time.Duration) error {
	w.mu.Lock()
	w.delays = append(w.delays, delay)
	call := len(w.delays)
	fn := w.onWait
	w.mu.Unlock()
	if fn != nil {
		return fn(ctx, call, delay)
	}
	return ctx.Err()
}

func (w *recordedWait) list() []time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.delays)
}

func allowedOrdinals(t *testing.T, journal *providerTestJournal) []int {
	t.Helper()
	journal.mu.Lock()
	records := slices.Clone(journal.records)
	journal.mu.Unlock()
	var out []int
	for _, rec := range records {
		if rec.ActionType != daemon.EventEgressAllowed {
			continue
		}
		var payload struct {
			Ordinal int `json:"ordinal"`
		}
		if err := json.Unmarshal([]byte(rec.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, payload.Ordinal)
	}
	return out
}

func successHTTPResult() daemon.ProviderHTTPResult {
	cache := int64(2)
	return daemon.ProviderHTTPResult{
		StatusCode: providerTestStatusOK,
		Stage:      daemon.ProviderSendStagePostWrite,
		Result: l0.CompatibleChatResult{
			Model:        "compat-fixture-v1",
			Content:      "verified completion",
			FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{
				PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18, CacheReadTokens: &cache,
			},
		},
	}
}

func testProviderRetries429ThenSucceeds(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	logs := &logBuffer{}
	waits := &recordedWait{}
	var seenOrdinals []int
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			seenOrdinals = append(seenOrdinals, permit.Ordinal())
			if got := allowedOrdinals(t, journal); !slices.Equal(got, seenOrdinals) {
				t.Errorf("committed ordinals before Send = %v, want %v", got, seenOrdinals)
			}
			switch permit.Ordinal() {
			case 1:
				return daemon.ProviderHTTPResult{
					StatusCode: providerTestStatusTooManyRequests,
					RetryAfter: 10 * time.Second,
					Stage:      daemon.ProviderSendStagePostWrite,
				}, nil
			case 2:
				return daemon.ProviderHTTPResult{
					StatusCode: providerTestStatusTooManyRequests,
					Stage:      daemon.ProviderSendStagePostWrite,
				}, nil
			default:
				return successHTTPResult(), nil
			}
		},
	}
	cfg := validProviderConfig(journal, sender, logs)
	cfg.Wait = waits.wait
	cfg.Jitter = func() float64 { return 0.5 }
	cfg.Config.AIRetry = schemas.AIRetryConfig{
		MaxAttempts: 2, BackoffBaseMs: 500, TimeoutPerRequestMs: 5000, RetryAfterMaxMs: 3000,
		Providers: map[string]schemas.AIRetryProviderOverride{
			string(leaf.ProviderOpenAIChat): {MaxAttempts: 3, BackoffBaseMs: 1000},
		},
	}
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pb.Complete(context.Background(), sampleAdmittedCall())
	if err != nil || got.Content != "verified completion" {
		t.Fatalf("Complete = %+v, %v", got, err)
	}
	assertBoundedRetrySuccess(t, journal, waits, logs.String())
}

func assertBoundedRetrySuccess(
	t *testing.T, journal *providerTestJournal, waits *recordedWait, logText string,
) {
	t.Helper()
	wantDelays := []time.Duration{3000 * time.Millisecond, 2200 * time.Millisecond}
	if !slices.Equal(waits.list(), wantDelays) {
		t.Fatalf("retry delays = %v, want %v", waits.list(), wantDelays)
	}
	wantActions := []string{
		daemon.EventEgressAllowed, l0.CompatibleCallStarted,
		daemon.EventEgressAllowed, daemon.EventEgressAllowed,
		l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded,
	}
	if !slices.Equal(journal.actions(), wantActions) {
		t.Fatalf("actions = %v, want %v", journal.actions(), wantActions)
	}
	if !slices.Equal(allowedOrdinals(t, journal), []int{1, 2, 3}) {
		t.Fatalf("allowed ordinals = %v, want [1 2 3]", allowedOrdinals(t, journal))
	}
	if !strings.Contains(logText, `"msg":"provider.retry"`) ||
		!strings.Contains(logText, `"delay_ms":3000`) ||
		!strings.Contains(logText, `"trace_id":"trace-1"`) {
		t.Fatalf("missing correlated provider.retry log in %s", logText)
	}
}

func testProviderRetriesPreSendDial(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	waits := &recordedWait{}
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			if permit.Ordinal() == 1 {
				return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
					Reason: leaf.ProviderErrorReason,
					Stage:  daemon.ProviderSendStageDial,
				}
			}
			return successHTTPResult(), nil
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Wait = waits.wait
	cfg.Jitter = func() float64 { return 0 }
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pb.Complete(context.Background(), sampleAdmittedCall())
	if err != nil || got.Content != "verified completion" || sender.count() != 2 {
		t.Fatalf("pre-send dial retry = %+v, %v, count=%d", got, err, sender.count())
	}
	if !slices.Equal(allowedOrdinals(t, journal), []int{1, 2}) {
		t.Fatalf("ordinals = %v, want [1 2]", allowedOrdinals(t, journal))
	}
}

func testProviderSustainedRejectionCapsAttempts(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	waits := &recordedWait{}
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{
				StatusCode: providerTestStatusTooManyRequests,
				Stage:      daemon.ProviderSendStagePostWrite,
			}, nil
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Wait = waits.wait
	cfg.Jitter = func() float64 { return 0 }
	cfg.Config.AIRetry.MaxAttempts = 3
	cfg.Config.AIRetry.BackoffBaseMs = 200
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pb.Complete(context.Background(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderErrorReason)
	if sender.count() != 3 || len(waits.list()) != 2 {
		t.Fatalf("sends = %d, waits = %d, want 3 and 2", sender.count(), len(waits.list()))
	}
	want := []string{
		daemon.EventEgressAllowed, l0.CompatibleCallStarted,
		daemon.EventEgressAllowed, daemon.EventEgressAllowed,
		daemon.EventProviderCircuitCooldown, l0.CompatibleCallFailed,
	}
	if !slices.Equal(journal.actions(), want) {
		t.Fatalf("sustained 429 actions = %v, want %v", journal.actions(), want)
	}
}

func testProviderOneAttemptAndTightDeadline(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	waits := &recordedWait{}
	outerCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	outerDeadline, _ := outerCtx.Deadline()
	var innerDeadline time.Time
	sender := &fakeProviderSender{
		onSend: func(ctx context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			innerDeadline, _ = ctx.Deadline()
			return daemon.ProviderHTTPResult{
				StatusCode: providerTestStatusTooManyRequests,
				Stage:      daemon.ProviderSendStagePostWrite,
			}, nil
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Wait = waits.wait
	cfg.Config.AIRetry.MaxAttempts = 1
	cfg.Config.AIRetry.TimeoutPerRequestMs = 5000
	cfg.Config.AITimeout.DefaultMs = 4000
	cfg.Config.AI.TimeoutMs = schemas.Set(1200.9)
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pb.Complete(outerCtx, sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderErrorReason)
	if sender.count() != 1 || len(waits.list()) != 0 {
		t.Fatalf("one-attempt sends=%d waits=%d", sender.count(), len(waits.list()))
	}
	if innerDeadline.IsZero() || outerDeadline.Sub(innerDeadline) < 8*time.Second {
		t.Fatalf("inner deadline %v was not tightened below outer %v", innerDeadline, outerDeadline)
	}
}

func runLaterPermitWithholdCases(t *testing.T) {
	t.Helper()
	cases := []struct {
		name           string
		intercept      func(call int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error)
		wantTerminalOK bool
	}{
		{
			name: "second permit append error",
			intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
				if call >= 2 {
					return l1.JournalAck{}, errJournalDown
				}
				return ack, nil
			},
		},
		{
			name: "second permit malformed row count",
			intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
				if call == 2 {
					ack.Rows = 2
				}
				return ack, nil
			},
			wantTerminalOK: true,
		},
		{
			name: "second permit malformed head digest",
			intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
				if call == 2 {
					ack.HeadHash = "bad-digest"
				}
				return ack, nil
			},
			wantTerminalOK: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertLaterPermitWithheld(t, tc.intercept, tc.wantTerminalOK)
		})
	}
}

func assertLaterPermitWithheld(
	t *testing.T,
	intercept func(call int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error),
	wantTerminalOK bool,
) {
	t.Helper()
	journal := &providerTestJournal{intercept: intercept}
	logs := &logBuffer{}
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{
				StatusCode: providerTestStatusTooManyRequests,
				Stage:      daemon.ProviderSendStagePostWrite,
			}, nil
		},
	}
	cfg := validProviderConfig(journal, sender, logs)
	cfg.Wait = (&recordedWait{}).wait
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pb.Complete(context.Background(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	if got != (attempt.ProviderCompletion{}) || sender.count() != 1 {
		t.Fatalf("got %+v, sender calls %d, want 1", got, sender.count())
	}
	if !strings.Contains(logs.String(), `"msg":"broker.audit.degraded"`) {
		t.Fatalf("missing degraded audit log in %s", logs.String())
	}
	if wantTerminalOK && !slices.Contains(journal.actions(), l0.CompatibleCallFailed) {
		t.Fatalf("expected terminal llm.call.failed in %v", journal.actions())
	}
}

func runProviderStateTriggerMatrix(t *testing.T) {
	t.Helper()
	t.Run("cancel during backoff stops before second permit", testMatrixCancelDuringBackoff)
	t.Run("acknowledged second permit followed by cancel withholds send", testMatrixPostSecondPermitCancel)
	t.Run("peer disconnect during post-write send records outcome_unknown", testMatrixPostWriteCancelUnknown)
	t.Run("wait subsystem failure records terminal failure", testMatrixWaitErrorStops)
}

func testMatrixCancelDuringBackoff(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	journal := &providerTestJournal{}
	waits := &recordedWait{
		onWait: func(ctx context.Context, _ int, _ time.Duration) error {
			cancel()
			return ctx.Err()
		},
	}
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{
				StatusCode: providerTestStatusTooManyRequests,
				Stage:      daemon.ProviderSendStagePostWrite,
			}, nil
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Wait = waits.wait
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pb.Complete(ctx, sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderCancelled)
	want := []string{daemon.EventEgressAllowed, l0.CompatibleCallStarted, l0.CompatibleCallFailed}
	if sender.count() != 1 || !slices.Equal(journal.actions(), want) {
		t.Fatalf("backoff cancel sends=%d actions=%v", sender.count(), journal.actions())
	}
}

func testMatrixPostSecondPermitCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	journal := &providerTestJournal{
		afterCommit: func(call int, _ l1.JournalAck) {
			if call == 2 {
				cancel()
			}
		},
	}
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{
				StatusCode: providerTestStatusTooManyRequests,
				Stage:      daemon.ProviderSendStagePostWrite,
			}, nil
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Wait = (&recordedWait{}).wait
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pb.Complete(ctx, sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderCancelled)
	want := []string{
		daemon.EventEgressAllowed, l0.CompatibleCallStarted,
		daemon.EventEgressAllowed, l0.CompatibleCallFailed,
	}
	if sender.count() != 1 || !slices.Equal(journal.actions(), want) {
		t.Fatalf("post-second-permit cancel sends=%d actions=%v", sender.count(), journal.actions())
	}
}

func testMatrixPostWriteCancelUnknown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	journal := &providerTestJournal{}
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			cancel()
			return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
				Reason:            leaf.ProviderOutcomeUnknown,
				Stage:             daemon.ProviderSendStagePostWrite,
				WriteMayHaveBegun: true,
			}
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Wait = (&recordedWait{}).wait
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pb.Complete(ctx, sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderOutcomeUnknown)
	want := []string{daemon.EventEgressAllowed, l0.CompatibleCallStarted, l0.CompatibleCallFailed}
	if sender.count() != 1 || !slices.Equal(journal.actions(), want) {
		t.Fatalf("post-write cancel sends=%d actions=%v", sender.count(), journal.actions())
	}
	failed := journal.recordFor(t, l0.CompatibleCallFailed)
	if !strings.Contains(failed.Payload, `"error":"outcome_unknown"`) {
		t.Fatalf("failed payload = %s, want outcome_unknown", failed.Payload)
	}
}

func testMatrixWaitErrorStops(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{}
	waits := &recordedWait{
		onWait: func(context.Context, int, time.Duration) error {
			return errors.New("clock interrupted")
		},
	}
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, _ broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			return daemon.ProviderHTTPResult{
				StatusCode: providerTestStatusTooManyRequests,
				Stage:      daemon.ProviderSendStagePostWrite,
			}, nil
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Wait = waits.wait
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pb.Complete(context.Background(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderErrorReason)
	if sender.count() != 1 {
		t.Fatalf("wait failure sends = %d, want 1", sender.count())
	}
}

// TestProviderRetryRecordNamesCause observes the provider.retry record for a rate limit and a pre-send dial failure.
func TestProviderRetryRecordNamesCause(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		first     func() (daemon.ProviderHTTPResult, error)
		wantCause string
		notCause  string
	}{
		{
			name: "status_429",
			first: func() (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{
					StatusCode: providerTestStatusTooManyRequests, Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			},
			wantCause: `"cause":"status_429"`, notCause: string(daemon.ProviderSendStageDial),
		},
		{
			name: "pre_send_dial",
			first: func() (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
					Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
				}
			},
			wantCause: `"cause":"` + string(daemon.ProviderSendStageDial) + `"`, notCause: "status_429",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logs := &logBuffer{}
			sender := &fakeProviderSender{
				onSend: func(_ context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
					if permit.Ordinal() == 1 {
						return tc.first()
					}
					return successHTTPResult(), nil
				},
			}
			cfg := validProviderConfig(&providerTestJournal{}, sender, logs)
			cfg.Wait = (&recordedWait{}).wait
			cfg.Jitter = func() float64 { return 0 }
			pb, err := daemon.NewProviderBroker(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = pb.Complete(context.Background(), sampleAdmittedCall()); err != nil {
				t.Fatalf("Complete: %v", err)
			}
			text := logs.String()
			if !strings.Contains(text, `"msg":"provider.retry"`) || !strings.Contains(text, tc.wantCause) ||
				strings.Contains(text, tc.notCause) {
				t.Fatalf("provider.retry record does not name cause %s: %s", tc.wantCause, text)
			}
		})
	}
}

func openRouterErrorBody(status int, message, metadata string) []byte {
	if metadata == "" {
		return []byte(`{"error":{"code":` + strconv.Itoa(status) + `,"message":"` + message + `"}}`)
	}
	return []byte(`{"error":{"code":` + strconv.Itoa(status) + `,"message":"` + message + `","metadata":` +
		metadata + `}}`)
}

func TestOpenRouterTimeoutAndRetryDefaults(t *testing.T) {
	t.Parallel()
	settings := daemon.ResolveProviderRetrySettingsFor(schemas.Config{}, leaf.ProviderOpenRouter)
	if settings.MaxAttempts != l0.OpenRouterDefaultRetryMaxAttempts ||
		settings.InitialDelayMs != l0.OpenRouterDefaultRetryBackoffMs ||
		settings.RetryAfterCap != schemas.DefaultAIRetryAfterMaxMs*time.Millisecond {
		t.Fatalf("OpenRouter defaults = %+v", settings)
	}
	if got := daemon.ResolveProviderRequestTimeoutFor(
		schemas.Config{}, l0.RouteTarget{}, leaf.ProviderOpenRouter,
	); got != l0.OpenRouterDefaultTimeoutMs*time.Millisecond {
		t.Fatalf("OpenRouter default timeout = %s", got)
	}
	overrideCfg, err := schemas.DecodeConfig(
		[]byte("[system]\nroot = \".\"\n[ai_retry]\nmax_attempts = 4\nbackoff_base_ms = 500\n"+
			"[ai_retry.providers.openrouter]\n"+
			"max_attempts = 5\nbackoff_base_ms = 250\n[ai_timeout.providers]\nopenrouter = 15000\n"),
		schemas.DefaultLimits(),
	)
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	overridden := daemon.ResolveProviderRetrySettingsFor(overrideCfg, leaf.ProviderOpenRouter)
	if overridden.MaxAttempts != 5 || overridden.InitialDelayMs != 250 {
		t.Fatalf("overridden retry settings = %+v", overridden)
	}
	if got := daemon.ResolveProviderRequestTimeoutFor(
		overrideCfg, l0.RouteTarget{}, leaf.ProviderOpenRouter,
	); got != 15000*time.Millisecond {
		t.Fatalf("overridden timeout = %s, want 15s", got)
	}
}

//nolint:gocognit,gocyclo // The override matrix checks every timeout, retry and status mapping together.
func TestOpenRouterRetryAndTimeoutOverrides(t *testing.T) {
	t.Parallel()
	cfg, err := schemas.DecodeConfig([]byte(
		"[system]\nroot = \".\"\n[ai]\nprovider = \"openrouter\"\ntimeout_ms = 50000\n"+
			"[ai_retry]\nmax_attempts = 4\nbackoff_base_ms = 500\nretry_after_max_ms = 60000\n"+
			"[ai_timeout.providers]\nopenrouter = 15000\nopenai-chat = 12000\n"+
			"[ai_retry.providers.openrouter]\nmax_attempts = 3\nbackoff_base_ms = 1000\n"+
			"[ai_retry.providers.openai-chat]\nmax_attempts = 2\nbackoff_base_ms = 400\n"),
		schemas.DefaultLimits(),
	)
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	target := l0.RouteTarget{TimeoutMs: schemas.Set(120000.0)}
	if got := daemon.ResolveProviderRequestTimeoutFor(
		cfg, target, leaf.ProviderOpenRouter,
	); got != 120000*time.Millisecond {
		t.Fatalf("model timeout = %s, want 120s", got)
	}
	target.TimeoutMs = schemas.Absent[float64]()
	if got := daemon.ResolveProviderRequestTimeoutFor(
		cfg, target, leaf.ProviderOpenRouter,
	); got != 50000*time.Millisecond {
		t.Fatalf("AI timeout = %s, want 50s", got)
	}
	cfg.AI.TimeoutMs = schemas.Absent[float64]()
	if got := daemon.ResolveProviderRequestTimeoutFor(
		cfg, target, leaf.ProviderOpenRouter,
	); got != 15000*time.Millisecond {
		t.Fatalf("provider timeout = %s, want 15s", got)
	}
	delete(cfg.AITimeout.Providers, string(leaf.ProviderOpenRouter))
	if got := daemon.ResolveProviderRequestTimeoutFor(
		cfg, target, leaf.ProviderOpenRouter,
	); got != l0.OpenRouterDefaultTimeoutMs*time.Millisecond {
		t.Fatalf("fallback timeout = %s, want 60s", got)
	}
	if got := daemon.ResolveProviderRequestTimeoutFor(
		cfg, target, leaf.ProviderOpenAIChat,
	); got != 12000*time.Millisecond {
		t.Fatalf("compatible provider timeout = %s, want 12s", got)
	}
	compatible := daemon.ResolveProviderRetrySettingsFor(cfg, leaf.ProviderOpenAIChat)
	if compatible.MaxAttempts != 2 || compatible.InitialDelayMs != 400 {
		t.Fatalf("compatible overrides = %+v", compatible)
	}
	defaultOpenAI := daemon.ResolveProviderRetrySettingsFor(schemas.Config{}, leaf.ProviderOpenAIChat)
	if defaultOpenAI.MaxAttempts != schemas.DefaultAIRetryMaxAttempts ||
		defaultOpenAI.InitialDelayMs != schemas.DefaultAIRetryBackoffBaseMs {
		t.Fatalf("compatible defaults = %+v", defaultOpenAI)
	}
	if got := daemon.ResolveProviderRequestTimeoutFor(
		schemas.Config{}, l0.RouteTarget{}, leaf.ProviderOpenAIChat,
	); got != schemas.DefaultAITimeoutMs*time.Millisecond {
		t.Fatalf("compatible default timeout = %s, want 30s", got)
	}

	refusal := openRouterErrorBody(503, "No endpoints found that can handle the requested parameters.", "")
	guardrail := openRouterErrorBody(403, "flagged", `{"reasons":["violence"]}`)
	billing403 := openRouterErrorBody(403, "budget", `{"limit_source":"key_limit"}`)
	routing404 := openRouterErrorBody(404, "No endpoints found.", "")
	statusRows := []struct {
		name      string
		status    int
		body      []byte
		route     l0.RouteKind
		retryable bool
		class     l0.OpenRouterFailureClass
		reason    leaf.ProviderReason
		wantCause string
	}{
		{
			"openrouter 400", 400, openRouterErrorBody(400, "bad", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason, "",
		},
		{
			"openrouter 401", 401, openRouterErrorBody(401, "unauthorized", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, "",
		},
		{
			"openrouter 402", 402, openRouterErrorBody(402, "credits", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, "",
		},
		{
			"openrouter moderation 403", 403, guardrail, l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureNotCounted, leaf.ProviderModerationBlocked, "",
		},
		{
			"openrouter billing 403", 403, billing403, l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, "",
		},
		{
			"openrouter auth 403", 403, openRouterErrorBody(403, "forbidden", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, "",
		},
		{
			"openrouter 404 routing", 404, routing404, l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason, "",
		},
		{
			"openrouter 408", 408, openRouterErrorBody(408, "timeout", ""), l0.RouteKindOpenRouter,
			true, l0.OpenRouterFailureCountedFailure, leaf.ProviderErrorReason, "status_408",
		},
		{
			"openrouter 413", 413, openRouterErrorBody(413, "large", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason, "",
		},
		{
			"openrouter 429", 429, openRouterErrorBody(429, "slow", ""), l0.RouteKindOpenRouter,
			true, l0.OpenRouterFailureCooldown, leaf.ProviderErrorReason, "status_429",
		},
		{
			"openrouter 500", 500, openRouterErrorBody(500, "down", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, "",
		},
		{
			"openrouter 502", 502, openRouterErrorBody(502, "bad gateway", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, "",
		},
		{
			"openrouter 503 routing", 503, refusal, l0.RouteKindOpenRouter,
			true, l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason, "status_503",
		},
		{
			"openrouter 503 generic", 503, openRouterErrorBody(503, "unavailable", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, "",
		},
		{
			"openrouter 504", 504, openRouterErrorBody(504, "timeout", ""), l0.RouteKindOpenRouter,
			false, l0.OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, "",
		},
		{
			"compatible 429", 429, nil, l0.RouteKindCompatibleChat,
			true, l0.OpenRouterFailureCooldown, leaf.ProviderErrorReason, "status_429",
		},
		{
			"compatible 401", 401, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, "",
		},
		{
			"compatible 402", 402, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, "",
		},
		{
			"compatible 403", 403, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, "",
		},
		{
			"compatible 408", 408, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureCountedFailure, leaf.ProviderErrorReason, "",
		},
		{
			"compatible 500", 500, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, "",
		},
		{
			"compatible 400", 400, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason, "",
		},
		{
			"compatible 404", 404, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason, "",
		},
		{
			"compatible 413", 413, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureNotCounted, leaf.ProviderErrorReason, "",
		},
		{
			"compatible 302", 302, nil, l0.RouteKindCompatibleChat,
			false, l0.OpenRouterFailureNotCounted, leaf.ProviderRedirectRefused, "",
		},
	}
	for _, tc := range statusRows {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			decision := daemon.RetryDecisionForRoute(tc.route, tc.status, 0, tc.body, nil)
			if decision.Retryable != tc.retryable || decision.Class != tc.class ||
				decision.Reason != tc.reason || decision.FailureRetryable != tc.retryable ||
				decision.Cause != tc.wantCause {
				t.Fatalf("decision = %+v, want retryable=%t class=%s reason=%s cause=%q",
					decision, tc.retryable, tc.class, tc.reason, tc.wantCause)
			}
		})
	}
	rateLimited := daemon.RetryDecisionForRoute(
		l0.RouteKindOpenRouter, 429, 2*time.Second, openRouterErrorBody(429, "slow", ""), nil,
	)
	if !rateLimited.Retryable || rateLimited.RetryAfter != 2*time.Second ||
		rateLimited.FailureRetryAfter != 2*time.Second {
		t.Fatalf("429 retry after = %+v", rateLimited)
	}
	default429 := daemon.RetryDecisionForRoute(
		l0.RouteKindOpenRouter, 429, 0, openRouterErrorBody(429, "slow", ""), nil,
	)
	if default429.FailureRetryAfter != l0.CircuitDefaultPlain429Cooldown {
		t.Fatalf("absent Retry-After = %s, want %s", default429.FailureRetryAfter,
			l0.CircuitDefaultPlain429Cooldown)
	}
	transportRows := []struct {
		name         string
		sendErr      error
		retry        bool
		class        l0.OpenRouterFailureClass
		reason       leaf.ProviderReason
		cause        string
		failureAfter time.Duration
	}{
		{"pre-send dial", &daemon.ProviderSendError{
			Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
		}, true, l0.OpenRouterFailureCountedFailure, leaf.ProviderErrorReason, "pre_send_dial", 0},
		{"pre-send policy", &daemon.ProviderSendError{
			Reason: leaf.ProviderCredentialMissing, Stage: daemon.ProviderSendStagePolicy,
		}, false, l0.OpenRouterFailureNotCounted, leaf.ProviderCredentialMissing, "", 0},
		{"post-write invalid", &daemon.ProviderSendError{
			Reason: leaf.ProviderResponseInvalid, Stage: daemon.ProviderSendStagePostWrite,
			WriteMayHaveBegun: true,
		}, false, l0.OpenRouterFailureNotCounted, leaf.ProviderResponseInvalid, "", 0},
		{"post-write unknown", &daemon.ProviderSendError{
			Reason: leaf.ProviderOutcomeUnknown, Stage: daemon.ProviderSendStagePostWrite,
			WriteMayHaveBegun: true,
		}, false, l0.OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, "", 0},
	}
	for _, tc := range transportRows {
		for _, route := range []l0.RouteKind{l0.RouteKindOpenRouter, l0.RouteKindCompatibleChat} {
			t.Run(tc.name+"/"+string(route), func(t *testing.T) {
				t.Parallel()
				decision := daemon.RetryDecisionForRoute(route, 0, 0, nil, tc.sendErr)
				if decision.Retryable != tc.retry || decision.Class != tc.class ||
					decision.Reason != tc.reason || decision.Cause != tc.cause ||
					decision.FailureRetryable != tc.retry || decision.FailureRetryAfter != tc.failureAfter {
					t.Fatalf("transport decision = %+v", decision)
				}
			})
		}
	}
	success := daemon.RetryDecisionForRoute(l0.RouteKindOpenRouter, 200, 0, nil, nil)
	if success.Retryable || success.Class != "" || success.Reason != "" {
		t.Fatalf("success decision = %+v", success)
	}
	compatibleSuccess := daemon.RetryDecisionForRoute(l0.RouteKindCompatibleChat, 200, 0, nil, nil)
	if compatibleSuccess.Retryable || compatibleSuccess.Class != "" || compatibleSuccess.Reason != "" {
		t.Fatalf("compatible success decision = %+v", compatibleSuccess)
	}
}

func TestRetryDecisionCancelledBeforeSend(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		sendErr error
	}{
		{"dial provider cancelled", &daemon.ProviderSendError{
			Reason: leaf.ProviderCancelled, Stage: daemon.ProviderSendStageDial,
		}},
		{"bare cancellation", context.Canceled},
	}
	for _, tc := range cases {
		for _, route := range []l0.RouteKind{l0.RouteKindOpenRouter, l0.RouteKindCompatibleChat} {
			t.Run(tc.name+"/"+string(route), func(t *testing.T) {
				t.Parallel()
				decision := daemon.RetryDecisionForRoute(route, 0, 0, nil, tc.sendErr)
				if decision.Retryable || decision.FailureRetryable ||
					decision.Class != l0.OpenRouterFailureNotCounted ||
					decision.Reason != leaf.ProviderCancelled || decision.Cause != "" {
					t.Fatalf("cancelled decision = %+v", decision)
				}
			})
		}
	}
}

//nolint:gocognit // The cancellation matrix checks both routes, send paths and error forms together.
func TestProviderCancelledBeforeSendRecordsCancelled(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		sendErr error
	}{
		{"dial provider cancelled", &daemon.ProviderSendError{
			Reason: leaf.ProviderCancelled, Stage: daemon.ProviderSendStageDial,
		}},
		{"bare cancellation", context.Canceled},
	}
	for _, tc := range cases {
		for _, round := range []bool{false, true} {
			name := tc.name + "/completion"
			if round {
				name = tc.name + "/round"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				journal := &providerTestJournal{}
				sender := &fakeProviderSender{}
				if round {
					sender.onSendRound = func(
						context.Context, broker.EgressPermit,
					) (daemon.ProviderRoundHTTPResult, error) {
						cancel()
						return daemon.ProviderRoundHTTPResult{}, tc.sendErr
					}
				} else {
					sender.onSend = func(
						context.Context, broker.EgressPermit,
					) (daemon.ProviderHTTPResult, error) {
						cancel()
						return daemon.ProviderHTTPResult{}, tc.sendErr
					}
				}
				cfg := openRouterTestBrokerConfig(
					t, openRouterTestConfig(t, "", "allow_net = [\"openrouter.ai\"]\n"),
					journal, sender, &logBuffer{},
				)
				provider, err := daemon.NewProviderBroker(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if round {
					_, err = provider.CompleteRound(ctx, openRouterInternalRound(false))
				} else {
					_, err = provider.Complete(ctx, sampleAdmittedCall())
				}
				assertProviderReason(t, err, leaf.ProviderCancelled)
				if sender.count() != 1 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 1 {
					t.Fatalf("sends = %d, permits = %d, want 1 and 1", sender.count(),
						len(journal.ledgerRows(t, daemon.EventEgressAllowed)))
				}
				failed := journal.recordFor(t, l0.CompatibleCallFailed)
				if !strings.Contains(failed.Payload, `"error":"cancelled"`) {
					t.Fatalf("failed payload = %s, want cancelled", failed.Payload)
				}
			})
		}
	}
}

//nolint:gocognit // The retry-delay matrix checks decisions and broker waits together.
func TestOpenRouterPlain429RetryDelay(t *testing.T) {
	t.Parallel()
	body := openRouterErrorBody(429, "slow down", "")
	cases := []struct {
		name              string
		retryAfter        time.Duration
		wantDecisionAfter time.Duration
		wantFailureAfter  time.Duration
		wantDelay         time.Duration
	}{
		{
			name: "absent retry-after uses default backoff", retryAfter: 0,
			wantDecisionAfter: 0, wantFailureAfter: l0.CircuitDefaultPlain429Cooldown,
			wantDelay: l0.OpenRouterDefaultRetryBackoffMs * time.Millisecond,
		},
		{
			name: "invalid retry-after uses default backoff", retryAfter: -time.Second,
			wantDecisionAfter: 0, wantFailureAfter: l0.CircuitDefaultPlain429Cooldown,
			wantDelay: l0.OpenRouterDefaultRetryBackoffMs * time.Millisecond,
		},
		{
			name: "valid retry-after sets retry delay", retryAfter: 5 * time.Second,
			wantDecisionAfter: 5 * time.Second, wantFailureAfter: 5 * time.Second,
			wantDelay: 5 * time.Second,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			decision := daemon.RetryDecisionForRoute(l0.RouteKindOpenRouter, 429, tc.retryAfter, body, nil)
			if !decision.Retryable || decision.Cause != "status_429" ||
				decision.RetryAfter != tc.wantDecisionAfter ||
				decision.FailureRetryAfter != tc.wantFailureAfter {
				t.Fatalf("decision = %+v", decision)
			}
			journal := &providerTestJournal{}
			waits := &recordedWait{}
			sent := 0
			sender := &fakeProviderSender{onSend: func(
				_ context.Context, _ broker.EgressPermit,
			) (daemon.ProviderHTTPResult, error) {
				sent++
				if sent == 1 {
					return daemon.ProviderHTTPResult{
						StatusCode: 429, RetryAfter: tc.retryAfter, RawErrorBody: body,
						Stage: daemon.ProviderSendStagePostWrite,
					}, nil
				}
				return successHTTPResult(), nil
			}}
			cfg := openRouterTestBrokerConfig(
				t, openRouterTestConfig(t, "", "allow_net = [\"openrouter.ai\"]\n"),
				journal, sender, &logBuffer{},
			)
			cfg.Wait = waits.wait
			cfg.Jitter = func() float64 { return 0 }
			provider, err := daemon.NewProviderBroker(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = provider.Complete(context.Background(), sampleAdmittedCall()); err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if sender.count() != 2 || !slices.Equal(allowedOrdinals(t, journal), []int{1, 2}) {
				t.Fatalf("sends = %d, ordinals = %v", sender.count(), allowedOrdinals(t, journal))
			}
			if got := waits.list(); !slices.Equal(got, []time.Duration{tc.wantDelay}) {
				t.Fatalf("retry delays = %v, want [%s]", got, tc.wantDelay)
			}
		})
	}
}
