package leaf

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type enumCase struct {
	name    string
	parse   func(string) (string, error)
	members []string
}

func wrapParser[T ~string](fn func(string) (T, error)) func(string) (string, error) {
	return func(raw string) (string, error) {
		val, err := fn(raw)
		return string(val), err
	}
}

func assertClosedEnumSet(t *testing.T, cases []enumCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertSingleEnum(t, tc)
		})
	}
}

func assertSingleEnum(t *testing.T, tc enumCase) {
	t.Helper()
	seen := make(map[string]struct{}, len(tc.members))
	for _, member := range tc.members {
		if _, dup := seen[member]; dup {
			t.Fatalf("duplicate member %q in %s", member, tc.name)
		}
		seen[member] = struct{}{}
		got, err := tc.parse(member)
		if err != nil {
			t.Fatalf("parse %s(%q): unexpected error: %v", tc.name, member, err)
		}
		if got != member {
			t.Fatalf("parse %s(%q): got %q, want %q", tc.name, member, got, member)
		}
	}
	for _, bad := range []string{"", " ", "unknown_value_xyz", strings.ToUpper(tc.members[0]) + "_INVALID"} {
		if got, err := tc.parse(bad); err == nil {
			t.Fatalf("parse %s(%q): got %q, want error", tc.name, bad, got)
		}
	}
}

func TestFactoryVocabularyIsAClosedSetWithAStableStringForm(t *testing.T) {
	t.Parallel()
	cases := []enumCase{
		{
			name:  "RunState",
			parse: wrapParser(ParseRunState),
			members: []string{
				string(RunStateQueued),
				string(RunStatePlanning),
				string(RunStateAwaitingPlanApproval),
				string(RunStateExecuting),
				string(RunStateVerifying),
				string(RunStateAwaitingIntegrationApproval),
				string(RunStateIntegrating),
				string(RunStateIntegrated),
				string(RunStateParked),
				string(RunStateEscalated),
				string(RunStateFailed),
				string(RunStateCancelled),
			},
		},
		{
			name:    "ContentTrust",
			parse:   wrapParser(ParseContentTrust),
			members: []string{"untrusted", "reviewed_untrusted", "operator_authored"},
		},
		{
			name:  "IngressSourceKind",
			parse: wrapParser(ParseIngressSourceKind),
			members: []string{
				string(IngressLocal),
				string(IngressCommunication),
				string(IngressTracker),
				string(IngressAgentProtocol),
			},
		},
		{
			name:  "DecisionGate",
			parse: wrapParser(ParseDecisionGate),
			members: []string{
				string(DecisionGatePlan),
				string(DecisionGateAction),
				string(DecisionGateIntegration),
			},
		},
		{
			name:  "DecisionOutcome",
			parse: wrapParser(ParseDecisionOutcome),
			members: []string{
				string(DecisionOutcomeApproved),
				string(DecisionOutcomeRejected),
				string(DecisionOutcomeAmendmentRequested),
			},
		},
		{
			name:  "ApprovalGrantState",
			parse: wrapParser(ParseApprovalGrantState),
			members: []string{
				string(ApprovalGrantPending),
				string(ApprovalGrantApproved),
				string(ApprovalGrantConsumed),
				string(ApprovalGrantRevoked),
				string(ApprovalGrantExpired),
			},
		},
		{
			name:  "ActionKind",
			parse: wrapParser(ParseActionKind),
			members: []string{
				string(ActionKindRead),
				string(ActionKindWrite),
				string(ActionKindExecute),
				string(ActionKindGitWrite),
				string(ActionKindDelegate),
				string(ActionKindEgress),
				string(ActionKindIntegrate),
			},
		},
		{
			name:  "PolicyNamespace",
			parse: wrapParser(ParsePolicyNamespace),
			members: []string{
				string(PolicyNamespaceSecurity),
				string(PolicyNamespaceRepository),
				string(PolicyNamespaceIntegration),
			},
		},
		{
			name:  "PolicyOutcome",
			parse: wrapParser(ParsePolicyOutcome),
			members: []string{
				string(PolicyOutcomeDeny),
				string(PolicyOutcomeAsk),
				string(PolicyOutcomeAllow),
			},
		},
		{
			name:  "EffectKind",
			parse: wrapParser(ParseEffectKind),
			members: []string{
				string(EffectKindMerge),
				string(EffectKindBranchDelete),
				string(EffectKindArtifactWrite),
				string(EffectKindRefUpdate),
				string(EffectKindExternalDispatch),
			},
		},
		{
			name:  "EffectStatus",
			parse: wrapParser(ParseEffectStatus),
			members: []string{
				string(EffectStatusIntended),
				string(EffectStatusSucceeded),
				string(EffectStatusFailed),
				string(EffectStatusOutcomeUnknown),
			},
		},
		{
			name:  "EvidenceCheckKind",
			parse: wrapParser(ParseEvidenceCheckKind),
			members: []string{
				string(EvidenceCheckExecutable),
				string(EvidenceCheckHoldoutScenario),
				string(EvidenceCheckJudged),
			},
		},
		{
			name:  "CriterionVisibility",
			parse: wrapParser(ParseCriterionVisibility),
			members: []string{
				string(CriterionVisibilityVisible),
				string(CriterionVisibilityHidden),
			},
		},
		{
			name:  "EscalationKind",
			parse: wrapParser(ParseEscalationKind),
			members: []string{
				string(EscalationKindAccessDenied),
				string(EscalationKindBudgetExceeded),
				string(EscalationKindFixLimit),
				string(EscalationKindTamperDetected),
				string(EscalationKindApprovalRequired),
				string(EscalationKindOutcomeUnknown),
				string(EscalationKindBlocked),
			},
		},
	}
	assertClosedEnumSet(t, cases)
}

