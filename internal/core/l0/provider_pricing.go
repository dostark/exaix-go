package l0

import (
	"math"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	pricingKeySeparator            = ":"
	openAIGPT6LunaModel            = "gpt-6-luna"
	openAIGPT5MiniModel            = "gpt-5-mini"
	anthropicSonnet5Model          = "claude-sonnet-5"
	anthropicSonnet55Model         = "claude-sonnet-5-5"
	anthropicOpus55Model           = "claude-opus-5-5"
	anthropicHaiku55Model          = "claude-haiku-5-5"
	openAILunaPricingURL           = "https://developers.openai.com/api/docs/models/gpt-6-luna"
	openAIPricingURL               = "https://developers.openai.com/api/docs/pricing"
	deepSeekPricingURL             = "https://api-docs.deepseek.com/quick_start/pricing"
	anthropicPricingURL            = "https://platform.claude.com/docs/en/about-claude/pricing"
	googlePricingURL               = "https://ai.google.dev/gemini-api/docs/pricing"
	verifiedOpenAILunaMs     int64 = 1790553600000
	verifiedDeepSeekProMs    int64 = 1790640000000
	verifiedGoogleFlashMs    int64 = 1791676800000
	verifiedAnthropicAndMini int64 = 1794528000000
	verifiedDeepSeekFlashMs  int64 = 1796601600000
	rateLunaInput                  = 0.1
	rateLunaOutput                 = 0.5
	rateLunaCacheRead              = 0.01
	rateLunaCacheCreation          = 0.125
	rateDeepSeekProInput           = 1.32
	rateDeepSeekProOutput          = 3.96
	rateDeepSeekProCacheRead       = 0.044
	rateDeepSeekFlashInput         = 0.30
	rateDeepSeekFlashOutput        = 1.20
	rateDeepSeekFlashRead          = 0.006
	rateSonnetInput                = 2.0
	rateSonnetOutput               = 10.0
	rateSonnet5CacheRead           = 0.2
	rateSonnet55CacheRead          = 0.1
	rateSonnetCacheCreation        = 2.5
	rateOpusInput                  = 4.0
	rateOpusOutput                 = 20.0
	rateOpusCacheRead              = 0.2
	rateOpusCacheCreation          = 5.0
	rateGPT5MiniInput              = 0.25
	rateGPT5MiniOutput             = 2.0
	rateGPT5MiniCacheRead          = 0.025
	rateGemini38FlashInput         = 0.75
	rateGemini38FlashOutput        = 3.75
	googleFlashModel               = "gemini-3.8-flash"
	rateHaikuInput                 = 0.1
	rateHaikuOutput                = 0.5
	rateHaikuCacheRead             = 0.01
	rateHaikuCacheCreation         = 0.125
)

// PricingOverlay returns a fresh copy of the verified static model pricing table keyed by "provider:model".
func PricingOverlay() map[string]ModelPricing {
	entries := [...]ModelPricing{
		{
			Provider: string(leaf.ProviderOpenAI), Model: openAIGPT6LunaModel,
			SourceURL: new(openAILunaPricingURL), VerifiedAt: new(verifiedOpenAILunaMs),
			InputPerMtok: new(rateLunaInput), OutputPerMtok: new(rateLunaOutput),
			CacheReadPerMtok: new(rateLunaCacheRead), CacheCreationPerMtok: new(rateLunaCacheCreation),
		},
		{
			Provider: string(schemas.CompatibleProfileDeepSeek), Model: deepSeekProModel,
			SourceURL: new(deepSeekPricingURL), VerifiedAt: new(verifiedDeepSeekProMs),
			InputPerMtok: new(rateDeepSeekProInput), OutputPerMtok: new(rateDeepSeekProOutput),
			CacheReadPerMtok: new(rateDeepSeekProCacheRead),
		},
		{
			Provider: string(schemas.CompatibleProfileDeepSeek), Model: deepSeekFlashModel,
			SourceURL: new(deepSeekPricingURL), VerifiedAt: new(verifiedDeepSeekFlashMs),
			InputPerMtok: new(rateDeepSeekFlashInput), OutputPerMtok: new(rateDeepSeekFlashOutput),
			CacheReadPerMtok: new(rateDeepSeekFlashRead),
		},
		{
			Provider: string(leaf.ProviderAnthropic), Model: anthropicSonnet5Model,
			SourceURL: new(anthropicPricingURL), VerifiedAt: new(verifiedAnthropicAndMini),
			InputPerMtok: new(rateSonnetInput), OutputPerMtok: new(rateSonnetOutput),
			CacheReadPerMtok: new(rateSonnet5CacheRead), CacheCreationPerMtok: new(rateSonnetCacheCreation),
		},
		{
			Provider: string(leaf.ProviderAnthropic), Model: anthropicSonnet55Model,
			SourceURL: new(anthropicPricingURL), VerifiedAt: new(verifiedAnthropicAndMini),
			InputPerMtok: new(rateSonnetInput), OutputPerMtok: new(rateSonnetOutput),
			CacheReadPerMtok: new(rateSonnet55CacheRead), CacheCreationPerMtok: new(rateSonnetCacheCreation),
		},
		{
			Provider: string(leaf.ProviderAnthropic), Model: anthropicOpus55Model,
			SourceURL: new(anthropicPricingURL), VerifiedAt: new(verifiedAnthropicAndMini),
			InputPerMtok: new(rateOpusInput), OutputPerMtok: new(rateOpusOutput),
			CacheReadPerMtok: new(rateOpusCacheRead), CacheCreationPerMtok: new(rateOpusCacheCreation),
		},
		{
			Provider: string(leaf.ProviderAnthropic), Model: anthropicHaiku55Model,
			SourceURL: new(anthropicPricingURL), VerifiedAt: new(verifiedAnthropicAndMini),
			InputPerMtok: new(rateHaikuInput), OutputPerMtok: new(rateHaikuOutput),
			CacheReadPerMtok: new(rateHaikuCacheRead), CacheCreationPerMtok: new(rateHaikuCacheCreation),
		},
		{
			Provider: string(leaf.ProviderOpenAI), Model: openAIGPT5MiniModel,
			SourceURL: new(openAIPricingURL), VerifiedAt: new(verifiedAnthropicAndMini),
			InputPerMtok: new(rateGPT5MiniInput), OutputPerMtok: new(rateGPT5MiniOutput),
			CacheReadPerMtok: new(rateGPT5MiniCacheRead),
		},
		{
			Provider: string(leaf.ProviderGoogle), Model: googleFlashModel,
			SourceURL: new(googlePricingURL), VerifiedAt: new(verifiedGoogleFlashMs),
			InputPerMtok: new(rateGemini38FlashInput), OutputPerMtok: new(rateGemini38FlashOutput),
		},
	}
	overlay := make(map[string]ModelPricing, len(entries))
	for _, entry := range entries {
		entry.Provenance = PricingProvenanceStatic
		overlay[entry.Provider+pricingKeySeparator+entry.Model] = entry
	}
	return overlay
}

