package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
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

const (
	mockRoutePrompt  = "Implement the login page with tests."
	mockRouteTraceID = "trace-1"
)

// mockRouteOptions holds the fixtures, the wait and the logger of one test mock route.
type mockRouteOptions struct {
	fixtures []l0.MockFixture
	wait     func(ctx context.Context, delay time.Duration) error
	sender   daemon.ProviderSender
	logger   *slog.Logger
}

func TestSelectedProviderConfigRequiresCompatibleSettings(t *testing.T) {
	selection := l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat, Model: "deepseek-v4-pro"}
	cfg := schemas.Config{AI: &schemas.AiConfig{Provider: string(leaf.ProviderAnthropic)}}
	if got := daemon.SelectedProviderConfig(cfg, selection); got.AI != cfg.AI {
		t.Fatal("selection replaced an AI configuration without compatible settings")
	}
	cfg.AI.Compatible = &schemas.CompatibleChatOverride{Model: schemas.Set("deepseek-flash")}
	got := daemon.SelectedProviderConfig(cfg, selection)
	if got.AI.Provider != string(selection.Provider) || got.AI.Model != schemas.Set(selection.Model) ||
		got.AI.Compatible.Model != schemas.Set(selection.Model) {
		t.Fatal("the remote route did not receive the selected provider and model")
	}
	if cfg.AI.Provider != string(leaf.ProviderAnthropic) || !cfg.AI.Model.IsAbsent() ||
		cfg.AI.Compatible.Model != schemas.Set("deepseek-flash") {
		t.Fatal("applying the selection changed the caller's configuration")
	}
}