func TestDigestRejectsNonHexAndWrongLength(t *testing.T) {
	t.Parallel()
	valid := strings.Repeat("a1b2c3d4", 8)
	got, err := ParseDigest(valid)
	if err != nil {
		t.Fatalf("ParseDigest(valid): unexpected error: %v", err)
	}
	if got.String() != valid {
		t.Fatalf("ParseDigest(valid): got %q, want %q", got.String(), valid)
	}

	invalid := []struct {
		name  string
		input string
	}{
		{"empty", ""},
		{"too_short", strings.Repeat("a", 63)},
		{"too_long", strings.Repeat("a", 65)},
		{"uppercase_hex", strings.Repeat("A", 64)},
		{"non_hex_letter", strings.Repeat("a", 63) + "g"},
		{"whitespace", strings.Repeat("a", 63) + " "},
		{"prefix_0x", "0x" + strings.Repeat("a", 62)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if d, err := ParseDigest(tc.input); err == nil {
				t.Fatalf("ParseDigest(%q): got %q, want error", tc.input, d)
			}
		})
	}
}

type referenceIDParserCase struct {
	name  string
	parse func(string) (string, error)
}

func referenceIDParsers() []referenceIDParserCase {
	return []referenceIDParserCase{
		{"RunID", wrapParser(ParseRunID)},
		{"RequestID", wrapParser(ParseRequestID)},
		{"SpecificationID", wrapParser(ParseSpecificationID)},
		{"PhaseID", wrapParser(ParsePhaseID)},
		{"CriterionID", wrapParser(ParseCriterionID)},
		{"DecisionID", wrapParser(ParseDecisionID)},
		{"EffectID", wrapParser(ParseEffectID)},
		{"OperationID", wrapParser(ParseOperationID)},
		{"EvidenceID", wrapParser(ParseEvidenceID)},
		{"PolicyID", wrapParser(ParsePolicyID)},
		{"GrantID", wrapParser(ParseGrantID)},
		{"ApprovalReceiptID", wrapParser(ParseApprovalReceiptID)},
		{"RequirementID", wrapParser(ParseRequirementID)},
		{"AuthorityBindingID", wrapParser(ParseAuthorityBindingID)},
		{"TenantID", wrapParser(ParseTenantID)},
		{"ResourceID", wrapParser(ParseResourceID)},
		{"SubjectID", wrapParser(ParseSubjectID)},
	}
}

func TestReferenceIDsRejectEmptyAndControlChars(t *testing.T) {
	t.Parallel()
	for _, tc := range referenceIDParsers() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.parse("id-123_abc")
			if err != nil || got != "id-123_abc" {
				t.Fatalf("%s(valid): got (%q, %v), want (id-123_abc, nil)", tc.name, got, err)
			}
			for _, bad := range []string{"", " ", "\t", "bad\nid", " leading", "trailing "} {
				if v, err := tc.parse(bad); err == nil {
					t.Fatalf("%s(%q): got %q, want error", tc.name, bad, v)
				}
			}
		})
	}
}

