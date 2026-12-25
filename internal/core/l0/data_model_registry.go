package l0

// PricingProvenance records where a model price came from.
type PricingProvenance string

// PricingProvenance values are the closed set of price origins.
const (
	PricingProvenanceEndpoint     PricingProvenance = "endpoint"
	PricingProvenanceStatic       PricingProvenance = "static"
	PricingProvenanceRemoteStatic PricingProvenance = "remote_static"
	PricingProvenanceUnknown      PricingProvenance = "unknown"
)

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
