package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	brokerpkg "github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type toolsPortal struct {
	mu           sync.Mutex
	binding      daemon.PortalBinding
	found        bool
	refusal      string
	listing      []string
	bindingCalls int
	listCalls    int
	afterList    func()
}

func newToolsPortal() *toolsPortal {
	return &toolsPortal{
		binding: daemon.PortalBinding{
			Alias: "docs", Generation: 1, GrantID: "grant-1",
		},
		found: true, listing: []string{"README.md"},
	}
}

func (p *toolsPortal) PortalBinding(
	context.Context, leaf.Digest, string,
) (daemon.PortalBinding, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bindingCalls++
	return p.binding, p.found, nil
}

func (p *toolsPortal) BindingRefusal(context.Context, daemon.PortalBinding) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refusal
}

func (p *toolsPortal) BuildListing(context.Context, daemon.PortalBinding) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listCalls++
	names := slices.Clone(p.listing)
	if p.afterList != nil {
		p.afterList()
	}
	return names, nil
}

func toolsConfigSource(
	guardrail *schemas.GuardrailConfig, portals []schemas.PortalPermissions,
) func() daemon.PlanningConfigSnapshot {
	return daemon.StaticPlanningConfig(l1.StartupConfig{
		Config: schemas.Config{
			Planning: schemas.PlanningConfig{
				ToolsEnabled: true, MaxToolRounds: 2,
				MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
				MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
			},
			Portals: portals, Guardrail: guardrail,
		},
		Generation: "gen-1",
	})
}

func defaultToolsPortals() []schemas.PortalPermissions {
	return []schemas.PortalPermissions{{Alias: "docs"}}
}

func grantCatalogTools() l1.BlueprintAccessGrant {
	return l1.BlueprintAccessGrant{
		Tenant: "solo-local", Read: true, Tools: catalogNamesForTest(),
	}
}

func configureEngagedTools(
	cfg *daemon.PlanContinuationConfig, portal *toolsPortal,
	checker, listing *toolsPortal,
) {
	cfg.ConfigSource = toolsConfigSource(nil, defaultToolsPortals())
	cfg.BlueprintGrant = grantCatalogTools()
	cfg.ProviderSelection = l0.ProviderSelection{Provider: leaf.ProviderMock}
	if portal != nil {
		cfg.Bindings = portal.PortalBinding
	}
	if checker != nil {
		cfg.BindingChecker = checker.BindingRefusal
	}
	if listing != nil {
		cfg.PortalContext = listing.BuildListing
	}
}

func skipReasons(t *testing.T, actions []string, journal *admissionJournal) []string {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	reasons := []string{}
	for _, input := range journal.inputs {
		if input.ActionType != daemon.EventPlanningToolsSkipped {
			continue
		}
		var payload struct {
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(input.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		reasons = append(reasons, payload.Reason)
	}
	_ = actions
	return reasons
}

type specRecordingAttempts struct {
	mu      sync.Mutex
	specs   []daemon.PlanAttemptSpec
	prompts []string
	replies []daemon.PlanAttemptResult
}

func (a *specRecordingAttempts) RunPlanAttempt(
	_ context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.specs = append(a.specs, spec)
	a.prompts = append(a.prompts, spec.Prompt)
	if len(a.replies) == 0 {
		return daemon.PlanAttemptResult{Category: daemon.AttemptCategoryFailed, Reason: "attempt_failed"}, nil
	}
	reply := a.replies[0]
	a.replies = a.replies[1:]
	return reply, nil
}

func (a *specRecordingAttempts) recorded() (specs []daemon.PlanAttemptSpec, prompts []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.specs), slices.Clone(a.prompts)
}

type providerPeerAttempts struct {
	mu       sync.Mutex
	provider daemon.ProviderBroker
	specs    []daemon.PlanAttemptSpec
}

func (a *providerPeerAttempts) RunPlanAttempt(
	ctx context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	a.mu.Lock()
	a.specs = append(a.specs, spec)
	attemptID := fmt.Sprintf("attempt-%d", len(a.specs))
	a.mu.Unlock()
	completion, err := a.provider.Complete(ctx, daemon.AdmittedCompletion{
		AttemptID: attemptID, TraceID: spec.TraceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: spec.Prompt, Task: daemon.AttemptTaskPlan, Classification: spec.Classification,
	})
	if err != nil {
		reason := leaf.ProviderErrorReason
		if refusal, ok := errors.AsType[*attempt.ProviderError](err); ok {
			reason = refusal.Reason()
		}
		return daemon.PlanAttemptResult{
			AttemptID: attemptID, Category: daemon.AttemptCategoryFailed, Reason: string(reason),
		}, nil
	}
	reply := []byte(completion.Content)
	return daemon.PlanAttemptResult{
		AttemptID: attemptID, Category: daemon.AttemptCategoryCompleted,
		Reply: reply, ReplySHA: daemon.PlanReplyDigest(reply),
	}, nil
}

func (a *providerPeerAttempts) recorded() []daemon.PlanAttemptSpec {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.specs)
}

func compatiblePlanSender(content string) *fakeProviderSender {
	return &fakeProviderSender{onSend: func(
		context.Context, brokerpkg.EgressPermit,
	) (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{
			StatusCode: providerTestStatusOK,
			Result: l0.CompatibleChatResult{
				Model: "compat-fixture-v1", Content: content, FinishReason: leaf.ProviderFinishStop,
				Usage: l0.CompatibleChatUsage{PromptTokens: 10, CompletionTokens: 4, TotalTokens: 14},
			},
		}, nil
	}}
}

func providerBrokerFromSource(
	t *testing.T, source func() daemon.PlanningConfigSnapshot, journal *providerTestJournal, sender *fakeProviderSender,
) daemon.ProviderBroker {
	t.Helper()
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	snapshot := source()
	cfg.Config = snapshot.Config
	cfg.ConfigGeneration = snapshot.Generation
	return admittedProvider(t, cfg)
}

//nolint:gocognit // The binding test covers missing, revoked and stale in one table.
func TestGateUsesRunBindingBeforeFirstRound(t *testing.T) {
	cases := []struct {
		name   string
		portal *toolsPortal
		state  leaf.RunState
	}{
		{
			name:   "missing",
			portal: &toolsPortal{found: false, listing: []string{"README.md"}},
			state:  leaf.RunStateParked,
		},
		{name: "revoked", portal: func() *toolsPortal {
			p := newToolsPortal()
			p.refusal = "grant_revoked"
			return p
		}(), state: leaf.RunStateParked},
		{name: "stale", portal: func() *toolsPortal {
			p := newToolsPortal()
			p.refusal = "stale_generation"
			return p
		}(), state: leaf.RunStateParked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				configureEngagedTools(cfg, tc.portal, tc.portal, tc.portal)
				cfg.Attempts = attempts.RunPlanAttempt
			})
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
				t.Fatal(err)
			}
			specs, _ := attempts.recorded()
			if len(specs) != 0 {
				t.Fatalf("attempts = %d, want 0 before a live binding", len(specs))
			}
			reasons := skipReasons(t, h.journal.actions(), h.journal)
			if !slices.Contains(reasons, string(leaf.PlanningToolsSkipReasonPortalReadDenied)) {
				t.Fatalf("skip reasons = %v, want portal_read_denied", reasons)
			}
			if tc.portal.listCalls != 0 {
				t.Fatalf("broker listing calls = %d, want 0", tc.portal.listCalls)
			}
			if got := lastRunState(t, h.journal); got != tc.state {
				t.Fatalf("run state = %s, want %s", got, tc.state)
			}
		})
	}
}

