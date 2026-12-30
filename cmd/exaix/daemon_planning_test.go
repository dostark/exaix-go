//go:build linux

package main

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

type trackingPlanningSource struct {
	snapshot daemon.PlanningConfigSnapshot
	calls    int
}

func (s *trackingPlanningSource) Current() daemon.PlanningConfigSnapshot {
	s.calls++
	return s.snapshot
}

func noEnvironment(string) (string, bool) { return "", false }

func TestSuppressedSkillsFromEnvironment(t *testing.T) {
	t.Parallel()
	lookup := func(key string) (string, bool) {
		if key != evalSuppressSkillsEnv {
			t.Errorf("lookup key = %q, want %q", key, evalSuppressSkillsEnv)
		}
		return " a, ,b ", true
	}
	if got, want := suppressedSkillsFromEnvironment(lookup), []string{"a", "b"}; !slices.Equal(got, want) {
		t.Fatalf("suppressed skills = %#v, want %#v", got, want)
	}
	unset := func(string) (string, bool) { return "", false }
	if got := suppressedSkillsFromEnvironment(unset); got == nil || len(got) != 0 {
		t.Fatalf("unset suppressed skills = %#v, want empty list", got)
	}
	startup := l1.StartupConfig{
		Config:     schemas.Config{Agents: schemas.AgentsConfig{DefaultModel: "mock/model"}},
		Generation: "gen-1",
	}
	source := &trackingPlanningSource{snapshot: daemon.PlanningConfigSnapshot{
		Config: startup.Config, Generation: startup.Generation,
	}}
	cfg := planningConfig(
		startup, l0.ProviderSelection{Provider: leaf.ProviderMock, Model: "mock/model"},
		l0.ProviderRoutePlan{}, source.Current, lookup,
	)
	if !slices.Equal(cfg.SuppressedSkills, []string{"a", "b"}) {
		t.Fatalf("config suppressed skills = %#v, want [a b]", cfg.SuppressedSkills)
	}
}

//nolint:gocyclo // The planning config test checks every config-derived field.
func TestOpenDaemonPlanningSetsProviderSelection(t *testing.T) {
	startup := l1.StartupConfig{
		Config: schemas.Config{
			Planning: schemas.PlanningConfig{
				Image: "registry.example/planner@sha256:" +
					"1111111111111111111111111111111111111111111111111111111111111111",
			},
			Agents: schemas.AgentsConfig{DefaultModel: "mock/model"},
		},
		Generation: "gen-42",
	}
	source := &trackingPlanningSource{snapshot: daemon.PlanningConfigSnapshot{
		Config: startup.Config, Generation: startup.Generation,
	}}
	selection := l0.ProviderSelection{Provider: leaf.ProviderMock, Model: "mock-model"}
	cfg := planningConfig(startup, selection, l0.ProviderRoutePlan{}, source.Current, noEnvironment)
	if l0.RouteReplay(cfg.ProviderSelection) != l0.ReplayGroupedRound {
		t.Fatalf("RouteReplay = %q, want %q", l0.RouteReplay(cfg.ProviderSelection), l0.ReplayGroupedRound)
	}
	if cfg.ProviderSelection != selection || cfg.RemoteCeiling == nil {
		t.Fatalf("provider selection = %+v, remote ceiling nil = %t", cfg.ProviderSelection, cfg.RemoteCeiling == nil)
	}
	if cfg.ConfigSource == nil || cfg.ConfigSource().Generation != startup.Generation {
		t.Fatalf("config source generation = %q, want %q", cfg.ConfigSource().Generation, startup.Generation)
	}
	if cfg.Image != startup.Config.Planning.Image || cfg.Model != "mock/model" ||
		cfg.PolicyRevision != startup.Generation || cfg.Clock == nil || cfg.NewID == nil {
		t.Fatalf("planning config = %+v", cfg)
	}
	if !cfg.BlueprintGrant.Read || cfg.BlueprintGrant.Write || cfg.BlueprintGrant.Tenant != attemptSourceTenant {
		t.Fatalf("blueprint grant = %+v", cfg.BlueprintGrant)
	}
	catalog := l0.PlanningToolCatalog()
	if len(cfg.BlueprintGrant.Tools) != len(catalog) {
		t.Fatalf("grant tools = %v, want catalog names", cfg.BlueprintGrant.Tools)
	}
	for index, tool := range catalog {
		if cfg.BlueprintGrant.Tools[index] != tool.Name {
			t.Fatalf("grant tool %d = %q, want %q", index, cfg.BlueprintGrant.Tools[index], tool.Name)
		}
	}
	remote := planningConfig(
		startup, l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat}, l0.ProviderRoutePlan{},
		source.Current, noEnvironment,
	)
	if l0.RouteReplay(remote.ProviderSelection) != l0.ReplayNativeConversation {
		t.Fatalf("remote RouteReplay = %q", l0.RouteReplay(remote.ProviderSelection))
	}
	unsupported := planningConfig(
		startup, l0.ProviderSelection{Provider: leaf.ProviderAnthropic}, l0.ProviderRoutePlan{},
		source.Current, noEnvironment,
	)
	if l0.RouteReplay(unsupported.ProviderSelection) != "" {
		t.Fatalf("unsupported RouteReplay = %q, want empty", l0.RouteReplay(unsupported.ProviderSelection))
	}
}

