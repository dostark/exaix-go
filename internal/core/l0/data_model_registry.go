package l0

// CapabilityProfile lists the capabilities that a model selection requires.
type CapabilityProfile struct {
	MinContextWindow        *int64   `json:"minContextWindow,omitzero"`
	SupportsThinking        *bool    `json:"supportsThinking,omitzero"`
	SupportsEffort          *bool    `json:"supportsEffort,omitzero"`
	MaxCostPerMillionTokens *float64 `json:"maxCostPerMillionTokens,omitzero"`
}

// LatencyStats summarizes the observed latency of a model.
type LatencyStats struct {
	P50Ms       float64 `json:"p50Ms"`
	P95Ms       float64 `json:"p95Ms"`
	P99Ms       float64 `json:"p99Ms"`
	SampleCount int64   `json:"sampleCount"`
	LastUpdated int64   `json:"lastUpdated"`
}

// ModelEntry is one model of the registry.
type ModelEntry struct {
	Provider        string            `json:"provider"`
	Model           string            `json:"model"`
	Capabilities    CapabilityProfile `json:"capabilities"`
	ContextWindow   int64             `json:"contextWindow"`
	CostPer1kTokens float64           `json:"costPer1kTokens"`
}

// ModelPricing is the price of one model in USD per million tokens.
type ModelPricing struct {
	Provider             string            `json:"provider"`
	Model                string            `json:"model"`
	InputPerMtok         *float64          `json:"inputPerMtok,omitzero"`
	OutputPerMtok        *float64          `json:"outputPerMtok,omitzero"`
	CacheReadPerMtok     *float64          `json:"cacheReadPerMtok,omitzero"`
	CacheCreationPerMtok *float64          `json:"cacheCreationPerMtok,omitzero"`
	Provenance           PricingProvenance `json:"provenance"`
	VerifiedAt           *int64            `json:"verifiedAt,omitzero"`
	SourceURL            *string           `json:"sourceUrl,omitzero"`
}

// RateLimitStatus reports the remaining request budget of a model.
type RateLimitStatus struct {
	Remaining int64 `json:"remaining"`
	MaxRPM    int64 `json:"maxRpm"`
	ResetAt   int64 `json:"resetAt"`
}

// ProviderDefaults holds the defaults that every provider advertises.
type ProviderDefaults struct {
	DefaultModel            string `json:"defaultModel"`
	DefaultEndpoint         string `json:"defaultEndpoint"`
	DefaultTimeoutMs        int64  `json:"defaultTimeoutMs"`
	DefaultRetryMaxAttempts int64  `json:"defaultRetryMaxAttempts"`
	DefaultRetryBackoffMs   int64  `json:"defaultRetryBackoffMs"`
}
