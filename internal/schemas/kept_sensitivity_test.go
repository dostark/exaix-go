package schemas

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

// keptSubject names a kept decoder and one valid document that authors several of its fields. The input key names
// are the oracle; the check needs no expected literal.
type keptSubject struct {
	schema string
	sample string
	opt    sensitivity
}

// TestKeptDecoderFieldSensitivity runs the field-sensitivity check over the kept decoders that read a structured
// document. A decoder that drops, misroutes or rewrites an authored field fails with the path of the leaf.
func TestKeptDecoderFieldSensitivity(t *testing.T) {
	t.Parallel()

	for _, subject := range keptSubjects() {
		t.Run(subject.schema, func(t *testing.T) {
			t.Parallel()
			decoder, ok := Decoders()[subject.schema]
			if !ok {
				t.Fatalf("%s is not registered", subject.schema)
			}
			sample := mustSample(t, subject.sample)
			report := fieldSensitivity(
				func(raw []byte) (any, error) { return decoder(raw, DefaultLimits()) }, sample, subject.opt,
			)
			for _, violation := range report.violations {
				t.Error(violation)
			}
			for _, leaf := range report.untested {
				t.Errorf("leaf %s has no valid alternative value", leaf)
			}
		})
	}
}

func keptSubjectList() []keptSubject {
	return []keptSubject{
		{"ai_config.AiConfigSchema", aiConfigSample(), sensitivity{
			Fixed: map[string]string{"provider": "the provider selects the required model check"},
		}},
		{"ai_config.CompatibleChatConfigSchema", `{"profile":"self-hosted","endpoint":"http://localhost:8000",` +
			`"model":"qwen","key_env":"LOCAL_KEY"}`, sensitivity{
			Alternatives: map[string][]any{"profile": texts(CompatibleProfileSelfHosted, CompatibleProfileOpenAI)},
		}},
		{
			"ai_config.CompatibleChatOverrideSchema", `{"profile":"openai","model":"gpt-5","key_env":"OPENAI_API_KEY"}`,
			sensitivity{Alternatives: map[string][]any{
				"profile": texts(CompatibleProfileSelfHosted, CompatibleProfileOpenAI),
			}},
		},
		{
			"config.LintSettingsSchema", `{"policy_root":"lint/custom","findings_limit":25,"json_max_bytes":131072}`,
			sensitivity{},
		},
		{"config.ModelRegistryConfigSchema", `{"enabled":true,"price_staleness_max_days":30,` +
			`"route_policy":"reliability"}`, sensitivity{Alternatives: map[string][]any{
			"route_policy": texts(RoutePolicyCheapest, RoutePolicyReliability, RoutePolicyNativeFirst,
				RoutePolicyUserOrder),
		}}},
		{
			"config.OtelExportConfigSchema", `{"endpoint":"http://otel:4318","protocol":"http/json","timeout_ms":5000}`,
			sensitivity{Alternatives: map[string][]any{"protocol": texts("http/json", "http/protobuf")}},
		},
		{
			"config.ToolsConfigSchema", `{"strict_params":true,"parallel_calls":"off","max_calls_per_turn":8}`,
			sensitivity{Alternatives: map[string][]any{"parallel_calls": texts(
				leaf.ToolsRoundModeAuto, leaf.ToolsRoundModeAuto, leaf.ToolsRoundModeOff,
			)}},
		},
		{"memory_bank.ExecutionMemorySchema", executionMemorySample(), sensitivity{}},
		{"memory_bank.GlobalMemorySchema", globalMemorySample(), sensitivity{}},
		{"memory_bank.LearningSchema", learningSample(), sensitivity{
			Alternatives: map[string][]any{
				"source":     texts(leaf.MemorySourceFile, leaf.MemorySourceUser, leaf.MemorySourceAgent),
				"scope":      texts(leaf.MemoryScopeProject, leaf.MemoryScopeGlobal),
				"status":     texts(leaf.MemoryStatusApproved, leaf.MemoryStatusPending),
				"category":   texts(leaf.LearningCategoryPattern, leaf.LearningCategoryInsight),
				"confidence": texts(leaf.ConfidenceHigh, leaf.ConfidenceLow),
			},
		}},
		{"memory_bank.MemoryUpdateProposalSchema", memoryProposalSample(), sensitivity{
			Alternatives: map[string][]any{
				"operation":    texts(leaf.MemoryOpAdd, leaf.MemoryOpUpdate),
				"target_scope": texts(leaf.MemoryScopeProject, leaf.MemoryScopeGlobal),
				"status":       texts(leaf.MemoryStatusPending, leaf.MemoryStatusApproved),
				"reviewed_by":  texts(leaf.ReviewSourceUser, leaf.ReviewSourceAuto),
			},
		}},
		{"memory_bank.ProjectMemorySchema", projectMemorySample(), sensitivity{}},
		{"memory_bank.ProposalLearningSchema", proposalLearningSample(), sensitivity{
			Alternatives: map[string][]any{
				"source":     texts(leaf.MemorySourceAgent, leaf.MemorySourceUser),
				"scope":      texts(leaf.MemoryScopeGlobal, leaf.MemoryScopeProject),
				"category":   texts(leaf.LearningCategoryInsight, leaf.LearningCategoryPattern),
				"confidence": texts(leaf.ConfidenceLow, leaf.ConfidenceHigh),
			},
		}},
		{"memory_bank.SkillCompatibilitySchema", `{"agents":["coder"],"min_version":"1.0.0"}`, sensitivity{}},
		{"memory_bank.SkillQualityCriterionSchema", `{"name":"n","weight":75,"description":"d"}`, sensitivity{}},
		{"memory_bank.SkillTriggersSchema", `{"keywords":["a"],"tags":["b"]}`, sensitivity{}},
		{"plan_schema.PlanActionSchema", `{"tool":"read_file","params":{"path":"a"},"description":"d"}`, sensitivity{
			Fixed: map[string]string{"tool": "the plan tool set is closed"},
		}},
		{"plan_schema.PlanSchema", planSample(), sensitivity{
			Fixed:   map[string]string{"title": "the title and subject hold the same authored name"},
			Dropped: map[string]string{"unknown": "the decoder keeps unknown reports in Extra"},
		}},
		{"plan_schema.PlanStepSchema", planStepSample(), sensitivity{
			SegmentRenames: map[string]string{"actions.*": "actions.*.tool"},
		}},
		{"portal_permissions.PortalPermissionsSchema", portalPermissionsSample(), sensitivity{}},
		{
			"portal_verification.DenoLintCheckSchema",
			`{"kind":"deno_lint","policy":"unslop","include":["**/*.ts"],"exclude":["vendor/**"]}`,
			sensitivity{Fixed: map[string]string{"kind": "the kind selects the check shape"}},
		},
		{"portal_verification.PortalVerificationSchema", `{"checks":[{"kind":"deno_lint"},{"kind":"deno_task",` +
			`"task":"fmt"}],"max_repair_attempts":2}`, sensitivity{}},
		{
			"portal_verification.VerificationCheckSchema",
			`{"kind":"deno_task","task":"test","path":"src","args":["--filter=x"]}`,
			sensitivity{Fixed: map[string]string{"kind": "the kind selects the check shape"}},
		},
		{"request.RequestSchema", requestSample(), sensitivity{
			Alternatives: map[string][]any{"status": texts(leaf.RequestStatusPending, leaf.RequestStatusInProgress)},
		}},
		{"request_analysis.AmbiguitySchema", `{"description":"d","impact":"low","interpretations":["a"],` +
			`"clarificationQuestion":"q?"}`, sensitivity{}},
		{"request_analysis.RequestAnalysisCoreSchema", `{` + validAnalysisCoreJSON + `}`, sensitivity{
			Alternatives: map[string][]any{
				"goals.*.priority":          {float64(2)},
				"requirements.*.confidence": {0.75},
				"requirements.*.type":       texts(RequirementTypeFunctional, RequirementTypeNonFunctional),
				"ambiguities.*.impact":      texts("low", "high"),
				"actionabilityScore":        {float64(70)},
				"complexity":                texts("medium", "high"),
				"taskType":                  texts(leaf.TaskTypeFeature, leaf.TaskTypeBugfix),
			},
		}},
		{
			"request_analysis.RequestAnalysisSchema", `{` + validAnalysisCoreJSON + `,` + validAnalysisMetaJSON + `}`,
			sensitivity{Alternatives: map[string][]any{
				"goals.*.priority":          {float64(2)},
				"requirements.*.confidence": {0.75},
				"ambiguities.*.impact":      texts("low", "high"),
				"complexity":                texts("medium", "high"),
				"taskType":                  texts(leaf.TaskTypeFeature, leaf.TaskTypeBugfix),
				"metadata.mode":             texts("heuristic", "hybrid"),
			}},
		},
		{"request_analysis.RequestGoalSchema", `{"description":"d","explicit":true,"priority":1}`, sensitivity{}},
		{"request_analysis.RequirementSchema", `{"description":"d","confidence":0.5,"type":"functional"}`, sensitivity{
			Alternatives: map[string][]any{"type": texts(RequirementTypeFunctional, RequirementTypeNonFunctional)},
		}},
		{"request_quality_assessment.RequestQualityAssessmentSchema", requestQualitySample(), sensitivity{
			Alternatives: map[string][]any{
				"level":          texts(RequestQualityLevelGood, RequestQualityLevelPoor),
				"recommendation": texts(RequestQualityRecommendationAutoEnrich, RequestQualityRecommendationProceed),
				"metadata.mode":  texts(leaf.QualityGateHybrid, leaf.QualityGateHeuristic),
			},
		}},
		{"request_quality_assessment.RequestQualityIssueSchema", `{"type":"vague","description":"d",` +
			`"severity":"minor","suggestion":"s"}`, sensitivity{}},
		{
			"request_specification.RequestSpecificationSchema",
			`{"summary":"s","goals":["g"],"successCriteria":["c"],"scope":{"includes":["i"],"excludes":["x"]},` +
				`"constraints":["k"],"context":["c"],"originalBody":"b"}`,
			sensitivity{},
		},
		{"runtime_skill.RuntimeSkillSchema", runtimeSkillSample(), sensitivity{
			Alternatives: map[string][]any{
				"status":          texts(leaf.SkillStatusActive, leaf.SkillStatusDraft),
				"source":          texts(leaf.MemorySourceUser, leaf.MemorySourceProject),
				"scope":           texts(leaf.MemoryScopeGlobal, leaf.MemoryScopeProject),
				"root_kind":       texts(leaf.SkillRootBlueprint, leaf.SkillRootDogfood),
				"triggers_source": texts(SkillTriggersSourceAuthored, SkillTriggersSourceDescription),
			},
		}},
		{"skill_folder.SkillAuthoringSchema", `{"name":"a-b","description":"d","instructions":"do"}`, sensitivity{}},
		{"skill_folder.SkillAuthoringUpdateSchema", `{"description":"new","instructions":"do"}`, sensitivity{}},
		{"skill_folder.SkillToolListSchema", `["read_file","search_text"]`, sensitivity{}},
		{"skill_pin.SkillPinSchema", validPinJSON, sensitivity{
			Alternatives: map[string][]any{
				"root_kind":    texts(leaf.SkillRootBlueprint, leaf.SkillRootDogfood),
				"match_source": texts(leaf.SkillMatchMatched, leaf.SkillMatchDefault),
				"render_mode":  texts(leaf.SkillRenderOutcomeFull, leaf.SkillRenderOutcomeTrimmed),
			},
			Fixed: map[string]string{"portal": "an explicit null is the absent portal"},
		}},
		{"skill_pin.SkillPinVectorSchema", `[` + validPinJSON + `,` + secondPinJSON() + `]`, sensitivity{
			Alternatives: map[string][]any{
				"*.root_kind":    texts(leaf.SkillRootBlueprint, leaf.SkillRootDogfood),
				"*.match_source": texts(leaf.SkillMatchMatched, leaf.SkillMatchDefault),
				"*.render_mode":  texts(leaf.SkillRenderOutcomeFull, leaf.SkillRenderOutcomeTrimmed),
			},
		}},
	}
}