func TestEmptyListingEngagedRoundIsRestricted(t *testing.T) {
	portal := newToolsPortal()
	portal.listing = nil
	attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		configureEngagedTools(cfg, portal, portal, portal)
		cfg.Attempts = attempts.RunPlanAttempt
	})
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
		t.Fatal(err)
	}
	specs, _ := attempts.recorded()
	if len(specs) != 1 || specs[0].PlanningTools == nil {
		t.Fatalf("attempts = %+v, skips=%v, want one engaged attempt",
			specs, skipReasons(t, h.journal.actions(), h.journal))
	}
	if specs[0].Classification != leaf.DataClassificationRestricted {
		t.Fatalf("attempt classification = %q, want restricted", specs[0].Classification)
	}
	if !specs[0].PlanningTools.Loop.JSONSchema || specs[0].PlanningTools.Loop.MaxRounds != 2 {
		t.Fatalf("loop config = %+v", specs[0].PlanningTools.Loop)
	}
	if got := offeredNames(l0.PlanningToolOffer{Offered: specs[0].PlanningTools.Loop.Offered}); len(got) == 0 {
		t.Fatal("engaged loop has no offered tools")
	}
	journal := &toolsTestJournal{}
	broker := &scriptedRoundBroker{
		journal: journal,
		replies: []l0.ProviderRoundResponse{
			toolRoundReply(t, l0.ProviderToolCall{
				ID: "call-1", Name: "read_file", Input: toolParams(t, `{"path":"README.md"}`),
				RawArguments: `{"path":"README.md"}`,
			}),
			finalRoundReply(toolsTestPlan),
		},
	}
	reader := &fakePortalReader{results: []l0.ToolCallResult{{
		ID: "call-1", Success: true, Data: json.RawMessage(`{"content":"alpha"}`),
	}}}
	nextID := 0
	session, err := daemon.NewPlanningToolSession(daemon.PlanningToolSessionConfig{
		AttemptID: "attempt-1", TraceID: toolsTestTraceID, Role: "coder",
		Binding: specs[0].PlanningTools.Binding, Loop: specs[0].PlanningTools.Loop,
		Classification: specs[0].Classification,
		ConfigSource:   toolsConfigSource(nil, defaultToolsPortals()),
		BindingChecker: (&sequenceBindingChecker{}).BindingRefusal, Provider: broker,
		Portal: reader.ExecuteReadTools, Journal: journal,
		Clock: func() time.Time { return time.Unix(10, 0).UTC() },
		NewID: func() (string, error) { nextID++; return fmt.Sprintf("row-%d", nextID), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Run(t.Context(), "attempt-1"); err != nil {
		t.Fatal(err)
	}
	for _, call := range broker.recordedCalls() {
		if call.Classification != leaf.DataClassificationRestricted {
			t.Fatalf("session round classification = %q, want restricted", call.Classification)
		}
	}
	if countAction(h.journal.actions(), daemon.EventPlanningToolsUnported) == 0 {
		t.Fatal("missing planning.tools.unported row")
	}
}

//nolint:gocyclo,gocognit // The gate test covers each check in one table.
func TestGateUsesPortalsAndBlueprintGrant(t *testing.T) {
	t.Run("missing route capability", func(t *testing.T) {
		portal := newToolsPortal()
		attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			configureEngagedTools(cfg, portal, portal, portal)
			cfg.ProviderSelection = l0.ProviderSelection{}
			cfg.Attempts = attempts.RunPlanAttempt
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
			t.Fatal(err)
		}
		specs, _ := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools != nil {
			t.Fatalf("specs = %+v, want one single call", specs)
		}
		if got := skipReasons(t, h.journal.actions(), h.journal); !slices.Contains(
			got, string(leaf.PlanningToolsSkipReasonProviderUnsupported),
		) {
			t.Fatalf("skip reasons = %v", got)
		}
	})
	t.Run("portal permission", func(t *testing.T) {
		portal := newToolsPortal()
		attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			configureEngagedTools(cfg, portal, portal, portal)
			cfg.ConfigSource = toolsConfigSource(nil, []schemas.PortalPermissions{{
				Alias:         "docs",
				AgentsAllowed: []string{"other"},
				Operations:    []leaf.PortalOperation{leaf.PortalOperationRead},
			}})
			cfg.Attempts = attempts.RunPlanAttempt
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
			t.Fatal(err)
		}
		specs, _ := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools != nil {
			t.Fatalf("specs = %+v, want one single call", specs)
		}
		if got := skipReasons(t, h.journal.actions(), h.journal); !slices.Contains(
			got, string(leaf.PlanningToolsSkipReasonPortalReadDenied),
		) {
			t.Fatalf("skip reasons = %v", got)
		}
	})
	t.Run("empty narrowed offer", func(t *testing.T) {
		portal := newToolsPortal()
		attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			configureEngagedTools(cfg, portal, portal, portal)
			cfg.BlueprintGrant.Tools = nil
			cfg.Attempts = attempts.RunPlanAttempt
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
			t.Fatal(err)
		}
		specs, _ := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools != nil {
			t.Fatalf("specs = %+v, want one single call", specs)
		}
		if got := skipReasons(t, h.journal.actions(), h.journal); !slices.Contains(
			got, string(leaf.PlanningToolsSkipReason("no_granted_tools")),
		) {
			t.Fatalf("skip reasons = %v", got)
		}
	})
	t.Run("grant narrows the offer", func(t *testing.T) {
		portal := newToolsPortal()
		attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			configureEngagedTools(cfg, portal, portal, portal)
			cfg.BlueprintGrant.Tools = []string{"list_directory"}
			cfg.Attempts = attempts.RunPlanAttempt
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
			t.Fatal(err)
		}
		specs, _ := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools == nil {
			t.Fatalf("specs = %+v, skips=%v, want one engaged attempt",
				specs, skipReasons(t, h.journal.actions(), h.journal))
		}
		if len(specs[0].PlanningTools.Loop.Offered) != 1 ||
			specs[0].PlanningTools.Loop.Offered[0].Name != "list_directory" {
			t.Fatalf("offered = %+v, want list_directory only", specs[0].PlanningTools.Loop.Offered)
		}
	})
}

//nolint:gocognit,nestif // The guardrail test shares its fixture across three modes.
func TestGateGuardrailAbsentDisabledEnabled(t *testing.T) {
	cases := []struct {
		name       string
		guardrail  *schemas.GuardrailConfig
		engaged    bool
		skipReason string
	}{
		{"absent", nil, true, ""},
		{"disabled", &schemas.GuardrailConfig{Enabled: false}, true, ""},
		{"enabled", &schemas.GuardrailConfig{Enabled: true}, false, "guardrail_unported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			portal := newToolsPortal()
			attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				configureEngagedTools(cfg, portal, portal, portal)
				cfg.ConfigSource = toolsConfigSource(tc.guardrail, defaultToolsPortals())
				cfg.Attempts = attempts.RunPlanAttempt
			})
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
				t.Fatal(err)
			}
			specs, prompts := attempts.recorded()
			if len(specs) != 1 {
				t.Fatalf("attempts = %d, want 1", len(specs))
			}
			if (specs[0].PlanningTools != nil) != tc.engaged {
				t.Fatalf("engaged = %t, want %t, skips=%v", specs[0].PlanningTools != nil,
					tc.engaged, skipReasons(t, h.journal.actions(), h.journal))
			}
			reasons := skipReasons(t, h.journal.actions(), h.journal)
			if tc.skipReason == "" {
				if len(reasons) != 0 {
					t.Fatalf("unexpected skips = %v", reasons)
				}
				if countAction(h.journal.actions(), daemon.EventPlanningToolsUnported) == 0 {
					t.Fatal("engaged path did not journal planning.tools.unported")
				}
			} else {
				if !slices.Contains(reasons, tc.skipReason) {
					t.Fatalf("skip reasons = %v, want %s", reasons, tc.skipReason)
				}
				if strings.Contains(prompts[0], leaf.PlanningToolResultTag) {
					t.Fatal("guardrail skip sent tool results to the model")
				}
				if countAction(h.journal.actions(), daemon.EventPlanningToolLoopCompleted) != 0 ||
					countAction(h.journal.actions(), "dynamic_tool_call") != 0 {
					t.Fatal("guardrail skip ran the tool loop")
				}
			}
		})
	}
}

func TestAnalysisBranchReplacesSkipRow(t *testing.T) {
	attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.ConfigSource = daemon.StaticPlanningConfig(l1.StartupConfig{
			Config: schemas.Config{
				Planning: schemas.PlanningConfig{
					ToolsEnabled: false, MaxToolRounds: 2,
					MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
					MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
				},
				Portals: defaultToolsPortals(),
				RequestAnalysis: schemas.RequestAnalysisConfig{
					Enabled: true, Mode: leaf.AnalysisModeHybrid,
					ActionabilityThreshold: leaf.DefaultActionabilityThreshold, PersistAnalysis: true,
				},
			},
			Generation: "gen-1",
		})
		cfg.Attempts = attempts.RunPlanAttempt
	})
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
		t.Fatal(err)
	}
	actions := h.journal.actions()
	if !slices.Contains(actions, daemon.EventRequestAnalyzed) {
		t.Fatalf("actions = %v, missing request.analyzed", actions)
	}
	if slices.Contains(actions, "request.analysis.skipped") {
		t.Fatalf("actions = %v, skip row still emitted", actions)
	}
	if slices.Contains(actions, daemon.EventPlanningToolsSkipped) {
		t.Fatalf("actions = %v, tools skip branch still ran", actions)
	}
	specs, _ := attempts.recorded()
	if len(specs) != 1 || specs[0].PlanningTools != nil {
		t.Fatalf("specs = %+v, want one base single call", specs)
	}
}

//nolint:gocyclo // The retry test asserts the full attempt and row sequence.
func TestValidationRetryRerunsTheLoop(t *testing.T) {
	portal := newToolsPortal()
	journal := &toolsTestJournal{}
	reader := &fakePortalReader{results: []l0.ToolCallResult{{
		ID: "call-1", Success: true, Data: json.RawMessage(`{"content":"alpha"}`),
	}}}
	runner := &loopingPlanAttempts{
		journal: journal, reader: reader,
		replies: []string{"not a plan", validPlanReply},
	}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		configureEngagedTools(cfg, portal, portal, portal)
		cfg.Attempts = runner.RunPlanAttempt
	})
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
		t.Fatal(err)
	}
	if countAction(h.journal.actions(), daemon.EventPlanValidationRetry) != 1 {
		t.Fatalf("retry rows = %d, want 1", countAction(h.journal.actions(), daemon.EventPlanValidationRetry))
	}
	if got := lastRunState(t, h.journal); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("run state = %s", got)
	}
	if runner.count() != 2 {
		t.Fatalf("attempts = %d, want 2", runner.count())
	}
	ids := runner.attemptIDs()
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("attempt IDs = %v, want distinct", ids)
	}
	specs := runner.specsRecorded()
	if len(specs) != 2 || specs[0].PlanningTools == nil || specs[1].PlanningTools == nil {
		t.Fatalf("specs = %+v", specs)
	}
	if specs[0].PlanningTools == specs[1].PlanningTools {
		t.Fatal("retry reused the same PlanningToolsSpec")
	}
	if specs[0].Classification != leaf.DataClassificationRestricted ||
		specs[1].Classification != leaf.DataClassificationRestricted {
		t.Fatalf("classifications = %q, %q", specs[0].Classification, specs[1].Classification)
	}
	if specs[0].PlanningTools.Loop.BasePrompt == specs[1].PlanningTools.Loop.BasePrompt {
		t.Fatal("retry kept the old loop base prompt")
	}
	if runner.rounds() != 4 {
		t.Fatalf("rounds = %d, want 4", runner.rounds())
	}
	if got := journal.countAction("dynamic_tool_call"); got != 2 {
		t.Fatalf("dynamic tool rows = %d, want 2", got)
	}
}

