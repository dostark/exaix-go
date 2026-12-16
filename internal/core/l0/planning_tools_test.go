package l0

import (
	"encoding/json"
	"math"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const planningToolsFixturePath = "testdata/reference/planning_tools.json"

type planningToolsFixture struct {
	SchemaVersion     int                           `json:"schema_version"`
	Suite             string                        `json:"suite"`
	Reference         string                        `json:"reference"`
	Lockfile          string                        `json:"lockfile"`
	Catalog           []Tool                        `json:"catalog"`
	NativeDefinitions []recordedNativeToolDef       `json:"native_definitions"`
	RoundPolicy       []recordedRoundPolicyCase     `json:"round_policy"`
	SkillTools        []recordedSkillToolsCase      `json:"skill_tools"`
	PortalOperation   []recordedPortalOperationCase `json:"portal_operation"`
}

type recordedNativeToolDef struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	InputSchema ToolSchema `json:"inputSchema"`
}

type recordedToolsBlock struct {
	StrictParams         bool                `json:"strict_params"`
	ParallelCalls        leaf.ToolsRoundMode `json:"parallel_calls"`
	MaxCallsPerTurn      int                 `json:"max_calls_per_turn"`
	MaxConcurrentCalls   int                 `json:"max_concurrent_calls"`
	MaxResponseCalls     int                 `json:"max_response_calls"`
	MaxCallArgumentBytes int                 `json:"max_call_argument_bytes"`
	MaxRoundReplayBytes  int                 `json:"max_round_replay_bytes"`
	MaxResultTokens      int                 `json:"max_result_tokens"`
}

type recordedPlanningBlock struct {
	ToolsEnabled         bool    `json:"tools_enabled"`
	MaxToolRounds        float64 `json:"max_tool_rounds"`
	MaxToolResultTokens  float64 `json:"max_tool_result_tokens"`
	MaxToolCallsPerRound float64 `json:"max_tool_calls_per_round"`
}

type recordedRoundPolicy struct {
	Mode             leaf.ToolsRoundMode `json:"mode"`
	ExecutionCap     int                 `json:"executionCap"`
	Concurrency      int                 `json:"concurrency"`
	MaxResponseCalls int                 `json:"maxResponseCalls"`
	MaxArgumentBytes int                 `json:"maxArgumentBytes"`
	MaxReplayBytes   int                 `json:"maxReplayBytes"`
	ResultTokenCap   int                 `json:"resultTokenCap"`
}

type recordedRoundPolicyCase struct {
	ID       string                `json:"id"`
	Tools    recordedToolsBlock    `json:"tools"`
	Planning recordedPlanningBlock `json:"planning"`
	Loop     leaf.ToolsRoundLoop   `json:"loop"`
	Expected *recordedRoundPolicy  `json:"expected"`
	Error    *string               `json:"error"`
}

type recordedSkillToolsCase struct {
	ID                string     `json:"id"`
	MatchedSkillTools [][]string `json:"matched_skill_tools"`
	PermittedTools    []string   `json:"permitted_tools"`
	PermittedDeclared bool       `json:"permitted_declared"`
	Expected          []string   `json:"expected"`
}

type recordedPortalPermissions struct {
	Alias         string                 `json:"alias"`
	TargetPath    string                 `json:"target_path"`
	DefaultBranch string                 `json:"default_branch"`
	AgentsAllowed []string               `json:"agents_allowed"`
	Operations    []leaf.PortalOperation `json:"operations"`
}

type recordedPortalOperationCase struct {
	ID        string                      `json:"id"`
	Portals   []recordedPortalPermissions `json:"portals"`
	Alias     string                      `json:"alias"`
	AgentRole string                      `json:"agent_role"`
	Operation leaf.PortalOperation        `json:"operation"`
	Allowed   bool                        `json:"allowed"`
}

func loadPlanningToolsReference(t *testing.T) planningToolsFixture {
	t.Helper()
	raw, err := referenceTree.ReadFile(planningToolsFixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", planningToolsFixturePath, err)
	}
	var fixture planningToolsFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode %s: %v", planningToolsFixturePath, err)
	}
	if fixture.SchemaVersion != 1 || fixture.Reference != pinnedParent {
		t.Fatalf("unexpected fixture provenance: version=%d ref=%q", fixture.SchemaVersion, fixture.Reference)
	}
	return fixture
}

