package l0

import "github.com/dostark/exaix-go/internal/leaf"

// Capability IDs. Each names a feature that ships un-gated and is positioned for an edition tier.
const (
	CapVoting                     = "voting"
	CapHitlGovernance             = "hitl_governance"
	CapGuardrailAdvanced          = "guardrail_advanced"
	CapExtendedLangExtraction     = "extended_lang_extraction"
	CapModelRegistryLive          = "model_registry_live"
	CapModelRoutingRigor          = "model_routing_rigor"
	CapModelRegistryGovernance    = "model_registry_governance"
	CapOtelExport                 = "otel_export"
	CapSymbolLevelDependencyGraph = "symbol_level_dependency_graph"
)

// CapabilityEdition returns a fresh copy of the table that maps a capability ID to its edition tier.
// The table is tier eligibility for build-time scoping. It is never a runtime authorization.
func CapabilityEdition() map[string]string {
	return map[string]string{
		CapVoting:                     leaf.EditionTeam,
		CapHitlGovernance:             leaf.EditionTeam,
		CapGuardrailAdvanced:          leaf.EditionTeam,
		CapExtendedLangExtraction:     leaf.EditionTeam,
		CapModelRegistryLive:          leaf.EditionTeam,
		CapModelRoutingRigor:          leaf.EditionTeam,
		CapModelRegistryGovernance:    leaf.EditionEnterprise,
		CapOtelExport:                 leaf.EditionTeam,
		CapSymbolLevelDependencyGraph: leaf.EditionEnterprise,
	}
}

const (
	rankSolo = iota
	rankTeam
	rankEnterprise
)

func editionRank() map[string]int {
	return map[string]int{
		leaf.EditionSolo: rankSolo, leaf.EditionTeam: rankTeam, leaf.EditionEnterprise: rankEnterprise,
	}
}

// IsCapabilityEligible reports whether the edition ranks at or above the tier of the capability.
// An unknown capability, an empty edition and an unknown edition are never eligible.
// Tier comparison does not prove that the runtime installed the module.
func IsCapabilityEligible(capability, edition string) bool {
	required, known := CapabilityEdition()[capability]
	rank := editionRank()
	have, validEdition := rank[edition]
	return known && validEdition && have >= rank[required]
}

// IsCapabilityAvailable reports whether the capability is eligible for the edition and also installed.
func IsCapabilityAvailable(capability, edition string, installed map[string]struct{}) bool {
	_, present := installed[capability]
	return IsCapabilityEligible(capability, edition) && present
}