type loopingPlanAttempts struct {
	mu      sync.Mutex
	journal *toolsTestJournal
	reader  *fakePortalReader
	replies []string
	ids     []string
	specs   []daemon.PlanAttemptSpec
	roundsN int
}

func (r *loopingPlanAttempts) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.ids)
}

func (r *loopingPlanAttempts) attemptIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ids)
}

func (r *loopingPlanAttempts) specsRecorded() []daemon.PlanAttemptSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.specs)
}

func (r *loopingPlanAttempts) rounds() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.roundsN
}

func (r *loopingPlanAttempts) RunPlanAttempt(
	ctx context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	r.mu.Lock()
	index := len(r.ids)
	id := fmt.Sprintf("attempt-%d", index+1)
	content := r.replies[index]
	r.ids = append(r.ids, id)
	r.specs = append(r.specs, spec)
	nextID := 0
	r.mu.Unlock()
	broker := &scriptedRoundBroker{
		journal: r.journal,
		replies: []l0.ProviderRoundResponse{
			{
				Model: "mock:test", FinishReason: leaf.ProviderFinishStop,
				ToolCalls: []l0.ProviderToolCall{{
					ID: "call-1", Name: "read_file",
					Input:        l0.ToolParams{{Key: "path", Value: json.RawMessage(`"README.md"`)}},
					RawArguments: `{"path":"README.md"}`,
				}},
			},
			finalRoundReply(content),
		},
	}
	session, err := daemon.NewPlanningToolSession(daemon.PlanningToolSessionConfig{
		AttemptID: id, TraceID: spec.TraceID, Role: spec.Role,
		Binding: spec.PlanningTools.Binding, Loop: spec.PlanningTools.Loop,
		Classification: spec.Classification,
		ConfigSource:   toolsConfigSource(nil, defaultToolsPortals()),
		BindingChecker: (&sequenceBindingChecker{}).BindingRefusal, Provider: broker,
		Portal: r.reader.ExecuteReadTools, Journal: r.journal,
		Clock: func() time.Time { return time.Unix(10, 0).UTC() },
		NewID: func() (string, error) { nextID++; return fmt.Sprintf("row-%d", nextID), nil },
	})
	if err != nil {
		return daemon.PlanAttemptResult{}, err
	}
	response, err := session.Run(ctx, id)
	if err != nil {
		refusal, ok := errors.AsType[*attempt.ProviderError](err)
		if ok {
			failed := daemon.PlanAttemptResult{
				AttemptID: id, Category: daemon.AttemptCategoryFailed,
				Reason: string(refusal.Reason()),
			}
			return failed, nil
		}
		return daemon.PlanAttemptResult{}, err
	}
	r.mu.Lock()
	r.roundsN += len(broker.recordedCalls())
	r.mu.Unlock()
	return daemon.PlanAttemptResult{
		AttemptID: id, Category: daemon.AttemptCategoryCompleted,
		Reply: []byte(response.Content), ReplySHA: daemon.PlanReplyDigest([]byte(response.Content)),
	}, nil
}

type scriptedSkillLoader struct {
	mu       sync.Mutex
	results  []daemon.SkillLoadResult
	requests []daemon.SkillLoadRequest
	calls    int
}

func (l *scriptedSkillLoader) LoadSkills(
	_ context.Context, req daemon.SkillLoadRequest,
) (daemon.SkillLoadResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	l.requests = append(l.requests, req)
	if len(l.results) == 0 {
		return daemon.SkillLoadResult{}, nil
	}
	index := min(l.calls-1, len(l.results)-1)
	return l.results[index], nil
}

func (l *scriptedSkillLoader) recordedRequests() []daemon.SkillLoadRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.requests)
}

func toolsConfigSourceWithSkills(
	toolsEnabled bool, portals []schemas.PortalPermissions, skillsCfg schemas.SkillsConfig,
) func() daemon.PlanningConfigSnapshot {
	return daemon.StaticPlanningConfig(l1.StartupConfig{
		Config: schemas.Config{
			Planning: schemas.PlanningConfig{
				ToolsEnabled: toolsEnabled, MaxToolRounds: 2,
				MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
				MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
			},
			Portals: portals, Skills: skillsCfg,
		},
		Generation: "gen-1",
	})
}

func skillMatchRows(t *testing.T, journal *admissionJournal) []l1.JournalInput {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	out := []l1.JournalInput{}
	for _, input := range journal.inputs {
		if input.ActionType == daemon.EventSkillsMatchCompleted {
			out = append(out, input)
		}
	}
	return out
}

//nolint:gocyclo,gocognit // The journal test covers matched, zero-match, pinned and retry paths.
func TestLoadSkillsJournalsMatchCompleted(t *testing.T) {
	settings := schemas.SkillsConfig{
		MaxPerRequest: 3, MatchThreshold: 0.25, KeywordMatchSaturation: 4, ContextBudgetChars: 12345,
	}
	matchResult := daemon.SkillLoadResult{Match: &l0.SkillMatchResult{
		Matched: []l0.SkillMatch{{
			SkillID: "alpha-skill", Confidence: 0.75,
			MatchedTriggers: l0.MatchedTriggers{Keywords: []string{"alpha"}},
		}},
		TotalAvailable: 2, MaxPerRequest: 3, BudgetTruncated: false,
		TriggersSourceByName: map[string]string{"alpha-skill": "authored"},
	}}
	raw := "---\ntrace_id: " + planningTraceID + "\nagent_role: coder\ntags: [alpha]\n---\n\nImplement alpha.\n"

	t.Run("match journals one row with result fields", func(t *testing.T) {
		loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{matchResult}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			cfg.Skills = loader
			cfg.ConfigSource = toolsConfigSourceWithSkills(false, nil, settings)
		}, completedReply(validPlanReply))
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, raw)); err != nil {
			t.Fatal(err)
		}
		requests := loader.recordedRequests()
		if len(requests) != 1 || strings.TrimSpace(requests[0].Match.Text) != "Implement alpha." ||
			!slices.Equal(requests[0].Match.Tags, []string{"alpha"}) ||
			!reflect.DeepEqual(requests[0].Settings, settings) {
			t.Fatalf("skill load request = %+v", requests)
		}
		rows := skillMatchRows(t, h.journal)
		if len(rows) != 1 {
			t.Fatalf("skills.match_completed rows = %d, want 1: %v", len(rows), h.journal.actions())
		}
		var payload struct {
			MatchedSkillIDs      []string           `json:"matched_skill_ids"`
			MatchedCount         int                `json:"matched_count"`
			ConfidenceByName     map[string]float64 `json:"confidence_by_name"`
			TriggersSourceByName map[string]string  `json:"triggers_source_by_name"`
			TotalAvailable       int                `json:"total_available"`
			MaxPerRequest        int                `json:"max_per_request"`
			BudgetTruncated      bool               `json:"budget_truncated"`
		}
		if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(payload.MatchedSkillIDs, []string{"alpha-skill"}) ||
			payload.MatchedCount != 1 || payload.ConfidenceByName["alpha-skill"] != 0.75 ||
			payload.TriggersSourceByName["alpha-skill"] != "authored" ||
			payload.TotalAvailable != 2 || payload.MaxPerRequest != 3 || payload.BudgetTruncated {
			t.Fatalf("skills.match_completed payload = %+v", payload)
		}
	})

	t.Run("zero matches still journals", func(t *testing.T) {
		loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{{Match: &l0.SkillMatchResult{
			Matched: []l0.SkillMatch{}, TotalAvailable: 0, MaxPerRequest: 3,
			TriggersSourceByName: map[string]string{},
		}}}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) { cfg.Skills = loader },
			completedReply(validPlanReply))
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
			t.Fatal(err)
		}
		rows := skillMatchRows(t, h.journal)
		if len(rows) != 1 {
			t.Fatalf("skills.match_completed rows = %d, want 1", len(rows))
		}
		var payload map[string]any
		if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		ids, ok := payload["matched_skill_ids"].([]any)
		truncated, truncatedOK := payload["budget_truncated"].(bool)
		if !ok || len(ids) != 0 || payload["matched_count"] != float64(0) ||
			payload["total_available"] != float64(0) || payload["max_per_request"] != float64(3) ||
			!truncatedOK || truncated {
			t.Fatalf("zero-match payload = %+v", payload)
		}
	})

	t.Run("pinned skill skips matching", func(t *testing.T) {
		loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{{}}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) { cfg.Skills = loader },
			completedReply(validPlanReply))
		pinned := "---\ntrace_id: " + planningTraceID + "\nagent_role: coder\nskills: [pinned-skill]\n---\n\nDo it.\n"
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, pinned)); err != nil {
			t.Fatal(err)
		}
		if rows := skillMatchRows(t, h.journal); len(rows) != 0 {
			t.Fatalf("pinned skill journaled %d match rows", len(rows))
		}
		requests := loader.recordedRequests()
		if len(requests) != 1 || !slices.Equal(requests[0].Requested, []string{"pinned-skill"}) {
			t.Fatalf("pinned skill load request = %+v", requests)
		}
	})

	t.Run("validation retry journals no second row", func(t *testing.T) {
		loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{matchResult}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) { cfg.Skills = loader },
			completedReply("not a plan"), completedReply(validPlanReply))
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
			t.Fatal(err)
		}
		if h.attempts.count() != 2 {
			t.Fatalf("attempts = %d, want 2", h.attempts.count())
		}
		if rows := skillMatchRows(t, h.journal); len(rows) != 1 {
			t.Fatalf("retry journaled %d match rows, want 1", len(rows))
		}
	})

	t.Run("prompt budget refusal still journals the match", func(t *testing.T) {
		loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{matchResult}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			cfg.Skills = loader
			cfg.ContextWindow = 1
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
			t.Fatal(err)
		}
		if state := lastRunState(t, h.journal); state != leaf.RunStateFailed {
			t.Fatalf("state = %q, want failed", state)
		}
		if rows := skillMatchRows(t, h.journal); len(rows) != 1 {
			t.Fatalf("budget refusal journaled %d match rows, want 1", len(rows))
		}
	})
}

