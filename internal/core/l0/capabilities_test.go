package l0

import (
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

type capabilityCase struct {
	Capability                string `json:"capability"`
	Edition                   string `json:"edition"`
	Eligible                  bool   `json:"eligible"`
	AvailableWhenInstalled    bool   `json:"available_when_installed"`
	AvailableWhenNotInstalled bool   `json:"available_when_not_installed"`
}

func TestCapabilityEligibilityMatchesReference(t *testing.T) {
	var ref struct {
		CapabilityEdition map[string]string `json:"capability_edition"`
		Matrix            []capabilityCase  `json:"matrix"`
	}
	loadBehaviorFixture(t, "capabilities", &ref)
	got := CapabilityEdition()
	if len(got) != len(ref.CapabilityEdition) {
		t.Fatalf("got %d capabilities, want %d", len(got), len(ref.CapabilityEdition))
	}
	for capability, edition := range ref.CapabilityEdition {
		if got[capability] != edition {
			t.Errorf("%s: got edition %q, want %q", capability, got[capability], edition)
		}
	}
	for _, tc := range ref.Matrix {
		installed := map[string]struct{}{tc.Capability: {}}
		if got := IsCapabilityEligible(tc.Capability, tc.Edition); got != tc.Eligible {
			t.Errorf("IsCapabilityEligible(%q, %q): got %v", tc.Capability, tc.Edition, got)
		}
		if got := IsCapabilityAvailable(tc.Capability, tc.Edition, installed); got != tc.AvailableWhenInstalled {
			t.Errorf("IsCapabilityAvailable(%q, %q, installed): got %v", tc.Capability, tc.Edition, got)
		}
		if got := IsCapabilityAvailable(tc.Capability, tc.Edition, nil); got != tc.AvailableWhenNotInstalled {
			t.Errorf("IsCapabilityAvailable(%q, %q, none): got %v", tc.Capability, tc.Edition, got)
		}
	}
}

func TestCapabilityEditionReturnsACopy(t *testing.T) {
	first := CapabilityEdition()
	first[CapVoting] = leaf.EditionEnterprise
	if CapabilityEdition()[CapVoting] != leaf.EditionTeam {
		t.Fatal("a caller changed the shared capability table")
	}
}

func TestCapabilityIdsMatchTheirReferenceStrings(t *testing.T) {
	ids := map[string]string{
		CapVoting: "voting", CapHitlGovernance: "hitl_governance", CapGuardrailAdvanced: "guardrail_advanced",
		CapExtendedLangExtraction: "extended_lang_extraction", CapModelRegistryLive: "model_registry_live",
		CapModelRoutingRigor: "model_routing_rigor", CapModelRegistryGovernance: "model_registry_governance",
		CapOtelExport: "otel_export", CapSymbolLevelDependencyGraph: "symbol_level_dependency_graph",
	}
	for got, want := range ids {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
