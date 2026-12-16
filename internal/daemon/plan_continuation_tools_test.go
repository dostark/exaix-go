package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	return slices.Clone(p.listing), nil
}

func toolsConfigSource(
	guardrail *schemas.GuardrailConfig, portals []schemas.PortalPermissions,
) daemon.PlanningConfigSource {
	return daemon.NewStaticPlanningConfig(l1.StartupConfig{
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
	cfg *daemon.PlanContinuationConfig, portal daemon.PortalBindingReader,
	checker daemon.PortalBindingChecker, listing daemon.PortalContextReader,
) {
	cfg.ConfigSource = toolsConfigSource(nil, defaultToolsPortals())
	cfg.BlueprintGrant = grantCatalogTools()
	cfg.RouteReplay = l0.ReplayGroupedRound
	cfg.Bindings = portal
	cfg.BindingChecker = checker
	cfg.PortalContext = listing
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
				cfg.Attempts = attempts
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
		cfg.Attempts = attempts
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
		BindingChecker: &sequenceBindingChecker{}, Provider: broker, Portal: reader, Journal: journal,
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
			cfg.RouteReplay = ""
			cfg.Attempts = attempts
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
			cfg.Attempts = attempts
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
			cfg.Attempts = attempts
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
			cfg.Attempts = attempts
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
				cfg.Attempts = attempts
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
		cfg.ConfigSource = daemon.NewStaticPlanningConfig(l1.StartupConfig{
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
		cfg.Attempts = attempts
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
		cfg.Attempts = runner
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
		BindingChecker: &sequenceBindingChecker{}, Provider: broker, Portal: r.reader, Journal: r.journal,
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
) daemon.PlanningConfigSource {
	return daemon.NewStaticPlanningConfig(l1.StartupConfig{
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
			cfg.Attempts = attempts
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
			cfg.Attempts = attempts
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
) daemon.PlanningConfigSource {
	return daemon.NewStaticPlanningConfig(l1.StartupConfig{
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
	source daemon.PlanningConfigSource,
) func(l0.CompatibleRoute) (leaf.DataClassification, bool) {
	return func(route l0.CompatibleRoute) (leaf.DataClassification, bool) {
		snapshot := source.Current()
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
				cfg.RouteReplay = l0.ReplayNativeConversation
				cfg.ProviderSelection = tc.selection
				cfg.RemoteCeiling = remoteCeilingFromSource(source)
				cfg.Attempts = attempts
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