//nolint:gocognit // The four-row table checks each refused append in one place.
func TestGateJournalFailureStartsNoAttempt(t *testing.T) {
	portal := newToolsPortal()
	cases := []struct {
		name      string
		action    string
		request   daemon.AdmittedIngress
		configure func(*daemon.PlanContinuationConfig)
	}{
		{
			name: "gate skip row", action: daemon.EventPlanningToolsSkipped, request: retryAdmitted(t),
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = toolsConfigSource(nil, defaultToolsPortals())
				cfg.ProviderSelection = l0.ProviderSelection{Provider: leaf.ProviderMock}
			},
		},
		{
			name: "match row", action: daemon.EventSkillsMatchCompleted, request: retryAdmitted(t),
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.Skills = &scriptedSkillLoader{results: []daemon.SkillLoadResult{{
					Match: &l0.SkillMatchResult{Matched: []l0.SkillMatch{{SkillID: "matched-skill"}}},
				}}}
			},
		},
		{
			name: "analysis row", action: daemon.EventRequestAnalyzed, request: retryAdmitted(t),
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = daemon.StaticPlanningConfig(l1.StartupConfig{
					Config: schemas.Config{RequestAnalysis: schemas.RequestAnalysisConfig{
						Enabled: true, Mode: leaf.AnalysisModeHeuristic,
						ActionabilityThreshold: leaf.DefaultActionabilityThreshold,
					}},
					Generation: "gen-1",
				})
			},
		},
		{
			name: "unported tools row", action: daemon.EventPlanningToolsUnported,
			request: retryAdmittedFrom(t, portalPlanningRequest),
			configure: func(cfg *daemon.PlanContinuationConfig) {
				configureEngagedTools(cfg, portal, portal, portal)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRetryHarnessWith(t, tc.configure, completedReply(validPlanReply))
			h.journal.failAppendAction = tc.action
			if err := h.cont.ContinueAdmitted(t.Context(), tc.request); err != nil {
				t.Fatalf("ContinueAdmitted: %v", err)
			}
			if h.attempts.count() != 0 {
				t.Fatalf("attempts = %d, want 0", h.attempts.count())
			}
			if got := lastRunState(t, h.journal); got != leaf.RunStateFailed {
				t.Fatalf("state = %q, want failed", got)
			}
			if got := failedReason(t, h.journal); got != "audit_unavailable" {
				t.Fatalf("request.failed reason = %q, want audit_unavailable", got)
			}
			if slices.Contains(h.journal.actions(), tc.action) {
				t.Fatalf("refused %s row was recorded: %v", tc.action, h.journal.actions())
			}
			if slices.Contains(h.journal.actions(), daemon.EventAttemptStarted) {
				t.Fatalf("an attempt started: %v", h.journal.actions())
			}
		})
	}
}

func skillsResolvedRows(t *testing.T, journal *admissionJournal) []l1.JournalInput {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	out := []l1.JournalInput{}
	for _, input := range journal.inputs {
		if input.ActionType == "skills.resolved" {
			out = append(out, input)
		}
	}
	return out
}

func TestPlanContinuationJournalsSkillsResolved(t *testing.T) {
	blueprint := "---\ndefault_skills: [default-skill]\noutput_contract: plan\n---\n\nYou are a planner.\n"
	loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{{}}}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Blueprints = fakeBlueprintSource{role: "coder", content: blueprint}
		cfg.Skills = loader
		cfg.ConfigSource = toolsConfigSourceWithSkills(false, nil, schemas.SkillsConfig{})
	}, completedReply(validPlanReply))
	pinned := "---\ntrace_id: " + planningTraceID + "\nagent_role: coder\nskills: [pinned-skill]\n---\n\nDo it.\n"
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, pinned)); err != nil {
		t.Fatal(err)
	}
	rows := skillsResolvedRows(t, h.journal)
	if len(rows) != 1 {
		t.Fatalf("skills.resolved rows = %d, want 1: %v", len(rows), h.journal.actions())
	}
	var payload struct {
		AgentRole       string   `json:"agent_role"`
		SkillIDs        []string `json:"skill_ids"`
		SkillCount      int      `json:"skill_count"`
		PinnedSkillIDs  []string `json:"pinned_skill_ids"`
		MatchedSkillIDs []string `json:"matched_skill_ids"`
		DefaultSkillIDs []string `json:"default_skill_ids"`
		SuppressedIDs   []string `json:"suppressed_skill_ids"`
	}
	if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.AgentRole != "coder" ||
		!slices.Equal(payload.PinnedSkillIDs, []string{"pinned-skill"}) ||
		len(payload.MatchedSkillIDs) != 0 ||
		!slices.Equal(payload.DefaultSkillIDs, []string{"response-contract", "default-skill"}) ||
		!slices.Equal(payload.SkillIDs, []string{"pinned-skill", "response-contract", "default-skill"}) ||
		payload.SkillCount != 3 || payload.SuppressedIDs == nil || len(payload.SuppressedIDs) != 0 {
		t.Fatalf("skills.resolved payload = %+v", payload)
	}
	requests := loader.recordedRequests()
	if len(requests) != 1 || !slices.Equal(requests[0].Defaults, []string{"response-contract", "default-skill"}) {
		t.Fatalf("skill load request defaults = %+v", requests)
	}
}

//nolint:gocognit // The table verifies pinned, matched, default and absent suppressed ids in one named test.
func TestPlanContinuationSuppressesSkills(t *testing.T) {
	blueprint := "---\ndefault_skills: [default-skill, kept-default]\n---\n\nYou are a planner.\n"
	skill := func(id string) l0.SkillMatch {
		return l0.SkillMatch{
			SkillID: id, ContentSha256: skillFixtureSHA, Name: id, Description: "Skill " + id,
			Content: "PROMPT-MARKER-" + id,
		}
	}
	cases := []struct {
		name           string
		request        string
		result         daemon.SkillLoadResult
		suppressed     []string
		wantIDs        []string
		wantSuppressed []string
	}{
		{
			name: "pinned and default",
			request: "---\ntrace_id: " + planningTraceID +
				"\nagent_role: coder\nskills: [pinned-skill]\n---\n\nDo it.\n",
			result: daemon.SkillLoadResult{Skills: &l0.SkillsContext{
				Matched:        []l0.SkillMatch{skill("pinned-skill"), skill("default-skill"), skill("kept-default")},
				TotalAvailable: 3,
			}},
			suppressed:     []string{"pinned-skill", "default-skill", "ghost-skill"},
			wantIDs:        []string{"kept-default"},
			wantSuppressed: []string{"pinned-skill", "default-skill"},
		},
		{
			name:    "matched and default",
			request: retryRequest,
			result: daemon.SkillLoadResult{
				Skills: &l0.SkillsContext{
					Matched: []l0.SkillMatch{
						skill("matched-skill"), skill("default-skill"), skill("kept-default"),
					},
					TotalAvailable: 3,
				},
				Match: &l0.SkillMatchResult{Matched: []l0.SkillMatch{{SkillID: "matched-skill"}}},
			},
			suppressed:     []string{"default-skill", "ghost-skill", "matched-skill"},
			wantIDs:        []string{"kept-default"},
			wantSuppressed: []string{"matched-skill", "default-skill"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{tc.result}}
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				cfg.Blueprints = fakeBlueprintSource{role: "coder", content: blueprint}
				cfg.Skills = loader
				cfg.SuppressedSkills = tc.suppressed
			}, completedReply(validPlanReply))
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, tc.request)); err != nil {
				t.Fatal(err)
			}
			rows := skillsResolvedRows(t, h.journal)
			if len(rows) != 1 {
				t.Fatalf("skills.resolved rows = %d, want 1: %v", len(rows), h.journal.actions())
			}
			var payload struct {
				SkillIDs      []string `json:"skill_ids"`
				SkillCount    int      `json:"skill_count"`
				SuppressedIDs []string `json:"suppressed_skill_ids"`
			}
			if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(payload.SkillIDs, tc.wantIDs) || payload.SkillCount != len(tc.wantIDs) ||
				payload.SuppressedIDs == nil || !slices.Equal(payload.SuppressedIDs, tc.wantSuppressed) {
				t.Fatalf("skills.resolved payload = %+v, want ids %v and suppressed %v",
					payload, tc.wantIDs, tc.wantSuppressed)
			}
			if len(h.attempts.prompts) == 0 {
				t.Fatal("no attempt prompt was recorded")
			}
			prompt := h.attempts.prompts[0]
			for _, id := range []string{"pinned-skill", "matched-skill", "default-skill"} {
				if strings.Contains(prompt, "PROMPT-MARKER-"+id) {
					t.Fatalf("prompt contains suppressed skill %q:\n%s", id, prompt)
				}
			}
			if !strings.Contains(prompt, "PROMPT-MARKER-kept-default") {
				t.Fatalf("prompt omits kept skill:\n%s", prompt)
			}
		})
	}
}