func keptSubjects() []keptSubject {
	subjects := keptSubjectList()
	subjects = append(subjects, modelBindingSubjects()...)
	subjects = append(subjects, sessionSubjects()...)
	return withKeptOptionFixes(subjects)
}

// secondPinJSON returns the valid pin with another name, so the vector has two distinct entries.
func secondPinJSON() string {
	return strings.Replace(validPinJSON, "code-review", "reporting", 1)
}

func aiConfigSample() string {
	return `{"provider":"anthropic","model":"m","base_url":"https://x.test","timeout_ms":1000,` +
		`"max_tokens":4096,"temperature":1.5}`
}

func executionMemorySample() string {
	return `{"trace_id":"` + learningID + `","request_id":"r","started_at":"s","status":"completed",` +
		`"portal":"p","agent_role":"a","summary":"s","context_files":[],` +
		`"context_portals":["x"],"changes":{"files_created":[],"files_modified":["a"],"files_deleted":[]}}`
}

func globalMemorySample() string {
	return `{"version":"1","updated_at":"2026-01-01T00:00:00Z","learnings":[` + learningJSON("") + `],` +
		`"patterns":[{"name":"n","description":"d","applies_to":["all"],"examples":[],"tags":[]}],` +
		`"anti_patterns":[{"name":"n","description":"d","reason":"r","alternative":"a","tags":[]}],` +
		`"statistics":{"total_learnings":1,"by_category":{"pattern":1},"by_project":{"portal-a":1},` +
		`"last_activity":"2026-01-01T00:00:00Z"}}`
}