func TestIdentifierParsersRejectInvalidUTF8(t *testing.T) {
	t.Parallel()
	invalid := []string{"id-\xff", "\xff", "id-\xe2\x82", "id-\xc0\xaf"}
	for _, tc := range referenceIDParsers() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, bad := range invalid {
				if got, err := tc.parse(bad); err == nil {
					t.Errorf("%s(%q): got %q, want error", tc.name, bad, got)
				}
			}
		})
	}
	t.Run("EscalationID", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{"esc-\xff", "\xff"} {
			if got, err := ParseEscalationID(bad); err == nil {
				t.Errorf("ParseEscalationID(%q): got %q, want error", bad, got)
			}
		}
	})
}

func TestLeafImportsNoInternalPackage(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("Unquote(%s): %v", spec.Path.Value, err)
			}
			if strings.Contains(imp, "/internal") {
				t.Fatalf("%s imports internal package %q", name, imp)
			}
		}
	}
}

func TestKeptEnumValuesKeepTheReferenceStrings(t *testing.T) {
	t.Parallel()
	assertClosedEnumSet(t, keptConfigAndAIReferenceCases())
	assertClosedEnumSet(t, keptWorkflowAndSkillReferenceCases())
	assertClosedEnumSet(t, keptProtocolAndToolReferenceCases())
}

func keptConfigAndAIReferenceCases() []enumCase {
	return []enumCase{
		{"ActivityActor", wrapParser(ParseActivityActor), []string{"human", "system"}},
		{"AnalysisMode", wrapParser(ParseAnalysisMode), []string{"heuristic", "llm", "hybrid"}},
		{"ConfidenceAssessmentLevel", wrapParser(ParseConfidenceAssessmentLevel), []string{
			"very_low", "low", "medium", "high", "very_high",
		}},
		{"DataFormat", wrapParser(ParseDataFormat), []string{"json", "yaml", "toml", "markdown", "text"}},
		{"LogLevel", wrapParser(ParseLogLevel), []string{"debug", "info", "warn", "error", "fatal"}},
		{"MockStrategy", wrapParser(ParseMockStrategy), []string{
			"recorded", "scripted", "pattern", "failing", "slow",
		}},
		{"OutputContract", wrapParser(ParseOutputContract), []string{
			"plan", "analysis", "security", "qa", "performance", "verdict",
		}},
		{"PermissionAction", wrapParser(ParsePermissionAction), []string{"read", "write", "execute", "delete"}},
		{"PortalAnalysisMode", wrapParser(ParsePortalAnalysisMode), []string{"quick", "standard", "deep"}},
		{"PortalExecutionStrategy", wrapParser(ParsePortalExecutionStrategy), []string{"branch", "worktree"}},
		{"PortalKnowledgeInclusion", wrapParser(ParsePortalKnowledgeInclusion), []string{"summary", "adaptive"}},
		{"PortalOperation", wrapParser(ParsePortalOperation), []string{"read", "write", "git"}},
		{"ProviderCostTier", wrapParser(ParseProviderCostTier), []string{"free", "freemium", "paid", "local"}},
		{"ProviderType", wrapParser(ParseProviderType), []string{
			"ollama", "anthropic", "openai", "google", "vertex-ai", "openrouter",
			"mock", "llamacpp", "claude-cli", "opencode-cli", "codex-cli", "openai-chat",
		}},
		{"QualityGateMode", wrapParser(ParseQualityGateMode), []string{"heuristic", "llm", "hybrid"}},
		{"SecurityMode", wrapParser(ParseSecurityMode), []string{"sandboxed", "hybrid"}},
		{"Severity", wrapParser(ParseSeverity), []string{"error", "warn"}},
		{"SqliteJournalMode", wrapParser(ParseSqliteJournalMode), []string{
			"delete", "truncate", "persist", "memory", "WAL", "off",
		}},
		{"TaskComplexity", wrapParser(ParseTaskComplexity), []string{"simple", "medium", "complex", "epic"}},
		{"TaskType", wrapParser(ParseTaskType), []string{
			"test", "bugfix", "feature", "refactor", "docs", "analysis", "infra", "security", "commit", "unknown",
		}},
		{"TokenizerBackend", wrapParser(ParseTokenizerBackend), []string{"auto", "local", "api"}},
		{"ToolsRoundLoop", wrapParser(ParseToolsRoundLoop), []string{"planning", "react"}},
		{"ToolsRoundMode", wrapParser(ParseToolsRoundMode), []string{"auto", "off"}},
		{"VotingModelSlot", wrapParser(ParseVotingModelSlot), []string{"default", "fast", "local"}},
		{"VotingStrategy", wrapParser(ParseVotingStrategy), []string{"majority", "weighted", "llm-judge"}},
	}
}