func TestPlanContinuationSuppressesMatchedSkillTools(t *testing.T) {
	portal := newToolsPortal()
	attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{{
		Skills: &l0.SkillsContext{
			Matched: []l0.SkillMatch{
				{
					SkillID: "suppressed-skill", ContentSha256: skillFixtureSHA,
					Name: "suppressed-skill", Description: "S", Content: "S body.",
				},
				{
					SkillID: "kept-skill", ContentSha256: skillFixtureSHA,
					Name: "kept-skill", Description: "K", Content: "K body.",
				},
			},
			TotalAvailable: 2,
		},
		Match: &l0.SkillMatchResult{Matched: []l0.SkillMatch{
			{SkillID: "suppressed-skill"}, {SkillID: "kept-skill"},
		}},
		MatchedTools: [][]string{{"list_directory"}, {"search_text"}},
	}}}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		configureEngagedTools(cfg, portal, portal, portal)
		cfg.Skills = loader
		cfg.Attempts = attempts.RunPlanAttempt
		cfg.SuppressedSkills = []string{"suppressed-skill"}
	})
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
		t.Fatal(err)
	}
	specs, _ := attempts.recorded()
	if len(specs) != 1 || specs[0].PlanningTools == nil {
		t.Fatalf("specs = %+v, want one engaged attempt", specs)
	}
	offered := make([]string, 0, len(specs[0].PlanningTools.Loop.Offered))
	for _, tool := range specs[0].PlanningTools.Loop.Offered {
		offered = append(offered, tool.Name)
	}
	if !slices.Equal(offered, []string{"search_text"}) {
		t.Fatalf("offered = %v, want only the kept matched skill's tools", offered)
	}
}

func TestPlanContinuationJournalsMatchedSkillsResolved(t *testing.T) {
	loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{{
		Match: &l0.SkillMatchResult{Matched: []l0.SkillMatch{{SkillID: "matched-skill"}}},
	}}}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Skills = loader
	}, completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
		t.Fatal(err)
	}
	rows := skillsResolvedRows(t, h.journal)
	if len(rows) != 1 {
		t.Fatalf("skills.resolved rows = %d, want 1: %v", len(rows), h.journal.actions())
	}
	var payload struct {
		AgentRole       string   `json:"agent_role"`
		SkillIDs        []string `json:"skill_ids"`
		SkillCount      int      `json:"skill_count"`
		PinnedSkillIDs  []string `json:"pinned_skill_ids"`
		MatchedSkillIDs []string `json:"matched_skill_ids"`
		DefaultSkillIDs []string `json:"default_skill_ids"`
		SuppressedIDs   []string `json:"suppressed_skill_ids"`
	}
	if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.AgentRole != "coder" || len(payload.PinnedSkillIDs) != 0 ||
		!slices.Equal(payload.MatchedSkillIDs, []string{"matched-skill"}) ||
		len(payload.DefaultSkillIDs) != 0 ||
		!slices.Equal(payload.SkillIDs, []string{"matched-skill"}) ||
		payload.SkillCount != 1 || payload.SuppressedIDs == nil || len(payload.SuppressedIDs) != 0 {
		t.Fatalf("skills.resolved payload = %+v", payload)
	}
}

func TestGateUsesPortalsGrantAndMatchedTools(t *testing.T) {
	t.Run("matched tools narrow the offer", func(t *testing.T) {
		portal := newToolsPortal()
		attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
		loader := &scriptedSkillLoader{
			results: []daemon.SkillLoadResult{{MatchedTools: [][]string{{"list_directory"}}}},
		}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			configureEngagedTools(cfg, portal, portal, portal)
			cfg.Skills = loader
			cfg.Attempts = attempts.RunPlanAttempt
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
			t.Fatal(err)
		}
		specs, _ := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools == nil ||
			len(specs[0].PlanningTools.Loop.Offered) != 1 ||
			specs[0].PlanningTools.Loop.Offered[0].Name != "list_directory" {
			t.Fatalf("specs = %+v, want only list_directory offered", specs)
		}
	})
	t.Run("matched tools with no ported offer skip", func(t *testing.T) {
		portal := newToolsPortal()
		attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
		loader := &scriptedSkillLoader{results: []daemon.SkillLoadResult{{MatchedTools: [][]string{{"git_info"}}}}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			configureEngagedTools(cfg, portal, portal, portal)
			cfg.Skills = loader
			cfg.Attempts = attempts.RunPlanAttempt
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
			t.Fatal(err)
		}
		specs, _ := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools != nil {
			t.Fatalf("specs = %+v, want one base single call", specs)
		}
		if got := skipReasons(t, h.journal.actions(), h.journal); !slices.Contains(
			got, string(leaf.PlanningToolsSkipReason("no_granted_tools")),
		) {
			t.Fatalf("skip reasons = %v", got)
		}
	})
}

func compatibleToolsSource(
	ceiling leaf.DataClassification, allowNet []string, ai *schemas.AiConfig,
) func() daemon.PlanningConfigSnapshot {
	return daemon.StaticPlanningConfig(l1.StartupConfig{
		Config: schemas.Config{
			Planning: schemas.PlanningConfig{
				ToolsEnabled: true, MaxToolRounds: 2,
				MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
				MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
			},
			Portals: defaultToolsPortals(),
			System:  schemas.SystemConfig{AllowNet: allowNet, HasAllowNet: true},
			Security: schemas.SecurityConfig{Egress: schemas.SecurityEgressConfig{
				MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
				Destinations: []schemas.EgressDestination{{
					ID: "local-fixture", Origin: "http://127.0.0.1:43210",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: ceiling,
				}},
			}},
			AI: ai,
		},
		Generation: "gen-1",
	})
}

func localCompatAI(provider string) *schemas.AiConfig {
	ai := &schemas.AiConfig{
		Provider: provider,
		Compatible: &schemas.CompatibleChatOverride{
			Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
			Endpoint:              schemas.Set("http://127.0.0.1:43210/v1/chat/completions"),
			AllowInsecureLoopback: schemas.Set(true),
		},
	}
	if provider == string(leaf.ProviderOpenAIChat) {
		ai.Model = schemas.Set("compat-fixture-v1")
	}
	return ai
}

func remoteCeilingFromSource(
	source func() daemon.PlanningConfigSnapshot,
) func(l0.CompatibleRoute) (leaf.DataClassification, bool) {
	return func(route l0.CompatibleRoute) (leaf.DataClassification, bool) {
		snapshot := source()
		var allowNet []string
		if snapshot.Config.System.HasAllowNet {
			allowNet = snapshot.Config.System.AllowNet
		}
		return brokerpkg.DestinationCeiling(snapshot.Config.Security.Egress, allowNet, route)
	}
}

