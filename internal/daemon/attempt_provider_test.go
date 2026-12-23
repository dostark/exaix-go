package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type testCompletionBroker func(context.Context, AdmittedCompletion) (attempt.ProviderCompletion, error)

func (b testCompletionBroker) Complete(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	return b(ctx, call)
}

func (testCompletionBroker) CompleteRound(
	context.Context, AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderProfileUnsupported)
}

func TestAttemptCompletionScope(t *testing.T) {
	prompt := "admitted prompt"
	called := make(chan AdmittedCompletion, 1)
	release := make(chan struct{})
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	broker := testCompletionBroker(func(ctx context.Context, call AdmittedCompletion) (
		attempt.ProviderCompletion, error,
	) {
		called <- call
		select {
		case <-release:
			return attempt.ProviderCompletion{
				Model: "fixture", Content: "reply", FinishReason: leaf.ProviderFinishStop,
			}, nil
		case <-ctx.Done():
			return attempt.ProviderCompletion{}, ctx.Err()
		}
	})
	h := &attemptHandler{
		coordinator: &AttemptCoordinator{startup: Startup{Provider: broker}},
		run: &attemptRun{
			req: AttemptRunRequest{Task: AttemptTaskProbe, Prompt: &prompt}, attemptID: "a", traceID: "t",
		},
	}
	assertScope := func(ctx context.Context, value string, want leaf.ProviderReason) {
		t.Helper()
		_, err := h.Complete(ctx, value, nil)
		refusal, ok := errors.AsType[*attempt.ProviderError](err)
		if !ok || refusal.Reason() != want {
			t.Fatalf("got %v, want %s", err, want)
		}
	}
	assertScope(ctx, prompt, leaf.ProviderScopeDenied)
	h.run.req.Task = AttemptTaskComplete
	assertScope(ctx, "substituted", leaf.ProviderScopeDenied)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	assertScope(canceled, prompt, leaf.ProviderCancelled)

	done := make(chan error, 1)
	go func() {
		_, err := h.Complete(ctx, prompt, nil)
		done <- err
	}()
	var call AdmittedCompletion
	select {
	case call = <-called:
	case <-ctx.Done():
		t.Fatal("admitted call did not reach provider")
	}
	assertScope(ctx, prompt, leaf.ProviderScopeDenied)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	assertScope(ctx, prompt, leaf.ProviderScopeDenied)
	want := AdmittedCompletion{
		AttemptID: "a", TraceID: "t", Mode: attempt.WorkerModeSandboxed, Prompt: prompt,
		Task: AttemptTaskComplete, Classification: leaf.DataClassificationInternal,
	}
	if call != want {
		t.Fatalf("unexpected trusted call: %+v", call)
	}
}

// TestMockReplayUsesAdmittedCallSite checks the worker echo against the admitted call site.
// A changed echo is denied before the provider, which does the fixture lookup, is called.
func TestMockReplayUsesAdmittedCallSite(t *testing.T) {
	prompt := "admitted prompt"
	admitted := attempt.CallSite{ScenarioID: "smoke", StepID: "plan", CallIndex: 1}
	calls := make(chan AdmittedCompletion, 1)
	reply := attempt.ProviderCompletion{Model: "fixture", Content: "reply", FinishReason: leaf.ProviderFinishStop}
	complete := func(_ context.Context, call AdmittedCompletion) (attempt.ProviderCompletion, error) {
		calls <- call
		return reply, nil
	}
	broker := testCompletionBroker(complete)
	newHandler := func(site *attempt.CallSite) *attemptHandler {
		return &attemptHandler{
			coordinator: &AttemptCoordinator{startup: Startup{Provider: broker}},
			run: &attemptRun{
				req:       AttemptRunRequest{Task: AttemptTaskComplete, Prompt: &prompt, CallSite: site},
				attemptID: "a", traceID: "t",
			},
		}
	}
	changed := admitted
	changed.CallIndex = 2
	for name, tc := range map[string]struct{ admitted, echo *attempt.CallSite }{
		"changed index":     {admitted: &admitted, echo: &changed},
		"missing echo":      {admitted: &admitted},
		"echo not admitted": {echo: &admitted},
	} {
		_, err := newHandler(tc.admitted).Complete(t.Context(), prompt, tc.echo)
		refusal, ok := errors.AsType[*attempt.ProviderError](err)
		if !ok || refusal.Reason() != leaf.ProviderScopeDenied {
			t.Fatalf("%s: got %v, want scope_denied", name, err)
		}
		if len(calls) != 0 {
			t.Fatalf("%s: the provider was called before the call site check", name)
		}
	}
	echo := admitted
	if _, err := newHandler(&admitted).Complete(t.Context(), prompt, &echo); err != nil {
		t.Fatal(err)
	}
	if call := <-calls; call.CallSite == nil || *call.CallSite != admitted || call.CallSite == &echo {
		t.Fatalf("admitted call site = %+v, want the admitted record", call.CallSite)
	}
}

