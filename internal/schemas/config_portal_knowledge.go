package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyInclusion = "inclusion"
)

const (
	// Names that the repository repeats elsewhere as bare literals.
	portalIgnoreCoverage           = "coverage"
	portalIgnoreVendor             = "vendor"
	keyInjectionEnabled            = "injection_enabled"
	keyAutoAnalyzeOnMount          = "auto_analyze_on_mount"
	keyDefaultMode                 = "default_mode"
	keyQuickScanLimit              = "quick_scan_limit"
	keyMaxFilesToRead              = "max_files_to_read"
	keyStalenessHours              = "staleness_hours"
	keyUseLLMInference             = "use_llm_inference"
	keyIgnorePatterns              = "ignore_patterns"
	keyRelevanceEmbedding          = "relevance_search_embedding_enabled"
	keyMaxPatternSample            = "max_pattern_detector_sample_size"
	keyMinPatternSample            = "min_pattern_detector_sample_size"
	keyEnableASTAnalysis           = "enable_ast_analysis"
	keyEnableTestExecution         = "enable_test_execution"
	keyEnableVulnerabilityScan     = "enable_vulnerability_scan"
	keyEnableGitHistoryAnalysis    = "enable_git_history_analysis"
	keyGitHistoryCommitLimit       = "git_history_commit_limit"
	keyGitHistorySince             = "git_history_since"
	keyEnableSymbolDependencyGraph = "enable_symbol_level_dependency_graph"
	keyCoreMaxTokens               = "core_max_tokens" //nolint:gosec // Schema field name, not a credential.
	keyRelevantMaxEntries          = "relevant_max_entries"

	defaultPortalKnowledgeMaxTokens    = 3000
	minPortalKnowledgeTokens           = 100
	maxPortalKnowledgeTokens           = 100000
	defaultPortalQuickScanLimit        = 200
	defaultPortalMaxFilesToRead        = 50
	defaultPortalStalenessHours        = 168
	defaultPortalMaxPatternSample      = 50
	defaultPortalMinPatternSample      = 10
	defaultPortalGitHistoryCommitLimit = 500
	defaultPortalGitHistorySince       = "1.year"
	defaultPortalCoreMaxTokens         = 512
	defaultPortalRelevantMaxEntries    = 20
	maxPortalRelevantMaxEntries        = 500
)

// defaultPortalIgnorePatterns lists the directory and file names that portal analysis skips by default.
func defaultPortalIgnorePatterns() []string {
	return []string{
		"node_modules", gitDirName, "dist", "build", ".next", ".nuxt", portalIgnoreCoverage, "cov_profile", ".cache",
		"__pycache__", "target", portalIgnoreVendor, ".venv", "venv", ".DS_Store",
	}
}

// PortalKnowledgeConfig holds the [portal_knowledge] configuration block.
type PortalKnowledgeConfig struct {
	InjectionEnabled                 bool
	MaxTokens                        int
	AutoAnalyzeOnMount               bool
	DefaultMode                      leaf.PortalAnalysisMode
	QuickScanLimit                   int
	MaxFilesToRead                   int
	StalenessHours                   float64
	UseLLMInference                  bool
	IgnorePatterns                   []string
	RelevanceSearchEmbeddingEnabled  bool
	MaxPatternDetectorSampleSize     int
	MinPatternDetectorSampleSize     int
	EnableASTAnalysis                bool
	EnableTestExecution              bool
	EnableVulnerabilityScan          bool
	EnableGitHistoryAnalysis         bool
	GitHistoryCommitLimit            int
	GitHistorySince                  string
	EnableSymbolLevelDependencyGraph bool
	Inclusion                        leaf.PortalKnowledgeInclusion
	CoreMaxTokens                    int
	RelevantMaxEntries               int
}

func defaultPortalKnowledgeConfig() PortalKnowledgeConfig {
	return PortalKnowledgeConfig{
		InjectionEnabled: true, MaxTokens: defaultPortalKnowledgeMaxTokens, DefaultMode: leaf.PortalAnalysisQuick,
		QuickScanLimit: defaultPortalQuickScanLimit, MaxFilesToRead: defaultPortalMaxFilesToRead,
		StalenessHours: defaultPortalStalenessHours, UseLLMInference: true,
		IgnorePatterns:               defaultPortalIgnorePatterns(),
		MaxPatternDetectorSampleSize: defaultPortalMaxPatternSample,
		MinPatternDetectorSampleSize: defaultPortalMinPatternSample,
		EnableASTAnalysis:            true, EnableGitHistoryAnalysis: true,
		GitHistoryCommitLimit: defaultPortalGitHistoryCommitLimit, GitHistorySince: defaultPortalGitHistorySince,
		Inclusion: leaf.PortalKnowledgeSummary, CoreMaxTokens: defaultPortalCoreMaxTokens,
		RelevantMaxEntries: defaultPortalRelevantMaxEntries,
	}
}

