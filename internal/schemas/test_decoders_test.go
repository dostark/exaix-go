package schemas

import (
	"sync"

	"github.com/dostark/exaix-go/internal/leaf"
)

// Decoder parses raw bytes under limits into a typed schema value (test-only helper).
type Decoder func(raw []byte, limits Limits) (any, error)

func structuredDecoder[T any](fn func(Value, Path) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := decodeStructuredBytes(raw, limits)
		if err != nil {
			return nil, err
		}
		return fn(val, nil)
	}
}

func yamlStructuredDecoder[T any](fn func(Value, Path) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeYAML(raw, limits)
		if err != nil {
			return nil, err
		}
		return fn(val, nil)
	}
}

func tomlStructuredDecoder[T any](fn func(Value, Path) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeTOML(raw, limits)
		if err != nil {
			return nil, err
		}
		return fn(val, nil)
	}
}

func stringEnumDecoder[T ~string](parse func(string) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeJSON(raw, limits)
		if err != nil {
			return nil, err
		}
		return parseEnumField(val, nil, parse)
	}
}

func patternDecoder(pattern string) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeJSON(raw, limits)
		if err != nil {
			return nil, err
		}
		s, issues := validatePatternString(val, pattern, nil)
		if len(issues) > 0 {
			return nil, &ValidationError{Issues: issues}
		}
		return s, nil
	}
}

func directDecoder[T any](fn func([]byte, Limits) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) { return fn(raw, limits) }
}

