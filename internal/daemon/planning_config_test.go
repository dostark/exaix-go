package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type reloadConfigFixture struct {
	mu   sync.Mutex
	next l1.StartupConfig
	err  error
}

func (f *reloadConfigFixture) set(next l1.StartupConfig, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next = next
	f.err = err
}

func (f *reloadConfigFixture) load() (l1.StartupConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.next, f.err
}

func reloadToolConfig(generation string, parallel leaf.ToolsRoundMode, replayBytes int) l1.StartupConfig {
	if replayBytes == 0 {
		replayBytes = leaf.DefaultToolsMaxRoundReplayBytes
	}
	return l1.StartupConfig{
		Config: schemas.Config{
			Tools: schemas.ToolsConfig{
				ParallelCalls:        parallel,
				MaxCallsPerTurn:      leaf.DefaultToolsMaxCallsPerTurn,
				MaxConcurrentCalls:   leaf.DefaultToolsMaxConcurrentCalls,
				MaxResponseCalls:     leaf.DefaultToolsMaxResponseCalls,
				MaxCallArgumentBytes: leaf.DefaultToolsMaxCallArgumentBytes,
				MaxRoundReplayBytes:  replayBytes,
				MaxResultTokens:      leaf.DefaultToolsMaxResultTokens,
			},
			Planning: schemas.PlanningConfig{
				ToolsEnabled: true, MaxToolRounds: 3,
				MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
				MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
			},
			Portals: []schemas.PortalPermissions{{Alias: "docs"}},
		},
		Generation: generation,
	}
}

type reloadHookBroker struct {
	mu      sync.Mutex
	journal *toolsTestJournal
	replies []l0.ProviderRoundResponse
	calls   []daemon.AdmittedRound
	onCall  func(context.Context, int)
}

func (b *reloadHookBroker) Complete(
	context.Context, daemon.AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, errors.New("unexpected single call")
}