func learningSample() string {
	return learningJSON(`,"quality_score":0.5,"references":[{"type":"doc","path":"p"}],` +
		`"links":[{"target_id":"x","type":"topical"}],"supersedes":"` + learningID + `"`)
}

func memoryProposalSample() string {
	return proposalDoc("approved", personReview)
}

func projectMemorySample() string {
	return `{"portal":"p","overview":"o","patterns":[{"name":"n","description":"d","examples":["a"],` +
		`"tags":["t"]}],"decisions":[{"date":"2026-01-01","decision":"d","rationale":"r","alternatives":["x"]}],` +
		`"references":[{"type":"url","path":"u","description":"d"}]}`
}

func proposalLearningSample() string {
	return `{"id":"` + learningID + `","created_at":"2026-01-01T00:00:00Z","source":"agent","scope":"global",` +
		`"title":"t","description":"d","category":"insight","confidence":"low"}`
}

func planSample() string {
	return `{"title":"T","description":"d","steps":[` + validPlanStep + `],"unknown":{"a":1}}`
}

func planStepSample() string {
	return `{"step":2,"title":"t","description":"d","actions":[{"tool":"read_file","params":{}}],` +
		`"successCriteria":["c"],"dependencies":[1,"setup"],"rollback":"r"}`
}

func portalPermissionsSample() string {
	return `{"alias":"a","target_path":"/p","description":"d","default_branch":"dev","agents_allowed":["coder"],` +
		`"operations":["read"],"security":{"mode":"hybrid"}}`
}