func assertToolSchemaEqual(t *testing.T, name string, got, want ToolSchema) {
	t.Helper()
	if got.Type != want.Type {
		t.Errorf("%s: schema type = %q, want %q", name, got.Type, want.Type)
	}
	if len(got.Properties) != len(want.Properties) {
		t.Errorf("%s: properties count = %d, want %d", name, len(got.Properties), len(want.Properties))
		return
	}
	for key, wantProp := range want.Properties {
		gotProp, ok := got.Properties[key]
		if !ok {
			t.Errorf("%s: missing property %q", name, key)
			continue
		}
		gotJSON, err := json.Marshal(gotProp)
		if err != nil {
			t.Fatal(err)
		}
		wantJSON, err := json.Marshal(wantProp)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("%s.%s = %s, want %s", name, key, gotJSON, wantJSON)
		}
	}
	gotReq := nonNilStrings(got.Required)
	wantReq := nonNilStrings(want.Required)
	if !slices.Equal(gotReq, wantReq) {
		t.Errorf("%s: required = %v, want %v", name, gotReq, wantReq)
	}
}

func nonNilStrings(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}

func assertCatalogToolMatches(t *testing.T, idx int, tool, want Tool, nativeDef recordedNativeToolDef) {
	t.Helper()
	if tool.Name != want.Name {
		t.Errorf("index %d: name = %q, want %q", idx, tool.Name, want.Name)
	}
	if tool.Description != want.Description {
		t.Errorf("%s: description mismatch\ngot:  %q\nwant: %q", tool.Name, tool.Description, want.Description)
	}
	if (tool.NativeDescription == nil) != (want.NativeDescription == nil) ||
		(tool.NativeDescription != nil && *tool.NativeDescription != *want.NativeDescription) {
		t.Errorf("%s: nativeDescription mismatch", tool.Name)
	}
	if tool.SideEffectScope == nil || want.SideEffectScope == nil || *tool.SideEffectScope != *want.SideEffectScope {
		t.Errorf("%s: sideEffectScope = %v, want %v", tool.Name, tool.SideEffectScope, want.SideEffectScope)
	}
	assertToolSchemaEqual(t, tool.Name, tool.Parameters, want.Parameters)

	gotNativeDesc := tool.Description
	if tool.NativeDescription != nil {
		gotNativeDesc = *tool.NativeDescription
	}
	if tool.Name != nativeDef.Name || gotNativeDesc != nativeDef.Description {
		t.Errorf("%s: native def mismatch: got (%q, %q) want (%q, %q)",
			tool.Name, tool.Name, gotNativeDesc, nativeDef.Name, nativeDef.Description)
	}
	assertToolSchemaEqual(t, tool.Name+"(native)", tool.Parameters, nativeDef.InputSchema)
}

func TestPlanningToolCatalogMatchesReference(t *testing.T) {
	fixture := loadPlanningToolsReference(t)
	got := PlanningToolCatalog()
	if len(got) != len(fixture.Catalog) || len(got) != len(fixture.NativeDefinitions) {
		t.Fatalf(
			"catalog length = %d, want %d (native=%d)",
			len(got), len(fixture.Catalog), len(fixture.NativeDefinitions),
		)
	}
	for i, want := range fixture.Catalog {
		assertCatalogToolMatches(t, i, got[i], want, fixture.NativeDefinitions[i])
	}
}

func assertRoundPolicyCase(t *testing.T, tc recordedRoundPolicyCase) {
	t.Helper()
	toolsCfg := schemas.ToolsConfig{
		StrictParams:         tc.Tools.StrictParams,
		ParallelCalls:        tc.Tools.ParallelCalls,
		MaxCallsPerTurn:      tc.Tools.MaxCallsPerTurn,
		MaxConcurrentCalls:   tc.Tools.MaxConcurrentCalls,
		MaxResponseCalls:     tc.Tools.MaxResponseCalls,
		MaxCallArgumentBytes: tc.Tools.MaxCallArgumentBytes,
		MaxRoundReplayBytes:  tc.Tools.MaxRoundReplayBytes,
		MaxResultTokens:      tc.Tools.MaxResultTokens,
	}
	planningCfg := schemas.PlanningConfig{
		ToolsEnabled:         tc.Planning.ToolsEnabled,
		MaxToolRounds:        tc.Planning.MaxToolRounds,
		MaxToolResultTokens:  tc.Planning.MaxToolResultTokens,
		MaxToolCallsPerRound: tc.Planning.MaxToolCallsPerRound,
	}
	got, err := ResolveToolsRoundPolicy(toolsCfg, planningCfg, tc.Loop)
	if tc.Error != nil {
		if err == nil {
			t.Fatalf("expected error %q, got policy %+v", *tc.Error, got)
		}
		return
	}
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := ToolsRoundPolicy{
		Mode:             tc.Expected.Mode,
		ExecutionCap:     tc.Expected.ExecutionCap,
		Concurrency:      tc.Expected.Concurrency,
		MaxResponseCalls: tc.Expected.MaxResponseCalls,
		MaxArgumentBytes: tc.Expected.MaxArgumentBytes,
		MaxReplayBytes:   tc.Expected.MaxReplayBytes,
		ResultTokenCap:   tc.Expected.ResultTokenCap,
	}
	if got != want {
		t.Fatalf("policy = %+v, want %+v", got, want)
	}
}