//nolint:gocognit // The table checks destination ceiling skip and engagement paths together.
func TestGateCheckSevenUsesDestinationCeiling(t *testing.T) {
	cases := []struct {
		name       string
		ceiling    leaf.DataClassification
		allowNet   []string
		aiProvider string
		selection  l0.ProviderSelection
		engaged    bool
		skipReason string
	}{
		{
			name: "restricted ceiling engages", ceiling: leaf.DataClassificationRestricted,
			allowNet: []string{"127.0.0.1:43210"}, aiProvider: string(leaf.ProviderOpenAIChat),
			engaged: true,
		},
		{
			name: "internal ceiling refuses even an empty listing", ceiling: leaf.DataClassificationInternal,
			allowNet: []string{"127.0.0.1:43210"}, aiProvider: string(leaf.ProviderOpenAIChat),
			skipReason: "classification_exceeds_destination",
		},
		{
			name: "missing network permission refuses", ceiling: leaf.DataClassificationRestricted,
			allowNet: nil, aiProvider: string(leaf.ProviderOpenAIChat),
			skipReason: "classification_exceeds_destination",
		},
		{
			name:    "environment selection projects the remote route",
			ceiling: leaf.DataClassificationRestricted, allowNet: []string{"127.0.0.1:43210"},
			aiProvider: string(leaf.ProviderMock),
			selection: l0.ProviderSelection{
				Provider: leaf.ProviderOpenAIChat, Model: "compat-fixture-v1",
			},
			engaged: true,
		},
		{
			name: "unresolvable remote route skips", ceiling: leaf.DataClassificationRestricted,
			allowNet: []string{"127.0.0.1:43210"}, aiProvider: string(leaf.ProviderOpenAIChat),
			skipReason: "classification_exceeds_destination",
			// Endpoint is chosen by the case setup below.
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			portal := newToolsPortal()
			portal.listing = nil
			ai := localCompatAI(tc.aiProvider)
			source := compatibleToolsSource(tc.ceiling, tc.allowNet, ai)
			if tc.name == "unresolvable remote route skips" {
				ai.Compatible.Endpoint = schemas.Set("http://127.0.0.1:0/v1/chat/completions")
				source = compatibleToolsSource(tc.ceiling, tc.allowNet, ai)
			}
			attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				configureEngagedTools(cfg, portal, portal, portal)
				cfg.ConfigSource = source
				selection := tc.selection
				if selection.Provider == "" {
					selection.Provider = leaf.ProviderType(tc.aiProvider)
				}
				cfg.ProviderSelection = selection
				cfg.RemoteCeiling = remoteCeilingFromSource(source)
				cfg.Attempts = attempts.RunPlanAttempt
			})
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
				t.Fatal(err)
			}
			specs, _ := attempts.recorded()
			if len(specs) != 1 {
				t.Fatalf("attempts = %d, want 1", len(specs))
			}
			if (specs[0].PlanningTools != nil) != tc.engaged {
				t.Fatalf("engaged = %t, want %t (skips=%v)", specs[0].PlanningTools != nil, tc.engaged,
					skipReasons(t, h.journal.actions(), h.journal))
			}
			reasons := skipReasons(t, h.journal.actions(), h.journal)
			if tc.skipReason == "" {
				if len(reasons) != 0 {
					t.Fatalf("unexpected skips = %v", reasons)
				}
				if specs[0].Classification != leaf.DataClassificationRestricted {
					t.Fatalf("engaged classification = %q, want restricted", specs[0].Classification)
				}
				return
			}
			if !slices.Contains(reasons, tc.skipReason) {
				t.Fatalf("skip reasons = %v, want %s", reasons, tc.skipReason)
			}
			if countAction(h.journal.actions(), daemon.EventPlanningToolsUnported) != 0 {
				t.Fatal("destination skip journaled unported tools")
			}
		})
	}
}

func gateMatrixConfig(
	toolsEnabled bool, maxRounds float64, portals []schemas.PortalPermissions, guardrail *schemas.GuardrailConfig,
) func() daemon.PlanningConfigSnapshot {
	return daemon.StaticPlanningConfig(l1.StartupConfig{
		Config: schemas.Config{
			Planning: schemas.PlanningConfig{
				ToolsEnabled: toolsEnabled, MaxToolRounds: maxRounds,
				MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
				MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
			},
			Portals: portals, Guardrail: guardrail,
		},
		Generation: "gen-1",
	})
}

func gateMatrixSkillLoader() *scriptedSkillLoader {
	return &scriptedSkillLoader{results: []daemon.SkillLoadResult{{Match: &l0.SkillMatchResult{
		Matched:        []l0.SkillMatch{{SkillID: "alpha", Confidence: 1}},
		TotalAvailable: 1, MaxPerRequest: 5, TriggersSourceByName: map[string]string{"alpha": "authored"},
	}}}}
}

//nolint:gocognit,gocyclo // The skip matrix checks every gate check in order through the real config struct.
func TestPlanningGateSkipMatrix(t *testing.T) {
	type gateCase struct {
		name           string
		configure      func(*daemon.PlanContinuationConfig)
		request        string
		skip           string
		engaged        bool
		attempts       int
		park           bool
		preGateRow     bool
		missingBinding bool
		refusal        string
	}
	remoteInternal := func(t *testing.T) func(*daemon.PlanContinuationConfig) {
		t.Helper()
		ai := localCompatAI(string(leaf.ProviderOpenAIChat))
		source := compatibleToolsSource(leaf.DataClassificationInternal, []string{"127.0.0.1:43210"}, ai)
		return func(cfg *daemon.PlanContinuationConfig) {
			cfg.ConfigSource = source
			cfg.ProviderSelection = l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat}
			cfg.RemoteCeiling = remoteCeilingFromSource(source)
		}
	}
	cases := []gateCase{
		{
			name: "tools disabled", request: portalPlanningRequest, attempts: 1,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = gateMatrixConfig(false, 2, defaultToolsPortals(), nil)
			},
		},
		{
			name: "single round disabled", request: portalPlanningRequest, attempts: 1,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = gateMatrixConfig(true, 1, defaultToolsPortals(), nil)
			},
		},
		{
			name: "provider unsupported", request: portalPlanningRequest, skip: "provider_unsupported",
			attempts: 1, preGateRow: true,
			configure: func(cfg *daemon.PlanContinuationConfig) { cfg.ProviderSelection = l0.ProviderSelection{} },
		},
		{
			name: "route checked before portal", request: portalPlanningRequest, skip: "provider_unsupported",
			attempts: 1, preGateRow: true,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ProviderSelection = l0.ProviderSelection{}
				cfg.ConfigSource = gateMatrixConfig(true, 2, nil, nil)
			},
		},
		{
			name: "request has no portal", request: retryRequest, skip: "no_portal",
			attempts: 1, preGateRow: true,
		},
		{
			name: "portal not configured", request: portalPlanningRequest, skip: "no_portal",
			attempts: 1, preGateRow: true,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = gateMatrixConfig(true, 2, nil, nil)
			},
		},
		{
			name: "missing binding", request: portalPlanningRequest, skip: "portal_read_denied",
			attempts: 0, park: true, preGateRow: true, missingBinding: true,
		},
		{
			name: "revoked binding", request: portalPlanningRequest, skip: "portal_read_denied",
			attempts: 0, park: true, preGateRow: true, refusal: "grant_revoked",
		},
		{
			name: "portal role denied", request: portalPlanningRequest, skip: "portal_read_denied",
			attempts: 1, preGateRow: true,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = gateMatrixConfig(true, 2, []schemas.PortalPermissions{{
					Alias: "docs", AgentsAllowed: []string{"other"},
					Operations: []leaf.PortalOperation{leaf.PortalOperationRead},
				}}, nil)
			},
		},
		{
			name: "guardrail enabled", request: portalPlanningRequest, skip: "guardrail_unported",
			attempts: 1,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = gateMatrixConfig(true, 2, defaultToolsPortals(),
					&schemas.GuardrailConfig{Enabled: true})
			},
		},
		{
			name: "guardrail disabled", request: portalPlanningRequest, engaged: true, attempts: 1,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = gateMatrixConfig(true, 2, defaultToolsPortals(),
					&schemas.GuardrailConfig{Enabled: false})
			},
		},
		{
			name: "guardrail absent", request: portalPlanningRequest, engaged: true, attempts: 1,
		},
		{
			name: "guardrail before offer", request: portalPlanningRequest, skip: "guardrail_unported",
			attempts: 1,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = gateMatrixConfig(true, 2, defaultToolsPortals(),
					&schemas.GuardrailConfig{Enabled: true})
				cfg.BlueprintGrant.Tools = nil
			},
		},
		{
			name: "empty narrowed offer", request: portalPlanningRequest, skip: "no_granted_tools",
			attempts:  1,
			configure: func(cfg *daemon.PlanContinuationConfig) { cfg.BlueprintGrant.Tools = nil },
		},
		{
			name: "offer before destination", request: portalPlanningRequest, skip: "no_granted_tools",
			attempts: 1,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				setup := remoteInternal(t)
				setup(cfg)
				cfg.BlueprintGrant.Tools = nil
			},
		},
		{
			name: "remote internal ceiling", request: portalPlanningRequest, skip: "classification_exceeds_destination",
			attempts: 1,
			configure: func(cfg *daemon.PlanContinuationConfig) {
				remoteInternal(t)(cfg)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			portal := newToolsPortal()
			if tc.missingBinding {
				portal.found = false
			}
			if tc.refusal != "" {
				portal.refusal = tc.refusal
			}
			attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
			loader := gateMatrixSkillLoader()
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				configureEngagedTools(cfg, portal, portal, portal)
				cfg.Skills = loader
				cfg.Attempts = attempts.RunPlanAttempt
				if tc.configure != nil {
					tc.configure(cfg)
				}
			})
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, tc.request)); err != nil {
				t.Fatal(err)
			}
			reasons := skipReasons(t, h.journal.actions(), h.journal)
			if tc.skip == "" {
				if len(reasons) != 0 {
					t.Fatalf("unexpected skip reasons = %v", reasons)
				}
			} else if !slices.Equal(reasons, []string{tc.skip}) {
				t.Fatalf("skip reasons = %v, want [%s]", reasons, tc.skip)
			}
			specs, prompts := attempts.recorded()
			if len(specs) != tc.attempts {
				t.Fatalf("attempts = %d, want %d", len(specs), tc.attempts)
			}
			if tc.attempts == 1 {
				if (specs[0].PlanningTools != nil) != tc.engaged {
					t.Fatalf("engaged = %t, want %t", specs[0].PlanningTools != nil, tc.engaged)
				}
				if tc.engaged && specs[0].Classification != leaf.DataClassificationRestricted {
					t.Fatalf("engaged classification = %q", specs[0].Classification)
				}
			}
			if tc.skip == "guardrail_unported" {
				if countAction(h.journal.actions(), daemon.EventPlanningToolLoopCompleted) != 0 ||
					countAction(h.journal.actions(), "dynamic_tool_call") != 0 {
					t.Fatal("guardrail skip kept tool results")
				}
				if len(prompts) == 1 && strings.Contains(prompts[0], leaf.PlanningToolResultTag) {
					t.Fatal("guardrail skip sent tool results")
				}
			}
			if tc.park && lastRunState(t, h.journal) != leaf.RunStateParked {
				t.Fatalf("run state = %s, want parked", lastRunState(t, h.journal))
			}
			actions := h.journal.actions()
			skipIndex := slices.Index(actions, daemon.EventPlanningToolsSkipped)
			skillsIndex := slices.Index(actions, daemon.EventSkillsMatchCompleted)
			if skipIndex >= 0 && skillsIndex >= 0 {
				if tc.preGateRow && skipIndex > skillsIndex {
					t.Fatalf("pre-gate skip index %d after skills row %d", skipIndex, skillsIndex)
				}
				if !tc.preGateRow && skipIndex < skillsIndex {
					t.Fatalf("post-gate skip index %d before skills row %d", skipIndex, skillsIndex)
				}
			}
		})
	}
}