func requestSample() string {
	return `{"trace_id":"123e4567-e89b-42d3-a456-426614174000","agent_role":"coder","status":"pending",` +
		`"priority":5,"tags":["x"]}`
}

func requestQualitySample() string {
	return `{"score":70,"level":"good","issues":[{"type":"vague","description":"d","severity":"minor",` +
		`"suggestion":"s"}],"recommendation":"auto-enrich","enrichedBody":"b","metadata":{"assessedAt":"now",` +
		`"mode":"hybrid","durationMs":0}}`
}

func runtimeSkillSample() string {
	return `{"id":"123e4567-e89b-42d3-a456-426614174000","skill_id":"a-b","name":"a-b","title":"T",` +
		`"description":"d","status":"active","source":"user","scope":"global","root_kind":"blueprint",` +
		`"path":"skills/a-b","content_sha256":"` + validSHA256 + `","triggers":{},` +
		`"triggers_source":"authored","instructions":"i"}`
}

func modelBindingSubjects() []keptSubject {
	digest := specDigest
	uuid := "550e8400-e29b-41d4-a716-446655440000"
	ts := "2026-11-23T12:00:00Z"
	lockJSON := `{"schema":1,"trace_id":"` + uuid + `","flow_id":"f1","created_at":"` + ts +
		`","flow_content_sha256":"` + digest + `","pin_sha256":"` + digest +
		`","catalog_sha256":"` + digest + `","step_ids":["s1"],"config_checksum":"abc",` +
		`"overlay_sha256":[],"run_overlays":0,"env_ignored":false,"hosts":[],` +
		`"entries":[{"step_id":"s1","agent_role":"coder","outcome":{"kind":"unbound"}}]}`
	runBindings := `{"schema":1,"trace_id":"` + uuid + `","request_path":"Workspace/Requests/r.md",` +
		`"request_sha256":"` + digest + `","created_at":"` + ts + `","overlays":[],"binds":[]}`
	return []keptSubject{
		{"model_binding.BindingsTableSchema", `{"default":{"service":"openai-direct"},` +
			`"flow:build/step:plan":{"effort":"high"}}`, sensitivity{}},
		{"model_binding.BindingCatalogSchema", `{"models":{"openai/gpt-5":{"model_provider":"openai"}},` +
			`"preferences":{"openai":["openai-direct"]}}`, sensitivity{}},
		{"model_binding.BindingLockSchema", lockJSON, sensitivity{}},
		{
			"model_binding.BindingOverlaySchema", `{"schema":1,"bindings":{"default":{"service":"openai-direct"}}}`,
			sensitivity{},
		},
		{"model_binding.BindingSpecSchema", `{"service":"openai-direct","model":"openai/gpt-5",` +
			`"transport":"cloud","effort":"auto","thinking":"true"}`, sensitivity{
			Alternatives: map[string][]any{
				"transport": texts(BindingTransportCloud, BindingTransportLocal),
				"effort":    texts(string(EffortDeclarationAuto), "high"),
				"thinking":  texts("true", "false", "auto"),
			},
		}},
		{
			"model_binding.BindOneOffSchema", `[{"selector":"role:coder","spec":{"service":"openai-direct"}}]`,
			sensitivity{},
		},
		{"model_binding.CatalogServiceSchema", `{"adapter":"openai-chat","transport":"local","interface":"api",` +
			`"serves":{"openai/gpt-5":"gpt-5"}}`, sensitivity{
			Alternatives: map[string][]any{"transport": texts(BindingTransportCloud, BindingTransportLocal)},
		}},
		{"model_binding.RunBindingsFileSchema", runBindings, sensitivity{}},
		{"model_binding.ServiceHeadersSchema", `{"x-client-id":"exaix","user-agent":"exaix/1"}`, sensitivity{}},
		{
			"model_binding.StepPinSchema", `{"fields":["service","model"],"reason":"compliance","note":"audited"}`,
			sensitivity{Alternatives: map[string][]any{"fields.*": texts(BindingFieldService, BindingFieldModel)}},
		},
	}
}