func assertBadPlanningFloatsRejected(t *testing.T) {
	t.Helper()
	validTools := schemas.ToolsConfig{
		ParallelCalls:        leaf.ToolsRoundModeAuto,
		MaxCallsPerTurn:      4,
		MaxConcurrentCalls:   4,
		MaxResponseCalls:     64,
		MaxCallArgumentBytes: 65536,
		MaxRoundReplayBytes:  1048576,
		MaxResultTokens:      2048,
	}
	badConfigs := []struct {
		name     string
		planning schemas.PlanningConfig
	}{
		{
			name: "NaN MaxToolRounds",
			planning: schemas.PlanningConfig{
				MaxToolRounds: math.NaN(), MaxToolResultTokens: 2000, MaxToolCallsPerRound: 3,
			},
		},
		{
			name: "Inf MaxToolResultTokens",
			planning: schemas.PlanningConfig{
				MaxToolRounds: 2, MaxToolResultTokens: math.Inf(1), MaxToolCallsPerRound: 3,
			},
		},
		{
			name:     "fractional MaxToolCallsPerRound",
			planning: schemas.PlanningConfig{MaxToolRounds: 2, MaxToolResultTokens: 2000, MaxToolCallsPerRound: 2.5},
		},
		{
			name:     "out-of-range MaxToolRounds",
			planning: schemas.PlanningConfig{MaxToolRounds: 99, MaxToolResultTokens: 2000, MaxToolCallsPerRound: 3},
		},
		{
			name:     "out-of-range MaxToolResultTokens",
			planning: schemas.PlanningConfig{MaxToolRounds: 2, MaxToolResultTokens: 100, MaxToolCallsPerRound: 3},
		},
		{
			name:     "out-of-range MaxToolCallsPerRound",
			planning: schemas.PlanningConfig{MaxToolRounds: 2, MaxToolResultTokens: 2000, MaxToolCallsPerRound: 0},
		},
	}
	for _, bc := range badConfigs {
		t.Run(bc.name, func(t *testing.T) {
			if _, err := ResolveToolsRoundPolicy(validTools, bc.planning, leaf.ToolsRoundLoopPlanning); err == nil {
				t.Fatalf("expected error for %s", bc.name)
			}
		})
	}
}

func TestResolveToolsRoundPolicyMatchesReference(t *testing.T) {
	fixture := loadPlanningToolsReference(t)
	for _, tc := range fixture.RoundPolicy {
		t.Run(tc.ID, func(t *testing.T) {
			assertRoundPolicyCase(t, tc)
		})
	}
	t.Run("bounded float64 conversions reject invalid values", assertBadPlanningFloatsRejected)
}

func TestResolveEffectiveSkillToolsMatchesReference(t *testing.T) {
	fixture := loadPlanningToolsReference(t)
	for _, tc := range fixture.SkillTools {
		t.Run(tc.ID, func(t *testing.T) {
			got := nonNilStrings(
				ResolveEffectiveSkillTools(tc.MatchedSkillTools, tc.PermittedTools, tc.PermittedDeclared),
			)
			want := nonNilStrings(tc.Expected)
			if !slices.Equal(got, want) {
				t.Fatalf("effective skill tools = %v, want %v", got, want)
			}
		})
	}
}

func TestCheckPortalOperationAllowedMatchesReference(t *testing.T) {
	fixture := loadPlanningToolsReference(t)
	for _, tc := range fixture.PortalOperation {
		t.Run(tc.ID, func(t *testing.T) {
			portals := make([]schemas.PortalPermissions, 0, len(tc.Portals))
			for _, p := range tc.Portals {
				portals = append(portals, schemas.PortalPermissions{
					Alias:         p.Alias,
					TargetPath:    p.TargetPath,
					DefaultBranch: p.DefaultBranch,
					AgentsAllowed: p.AgentsAllowed,
					Operations:    p.Operations,
				})
			}
			got := CheckPortalOperationAllowed(portals, tc.Alias, tc.AgentRole, tc.Operation)
			if got != tc.Allowed {
				t.Fatalf("CheckPortalOperationAllowed(%q, %q, %q) = %v, want %v",
					tc.Alias, tc.AgentRole, tc.Operation, got, tc.Allowed)
			}
		})
	}
}