func TestPlanningConfigRemoteCeilingUsesStartupSnapshot(t *testing.T) {
	ai := &schemas.AiConfig{
		Provider: string(leaf.ProviderOpenAIChat), Model: schemas.Set("compat-fixture-v1"),
		Compatible: &schemas.CompatibleChatOverride{
			Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
			Endpoint:              schemas.Set("http://127.0.0.1:43210/v1/chat/completions"),
			AllowInsecureLoopback: schemas.Set(true),
		},
	}
	startup := l1.StartupConfig{
		Config: schemas.Config{
			System: schemas.SystemConfig{AllowNet: []string{"127.0.0.1:43210"}, HasAllowNet: true},
			Security: schemas.SecurityConfig{Egress: schemas.SecurityEgressConfig{
				MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
				Destinations: []schemas.EgressDestination{{
					ID: "local-fixture", Origin: "http://127.0.0.1:43210",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: leaf.DataClassificationRestricted,
				}},
			}},
			AI: ai,
		},
		Generation: "gen-start",
	}
	source := &trackingPlanningSource{snapshot: daemon.PlanningConfigSnapshot{
		Config: schemas.Config{
			Security: schemas.SecurityConfig{Egress: schemas.SecurityEgressConfig{
				MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
				Destinations: []schemas.EgressDestination{{
					ID: "local-fixture", Origin: "http://127.0.0.1:43210",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: leaf.DataClassificationInternal,
				}},
			}},
			AI: ai,
		},
		Generation: "gen-reloaded",
	}}
	selection := l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat}
	cfg := planningConfig(startup, selection, l0.ProviderRoutePlan{}, source.Current, noEnvironment)
	route, err := l0.ResolveCompatibleRoute(ai)
	if err != nil {
		t.Fatal(err)
	}
	ceiling, ok := cfg.RemoteCeiling(route)
	if !ok || ceiling != leaf.DataClassificationRestricted {
		t.Fatalf("remote ceiling = %q, ok=%t, want startup restricted", ceiling, ok)
	}
	if source.calls != 0 {
		t.Fatalf("planningConfig read the reloaded source %d times", source.calls)
	}
}