func (b *reloadHookBroker) CompleteRound(
	ctx context.Context, call daemon.AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	b.mu.Lock()
	b.calls = append(b.calls, call)
	index := len(b.calls) - 1
	journal := b.journal
	onCall := b.onCall
	b.mu.Unlock()
	if journal != nil && len(call.PendingInputs) > 0 {
		if _, err := journal.AppendInputs(ctx, call.PendingInputs); err != nil {
			return l0.ProviderRoundResponse{}, err
		}
	}
	if onCall != nil {
		onCall(ctx, index)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if index >= len(b.replies) {
		return l0.ProviderRoundResponse{}, errors.New("no scripted reply")
	}
	return b.replies[index], nil
}

type reloadHookPortal struct {
	mu       sync.Mutex
	requests []daemon.PortalToolRequest
	onCall   func(context.Context, int)
}

func (p *reloadHookPortal) ExecuteReadTools(
	ctx context.Context, req daemon.PortalToolRequest,
) ([]l0.ToolCallResult, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	index := len(p.requests) - 1
	onCall := p.onCall
	p.mu.Unlock()
	if onCall != nil {
		onCall(ctx, index)
	}
	results := make([]l0.ToolCallResult, len(req.Calls))
	for i, call := range req.Calls {
		results[i] = l0.ToolCallResult{
			ID: call.ID, Success: true, Data: json.RawMessage(`{"content":"alpha"}`),
		}
	}
	return results, nil
}

func reloadToolRound(t *testing.T, prefix string) l0.ProviderRoundResponse {
	t.Helper()
	calls := make([]l0.ProviderToolCall, 0, 3)
	for index := 1; index <= 3; index++ {
		calls = append(calls, l0.ProviderToolCall{
			ID: fmt.Sprintf("%s-%d", prefix, index), Name: string(leaf.ToolReadFile),
			Input:        toolParams(t, `{"path":"README.md"}`),
			RawArguments: `{"path":"README.md"}`,
		})
	}
	return toolRoundReply(t, calls...)
}

type reloadScenario struct {
	journal   *toolsTestJournal
	source    *daemon.ReloadablePlanningConfig
	fixture   *reloadConfigFixture
	broker    *reloadHookBroker
	portal    *reloadHookPortal
	reloadErr error
}

func newReloadScenario(
	t *testing.T, initial, reloaded l1.StartupConfig,
	loaderErr error, reloadInBroker bool,
) (*reloadScenario, *daemon.PlanningToolSession) {
	t.Helper()
	journal := &toolsTestJournal{}
	fixture := &reloadConfigFixture{next: initial}
	reloadIDs := 0
	source := daemon.NewReloadablePlanningConfig(
		initial, fixture.load, journal,
		func() time.Time { return time.Unix(100, 0).UTC() },
		func() (string, error) {
			reloadIDs++
			return fmt.Sprintf("reload-%d", reloadIDs), nil
		},
		slog.New(slog.DiscardHandler),
	)
	scenario := &reloadScenario{
		journal: journal, source: source, fixture: fixture,
		portal: &reloadHookPortal{},
	}
	broker := &reloadHookBroker{
		journal: journal,
		replies: []l0.ProviderRoundResponse{
			reloadToolRound(t, "round1"), reloadToolRound(t, "round2"),
			finalRoundReply(toolsTestPlan),
		},
	}
	scenario.broker = broker
	var once sync.Once
	reload := func(ctx context.Context) {
		once.Do(func() {
			fixture.set(reloaded, loaderErr)
			scenario.reloadErr = source.Reload(ctx)
		})
	}
	hook := func(ctx context.Context, _ int) { reload(ctx) }
	if reloadInBroker {
		broker.onCall = hook
	} else {
		scenario.portal.onCall = hook
	}
	loop := testLoopConfig(t)
	loop.MaxRounds = 3
	sessionIDs := 0
	session, err := daemon.NewPlanningToolSession(daemon.PlanningToolSessionConfig{
		AttemptID: "attempt-1", TraceID: toolsTestTraceID, Role: "coder",
		Binding: daemon.PortalBinding{Alias: "docs", Generation: 1, GrantID: "grant-1"},
		Loop:    loop, Classification: leaf.DataClassificationRestricted,
		ConfigSource: source.Current, BindingChecker: (&sequenceBindingChecker{}).BindingRefusal,
		Provider: broker, Portal: scenario.portal.ExecuteReadTools, Journal: journal,
		Clock: func() time.Time { return time.Unix(10, 0).UTC() },
		NewID: func() (string, error) {
			sessionIDs++
			return fmt.Sprintf("row-%d", sessionIDs), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return scenario, session
}

func reloadJournalRows(journal *toolsTestJournal, action string) []l1.JournalInput {
	journal.mu.Lock()
	defer journal.mu.Unlock()
	var rows []l1.JournalInput
	for _, batch := range journal.batches {
		for _, input := range batch {
			if input.ActionType == action {
				rows = append(rows, input)
			}
		}
	}
	return rows
}

func TestPlanningConfigReloadAppliesFromNextRound(t *testing.T) {
	initial := reloadToolConfig("gen-auto", leaf.ToolsRoundModeAuto, leaf.DefaultToolsMaxRoundReplayBytes)
	off := reloadToolConfig("gen-off", leaf.ToolsRoundModeOff, 32768)
	scenario, session := newReloadScenario(t, initial, off, nil, false)
	response, err := session.Run(t.Context(), "attempt-1")
	if err != nil {
		t.Fatalf("session run: %v", err)
	}
	if response.Content != toolsTestPlan || scenario.reloadErr != nil {
		t.Fatalf("response = %+v, reload err = %v", response, scenario.reloadErr)
	}
	if len(scenario.portal.requests) != 2 {
		t.Fatalf("portal requests = %d, want 2", len(scenario.portal.requests))
	}
	if first := scenario.portal.requests[0]; len(first.Calls) != 3 {
		t.Fatalf("round one dispatched %d calls, want 3", len(first.Calls))
	}
	if second := scenario.portal.requests[1]; len(second.Calls) != 1 {
		t.Fatalf("round two dispatched %d calls, want 1 after policy reload", len(second.Calls))
	}
}

func TestPlanningConfigReloadKeepsInFlightRound(t *testing.T) {
	initial := reloadToolConfig("gen-auto", leaf.ToolsRoundModeAuto, leaf.DefaultToolsMaxRoundReplayBytes)
	off := reloadToolConfig("gen-off", leaf.ToolsRoundModeOff, 32768)
	scenario, session := newReloadScenario(t, initial, off, nil, true)
	response, err := session.Run(t.Context(), "attempt-1")
	if err != nil {
		t.Fatalf("session run: %v", err)
	}
	if response.Content != toolsTestPlan || scenario.reloadErr != nil {
		t.Fatalf("response = %+v, reload err = %v", response, scenario.reloadErr)
	}
	if len(scenario.portal.requests) != 2 {
		t.Fatalf("portal requests = %d, want 2", len(scenario.portal.requests))
	}
	first := scenario.portal.requests[0]
	if len(first.Calls) != 3 || first.Limits.MaxResultBytes != leaf.DefaultToolsMaxRoundReplayBytes {
		t.Fatalf("in-flight round = %d calls, max bytes %d; want 3 calls with old limits",
			len(first.Calls), first.Limits.MaxResultBytes)
	}
	second := scenario.portal.requests[1]
	if len(second.Calls) != 1 || second.Limits.MaxResultBytes != 32768 {
		t.Fatalf("next round = %d calls, max bytes %d; want 1 call with new limits",
			len(second.Calls), second.Limits.MaxResultBytes)
	}
	if scenario.source.Current().Generation != "gen-off" {
		t.Fatalf("generation = %q, want gen-off", scenario.source.Current().Generation)
	}
}

//nolint:gocognit,gocyclo // The invalid-reload test checks failure, last-good policy and a good reload together.
func TestPlanningConfigReloadInvalidKeepsLastGood(t *testing.T) {
	initial := reloadToolConfig("gen-auto", leaf.ToolsRoundModeAuto, leaf.DefaultToolsMaxRoundReplayBytes)
	off := reloadToolConfig("gen-off", leaf.ToolsRoundModeOff, 32768)
	scenario, session := newReloadScenario(t, initial, off, errors.New("bad config"), false)
	response, err := session.Run(t.Context(), "attempt-1")
	if err != nil {
		t.Fatalf("session run: %v", err)
	}
	if response.Content != toolsTestPlan {
		t.Fatalf("response content = %q", response.Content)
	}
	if scenario.reloadErr == nil {
		t.Fatal("failed loader accepted the reload")
	}
	if scenario.source.Current().Generation != "gen-auto" {
		t.Fatalf("generation = %q, want gen-auto", scenario.source.Current().Generation)
	}
	if len(scenario.portal.requests) != 2 || len(scenario.portal.requests[1].Calls) != 3 {
		t.Fatalf("last-good policy did not stay active: requests = %+v", scenario.portal.requests)
	}
	failed := reloadJournalRows(scenario.journal, daemon.EventConfigReloadFailed)
	if len(failed) != 1 {
		t.Fatalf("config.reload.failed rows = %d, want 1", len(failed))
	}
	var failedPayload map[string]any
	if err := json.Unmarshal(failed[0].Payload, &failedPayload); err != nil {
		t.Fatal(err)
	}
	if failedPayload["reason"] == "" || failedPayload["generation"] != "gen-auto" || failed[0].TraceID == "" {
		t.Fatalf("config.reload.failed row = %+v payload=%s", failed[0], failed[0].Payload)
	}

	scenario.fixture.set(off, nil)
	if err := scenario.source.Reload(t.Context()); err != nil {
		t.Fatalf("successful reload: %v", err)
	}
	if scenario.source.Current().Generation != "gen-off" {
		t.Fatalf("generation after good reload = %q, want gen-off", scenario.source.Current().Generation)
	}
	applied := reloadJournalRows(scenario.journal, daemon.EventConfigReloadApplied)
	if len(applied) != 1 {
		t.Fatalf("config.reload.applied rows = %d, want 1", len(applied))
	}
	var appliedPayload map[string]any
	if err := json.Unmarshal(applied[0].Payload, &appliedPayload); err != nil {
		t.Fatal(err)
	}
	if appliedPayload["previous_generation"] != "gen-auto" || appliedPayload["generation"] != "gen-off" {
		t.Fatalf("config.reload.applied payload = %+v", appliedPayload)
	}
	if applied[0].TraceID == "" || applied[0].TraceID == failed[0].TraceID {
		t.Fatalf("reload trace ids = %q and %q, want fresh ids", failed[0].TraceID, applied[0].TraceID)
	}
}

func TestPlanningConfigReloadPinsRestartOnlyFields(t *testing.T) {
	initial := reloadToolConfig("gen-1", leaf.ToolsRoundModeAuto, leaf.DefaultToolsMaxRoundReplayBytes)
	initial.Config.System = schemas.SystemConfig{AllowNet: []string{"127.0.0.1:43210"}, HasAllowNet: true}
	initial.Config.Security = schemas.SecurityConfig{Egress: schemas.SecurityEgressConfig{
		MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
		Destinations: []schemas.EgressDestination{{
			ID: "local-fixture", Origin: "http://127.0.0.1:43210",
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationRestricted,
		}},
	}}
	initial.Config.AI = &schemas.AiConfig{
		Provider: string(leaf.ProviderOpenAIChat), Model: schemas.Set("startup-model"),
	}
	reloaded := reloadToolConfig("gen-2", leaf.ToolsRoundModeOff, 32768)
	reloaded.Config.System = schemas.SystemConfig{AllowNet: []string{"10.0.0.1"}, HasAllowNet: true}
	reloaded.Config.Security = schemas.SecurityConfig{Egress: schemas.SecurityEgressConfig{
		MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
		Destinations: []schemas.EgressDestination{{
			ID: "reloaded", Origin: "https://example.test",
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationInternal,
		}},
	}}
	reloaded.Config.AI = &schemas.AiConfig{
		Provider: string(leaf.ProviderMock), Model: schemas.Set("reloaded-model"),
	}
	fixture := &reloadConfigFixture{}
	fixture.set(reloaded, nil)
	source := daemon.NewReloadablePlanningConfig(
		initial, fixture.load, &toolsTestJournal{},
		func() time.Time { return time.Unix(100, 0).UTC() },
		func() (string, error) { return "reload-1", nil },
		slog.New(slog.DiscardHandler),
	)
	if err := source.Reload(t.Context()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	current := source.Current()
	if current.Generation != "gen-2" || current.Config.Tools.ParallelCalls != leaf.ToolsRoundModeOff {
		t.Fatalf("reloadable settings = generation %q tools %q", current.Generation, current.Config.Tools.ParallelCalls)
	}
	allowNet := []string{"127.0.0.1:43210"}
	if !current.Config.System.HasAllowNet || !slices.Equal(current.Config.System.AllowNet, allowNet) {
		t.Fatalf("reloaded allow_net = %+v, want startup", current.Config.System)
	}
	if got := current.Config.Security.Egress.Destinations; len(got) != 1 || got[0].ID != "local-fixture" ||
		got[0].Origin != "http://127.0.0.1:43210" || got[0].MaxClassification != leaf.DataClassificationRestricted {
		t.Fatalf("reloaded egress = %+v, want startup", got)
	}
	if current.Config.AI == nil || current.Config.AI.Provider != string(leaf.ProviderOpenAIChat) ||
		current.Config.AI.Model.Value != "startup-model" {
		t.Fatalf("reloaded AI = %+v, want startup", current.Config.AI)
	}
}
