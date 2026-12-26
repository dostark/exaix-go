package daemon

import (
	"context"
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

func restrictionCoordinatorConfig(
	broker ProviderBroker, journal Journal, clock func() time.Time,
) AttemptCoordinatorConfig {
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
	return AttemptCoordinatorConfig{
		Provider: broker,
		PlanningConfig: StaticPlanningConfig(l1.StartupConfig{
			Config: schemas.Config{
				Portals:  []schemas.PortalPermissions{{Alias: "docs"}},
				Tools:    toolsCfg,
				Planning: planningCfg,
			},
			Generation: "gen-1",
		}),
		BindingChecker: func(context.Context, PortalBinding) string { return "" },
		PortalTools:    restrictionPortalReader{}.ExecuteReadTools,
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
	for _, tc := range []struct {
		name        string
		restriction leaf.RouteRestriction
	}{
		{name: "portal content single call", restriction: leaf.RouteRestrictionPortalContent},
		{name: "none single call", restriction: leaf.RouteRestrictionNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broker := &restrictionRecordingBroker{}
			coordinator := &AttemptCoordinator{cfg: AttemptCoordinatorConfig{Provider: broker}}
			run := &attemptRun{
				attemptID: "attempt-plan", traceID: "trace-plan",
				req: AttemptRunRequest{
					Task: AttemptTaskPlan, Role: "coder", Prompt: &prompt,
					Classification:   leaf.DataClassificationRestricted,
					RouteRestriction: tc.restriction,
				},
			}
			if _, err := coordinator.executeDirectProviderCall(t.Context(), run); err != nil {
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
			coordinator := &AttemptCoordinator{cfg: restrictionCoordinatorConfig(broker, journal, clock)}
			run := &attemptRun{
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
			}
			if _, err := coordinator.executeDirectProviderCall(t.Context(), run); err != nil {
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

func TestPlanAttemptRequestCopiesPortalRestriction(t *testing.T) {
	t.Parallel()
	image := "image@sha256:" + strings.Repeat("1", 64)
	for _, tc := range []struct {
		restriction leaf.RouteRestriction
		wantValid   bool
	}{
		{restriction: leaf.RouteRestrictionPortalContent, wantValid: true},
		{restriction: leaf.RouteRestrictionNone, wantValid: true},
		{restriction: leaf.RouteRestriction("unknown")},
	} {
		request := planAttemptRequest(PlanAttemptSpec{
			RunID: "run-1", TraceID: "trace-1", Role: "coder", Image: image,
			Prompt: "plan the portal work", Classification: leaf.DataClassificationInternal,
			RouteRestriction: tc.restriction,
		})
		if request.RouteRestriction != tc.restriction {
			t.Fatalf("route restriction = %q, want %q", request.RouteRestriction, tc.restriction)
		}
		if got := validAttemptRequest(&request); got != tc.wantValid {
			t.Fatalf("restriction %q valid = %t, want %t", tc.restriction, got, tc.wantValid)
		}
	}
}