// PriceCompatibleUsage prices reported compatible usage when the returned model has verified exact-match rates.
// Cached and reasoning counters are subsets of prompt or completion tokens, never additive token totals.
func PriceCompatibleUsage(
	profile schemas.CompatibleChatProfile,
	returnedModel string,
	usage CompatibleChatUsage,
	price *ModelPricing,
) (cost float64, priced bool) {
	if !validCompatiblePrice(profile, returnedModel, price) {
		return 0, false
	}
	cacheRead, cacheWrite, ok := compatibleCachedCounts(usage, price)
	if !ok {
		return 0, false
	}
	uncachedPrompt := usage.PromptTokens - cacheRead - cacheWrite
	// Round each product before addition to match the reference on targets with fused multiply-add.
	prompt := float64(float64(uncachedPrompt) * (*price.InputPerMtok))
	read := float64(float64(cacheRead) * deref(price.CacheReadPerMtok))
	write := float64(float64(cacheWrite) * deref(price.CacheCreationPerMtok))
	completion := float64(float64(usage.CompletionTokens) * (*price.OutputPerMtok))
	total := prompt + read + write + completion
	cost = total / leaf.TokensPerMtok
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		return 0, false
	}
	return cost, true
}

func validCompatiblePrice(
	profile schemas.CompatibleChatProfile, returnedModel string, price *ModelPricing,
) bool {
	if slices.Contains(leaf.OpenaiCompatibleUnpricedProfiles(), string(profile)) {
		return false
	}
	if price == nil || price.Provider != string(profile) || price.Model != returnedModel {
		return false
	}
	if price.Provenance == PricingProvenanceUnknown || price.Provenance == "" {
		return false
	}
	if price.VerifiedAt == nil || *price.VerifiedAt <= 0 || price.SourceURL == nil || *price.SourceURL == "" {
		return false
	}
	return validCompatibleRate(price.InputPerMtok) && validCompatibleRate(price.OutputPerMtok)
}

func compatibleCachedCounts(
	usage CompatibleChatUsage, price *ModelPricing,
) (cacheRead, cacheWrite int64, ok bool) {
	if usage.PromptTokens < 0 || usage.CompletionTokens < 0 {
		return 0, 0, false
	}
	cacheRead = optionalCount(usage.CacheReadTokens)
	cacheWrite = optionalCount(usage.CacheCreationTokens)
	if cacheRead < 0 || cacheWrite < 0 {
		return 0, 0, false
	}
	if cacheRead > 0 && !validCompatibleRate(price.CacheReadPerMtok) {
		return 0, 0, false
	}
	if cacheWrite > 0 && !validCompatibleRate(price.CacheCreationPerMtok) {
		return 0, 0, false
	}
	if cacheRead > usage.PromptTokens || cacheWrite > usage.PromptTokens-cacheRead {
		return 0, 0, false
	}
	return cacheRead, cacheWrite, true
}

func validCompatibleRate(rate *float64) bool {
	return rate != nil && !math.IsNaN(*rate) && !math.IsInf(*rate, 0) && *rate >= 0
}

func optionalCount(count *int64) int64 {
	if count == nil {
		return 0
	}
	return *count
}

func deref(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}
