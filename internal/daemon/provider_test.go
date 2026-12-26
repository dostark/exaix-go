package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
	onSend      func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error)
	onSendRound func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderRoundHTTPResult, error)
}

func (s *fakeProviderSender) Send(
	ctx context.Context, permit broker.EgressPermit,
) (daemon.ProviderHTTPResult, error) {
	s.mu.Lock()
	s.permits = append(s.permits, permit)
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

func (s *fakeProviderSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.permits)
}

func validProviderConfig(
	journal daemon.Journal, sender daemon.ProviderSender, logs *logBuffer,
) daemon.ProviderConfig {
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
			now = now.Add(25 * time.Millisecond)
			return now
		},
		NewID: func() (string, error) {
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
