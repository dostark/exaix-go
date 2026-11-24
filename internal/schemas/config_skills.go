package schemas

import (
	"fmt"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyRoots = "roots"

	// Skills.
	defaultSkillsContextBudgetChars = 32000
	defaultSkillsMaxKeywords        = 32
	maxSkillsKeywords               = 256
	defaultSkillsMainMaxBytes       = 262144
	minSkillsMainMaxBytes           = 1024
	maxSkillsMainMaxBytes           = 4194304
	defaultSkillsMatchThreshold     = 0.3
	defaultSkillsMaxPerRequest      = 5
	defaultSkillsRefMaxBytes        = 65536
	defaultSkillsRefMaxChars        = 16384
	defaultSkillsRefMaxCount        = 16
	maxSkillsRefCount               = 256
	defaultSkillsRefTotalMaxBytes   = 262144
	defaultSkillsKeywordSaturation  = 2
	maxSkillsSaturation             = 20
	defaultSkillsSidecarMaxBytes    = 65536
	minSkillsSidecarBytes           = 256
	maxSkillsSidecarBytes           = 1048576
	defaultSkillsSnapshotMaxBytes   = 524288
	maxSkillsSnapshotBytes          = 8388608
	defaultSkillsMinWordChars       = 4
	minSkillsWordChars              = 2
	maxSkillsWordChars              = 16
)

// SkillConfigRoot holds one ordered skill root entry under [skills.roots].
type SkillConfigRoot struct {
	Kind leaf.SkillRootKind
	Path string
}

// SkillsConfig holds the [skills] configuration section.
type SkillsConfig struct {
	MaxPerRequest          int
	MatchThreshold         float64
	InjectInPrompt         bool
	LogMatchedIDs          bool
	ContextBudgetChars     int
	RenderMode             leaf.SkillRenderMode
	Roots                  []SkillConfigRoot
	HasRoots               bool
	MainMaxBytes           float64
	SidecarMaxBytes        float64
	ReferenceMaxBytes      float64
	ReferenceMaxChars      float64
	ReferenceMaxCount      float64
	ReferenceTotalMaxBytes float64
	SnapshotMaxBytes       float64
	FallbackMinWordChars   float64
	FallbackMaxKeywords    float64
	KeywordMatchSaturation float64
}

func defaultSkillsConfig() SkillsConfig {
	return SkillsConfig{
		MaxPerRequest:          defaultSkillsMaxPerRequest,
		MatchThreshold:         defaultSkillsMatchThreshold,
		InjectInPrompt:         true,
		LogMatchedIDs:          true,
		ContextBudgetChars:     defaultSkillsContextBudgetChars,
		RenderMode:             leaf.SkillRenderModeFull,
		MainMaxBytes:           defaultSkillsMainMaxBytes,
		SidecarMaxBytes:        defaultSkillsSidecarMaxBytes,
		ReferenceMaxBytes:      defaultSkillsRefMaxBytes,
		ReferenceMaxChars:      defaultSkillsRefMaxChars,
		ReferenceMaxCount:      defaultSkillsRefMaxCount,
		ReferenceTotalMaxBytes: defaultSkillsRefTotalMaxBytes,
		SnapshotMaxBytes:       defaultSkillsSnapshotMaxBytes,
		FallbackMinWordChars:   defaultSkillsMinWordChars,
		FallbackMaxKeywords:    defaultSkillsMaxKeywords,
		KeywordMatchSaturation: defaultSkillsKeywordSaturation,
	}
}

func decodeSkillsConfig(
	val Value,
	fallback SkillsConfig,
	base Path,
	issues []Issue,
) (SkillsConfig, []Issue) {
	known := []string{
		"max_per_request", "match_threshold", "inject_in_prompt", "log_matched_ids",
		"context_budget_chars", "render_mode", keyRoots, "main_max_bytes",
		"sidecar_max_bytes", "reference_max_bytes", "reference_max_chars",
		"reference_max_count", "reference_total_max_bytes", "snapshot_max_bytes",
		"fallback_min_word_chars", "fallback_max_keywords", "keyword_match_saturation",
	}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.MaxPerRequest, issues = optionalIntDefault(
		kept, "max_per_request", out.MaxPerRequest, minInt(1), base, issues,
	)
	out.MatchThreshold, issues = optionalFloatDefault(
		kept, "match_threshold", out.MatchThreshold, rangeFloat(0, 1), base, issues,
	)
	out.InjectInPrompt, issues = optionalBool(kept, "inject_in_prompt", out.InjectInPrompt, base, issues)
	out.LogMatchedIDs, issues = optionalBool(kept, "log_matched_ids", out.LogMatchedIDs, base, issues)
	out.ContextBudgetChars, issues = optionalIntDefault(
		kept, "context_budget_chars", out.ContextBudgetChars, minInt(0), base, issues,
	)
	out.RenderMode, issues = optionalEnumDefault(
		kept, "render_mode", out.RenderMode, leaf.ParseSkillRenderMode, base, issues,
	)
	if rv, ok := kept[keyRoots]; ok {
		out.Roots, issues = decodeSkillConfigRoots(rv, base.Append(KeySeg(keyRoots)), issues)
		out.HasRoots = true
	}
	return decodeSkillsCaps(kept, out, base, issues)
}

