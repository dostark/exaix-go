package schemas

// Decoder parses raw bytes under limits into a typed schema value.
type Decoder func(raw []byte, limits Limits) (any, error)

// Decoders builds and returns the registry of implemented schema decoders.
func Decoders() map[string]Decoder {
	registry := make(map[string]Decoder)
	registerEnumDecoders(registry)
	registerProvingDecoders(registry)
	registerAIConfigDecoders(registry)
	registerBindingDecoders(registry)
	registerConfigDecoders(registry)
	registerVotingDecoders(registry)
	registerSkillFolderDecoders(registry)
	registerSkillPinDecoders(registry)
	registerRuntimeSkillDecoders(registry)
	registerRequestDecoders(registry)
	registerRequestSpecificationDecoders(registry)
	registerRequestQualityDecoders(registry)
	registerRequestAnalysisDecoders(registry)
	registerPlanSchemaDecoders(registry)
	registerFactoryDecoders(registry)
	registerBlueprintDecoders(registry)
	registerFlowNamespaceDecoders(registry)
	registerFlowGateDecoders(registry)
	registerFlowDecoders(registry)
	registerMCPDecoders(registry)
	registerToolResultDecoders(registry)
	registerOpencodeConfigDecoders(registry)
	registerPortalVerificationDecoders(registry)
	registerPortalPermissionsDecoders(registry)
	registerInputValidationDecoders(registry)
	registerMemoryBankDecoders(registry)
	registerPortalKnowledgeDecoders(registry)
	registerAciDocDecoders(registry)
	registerDogfoodContextDecoders(registry)
	registerContextBudgetDecoders(registry)
	registerMilestoneEventDecoders(registry)
	registerOtelExportDecoders(registry)
	registerPromptBudgetDecoders(registry)
	registerStreamingEventDecoders(registry)
	return registry
}