func TestOpenDaemonPlanningAcceptsCheckpointerDecorator(t *testing.T) {
	root := t.TempDir()
	store, err := journalstore.Open(filepath.Join(root, "journal.db"), journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	decorated := newCheckpointedJournal(store, nil)
	cfg, err := schemas.DecodeConfig([]byte("[system]\nroot = \".\"\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	startup := l1.StartupConfig{Config: schemas.Config{Paths: cfg.Paths}}
	planning, err := openDaemonPlanning(
		root, startup, l0.ProviderSelection{}, l0.ProviderRoutePlan{}, nil,
		decorated, nil, nil, testPortalAdapter(t), 0, slog.New(slog.DiscardHandler),
	)
	if err != nil {
		t.Fatalf("openDaemonPlanning with decorated journal = %v", err)
	}
	planning.close()
}

func TestOpenDaemonPlanningWiresPlanControl(t *testing.T) {
	t.Parallel()
	const owner = uint32(4242)
	unknownRun := daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanShow,
		RunID: "11111111-1111-4111-8111-111111111111", Peer: daemon.PeerIdentity{UID: owner},
	}
	cases := map[string]func(*planningSetup){
		"full wiring": func(*planningSetup) {},
		"no image":    func(s *planningSetup) { s.startup.Config.Planning.Image = "" },
		"no backend":  func(s *planningSetup) { s.seams = nil },
	}
	for name, adjust := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newPlanningSetup(t)
			s.owner = owner
			adjust(s)
			planning, err := s.open()
			if err != nil || planning.planControl == nil {
				t.Fatalf("open = %v, plan control %v", err, planning.planControl)
			}
			if got := planning.planControl.OwnerUID(); got != owner {
				t.Errorf("plan control owner = %d, want %d", got, owner)
			}
			requireOpenViewRoots(t, planning.requests)
			shown := planning.planControl.Show(t.Context(), unknownRun)
			if shown.OK || shown.Reason != daemon.PlanReasonNotFound {
				t.Errorf("show of an unknown run = %+v, want not_found from the run root", shown)
			}
			foreign := unknownRun
			foreign.Peer = daemon.PeerIdentity{UID: owner + 1}
			refused := planning.planControl.Show(t.Context(), foreign)
			if refused.Reason != daemon.ControlReasonUnauthorized {
				t.Errorf("show for another peer = %+v, want unauthorized", refused)
			}
			requireRunRootUntilClose(t, s.root, planning)
		})
	}
}

// A config reload replaces the source snapshot, so the plan controller must not keep the startup config.
func TestOpenDaemonPlanningPlanControlReadsConfigSource(t *testing.T) {
	t.Parallel()
	s := newPlanningSetup(t)
	s.startup.Config.Portals = []schemas.PortalPermissions{{Alias: "app"}}
	source := &trackingPlanningSource{snapshot: verifiedPlanningSnapshot(1000)}
	s.config = source.Current
	planning, err := s.open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(planning.close)
	seedPlanRun(t, s, planning.runs)
	show := daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanShow, RunID: planControllerRunID,
		Peer: daemon.PeerIdentity{UID: s.owner},
	}
	for _, snapshot := range []daemon.PlanningConfigSnapshot{source.snapshot, verifiedPlanningSnapshot(2000)} {
		source.snapshot = snapshot
		want, digestErr := schemas.ValidationBindingDigest(snapshot.Config.Portals, "app", nil)
		if digestErr != nil {
			t.Fatal(digestErr)
		}
		shown := planning.planControl.Show(t.Context(), show)
		if !shown.OK || shown.Plan.ValidationDigest != want {
			t.Errorf("show = %+v %+v, want validation digest %s of the current snapshot", shown, shown.Plan, want)
		}
	}
}

// verifiedPlanningSnapshot binds the portal to one check whose timeout sets the validation digest.
func verifiedPlanningSnapshot(checkTimeoutMs int) daemon.PlanningConfigSnapshot {
	verification := schemas.PortalVerification{
		Checks: []schemas.VerificationCheck{
			{Kind: "deno_task", DenoTask: schemas.Set(schemas.DenoTaskCheck{Task: "test", Path: "."})},
		},
		CheckTimeoutMs: checkTimeoutMs, OutputMaxChars: 4000,
	}
	return daemon.PlanningConfigSnapshot{Config: schemas.Config{
		Portals: []schemas.PortalPermissions{{Alias: "app", Verification: schemas.Set(verification)}},
	}}
}