func decodeSkillsCaps(
	kept map[string]Value,
	out SkillsConfig,
	base Path,
	issues []Issue,
) (SkillsConfig, []Issue) {
	out.MainMaxBytes, issues = optionalFloatDefault(
		kept, "main_max_bytes", out.MainMaxBytes,
		rangeFloat(minSkillsMainMaxBytes, maxSkillsMainMaxBytes), base, issues,
	)
	out.SidecarMaxBytes, issues = optionalFloatDefault(
		kept, "sidecar_max_bytes", out.SidecarMaxBytes,
		rangeFloat(minSkillsSidecarBytes, maxSkillsSidecarBytes), base, issues,
	)
	out.ReferenceMaxBytes, issues = optionalFloatDefault(
		kept, "reference_max_bytes", out.ReferenceMaxBytes,
		rangeFloat(minSkillsSidecarBytes, maxSkillsSidecarBytes), base, issues,
	)
	out.ReferenceMaxChars, issues = optionalFloatDefault(
		kept, "reference_max_chars", out.ReferenceMaxChars,
		rangeFloat(minSkillsSidecarBytes, maxSkillsSidecarBytes), base, issues,
	)
	out.ReferenceMaxCount, issues = optionalFloatDefault(
		kept, "reference_max_count", out.ReferenceMaxCount, rangeFloat(0, maxSkillsRefCount), base, issues,
	)
	out.ReferenceTotalMaxBytes, issues = optionalFloatDefault(
		kept, "reference_total_max_bytes", out.ReferenceTotalMaxBytes,
		rangeFloat(minSkillsSidecarBytes, maxSkillsMainMaxBytes), base, issues,
	)
	out.SnapshotMaxBytes, issues = optionalFloatDefault(
		kept, "snapshot_max_bytes", out.SnapshotMaxBytes,
		rangeFloat(minSkillsMainMaxBytes, maxSkillsSnapshotBytes), base, issues,
	)
	out.FallbackMinWordChars, issues = optionalFloatDefault(
		kept, "fallback_min_word_chars", out.FallbackMinWordChars,
		rangeFloat(minSkillsWordChars, maxSkillsWordChars), base, issues,
	)
	out.FallbackMaxKeywords, issues = optionalFloatDefault(
		kept, "fallback_max_keywords", out.FallbackMaxKeywords, rangeFloat(1, maxSkillsKeywords), base, issues,
	)
	out.KeywordMatchSaturation, issues = optionalFloatDefault(
		kept, "keyword_match_saturation", out.KeywordMatchSaturation, rangeFloat(1, maxSkillsSaturation), base, issues,
	)
	return out, issues
}

func parseConfigurableSkillRootKind(raw string) (leaf.SkillRootKind, error) {
	switch leaf.SkillRootKind(raw) {
	case leaf.SkillRootBlueprint, leaf.SkillRootLearned, leaf.SkillRootProject, leaf.SkillRootDogfood:
		return leaf.SkillRootKind(raw), nil
	default:
		return "", fmt.Errorf("invalid configurable skill root kind %q", raw)
	}
}

func decodeSkillConfigRoots(val Value, base Path, issues []Issue) ([]SkillConfigRoot, []Issue) {
	if val.Kind != KindList {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]SkillConfigRoot, 0, len(val.Items))
	for i, item := range val.Items {
		ip := base.Append(IndexSeg(i))
		kept, kIssues := decodeObjectKeys(item, []string{keyKind, keyPath}, UnknownKeysStrict, ip)
		if item.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		issues = append(issues, kIssues...)
		var root SkillConfigRoot
		root.Kind, issues = requireEnum(kept, keyKind, parseConfigurableSkillRootKind, ip, issues)
		root.Path, issues = requireNonEmptyString(kept, keyPath, ip, issues)
		out = append(out, root)
	}
	return out, issues
}
