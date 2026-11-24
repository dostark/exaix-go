package schemas

const (
	defaultMockDelayMs      = 100
	minMockDelayMs          = 0
	maxMockDelayMs          = 5000
	defaultMockInputTokens  = 100
	defaultMockOutputTokens = 200
	minMockTokens           = 1
	maxMockTokens           = 10000
)

// MockProviderConfig holds the [mock] provider settings.
type MockProviderConfig struct {
	DelayMs      float64
	InputTokens  float64
	OutputTokens float64
}

func defaultMockProviderConfig() MockProviderConfig {
	return MockProviderConfig{
		DelayMs: defaultMockDelayMs, InputTokens: defaultMockInputTokens, OutputTokens: defaultMockOutputTokens,
	}
}

func decodeMockProviderConfig(
	val Value, out MockProviderConfig, base Path, issues []Issue,
) (MockProviderConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(
		val, []string{keyDelayMs, keyInputTokens, keyOutputTokens}, UnknownKeysStrip, base,
	)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return out, issues
	}
	tokens := rangeFloat(minMockTokens, maxMockTokens)
	out.DelayMs, issues = optionalFloatDefault(
		kept, keyDelayMs, out.DelayMs, rangeFloat(minMockDelayMs, maxMockDelayMs), base, issues,
	)
	out.InputTokens, issues = optionalFloatDefault(kept, keyInputTokens, out.InputTokens, tokens, base, issues)
	out.OutputTokens, issues = optionalFloatDefault(kept, keyOutputTokens, out.OutputTokens, tokens, base, issues)
	return out, issues
}
