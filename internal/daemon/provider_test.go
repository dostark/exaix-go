package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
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

const providerTestStatusOK = 200

type providerTestJournal struct {
	mu          sync.Mutex
	records     []l1.JournalActivity
	inputs      []l1.JournalInput
	head        string
	seq         int64
	callCount   int
	afterCommit func(call int, ack l1.JournalAck)
	intercept   func(call int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error)
}

func (j *providerTestJournal) EnsureSchema(context.Context) error { return nil }

func (j *providerTestJournal) AppendInputs(
	ctx context.Context, inputs []l1.JournalInput,
) (l1.JournalAck, error) {
	if err := ctx.Err(); err != nil {
		return l1.JournalAck{}, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.callCount++
	call := j.callCount

	head := j.head
	seq := j.seq
	staged := make([]l1.JournalActivity, 0, len(inputs))
	for _, input := range inputs {
		rec, err := l1.EncodeJournalRecord(input, head)
		if err != nil {
			return l1.JournalAck{}, err
		}
		seq++
		head = rec.RowHash
		staged = append(staged, rec)
	}
	ack := l1.JournalAck{
		Rows:          len(inputs),
		FirstSequence: j.seq + 1,
		LastSequence:  seq,
		HeadHash:      head,
	}
	if j.intercept != nil {
		customAck, err := j.intercept(call, inputs, ack)
		if err != nil {
			return l1.JournalAck{}, err
		}
		ack = customAck
	}
	j.records = append(j.records, staged...)
	j.inputs = append(j.inputs, slices.Clone(inputs)...)
	j.head = head
	j.seq = seq
	if j.afterCommit != nil {
		j.afterCommit(call, ack)
	}
	return ack, nil
}

func (j *providerTestJournal) actions() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, 0, len(j.records))
	for _, rec := range j.records {
		out = append(out, rec.ActionType)
	}
	return out
}

func (j *providerTestJournal) recordFor(t *testing.T, action string) l1.JournalActivity {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, rec := range j.records {
		if rec.ActionType == action {
			return rec
		}
	}
	t.Fatalf("missing action %q in %v", action, j.actions())
	return l1.JournalActivity{}
}

type fakeProviderSender struct {
	mu          sync.Mutex
	permits     []broker.EgressPermit
	setupLimits []time.Duration
	onSend      func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error)
	onSendRound func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderRoundHTTPResult, error)
	// missingKeys names the credential variables the sender cannot resolve.
	missingKeys []string
}

func (s *fakeProviderSender) CredentialAvailable(_ context.Context, keyEnv string) bool {
	return !slices.Contains(s.missingKeys, keyEnv)
}

func (s *fakeProviderSender) Send(
	ctx context.Context, permit broker.EgressPermit, setupLimit time.Duration,
) (daemon.ProviderHTTPResult, error) {
	s.mu.Lock()
	s.permits = append(s.permits, permit)
	s.setupLimits = append(s.setupLimits, setupLimit)
	fn := s.onSend
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, permit)
	}
	cache := int64(2)
	return daemon.ProviderHTTPResult{
		StatusCode: providerTestStatusOK,
		Result: l0.CompatibleChatResult{
			Model:        "compat-fixture-v1",
			Content:      "verified completion",
			FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{
				PromptTokens:     11,
				CompletionTokens: 7,
				TotalTokens:      18,
				CacheReadTokens:  &cache,
			},
		},
	}, nil
}

func (s *fakeProviderSender) SendRound(
	ctx context.Context, permit broker.EgressPermit,
) (daemon.ProviderRoundHTTPResult, error) {
	s.mu.Lock()
	s.permits = append(s.permits, permit)
	fn := s.onSendRound
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, permit)
	}
	return daemon.ProviderRoundHTTPResult{}, errors.New("unexpected SendRound")
}

// lastSetupLimit returns the setup limit of the latest completion send.
func (s *fakeProviderSender) lastSetupLimit() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setupLimits[len(s.setupLimits)-1]
}

func (s *fakeProviderSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.permits)
}

func validProviderConfig(
	journal daemon.Journal, sender daemon.ProviderSender, logs *logBuffer,
) daemon.ProviderConfig {
	var clockMu sync.Mutex // Concurrent broker calls share the clock and the ID counter.
	nextID := 0
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cfg := schemas.Config{
		System: schemas.SystemConfig{
			AllowNet:    []string{"127.0.0.1:43210"},
			HasAllowNet: true,
		},
		AI: &schemas.AiConfig{
			Provider: string(leaf.ProviderOpenAIChat),
			Compatible: &schemas.CompatibleChatOverride{
				Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
				Endpoint:              schemas.Set("http://127.0.0.1:43210/v1/chat/completions"),
				AllowInsecureLoopback: schemas.Set(true),
			},
		},
		RateLimiting: schemas.RateLimitingConfig{
			MaxCallsPerMinute: 60, MaxTokensPerHour: 100000, MaxCostPerDay: 10, CostPer1kTokens: 0.002,
		},
		Security: schemas.SecurityConfig{
			Egress: schemas.SecurityEgressConfig{
				MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
				Destinations: []schemas.EgressDestination{{
					ID:                "local-fixture",
					Origin:            "http://127.0.0.1:43210",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: leaf.DataClassificationInternal,
				}},
			},
		},
	}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var usage func(context.Context, string, time.Time, time.Time) (l0.DailyUsage, error)
	if reader, ok := journal.(interface {
		DailyUsage(context.Context, string, time.Time, time.Time) (l0.DailyUsage, error)
	}); ok {
		usage = reader.DailyUsage
	}
	return daemon.ProviderConfig{
		Config:           cfg,
		ConfigGeneration: "cfg-gen-1",
		Sender:           sender,
		Journal:          journal,
		Clock: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			now = now.Add(25 * time.Millisecond)
			return now
		},
		NewID: func() (string, error) {
			clockMu.Lock()
			defer clockMu.Unlock()
			nextID++
			return fmt.Sprintf("row-%d", nextID), nil
		},
		Logger: logger,
		Usage:  usage,
	}
}

func sampleAdmittedCall() daemon.AdmittedCompletion {
	return daemon.AdmittedCompletion{
		AttemptID: "attempt-1",
		TraceID:   "trace-1",
		Mode:      attempt.WorkerModeSandboxed,
		Prompt:    "summarize fixture",
	}
}

func assertProviderReason(t *testing.T, err error, want leaf.ProviderReason) {
	t.Helper()
	var provErr *attempt.ProviderError
	if !errors.As(err, &provErr) {
		t.Fatalf("error = %v (%T), want *attempt.ProviderError(%s)", err, err, want)
	}
	if provErr.Reason() != want {
		t.Fatalf("provider reason = %q, want %q", provErr.Reason(), want)
	}
}

func TestProviderCompleteJournalsPermitBeforeSend(t *testing.T) {
	t.Parallel()

	journal := &providerTestJournal{}
	logs := &logBuffer{}
	var actionsAtSend []string
	sender := &fakeProviderSender{
		onSend: func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			if !permit.Valid() || permit.Ordinal() != 1 {
				t.Errorf("invalid permit passed to sender: %+v", permit)
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Error("provider send has no bounded attempt deadline")
			}
			actionsAtSend = journal.actions()
			cache := int64(2)
			return daemon.ProviderHTTPResult{
				StatusCode: providerTestStatusOK,
				Result: l0.CompatibleChatResult{
					Model:        "compat-fixture-v1",
					Content:      "verified completion",
					FinishReason: leaf.ProviderFinishStop,
					Usage: l0.CompatibleChatUsage{
						PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18, CacheReadTokens: &cache,
					},
				},
			}, nil
		},
	}
	pb, err := daemon.NewProviderBroker(validProviderConfig(journal, sender, logs))
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}
	got, err := pb.Complete(context.Background(), sampleAdmittedCall())
	if err != nil {
		t.Fatalf("Complete error = %v", err)
	}
	wantActionsAtSend := []string{daemon.EventEgressAllowed, l0.CompatibleCallStarted}
	if !slices.Equal(actionsAtSend, wantActionsAtSend) {
		t.Fatalf("actions before Send = %v, want %v", actionsAtSend, wantActionsAtSend)
	}
	assertJournaledSuccessOutcome(t, journal, got, logs.String())
	testProviderCompleteCancelsAfterPermitCommit(t)
}

func assertJournaledSuccessOutcome(
	t *testing.T, journal *providerTestJournal, got attempt.ProviderCompletion, logText string,
) {
	t.Helper()
	wantFinal := []string{
		daemon.EventEgressAllowed, l0.CompatibleCallStarted,
		l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded,
	}
	if !slices.Equal(journal.actions(), wantFinal) {
		t.Fatalf("final actions = %v, want %v", journal.actions(), wantFinal)
	}
	completed := journal.recordFor(t, l0.CompatibleCallCompleted)
	if completed.CostUSD != nil || completed.PromptTokens != 11 || completed.CompletionTokens != 7 ||
		completed.CacheReadTokens == nil || *completed.CacheReadTokens != 2 || completed.TraceID != "trace-1" {
		t.Fatalf("completed record = %+v", completed)
	}
	if got != (attempt.ProviderCompletion{
		Model: "compat-fixture-v1", Content: "verified completion", FinishReason: leaf.ProviderFinishStop,
	}) {
		t.Fatalf("completion = %+v", got)
	}
	if !strings.Contains(logText, `"msg":"provider.call"`) ||
		!strings.Contains(logText, `"attempt_id":"attempt-1"`) ||
		!strings.Contains(logText, `"trace_id":"trace-1"`) {
		t.Fatalf("missing correlated provider.call log in %s", logText)
	}
}

func testProviderCompleteCancelsAfterPermitCommit(t *testing.T) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	journal := &providerTestJournal{
		afterCommit: func(call int, _ l1.JournalAck) {
			if call == 1 {
				cancel()
			}
		},
	}
	logs := &logBuffer{}
	sender := &fakeProviderSender{}
	pb, err := daemon.NewProviderBroker(validProviderConfig(journal, sender, logs))
	if err != nil {
		t.Fatal(err)
	}
	got, err := pb.Complete(ctx, sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderCancelled)
	if got != (attempt.ProviderCompletion{}) {
		t.Fatalf("expected empty completion on cancel, got %+v", got)
	}
	if sender.count() != 0 {
		t.Fatalf("sender called %d times after post-ack cancel, want 0", sender.count())
	}
	want := []string{daemon.EventEgressAllowed, l0.CompatibleCallStarted, l0.CompatibleCallFailed}
	if !slices.Equal(journal.actions(), want) {
		t.Fatalf("post-commit cancel actions = %v, want %v", journal.actions(), want)
	}
	failed := journal.recordFor(t, l0.CompatibleCallFailed)
	if !strings.Contains(failed.Payload, `"error":"cancelled"`) {
		t.Fatalf("failed payload = %s, want cancelled", failed.Payload)
	}
}