//nolint:gocritic // Test helper returns the effect id and encoded slot bytes.
func cmdEffectIntentBytes(
	t *testing.T, runID leaf.RunID, step, round int,
) (leaf.EffectID, []byte) {
	t.Helper()
	effectID, err := l1.EffectID(runID, step, round)
	if err != nil {
		t.Fatal(err)
	}
	operationID, err := l1.OperationID(runID, step, round)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := schemas.EncodeEffectIntent(schemas.EffectIntent{
		EffectID: effectID, RunID: runID, OperationID: operationID,
		IdempotencyKey: "idempotency-" + string(effectID),
		Kind:           leaf.EffectKindRefUpdate,
		Preconditions: []schemas.EffectPrecondition{
			{Name: "base_commit", Value: strings.Repeat("1", 40)},
		},
		PinnedCommitDate: schemas.Set("2026-03-04T05:06:07Z"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return effectID, raw
}

//nolint:gocognit,gocyclo // The test checks slot binding and ignored terminal rounds together.
func TestRunSlotReaderWiredToJournalStore(t *testing.T) {
	t.Run("pending slot reads through RunStepProgress", func(t *testing.T) {
		s := newPlanningSetup(t)
		store := s.journal.Store
		resources := &planningResources{}
		planning, err := openPlanningStores(s.root, s.startup, s.journal, resources)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(resources.close)
		seedPlanRun(t, s, planning.runs)
		effectID, raw := cmdEffectIntentBytes(t, planControllerRunID, 1, 1)
		publishRunSlot(t, planning.runs, planControllerRunID, l1.RunSlotEffect,
			string(effectID), raw)
		progress, err := store.RunStepProgress(t.Context(), planControllerRunID)
		if err != nil {
			t.Fatalf("RunStepProgress: %v", err)
		}
		if progress.PendingStep != 1 || progress.PendingRound != 1 ||
			progress.EffectIntent == nil || progress.EffectIntent.EffectID != effectID ||
			progress.EffectStatus != "" {
			t.Fatalf("progress = %+v", progress)
		}
	})

	t.Run("previous terminal round slot is ignored", func(t *testing.T) {
		s := newPlanningSetup(t)
		store := s.journal.Store
		resources := &planningResources{}
		planning, err := openPlanningStores(s.root, s.startup, s.journal, resources)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(resources.close)
		seedPlanRun(t, s, planning.runs)
		previousID, _ := cmdEffectIntentBytes(t, planControllerRunID, 1, 1)
		publishRunSlot(t, planning.runs, planControllerRunID, l1.RunSlotEffect,
			string(previousID), []byte("{"))
		payload, err := json.Marshal(map[string]any{
			"run_id": string(planControllerRunID), "step": 1, "round": 1,
			"commit": strings.Repeat("a", 40), "tree": strings.Repeat("b", 40),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = store.AppendInputs(t.Context(), []l1.JournalInput{{
			ID: "commit-row-1", TraceID: string(planControllerRunID), Actor: "system",
			ActionType: "git.commit.created", Payload: payload, Timestamp: time.Now().UTC(),
		}}); err != nil {
			t.Fatal(err)
		}
		pendingID, pendingRaw := cmdEffectIntentBytes(t, planControllerRunID, 2, 1)
		publishRunSlot(t, planning.runs, planControllerRunID, l1.RunSlotEffect,
			string(pendingID), pendingRaw)
		progress, err := store.RunStepProgress(t.Context(), planControllerRunID)
		if err != nil {
			t.Fatalf("RunStepProgress: %v", err)
		}
		if progress.Committed != 1 || progress.PendingStep != 2 || progress.PendingRound != 1 ||
			progress.EffectIntent == nil || progress.EffectIntent.EffectID != pendingID {
			t.Fatalf("progress = %+v", progress)
		}
	})
}

//nolint:gocyclo // The replay test checks plan, zero-plan projection and mock compatibility together.
func TestPlanningConfigOpenRouterReplay(t *testing.T) {
	t.Parallel()
	source := &trackingPlanningSource{snapshot: daemon.PlanningConfigSnapshot{
		Config: schemas.Config{}, Generation: "gen-openrouter",
	}}
	routeID := l0.RouteID{Provider: leaf.ProviderOpenRouter, Model: "openai/gpt-4o-mini"}
	plan := l0.ProviderRoutePlan{
		Name:  "default",
		Chain: []l0.RouteID{routeID},
		Targets: map[l0.RouteID]l0.RouteTarget{routeID: {
			Provider: leaf.ProviderOpenRouter, Model: "openai/gpt-4o-mini",
		}},
		Source: l0.SelectionSourceConfig,
	}
	selection := l0.ProviderSelection{
		Provider: leaf.ProviderOpenRouter, Model: "openai/gpt-4o-mini",
		RouteID: routeID, ID: "openrouter-openai/gpt-4o-mini", Source: l0.SelectionSourceConfig,
	}
	startup := l1.StartupConfig{
		Config: schemas.Config{
			AI: &schemas.AiConfig{
				Provider: string(leaf.ProviderOpenRouter), Model: schemas.Set("openai/gpt-4o-mini"),
			},
			Agents: schemas.AgentsConfig{DefaultModel: "default"},
		},
		Generation: "gen-openrouter",
	}
	cfg := planningConfig(startup, selection, plan, source.Current, noEnvironment)
	if l0.RouteReplay(cfg.ProviderSelection) != l0.ReplayNativeConversation {
		t.Fatalf("RouteReplay = %q, want native conversation", l0.RouteReplay(cfg.ProviderSelection))
	}
	if cfg.ProviderSelection != selection || len(cfg.RoutePlan.Chain) != 1 ||
		cfg.RoutePlan.Chain[0] != routeID || cfg.RoutePlan.Name != "default" {
		t.Fatalf("plan/selection = %+v / %+v", cfg.RoutePlan, cfg.ProviderSelection)
	}
	if source.calls != 0 {
		t.Fatalf("planningConfig read the live source %d times", source.calls)
	}
	zeroCompatible := startup
	zeroCompatible.Config.AI = &schemas.AiConfig{
		Provider: string(leaf.ProviderMock),
		Compatible: &schemas.CompatibleChatOverride{
			Profile: schemas.Set(schemas.CompatibleProfileDeepSeek),
		},
	}
	compatSelection := l0.ProviderSelection{
		Provider: leaf.ProviderOpenAIChat, Model: "deepseek-v4-pro",
	}
	compatCfg := planningConfig(zeroCompatible, compatSelection, l0.ProviderRoutePlan{}, source.Current, noEnvironment)
	if l0.RouteReplay(compatCfg.ProviderSelection) != l0.ReplayNativeConversation {
		t.Fatalf("compatible replay = %q", l0.RouteReplay(compatCfg.ProviderSelection))
	}
	route, err := l0.ResolveRouteForSelection(
		zeroCompatible.Config, compatCfg.RoutePlan, compatCfg.ProviderSelection,
	)
	if err != nil {
		t.Fatalf("ResolveRouteForSelection: %v", err)
	}
	selected, err := l0.ResolveSelectedRoute(
		zeroCompatible.Config, compatCfg.RoutePlan,
		l0.RouteID{Provider: leaf.ProviderOpenAIChat, Model: "deepseek-v4-pro"},
	)
	if err != nil {
		t.Fatalf("ResolveSelectedRoute: %v", err)
	}
	projected := daemon.SelectedProviderConfig(zeroCompatible.Config, compatSelection)
	want, err := l0.ResolveCompatibleRoute(projected.AI)
	if err != nil {
		t.Fatalf("projected compatible route: %v", err)
	}
	if route != want || selected != want || route.Kind != l0.RouteKindCompatibleChat ||
		route.Model != "deepseek-v4-pro" || route.Profile != schemas.CompatibleProfileDeepSeek {
		t.Fatalf("zero-plan route = %+v, selected = %+v, want %+v", route, selected, want)
	}
	openRouterRoute, err := l0.ResolveRouteForSelection(
		startup.Config, cfg.RoutePlan, cfg.ProviderSelection,
	)
	if err != nil {
		t.Fatalf("OpenRouter route: %v", err)
	}
	if openRouterRoute.Kind != l0.RouteKindOpenRouter ||
		openRouterRoute.Origin != l0.OpenRouterOrigin ||
		openRouterRoute.Endpoint != l0.OpenRouterOrigin+l0.OpenRouterChatPath {
		t.Fatalf("OpenRouter route = %+v", openRouterRoute)
	}
	mockCfg := planningConfig(
		startup,
		l0.ProviderSelection{Provider: leaf.ProviderMock, Model: "mock-model"},
		l0.ProviderRoutePlan{}, source.Current, noEnvironment,
	)
	if l0.RouteReplay(mockCfg.ProviderSelection) != l0.ReplayGroupedRound {
		t.Fatalf("mock replay = %q, want grouped", l0.RouteReplay(mockCfg.ProviderSelection))
	}
}