//nolint:gocyclo // The empty-listing test checks the gate, base prompt and sent body.
func TestEmptyListingEngagedRoundRefusesInternalDestination(t *testing.T) {
	portal := newToolsPortal()
	portal.listing = nil
	portal.afterList = func() { portal.listing = []string{"created-after-listing.txt"} }
	ai := localCompatAI(string(leaf.ProviderOpenAIChat))
	source := compatibleToolsSource(leaf.DataClassificationInternal, []string{"127.0.0.1:43210"}, ai)
	sender := compatiblePlanSender(validPlanReply)
	provider := providerBrokerFromSource(t, source, &providerTestJournal{}, sender)
	attempts := &providerPeerAttempts{provider: provider}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		configureEngagedTools(cfg, portal, portal, portal)
		cfg.ConfigSource = source
		cfg.ProviderSelection = l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat}
		cfg.RemoteCeiling = remoteCeilingFromSource(source)
		cfg.Attempts = attempts.RunPlanAttempt
	})
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
		t.Fatal(err)
	}
	reasons := skipReasons(t, h.journal.actions(), h.journal)
	if !slices.Equal(reasons, []string{"classification_exceeds_destination"}) {
		t.Fatalf("skip reasons = %v, want classification_exceeds_destination", reasons)
	}
	if portal.listCalls != 1 {
		t.Fatalf("broker listing calls = %d, want 1", portal.listCalls)
	}
	specs := attempts.recorded()
	if len(specs) != 1 || specs[0].PlanningTools != nil {
		t.Fatalf("attempts = %+v, want one base single call", specs)
	}
	if specs[0].Classification != leaf.DataClassificationInternal {
		t.Fatalf("empty-listing base classification = %q, want internal", specs[0].Classification)
	}
	if !strings.Contains(specs[0].Prompt, "Portal directory is empty.") ||
		strings.Contains(specs[0].Prompt, "created-after-listing.txt") ||
		strings.Contains(specs[0].Prompt, leaf.PlanningToolResultTag) {
		t.Fatalf("fallback prompt = %q", specs[0].Prompt)
	}
	if sender.count() != 1 {
		t.Fatalf("fallback sends = %d, want 1", sender.count())
	}
	body := string(sender.permits[0].Body())
	if strings.Contains(body, "created-after-listing.txt") ||
		strings.Contains(body, "TOOL_RESULT_SENTINEL") ||
		strings.Contains(body, leaf.PlanningToolResultTag) {
		t.Fatalf("fallback body carries portal content: %s", body)
	}
	if countAction(h.journal.actions(), daemon.EventPlanningToolsUnported) != 0 {
		t.Fatal("destination skip journaled unported tools")
	}
	if got := lastRunState(t, h.journal); got != leaf.RunStateAwaitingPlanApproval {
		t.Fatalf("run state = %s, want awaiting plan approval", got)
	}
}

//nolint:gocognit,gocyclo // The fallback test checks the gate, provider denial and parked outcome together.
func TestFallbackAfterRefusalSendsNoDeniedData(t *testing.T) {
	t.Run("classification ceiling parks restricted base prompt with zero sends", func(t *testing.T) {
		portal := newToolsPortal()
		portal.listing = []string{"src/alpha.ts"}
		ai := localCompatAI(string(leaf.ProviderOpenAIChat))
		source := compatibleToolsSource(leaf.DataClassificationInternal, []string{"127.0.0.1:43210"}, ai)
		sender := compatiblePlanSender(validPlanReply)
		providerJournal := &providerTestJournal{}
		provider := providerBrokerFromSource(t, source, providerJournal, sender)
		attempts := &providerPeerAttempts{provider: provider}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			configureEngagedTools(cfg, portal, portal, portal)
			cfg.ConfigSource = source
			cfg.ProviderSelection = l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat}
			cfg.RemoteCeiling = remoteCeilingFromSource(source)
			cfg.Attempts = attempts.RunPlanAttempt
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
			t.Fatal(err)
		}
		reasons := skipReasons(t, h.journal.actions(), h.journal)
		if !slices.Equal(reasons, []string{"classification_exceeds_destination"}) {
			t.Fatalf("skip reasons = %v, want classification_exceeds_destination", reasons)
		}
		specs := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools != nil {
			t.Fatalf("specs = %+v, want one base single call", specs)
		}
		if specs[0].Classification != leaf.DataClassificationRestricted ||
			strings.Contains(specs[0].Prompt, "TOOL_RESULT_SENTINEL") ||
			strings.Contains(specs[0].Prompt, leaf.PlanningToolResultTag) {
			t.Fatalf("fallback spec = %+v", specs[0])
		}
		if sender.count() != 0 {
			t.Fatalf("fallback sends = %d, want 0", sender.count())
		}
		if lastRunState(t, h.journal) != leaf.RunStateParked {
			t.Fatalf("run state = %s, want parked", lastRunState(t, h.journal))
		}
		if !slices.Contains(providerJournal.actions(), daemon.EventEgressDenied) {
			t.Fatalf("provider actions = %v, want egress denied", providerJournal.actions())
		}
	})
	t.Run("revoked binding parks without fallback", func(t *testing.T) {
		portal := newToolsPortal()
		portal.refusal = "grant_revoked"
		attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
		h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
			configureEngagedTools(cfg, portal, portal, portal)
			cfg.Attempts = attempts.RunPlanAttempt
		})
		if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
			t.Fatal(err)
		}
		reasons := skipReasons(t, h.journal.actions(), h.journal)
		if !slices.Equal(reasons, []string{"portal_read_denied"}) {
			t.Fatalf("skip reasons = %v", reasons)
		}
		specs, _ := attempts.recorded()
		if len(specs) != 0 || lastRunState(t, h.journal) != leaf.RunStateParked {
			t.Fatalf("attempts = %d, state = %s", len(specs), lastRunState(t, h.journal))
		}
		if countAction(h.journal.actions(), daemon.EventPlanningToolLoopAborted) != 0 {
			t.Fatal("revoked binding fallback ran the loop")
		}
	})
}

func TestLoopFailureUsesRunOutcome(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		state  leaf.RunState
		park   bool
	}{
		{name: "protocol violation", reason: string(leaf.ProviderResponseInvalid), state: leaf.RunStateFailed},
		{name: "provider failure", reason: string(leaf.ProviderErrorReason), state: leaf.RunStateFailed},
		{name: "paid budget", reason: leaf.CostBudgetReasonExceeded, state: leaf.RunStateParked, park: true},
		{
			name: "pricing unavailable", reason: leaf.CostBudgetReasonPricingUnavailable,
			state: leaf.RunStateParked, park: true,
		},
		{
			name: "destination unregistered", reason: string(leaf.ProviderDestinationUnregistered),
			state: leaf.RunStateParked, park: true,
		},
		{
			name: "classification denied", reason: string(leaf.ProviderClassificationDenied),
			state: leaf.RunStateParked, park: true,
		},
		{
			name: "network permission denied", reason: string(leaf.ProviderNetPermissionDenied),
			state: leaf.RunStateParked, park: true,
		},
		{
			name: "purpose not allowed", reason: string(leaf.ProviderPurposeNotAllowed),
			state: leaf.RunStateParked, park: true,
		},
		{
			name: "portal binding stale", reason: string(leaf.ProviderPortalBindingStale),
			state: leaf.RunStateParked, park: true,
		},
		{
			name: "context budget exceeded", reason: string(leaf.ProviderContextBudgetExceeded),
			state: leaf.RunStateFailed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			portal := newToolsPortal()
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				configureEngagedTools(cfg, portal, portal, portal)
			}, daemon.PlanAttemptResult{Category: daemon.AttemptCategoryFailed, Reason: tc.reason})
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
				t.Fatal(err)
			}
			assertLoopFailureOutcome(t, h, tc.reason, tc.state, tc.park)
		})
	}
}