//nolint:gochecknoglobals // Test-only decoder lookup table initialized once.
var cachedTestDecoders = sync.OnceValue(func() map[string]Decoder {
	m := make(map[string]Decoder)
	m["voting.VotingStrategySchema"] = stringEnumDecoder(leaf.ParseVotingStrategy)
	m["tool_name.DeclaredToolNameSchema"] = stringEnumDecoder(leaf.ParseToolName)
	m["leaf.ProviderType"] = stringEnumDecoder(leaf.ParseProviderType)
	m["leaf.SecurityMode"] = stringEnumDecoder(leaf.ParseSecurityMode)
	m["leaf.RunState"] = stringEnumDecoder(leaf.ParseRunState)
	m["guardrail.GuardrailSeveritySchema"] = stringEnumDecoder(ParseGuardrailSeverity)
	m["guardrail.GuardrailPolicySchema"] = tomlStructuredDecoder(decodeGuardrailPolicyValue)
	m["guardrail.GuardrailConfigSchema"] = directDecoder(DecodeGuardrailConfig)
	m["ai_config.ProviderTypeSchema"] = structuredDecoder(decodeProviderTypeValue)
	m["ai_config.CompatibleChatOverrideSchema"] = structuredDecoder(decodeCompatibleChatOverrideValue)
	m["ai_config.CompatibleChatConfigSchema"] = structuredDecoder(decodeCompatibleChatConfigValue)
	m["ai_config.AiConfigSchema"] = structuredDecoder(decodeAiConfigValue)
	m["model_intent.EffortTierSchema"] = stringEnumDecoder(ParseEffortTier)
	m["model_intent.EffortDeclarationSchema"] = stringEnumDecoder(ParseEffortDeclaration)
	m["model_intent.ThinkingDeclarationSchema"] = structuredDecoder(decodeThinkingDeclarationDecoder)
	m["prompt_budget.ZBudgetPolicy"] = structuredDecoder(decodeBudgetPolicyValue)
	m["session_delegate.SessionToolSchema"] = stringEnumDecoder(ParseSessionTool)
	m["session_delegate.SessionLaunchModeSchema"] = stringEnumDecoder(ParseSessionLaunchMode)
	m["session_delegate.SessionTokenBudgetSchema"] = structuredDecoder(decodeSessionTokenBudgetValue)
	m["session_delegate.CliDelegateProviderToolsSchema"] = structuredDecoder(decodeCliDelegateProviderToolsValue)
	m["session_delegate.CliDelegateConfigSchema"] = structuredDecoder(decodeCliDelegateConfigValue)
	m["session_delegate.SessionDelegateConfigSchema"] = structuredDecoder(decodeSessionDelegateConfigValue)
	m["model_binding.BindingTransportSchema"] = stringEnumDecoder(ParseBindingTransport)
	m["model_binding.ModelCapabilitySchema"] = stringEnumDecoder(ParseModelCapability)
	m["model_binding.ServiceHeadersSchema"] = structuredDecoder(decodeServiceHeadersValue)
	m["model_binding.BindingSpecSchema"] = structuredDecoder(decodeBindingSpecValue)
	m["model_binding.BindingsTableSchema"] = structuredDecoder(decodeBindingsTableValue)
	m["model_binding.CatalogServiceSchema"] = structuredDecoder(decodeCatalogServiceValue)
	m["model_binding.BindingCatalogSchema"] = structuredDecoder(decodeBindingCatalogValue)
	m["config.LintSettingsSchema"] = structuredDecoder(decodeLintSettingsValue)
	m["config.OtelExportConfigSchema"] = structuredDecoder(decodeOtelExportConfigValue)
	m["config.ToolsConfigSchema"] = structuredDecoder(decodeToolsConfigValue)
	m["config.ModelRegistryConfigSchema"] = structuredDecoder(decodeModelRegistryConfigValue)
	m["config.ConfigSchema"] = directDecoder(DecodeConfig)
	m["skill_folder.SkillFrontmatterSchema"] = yamlStructuredDecoder(decodeSkillFrontmatterValue)
	m["skill_folder.SkillSidecarSchema"] = yamlStructuredDecoder(decodeSkillSidecarValue)
	m["skill_folder.SkillToolListSchema"] = yamlStructuredDecoder(decodeSkillToolList)
	m["skill_pin.SkillPinSchema"] = structuredDecoder(decodeSkillPinValue)
	m["skill_pin.SkillPinVectorSchema"] = structuredDecoder(decodeSkillPinVectorValue)
	m["runtime_skill.SkillTriggersSourceSchema"] = stringEnumDecoder(ParseSkillTriggersSource)
	m["request.RequestSchema"] = yamlStructuredDecoder(decodeRequestValue)
	m["request.PlanContextRefSchema"] = patternDecoder(planContextRefPattern)
	m["request_specification.RequestSpecificationSchema"] = structuredDecoder(decodeRequestSpecificationValue)
	m["request_quality_assessment.RequestQualityIssueSchema"] = structuredDecoder(decodeRequestQualityIssueValue)
	m["request_quality_assessment.RequestQualityAssessmentSchema"] = structuredDecoder(
		decodeRequestQualityAssessmentValue,
	)
	m["request_analysis.RequestAnalysisSchema"] = structuredDecoder(decodeRequestAnalysisValue)
	m["request_analysis.RequestAnalysisCoreSchema"] = structuredDecoder(decodeRequestAnalysisCoreValue)
	m["request_analysis.RequestGoalSchema"] = structuredDecoder(decodeRequestGoalValue)
	m["request_analysis.RequirementSchema"] = structuredDecoder(decodeRequirementValue)
	m["request_analysis.AmbiguitySchema"] = structuredDecoder(decodeAmbiguityValue)
	m["plan_schema.PlanActionSchema"] = yamlStructuredDecoder(decodePlanActionValue)
	m["plan_schema.PlanStepSchema"] = yamlStructuredDecoder(decodePlanStepValue)
	m["plan_schema.PlanSchema"] = yamlStructuredDecoder(decodePlanValue)
	m["plan_schema.PlanFrontmatterSchema"] = yamlStructuredDecoder(decodePlanFrontmatterValue)
	m["factory.FactoryRequest"] = structuredDecoder(decodeFactoryRequestValue)
	m["factory.ChildDecisionBinding"] = structuredDecoder(decodeChildDecisionBindingValue)
	m["portal_verification.DenoLintCheckSchema"] = yamlStructuredDecoder(decodeDenoLintCheckValue)
	m["portal_verification.VerificationCheckSchema"] = yamlStructuredDecoder(decodeVerificationCheckValue)
	m["portal_verification.PortalVerificationSchema"] = yamlStructuredDecoder(decodePortalVerificationValue)
	m["portal_permissions.PortalPermissionsSchema"] = yamlStructuredDecoder(decodePortalPermissionsValue)
	m["memory_bank.ExecutionMemorySchema"] = structuredDecoder(decodeExecutionMemoryValue)
	m["memory_bank.LearningSchema"] = structuredDecoder(decodeLearningValue)
	m["memory_bank.GlobalMemorySchema"] = structuredDecoder(decodeGlobalMemoryValue)
	m["memory_bank.SkillTriggersSchema"] = structuredDecoder(decodeSkillTriggersValue)
	m["memory_bank.SkillQualityCriterionSchema"] = structuredDecoder(decodeSkillQualityCriterionValue)
	m["memory_bank.SkillCompatibilitySchema"] = structuredDecoder(decodeSkillCompatibilityValue)
	return m
})

// Decoders returns the test-only decoder map for internal schema tests.
func Decoders() map[string]Decoder {
	return cachedTestDecoders()
}