func sessionSubjects() []keptSubject {
	return []keptSubject{
		{"session_delegate.CliDelegateConfigSchema", `{"tool":"codex","model":"gpt-5"}`, sensitivity{
			Alternatives: map[string][]any{"tool": texts(SessionToolClaudeCode, SessionToolCodex)},
		}},
		{
			"session_delegate.CliDelegateProviderToolsSchema", `{"codex_sandbox":"read-only","workspace_tmp":true}`,
			sensitivity{Alternatives: map[string][]any{
				"codex_sandbox": texts(CodexSandboxReadOnly, CodexSandboxWorkspaceWrite),
			}},
		},
		{"session_delegate.SessionDelegateConfigSchema", `{"tool":"claude-code","gates":["code_changes"],` +
			`"launch_mode":"headless"}`, sensitivity{
			Alternatives: map[string][]any{
				"tool":        texts(SessionToolClaudeCode, SessionToolCodex),
				"gates.*":     texts(SessionGateCodeChanges, SessionGatePlanReview),
				"launch_mode": texts(SessionLaunchModeHeadless, SessionLaunchModeAdvisory),
			},
		}},
		{"session_delegate.SessionTokenBudgetSchema", `{"max_input_tokens":100,"max_output_tokens":50,` +
			`"max_total_tokens":150}`, sensitivity{}},
	}
}

// withKeptOptionFixes adds the enumeration values, renames and dropped members that a kept decoder needs. The
// values come from the decoder's own vocabulary, so the check does not carry a second copy of the contract.
func withKeptOptionFixes(subjects []keptSubject) []keptSubject {
	for i := range subjects {
		opt := &subjects[i].opt
		schema := subjects[i].schema
		fixRequestAnalysis(opt, schema)
		fixMemory(opt, schema)
		fixPortalVerification(opt, schema)
		fixModelBinding(opt, schema)
		fixRequestQuality(opt, schema)
		fixMisc(opt, schema)
	}
	return subjects
}

