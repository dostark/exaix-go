package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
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
		daemon.EventEgressAllowed, daemon.EventEgressAllowed, l0.CompatibleCallFailed,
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