type restrictionRecordingBroker struct {
	mu          sync.Mutex
	completions []AdmittedCompletion
	rounds      []AdmittedRound
}

func (b *restrictionRecordingBroker) Complete(
	_ context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	b.mu.Lock()
	b.completions = append(b.completions, call)
	b.mu.Unlock()
	return attempt.ProviderCompletion{
		Model: "fixture", Content: "plan reply", FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func (b *restrictionRecordingBroker) CompleteRound(
	_ context.Context, call AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	b.mu.Lock()
	b.rounds = append(b.rounds, call)
	b.mu.Unlock()
	return l0.ProviderRoundResponse{
		Model: "fixture", Content: "plan reply", FinishReason: leaf.ProviderFinishStop,
	}, nil
}

type restrictionRecordingJournal struct {
	mu   sync.Mutex
	rows int64
}

func (j *restrictionRecordingJournal) EnsureSchema(context.Context) error { return nil }

func (j *restrictionRecordingJournal) AppendInputs(
	_ context.Context, inputs []l1.JournalInput,
) (l1.JournalAck, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	first := j.rows + 1
	j.rows += int64(len(inputs))
	return l1.JournalAck{
		Rows: len(inputs), FirstSequence: first, LastSequence: j.rows,
		HeadHash: strings.Repeat("b", 64),
	}, nil
}

type restrictionBindingChecker struct{}

func (restrictionBindingChecker) BindingRefusal(context.Context, PortalBinding) string { return "" }

type restrictionPortalReader struct{}

func (restrictionPortalReader) ExecuteReadTools(
	context.Context, PortalToolRequest,
) ([]l0.ToolCallResult, error) {
	return nil, errors.New("unexpected portal read")
}

func restrictionLoopConfig(t *testing.T) l0.PlanningLoopConfig {
	t.Helper()
	toolsCfg := schemas.ToolsConfig{
		ParallelCalls:        leaf.ToolsRoundModeAuto,
		MaxCallsPerTurn:      leaf.DefaultToolsMaxCallsPerTurn,
		MaxConcurrentCalls:   leaf.DefaultToolsMaxConcurrentCalls,
		MaxResponseCalls:     leaf.DefaultToolsMaxResponseCalls,
		MaxCallArgumentBytes: leaf.DefaultToolsMaxCallArgumentBytes,
		MaxRoundReplayBytes:  leaf.DefaultToolsMaxRoundReplayBytes,
		MaxResultTokens:      leaf.DefaultToolsMaxResultTokens,
	}
	planningCfg := schemas.PlanningConfig{
		ToolsEnabled: true, MaxToolRounds: 2,
		MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
		MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
	}
	policy, err := l0.ResolveToolsRoundPolicy(toolsCfg, planningCfg, leaf.ToolsRoundLoopPlanning)
	if err != nil {
		t.Fatal(err)
	}
	return l0.PlanningLoopConfig{
		BasePrompt: "base planning prompt", Offered: l0.PlanningToolCatalog()[:2],
		MaxRounds: 2, Policy: policy, PortalAlias: "docs",
		Replay: l0.ReplayGroupedRound, JSONSchema: true,
	}
}

func restrictionStartup(broker ProviderBroker, journal Journal, clock func() time.Time) Startup {
	toolsCfg := schemas.ToolsConfig{
		ParallelCalls:        leaf.ToolsRoundModeAuto,
		MaxCallsPerTurn:      leaf.DefaultToolsMaxCallsPerTurn,
		MaxConcurrentCalls:   leaf.DefaultToolsMaxConcurrentCalls,
		MaxResponseCalls:     leaf.DefaultToolsMaxResponseCalls,
		MaxCallArgumentBytes: leaf.DefaultToolsMaxCallArgumentBytes,
		MaxRoundReplayBytes:  leaf.DefaultToolsMaxRoundReplayBytes,
		MaxResultTokens:      leaf.DefaultToolsMaxResultTokens,
	}
	planningCfg := schemas.PlanningConfig{
		ToolsEnabled: true, MaxToolRounds: 2,
		MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
		MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
	}
	nextID := 0
	return Startup{
		Provider: broker,
		PlanningConfig: NewStaticPlanningConfig(l1.StartupConfig{
			Config: schemas.Config{
				Portals:  []schemas.PortalPermissions{{Alias: "docs"}},
				Tools:    toolsCfg,
				Planning: planningCfg,
			},
			Generation: "gen-1",
		}),
		BindingChecker: restrictionBindingChecker{},
		PortalTools:    restrictionPortalReader{},
		Journal:        journal,
		Clock:          clock,
		NewID: func() (string, error) {
			nextID++
			return fmt.Sprintf("restriction-row-%d", nextID), nil
		},
	}
}

//nolint:gocognit // The carrier test checks the single-call and tool-session paths in one table.
func TestPlanRouteRestrictionCarriers(t *testing.T) {
	prompt := "plan the fixture"
	digest := sha256.Sum256([]byte(prompt))
	digestHex := hex.EncodeToString(digest[:])
	for _, tc := range []struct {
		name        string
		restriction leaf.RouteRestriction
	}{
		{name: "portal content single call", restriction: leaf.RouteRestrictionPortalContent},
		{name: "none single call", restriction: leaf.RouteRestrictionNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broker := &restrictionRecordingBroker{}
			handler := &attemptHandler{
				coordinator: &AttemptCoordinator{startup: Startup{Provider: broker}},
				run: &attemptRun{
					attemptID: "attempt-plan", traceID: "trace-plan",
					req: AttemptRunRequest{
						Task: AttemptTaskPlan, Role: "coder", Prompt: &prompt,
						Classification:   leaf.DataClassificationRestricted,
						RouteRestriction: tc.restriction,
					},
				},
			}
			if _, err := handler.Plan(t.Context(), digestHex); err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if len(broker.completions) != 1 ||
				broker.completions[0].Restriction != tc.restriction {
				t.Fatalf("Plan completions = %+v, want restriction %q",
					broker.completions, tc.restriction)
			}
		})
	}
	for _, tc := range []struct {
		name        string
		restriction leaf.RouteRestriction
		want        leaf.RouteRestriction
	}{
		{
			name: "portal content tool session", restriction: leaf.RouteRestrictionPortalContent,
			want: leaf.RouteRestrictionPortalContent,
		},
		{
			name: "none tool session", restriction: leaf.RouteRestrictionNone,
			want: leaf.RouteRestrictionPlanningToolRound,
		},
		{
			name: "planning tool round tool session", restriction: leaf.RouteRestrictionPlanningToolRound,
			want: leaf.RouteRestrictionPlanningToolRound,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broker := &restrictionRecordingBroker{}
			journal := &restrictionRecordingJournal{}
			clock := func() time.Time { return time.Unix(10, 0).UTC() }
			handler := &attemptHandler{
				coordinator: &AttemptCoordinator{
					startup: restrictionStartup(broker, journal, clock),
				},
				run: &attemptRun{
					attemptID: "attempt-tools", traceID: "trace-tools",
					req: AttemptRunRequest{
						Task: AttemptTaskPlan, Role: "coder", Prompt: &prompt,
						Classification:   leaf.DataClassificationRestricted,
						RouteRestriction: tc.restriction,
						PlanningTools: &PlanningToolsSpec{
							Binding: PortalBinding{Alias: "docs", Generation: 1, GrantID: "grant-1"},
							Loop:    restrictionLoopConfig(t),
						},
					},
				},
			}
			if _, err := handler.Plan(t.Context(), digestHex); err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if len(broker.rounds) == 0 {
				t.Fatal("Plan tool session made no provider round call")
			}
			for index, round := range broker.rounds {
				if round.Restriction != tc.want {
					t.Fatalf("Plan round %d restriction = %q, want %q",
						index, round.Restriction, tc.want)
				}
			}
		})
	}
}
