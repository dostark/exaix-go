package main

// Field names that more than one key table names.
const (
	fieldSchemaVersion        = "schema_version"
	fieldID                   = "id"
	fieldTitle                = "title"
	fieldPack                 = "pack"
	fieldTags                 = "tags"
	fieldRequestFixture       = "request_fixture"
	fieldModeSupport          = "mode_support"
	fieldPortals              = "portals"
	fieldSteps                = "steps"
	fieldBindings             = "bindings"
	fieldCatalog              = "catalog"
	fieldAlias                = "alias"
	fieldPath                 = "path"
	fieldContains             = "contains"
	fieldNotContains          = "not_contains"
	fieldSimilarity           = "similarity_threshold"
	fieldTargetFile           = "target_file"
	fieldEquals               = "equals"
	fieldValues               = "values"
	fieldQuery                = "query"
	fieldField                = "field"
	fieldEventType            = "event_type"
	fieldEnvVar               = "env_var"
	fieldMatches              = "matches"
	fieldVersion              = "version"
	fieldSource               = "source"
	fieldK                    = "k"
	fieldGroundTruthIDs       = "ground_truth_ids"
	fieldGroundTruthRelevance = "ground_truth_relevance"
	fieldKind                 = "kind"
	fieldMatrix               = "matrix"
	fieldCells                = "cells"
	fieldWorkspaceConfig      = "workspace_config"
	fieldTool                 = "tool"
	fieldProvider             = "provider"
	fieldConfig               = "config"
	fieldRequiresBin          = "requires_bin"
)

// criterionKeys holds the extra keys and the required keys of one criterion kind.
type criterionKeys struct {
	extra, required []string
}

func scenarioKeys() []string {
	return []string{
		fieldSchemaVersion, fieldID, fieldTitle, fieldPack, fieldTags, fieldRequestFixture, "judge_context_files",
		"flow_fixture", "reference_patch", fieldModeSupport, fieldPortals, fieldSteps, fieldBindings, fieldCatalog,
		"pin", fieldMatrix, "scoring", "edition", fieldWorkspaceConfig, "description", "lint_policy", "risk",
		"ci_profile", "cleanup", "expected_artifacts", "metadata", "requires_driver",
	}
}

func requiredScenarioFields() []string {
	return []string{
		fieldSchemaVersion, fieldID, fieldTitle, fieldPack, fieldTags, fieldRequestFixture, fieldModeSupport,
		fieldPortals, fieldSteps,
	}
}

func portalKeys() []string {
	return []string{fieldAlias, "source_path", "target_path", "git_init", "verification"}
}

func cellKeys() []string {
	return []string{
		fieldTool, fieldProvider, fieldConfig, fieldRequiresBin, "requires_key", "requires_optin", "harness", "ablate",
		fieldBindings, fieldCatalog,
	}
}

func stepTypes() []string {
	return []string{
		"shell", StepExactl, StepTestRun, "patch-blueprint", "prepare-evidence", StepCaptureResponse, "write-file",
		"remove-files", StepRunScript, StepJudge, "wait-for-file", "wait-for-status", "wait-for-json-field",
		"journal-assert", "frontmatter-assert", "file-contains", "json-assert", StepManualReview, "cleanup",
		StepTrajectoryAssert,
	}
}

func criterionBaseKeys() []string {
	return []string{fieldID, fieldKind, "message", "score_weight", "class"}
}

func embeddedRequestKeys() []string {
	return []string{"request_body", "request_text", "prompt_body", "prompt_text"}
}

func modeValues() []string { return []string{autoMode, "step", "manual-checkpoint"} }

func scoringValues() []string { return []string{scoringAdditive, scoringGated} }

func editionValues() []string { return []string{EditionSolo, "team", "enterprise"} }

// pathlessFileKinds need a path or a step file_pattern, as in the reference step rule.
func pathlessFileKinds() []string {
	return []string{"file-exists", "file-not-exists", "text-contains", "text-matches"}
}

// criterionKindKeys maps each criterion kind of the reference union to its keys.
func criterionKindKeys() map[string]criterionKeys {
	versionKeys := criterionKeys{extra: []string{fieldVersion, fieldSource}, required: []string{fieldVersion}}
	rankKeys := criterionKeys{
		extra: []string{fieldK, fieldGroundTruthIDs}, required: []string{fieldK, fieldGroundTruthIDs},
	}
	return map[string]criterionKeys{
		"file-exists":     {extra: []string{fieldPath}},
		"file-found":      {extra: []string{"path_pattern"}, required: []string{"path_pattern"}},
		"file-not-exists": {extra: []string{fieldPath}},
		"text-contains": {
			extra: []string{fieldPath, fieldContains, fieldSimilarity}, required: []string{fieldContains},
		},
		"text-not-contains": {extra: []string{fieldPath, fieldNotContains}, required: []string{fieldNotContains}},
		"json-path-exists":  {extra: []string{fieldPath, fieldTargetFile}, required: []string{fieldPath}},
		"json-path-equals": {
			extra:    []string{fieldPath, fieldEquals, fieldSimilarity, fieldTargetFile},
			required: []string{fieldPath, fieldEquals},
		},
		"json-path-equals-any": {
			extra: []string{fieldPath, fieldValues, fieldTargetFile}, required: []string{fieldPath, fieldValues},
		},
		"json-query": {
			extra: []string{
				fieldQuery, fieldEquals, fieldContains, "not_empty", "min", "max", "unique_count_min", fieldTargetFile,
			},
			required: []string{fieldQuery},
		},
		"dir-exists":               {extra: []string{fieldPath}, required: []string{fieldPath}},
		"frontmatter-field-exists": {extra: []string{fieldField, fieldTargetFile}, required: []string{fieldField}},
		"frontmatter-field-equals": {
			extra:    []string{fieldField, fieldEquals, fieldSimilarity, fieldTargetFile},
			required: []string{fieldField, fieldEquals},
		},
		"journal-event-exists": {
			extra: []string{
				fieldEventType, "journal_file", "payload_absent", "payload_includes", "payload_equals", "trace_scope",
			},
			required: []string{fieldEventType},
		},
		"command-exit-code": {extra: []string{fieldEquals}, required: []string{fieldEquals}},
		"status-equals":     {extra: []string{fieldEquals}, required: []string{fieldEquals}},
		"portal-mounted":    {extra: []string{fieldAlias}, required: []string{fieldAlias}},
		"env-var-present":   {extra: []string{fieldEnvVar}, required: []string{fieldEnvVar}},
		"text-matches": {
			extra: []string{fieldPath, fieldMatches, "flags"}, required: []string{fieldMatches},
		},
		"version-equals":              versionKeys,
		"version-gte":                 versionKeys,
		"version-lte":                 versionKeys,
		"command-output-contains":     {extra: []string{fieldContains}, required: []string{fieldContains}},
		"command-output-not-contains": {extra: []string{fieldNotContains}, required: []string{fieldNotContains}},
		criterionKindLLMJudge: {extra: []string{
			"evidence_path", "evidence_diff_path", "evidence_diff_dir", "preset", "rubric", "context_path",
			"test_run_source", "score_threshold",
		}},
		"recall-at-k":    rankKeys,
		"precision-at-k": rankKeys,
		"mrr":            {extra: []string{fieldGroundTruthIDs}, required: []string{fieldGroundTruthIDs}},
		"ndcg-at-k": {
			extra:    []string{fieldK, fieldGroundTruthRelevance},
			required: []string{fieldK, fieldGroundTruthRelevance},
		},
		"abstention": {},
	}
}