func TestProviderCompleteWithholdsOnAuditFailure(t *testing.T) {
	t.Parallel()

	permitCases := []struct {
		name      string
		intercept func(call int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error)
	}{
		{
			name: "append error on permit batch",
			intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
				if call == 1 {
					return l1.JournalAck{}, errJournalDown
				}
				return ack, nil
			},
		},
		{
			name: "short row count in permit ack",
			intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
				if call == 1 {
					ack.Rows = 1
				}
				return ack, nil
			},
		},
		{
			name: "non-contiguous sequence in permit ack",
			intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
				if call == 1 {
					ack.LastSequence = ack.FirstSequence + 3
				}
				return ack, nil
			},
		},
		{
			name: "zero sequence in permit ack",
			intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
				if call == 1 {
					ack.FirstSequence = 0
					ack.LastSequence = 1
				}
				return ack, nil
			},
		},
		{
			name: "malformed head digest in permit ack",
			intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
				if call == 1 {
					ack.HeadHash = "not-a-sha256"
				}
				return ack, nil
			},
		},
	}
	for _, tc := range permitCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertPermitAckWithholdsSend(t, tc.intercept)
		})
	}
	t.Run("failed terminal append withholds successful completion", testFailedTerminalAppendWithholdsResult)
}

func assertPermitAckWithholdsSend(
	t *testing.T,
	intercept func(call int, inputs []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error),
) {
	t.Helper()
	journal := &providerTestJournal{intercept: intercept}
	logs := &logBuffer{}
	sender := &fakeProviderSender{}
	pb, err := daemon.NewProviderBroker(validProviderConfig(journal, sender, logs))
	if err != nil {
		t.Fatal(err)
	}
	got, err := pb.Complete(context.Background(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	if got != (attempt.ProviderCompletion{}) || sender.count() != 0 {
		t.Fatalf("got %+v, sender calls %d, want withheld", got, sender.count())
	}
	if !strings.Contains(logs.String(), `"msg":"broker.audit.degraded"`) {
		t.Errorf("missing broker.audit.degraded log in %s", logs.String())
	}
}

func testFailedTerminalAppendWithholdsResult(t *testing.T) {
	t.Parallel()
	journal := &providerTestJournal{
		intercept: func(call int, _ []l1.JournalInput, ack l1.JournalAck) (l1.JournalAck, error) {
			if call == 2 {
				return l1.JournalAck{}, errJournalDown
			}
			return ack, nil
		},
	}
	logs := &logBuffer{}
	sender := &fakeProviderSender{}
	pb, err := daemon.NewProviderBroker(validProviderConfig(journal, sender, logs))
	if err != nil {
		t.Fatal(err)
	}
	got, err := pb.Complete(context.Background(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
	if got != (attempt.ProviderCompletion{}) || sender.count() != 1 {
		t.Fatalf("got %+v, sender calls %d", got, sender.count())
	}
	if !strings.Contains(logs.String(), `"msg":"broker.audit.degraded"`) {
		t.Errorf("missing broker.audit.degraded log in %s", logs.String())
	}
}

type providerDenialCase struct {
	name           string
	mutateCfg      func(*daemon.ProviderConfig)
	mutateCall     func(*daemon.AdmittedCompletion)
	wantReason     leaf.ProviderReason
	wantOrigin     bool
	wantDestInJSON string
}

func TestProviderCompleteDeniesAndJournals(t *testing.T) {
	t.Parallel()

	cases := []providerDenialCase{
		{
			name: "unregistered destination",
			mutateCfg: func(cfg *daemon.ProviderConfig) {
				cfg.Config.Security.Egress.Destinations = nil
			},
			wantReason: leaf.ProviderDestinationUnregistered,
			wantOrigin: true,
		},
		{
			name: "missing allow_net permission",
			mutateCfg: func(cfg *daemon.ProviderConfig) {
				cfg.Config.System.AllowNet = nil
				cfg.Config.System.HasAllowNet = false
			},
			wantReason:     leaf.ProviderNetPermissionDenied,
			wantOrigin:     true,
			wantDestInJSON: "local-fixture",
		},
		{
			name: "self-hosted profile unsupported omits unresolved route fields",
			mutateCfg: func(cfg *daemon.ProviderConfig) {
				cfg.Config.AI.Compatible.Profile = schemas.Set(schemas.CompatibleProfileSelfHosted)
			},
			wantReason: leaf.ProviderProfileUnsupported,
			wantOrigin: false,
		},
		{
			name: "unsupported worker mode denied before route",
			mutateCall: func(call *daemon.AdmittedCompletion) {
				call.Mode = "hybrid"
			},
			wantReason: leaf.ProviderScopeDenied,
			wantOrigin: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertProviderDenialJournaled(t, tc)
		})
	}
}

func assertProviderDenialJournaled(t *testing.T, tc providerDenialCase) {
	t.Helper()
	journal := &providerTestJournal{}
	logs := &logBuffer{}
	sender := &fakeProviderSender{}
	cfg := validProviderConfig(journal, sender, logs)
	if tc.mutateCfg != nil {
		tc.mutateCfg(&cfg)
	}
	call := sampleAdmittedCall()
	if tc.mutateCall != nil {
		tc.mutateCall(&call)
	}
	pb, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pb.Complete(context.Background(), call)
	assertProviderReason(t, err, tc.wantReason)
	if got != (attempt.ProviderCompletion{}) || sender.count() != 0 {
		t.Fatalf("got %+v, sender calls %d", got, sender.count())
	}
	if !slices.Equal(journal.actions(), []string{daemon.EventEgressDenied}) {
		t.Fatalf("actions = %v, want only broker.egress.denied", journal.actions())
	}
	rec := journal.recordFor(t, daemon.EventEgressDenied)
	var payload map[string]any
	if err := json.Unmarshal([]byte(rec.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["reason"] != string(tc.wantReason) || payload["outcome"] != "denied" {
		t.Errorf("denied payload = %v", payload)
	}
	_, hasOrigin := payload["origin"]
	if hasOrigin != tc.wantOrigin {
		t.Errorf("has origin = %v, want %v in %v", hasOrigin, tc.wantOrigin, payload)
	}
	if tc.wantDestInJSON != "" && payload["destination_id"] != tc.wantDestInJSON {
		t.Errorf("destination_id = %v, want %q", payload["destination_id"], tc.wantDestInJSON)
	}
}

func TestProviderCompleteAuthorizesPinnedPublicProfiles(t *testing.T) {
	for _, tc := range []struct {
		profile schemas.CompatibleChatProfile
		host    string
	}{
		{profile: schemas.CompatibleProfileOpenAI, host: "api.openai.com"},
		{profile: schemas.CompatibleProfileDeepSeek, host: "api.deepseek.com"},
	} {
		t.Run(string(tc.profile), func(t *testing.T) {
			testAuthorizedPublicProfile(t, tc.profile, tc.host)
		})
	}
}

func testAuthorizedPublicProfile(t *testing.T, profile schemas.CompatibleChatProfile, host string) {
	t.Helper()
	journal := &providerTestJournal{}
	sender := &fakeProviderSender{
		onSend: func(_ context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			if !permit.Valid() || permit.Origin() != "https://"+host || permit.Route().Profile != profile ||
				permit.CredentialRef() != l0.CompatibleCredentialEnv(profile) {
				t.Error("public permit failed the pinned route check")
			}
			return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderCredentialMissing}
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Config.AI.Compatible = &schemas.CompatibleChatOverride{Profile: schemas.Set(profile)}
	cfg.Config.System.AllowNet = []string{host}
	cfg.Config.Security.Egress.Destinations[0].Origin = "https://" + host
	if !daemon.ProviderEgressConfigured(cfg.Config) {
		t.Fatal("configured public provider is unavailable")
	}
	provider, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Complete(t.Context(), sampleAdmittedCall())
	assertProviderReason(t, err, leaf.ProviderCredentialMissing)
	// A public profile is paid, so the terminal batch also settles its reservation.
	want := []string{
		daemon.EventEgressAllowed, l0.CompatibleCallStarted, l0.CompatibleCallFailed, daemon.EventProviderCallSettled,
	}
	if sender.count() != 1 || !slices.Equal(journal.actions(), want) {
		t.Fatalf("public dispatch count %d, actions %v", sender.count(), journal.actions())
	}
}

func TestProviderCompleteRetriesBounded(t *testing.T) {
	t.Parallel()
	t.Run("429_429_200_and_retry_after", testProviderRetries429ThenSucceeds)
	t.Run("pre_send_dial_retries_then_succeeds", testProviderRetriesPreSendDial)
	t.Run("sustained_rejection_and_attempt_cap", testProviderSustainedRejectionCapsAttempts)
	t.Run("one_attempt_opt_out_and_tight_deadline", testProviderOneAttemptAndTightDeadline)
}

func TestProviderCompleteWithholdsLaterPermit(t *testing.T) {
	t.Parallel()
	runLaterPermitWithholdCases(t)
}

func TestProviderCompleteStateTriggerMatrix(t *testing.T) {
	t.Parallel()
	runProviderStateTriggerMatrix(t)
}

func TestIntakeCompletionAdmitted(t *testing.T) {
	for _, task := range []string{daemon.AttemptTaskQualityAssessment, daemon.AttemptTaskEnrichment} {
		t.Run(task, func(t *testing.T) { testIntakeCompletionAdmitted(t, task) })
	}
}

func testIntakeCompletionAdmitted(t *testing.T, task string) {
	t.Helper()
	journal := &providerTestJournal{}
	sender := &fakeProviderSender{}
	provider, err := daemon.NewProviderBroker(validProviderConfig(journal, sender, &logBuffer{}))
	if err != nil {
		t.Fatal(err)
	}
	call := daemon.AdmittedCompletion{
		AttemptID: "intake-request-1-1", TraceID: "trace-1", Mode: attempt.WorkerModeSandboxed,
		Task: task, Prompt: strings.Repeat("a", leaf.MaxPlanningPromptBytes),
	}
	if _, err = provider.Complete(t.Context(), call); err != nil {
		t.Fatalf("full-size intake prompt: %v", err)
	}
	if sender.count() != 1 {
		t.Fatalf("sends = %d, want 1", sender.count())
	}
	oversized := call
	oversized.Prompt += "a"
	if _, err = provider.Complete(t.Context(), oversized); err == nil {
		t.Fatal("oversized intake prompt was admitted")
	}
	assertProviderReason(t, err, leaf.ProviderScopeDenied)
	if sender.count() != 1 {
		t.Fatalf("oversized prompt sent %d requests", sender.count())
	}
	deniedMode := call
	deniedMode.Mode = ""
	if _, err = provider.Complete(t.Context(), deniedMode); err == nil {
		t.Fatal("zero-mode intake prompt was admitted")
	}
	assertProviderReason(t, err, leaf.ProviderScopeDenied)
	if sender.count() != 1 {
		t.Fatalf("zero-mode prompt sent %d requests", sender.count())
	}
}

//nolint:gocognit,gocyclo // The options test checks body, digest, reservation and profile projection in one flow.
func TestAdmittedCompletionOptionsOverrideRoute(t *testing.T) {
	t.Parallel()

	t.Run("options override paid route body digest and reservation", func(t *testing.T) {
		t.Parallel()
		runCall := func(t *testing.T, call daemon.AdmittedCompletion, routeMax float64) ([]byte, *int64) {
			t.Helper()
			journal := &providerTestJournal{}
			sender := admissionSender("deepseek-flash")
			limits := admissionSettings(t, "max_cost_per_day = 1000\n")
			cfg := admissionProviderConfig(journal, sender, &logBuffer{}, limits)
			cfg.Config.AI.MaxTokens = schemas.Set(routeMax)
			provider := admittedProvider(t, cfg)
			if _, err := provider.Complete(t.Context(), call); err != nil {
				t.Fatal(err)
			}
			if sender.count() != 1 {
				t.Fatalf("sender calls = %d, want 1", sender.count())
			}
			body := sender.permits[0].Body()
			permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
			if len(permits) != 1 || permits[0].EstimateNUSD == nil {
				t.Fatalf("permits = %+v, want one paid reservation", permits)
			}
			var payload struct {
				PayloadBytes  int    `json:"payload_bytes"`
				PayloadDigest string `json:"payload_digest"`
			}
			row := journal.recordFor(t, daemon.EventEgressAllowed)
			if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(body)
			digest := hex.EncodeToString(sum[:])
			if payload.PayloadBytes != len(body) || payload.PayloadDigest != digest ||
				string(sender.permits[0].BodySHA256()) != digest {
				t.Fatalf("digest payload = %+v, body sha %s, want len=%d digest=%s",
					payload, sender.permits[0].BodySHA256(), len(body), digest)
			}
			return body, permits[0].EstimateNUSD
		}

		maxTokens := int64(1500)
		temperature := 0.0
		withOptions := sampleAdmittedCall()
		withOptions.MaxTokens = &maxTokens
		withOptions.Temperature = &temperature
		body, estimate := runCall(t, withOptions, 50000)
		var wire struct {
			MaxTokens   int64    `json:"max_completion_tokens"`
			Temperature *float64 `json:"temperature"`
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatal(err)
		}
		if wire.MaxTokens != maxTokens || wire.Temperature == nil || *wire.Temperature != temperature {
			t.Fatalf("option body = %s", body)
		}
		_, routeEstimate := runCall(t, sampleAdmittedCall(), 1500)
		if estimate == nil || routeEstimate == nil || *estimate != *routeEstimate {
			t.Fatalf("paid reservation = %v, route reservation = %v", estimate, routeEstimate)
		}
	})

	t.Run("openai profile omits temperature", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{
			onSend: func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderCredentialMissing}
			},
		}
		cfg := validProviderConfig(journal, sender, &logBuffer{})
		cfg.Config.AI.Compatible = &schemas.CompatibleChatOverride{
			Profile: schemas.Set(schemas.CompatibleProfileOpenAI),
		}
		cfg.Config.System.AllowNet = []string{"api.openai.com"}
		cfg.Config.Security.Egress.Destinations[0].Origin = "https://api.openai.com"
		provider, err := daemon.NewProviderBroker(cfg)
		if err != nil {
			t.Fatal(err)
		}
		maxTokens := int64(1500)
		temperature := 0.0
		call := sampleAdmittedCall()
		call.MaxTokens = &maxTokens
		call.Temperature = &temperature
		_, err = provider.Complete(t.Context(), call)
		assertProviderReason(t, err, leaf.ProviderCredentialMissing)
		if sender.count() != 1 {
			t.Fatalf("sender calls = %d, want 1", sender.count())
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(sender.permits[0].Body(), &wire); err != nil {
			t.Fatal(err)
		}
		if _, present := wire["temperature"]; present {
			t.Fatalf("openai profile body carries temperature: %s", sender.permits[0].Body())
		}
		if string(wire["max_completion_tokens"]) != "1500" {
			t.Fatalf("openai max_completion_tokens = %s", wire["max_completion_tokens"])
		}
	})

	t.Run("nil options keep the route body byte for byte", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{}
		cfg := validProviderConfig(journal, sender, &logBuffer{})
		route, err := l0.ResolveCompatibleRoute(cfg.Config.AI)
		if err != nil {
			t.Fatal(err)
		}
		want, err := l0.BuildCompatiblePlanningRequest(route, "summarize fixture")
		if err != nil {
			t.Fatal(err)
		}
		provider, err := daemon.NewProviderBroker(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := provider.Complete(t.Context(), sampleAdmittedCall()); err != nil {
			t.Fatal(err)
		}
		got := sender.permits[0]
		if string(got.Body()) != string(want.Body) || got.BodySHA256() != want.SHA256 {
			t.Fatalf("nil options body = %s, want %s", got.Body(), want.Body)
		}
	})
}

func TestCompleteRoundAppliesWorkerLimits(t *testing.T) {
	t.Parallel()
	sender := &fakeProviderSender{}
	provider, err := daemon.NewProviderBroker(validProviderConfig(&providerTestJournal{}, sender, &logBuffer{}))
	if err != nil {
		t.Fatal(err)
	}
	maxTokens, temperature := int64(4096), 0.1
	call := daemon.AdmittedRound{
		AttemptID: "attempt-1", TraceID: "trace-1", Mode: attempt.WorkerModeSandboxed,
		Task: daemon.AttemptTaskExecuteStep, Classification: leaf.DataClassificationInternal,
		Request: l0.ProviderRoundRequest{
			Prompt: "execution prompt", CallIndex: 1, MaxTokens: &maxTokens, Temperature: &temperature,
		},
	}
	// The sender returns an empty reply, so only the sent body matters here.
	_, _ = provider.CompleteRound(t.Context(), call)
	if len(sender.permits) != 1 {
		t.Fatalf("sent %d rounds, want 1", len(sender.permits))
	}
	var sent map[string]json.RawMessage
	if err = json.Unmarshal(sender.permits[0].Body(), &sent); err != nil {
		t.Fatal(err)
	}
	if string(sent["max_completion_tokens"]) != "4096" || string(sent["temperature"]) != "0.1" {
		t.Fatalf("sent limits = %s, %s, want the worker limits", sent["max_completion_tokens"], sent["temperature"])
	}
	tooHot := 100.0
	call.Request.Temperature = &tooHot
	_, err = provider.CompleteRound(t.Context(), call)
	assertProviderReason(t, err, leaf.ProviderScopeDenied)
	if len(sender.permits) != 1 {
		t.Fatalf("sent %d rounds, want no round above the limit", len(sender.permits))
	}
}

func openRouterMaxTokensConfig(t *testing.T, maxTokens int) schemas.Config {
	t.Helper()
	raw := fmt.Sprintf(`[system]
root = "."
allow_net = ["openrouter.ai"]

[ai]
provider = "openrouter"
max_tokens = %d

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[rate_limiting]
max_cost_per_day = 10

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "internal"
`, maxTokens)
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

//nolint:gocognit,gocyclo // The reservation matrix checks body bytes, ledger estimates and refusal cases in one flow.
func TestOpenRouterReservationUsesOverriddenMaxTokens(t *testing.T) {
	t.Parallel()
	const (
		model            = "openai/gpt-4o-mini"
		routeMaxTokens   = 100
		routeEstimate    = int64(62701)
		overrideEstimate = int64(902701)
		zeroEstimate     = int64(1202701)
	)
	describeEstimate := func(estimate *int64) any {
		if estimate == nil {
			return nil
		}
		return *estimate
	}
	runCall := func(t *testing.T, maxTokens *int64) ([]byte, *int64, int, error) {
		t.Helper()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{onSend: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderHTTPResult, error) {
			return admissionReply(model), nil
		}}
		cfg := openRouterTestBrokerConfig(
			t, openRouterMaxTokensConfig(t, routeMaxTokens), journal, sender, &logBuffer{},
		)
		provider, err := daemon.NewProviderBroker(cfg)
		if err != nil {
			t.Fatal(err)
		}
		call := sampleAdmittedCall()
		call.MaxTokens = maxTokens
		_, err = provider.Complete(t.Context(), call)
		var body []byte
		if sender.count() > 0 {
			body = sender.permits[0].Body()
		}
		permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
		if len(permits) > 1 {
			t.Fatalf("egress permits = %d, want at most 1", len(permits))
		}
		var estimate *int64
		if len(permits) == 1 {
			estimate = permits[0].EstimateNUSD
		}
		return body, estimate, sender.count(), err
	}

	t.Run("route default max_tokens", func(t *testing.T) {
		t.Parallel()
		body, estimate, sends, err := runCall(t, nil)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if sends != 1 {
			t.Fatalf("sends = %d, want 1", sends)
		}
		wire := decodeOpenRouterRequestBody(t, body)
		if wire["max_tokens"] != float64(routeMaxTokens) {
			t.Fatalf("body max_tokens = %v, want %d", wire["max_tokens"], routeMaxTokens)
		}
		if estimate == nil || *estimate != routeEstimate {
			t.Fatalf("reservation = %v, want %d", describeEstimate(estimate), routeEstimate)
		}
	})

	t.Run("override 1500 matches body and reservation", func(t *testing.T) {
		t.Parallel()
		override := int64(1500)
		body, estimate, sends, err := runCall(t, &override)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if sends != 1 {
			t.Fatalf("sends = %d, want 1", sends)
		}
		wire := decodeOpenRouterRequestBody(t, body)
		if wire["max_tokens"] != float64(override) {
			t.Fatalf("body max_tokens = %v, want %d", wire["max_tokens"], override)
		}
		if estimate == nil || *estimate != overrideEstimate {
			t.Fatalf("reservation = %v, want %d", describeEstimate(estimate), overrideEstimate)
		}
	})

	t.Run("zero pointer cannot reuse the route reservation", func(t *testing.T) {
		t.Parallel()
		zero := int64(0)
		body, estimate, sends, err := runCall(t, &zero)
		if err != nil {
			if estimate != nil || sends != 0 {
				t.Fatalf("zero refusal left reservation %v or sends %d", describeEstimate(estimate), sends)
			}
			return
		}
		if sends != 1 {
			t.Fatalf("sends = %d, want 1", sends)
		}
		wire := decodeOpenRouterRequestBody(t, body)
		if _, present := wire["max_tokens"]; present {
			t.Fatalf("zero override sent max_tokens: %s", body)
		}
		if estimate == nil || *estimate != zeroEstimate || *estimate == routeEstimate {
			t.Fatalf("zero reservation = %v, want %d", describeEstimate(estimate), zeroEstimate)
		}
	})

	t.Run("negative override refuses before permit", func(t *testing.T) {
		t.Parallel()
		negative := int64(-1)
		_, estimate, sends, err := runCall(t, &negative)
		if err == nil {
			t.Fatal("negative override was admitted")
		}
		assertProviderReason(t, err, leaf.ProviderProfileMismatch)
		if estimate != nil || sends != 0 {
			t.Fatalf("negative override left reservation %v or sends %d", describeEstimate(estimate), sends)
		}
	})

	t.Run("very large override refuses before permit", func(t *testing.T) {
		t.Parallel()
		cases := map[string]struct {
			maxTokens int64
			want      leaf.ProviderReason
		}{
			"unpriced overflow": {maxTokens: math.MaxInt64, want: leaf.ProviderPricingUnavailable},
			"over daily cap":    {maxTokens: 1_000_000_000_000, want: leaf.ProviderBudgetExceeded},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				maxTokens := tc.maxTokens
				_, estimate, sends, err := runCall(t, &maxTokens)
				if err == nil {
					t.Fatal("very large override was admitted")
				}
				assertProviderReason(t, err, tc.want)
				if estimate != nil || sends != 0 {
					t.Fatalf("very large override left reservation %v or sends %d",
						describeEstimate(estimate), sends)
				}
			})
		}
	})
}

// An execute-step round lowers the OpenRouter limits, and the reservation uses the lowered limit.
func TestOpenRouterRoundAppliesWorkerLimits(t *testing.T) {
	t.Parallel()
	const routeMaxTokens = 4096
	run := func(t *testing.T, maxTokens int64) ([]byte, *int64, error) {
		t.Helper()
		journal, sender := &providerTestJournal{}, &fakeProviderSender{}
		provider, err := daemon.NewProviderBroker(openRouterTestBrokerConfig(
			t, openRouterMaxTokensConfig(t, routeMaxTokens), journal, sender, &logBuffer{},
		))
		if err != nil {
			t.Fatal(err)
		}
		temperature := 0.1
		_, err = provider.CompleteRound(t.Context(), daemon.AdmittedRound{
			AttemptID: "attempt-1", TraceID: "trace-1", Mode: attempt.WorkerModeSandboxed,
			Task: daemon.AttemptTaskExecuteStep, Classification: leaf.DataClassificationInternal,
			Restriction: leaf.RouteRestrictionPortalContent,
			Request: l0.ProviderRoundRequest{
				Prompt: "execution prompt", CallIndex: 1, MaxTokens: &maxTokens, Temperature: &temperature,
			},
		})
		if sender.count() == 0 {
			return nil, nil, err
		}
		return sender.permits[0].Body(), journal.ledgerRows(t, daemon.EventEgressAllowed)[0].EstimateNUSD, err
	}
	// The sender returns an empty reply, so only the sent body and the reservation matter here.
	body, low, _ := run(t, routeMaxTokens/2)
	wire := decodeOpenRouterRequestBody(t, body)
	if wire["max_tokens"] != float64(routeMaxTokens/2) || wire["temperature"] != 0.1 {
		t.Fatalf("sent limits = %v, %v, want the worker limits", wire["max_tokens"], wire["temperature"])
	}
	_, full, _ := run(t, routeMaxTokens)
	if low == nil || full == nil || *low >= *full {
		t.Fatalf("reservations = %v and %v, want a lower one for the lower limit", low, full)
	}
	body, _, err := run(t, routeMaxTokens+1)
	assertProviderReason(t, err, leaf.ProviderScopeDenied)
	if body != nil {
		t.Fatal("a round above the route limit was sent")
	}
}

func openRouterTestConfig(t *testing.T, routing, systemExtra string) schemas.Config {
	t.Helper()
	raw := "[system]\nroot = \".\"\n" + systemExtra +
		"[ai]\nprovider = \"openrouter\"\n[ai_openrouter]\napi_key_env = \"OPENROUTER_API_KEY\"\n" +
		routing +
		"[[security.egress.destinations]]\nid = \"openrouter\"\norigin = \"https://openrouter.ai\"\n" +
		"purposes = [\"generation\"]\nmax_classification = \"restricted\"\n"
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

func openRouterTestBrokerConfig(
	t *testing.T, cfg schemas.Config, journal *providerTestJournal, sender *fakeProviderSender, logs *logBuffer,
) daemon.ProviderConfig {
	t.Helper()
	base := validProviderConfig(journal, sender, logs)
	base.Config = cfg
	base.Usage = journal.DailyUsage
	env := l0.NewSelectionEnv(func(string) (string, bool) { return "", false })
	plan, err := l0.ResolveProviderRoutePlan(cfg, env)
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	base.RoutePlan = plan
	base.Selection = l0.PrimarySelection(plan, cfg.AI, env)
	return base
}

func assertDeniedPayloadReason(t *testing.T, journal *providerTestJournal, want leaf.ProviderReason) {
	t.Helper()
	row := journal.recordFor(t, daemon.EventEgressDenied)
	var payload struct {
		Reason         leaf.ProviderReason     `json:"reason"`
		Classification leaf.DataClassification `json:"classification"`
		Ordinal        int                     `json:"ordinal"`
	}
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Reason != want || payload.Ordinal != 0 {
		t.Fatalf("denied payload = %+v, want reason %s and no permit ordinal", payload, want)
	}
}

//nolint:gocognit // The test checks direct privacy refusals and confidential admission in one matrix.
func TestOpenRouterPrivacyRefusalSendsNothing(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		routing string
		system  string
		class   leaf.DataClassification
		want    leaf.ProviderReason
	}{
		"restricted missing pin": {
			class: leaf.DataClassificationRestricted, want: leaf.ProviderFallbackPrivacyUnenforceable,
		},
		"restricted conflicting pin": {
			routing: "[ai_openrouter.routing.provider]\nonly = [\"openrouter\"]\nallow_fallbacks = true\n",
			class:   leaf.DataClassificationRestricted, want: leaf.ProviderFallbackPrivacyUnenforceable,
		},
		"confidential refused before route resolution": {
			system: "allow_net = [\"openrouter.ai\"]\n[ai]\nprovider = \"openrouter\"\n",
			class:  leaf.DataClassificationConfidential, want: leaf.ProviderScopeDenied,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var cfg schemas.Config
			if name == "confidential refused before route resolution" {
				raw := "[system]\nroot = \".\"\nallow_net = [\"openrouter.ai\"]\n" +
					"[ai]\nprovider = \"openrouter\"\nbase_url = \"https://openrouter.ai.evil\"\n" +
					"[[security.egress.destinations]]\nid = \"openrouter\"\norigin = \"https://openrouter.ai\"\n" +
					"purposes = [\"generation\"]\nmax_classification = \"restricted\"\n"
				decoded, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
				if err != nil {
					t.Fatal(err)
				}
				cfg = decoded
			} else {
				cfg = openRouterTestConfig(t, tc.routing, tc.system)
			}
			journal, logs := &providerTestJournal{}, &logBuffer{}
			sender := &fakeProviderSender{}
			providerBroker, brokerErr := daemon.NewProviderBroker(
				openRouterTestBrokerConfig(t, cfg, journal, sender, logs),
			)
			if brokerErr != nil {
				t.Fatal(brokerErr)
			}
			call := sampleAdmittedCall()
			call.Classification = tc.class
			_, completeErr := providerBroker.Complete(t.Context(), call)
			assertProviderReason(t, completeErr, tc.want)
			if sender.count() != 0 {
				t.Fatalf("refused request reached sender %d times", sender.count())
			}
			if permits := journal.ledgerRows(t, daemon.EventEgressAllowed); len(permits) != 0 {
				t.Fatalf("refused request wrote permits: %+v", permits)
			}
			assertDeniedPayloadReason(t, journal, tc.want)
		})
	}
}

func openRouterContractRoute(model string) l0.CompatibleRoute {
	return l0.CompatibleRoute{
		Kind: l0.RouteKindOpenRouter, Profile: schemas.CompatibleProfileOpenRouter,
		ProviderID: "openrouter-" + model, Model: model,
		Endpoint: l0.OpenRouterOrigin + l0.OpenRouterChatPath, Origin: l0.OpenRouterOrigin,
		KeyEnv: "OPENROUTER_API_KEY", MaxResponseBytes: l0.OpenRouterDefaultResponseBytes,
		MaxCompletionTokens: 77, Temperature: schemas.Set(0.3),
		OpenRouterSiteName: "Exaix", OpenRouterSiteURL: "https://exaix.dev",
	}
}

func openRouterContractPlan(
	model string, routing *schemas.OpenRouterRoutingConfig,
) (l0.RouteID, l0.ProviderRoutePlan, l0.CompatibleRoute) {
	routeID := l0.RouteID{Provider: leaf.ProviderOpenRouter, Model: model}
	route := openRouterContractRoute(model)
	openRouterCfg := schemas.AIOpenRouterConfig{
		APIKeyEnv: "OPENROUTER_API_KEY", SiteName: "Exaix", SiteURL: "https://exaix.dev",
		CacheControl: true, Routing: routing,
	}
	plan := l0.ProviderRoutePlan{
		Chain: []l0.RouteID{routeID},
		Targets: map[l0.RouteID]l0.RouteTarget{routeID: {
			Provider: leaf.ProviderOpenRouter, Model: model, OpenRouter: openRouterCfg,
		}},
	}
	return routeID, plan, route
}

func decodeOpenRouterRequestBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode request body %s: %v", body, err)
	}
	return decoded
}