type offerSpecCase struct {
	name         string
	access       []string
	skillTools   [][]string
	wantOffered  []string
	wantUnported []string
}

func assertOfferNarrowingCase(
	t *testing.T,
	tc offerSpecCase,
	ported, forbidden []string,
	catalogSet map[string]struct{},
) {
	t.Helper()
	offer := ResolvePlanningToolOffer(tc.access, tc.skillTools, ported)
	gotNames := make([]string, 0, len(offer.Offered))
	for _, tool := range offer.Offered {
		gotNames = append(gotNames, tool.Name)
		if _, ok := catalogSet[tool.Name]; !ok {
			t.Errorf("offered tool %q is not in PlanningToolCatalog", tool.Name)
		}
		if slices.Contains(forbidden, tool.Name) || !slices.Contains(tc.access, tool.Name) {
			t.Errorf("offered tool %q widened beyond permitted catalog access", tool.Name)
		}
	}
	for _, name := range offer.Unported {
		if slices.Contains(forbidden, name) || !slices.Contains(tc.access, name) {
			t.Errorf("unported tool %q widened beyond permitted catalog access", name)
		}
	}
	if !slices.Equal(gotNames, tc.wantOffered) {
		t.Errorf("Offered = %v, want %v", gotNames, tc.wantOffered)
	}
	if !slices.Equal(offer.Unported, tc.wantUnported) {
		t.Errorf("Unported = %v, want %v", offer.Unported, tc.wantUnported)
	}
}

func TestPlanningToolOfferNarrowsOnly(t *testing.T) {
	ported := []string{
		string(leaf.ToolReadFile),
		string(leaf.ToolListDirectory),
		string(leaf.ToolSearchFiles),
		string(leaf.ToolGrepSearch),
	}
	defaultReadOnly := append(slices.Clone(ported), string(leaf.ToolGitInfo), string(leaf.ToolSearchMemory))
	forbidden := []string{
		"git_commit", "git_create_branch", "git_worktree",
		"write_file", "patch_file", "run_command",
	}
	catalog := PlanningToolCatalog()
	catalogSet := make(map[string]struct{}, len(catalog))
	for _, tool := range catalog {
		catalogSet[tool.Name] = struct{}{}
	}
	cases := []offerSpecCase{
		{
			name:         "undeclared role default read-only splits into ported and unported in catalog order",
			access:       defaultReadOnly,
			wantOffered:  ported,
			wantUnported: []string{string(leaf.ToolGitInfo), string(leaf.ToolSearchMemory)},
		},
		{
			name:   "git write and non-catalog tools are always dropped",
			access: append(slices.Clone(forbidden), string(leaf.ToolGrepSearch), string(leaf.ToolReadFile)),
			skillTools: [][]string{
				append(slices.Clone(forbidden), string(leaf.ToolReadFile), string(leaf.ToolGrepSearch)),
			},
			wantOffered: []string{string(leaf.ToolReadFile), string(leaf.ToolGrepSearch)},
		},
		{
			name:   "matched skill narrows offer without widening beyond access",
			access: []string{string(leaf.ToolReadFile), string(leaf.ToolListDirectory), string(leaf.ToolGitInfo)},
			skillTools: [][]string{
				{string(leaf.ToolReadFile), string(leaf.ToolGrepSearch), string(leaf.ToolGitInfo)},
			},
			wantOffered:  []string{string(leaf.ToolReadFile)},
			wantUnported: []string{string(leaf.ToolGitInfo)},
		},
		{
			name:        "matched skills with no declared tools do not narrow access",
			access:      []string{string(leaf.ToolSearchFiles), string(leaf.ToolReadFile)},
			skillTools:  [][]string{nil, {}},
			wantOffered: []string{string(leaf.ToolReadFile), string(leaf.ToolSearchFiles)},
		},
		{
			name:       "empty access yields empty offer even if skills declare tools",
			access:     []string{},
			skillTools: [][]string{{string(leaf.ToolReadFile)}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertOfferNarrowingCase(t, tc, ported, forbidden, catalogSet)
		})
	}
}
