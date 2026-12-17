package main

import (
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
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

func TestEngagedPlanAttemptUsesMaxTimeout(t *testing.T) {
	prompt := "plan prompt"
	plain := daemon.PlanAttemptSpec{
		RunID: "run-1", TraceID: "trace-1", Role: "coder", Image: "image@sha256:" +
			"1111111111111111111111111111111111111111111111111111111111111111",
		Prompt: prompt, Classification: leaf.DataClassificationRestricted,
	}
	request := planAttemptRequest(plain)
	if request.TimeoutMS != 0 || request.PlanningTools != nil ||
		request.Classification != leaf.DataClassificationRestricted ||
		request.Prompt == nil || *request.Prompt != prompt || request.Role != "coder" ||
		request.Task != daemon.AttemptTaskPlan || request.TraceID != "trace-1" {
		t.Fatalf("plain request = %+v", request)
	}
	tools := &daemon.PlanningToolsSpec{Binding: daemon.PortalBinding{Alias: "docs"}}
	engaged := plain
	engaged.PlanningTools = tools
	request = planAttemptRequest(engaged)
	if request.TimeoutMS != attempt.MaxAttemptTimeout.Milliseconds() ||
		request.PlanningTools != tools || request.Classification != leaf.DataClassificationRestricted {
		t.Fatalf("engaged request = %+v", request)
	}
}

//nolint:gocognit,gocyclo // The planning config test checks every config-derived field.
func TestOpenDaemonPlanningSetsRouteReplay(t *testing.T) {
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
	cfg := planningConfig(startup, selection, source)
	if cfg.RouteReplay != l0.ReplayGroupedRound || cfg.RouteReplay != l0.RouteReplay(selection) {
		t.Fatalf("RouteReplay = %q, want %q", cfg.RouteReplay, l0.RouteReplay(selection))
	}
	if cfg.ProviderSelection != selection || cfg.RemoteCeiling == nil {
		t.Fatalf("provider selection = %+v, remote ceiling nil = %t", cfg.ProviderSelection, cfg.RemoteCeiling == nil)
	}
	if cfg.ConfigSource != source || cfg.ConfigSource.Current().Generation != startup.Generation {
		t.Fatalf("config source generation = %q, want %q", cfg.ConfigSource.Current().Generation, startup.Generation)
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
	remote := planningConfig(startup, l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat}, source)
	if remote.RouteReplay != l0.ReplayNativeConversation {
		t.Fatalf("remote RouteReplay = %q", remote.RouteReplay)
	}
	unsupported := planningConfig(startup, l0.ProviderSelection{Provider: leaf.ProviderAnthropic}, source)
	if unsupported.RouteReplay != "" {
		t.Fatalf("unsupported RouteReplay = %q, want empty", unsupported.RouteReplay)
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
	cfg := planningConfig(startup, selection, source)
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