func contractTestMap(t *testing.T, parent map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := parent[key].(map[string]any)
	if !ok {
		t.Fatalf("%s = %#v, want object", key, parent[key])
	}
	return value
}

func contractTestSlice(t *testing.T, parent map[string]any, key string) []any {
	t.Helper()
	value, ok := parent[key].([]any)
	if !ok {
		t.Fatalf("%s = %#v, want array", key, parent[key])
	}
	return value
}

func contractTestBool(t *testing.T, parent map[string]any, key string, want bool) {
	t.Helper()
	value, ok := parent[key].(bool)
	if !ok || value != want {
		t.Fatalf("%s = %#v, want %t", key, parent[key], want)
	}
}

func assertContractForcedProvider(t *testing.T, provider map[string]any) {
	t.Helper()
	contractTestBool(t, provider, "zdr", true)
	if provider["data_collection"] != "deny" {
		t.Fatalf("data_collection = %#v, want deny", provider["data_collection"])
	}
	contractTestBool(t, provider, "allow_fallbacks", false)
}

//nolint:gocognit,gocyclo // The contract test covers every builder input and refusal path in one flow.
func TestBuildRouteRequestContract(t *testing.T) {
	t.Parallel()
	routeID, plan, route := openRouterContractPlan(
		"upstage/solar-mini4",
		&schemas.OpenRouterRoutingConfig{Provider: &schemas.OpenRouterProviderRouting{Only: []string{"target-a"}}},
	)
	cfg := openRouterTestConfig(t,
		"[ai_openrouter.routing.provider]\nonly = [\"cfg-a\"]\n", "")
	req := l0.RouteRequest{
		TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
		Prompt: "hello openrouter",
	}
	got, err := daemon.BuildRouteRequest(cfg, plan, routeID, route, req, false)
	if err != nil {
		t.Fatalf("BuildRouteRequest: %v", err)
	}
	body := decodeOpenRouterRequestBody(t, got.Body)
	if body["model"] != route.Model || body["max_tokens"] != float64(77) ||
		body["temperature"] != 0.3 {
		t.Fatalf("body model/tokens/temperature = %v %v %v", body["model"], body["max_tokens"], body["temperature"])
	}
	provider := contractTestMap(t, body, "provider")
	assertContractForcedProvider(t, provider)
	only := contractTestSlice(t, provider, "only")
	if len(only) != 1 || only[0] != "target-a" {
		t.Fatalf("route plan target config was not used: %#v", provider)
	}
	if _, hasOrder := provider["order"]; hasOrder {
		t.Fatalf("direct plan has unexpected order pin: %#v", provider)
	}

	t.Run("zero plan falls back to config and overrides", func(t *testing.T) {
		t.Parallel()
		zeroID := l0.RouteID{}
		overrideMax := int64(123)
		overrideTemp := 0.7
		overrideReq := l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter", MaxTokens: &overrideMax, Temperature: &overrideTemp,
		}
		bodyBytes, err := daemon.BuildRouteRequest(cfg, l0.ProviderRoutePlan{}, zeroID, route, overrideReq, false)
		if err != nil {
			t.Fatalf("zero plan BuildRouteRequest: %v", err)
		}
		decoded := decodeOpenRouterRequestBody(t, bodyBytes.Body)
		if decoded["max_tokens"] != float64(123) || decoded["temperature"] != 0.7 {
			t.Fatalf("override values = %v %v", decoded["max_tokens"], decoded["temperature"])
		}
		cfgProvider := contractTestMap(t, decoded, "provider")
		cfgOnly := contractTestSlice(t, cfgProvider, "only")
		if len(cfgOnly) != 1 || cfgOnly[0] != "cfg-a" {
			t.Fatalf("cfg fallback routing = %#v", cfgProvider)
		}
	})

	t.Run("round shaping fields", func(t *testing.T) {
		t.Parallel()
		schema := json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},` +
			`"required":["ok"],"additionalProperties":false}`)
		roundReq := l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter",
			Round: &l0.ProviderRoundRequest{
				Prompt: "hello openrouter", ToolChoice: "auto", ForcedToolName: "read_file",
				DisableParallel: true, Effort: "high", JSONSchema: schema,
				Tools: []l0.Tool{{
					Name: "read_file", Description: "read a file",
					Parameters: l0.ToolSchema{Type: "object", Properties: map[string]l0.ToolParameterSchema{
						"path": {Type: "string"},
					}, Required: []string{"path"}},
				}},
			},
		}
		bodyBytes, err := daemon.BuildRouteRequest(cfg, plan, routeID, route, roundReq, false)
		if err != nil {
			t.Fatalf("round BuildRouteRequest: %v", err)
		}
		decoded := decodeOpenRouterRequestBody(t, bodyBytes.Body)
		tools := contractTestSlice(t, decoded, "tools")
		if len(tools) != 1 {
			t.Fatalf("tools = %#v", tools)
		}
		choice := contractTestMap(t, decoded, "tool_choice")
		if choice["type"] != "function" {
			t.Fatalf("tool_choice = %#v", choice)
		}
		function := contractTestMap(t, choice, "function")
		if function["name"] != "read_file" {
			t.Fatalf("forced tool choice = %#v", choice)
		}
		contractTestBool(t, decoded, "parallel_tool_calls", false)
		_ = contractTestMap(t, decoded, "response_format")
		reasoning := contractTestMap(t, decoded, "reasoning")
		if reasoning["effort"] != "high" {
			t.Fatalf("reasoning = %#v", reasoning)
		}
	})

	t.Run("round replay and thinking fields", func(t *testing.T) {
		t.Parallel()
		nativeReq := l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter",
			Round: &l0.ProviderRoundRequest{
				Prompt: "hello openrouter",
				NativeConversation: &l0.NativeConversation{
					InitialPrompt: "hello openrouter", RoundInstruction: "continue",
				},
			},
		}
		bodyBytes, err := daemon.BuildRouteRequest(cfg, plan, routeID, route, nativeReq, false)
		if err != nil {
			t.Fatalf("native BuildRouteRequest: %v", err)
		}
		decoded := decodeOpenRouterRequestBody(t, bodyBytes.Body)
		messages := contractTestSlice(t, decoded, "messages")
		if len(messages) != 2 {
			t.Fatalf("native messages = %#v", messages)
		}
		priorContent := "done"
		priorReq := l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter",
			Round: &l0.ProviderRoundRequest{
				Prompt: "hello openrouter",
				PriorRound: &l0.ProviderToolRound{Assistant: l0.ProviderAssistantReplay{
					Provider: string(leaf.ProviderOpenRouter), AssistantContent: &priorContent,
				}},
			},
		}
		bodyBytes, err = daemon.BuildRouteRequest(cfg, plan, routeID, route, priorReq, false)
		if err != nil {
			t.Fatalf("prior BuildRouteRequest: %v", err)
		}
		decoded = decodeOpenRouterRequestBody(t, bodyBytes.Body)
		messages = contractTestSlice(t, decoded, "messages")
		if len(messages) != 2 {
			t.Fatalf("prior messages = %#v", messages)
		}
		assistant, ok := messages[1].(map[string]any)
		if !ok || assistant["role"] != "assistant" || assistant["content"] != "done" {
			t.Fatalf("prior assistant = %#v", messages[1])
		}

		thinking := false
		thinkingReq := l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter",
			Round:  &l0.ProviderRoundRequest{Prompt: "hello openrouter", Thinking: &thinking},
		}
		bodyBytes, err = daemon.BuildRouteRequest(cfg, plan, routeID, route, thinkingReq, false)
		if err != nil {
			t.Fatalf("thinking BuildRouteRequest: %v", err)
		}
		decoded = decodeOpenRouterRequestBody(t, bodyBytes.Body)
		reasoning := contractTestMap(t, decoded, "reasoning")
		contractTestBool(t, reasoning, "enabled", false)

		budgetModel := "qwen/qwen3.7-flash"
		budgetID, budgetPlan, budgetRoute := openRouterContractPlan(
			budgetModel,
			&schemas.OpenRouterRoutingConfig{Provider: &schemas.OpenRouterProviderRouting{Only: []string{"target-a"}}},
		)
		budget := int64(321)
		budgetReq := l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter",
			Round:  &l0.ProviderRoundRequest{Prompt: "hello openrouter", ThinkingBudget: &budget},
		}
		bodyBytes, err = daemon.BuildRouteRequest(cfg, budgetPlan, budgetID, budgetRoute, budgetReq, false)
		if err != nil {
			t.Fatalf("budget BuildRouteRequest: %v", err)
		}
		decoded = decodeOpenRouterRequestBody(t, bodyBytes.Body)
		reasoning = contractTestMap(t, decoded, "reasoning")
		if reasoning["max_tokens"] != float64(321) {
			t.Fatalf("budget reasoning = %#v", reasoning)
		}
	})

	t.Run("managed and direct privacy pins", func(t *testing.T) {
		t.Parallel()
		managedRouting := &schemas.OpenRouterRoutingConfig{Provider: &schemas.OpenRouterProviderRouting{
			Only: []string{"provider-a"}, Order: []string{"provider-a"},
		}}
		managedID, managedPlan, managedRoute := openRouterContractPlan("upstage/solar-mini4", managedRouting)
		managedReq := l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter",
		}
		bodyBytes, err := daemon.BuildRouteRequest(cfg, managedPlan, managedID, managedRoute, managedReq, true)
		if err != nil {
			t.Fatalf("managed BuildRouteRequest: %v", err)
		}
		decoded := decodeOpenRouterRequestBody(t, bodyBytes.Body)
		provider := contractTestMap(t, decoded, "provider")
		only := contractTestSlice(t, provider, "only")
		order := contractTestSlice(t, provider, "order")
		if len(only) != 1 || only[0] != "provider-a" || len(order) != 1 || order[0] != "provider-a" {
			t.Fatalf("managed pins = %#v", provider)
		}
		_, err = daemon.BuildRouteRequest(cfg, managedPlan, managedID, managedRoute, managedReq, false)
		if err != nil {
			t.Fatalf("equal singleton pins on direct call: %v", err)
		}
		_, err = daemon.BuildRouteRequest(cfg, plan, routeID, route, managedReq, true)
		if !errors.Is(err, l0.ErrOpenRouterPrivacyUnenforceable) {
			t.Fatalf("direct pin on managed hop = %v, want privacy refusal", err)
		}
	})

	t.Run("empty classification defaults internal", func(t *testing.T) {
		t.Parallel()
		plainID, plainPlan, plainRoute := openRouterContractPlan("upstage/solar-mini4", nil)
		plainReq := l0.RouteRequest{TraceID: "trace-contract", Prompt: "hello openrouter"}
		bodyBytes, err := daemon.BuildRouteRequest(cfg, plainPlan, plainID, plainRoute, plainReq, false)
		if err != nil {
			t.Fatalf("internal default BuildRouteRequest: %v", err)
		}
		decoded := decodeOpenRouterRequestBody(t, bodyBytes.Body)
		if decoded["model"] != plainRoute.Model {
			t.Fatalf("internal default model = %v", decoded["model"])
		}
		if providerValue, ok := decoded["provider"].(map[string]any); ok {
			if _, hasZDR := providerValue["zdr"]; hasZDR {
				t.Fatalf("internal default forced zdr: %#v", providerValue)
			}
		}
	})

	t.Run("refusals return unchanged", func(t *testing.T) {
		t.Parallel()
		toolID, toolPlan, toolRoute := openRouterContractPlan("nvidia/switchyard", nil)
		_, err := daemon.BuildRouteRequest(cfg, toolPlan, toolID, toolRoute, l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter",
			Round: &l0.ProviderRoundRequest{Tools: []l0.Tool{{
				Name: "read_file", Parameters: l0.ToolSchema{Type: "object"},
			}}},
		}, false)
		if !errors.Is(err, l0.ErrOpenRouterToolsUnsupported) {
			t.Fatalf("tool refusal = %v, want ErrOpenRouterToolsUnsupported", err)
		}
		body, err := daemon.BuildRouteRequest(cfg, plan, routeID, route, l0.RouteRequest{
			TraceID: "trace-contract", Classification: leaf.DataClassificationRestricted,
			Prompt: "hello openrouter",
		}, false)
		if err != nil || len(body.Body) == 0 {
			t.Fatalf("valid direct request = (%d bytes, %v)", len(body.Body), err)
		}
		badCfg := schemas.Config{ProviderOptions: map[string]schemas.Value{
			"openrouter": {Kind: schemas.KindString, Text: "bad"},
		}}
		_, err = daemon.BuildRouteRequest(badCfg, l0.ProviderRoutePlan{}, l0.RouteID{}, route, l0.RouteRequest{
			TraceID: "trace-contract", Prompt: "hello openrouter",
		}, false)
		if err == nil || errors.Is(err, l0.ErrOpenRouterPrivacyUnenforceable) {
			t.Fatalf("decode error = %v, want unchanged config decode error", err)
		}
	})
}

func openRouterAuthorizeConfig(t *testing.T, profile, host string) string {
	t.Helper()
	if profile == "local-test" {
		return "[system]\nroot = \".\"\nallow_net = [\"127.0.0.1:43210\"]\n[ai]\nprovider = \"openai-chat\"\n" +
			"[ai.compatible]\nprofile = \"local-test\"\nendpoint = \"http://127.0.0.1:43210/v1/chat/completions\"\n" +
			"allow_insecure_loopback = true\n" +
			"[[security.egress.destinations]]\nid = \"fixture\"\norigin = \"http://127.0.0.1:43210\"\n" +
			"purposes = [\"generation\"]\nmax_classification = \"internal\"\n"
	}
	if profile == "openrouter" {
		return "[system]\nroot = \".\"\nallow_net = [\"openrouter.ai\"]\n[ai]\nprovider = \"openrouter\"\n" +
			"[ai_openrouter]\napi_key_env = \"OPENROUTER_API_KEY\"\n" +
			"[[security.egress.destinations]]\nid = \"openrouter\"\norigin = \"https://openrouter.ai\"\n" +
			"purposes = [\"generation\"]\nmax_classification = \"internal\"\n"
	}
	return "[system]\nroot = \".\"\nallow_net = [\"" + host + "\"]\n[ai]\nprovider = \"openai-chat\"\n" +
		"[ai.compatible]\nprofile = \"" + profile + "\"\n" +
		"[[security.egress.destinations]]\nid = \"" + profile + "\"\norigin = \"https://" + host + "\"\n" +
		"purposes = [\"generation\"]\nmax_classification = \"internal\"\n"
}

//nolint:gocognit,gocyclo // The test covers every decoded route profile, broker identity and concurrent permits.
func TestOpenRouterAuthorizesWithSelection(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		profile        string
		host           string
		keyEnv         string
		wantProviderID string
		paid           bool
	}{
		"local-test": {
			profile: "local-test", keyEnv: "EXA_COMPAT_TEST_API_KEY",
			wantProviderID: "openai-chat-compat-fixture-v1",
		},
		"deepseek": {
			profile: "deepseek", host: "api.deepseek.com", keyEnv: "DEEPSEEK_API_KEY",
			wantProviderID: "openai-chat-deepseek-flash", paid: true,
		},
		"openai-chat": {
			profile: "openai", host: "api.openai.com", keyEnv: "OPENAI_API_KEY",
			wantProviderID: "openai-chat-gpt-6-luna", paid: true,
		},
		"openrouter": {
			profile: "openrouter", host: "openrouter.ai", keyEnv: "OPENROUTER_API_KEY",
			wantProviderID: "openrouter-openai/gpt-4o-mini", paid: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := openRouterAuthorizeConfig(t, tc.profile, tc.host)
			cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			journal := &providerTestJournal{}
			sender := &fakeProviderSender{onSend: func(
				context.Context, broker.EgressPermit,
			) (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
					Reason: leaf.ProviderCredentialMissing, Stage: daemon.ProviderSendStagePolicy,
				}
			}}
			base := openRouterTestBrokerConfig(t, cfg, journal, sender, &logBuffer{})
			provider, err := daemon.NewProviderBroker(base)
			if err != nil {
				t.Fatal(err)
			}
			_, err = provider.Complete(t.Context(), sampleAdmittedCall())
			assertProviderReason(t, err, leaf.ProviderCredentialMissing)
			if sender.count() != 1 {
				t.Fatalf("sender calls = %d, want 1", sender.count())
			}
			permit := sender.permits[0]
			if !permit.Valid() || permit.Ordinal() != 1 || permit.CredentialRef() != tc.keyEnv ||
				permit.Route().ProviderID != tc.wantProviderID || permit.Route().Kind == "" {
				t.Fatalf("permit = %+v, route=%+v", permit, permit.Route())
			}
			if tc.paid {
				permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
				if len(permits) != 1 || permits[0].Billing != l0.PaidBilling ||
					permits[0].Ordinal != 1 || permits[0].EstimateNUSD == nil {
					t.Fatalf("paid permit row = %+v", permits)
				}
			}
			if tc.profile == "openrouter" {
				secondJournal := &providerTestJournal{}
				secondSender := &fakeProviderSender{}
				secondCfg := openRouterTestBrokerConfig(t, cfg, secondJournal, secondSender, &logBuffer{})
				second, err := daemon.NewProviderBroker(secondCfg)
				if err != nil {
					t.Fatal(err)
				}
				_, err = second.Complete(t.Context(), otherwiseSameCall())
				if err != nil {
					t.Fatal(err)
				}
				if secondSender.permits[0].Route().ProviderID != tc.wantProviderID ||
					secondSender.permits[0].Route().Endpoint != l0.OpenRouterOrigin+l0.OpenRouterChatPath {
					t.Fatalf("new broker route = %+v", secondSender.permits[0].Route())
				}
			}
			if tc.profile == "openrouter" {
				concurrentJournal := &providerTestJournal{}
				concurrentSender := &fakeProviderSender{onSend: func(
					context.Context, broker.EgressPermit,
				) (daemon.ProviderHTTPResult, error) {
					return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
						Reason: leaf.ProviderCredentialMissing, Stage: daemon.ProviderSendStagePolicy,
					}
				}}
				concurrentCfg := openRouterTestBrokerConfig(
					t, cfg, concurrentJournal, concurrentSender, &logBuffer{},
				)
				concurrent, err := daemon.NewProviderBroker(concurrentCfg)
				if err != nil {
					t.Fatal(err)
				}
				var wg sync.WaitGroup
				for i := range 2 {
					call := sampleAdmittedCall()
					call.AttemptID = fmt.Sprintf("attempt-%d", i)
					call.TraceID = fmt.Sprintf("trace-%d", i)
					wg.Go(func() {
						_, _ = concurrent.Complete(t.Context(), call)
					})
				}
				wg.Wait()
				concurrentSender.mu.Lock()
				permits := slices.Clone(concurrentSender.permits)
				concurrentSender.mu.Unlock()
				if len(permits) != 2 || permits[0].AttemptID() == permits[1].AttemptID() ||
					permits[0].TraceID() == permits[1].TraceID() {
					t.Fatalf("concurrent permits = %+v", permits)
				}
			}
		})
	}
}

func openRouterMappingBroker(
	t *testing.T, cfg schemas.Config, journal *providerTestJournal,
	sender *fakeProviderSender, logs *logBuffer,
) daemon.ProviderBroker {
	t.Helper()
	provider, err := daemon.NewProviderBroker(openRouterTestBrokerConfig(t, cfg, journal, sender, logs))
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}
	return provider
}

func openRouterModelConfig(t *testing.T, model string) schemas.Config {
	t.Helper()
	raw := fmt.Sprintf(`[system]