func assertLoopFailureOutcome(
	t *testing.T, h retryHarness, reason string, wantState leaf.RunState, park bool,
) {
	t.Helper()
	if got := lastRunState(t, h.journal); got != wantState {
		t.Fatalf("state = %q, want %q", got, wantState)
	}
	if h.attempts.count() != 1 {
		t.Fatalf("attempts = %d, want 1", h.attempts.count())
	}
	event := lastRunEvent(t, h.journal)
	if park {
		if !event.EscalationID.IsSet() || !event.EscalationDigest.IsSet() {
			t.Fatalf("park event = %+v, want escalation", event)
		}
		assertEscalationMatches(t, h, event)
		if countAction(h.journal.actions(), l1.JournalActionSecurityEvaluated) == 0 &&
			reason == string(leaf.ProviderPortalBindingStale) {
			t.Fatal("access refusal parked without security row")
		}
		return
	}
	if event.EscalationID.IsSet() || event.EscalationDigest.IsSet() {
		t.Fatalf("failed run has escalation: %+v", event)
	}
	if got := failedReason(t, h.journal); got != reason {
		t.Fatalf("request.failed reason = %q, want %q", got, reason)
	}
}

type switchingPlanningConfigSource struct {
	mu        sync.Mutex
	snapshots []daemon.PlanningConfigSnapshot
	calls     int
}

func (s *switchingPlanningConfigSource) Current() daemon.PlanningConfigSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	index := min(s.calls-1, len(s.snapshots)-1)
	return s.snapshots[index]
}

func (s *switchingPlanningConfigSource) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func fixedRemoteCeiling(cfg schemas.Config) func(l0.CompatibleRoute) (leaf.DataClassification, bool) {
	return func(route l0.CompatibleRoute) (leaf.DataClassification, bool) {
		var allowNet []string
		if cfg.System.HasAllowNet {
			allowNet = cfg.System.AllowNet
		}
		return brokerpkg.DestinationCeiling(cfg.Security.Egress, allowNet, route)
	}
}

func egressConfigGeneration(t *testing.T, journal *providerTestJournal, action string) string {
	t.Helper()
	row := journal.recordFor(t, action)
	var payload struct {
		ConfigGeneration string `json:"config_generation"`
	}
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		t.Fatalf("decode %s payload: %v", action, err)
	}
	return payload.ConfigGeneration
}

//nolint:gocognit,nestif // The table reloads both ceilings and checks the gate and broker together.
func TestRemoteGateAndEgressUseOneSnapshot(t *testing.T) {
	cases := []struct {
		name    string
		startup leaf.DataClassification
		reload  leaf.DataClassification
		engaged bool
	}{
		{
			name: "startup restricted, reload lowered to internal", startup: leaf.DataClassificationRestricted,
			reload: leaf.DataClassificationInternal, engaged: true,
		},
		{
			name: "startup internal, reload raised to restricted", startup: leaf.DataClassificationInternal,
			reload: leaf.DataClassificationRestricted, engaged: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			allowNet := []string{"127.0.0.1:43210"}
			ai := localCompatAI(string(leaf.ProviderOpenAIChat))
			startupConfig := compatibleToolsSource(tc.startup, allowNet, ai)().Config
			reloadedConfig := compatibleToolsSource(tc.reload, allowNet, ai)().Config
			startup := l1.StartupConfig{Config: startupConfig, Generation: "gen-start"}
			fixture := &reloadConfigFixture{}
			fixture.set(l1.StartupConfig{Config: reloadedConfig, Generation: "gen-reloaded"}, nil)
			source := daemon.NewReloadablePlanningConfig(
				startup, fixture.load, &providerTestJournal{},
				func() time.Time { return time.Unix(100, 0).UTC() },
				func() (string, error) { return "reload-id", nil },
				slog.New(slog.DiscardHandler),
			)
			if err := source.Reload(t.Context()); err != nil {
				t.Fatalf("Reload: %v", err)
			}
			// The restart-only ceiling keeps the startup value while the active generation advances.
			if got := source.Current().Config.Security.Egress.Destinations[0].MaxClassification; got != tc.startup {
				t.Fatalf("reloaded ceiling = %q, want startup %q", got, tc.startup)
			}
			portal := newToolsPortal()
			attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				configureEngagedTools(cfg, portal, portal, portal)
				cfg.ConfigSource = source.Current
				cfg.ProviderSelection = l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat}
				cfg.RemoteCeiling = fixedRemoteCeiling(startup.Config)
				cfg.Attempts = attempts.RunPlanAttempt
			})
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
				t.Fatalf("ContinueAdmitted: %v", err)
			}
			specs, _ := attempts.recorded()
			if len(specs) != 1 {
				t.Fatalf("attempts = %d, want 1", len(specs))
			}
			if engaged := specs[0].PlanningTools != nil; engaged != tc.engaged {
				t.Fatalf("gate engaged = %t, want %t (skips=%v)", engaged, tc.engaged,
					skipReasons(t, h.journal.actions(), h.journal))
			}

			journal := &providerTestJournal{}
			cfg := validProviderConfig(journal, &fakeProviderSender{}, &logBuffer{})
			cfg.Config = startup.Config
			cfg.ConfigGeneration = startup.Generation
			cfg.CurrentGeneration = func() string { return source.Current().Generation }
			provider := admittedProvider(t, cfg)
			call := sampleAdmittedCall()
			call.Classification = leaf.DataClassificationRestricted
			_, err := provider.Complete(t.Context(), call)
			activeGeneration := source.Current().Generation
			// exactl daemon status reports PlanningConfig.Current().Generation; the broker
			// egress row must carry that active generation.
			if tc.engaged {
				if err != nil {
					t.Fatalf("broker refused the engaged route: %v", err)
				}
				if got := egressConfigGeneration(t, journal, daemon.EventEgressAllowed); got != activeGeneration {
					t.Fatalf("broker.egress.allowed config_generation = %q, want %q", got, activeGeneration)
				}
			} else {
				if err == nil {
					t.Fatal("broker allowed the route the gate skipped")
				}
				if got := egressConfigGeneration(t, journal, daemon.EventEgressDenied); got != activeGeneration {
					t.Fatalf("broker.egress.denied config_generation = %q, want %q", got, activeGeneration)
				}
			}
		})
	}
}

func TestRunSnapshotGovernsGateAndAnalyzer(t *testing.T) {
	initial := daemon.PlanningConfigSnapshot{
		Config: schemas.Config{
			Planning: schemas.PlanningConfig{
				ToolsEnabled: true, MaxToolRounds: 2,
				MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
				MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
			},
			Portals: defaultToolsPortals(),
			RequestAnalysis: schemas.RequestAnalysisConfig{
				Enabled: true, Mode: leaf.AnalysisModeHeuristic,
				ActionabilityThreshold: 60,
			},
		},
		Generation: "gen-1",
	}
	reloaded := daemon.PlanningConfigSnapshot{
		Config: schemas.Config{
			Planning: schemas.PlanningConfig{
				ToolsEnabled: true, MaxToolRounds: 2,
				MaxToolResultTokens:  leaf.DefaultPlanningMaxToolResultTokens,
				MaxToolCallsPerRound: leaf.DefaultPlanningMaxToolCallsPerRound,
			},
			Portals:   defaultToolsPortals(),
			Guardrail: &schemas.GuardrailConfig{Enabled: true},
			RequestAnalysis: schemas.RequestAnalysisConfig{
				Enabled: true, Mode: leaf.AnalysisModeLLM,
				ActionabilityThreshold: 60,
			},
		},
		Generation: "gen-2",
	}
	source := &switchingPlanningConfigSource{snapshots: []daemon.PlanningConfigSnapshot{initial, reloaded}}
	portal := newToolsPortal()
	attempts := &specRecordingAttempts{replies: []daemon.PlanAttemptResult{completedReply(validPlanReply)}}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		configureEngagedTools(cfg, portal, portal, portal)
		cfg.ConfigSource = source.Current
		cfg.Attempts = attempts.RunPlanAttempt
	})
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
		t.Fatal(err)
	}
	if got := source.count(); got != 1 {
		t.Fatalf("ConfigSource.Current calls = %d, want 1", got)
	}
	reasons := skipReasons(t, h.journal.actions(), h.journal)
	if len(reasons) != 0 {
		t.Fatalf("skip reasons = %v, want none from initial snapshot", reasons)
	}
	specs, _ := attempts.recorded()
	if len(specs) != 1 || specs[0].PlanningTools == nil {
		t.Fatalf("attempts = %+v, want engaged from initial snapshot", specs)
	}
	rows := analysisRows(t, h.journal)
	if len(rows) != 1 {
		t.Fatalf("request.analyzed rows = %d, want 1", len(rows))
	}
	var payload struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Mode != string(leaf.AnalysisModeHeuristic) {
		t.Fatalf("analysis mode = %q, want heuristic from initial snapshot", payload.Mode)
	}
}