func fixRequestAnalysis(opt *sensitivity, schema string) {
	switch schema {
	case "request_analysis.AmbiguitySchema":
		opt.Alternatives = map[string][]any{"impact": texts(
			AmbiguityImpactLow, AmbiguityImpactMedium, AmbiguityImpactHigh,
		)}
	case "request_analysis.RequestAnalysisCoreSchema", "request_analysis.RequestAnalysisSchema":
		opt.Alternatives = map[string][]any{
			"complexity": texts(leaf.TaskComplexitySimple, leaf.TaskComplexityMedium,
				leaf.TaskComplexityComplex, leaf.TaskComplexityEpic),
			"ambiguities.*.impact": texts(AmbiguityImpactLow, AmbiguityImpactMedium, AmbiguityImpactHigh),
			"taskType":             texts(leaf.TaskTypeFeature, leaf.TaskTypeBugfix, leaf.TaskTypeRefactor),
		}
		if schema == "request_analysis.RequestAnalysisSchema" {
			opt.Alternatives["metadata.mode"] = texts(
				leaf.AnalysisModeHeuristic, leaf.AnalysisModeLLM, leaf.AnalysisModeHybrid,
			)
		}
	}
}

func fixMemory(opt *sensitivity, schema string) {
	switch schema {
	case "memory_bank.SkillCompatibilitySchema":
		opt.Dropped = map[string]string{"min_version": "the decoder keeps the agent list only"}
	case "memory_bank.ProjectMemorySchema":
		opt.Alternatives = map[string][]any{"references.*.type": memoryReferenceTypes()}
	case "memory_bank.ExecutionMemorySchema":
		opt.Alternatives = map[string][]any{"status": texts(
			leaf.ExecutionStatusPending, leaf.ExecutionStatusActive, leaf.ExecutionStatusRunning,
			leaf.ExecutionStatusCompleted, leaf.ExecutionStatusFailed,
		)}
	case "memory_bank.LearningSchema":
		opt.Alternatives["references.*.type"] = memoryReferenceTypes()
	case "memory_bank.MemoryUpdateProposalSchema":
		opt.Derived = map[string][]string{
			"status":      {"trust", "learning.trust"},
			"reviewed_by": {"trust", "learning.trust"},
		}
		opt.Alternatives["learning.category"] = texts(leaf.LearningCategoryPattern, leaf.LearningCategoryInsight)
		opt.Alternatives["learning.confidence"] = texts(leaf.ConfidenceLow, leaf.ConfidenceHigh)
		opt.Alternatives["learning.scope"] = texts(leaf.MemoryScopeGlobal, leaf.MemoryScopeProject)
		opt.Alternatives["learning.source"] = texts(leaf.MemorySourceAgent, leaf.MemorySourceUser)
	case "memory_bank.GlobalMemorySchema":
		opt.Alternatives = map[string][]any{
			"learnings.*.category":   texts(leaf.LearningCategoryPattern, leaf.LearningCategoryInsight),
			"learnings.*.confidence": texts(leaf.ConfidenceHigh, leaf.ConfidenceLow),
			"learnings.*.scope":      texts(leaf.MemoryScopeProject, leaf.MemoryScopeGlobal),
			"learnings.*.source":     texts(leaf.MemorySourceFile, leaf.MemorySourceUser),
			"learnings.*.status":     texts(leaf.MemoryStatusApproved, leaf.MemoryStatusPending),
		}
	}
}

func memoryReferenceTypes() []any {
	return texts(leaf.MemoryRefFile, leaf.MemoryRefAPI, leaf.MemoryRefDoc, leaf.MemoryRefURL, leaf.MemoryRefExecution)
}

func fixPortalVerification(opt *sensitivity, schema string) {
	switch schema {
	case "portal_verification.VerificationCheckSchema":
		opt.Fixed = map[string]string{"kind": "the kind selects the check shape"}
		opt.Renames = map[string]string{"path": "denotask.path", "task": "denotask.task"}
		opt.SegmentRenames = map[string]string{"args.*": "denotask.args.*"}
		opt.Alternatives = map[string][]any{"task": texts("test", "lint", "check", "fmt")}
	case "portal_verification.PortalVerificationSchema":
		opt.Fixed = map[string]string{"checks.*.kind": "the kind selects the check shape"}
		opt.Alternatives = map[string][]any{"checks.*.task": texts("test", "lint", "check", "fmt")}
		opt.SegmentRenames = map[string]string{"checks.*.task": "checks.*.denotask.task"}
	}
}