func keptWorkflowAndSkillReferenceCases() []enumCase {
	return []enumCase{
		{"ExecutionStatus", wrapParser(ParseExecutionStatus), []string{
			"pending", "active", "running", "completed", "failed",
		}},
		{"ExecutionStrategyName", wrapParser(ParseExecutionStrategyName), []string{
			"react", "mcp", "cli_delegate",
		}},
		{"FlowConsensusMethod", wrapParser(ParseFlowConsensusMethod), []string{
			"majority", "weighted", "unanimous", "judge",
		}},
		{"FlowGateAction", wrapParser(ParseFlowGateAction), []string{
			"passed", "retry", "halted", "continued-with-warning",
		}},
		{"FlowGateOnFail", wrapParser(ParseFlowGateOnFail), []string{
			"retry", "halt", "continue-with-warning",
		}},
		{"FlowInputSource", wrapParser(ParseFlowInputSource), []string{
			"request", "step", "aggregate", "feedback",
		}},
		{"FlowOutputFormat", wrapParser(ParseFlowOutputFormat), []string{"markdown", "json", "concat"}},
		{"FlowStepExecutionMode", wrapParser(ParseFlowStepExecutionMode), []string{"declared", "dynamic"}},
		{"FlowStepOnErrorAction", wrapParser(ParseFlowStepOnErrorAction), []string{
			"retry", "fallback", "compensate", "abort",
		}},
		{"FlowStepSkipCode", wrapParser(ParseFlowStepSkipCode), []string{"condition", "branch_not_taken"}},
		{"FlowStepType", wrapParser(ParseFlowStepType), []string{
			"agent", "gate", "branch", "consensus", "voting_group", "session_delegate_cycle",
		}},
		{"GeneralStatus", wrapParser(ParseGeneralStatus), []string{
			"unknown", "active", "delete", "inactive", "broken", "pending", "completed", "failed",
			"confirmed", "cancelled", "draft", "deprecated", "passed", "running", "skipped", "stopped",
			"review", "approved", "rejected", "needs_revision", "error", "in_progress", "planned",
		}},
		{"LearningCategory", wrapParser(ParseLearningCategory), []string{
			"pattern", "anti-pattern", "decision", "insight", "troubleshooting",
		}},
		{"MemoryBankSource", wrapParser(ParseMemoryBankSource), []string{
			"execution", "user", "agent", "learned", "core", "project", "file", "database", "llm",
		}},
		{"MemoryOperation", wrapParser(ParseMemoryOperation), []string{
			"add", "update", "promote", "demote", "archive", "delete", "supersede",
		}},
		{"MemoryReferenceType", wrapParser(ParseMemoryReferenceType), []string{
			"file", "api", "doc", "url", "execution",
		}},
		{"MemoryScope", wrapParser(ParseMemoryScope), []string{"global", "project", "session"}},
		{"MemoryStatus", wrapParser(ParseMemoryStatus), []string{
			"pending", "approved", "rejected", "archived", "superseded", "deleted",
		}},
		{"PlanStatus", wrapParser(ParsePlanStatus), []string{
			"review", "approved", "active", "completed", "failed", "error",
			"rejected", "needs_revision", "pending", "amendment_pending",
		}},
		{"RequestStatus", wrapParser(ParseRequestStatus), []string{
			"pending", "planned", "in_progress", "completed", "failed", "cancelled",
			"needs_clarification", "refining", "enriching", "analyzing",
		}},
		{"ReviewSource", wrapParser(ParseReviewSource), []string{"user", "auto"}},
		{"SkillMatchSource", wrapParser(ParseSkillMatchSource), []string{
			"matched", "default", "pinned", "plan_pinned",
		}},
		{"SkillRenderMode", wrapParser(ParseSkillRenderMode), []string{"full", "trimmed"}},
		{"SkillRenderOutcome", wrapParser(ParseSkillRenderOutcome), []string{"full", "trimmed", "critical"}},
		{"SkillRootKind", wrapParser(ParseSkillRootKind), []string{
			"blueprint", "learned", "project", "dogfood", "eval-overlay",
		}},
		{"SkillStatus", wrapParser(ParseSkillStatus), []string{"draft", "active", "deprecated"}},
		{"StepAttemptClass", wrapParser(ParseStepAttemptClass), []string{
			"initial", "retry", "resume", "replay",
		}},
		{"StepExecutionDisposition", wrapParser(ParseStepExecutionDisposition), []string{
			"executed", "replayed", "skipped_by_reuse", "invalidated",
		}},
		{"StepSideEffectClass", wrapParser(ParseStepSideEffectClass), []string{
			"none", "llm", "tool", "git", "mixed",
		}},
	}
}