func newMockRoute(
	t *testing.T, journal daemon.Journal, mockConfig schemas.MockConfig, opts mockRouteOptions,
) daemon.ProviderBroker {
	t.Helper()
	selection, err := l0.ResolveProviderSelection(&schemas.AiConfig{Mock: &mockConfig}, l0.SelectionEnv{})
	if err != nil {
		t.Fatal(err)
	}
	mock, err := l0.NewMockProvider(selection.Mock, opts.fixtures, l0.DefaultMockResponses())
	if err != nil {
		t.Fatal(err)
	}
	var ids atomic.Int64
	route, err := daemon.NewSelectedProviderBroker(selection, mock, daemon.ProviderConfig{
		Sender:  opts.sender,
		Journal: journal,
		Clock:   func() time.Time { return time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC) },
		Wait:    opts.wait,
		Logger:  opts.logger,
		NewID:   func() (string, error) { return fmt.Sprintf("row-%d", ids.Add(1)), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return route
}

func mockRouteCall(prompt string, site *attempt.CallSite) daemon.AdmittedCompletion {
	return daemon.AdmittedCompletion{
		AttemptID: "attempt-1", TraceID: mockRouteTraceID, Mode: attempt.WorkerModeSandboxed, Prompt: prompt,
		CallSite: site,
	}
}

func TestMockPatternRouteJournalsCallRows(t *testing.T) {
	journal := &providerTestJournal{}
	route := newMockRoute(t, journal, schemas.MockConfig{Strategy: leaf.MockStrategyPattern}, mockRouteOptions{})
	completion, err := route.Complete(context.Background(), mockRouteCall(mockRoutePrompt, nil))
	if err != nil {
		t.Fatal(err)
	}
	reference, err := l0.NewMockProvider(l0.MockSettings{Strategy: leaf.MockStrategyPattern}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := reference.Reply(l0.MockRequest{Prompt: mockRoutePrompt})
	if err != nil {
		t.Fatal(err)
	}
	if completion != (attempt.ProviderCompletion{
		Model: reply.Model, Content: reply.Content, FinishReason: leaf.ProviderFinishStop,
	}) {
		t.Fatalf("completion = %+v", completion)
	}
	assertMockRouteRows(t, journal, reply)
}

// assertMockRouteRows checks the action, target, trace, payload and token columns of the three kept rows.
func assertMockRouteRows(t *testing.T, journal *providerTestJournal, reply l0.MockReply) {
	t.Helper()
	const providerID = "mock-pattern-mock-model"
	want := []struct {
		action  string
		payload any
		tokens  [2]int64
	}{
		{l0.CompatibleCallStarted, l0.BuildMockCallStarted(providerID, mockRoutePrompt, mockRouteTraceID), [2]int64{}},
		{
			l0.CompatibleCallCompleted, l0.BuildMockCallCompleted(providerID, reply, mockRouteTraceID, 0),
			[2]int64{reply.Usage.PromptTokens, reply.Usage.CompletionTokens},
		},
		{l0.CompatibleUsageRecorded, l0.BuildMockUsage(providerID, reply), [2]int64{}},
	}
	if len(journal.records) != len(want) {
		t.Fatalf("journal actions = %v, want %d rows", journal.actions(), len(want))
	}
	for index, row := range journal.records {
		encoded, err := json.Marshal(want[index].payload)
		if err != nil {
			t.Fatal(err)
		}
		if row.ActionType != want[index].action || row.Target == nil || *row.Target != providerID ||
			row.TraceID != mockRouteTraceID || row.Payload != string(encoded) ||
			[2]int64{row.PromptTokens, row.CompletionTokens} != want[index].tokens {
			t.Fatalf("row %d = %+v, want %s %s", index, row, want[index].action, encoded)
		}
	}
	if completed := journal.recordFor(t, l0.CompatibleCallCompleted); completed.CostUSD != nil {
		t.Fatalf("mock completion cost column = %v, want null", *completed.CostUSD)
	}
}

func TestMockRouteAnswersEveryStrategy(t *testing.T) {
	var waited []time.Duration
	wait := func(ctx context.Context, delay time.Duration) error {
		waited = append(waited, delay)
		return ctx.Err()
	}
	for name, tc := range map[string]struct {
		config  schemas.MockConfig
		content string
		reason  leaf.ProviderReason
	}{
		"scripted": {config: schemas.MockConfig{Strategy: leaf.MockStrategyScripted}, content: "Default mock response"},
		"slow": {
			config:  schemas.MockConfig{Strategy: leaf.MockStrategySlow, DelayMs: schemas.Set[float64](7)},
			content: "Default mock response",
		},
		"failing":  {config: schemas.MockConfig{Strategy: leaf.MockStrategyFailing}, reason: leaf.ProviderErrorReason},
		"recorded": {config: schemas.MockConfig{Strategy: leaf.MockStrategyRecorded}, content: "Hello"},
	} {
		t.Run(name, func(t *testing.T) {
			journal := &providerTestJournal{}
			route := newMockRoute(t, journal, tc.config, mockRouteOptions{wait: wait})
			completion, err := route.Complete(context.Background(), mockRouteCall("Hello there.", nil))
			if tc.reason != "" {
				assertProviderReason(t, err, tc.reason)
				journal.recordFor(t, l0.CompatibleCallFailed)
				return
			}
			if err != nil || (tc.content != "Hello" && completion.Content != tc.content) {
				t.Fatalf("completion = %+v, %v", completion, err)
			}
		})
	}
	if !slices.Equal(waited, []time.Duration{7 * time.Millisecond}) {
		t.Fatalf("waits = %v, want only the slow delay", waited)
	}
}

// TestMockRouteNeverCallsTransportOrCredential gives a mock selection a full remote config and a sender.
// The sender holds the credential resolver, so a call to it fails the test.
func TestMockRouteNeverCallsTransportOrCredential(t *testing.T) {
	journal := &providerTestJournal{}
	onSend := func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		t.Error("the mock route called the sender")
		return daemon.ProviderHTTPResult{}, errJournalDown
	}
	sender := &fakeProviderSender{onSend: onSend}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	selection, err := l0.ResolveProviderSelection(&schemas.AiConfig{}, l0.SelectionEnv{
		Provider: schemas.Set(string(leaf.ProviderMock)),
	})
	if err != nil {
		t.Fatal(err)
	}
	mock, err := l0.NewMockProvider(selection.Mock, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	route, err := daemon.NewSelectedProviderBroker(selection, mock, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = route.Complete(context.Background(), sampleAdmittedCall()); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 0 || slices.Contains(journal.actions(), daemon.EventEgressAllowed) {
		t.Fatalf("sends = %d, actions = %v", sender.count(), journal.actions())
	}
	_, err = daemon.NewSelectedProviderBroker(selection, nil, cfg)
	if !errors.Is(err, daemon.ErrInvalidProviderConfig) {
		t.Fatalf("mock selection without a mock: %v", err)
	}
}

// TestMockRouteJournalsKeptRows replays a drifted call site twice: once with a cost and once with a recorded failure.
func TestMockRouteJournalsKeptRows(t *testing.T) {
	cost := 0.25
	site := attempt.CallSite{ScenarioID: "smoke", StepID: "plan", CallIndex: 0}
	failing := attempt.CallSite{ScenarioID: "smoke", StepID: "plan", CallIndex: 1}
	const stale = "0000000000000000"
	first := l0.CallSite{ScenarioID: "smoke", StepID: "plan"}
	second := l0.CallSite{ScenarioID: "smoke", StepID: "plan", CallIndex: 1}
	fixtures := []l0.MockFixture{
		{PromptHash: stale, Response: "recorded", CostUSD: &cost, CallSite: &first},
		{PromptHash: stale, Error: "rate limited", CallSite: &second},
	}
	config := schemas.MockConfig{Strategy: leaf.MockStrategyRecorded, FixturesDir: schemas.Set("fixtures")}
	journal := &providerTestJournal{}
	route := newMockRoute(t, journal, config, mockRouteOptions{fixtures: fixtures})
	completion, err := route.Complete(context.Background(), mockRouteCall(mockRoutePrompt, &site))
	if err != nil || completion.Content != "recorded" {
		t.Fatalf("completion = %+v, %v", completion, err)
	}
	_, err = route.Complete(context.Background(), mockRouteCall(mockRoutePrompt, &failing))
	assertProviderReason(t, err, leaf.ProviderErrorReason)
	want := []string{
		l0.CompatibleCallStarted, l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded, l0.EventMockFixtureDrift,
		l0.CompatibleCallStarted, l0.CompatibleCallFailed, l0.EventMockFixtureDrift,
	}
	if !slices.Equal(journal.actions(), want) {
		t.Fatalf("actions = %v, want %v", journal.actions(), want)
	}
	assertKeptMockRows(t, journal, fixtures[0], cost)
}

func assertKeptMockRows(t *testing.T, journal *providerTestJournal, fixture l0.MockFixture, cost float64) {
	t.Helper()
	const providerID = "mock-recorded-mock-model"
	drift := l0.MockDrift{
		CallSite: *fixture.CallSite, ExpectedHash: fixture.PromptHash, ActualHash: l0.HashMockPrompt(mockRoutePrompt),
	}
	reply := l0.MockReply{
		Model: leaf.DefaultMockModel, Content: "recorded", CostUSD: schemas.Set(cost),
		Usage: l0.CompatibleChatUsage{PromptTokens: 100, CompletionTokens: 200, TotalTokens: 300},
	}
	wantPayloads := map[int]any{
		1: l0.BuildMockCallCompleted(providerID, reply, mockRouteTraceID, 0),
		2: l0.BuildMockUsage(providerID, reply),
		3: l0.BuildMockFixtureDrift("attempt-1", drift),
		5: l0.BuildMockCallFailed(providerID, string(l0.MockReasonRecordedFailure), leaf.ProviderErrorReason,
			mockRouteTraceID, 0),
	}
	for index, row := range journal.records {
		if row.TraceID != mockRouteTraceID {
			t.Fatalf("row %d trace = %s", index, row.TraceID)
		}
		want, ok := wantPayloads[index]
		if !ok {
			continue
		}
		encoded, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if row.Payload != string(encoded) {
			t.Fatalf("row %d payload = %s, want %s", index, row.Payload, encoded)
		}
	}
	if completed := journal.records[1]; completed.CostUSD == nil || *completed.CostUSD != cost {
		t.Fatalf("completion cost column = %v, want %v", completed.CostUSD, cost)
	}
}

func TestMockRouteRefusesWhenJournalFails(t *testing.T) {
	journal := &providerTestJournal{
		intercept: func(int, []l1.JournalInput, l1.JournalAck) (l1.JournalAck, error) {
			return l1.JournalAck{}, errJournalDown
		},
	}
	route := newMockRoute(t, journal, schemas.MockConfig{Strategy: leaf.MockStrategyPattern}, mockRouteOptions{})
	_, err := route.Complete(context.Background(), mockRouteCall("hello", nil))
	assertProviderReason(t, err, leaf.ProviderAuditUnavailable)
}

const mockDriftRecord = "mock.drift.threshold"

// TestMockDriftWarnsOnceOverThreshold checks that the drift warning starts above the threshold and is logged once.
func TestMockDriftWarnsOnceOverThreshold(t *testing.T) {
	const cleanPrompt = "Recorded drift threshold prompt"
	fixtureSite := l0.CallSite{ScenarioID: "smoke", StepID: "plan"}
	fixtures := []l0.MockFixture{
		{PromptHash: l0.HashMockPrompt(cleanPrompt), Response: "recorded", CallSite: &fixtureSite},
	}
	logs := &logBuffer{}
	config := schemas.MockConfig{Strategy: leaf.MockStrategyRecorded, FixturesDir: schemas.Set("fixtures")}
	route := newMockRoute(t, &providerTestJournal{}, config, mockRouteOptions{
		fixtures: fixtures, logger: slog.New(slog.NewJSONHandler(logs, nil)),
	})
	site := attempt.CallSite{ScenarioID: "smoke", StepID: "plan"}
	complete := func(prompt string) {
		t.Helper()
		if _, err := route.Complete(context.Background(), mockRouteCall(prompt, &site)); err != nil {
			t.Fatal(err)
		}
	}
	for range 4 {
		complete(cleanPrompt)
	}
	complete(mockRoutePrompt)
	if records := loggedRecords(t, logs, mockDriftRecord); len(records) != 0 {
		t.Fatalf("a drift rate of 0.2 logged %v, want no warning", records)
	}
	complete(mockRoutePrompt)
	complete(mockRoutePrompt)
	records := loggedRecords(t, logs, mockDriftRecord)
	if len(records) != 1 {
		t.Fatalf("drift warnings = %v, want one", records)
	}
	want := map[string]any{
		"level": "WARN", "msg": mockDriftRecord, "attempt_id": "attempt-1", "trace_id": mockRouteTraceID,
		"call_site_lookups": 6.0, "drifted_calls": 2.0, "drift_rate": 2.0 / 6.0,
		"threshold": l0.MockDriftRecaptureThreshold, "call_sites": []any{"smoke/plan#0", "smoke/plan#0"},
	}
	delete(records[0], "time")
	encodedGot, _ := json.Marshal(records[0])
	encodedWant, _ := json.Marshal(want)
	if string(encodedGot) != string(encodedWant) {
		t.Fatalf("drift warning = %s, want %s", encodedGot, encodedWant)
	}
}

// loggedRecords decodes the JSON log records with the message msg.
func loggedRecords(t *testing.T, logs *logBuffer, msg string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		var record map[string]any
		if line == "" {
			continue
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] == msg {
			records = append(records, record)
		}
	}
	return records
}

const mockReplyRecord = "mock.reply"

func TestMockReplyRecord(t *testing.T) {
	for name, tc := range map[string]struct {
		strategy leaf.MockStrategy
		wantErr  bool
		want     map[string]any
	}{
		"completed": {strategy: leaf.MockStrategyPattern, want: map[string]any{
			"level": "DEBUG", "msg": mockReplyRecord, "attempt_id": "attempt-1", "trace_id": mockRouteTraceID,
			"strategy": string(leaf.MockStrategyPattern), "outcome": "completed",
		}},
		"failed": {strategy: leaf.MockStrategyFailing, wantErr: true, want: map[string]any{
			"level": "WARN", "msg": mockReplyRecord, "attempt_id": "attempt-1", "trace_id": mockRouteTraceID,
			"strategy": string(leaf.MockStrategyFailing), "outcome": "failed", "reason": string(l0.MockReasonFailing),
		}},
	} {
		t.Run(name, func(t *testing.T) {
			logs := &logBuffer{}
			logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			route := newMockRoute(t, &providerTestJournal{}, schemas.MockConfig{Strategy: tc.strategy},
				mockRouteOptions{logger: logger})
			_, err := route.Complete(context.Background(), mockRouteCall(mockRoutePrompt, nil))
			if (err != nil) != tc.wantErr {
				t.Fatalf("complete error = %v, want error %t", err, tc.wantErr)
			}
			records := loggedRecords(t, logs, mockReplyRecord)
			if len(records) != 1 {
				t.Fatalf("mock.reply records = %v, want one", records)
			}
			delete(records[0], "time")
			encodedGot, _ := json.Marshal(records[0])
			encodedWant, _ := json.Marshal(tc.want)
			if string(encodedGot) != string(encodedWant) {
				t.Fatalf("mock.reply = %s, want %s", encodedGot, encodedWant)
			}
		})
	}
}

// TestMockSurfacesRecordedToolCallsOnlyWithTools checks the recorded tool-call surface of the mock.
func TestMockSurfacesRecordedToolCallsOnlyWithTools(t *testing.T) {
	const prompt = "planning round 1 prompt"
	site := l0.CallSite{ScenarioID: "plan-tools", StepID: "round-1"}
	fixture := l0.MockFixture{
		PromptHash: l0.HashMockPrompt(prompt), PromptPreview: "planning round 1",
		Response: "", Model: "mock:gpt-5.2-pro", RecordedAt: "2026-09-23T00:00:00.000Z",
		CallSite: &site,
		ToolCalls: []l0.MockToolCall{
			{ID: "toolu_01", Name: "read_file", Input: json.RawMessage(`{"path":"src/alpha.ts"}`)},
		},
	}
	provider, err := l0.NewMockProvider(
		l0.MockSettings{Strategy: leaf.MockStrategyRecorded}, []l0.MockFixture{fixture}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	tools := l0.PlanningToolCatalog()[:2]
	withTools, err := provider.Reply(l0.MockRequest{Prompt: prompt, CallSite: &site, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	if len(withTools.ToolCalls) != 1 || withTools.ToolCalls[0].ID != "toolu_01" ||
		withTools.ToolCalls[0].Name != "read_file" ||
		string(withTools.ToolCalls[0].Input) != `{"path":"src/alpha.ts"}` {
		t.Fatalf("tool calls with tools = %+v", withTools.ToolCalls)
	}
	withoutTools, err := provider.Reply(l0.MockRequest{Prompt: prompt, CallSite: &site})
	if err != nil {
		t.Fatal(err)
	}
	if len(withoutTools.ToolCalls) != 0 {
		t.Fatalf("tool calls without tools = %+v, want none", withoutTools.ToolCalls)
	}
	promptLookup, err := provider.Reply(l0.MockRequest{Prompt: prompt, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	if len(promptLookup.ToolCalls) != 1 {
		t.Fatalf("prompt lookup tool calls = %+v, want one", promptLookup.ToolCalls)
	}
}