func fixModelBinding(opt *sensitivity, schema string) {
	switch schema {
	case "model_binding.CatalogServiceSchema":
		opt.Alternatives = map[string][]any{
			"interface": texts(BindingInterfaceAPI, BindingInterfaceCLI),
			"transport": texts(BindingTransportCloud, BindingTransportLocal),
		}
	case "model_binding.RunBindingsFileSchema":
		opt.Fixed = map[string]string{"schema": "the format has one version"}
	case "model_binding.StepPinSchema":
		opt.Alternatives = map[string][]any{
			"fields.*": texts(BindingFieldService, BindingFieldModel, BindingFieldTransport, BindingFieldInterface),
			"reason": texts(PinReasonProviderQualification, PinReasonWireCompatRegression, PinReasonPricingTable,
				PinReasonCapabilityGate, PinReasonCompliance),
		}
	case "model_binding.BindingSpecSchema":
		opt.Renames = map[string]string{"thinking": "thinking.enabled"}
		opt.Transforms = map[string]string{"thinking": "a declaration becomes a boolean"}
	case "model_binding.BindingOverlaySchema":
		opt.Fixed = map[string]string{"schema": "the format has one version"}
	case "model_binding.BindingsTableSchema":
		opt.Alternatives = map[string][]any{
			"flow:build/step:plan.effort": texts(string(EffortDeclarationAuto), "high"),
		}
	case "model_binding.BindingLockSchema":
		opt.Fixed = map[string]string{
			"schema":                 "the format has one version",
			"entries.*.outcome.kind": "the kind selects the outcome shape",
		}
	}
}

func fixRequestQuality(opt *sensitivity, schema string) {
	switch schema {
	case "request_quality_assessment.RequestQualityIssueSchema":
		opt.Alternatives = map[string][]any{
			"type": texts(RequestQualityIssueVague, RequestQualityIssueAmbiguous, RequestQualityIssueMissingContext),
			"severity": texts(RequestQualitySeverityBlocker, RequestQualitySeverityMajor,
				RequestQualitySeverityMinor),
		}
	case "request_quality_assessment.RequestQualityAssessmentSchema":
		opt.Alternatives["issues.*.type"] = texts(
			RequestQualityIssueVague, RequestQualityIssueAmbiguous, RequestQualityIssueMissingContext,
		)
		opt.Alternatives["issues.*.severity"] = texts(
			RequestQualitySeverityBlocker, RequestQualitySeverityMajor, RequestQualitySeverityMinor,
		)
	}
}

func fixMisc(opt *sensitivity, schema string) {
	fixSkillsAndPlans(opt, schema)
	fixConfigAndProviders(opt, schema)
}

func fixSkillsAndPlans(opt *sensitivity, schema string) {
	switch schema {
	case "skill_folder.SkillToolListSchema":
		opt.Alternatives = map[string][]any{"*": texts(leaf.ToolReadFile, leaf.ToolWriteFile)}
	case "plan_schema.PlanSchema":
		opt.PrefixRenames = map[string]string{"unknown": "extra.unknown"}
	case "plan_schema.PlanStepSchema":
		opt.Alternatives = map[string][]any{"actions.*.tool": texts(
			leaf.ToolReadFile, leaf.ToolWriteFile, leaf.ToolListDirectory, leaf.ToolSearchFiles,
		)}
	}
}

func fixConfigAndProviders(opt *sensitivity, schema string) {
	switch schema {
	case "config.OtelExportConfigSchema":
		opt.Fixed = map[string]string{"protocol": "the exporter has one protocol"}
	case "ai_config.CompatibleChatConfigSchema":
		opt.Fixed = map[string]string{"profile": "the profile selects the required endpoint and key fields"}
	case "portal_permissions.PortalPermissionsSchema":
		opt.Alternatives = map[string][]any{
			"operations.*":  texts(leaf.PortalOperationRead, leaf.PortalOperationWrite, leaf.PortalOperationGit),
			"security.mode": texts(leaf.SecurityModeSandboxed, leaf.SecurityModeHybrid),
		}
	}
}