root = "."
allow_net = ["openrouter.ai"]

[ai]
provider = "openrouter"
model = %q

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[rate_limiting]
max_cost_per_day = 10

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
`, model)
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

func openRouterInternalRound(includeTools bool) daemon.AdmittedRound {
	request := l0.ProviderRoundRequest{Prompt: "plan the work"}
	if includeTools {
		request.Tools = []l0.Tool{{
			Name: "read_file", Description: "Read a file.",
			Parameters: l0.ToolSchema{
				Type: "object", Properties: map[string]l0.ToolParameterSchema{
					"path": {Type: "string"},
				}, Required: []string{"path"},
			},
		}}
		request.ToolChoice = "auto"
	}
	return daemon.AdmittedRound{
		AttemptID: "attempt-openrouter-round", TraceID: "trace-openrouter-round",
		Mode: attempt.WorkerModeSandboxed, Task: daemon.AttemptTaskPlan,
		Classification: leaf.DataClassificationInternal, Request: request,
	}
}

//nolint:gocognit,gocyclo // The mapping test asserts the status rows, retry counts and journal hygiene together.
func TestOpenRouterErrorMappingWired(t *testing.T) {
	t.Parallel()
	const secretSentinel = "OPENROUTER-ERROR-SECRET-SENTINEL"
	errorBody := func(status int, message, metadata string) string {
		if metadata == "" {
			return fmt.Sprintf(`{"error":{"code":%d,"message":%q}}`, status, message)
		}
		return fmt.Sprintf(`{"error":{"code":%d,"message":%q,"metadata":%s}}`, status, message, metadata)
	}
	cases := []struct {
		name          string
		status        int
		body          string
		wantReason    leaf.ProviderReason
		wantSends     int
		wantRetryable bool
		wantClass     l0.OpenRouterFailureClass
		failureRetry  bool
	}{
		{
			"400", 400, errorBody(400, "bad "+secretSentinel, ""), leaf.ProviderErrorReason, 1,
			false, l0.OpenRouterFailureNotCounted, false,
		},
		{
			"401", 401, errorBody(401, "unauthorized "+secretSentinel, ""), leaf.ProviderAuthFailed, 1,
			false, l0.OpenRouterFailureOpenNow, false,
		},
		{
			"402", 402, errorBody(402, "credits "+secretSentinel, ""), leaf.ProviderBillingFailed, 1,
			false, l0.OpenRouterFailureOpenNow, false,
		},
		{
			"403 guardrail", 403, errorBody(403, "flagged "+secretSentinel, `{"reasons":["violence"]}`),
			leaf.ProviderModerationBlocked, 1, false, l0.OpenRouterFailureNotCounted, false,
		},
		{
			"403 billing", 403, errorBody(403, "budget "+secretSentinel, `{"limit_source":"key_limit"}`),
			leaf.ProviderBillingFailed, 1, false, l0.OpenRouterFailureOpenNow, false,
		},
		{
			"403 auth", 403, errorBody(403, "forbidden "+secretSentinel, ""), leaf.ProviderAuthFailed, 1,
			false, l0.OpenRouterFailureOpenNow, false,
		},
		{
			"404 routing", 404, errorBody(404, "No endpoints found "+secretSentinel, ""),
			leaf.ProviderErrorReason, 1, false, l0.OpenRouterFailureNotCounted, false,
		},
		{
			"408", 408, errorBody(408, "timeout "+secretSentinel, ""), leaf.ProviderErrorReason, 1,
			false, l0.OpenRouterFailureCountedFailure, false,
		},
		{
			"413", 413, errorBody(413, "too large "+secretSentinel, ""), leaf.ProviderErrorReason, 1,
			false, l0.OpenRouterFailureNotCounted, false,
		},
		{
			"429", 429, errorBody(429, "slow "+secretSentinel, ""), leaf.ProviderErrorReason, 3,
			true, l0.OpenRouterFailureCooldown, true,
		},
		{
			"500", 500, errorBody(500, "down "+secretSentinel, ""), leaf.ProviderOutcomeUnknown, 1,
			false, l0.OpenRouterFailureCountedFailure, false,
		},
		{
			"502", 502, errorBody(502, "gateway "+secretSentinel, ""), leaf.ProviderOutcomeUnknown, 1,
			false, l0.OpenRouterFailureCountedFailure, false,
		},
		{
			"503 routing", 503,
			errorBody(503, "No endpoints found "+secretSentinel, `{"failed_routing_step":"Filter"}`),
			leaf.ProviderErrorReason, 3, true, l0.OpenRouterFailureNotCounted, true,
		},
		{
			"503 generic", 503, errorBody(503, "unavailable "+secretSentinel, ""), leaf.ProviderOutcomeUnknown, 1,
			false, l0.OpenRouterFailureCountedFailure, false,
		},
		{
			"504", 504, errorBody(504, "gateway timeout "+secretSentinel, ""), leaf.ProviderOutcomeUnknown, 1,
			false, l0.OpenRouterFailureCountedFailure, false,
		},
	}
	cfg := openRouterTestConfig(t, "", "allow_net = [\"openrouter.ai\"]\n")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := []byte(tc.body)
			decision := daemon.RetryDecisionForRoute(l0.RouteKindOpenRouter, tc.status, 0, body, nil)
			if decision.Class != tc.wantClass || decision.Reason != tc.wantReason ||
				decision.FailureRetryable != tc.failureRetry {
				t.Fatalf("decision = %+v", decision)
			}
			journal := &providerTestJournal{}
			logs := &logBuffer{}
			sender := &fakeProviderSender{onSend: func(
				context.Context, broker.EgressPermit,
			) (daemon.ProviderHTTPResult, error) {
				return daemon.ProviderHTTPResult{
					StatusCode: tc.status, RawErrorBody: body, Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			}}
			provider := openRouterMappingBroker(t, cfg, journal, sender, logs)
			_, err := provider.Complete(t.Context(), sampleAdmittedCall())
			assertProviderReason(t, err, tc.wantReason)
			if sender.count() != tc.wantSends {
				t.Fatalf("sends = %d, want %d", sender.count(), tc.wantSends)
			}
			permits := journal.ledgerRows(t, daemon.EventEgressAllowed)
			if len(permits) != tc.wantSends {
				t.Fatalf("permits = %d, want %d", len(permits), tc.wantSends)
			}
			if tc.wantRetryable != decision.Retryable {
				t.Fatalf("retryable = %t, want %t", decision.Retryable, tc.wantRetryable)
			}
			assertJournalHasNoSecret(t, journal, secretSentinel)
			if strings.Contains(logs.String(), secretSentinel) {
				t.Fatalf("secret leaked into logs: %s", logs.String())
			}
		})
	}
	t.Run("post-write response_invalid envelope maps to response_invalid", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{onSendRound: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			return daemon.ProviderRoundHTTPResult{}, &daemon.ProviderSendError{
				Reason: leaf.ProviderResponseInvalid, Stage: daemon.ProviderSendStagePostWrite,
				WriteMayHaveBegun: true,
			}
		}}
		provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
		_, err := provider.CompleteRound(t.Context(), openRouterInternalRound(false))
		assertProviderReason(t, err, leaf.ProviderResponseInvalid)
		if sender.count() != 1 || !slices.Contains(journal.actions(), l0.CompatibleCallFailed) {
			t.Fatalf("sends = %d, actions = %v", sender.count(), journal.actions())
		}
	})
	t.Run("native refusal finish reason is preserved", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{onSendRound: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			return daemon.ProviderRoundHTTPResult{
				StatusCode: providerTestStatusOK, Stage: daemon.ProviderSendStagePostWrite,
				Result: l0.CompatibleChatToolRoundResult{
					Model: "openai/gpt-4o-mini", FinishReason: "refusal",
				},
			}, nil
		}}
		provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
		response, err := provider.CompleteRound(t.Context(), openRouterInternalRound(false))
		if err != nil || response.FinishReason != "refusal" {
			t.Fatalf("refusal response = %+v, %v", response, err)
		}
		if sender.count() != 1 || slices.Contains(journal.actions(), l0.CompatibleCallFailed) {
			t.Fatalf("sends = %d, actions = %v", sender.count(), journal.actions())
		}
	})
}

//nolint:gocognit,gocyclo // The retry matrix checks the first and second routing refusal in one flow.
func TestOpenRouterForcedToolChoiceBrokerRetry(t *testing.T) {
	t.Parallel()
	cfg := openRouterTestConfig(t, "", "allow_net = [\"openrouter.ai\"]\n")
	refusalBody := openRouterErrorBody(404, "No endpoints found.", "")
	forcedRound := func() daemon.AdmittedRound {
		round := openRouterInternalRound(true)
		round.Request.ToolChoice = ""
		round.Request.ForcedToolName = "read_file"
		return round
	}
	successRound := func() daemon.ProviderRoundHTTPResult {
		content := "done"
		return daemon.ProviderRoundHTTPResult{
			StatusCode: providerTestStatusOK, Stage: daemon.ProviderSendStagePostWrite,
			Result: l0.CompatibleChatToolRoundResult{
				Model: "openai/gpt-4o-mini", Content: &content, FinishReason: leaf.ProviderFinishStop,
			},
		}
	}
	t.Run("first refusal retries once with auto", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		var bodies [][]byte
		sender := &fakeProviderSender{onSendRound: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			bodies = append(bodies, slices.Clone(permit.Body()))
			if permit.Ordinal() == 1 {
				return daemon.ProviderRoundHTTPResult{
					StatusCode: 404, RawErrorBody: refusalBody, Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			}
			return successRound(), nil
		}}
		provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
		response, err := provider.CompleteRound(t.Context(), forcedRound())
		if err != nil || response.Content != "done" {
			t.Fatalf("CompleteRound = %+v, %v", response, err)
		}
		if sender.count() != 2 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 2 ||
			!slices.Equal(allowedOrdinals(t, journal), []int{1, 2}) {
			t.Fatalf("sends = %d, ordinals = %v", sender.count(), allowedOrdinals(t, journal))
		}
		if len(bodies) != 2 {
			t.Fatalf("bodies = %d, want 2", len(bodies))
		}
		first := decodeOpenRouterRequestBody(t, bodies[0])
		choice := contractTestMap(t, first, "tool_choice")
		if choice["type"] != "function" {
			t.Fatalf("first tool_choice = %#v", choice)
		}
		if contractTestMap(t, choice, "function")["name"] != "read_file" {
			t.Fatalf("first tool_choice = %#v", choice)
		}
		second := decodeOpenRouterRequestBody(t, bodies[1])
		if second["tool_choice"] != "auto" {
			t.Fatalf("second tool_choice = %#v, want auto", second["tool_choice"])
		}
		if tools := contractTestSlice(t, second, "tools"); len(tools) != 1 {
			t.Fatalf("second tools = %#v, want one", tools)
		}
	})
	t.Run("second refusal propagates after two sends", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{onSendRound: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			return daemon.ProviderRoundHTTPResult{
				StatusCode: 404, RawErrorBody: refusalBody, Stage: daemon.ProviderSendStagePostWrite,
			}, nil
		}}
		provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
		_, err := provider.CompleteRound(t.Context(), forcedRound())
		assertProviderReason(t, err, leaf.ProviderErrorReason)
		if sender.count() != 2 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 2 ||
			!slices.Equal(allowedOrdinals(t, journal), []int{1, 2}) {
			t.Fatalf("sends = %d, ordinals = %v", sender.count(), allowedOrdinals(t, journal))
		}
		if !slices.Contains(journal.actions(), l0.CompatibleCallFailed) {
			t.Fatalf("actions = %v, want failed call", journal.actions())
		}
	})
}

//nolint:gocognit,gocyclo // The structured matrix checks refusal retry, propagation and validation together.
func TestOpenRouterStructuredRoundRetryAndValidation(t *testing.T) {
	t.Parallel()
	cfg := openRouterTestConfig(t, "", "allow_net = [\"openrouter.ai\"]\n")
	schema := json.RawMessage(`{"type":"object","properties":{"files":{"type":"array",` +
		`"items":{"type":"string"}},"count":{"type":"integer"}},"required":["files","count"],` +
		`"additionalProperties":false}`)
	refusalBody := openRouterErrorBody(404, "No endpoints found.", "")
	structuredRound := func() daemon.AdmittedRound {
		round := openRouterInternalRound(false)
		round.Request.JSONSchema = schema
		return round
	}
	okReply := func(content string) daemon.ProviderRoundHTTPResult {
		return daemon.ProviderRoundHTTPResult{
			StatusCode: providerTestStatusOK, Stage: daemon.ProviderSendStagePostWrite,
			Result: l0.CompatibleChatToolRoundResult{
				Model: "openai/gpt-4o-mini", Content: &content, FinishReason: leaf.ProviderFinishStop,
			},
		}
	}
	t.Run("json schema refusal retries with json object and validates", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		var bodies [][]byte
		sender := &fakeProviderSender{onSendRound: func(
			_ context.Context, permit broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			bodies = append(bodies, slices.Clone(permit.Body()))
			if permit.Ordinal() == 1 {
				return daemon.ProviderRoundHTTPResult{
					StatusCode: 404, RawErrorBody: refusalBody, Stage: daemon.ProviderSendStagePostWrite,
				}, nil
			}
			return okReply(`{"files":["a.txt"],"count":1}`), nil
		}}
		provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
		response, err := provider.CompleteRound(t.Context(), structuredRound())
		if err != nil || response.Content != `{"files":["a.txt"],"count":1}` {
			t.Fatalf("CompleteRound = %+v, %v", response, err)
		}
		if sender.count() != 2 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 2 ||
			!slices.Equal(allowedOrdinals(t, journal), []int{1, 2}) {
			t.Fatalf("sends = %d, ordinals = %v", sender.count(), allowedOrdinals(t, journal))
		}
		if len(bodies) != 2 {
			t.Fatalf("bodies = %d, want 2", len(bodies))
		}
		first := decodeOpenRouterRequestBody(t, bodies[0])
		if contractTestMap(t, first, "response_format")["type"] != "json_schema" {
			t.Fatalf("first response_format = %#v", first["response_format"])
		}
		second := decodeOpenRouterRequestBody(t, bodies[1])
		if contractTestMap(t, second, "response_format")["type"] != "json_object" {
			t.Fatalf("second response_format = %#v", second["response_format"])
		}
		messages := contractTestSlice(t, second, "messages")
		firstMessage, ok := messages[0].(map[string]any)
		if !ok {
			t.Fatalf("first message = %#v, want object", messages[0])
		}
		text, ok := firstMessage["content"].(string)
		if !ok || !strings.HasPrefix(text, "plan the work\n\n") ||
			!strings.Contains(text, "JSON schema: ") {
			t.Fatalf("second prompt = %#v", firstMessage["content"])
		}
	})
	t.Run("second refusal propagates after two sends", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{onSendRound: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			return daemon.ProviderRoundHTTPResult{
				StatusCode: 404, RawErrorBody: refusalBody, Stage: daemon.ProviderSendStagePostWrite,
			}, nil
		}}
		provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
		_, err := provider.CompleteRound(t.Context(), structuredRound())
		assertProviderReason(t, err, leaf.ProviderErrorReason)
		if sender.count() != 2 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 2 ||
			!slices.Equal(allowedOrdinals(t, journal), []int{1, 2}) {
			t.Fatalf("sends = %d, ordinals = %v", sender.count(), allowedOrdinals(t, journal))
		}
		if !slices.Contains(journal.actions(), l0.CompatibleCallFailed) {
			t.Fatalf("actions = %v, want failed call", journal.actions())
		}
	})
	t.Run("invalid structured reply fails response_invalid", func(t *testing.T) {
		t.Parallel()
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{onSendRound: func(
			context.Context, broker.EgressPermit,
		) (daemon.ProviderRoundHTTPResult, error) {
			return okReply(`{"files":["a`), nil
		}}
		provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
		_, err := provider.CompleteRound(t.Context(), structuredRound())
		assertProviderReason(t, err, leaf.ProviderResponseInvalid)
		if sender.count() != 1 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 1 {
			t.Fatalf("sends = %d, permits = %d, want 1 and 1", sender.count(),
				len(journal.ledgerRows(t, daemon.EventEgressAllowed)))
		}
		failed := journal.recordFor(t, l0.CompatibleCallFailed)
		if !strings.Contains(failed.Payload, `"error":"response_invalid"`) {
			t.Fatalf("failed payload = %s, want response_invalid", failed.Payload)
		}
	})
}

