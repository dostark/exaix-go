package schemas

import (
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyAutoApprove         = "auto_approve"
	keySession             = "session"
	keyEmbedding           = "embedding"
	keyConfidenceThreshold = "confidence_threshold"
	keyDelayHours          = "delay_hours"
	keySourcesAllowed      = "sources_allowed"
	keyExpandLinks         = "expand_links"
	keyDimension           = "dimension"
	keyEmbeddingBaseURL    = "baseUrl"
	keyEmbeddingAPIKey     = "apiKey"
	keyEmbeddingChunkSize  = "chunkSize"
	keyEmbeddingTimeoutMs  = "timeoutMs"

	defaultAutoApproveDelayHours = 24
	minAutoApproveDelayHours     = 1
	maxAutoApproveDelayHours     = 720
	defaultAutoApproveBatchSize  = 20
	minAutoApproveBatchSize      = 1
	maxAutoApproveBatchSize      = 100
	defaultEmbeddingModel        = "nomic-embed-text"
	defaultEmbeddingDimension    = 768
	minEmbeddingChunkSize        = 1
	maxEmbeddingChunkSize        = 100
	defaultAutoApproveSource     = "AGENT"
)

// autoApproveUpperSources lists the upper-case source names that the auto-approve list accepts besides the
// lower-case memory bank sources.
func autoApproveUpperSources() []string {
	return []string{
		"EXECUTION", "USER", "AGENT", "LEARNED", "CORE", "PROJECT", "FILE", "DATABASE", "LLM",
	}
}

// MemoryAutoApproveConfig holds the [memory.auto_approve] settings.
type MemoryAutoApproveConfig struct {
	Enabled             bool
	ConfidenceThreshold leaf.ConfidenceAssessmentLevel
	DelayHours          int
	SourcesAllowed      []string
	MaxBatchSize        int
}

// MemorySessionConfig holds the [memory.session] settings.
type MemorySessionConfig struct {
	ExpandLinks bool
}

// MemoryEmbeddingConfig holds the optional [memory.embedding] settings.
type MemoryEmbeddingConfig struct {
	Provider  leaf.ProviderType
	Model     string
	Dimension int
	BaseURL   Field[string]
	APIKey    Field[string]
	ChunkSize Field[int]
	TimeoutMs Field[int]
}

// MemoryConfig holds the [memory] configuration block.
type MemoryConfig struct {
	AutoApprove MemoryAutoApproveConfig
	Session     MemorySessionConfig
	Embedding   *MemoryEmbeddingConfig
}

func defaultMemoryConfig() MemoryConfig {
	return MemoryConfig{AutoApprove: MemoryAutoApproveConfig{
		ConfidenceThreshold: leaf.ConfidenceHigh, DelayHours: defaultAutoApproveDelayHours,
		SourcesAllowed: []string{defaultAutoApproveSource}, MaxBatchSize: defaultAutoApproveBatchSize,
	}}
}

func decodeMemoryConfig(val Value, out MemoryConfig, base Path, issues []Issue) (MemoryConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyAutoApprove, keySession, keyEmbedding}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.AutoApprove, issues = decodeConfigBlock(
		kept, keyAutoApprove, out.AutoApprove, base, issues, decodeAutoApproveConfig,
	)
	out.Session, issues = decodeConfigBlock(kept, keySession, out.Session, base, issues, decodeMemorySessionConfig)
	out.Embedding, issues = decodeOptionalPtr(kept, keyEmbedding, base, decodeMemoryEmbeddingConfig, issues)
	return out, issues
}

func decodeAutoApproveConfig(
	val Value, out MemoryAutoApproveConfig, base Path, issues []Issue,
) (MemoryAutoApproveConfig, []Issue) {
	known := []string{keyEnabled, keyConfidenceThreshold, keyDelayHours, keySourcesAllowed, keyMaxBatchSize}
	kept, kIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.Enabled, issues = optionalBool(kept, keyEnabled, out.Enabled, base, issues)
	out.ConfidenceThreshold, issues = optionalEnumDefault(
		kept, keyConfidenceThreshold, out.ConfidenceThreshold, leaf.ParseConfidenceAssessmentLevel, base, issues,
	)
	out.DelayHours, issues = optionalIntDefault(
		kept, keyDelayHours, out.DelayHours, rangeInt(minAutoApproveDelayHours, maxAutoApproveDelayHours), base, issues,
	)
	out.SourcesAllowed, issues = decodeAutoApproveSources(kept, base, out.SourcesAllowed, issues)
	out.MaxBatchSize, issues = optionalIntDefault(
		kept, keyMaxBatchSize, out.MaxBatchSize,
		rangeInt(minAutoApproveBatchSize, maxAutoApproveBatchSize), base, issues,
	)
	return out, issues
}

func decodeAutoApproveSources(
	kept map[string]Value, base Path, fallback []string, issues []Issue,
) ([]string, []Issue) {
	v, ok := kept[keySourcesAllowed]
	if !ok {
		return fallback, issues
	}
	p := base.Append(KeySeg(keySourcesAllowed))
	if v.Kind != KindList {
		return fallback, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]string, 0, len(v.Items))
	for i, item := range v.Items {
		ip := p.Append(IndexSeg(i))
		if item.Kind != KindString {
			issues = append(issues, Issue{Path: ip, Code: IssueInvalidType, Message: msgExpectedString})
			continue
		}
		if _, err := leaf.ParseMemoryBankSource(item.Text); err != nil &&
			!slices.Contains(autoApproveUpperSources(), item.Text) {
			issues = append(issues, Issue{Path: ip, Code: IssueInvalidValue, Message: err.Error()})
			continue
		}
		out = append(out, item.Text)
	}
	return out, issues
}

func decodeMemorySessionConfig(
	val Value, out MemorySessionConfig, base Path, issues []Issue,
) (MemorySessionConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyExpandLinks}, UnknownKeysStrip, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	out.ExpandLinks, issues = optionalBool(kept, keyExpandLinks, out.ExpandLinks, base, issues)
	return out, issues
}

func decodeMemoryEmbeddingConfig(val Value, base Path) (MemoryEmbeddingConfig, error) {
	known := []string{
		keyProvider, keyModel, keyDimension, keyEmbeddingBaseURL, keyEmbeddingAPIKey,
		keyEmbeddingChunkSize, keyEmbeddingTimeoutMs,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MemoryEmbeddingConfig{}, &ValidationError{Issues: issues}
	}
	out := MemoryEmbeddingConfig{
		Provider: leaf.ProviderOllama, Model: defaultEmbeddingModel, Dimension: defaultEmbeddingDimension,
	}
	out.Provider, issues = optionalEnumDefault(kept, keyProvider, out.Provider, leaf.ParseProviderType, base, issues)
	out.Model, issues = optionalStringDefault(kept, keyModel, out.Model, base, issues)
	out.Dimension, issues = optionalIntDefault(kept, keyDimension, out.Dimension, minInt(1), base, issues)
	out.BaseURL, issues = optionalStringField(kept, keyEmbeddingBaseURL, base, issues)
	out.APIKey, issues = optionalStringField(kept, keyEmbeddingAPIKey, base, issues)
	out.ChunkSize, issues = optionalIntField(
		kept, keyEmbeddingChunkSize, rangeInt(minEmbeddingChunkSize, maxEmbeddingChunkSize), base, issues,
	)
	out.TimeoutMs, issues = optionalIntField(kept, keyEmbeddingTimeoutMs, minInt(1), base, issues)
	if len(issues) > 0 {
		return MemoryEmbeddingConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
