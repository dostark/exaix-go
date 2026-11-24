package schemas

const (
	keyPromptPreviewLength   = "prompt_preview_length"
	keyPromptPreviewExtended = "prompt_preview_extended"

	defaultPromptPreviewLength   = 100
	minPromptPreviewLength       = 10
	maxPromptPreviewLength       = 500
	defaultPromptPreviewExtended = 500
	minPromptPreviewExtended     = 50
	maxPromptPreviewExtended     = 1000
)

// UIConfig holds the [ui] prompt preview settings.
type UIConfig struct {
	PromptPreviewLength   float64
	PromptPreviewExtended float64
}

func defaultUIConfig() UIConfig {
	return UIConfig{
		PromptPreviewLength: defaultPromptPreviewLength, PromptPreviewExtended: defaultPromptPreviewExtended,
	}
}

func decodeUIConfig(val Value, out UIConfig, base Path, issues []Issue) (UIConfig, []Issue) {
	known := []string{keyPromptPreviewLength, keyPromptPreviewExtended}
	kept, foundIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, foundIssues...)
	out.PromptPreviewLength, issues = optionalFloatDefault(
		kept, keyPromptPreviewLength, out.PromptPreviewLength,
		rangeFloat(minPromptPreviewLength, maxPromptPreviewLength), base, issues,
	)
	out.PromptPreviewExtended, issues = optionalFloatDefault(
		kept, keyPromptPreviewExtended, out.PromptPreviewExtended,
		rangeFloat(minPromptPreviewExtended, maxPromptPreviewExtended), base, issues,
	)
	return out, issues
}