func portalKnowledgeConfigKeys() []string {
	return []string{
		keyInjectionEnabled, keyMaxTokens, keyAutoAnalyzeOnMount, keyDefaultMode, keyQuickScanLimit,
		keyMaxFilesToRead, keyStalenessHours, keyUseLLMInference, keyIgnorePatterns, keyRelevanceEmbedding,
		keyMaxPatternSample, keyMinPatternSample, keyEnableASTAnalysis, keyEnableTestExecution,
		keyEnableVulnerabilityScan, keyEnableGitHistoryAnalysis, keyGitHistoryCommitLimit, keyGitHistorySince,
		keyEnableSymbolDependencyGraph, keyInclusion, keyCoreMaxTokens, keyRelevantMaxEntries,
	}
}

func decodePortalKnowledgeConfig(
	val Value, out PortalKnowledgeConfig, base Path, issues []Issue,
) (PortalKnowledgeConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, portalKnowledgeConfigKeys(), UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out, issues = decodePortalKnowledgeFlags(kept, out, base, issues)
	out, issues = decodePortalKnowledgeLimits(kept, out, base, issues)
	out.DefaultMode, issues = optionalEnumDefault(
		kept, keyDefaultMode, out.DefaultMode, leaf.ParsePortalAnalysisMode, base, issues,
	)
	out.Inclusion, issues = optionalEnumDefault(
		kept, keyInclusion, out.Inclusion, leaf.ParsePortalKnowledgeInclusion, base, issues,
	)
	out.IgnorePatterns, issues = optionalStringSliceDefault(
		kept, keyIgnorePatterns, out.IgnorePatterns, base, issues,
	)
	out.GitHistorySince, issues = optionalStringDefault(kept, keyGitHistorySince, out.GitHistorySince, base, issues)
	return out, issues
}

func decodePortalKnowledgeFlags(
	kept map[string]Value, out PortalKnowledgeConfig, base Path, issues []Issue,
) (PortalKnowledgeConfig, []Issue) {
	out.InjectionEnabled, issues = optionalBool(kept, keyInjectionEnabled, out.InjectionEnabled, base, issues)
	out.AutoAnalyzeOnMount, issues = optionalBool(kept, keyAutoAnalyzeOnMount, out.AutoAnalyzeOnMount, base, issues)
	out.UseLLMInference, issues = optionalBool(kept, keyUseLLMInference, out.UseLLMInference, base, issues)
	out.RelevanceSearchEmbeddingEnabled, issues = optionalBool(
		kept, keyRelevanceEmbedding, out.RelevanceSearchEmbeddingEnabled, base, issues,
	)
	out.EnableASTAnalysis, issues = optionalBool(kept, keyEnableASTAnalysis, out.EnableASTAnalysis, base, issues)
	out.EnableTestExecution, issues = optionalBool(kept, keyEnableTestExecution, out.EnableTestExecution, base, issues)
	out.EnableVulnerabilityScan, issues = optionalBool(
		kept, keyEnableVulnerabilityScan, out.EnableVulnerabilityScan, base, issues,
	)
	out.EnableGitHistoryAnalysis, issues = optionalBool(
		kept, keyEnableGitHistoryAnalysis, out.EnableGitHistoryAnalysis, base, issues,
	)
	out.EnableSymbolLevelDependencyGraph, issues = optionalBool(
		kept, keyEnableSymbolDependencyGraph, out.EnableSymbolLevelDependencyGraph, base, issues,
	)
	return out, issues
}

func decodePortalKnowledgeLimits(
	kept map[string]Value, out PortalKnowledgeConfig, base Path, issues []Issue,
) (PortalKnowledgeConfig, []Issue) {
	tokens := rangeInt(minPortalKnowledgeTokens, maxPortalKnowledgeTokens)
	out.MaxTokens, issues = optionalIntDefault(kept, keyMaxTokens, out.MaxTokens, tokens, base, issues)
	out.CoreMaxTokens, issues = optionalIntDefault(kept, keyCoreMaxTokens, out.CoreMaxTokens, tokens, base, issues)
	out.QuickScanLimit, issues = optionalIntDefault(
		kept, keyQuickScanLimit, out.QuickScanLimit, minInt(1), base, issues,
	)
	out.MaxFilesToRead, issues = optionalIntDefault(
		kept, keyMaxFilesToRead, out.MaxFilesToRead, minInt(1), base, issues,
	)
	out.StalenessHours, issues = optionalFloatDefault(
		kept, keyStalenessHours, out.StalenessHours, posFloat(), base, issues,
	)
	out.MaxPatternDetectorSampleSize, issues = optionalIntDefault(
		kept, keyMaxPatternSample, out.MaxPatternDetectorSampleSize, minInt(1), base, issues,
	)
	out.MinPatternDetectorSampleSize, issues = optionalIntDefault(
		kept, keyMinPatternSample, out.MinPatternDetectorSampleSize, minInt(1), base, issues,
	)
	out.GitHistoryCommitLimit, issues = optionalIntDefault(
		kept, keyGitHistoryCommitLimit, out.GitHistoryCommitLimit, minInt(1), base, issues,
	)
	out.RelevantMaxEntries, issues = optionalIntDefault(
		kept, keyRelevantMaxEntries, out.RelevantMaxEntries, rangeInt(1, maxPortalRelevantMaxEntries), base, issues,
	)
	return out, issues
}