func keptProtocolAndToolReferenceCases() []enumCase {
	return []enumCase{
		{"GitLogFormat", wrapParser(ParseGitLogFormat), []string{
			"oneline", "short", "full", "fuller", "custom",
		}},
		{"GitStatusFormat", wrapParser(ParseGitStatusFormat), []string{"short", "porcelain", "long"}},
		{"GitWorktreeAction", wrapParser(ParseGitWorktreeAction), []string{
			"add", "list", "remove", "prune", "lock", "unlock",
		}},
		{"JSONSchemaType", wrapParser(ParseJSONSchemaType), []string{
			"string", "number", "boolean", "object", "array", "null",
		}},
		{"MCPToolName", wrapParser(ParseMCPToolName), []string{
			"read_file", "write_file", "run_command", "list_directory", "search_files",
			"create_directory", "patch_file", "delete_file", "move_file",
			"git_create_branch", "git_commit", "git_status", "git_log", "git_worktree",
			"exaix_request_create", "exaix_plan_list", "exaix_plan_approve", "exaix_log_list",
			"exaix_config_get", "exaix_config_set", "exaix_config_validate", "exaix_config_diff",
			"exaix_config_get_provenance", "exaix_config_apply",
			"query_symbols", "query_symbol_references",
		}},
		{"MCPTransportType", wrapParser(ParseMCPTransportType), []string{"stdio", "sse"}},
		{"SystemCommand", wrapParser(ParseSystemCommand), []string{
			"deno", "git", "npm", "node", "exactl", "ls", "grep",
		}},
		{"ToolErrorCode", wrapParser(ParseToolErrorCode), []string{
			"PERMISSION_DENIED", "NOT_FOUND", "PATH_TRAVERSAL",
			"INVALID_ARGS", "COMMAND_BLOCKED", "EXECUTION_FAILED",
		}},
		{"ToolName", wrapParser(ParseToolName), []string{
			"read_file", "write_file", "list_directory", "search_files", "create_directory",
			"run_command", "fetch_url", "search_text", "move_file", "copy_file", "delete_file",
			"git_info", "run_deno_task", "patch_file", "git_commit", "git_create_branch",
			"git_checkout", "git_merge", "git_push", "git_pull", "git_stash",
			"query_relationships", "find_dependents", "query_symbols", "query_symbol_references",
			"get_module_dependencies", "remember_fact", "search_memory", "list_available_tools",
		}},
		{"ToolSideEffectScope", wrapParser(ParseToolSideEffectScope), []string{
			"none", "portal", "git", "network", "system",
		}},
	}
}

func TestEscalationIDFitsARunSlot(t *testing.T) {
	t.Parallel()
	for _, valid := range []string{"esc-123", "esc-", strings.Repeat("a", 128)} {
		got, err := ParseEscalationID(valid)
		if err != nil || string(got) != valid {
			t.Errorf("ParseEscalationID(%q) = (%q, %v), want the same value", valid, got, err)
		}
	}
	for _, bad := range []string{
		"", "ESC-1", "esc.1", "esc_1", "esc/1", "-esc", "esc\x7f1", strings.Repeat("a", 129),
	} {
		if got, err := ParseEscalationID(bad); err == nil {
			t.Errorf("ParseEscalationID(%q) = %q, want an error", bad, got)
		}
	}
}