func assertJournalHasNoSecret(t *testing.T, journal *providerTestJournal, secret string) {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	for _, record := range journal.records {
		if strings.Contains(record.Payload, secret) {
			t.Fatalf("journal row %s leaked secret: %s", record.ActionType, record.Payload)
		}
	}
}

//nolint:gocognit // The tool matrix checks refusal, permitted entries and codec fallbacks together.
func TestOpenRouterToolRequestRefusedBeforePermit(t *testing.T) {
	t.Parallel()
	t.Run("lacking tools capability refuses before permit", func(t *testing.T) {
		t.Parallel()
		cfg := openRouterModelConfig(t, "nvidia/switchyard")
		journal := &providerTestJournal{}
		sender := &fakeProviderSender{
			onSendRound: func(context.Context, broker.EgressPermit) (daemon.ProviderRoundHTTPResult, error) {
				return daemon.ProviderRoundHTTPResult{}, errors.New("unexpected send")
			},
		}
		provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
		_, err := provider.CompleteRound(t.Context(), openRouterInternalRound(true))
		assertProviderReason(t, err, leaf.ProviderUnsupportedCallOption)
		if sender.count() != 0 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 0 {
			t.Fatalf("refused tool request sent %d requests", sender.count())
		}
		assertDeniedPayloadReason(t, journal, leaf.ProviderUnsupportedCallOption)
	})
	t.Run("tools entry and no-tools requests proceed through one permit", func(t *testing.T) {
		t.Parallel()
		cfg := openRouterTestConfig(t, "", "allow_net = [\"openrouter.ai\"]\n")
		for _, includeTools := range []bool{true, false} {
			name := "no tools"
			if includeTools {
				name = "tools entry with tools"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				journal := &providerTestJournal{}
				sender := &fakeProviderSender{onSendRound: func(
					_ context.Context, _ broker.EgressPermit,
				) (daemon.ProviderRoundHTTPResult, error) {
					content := "done"
					return daemon.ProviderRoundHTTPResult{
						StatusCode: providerTestStatusOK, Stage: daemon.ProviderSendStagePostWrite,
						Result: l0.CompatibleChatToolRoundResult{
							Model: "openai/gpt-4o-mini", Content: &content,
							FinishReason: leaf.ProviderFinishStop,
						},
					}, nil
				}}
				provider := openRouterMappingBroker(t, cfg, journal, sender, &logBuffer{})
				_, err := provider.CompleteRound(t.Context(), openRouterInternalRound(includeTools))
				if err != nil {
					t.Fatalf("CompleteRound: %v", err)
				}
				if sender.count() != 1 || len(journal.ledgerRows(t, daemon.EventEgressAllowed)) != 1 {
					t.Fatalf("sends = %d, permits = %d", sender.count(),
						len(journal.ledgerRows(t, daemon.EventEgressAllowed)))
				}
			})
		}
	})
	t.Run("absent capability and no-tools lacking entry encode normally", func(t *testing.T) {
		t.Parallel()
		tool := l0.Tool{Name: "read_file", Parameters: l0.ToolSchema{Type: "object"}}
		for _, tc := range []struct {
			name  string
			model string
			tools []l0.Tool
		}{
			{"absent capability", "vendor/absent", []l0.Tool{tool}},
			{"no tools on lacking entry", "nvidia/switchyard", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				body, err := l0.EncodeOpenRouterRequest(l0.OpenRouterRequest{
					Model: tc.model, Prompt: "plan", Tools: tc.tools,
					Classification: leaf.DataClassificationInternal,
				})
				if err != nil || len(body.Body) == 0 {
					t.Fatalf("EncodeOpenRouterRequest = (%d bytes, %v)", len(body.Body), err)
				}
			})
		}
	})
}
