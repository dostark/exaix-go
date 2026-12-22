package l0

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// OpenRouter defaults and recorded limits.
const (
	// OpenRouterDefaultModel is the default OpenRouter model identifier.
	OpenRouterDefaultModel = "openai/gpt-4o-mini"
	// OpenRouterOrigin is the pinned OpenRouter origin.
	OpenRouterOrigin = "https://openrouter.ai"
	// OpenRouterChatPath is the pinned OpenRouter chat completions path.
	OpenRouterChatPath = "/api/v1/chat/completions"
	// OpenRouterDefaultTimeoutMs is the default OpenRouter timeout in milliseconds.
	OpenRouterDefaultTimeoutMs = 60_000
	// OpenRouterDefaultRetryMaxAttempts is the default OpenRouter retry attempt count.
	OpenRouterDefaultRetryMaxAttempts = 3
	// OpenRouterDefaultRetryBackoffMs is the default OpenRouter retry backoff in milliseconds.
	OpenRouterDefaultRetryBackoffMs = 1000
	// OpenRouterDefaultResponseBytes is the default raw response size cap.
	OpenRouterDefaultResponseBytes = leaf.OpenaiCompatibleMaxResponseBytes
	// OpenRouterPrivacyMinClassification is the first classification that forces privacy pins.
	OpenRouterPrivacyMinClassification = leaf.DataClassificationConfidential
	// OpenRouterSessionMaxChars bounds the sticky session identifier.
	OpenRouterSessionMaxChars = 256
	// OpenRouterErrorFieldMaxChars bounds one cleaned upstream error field.
	OpenRouterErrorFieldMaxChars = 300
	// OpenRouterModelIDMaxChars bounds one cleaned response model identifier.
	OpenRouterModelIDMaxChars = 200
	// OpenRouterRetryAfterMaxMs caps a parsed Retry-After wait.
	OpenRouterRetryAfterMaxMs = 3_600_000
	// OpenRouterErrorBodyMaxBytes bounds a recorded OpenRouter error body.
	OpenRouterErrorBodyMaxBytes = 64 << 10
	// TokenizerSafetyFactorClaude47 adds input-token headroom for Claude 4.7 and later.
	TokenizerSafetyFactorClaude47 = 1.3
)

// OpenRouter recorded header, site and shaping constants.
const (
	// OpenRouterHeaderReferer carries the ranking site URL.
	OpenRouterHeaderReferer = "HTTP-Referer"
	// OpenRouterHeaderTitle carries the ranking site name.
	OpenRouterHeaderTitle = "X-Title"
	// OpenRouterDefaultSiteName is the default ranking site name.
	OpenRouterDefaultSiteName = "Exaix"
	// OpenRouterDefaultSiteURL is the default ranking site URL.
	OpenRouterDefaultSiteURL = "https://exaix.dev"
	// OpenRouterFinishReasonLength marks a reply cut off at the token limit.
	OpenRouterFinishReasonLength = "length"
	// OpenRouterToolsParameter names the capability parameter that allows tool definitions.
	OpenRouterToolsParameter = "tools"
	// OpenRouterNativeFinishRefusal is the native finish reason that maps to refusal.
	OpenRouterNativeFinishRefusal = "refusal"

	openRouterStructuredSchemaMaxBytes   = 64 << 10
	openRouterStructuredSchemaMaxNesting = 64
	openRouterJSONModeInstruction        = "Respond with a single json object matching the supplied schema. " +
		"This overrides any earlier instruction to use <content> or other wrapper tags. The first character of your " +
		"reply must be {. No prose, no markdown fence."
	openRouterStructuredSchemaName         = "exaix_structured_output"
	openRouterJSONInstructionSeparator     = "\n\n"
	openRouterJSONSchemaInstructionPrefix  = "JSON schema: "
	openRouterStructuredModeJSONSchema     = "json_schema"
	openRouterStructuredModeJSONObject     = "json_object"
	openRouterStructuredReasonNotStrict    = "schema_not_strict_representable"
	openRouterStructuredReasonRouteRefused = "route_refused_json_schema"
	openRouterToolChoiceAny                = "any"
)

// OpenRouter keyword, status and model parsing constants.
const (
	openRouterJSONNull                    = "null"
	openRouterKeywordType                 = "type"
	openRouterKeywordProperties           = "properties"
	openRouterKeywordRequired             = "required"
	openRouterKeywordAdditionalProperties = "additionalProperties"
	openRouterKeywordItems                = "items"
	openRouterKeywordAnyOf                = "anyOf"
	openRouterKeywordDefs                 = "$defs"
	openRouterKeywordRef                  = "$ref"
	openRouterKeywordName                 = "name"
	openRouterKeywordTitle                = "title"
	openRouterKeywordDescription          = "description"
	openRouterKeywordEnum                 = "enum"
	openRouterKeywordConst                = "const"
	openRouterKeywordMinimum              = "minimum"
	openRouterKeywordMaximum              = "maximum"
	openRouterKeywordExclusiveMinimum     = "exclusiveMinimum"
	openRouterKeywordExclusiveMaximum     = "exclusiveMaximum"
	openRouterKeywordMultipleOf           = "multipleOf"
	openRouterKeywordMinLength            = "minLength"
	openRouterKeywordMaxLength            = "maxLength"
	openRouterKeywordMinItems             = "minItems"
	openRouterKeywordMaxItems             = "maxItems"
	openRouterTextPartType                = "text"
	openRouterHTTPBadRequest              = 400
	openRouterHTTPUnauthorized            = 401
	openRouterHTTPPaymentRequired         = 402
	openRouterHTTPForbidden               = 403
	openRouterHTTPNotFound                = 404
	openRouterHTTPRequestTimeout          = 408
	openRouterHTTPPayloadTooLarge         = 413
	openRouterHTTPTooManyRequests         = 429
	openRouterHTTPMinServerError          = 500
	openRouterHTTPMaxServerError          = 599
	openRouterHTTPServiceUnavailable      = 503
	claudeModelMinorPartCount             = 3
)

// UsageCostSource names how a settled call obtained its cost.
const (
	UsageCostSourceProviderReported = string(CostSourceProviderReported)
	UsageCostSourcePartial          = "partial"
	UsageCostSourceEstimated        = string(CostSourceEstimated)
	UsageCostSourceUnknown          = "unknown"
)

var (
	// ErrOpenRouterToolsUnsupported reports a tool-bearing request on an entry without tools support.
	ErrOpenRouterToolsUnsupported = errors.New(string(leaf.ProviderUnsupportedCallOption))
	// ErrOpenRouterPrivacyUnenforceable reports privacy pins that cannot be enforced.
	ErrOpenRouterPrivacyUnenforceable = errors.New(string(leaf.ProviderFallbackPrivacyUnenforceable))
)

//go:embed testdata/reference/openrouter_capabilities.json
var openRouterCapabilitiesJSON []byte

// OpenRouterReasoningCapability describes one model's reasoning controls.
type OpenRouterReasoningCapability struct {
	Mandatory         bool
	SupportedEfforts  []string
	DefaultEffort     string
	SupportsMaxTokens bool
}

// OpenRouterCapability is one recorded static capability entry.
type OpenRouterCapability struct {
	ID                  string
	ContextLength       int
	SupportedParameters []string
	InputPerMtok        *float64
	OutputPerMtok       *float64
	Reasoning           *OpenRouterReasoningCapability
	Tokenizer           string
}

// SupportsTools reports whether the entry lists the tools parameter.
func (c OpenRouterCapability) SupportsTools() bool {
	return slices.Contains(c.SupportedParameters, OpenRouterToolsParameter)
}

// EstimatorModel returns the tokenizer estimator model for the capability family.
func (c OpenRouterCapability) EstimatorModel(configured string) string {
	switch c.Tokenizer {
	case "GPT":
		return "gpt-4o"
	case "Claude":
		return "claude-sonnet-4"
	case "Gemini":
		return "gemini-2.5-flash"
	default:
		return configured
	}
}

// OpenRouterCapabilityTable holds the recorded capability entries by model id.
type OpenRouterCapabilityTable struct {
	entries map[string]OpenRouterCapability
}

// Lookup returns the recorded capability of a model.
func (t OpenRouterCapabilityTable) Lookup(model string) (OpenRouterCapability, bool) {
	entry, ok := t.entries[model]
	return entry, ok
}

type openRouterCapabilityFile struct {
	Entries []openRouterCapabilityEntry `json:"entries"`
}

type openRouterCapabilityEntry struct {
	ID                  string                  `json:"id"`
	ContextLength       int                     `json:"context_length"`
	SupportedParameters []string                `json:"supported_parameters"`
	Reasoning           *openRouterReasoningRef `json:"reasoning"`
	Tokenizer           string                  `json:"tokenizer"`
	Pricing             struct {
		PromptPerToken     string `json:"prompt_per_token"`
		CompletionPerToken string `json:"completion_per_token"`
	} `json:"pricing"`
}

type openRouterReasoningRef struct {
	Mandatory         bool     `json:"mandatory"`
	SupportedEfforts  []string `json:"supported_efforts"`
	DefaultEffort     string   `json:"default_effort"`
	SupportsMaxTokens bool     `json:"supports_max_tokens"`
}

// DefaultOpenRouterCapabilities parses the embedded recorded capability table.
func DefaultOpenRouterCapabilities() OpenRouterCapabilityTable {
	var file openRouterCapabilityFile
	if err := json.Unmarshal(openRouterCapabilitiesJSON, &file); err != nil {
		return OpenRouterCapabilityTable{entries: map[string]OpenRouterCapability{}}
	}
	entries := make(map[string]OpenRouterCapability, len(file.Entries))
	for _, raw := range file.Entries {
		capability := OpenRouterCapability{
			ID: raw.ID, ContextLength: raw.ContextLength, Tokenizer: raw.Tokenizer,
			SupportedParameters: slices.Clone(raw.SupportedParameters),
			InputPerMtok:        parseOpenRouterPricePerToken(raw.Pricing.PromptPerToken),
			OutputPerMtok:       parseOpenRouterPricePerToken(raw.Pricing.CompletionPerToken),
		}
		if raw.Reasoning != nil {
			capability.Reasoning = &OpenRouterReasoningCapability{
				Mandatory: raw.Reasoning.Mandatory, SupportedEfforts: slices.Clone(raw.Reasoning.SupportedEfforts),
				DefaultEffort: raw.Reasoning.DefaultEffort, SupportsMaxTokens: raw.Reasoning.SupportsMaxTokens,
			}
		}
		entries[raw.ID] = capability
	}
	return OpenRouterCapabilityTable{entries: entries}
}

func parseOpenRouterPricePerToken(raw string) *float64 {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return nil
	}
	perMtok := value * float64(leaf.TokensPerMtok)
	return &perMtok
}

// OpenRouterReasoningBody is the reasoning object placed on the request body.
type OpenRouterReasoningBody struct {
	Effort    string `json:"effort,omitzero"`
	MaxTokens *int64 `json:"max_tokens,omitzero"`
	Enabled   *bool  `json:"enabled,omitzero"`
}

// ReasoningFor selects the reasoning object that the capability entry accepts.
// Effort wins over a budget; thinking off uses enabled false or the lowest listed effort when mandatory.
func ReasoningFor(
	effort string, thinking *bool, thinkingBudget *int64, capability *OpenRouterCapability,
) *OpenRouterReasoningBody {
	if capability == nil || capability.Reasoning == nil {
		return nil
	}
	reasoning := capability.Reasoning
	if effort != "" && slices.Contains(reasoning.SupportedEfforts, effort) {
		return &OpenRouterReasoningBody{Effort: effort}
	}
	if thinkingBudget != nil && reasoning.SupportsMaxTokens {
		return &OpenRouterReasoningBody{MaxTokens: thinkingBudget}
	}
	if thinking != nil && !*thinking {
		if !reasoning.Mandatory {
			enabled := false
			return &OpenRouterReasoningBody{Enabled: &enabled}
		}
		for _, candidate := range []string{"minimal", "low", "medium", "high", "xhigh", "max"} {
			if slices.Contains(reasoning.SupportedEfforts, candidate) {
				return &OpenRouterReasoningBody{Effort: candidate}
			}
		}
	}
	return nil
}

// OpenRouterHints holds the best-effort sampling and parallel-call hints.
type OpenRouterHints struct {
	Temperature       *float64
	TopP              *float64
	Stop              []string
	ParallelToolCalls *bool
}

// DropUnlistedHints removes each hint that the capability entry does not list.
func DropUnlistedHints(hints *OpenRouterHints, capability *OpenRouterCapability) {
	if hints == nil || capability == nil {
		return
	}
	if !slices.Contains(capability.SupportedParameters, "temperature") {
		hints.Temperature = nil
	}
	if !slices.Contains(capability.SupportedParameters, "top_p") {
		hints.TopP = nil
	}
	if !slices.Contains(capability.SupportedParameters, "stop") {
		hints.Stop = nil
	}
	if !slices.Contains(capability.SupportedParameters, "parallel_tool_calls") {
		hints.ParallelToolCalls = nil
	}
}

// RequireParameters sets provider.require_parameters true for a routed feature unless the operator set it.
func RequireParameters(provider *schemas.OpenRouterProviderRouting, routed bool) *schemas.OpenRouterProviderRouting {
	if !routed {
		return provider
	}
	if provider == nil {
		return &schemas.OpenRouterProviderRouting{RequireParameters: schemas.Set(true)}
	}
	if provider.RequireParameters.IsAbsent() {
		copied := *provider
		copied.RequireParameters = schemas.Set(true)
		return &copied
	}
	return provider
}

// SessionKey returns the sticky session key for a trace id, or empty when it cannot be sent.
func SessionKey(traceID string, routing *schemas.OpenRouterProviderRouting) string {
	if traceID == "" || len(traceID) > OpenRouterSessionMaxChars {
		return ""
	}
	if routing != nil && routing.Order != nil {
		return ""
	}
	return traceID
}

// CleanOpenRouterUpstreamText replaces Cc and Cf control characters with spaces, trims and caps the text.
func CleanOpenRouterUpstreamText(value string, maxChars int) string {
	if maxChars <= 0 {
		return ""
	}
	valid := strings.ToValidUTF8(value, " ")
	replaced := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, valid)
	trimmed := strings.TrimSpace(replaced)
	var builder strings.Builder
	count := 0
	for _, r := range trimmed {
		if count == maxChars {
			break
		}
		builder.WriteRune(r)
		count++
	}
	return builder.String()
}

// OpenRouterCacheControl is the cache breakpoint marker on a text content part.
type OpenRouterCacheControl struct {
	Type string `json:"type"`
}

// OpenRouterCacheControlPart is one cached user text part.
type OpenRouterCacheControlPart struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text"`
	CacheControl OpenRouterCacheControl `json:"cache_control"`
}

// ApplyCacheControl wraps a leading user prompt in one cache breakpoint for a documented model.
// It returns the plain string when caching is disabled or the model is not listed.
func ApplyCacheControl(content, model string, enabled bool) any {
	if !enabled || !hasOpenRouterExplicitCache(model) {
		return content
	}
	return []OpenRouterCacheControlPart{{
		Type: openRouterTextPartType, Text: content, CacheControl: OpenRouterCacheControl{Type: "ephemeral"},
	}}
}

func hasOpenRouterExplicitCache(model string) bool {
	if strings.HasPrefix(model, "anthropic/claude") || strings.HasPrefix(model, "google/gemini") {
		return true
	}
	switch model {
	case "deepseek/deepseek-v3.2", "qwen/qwen3-max", "qwen/qwen-plus",
		"qwen/qwen3.6-plus", "qwen/qwen3-coder-plus", "qwen/qwen3-coder-flash":
		return true
	default:
		return false
	}
}

// OpenRouterPrivacyPlan applies the forced privacy fields and upstream pin rules.
// A classification of confidential or restricted forces zdr, deny collection and no fallbacks;
// a managed hop always pins one upstream provider.
func OpenRouterPrivacyPlan(
	cfg schemas.AIOpenRouterConfig, classification leaf.DataClassification, managedHop bool,
) (schemas.OpenRouterRoutingConfig, error) {
	if !classification.Valid() {
		return schemas.OpenRouterRoutingConfig{}, ErrOpenRouterPrivacyUnenforceable
	}
	out := cloneOpenRouterRouting(cfg.Routing)
	if openRouterProviderPinsBlank(out.Provider) {
		return schemas.OpenRouterRoutingConfig{}, ErrOpenRouterPrivacyUnenforceable
	}
	highPrivacy := classification == leaf.DataClassificationConfidential ||
		classification == leaf.DataClassificationRestricted
	if !highPrivacy && !managedHop {
		return out, nil
	}
	if out.Provider == nil {
		out.Provider = &schemas.OpenRouterProviderRouting{}
	}
	if err := forceOpenRouterPrivacyProvider(out.Provider, highPrivacy, managedHop); err != nil {
		return schemas.OpenRouterRoutingConfig{}, err
	}
	if highPrivacy {
		if !forceOpenRouterFieldBool(&out.ZDR, true) {
			return schemas.OpenRouterRoutingConfig{}, ErrOpenRouterPrivacyUnenforceable
		}
		if !forceOpenRouterFieldString(&out.DataCollection, "deny") {
			return schemas.OpenRouterRoutingConfig{}, ErrOpenRouterPrivacyUnenforceable
		}
	}
	return out, nil
}

func openRouterProviderPinsBlank(provider *schemas.OpenRouterProviderRouting) bool {
	if provider == nil {
		return false
	}
	for _, values := range [][]string{provider.Order, provider.Only, provider.Ignore} {
		for _, value := range values {
			if strings.TrimSpace(value) == "" {
				return true
			}
		}
	}
	return false
}

func forceOpenRouterPrivacyProvider(
	provider *schemas.OpenRouterProviderRouting, highPrivacy, managedHop bool,
) error {
	if provider.AllowFallbacks.IsSet() && provider.AllowFallbacks.Value {
		return ErrOpenRouterPrivacyUnenforceable
	}
	if !forceOpenRouterFieldBool(&provider.AllowFallbacks, false) {
		return ErrOpenRouterPrivacyUnenforceable
	}
	if managedHop {
		if len(provider.Only) != 1 || len(provider.Order) != 1 ||
			strings.TrimSpace(provider.Only[0]) == "" || strings.TrimSpace(provider.Order[0]) == "" ||
			provider.Only[0] != provider.Order[0] || len(provider.Ignore) > 0 {
			return ErrOpenRouterPrivacyUnenforceable
		}
		return nil
	}
	if highPrivacy {
		onlyPinned := len(provider.Only) > 0
		orderPinned := len(provider.Order) > 0
		if onlyPinned == orderPinned {
			return ErrOpenRouterPrivacyUnenforceable
		}
	}
	return nil
}

func forceOpenRouterFieldBool(field *schemas.Field[bool], value bool) bool {
	if !field.IsAbsent() && (!field.IsSet() || field.Value != value) {
		return false
	}
	*field = schemas.Set(value)
	return true
}

func forceOpenRouterFieldString(field *schemas.Field[string], value string) bool {
	if !field.IsAbsent() && (!field.IsSet() || field.Value != value) {
		return false
	}
	*field = schemas.Set(value)
	return true
}

func cloneOpenRouterRouting(routing *schemas.OpenRouterRoutingConfig) schemas.OpenRouterRoutingConfig {
	if routing == nil {
		return schemas.OpenRouterRoutingConfig{}
	}
	out := *routing
	if routing.Provider != nil {
		provider := *routing.Provider
		provider.Order = slices.Clone(routing.Provider.Order)
		provider.Only = slices.Clone(routing.Provider.Only)
		provider.Ignore = slices.Clone(routing.Provider.Ignore)
		provider.Quantizations = slices.Clone(routing.Provider.Quantizations)
		if routing.Provider.MaxPrice != nil {
			maxPrice := *routing.Provider.MaxPrice
			provider.MaxPrice = &maxPrice
		}
		out.Provider = &provider
	}
	return out
}

// OpenRouterUsageCost holds the settled cost fields of one OpenRouter call.
type OpenRouterUsageCost struct {
	CostUSD                  *float64
	CostSource               string
	Status                   string
	ReportedCreditsUSD       *float64
	UpstreamInferenceCostUSD *float64
	CacheDiscountUSD         *float64
	EstimatedUSD             *float64
	DeltaUSD                 *float64
}

// ReportedCost holds the typed reported cost fields of one OpenRouter response.
type ReportedCost struct {
	CreditsUSD               *float64
	IsBYOK                   bool
	UpstreamInferenceCostUSD *float64
	CacheDiscountUSD         *float64
	CacheWriteTokens         *int64
	ReasoningTokens          *int64
}

// ResolveOpenRouterUsageCost maps one decoded response onto the typed OpenRouter cost contract.
// Provider-reported credits are authoritative; an own-key receipt stays partial at the reserved bound;
// a present invalid reported value resolves unknown; an absent report uses the static estimate;
// an absent price remains unknown.
func ResolveOpenRouterUsageCost(
	model string, usage CompatibleChatUsage, reported *ReportedCost, reservedNUSD int64,
) OpenRouterUsageCost {
	cost := OpenRouterUsageCost{EstimatedUSD: reservedEstimateUSD(reservedNUSD)}
	if reported != nil && !validReportedCost(reported) {
		cost.CostSource = UsageCostSourceUnknown
		cost.Status = UsageCostSourceUnknown
		return cost
	}
	if reported != nil && reported.IsBYOK {
		cost.CostSource = UsageCostSourcePartial
		cost.Status = UsageCostSourcePartial
		cost.ReportedCreditsUSD = cloneCostFloat(reported.CreditsUSD)
		cost.UpstreamInferenceCostUSD = cloneCostFloat(reported.UpstreamInferenceCostUSD)
		cost.CacheDiscountUSD = cloneCostFloat(reported.CacheDiscountUSD)
		return cost
	}
	if reported != nil && reported.CreditsUSD != nil {
		credits := *reported.CreditsUSD
		reportedCredits := credits
		cost.CostUSD = &credits
		cost.CostSource = UsageCostSourceProviderReported
		cost.ReportedCreditsUSD = &reportedCredits
		cost.UpstreamInferenceCostUSD = cloneCostFloat(reported.UpstreamInferenceCostUSD)
		cost.CacheDiscountUSD = cloneCostFloat(reported.CacheDiscountUSD)
		cost.DeltaUSD = costEstimateDelta(credits, cost.EstimatedUSD)
		return cost
	}
	if staticCost, priced := PriceOpenRouterUsage(model, usage); priced {
		costUSD := staticCost
		cost.CostUSD = &costUSD
		cost.CostSource = UsageCostSourceEstimated
		cost.DeltaUSD = costEstimateDelta(costUSD, cost.EstimatedUSD)
		return cost
	}
	cost.CostSource = UsageCostSourceUnknown
	cost.Status = UsageCostSourceUnknown
	return cost
}

func validReportedCost(reported *ReportedCost) bool {
	if reported == nil {
		return false
	}
	for _, value := range []*float64{
		reported.CreditsUSD, reported.UpstreamInferenceCostUSD, reported.CacheDiscountUSD,
	} {
		if value != nil && !validReportedCostValue(value) {
			return false
		}
	}
	return true
}

func validReportedCostValue(value *float64) bool {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 {
		return false
	}
	nano := math.Round(*value * nanoUSDPerUSD)
	return !math.IsNaN(nano) && !math.IsInf(nano, 0) && nano >= 0 && nano < float64(math.MaxInt64)
}

func cloneCostFloat(value *float64) *float64 {
	if !validReportedCostValue(value) {
		return nil
	}
	copied := *value
	return &copied
}

func reservedEstimateUSD(reservedNUSD int64) *float64 {
	if reservedNUSD < 0 {
		return nil
	}
	value := float64(reservedNUSD) / float64(nanoUSDPerUSD)
	return &value
}

func costEstimateDelta(cost float64, estimated *float64) *float64 {
	if estimated == nil {
		return nil
	}
	delta := cost - *estimated
	if math.IsNaN(delta) || math.IsInf(delta, 0) {
		return nil
	}
	return &delta
}

// IsClaude47OrLater reports whether model is a Claude 4.7 or later model identifier.
func IsClaude47OrLater(model string) bool {
	trimmed := strings.TrimPrefix(model, "anthropic/")
	rest, ok := strings.CutPrefix(trimmed, "claude-")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "-")
	if len(parts) != 2 && len(parts) != claudeModelMinorPartCount || parts[0] == "" {
		return false
	}
	major, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	minor := 0
	if len(parts) == claudeModelMinorPartCount {
		minor, err = strconv.Atoi(parts[2])
		if err != nil {
			return false
		}
	}
	return major > 4 || major == 4 && minor >= 7
}

// EstimateOpenRouterCostForCapability computes the upper-bound reservation in nano-USD from a capability.
func EstimateOpenRouterCostForCapability(
	model string, capability OpenRouterCapability, tokens, maxOutput int64,
) (nanoUSD int64, priced bool) {
	if tokens < 0 || maxOutput < 0 || !validOpenRouterRate(capability.InputPerMtok) ||
		!validOpenRouterRate(capability.OutputPerMtok) {
		return 0, false
	}
	inputTokens := tokens
	if IsClaude47OrLater(model) {
		factored := math.Ceil(float64(tokens) * TokenizerSafetyFactorClaude47)
		if math.IsNaN(factored) || math.IsInf(factored, 0) || factored >= math.MaxInt64 {
			return 0, false
		}
		inputTokens = int64(factored)
	}
	cost := (float64(inputTokens)*(*capability.InputPerMtok) +
		float64(maxOutput)*(*capability.OutputPerMtok)) / float64(leaf.TokensPerMtok)
	nano := math.Ceil(cost * float64(nanoUSDPerUSD))
	if math.IsNaN(nano) || math.IsInf(nano, 0) || nano < 0 || nano >= float64(math.MaxInt64) {
		return 0, false
	}
	return int64(nano), true
}

// EstimateOpenRouterCost computes the upper-bound reservation from the static capability table.
func EstimateOpenRouterCost(model string, tokens, maxOutput int64) (int64, bool) {
	capability, ok := DefaultOpenRouterCapabilities().Lookup(model)
	if !ok {
		return 0, false
	}
	return EstimateOpenRouterCostForCapability(model, capability, tokens, maxOutput)
}

// PriceOpenRouterUsage prices token usage from the static capability table.
// The finite non-negative cost converts to an int64 nano-USD; otherwise it returns priced=false.
func PriceOpenRouterUsage(model string, usage CompatibleChatUsage) (costUSD float64, priced bool) {
	capability, ok := DefaultOpenRouterCapabilities().Lookup(model)
	if !ok || usage.PromptTokens < 0 || usage.CompletionTokens < 0 ||
		usage.PromptTokens > maxCompatibleSafeInteger || usage.CompletionTokens > maxCompatibleSafeInteger ||
		!validOpenRouterRate(capability.InputPerMtok) || !validOpenRouterRate(capability.OutputPerMtok) {
		return 0, false
	}
	cost := (float64(usage.PromptTokens)*(*capability.InputPerMtok) +
		float64(usage.CompletionTokens)*(*capability.OutputPerMtok)) / float64(leaf.TokensPerMtok)
	if !validReportedCostValue(&cost) {
		return 0, false
	}
	return cost, true
}

const nanoUSDPerUSD = 1_000_000_000

func validOpenRouterRate(rate *float64) bool {
	return rate != nil && !math.IsNaN(*rate) && !math.IsInf(*rate, 0) && *rate >= 0
}

// OpenRouterStructuredPlan carries one structured-output wire mode.
type OpenRouterStructuredPlan struct {
	Mode              string
	Reason            string
	ResponseFormat    json.RawMessage
	PromptInstruction string
}

// OpenRouterFailureClass names the breaker effect of one OpenRouter failure.
type OpenRouterFailureClass string

// OpenRouter failure classes.
const (
	OpenRouterFailureCountedFailure OpenRouterFailureClass = "counted_failure"
	OpenRouterFailureCooldown       OpenRouterFailureClass = "cooldown"
	OpenRouterFailureOpenNow        OpenRouterFailureClass = "open_now"
	OpenRouterFailureNotCounted     OpenRouterFailureClass = "not_counted"
)

// OpenRouterFailure is the typed failure mapped from one OpenRouter error response.
type OpenRouterFailure struct {
	Class          OpenRouterFailureClass
	Reason         leaf.ProviderReason
	Retryable      bool
	RetryAfter     time.Duration
	Message        string
	routingRefusal bool
}

// OpenRouterResult is one decoded OpenRouter response.
type OpenRouterResult struct {
	Model              string
	Content            string
	FinishReason       string
	NativeFinishReason string
	Usage              CompatibleChatUsage
	ReasoningContent   *string
	ReasoningDetails   []json.RawMessage
	RawToolCalls       json.RawMessage
	ToolCalls          []ProviderToolCall
}

// OpenRouterRequest holds one logical OpenRouter completion request.
type OpenRouterRequest struct {
	Model              string
	Prompt             string
	MaxTokens          int64
	Temperature        schemas.Field[float64]
	TopP               schemas.Field[float64]
	Stop               []string
	TraceID            string
	Config             schemas.AIOpenRouterConfig
	Classification     leaf.DataClassification
	Capability         *OpenRouterCapability
	ManagedHop         bool
	Tools              []Tool
	ToolChoice         string
	ForcedToolName     string
	DisableParallel    bool
	NativeConversation *NativeConversation
	PriorRound         *ProviderToolRound
	JSONSchema         json.RawMessage
	Effort             string
	Thinking           *bool
	ThinkingBudget     *int64
	structuredPlan     *OpenRouterStructuredPlan
}

// EncodeOpenRouterRequest builds the pinned OpenRouter request body and digest.
func EncodeOpenRouterRequest(in OpenRouterRequest) (CompatibleChatRequest, error) {
	if len(in.Tools) > 0 && in.Capability != nil && !in.Capability.SupportsTools() {
		return CompatibleChatRequest{}, ErrOpenRouterToolsUnsupported
	}
	routing, err := OpenRouterPrivacyPlan(in.Config, in.Classification, in.ManagedHop)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	if !leaf.ValidPlanningPrompt(in.Prompt) {
		return CompatibleChatRequest{}, ErrCompatiblePromptInvalid
	}
	if in.MaxTokens < 0 {
		return CompatibleChatRequest{}, ErrCompatibleProfileMismatch
	}
	temperature, err := openRouterTemperature(in.Temperature)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	topP, err := openRouterTopP(in.TopP)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	messages, err := openRouterMessages(in)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	responseFormat, err := openRouterResponseFormat(in, messages, in.Prompt)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	applyOpenRouterCacheControl(messages, in.Model, in.Config.CacheControl)
	tools := openRouterToolDefinitions(in.Tools)
	toolChoice, err := openRouterToolChoice(in)
	if err != nil {
		return CompatibleChatRequest{}, err
	}
	reasoning := ReasoningFor(in.Effort, in.Thinking, in.ThinkingBudget, in.Capability)
	hints := openRouterRequestHints(in, temperature, topP, len(tools) > 0)
	DropUnlistedHints(&hints, in.Capability)
	provider := openRouterProviderRouting(routing, len(tools) > 0 || len(responseFormat) > 0 || reasoning != nil)
	wire := openRouterRequestWire{
		Model: in.Model, Messages: messages, MaxTokens: in.MaxTokens, Temperature: hints.Temperature,
		TopP: hints.TopP, Stop: hints.Stop, Tools: tools, ToolChoice: toolChoice,
		ParallelToolCalls: hints.ParallelToolCalls, Reasoning: reasoning,
		ResponseFormat: responseFormat, Provider: provider,
		SessionID: SessionKey(in.TraceID, routing.Provider),
	}
	body, err := jsonv2.Marshal(wire)
	if err != nil {
		return CompatibleChatRequest{}, ErrCompatibleProfileMismatch
	}
	digest := sha256.Sum256(body)
	return CompatibleChatRequest{Body: body, SHA256: leaf.Digest(hex.EncodeToString(digest[:]))}, nil
}

// OpenRouterRetryRequest returns the next request variant after a routing refusal.
// A forced tool choice retries once with auto, then a json_schema plan retries once with json_object.
// It returns ok=false when failure is not a routing refusal or no weaker attempt remains.
func OpenRouterRetryRequest(
	in OpenRouterRequest, failure OpenRouterFailure,
) (OpenRouterRequest, bool, error) {
	if !failure.routingRefusal {
		return in, false, nil
	}
	if openRouterForcedToolChoice(in) {
		next := in
		next.ToolChoice = planningLoopToolChoiceAuto
		next.ForcedToolName = ""
		return next, true, nil
	}
	plan, hasPlan, err := openRouterRequestPlan(in)
	if err != nil {
		return in, false, err
	}
	if !hasPlan || plan.Mode != openRouterStructuredModeJSONSchema {
		return in, false, nil
	}
	fallback, err := PlanOpenRouterRouteFallback(in.JSONSchema)
	if err != nil {
		return in, false, err
	}
	next := in
	next.structuredPlan = &fallback
	return next, true, nil
}

type openRouterRequestWire struct {
	Model             string                   `json:"model"`
	Messages          []any                    `json:"messages"`
	MaxTokens         int64                    `json:"max_tokens,omitzero"`
	Temperature       *float64                 `json:"temperature,omitzero"`
	TopP              *float64                 `json:"top_p,omitzero"`
	Stop              []string                 `json:"stop,omitzero"`
	Tools             []openRouterToolWire     `json:"tools,omitzero"`
	ToolChoice        json.RawMessage          `json:"tool_choice,omitzero"`
	ParallelToolCalls *bool                    `json:"parallel_tool_calls,omitzero"`
	Reasoning         *OpenRouterReasoningBody `json:"reasoning,omitzero"`
	ResponseFormat    json.RawMessage          `json:"response_format,omitzero"`
	Provider          *openRouterProviderWire  `json:"provider,omitzero"`
	SessionID         string                   `json:"session_id,omitzero"`
}

type openRouterProviderWire struct {
	Order             []string                `json:"order,omitzero"`
	Only              []string                `json:"only,omitzero"`
	Ignore            []string                `json:"ignore,omitzero"`
	Sort              string                  `json:"sort,omitzero"`
	RequireParameters *bool                   `json:"require_parameters,omitzero"`
	AllowFallbacks    *bool                   `json:"allow_fallbacks,omitzero"`
	Quantizations     []string                `json:"quantizations,omitzero"`
	MaxPrice          *openRouterMaxPriceWire `json:"max_price,omitzero"`
	ZDR               *bool                   `json:"zdr,omitzero"`
	DataCollection    string                  `json:"data_collection,omitzero"`
}

type openRouterMaxPriceWire struct {
	Prompt     *float64 `json:"prompt,omitzero"`
	Completion *float64 `json:"completion,omitzero"`
	Request    *float64 `json:"request,omitzero"`
	Image      *float64 `json:"image,omitzero"`
}

type openRouterToolWire struct {
	Type     string                 `json:"type"`
	Function openRouterFunctionWire `json:"function"`
}

type openRouterFunctionWire struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitzero"`
	Parameters  ToolSchema `json:"parameters"`
}

type openRouterUserWire struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type openRouterAssistantWire struct {
	Role             string            `json:"role"`
	Content          *string           `json:"content"`
	ReasoningDetails []json.RawMessage `json:"reasoning_details,omitzero"`
	ToolCalls        json.RawMessage   `json:"tool_calls,omitzero"`
}

type openRouterToolMessageWire struct {
	Role       string `json:"role"`
	ToolCallID string `json:"tool_call_id"`
	Content    string `json:"content"`
}

func openRouterTemperature(value schemas.Field[float64]) (*float64, error) {
	if value.IsAbsent() {
		//nolint:nilnil // An absent temperature omits the field.
		return nil, nil
	}
	if value.IsNull() || !finiteCompatibleTemperature(value.Value) {
		return nil, ErrCompatibleProfileMismatch
	}
	out := value.Value
	return &out, nil
}

func openRouterTopP(value schemas.Field[float64]) (*float64, error) {
	if value.IsAbsent() {
		//nolint:nilnil // An absent top_p omits the field.
		return nil, nil
	}
	if value.IsNull() || !finiteCompatibleTemperature(value.Value) {
		return nil, ErrCompatibleProfileMismatch
	}
	out := value.Value
	return &out, nil
}

func openRouterMessages(in OpenRouterRequest) ([]any, error) {
	if in.NativeConversation != nil {
		return openRouterNativeMessages(in.Prompt, *in.NativeConversation)
	}
	messages := []any{&openRouterUserWire{Role: compatibleUserRole, Content: in.Prompt}}
	if in.PriorRound != nil {
		round, err := openRouterRoundMessages(*in.PriorRound)
		if err != nil {
			return nil, err
		}
		messages = append(messages, round...)
	}
	return messages, nil
}

func openRouterNativeMessages(prompt string, conversation NativeConversation) ([]any, error) {
	if !validNativeConversation(prompt, conversation) {
		return nil, ErrCompatibleRequestInvalid
	}
	messages := []any{&openRouterUserWire{Role: compatibleUserRole, Content: conversation.InitialPrompt}}
	var err error
	if len(conversation.Rounds) > 0 {
		messages, err = appendOpenRouterRounds(messages, conversation.Rounds)
	} else {
		messages, err = appendOpenRouterTurns(messages, conversation.Turns)
	}
	if err != nil {
		return nil, err
	}
	if conversation.RoundInstruction != "" {
		messages = append(messages,
			&openRouterUserWire{Role: compatibleUserRole, Content: conversation.RoundInstruction})
	}
	return messages, nil
}

func appendOpenRouterRounds(messages []any, rounds []ProviderToolRound) ([]any, error) {
	for _, round := range rounds {
		roundMessages, err := openRouterRoundMessages(round)
		if err != nil {
			return nil, err
		}
		messages = append(messages, roundMessages...)
	}
	return messages, nil
}

func appendOpenRouterTurns(messages []any, turns []ProviderTurn) ([]any, error) {
	for _, turn := range turns {
		arguments, err := json.Marshal(turn.ToolInput)
		if err != nil {
			return nil, ErrCompatibleRequestInvalid
		}
		rawCalls, err := json.Marshal([]rawOpenAIToolCall{{
			ID: turn.ToolUseID, Type: compatibleToolTypeFunction,
			Function: rawOpenAIFunction{Name: turn.ToolName, Arguments: string(arguments)},
		}})
		if err != nil {
			return nil, ErrCompatibleRequestInvalid
		}
		messages = append(messages,
			&openRouterAssistantWire{
				Role: compatibleAssistantRole, Content: cloneStringPointer(turn.AssistantContent),
				ToolCalls: rawCalls,
			},
			&openRouterToolMessageWire{
				Role: compatibleToolRoleTool, ToolCallID: turn.ToolUseID,
				Content: toolResultContentText(turn.ToolResultContent),
			},
		)
	}
	return messages, nil
}

func openRouterRoundMessages(round ProviderToolRound) ([]any, error) {
	assistant := round.Assistant
	if assistant.Provider != "" && assistant.Provider != string(leaf.ProviderOpenRouter) {
		return nil, ErrCompatibleRequestInvalid
	}
	rawCalls, err := compatibleAssistantToolCalls(assistant)
	if err != nil {
		return nil, err
	}
	messages := make([]any, 0, 1+len(round.Calls))
	messages = append(messages, &openRouterAssistantWire{
		Role: compatibleAssistantRole, Content: cloneStringPointer(assistant.AssistantContent),
		ReasoningDetails: slicesCloneRawMessages(assistant.ReasoningDetails), ToolCalls: rawCalls,
	})
	for _, call := range round.Calls {
		messages = append(messages, &openRouterToolMessageWire{
			Role: compatibleToolRoleTool, ToolCallID: call.ToolUseID,
			Content: toolResultContentText(call.ToolResultContent),
		})
	}
	return messages, nil
}

func openRouterResponseFormat(
	in OpenRouterRequest, messages []any, prompt string,
) (json.RawMessage, error) {
	plan, hasPlan, err := openRouterRequestPlan(in)
	if err != nil {
		return nil, err
	}
	if !hasPlan {
		return nil, nil
	}
	if plan.PromptInstruction != "" {
		effective, applyErr := ApplyJSONModeInstruction(prompt, plan.PromptInstruction)
		if applyErr != nil {
			return nil, applyErr
		}
		if !replaceOpenRouterPromptMessage(messages, prompt, effective) {
			return nil, ErrCompatiblePromptInvalid
		}
	}
	return plan.ResponseFormat, nil
}

func openRouterRequestPlan(
	in OpenRouterRequest,
) (OpenRouterStructuredPlan, bool, error) {
	if len(bytes.TrimSpace(in.JSONSchema)) == 0 {
		return OpenRouterStructuredPlan{}, false, nil
	}
	if in.structuredPlan != nil {
		return *in.structuredPlan, true, nil
	}
	plan, err := PlanOpenRouterOutput(in.JSONSchema)
	if err != nil {
		return OpenRouterStructuredPlan{}, false, err
	}
	return plan, true, nil
}

func openRouterForcedToolChoice(in OpenRouterRequest) bool {
	if len(in.Tools) == 0 {
		return false
	}
	if in.ForcedToolName == "" && in.ToolChoice != openRouterToolChoiceAny {
		return false
	}
	if len(in.Tools) != 1 {
		return false
	}
	if in.ForcedToolName != "" {
		return true
	}
	return in.ToolChoice == openRouterToolChoiceAny && in.Tools[0].Name != ""
}

func applyOpenRouterCacheControl(messages []any, model string, enabled bool) {
	if !enabled || len(messages) == 0 {
		return
	}
	user, ok := messages[0].(*openRouterUserWire)
	if !ok {
		return
	}
	content, ok := user.Content.(string)
	if !ok {
		return
	}
	user.Content = ApplyCacheControl(content, model, enabled)
}

func replaceOpenRouterPromptMessage(messages []any, prompt, effective string) bool {
	for _, message := range messages {
		user, ok := message.(*openRouterUserWire)
		if !ok {
			continue
		}
		content, isString := user.Content.(string)
		if isString && content == prompt {
			user.Content = effective
			return true
		}
	}
	return false
}

func openRouterToolDefinitions(tools []Tool) []openRouterToolWire {
	if len(tools) == 0 {
		return nil
	}
	out := make([]openRouterToolWire, 0, len(tools))
	for _, tool := range tools {
		description := tool.Description
		if tool.NativeDescription != nil {
			description = *tool.NativeDescription
		}
		out = append(out, openRouterToolWire{
			Type: compatibleToolTypeFunction,
			Function: openRouterFunctionWire{
				Name: tool.Name, Description: description, Parameters: tool.Parameters,
			},
		})
	}
	return out
}

type openRouterNamedToolChoice struct {
	Type     string                      `json:"type"`
	Function openRouterNamedToolFunction `json:"function"`
}

type openRouterNamedToolFunction struct {
	Name string `json:"name"`
}

func openRouterToolChoice(in OpenRouterRequest) (json.RawMessage, error) {
	if in.ToolChoice == planningLoopToolChoiceNone {
		return json.RawMessage(`"none"`), nil
	}
	if raw, ok, err := openRouterForcedToolChoiceWire(in); ok || err != nil {
		return raw, err
	}
	switch in.ToolChoice {
	case "":
		return nil, nil
	case planningLoopToolChoiceAuto, openRouterToolChoiceAny:
		return json.RawMessage(`"auto"`), nil
	default:
		return nil, ErrCompatibleRequestInvalid
	}
}

func openRouterForcedToolChoiceWire(
	in OpenRouterRequest,
) (raw json.RawMessage, ok bool, err error) {
	if in.ForcedToolName == "" && in.ToolChoice != openRouterToolChoiceAny {
		return nil, false, nil
	}
	if len(in.Tools) == 0 {
		if in.ToolChoice == openRouterToolChoiceAny {
			return json.RawMessage(`"auto"`), true, nil
		}
		return nil, false, nil
	}
	name := in.ForcedToolName
	if name == "" && len(in.Tools) == 1 {
		name = in.Tools[0].Name
	}
	if len(in.Tools) == 1 && name != "" {
		encoded, marshalErr := json.Marshal(openRouterNamedToolChoice{
			Type: "function", Function: openRouterNamedToolFunction{Name: name},
		})
		if marshalErr != nil {
			return nil, true, ErrCompatibleRequestInvalid
		}
		return encoded, true, nil
	}
	return json.RawMessage(`"auto"`), true, nil
}

func openRouterRequestHints(
	in OpenRouterRequest, temperature, topP *float64, hasTools bool,
) OpenRouterHints {
	hints := OpenRouterHints{Temperature: temperature, TopP: topP, Stop: in.Stop}
	if hasTools && in.DisableParallel && in.ToolChoice != planningLoopToolChoiceNone {
		parallel := false
		hints.ParallelToolCalls = &parallel
	}
	return hints
}

func openRouterProviderRouting(
	routing schemas.OpenRouterRoutingConfig, routed bool,
) *openRouterProviderWire {
	provider := routing.Provider
	if provider != nil || routed {
		provider = RequireParameters(provider, routed)
	}
	if provider == nil && routing.ZDR.IsAbsent() && routing.DataCollection.IsAbsent() {
		return nil
	}
	wire := &openRouterProviderWire{
		ZDR:            openRouterFieldPointer(routing.ZDR),
		DataCollection: openRouterFieldString(routing.DataCollection),
	}
	if provider == nil {
		return wire
	}
	wire.Order = provider.Order
	wire.Only = provider.Only
	wire.Ignore = provider.Ignore
	wire.Sort = openRouterFieldString(provider.Sort)
	wire.RequireParameters = openRouterFieldPointer(provider.RequireParameters)
	wire.AllowFallbacks = openRouterFieldPointer(provider.AllowFallbacks)
	wire.Quantizations = provider.Quantizations
	if provider.MaxPrice != nil {
		wire.MaxPrice = &openRouterMaxPriceWire{
			Prompt:     openRouterFieldPointer(provider.MaxPrice.Prompt),
			Completion: openRouterFieldPointer(provider.MaxPrice.Completion),
			Request:    openRouterFieldPointer(provider.MaxPrice.Request),
			Image:      openRouterFieldPointer(provider.MaxPrice.Image),
		}
	}
	return wire
}

func openRouterFieldPointer[T any](field schemas.Field[T]) *T {
	if !field.IsSet() {
		return nil
	}
	value := field.Value
	return &value
}

func openRouterFieldString(field schemas.Field[string]) string {
	if !field.IsSet() {
		return ""
	}
	return field.Value
}

// DecodeOpenRouterResponse decodes and screens one bounded OpenRouter response.
func DecodeOpenRouterResponse(
	raw []byte, maxBytes int, configuredModel string,
) (OpenRouterResult, *ReportedCost, error) {
	if len(raw) > maxBytes {
		return OpenRouterResult{}, nil, ErrCompatibleResponseTooLarge
	}
	if !utf8.Valid(raw) {
		return OpenRouterResult{}, nil, ErrCompatibleResponseInvalid
	}
	var wire openRouterResponseWire
	if err := jsonv2.Unmarshal(raw, &wire); err != nil {
		return OpenRouterResult{}, nil, ErrCompatibleResponseInvalid
	}
	if openRouterRawPresent(wire.Error) {
		return OpenRouterResult{}, nil, ErrCompatibleResponseInvalid
	}
	if len(wire.Choices) != 1 {
		return OpenRouterResult{}, nil, ErrCompatibleResponseInvalid
	}
	result, err := decodeOpenRouterChoice(wire, configuredModel)
	if err != nil {
		return OpenRouterResult{}, nil, err
	}
	usage, reported, err := decodeOpenRouterUsage(wire.Usage)
	if err != nil {
		return OpenRouterResult{}, nil, err
	}
	result.Usage = usage
	return result, reported, nil
}

type openRouterResponseWire struct {
	Model   json.RawMessage        `json:"model"`
	Error   json.RawMessage        `json:"error"`
	Choices []openRouterChoiceWire `json:"choices"`
	Usage   json.RawMessage        `json:"usage"`
}

type openRouterChoiceWire struct {
	Message            openRouterMessageWire `json:"message"`
	FinishReason       json.RawMessage       `json:"finish_reason"`
	NativeFinishReason json.RawMessage       `json:"native_finish_reason"`
}

type openRouterMessageWire struct {
	Role             json.RawMessage `json:"role"`
	Content          json.RawMessage `json:"content"`
	Refusal          json.RawMessage `json:"refusal"`
	ReasoningContent json.RawMessage `json:"reasoning_content"`
	ReasoningDetails json.RawMessage `json:"reasoning_details"`
	ToolCalls        json.RawMessage `json:"tool_calls"`
}

func decodeOpenRouterChoice(
	wire openRouterResponseWire, configuredModel string,
) (OpenRouterResult, error) {
	model, err := decodeOpenRouterModel(wire.Model, configuredModel)
	if err != nil {
		return OpenRouterResult{}, err
	}
	choice := wire.Choices[0]
	finish, native, ok := parseOpenRouterFinishReasons(choice)
	if !ok {
		return OpenRouterResult{}, ErrCompatibleResponseInvalid
	}
	decoded, err := decodeOpenRouterMessage(choice.Message)
	if err != nil {
		return OpenRouterResult{}, err
	}
	if finish == OpenRouterFinishReasonLength && strings.TrimSpace(decoded.Content) == "" &&
		len(decoded.ToolCalls) == 0 {
		return OpenRouterResult{}, ErrCompatibleResponseInvalid
	}
	return OpenRouterResult{
		Model: model, Content: decoded.Content, FinishReason: finish, NativeFinishReason: native,
		ReasoningContent: decoded.Reasoning, ReasoningDetails: decoded.Details,
		RawToolCalls: decoded.RawCalls, ToolCalls: decoded.ToolCalls,
	}, nil
}

func parseOpenRouterFinishReasons(choice openRouterChoiceWire) (finish, native string, ok bool) {
	var parsed bool
	finish, parsed = parseOpenRouterNullableString(choice.FinishReason)
	if !parsed || finish == "error" || openRouterHasStrictControl(finish) {
		return "", "", false
	}
	native, parsed = parseOpenRouterNullableString(choice.NativeFinishReason)
	if !parsed || openRouterHasStrictControl(native) {
		return "", "", false
	}
	if native == OpenRouterNativeFinishRefusal {
		finish = OpenRouterNativeFinishRefusal
	}
	return finish, native, true
}

type openRouterDecodedMessage struct {
	Content   string
	Reasoning *string
	Details   []json.RawMessage
	ToolCalls []ProviderToolCall
	RawCalls  json.RawMessage
}

func decodeOpenRouterMessage(message openRouterMessageWire) (openRouterDecodedMessage, error) {
	content, ok := parseOpenRouterNullableString(message.Content)
	if !ok || openRouterHasForbiddenControl(content) {
		return openRouterDecodedMessage{}, ErrCompatibleResponseInvalid
	}
	reasoning, ok := parseOpenRouterOptionalString(message.ReasoningContent)
	if !ok || (reasoning != nil && openRouterHasForbiddenControl(*reasoning)) {
		return openRouterDecodedMessage{}, ErrCompatibleResponseInvalid
	}
	details, err := parseCompatibleReasoningDetails(message.ReasoningDetails)
	if err != nil {
		return openRouterDecodedMessage{}, err
	}
	toolCalls, rawCalls, err := parseCompatibleToolCalls(message.ToolCalls)
	if err != nil {
		return openRouterDecodedMessage{}, err
	}
	return openRouterDecodedMessage{
		Content: content, Reasoning: reasoning, Details: details, ToolCalls: toolCalls, RawCalls: rawCalls,
	}, nil
}

func decodeOpenRouterModel(raw json.RawMessage, configuredModel string) (string, error) {
	value, ok := parseOpenRouterOptionalString(raw)
	if !ok {
		return "", ErrCompatibleResponseInvalid
	}
	cleaned := ""
	if value != nil {
		cleaned = CleanOpenRouterUpstreamText(*value, OpenRouterModelIDMaxChars)
	}
	if cleaned == "" {
		return configuredModel, nil
	}
	if configuredModel != "" && cleaned != configuredModel {
		return "", ErrCompatibleResponseInvalid
	}
	return cleaned, nil
}

func openRouterHasForbiddenControl(text string) bool {
	for _, r := range text {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if openRouterRuneIsForbiddenControl(r) {
			return true
		}
	}
	return false
}

func openRouterHasStrictControl(text string) bool {
	for _, r := range text {
		if openRouterRuneIsForbiddenControl(r) {
			return true
		}
	}
	return false
}

func openRouterRuneIsForbiddenControl(r rune) bool {
	return unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r)
}

func openRouterJSONHasForbiddenControl(raw []byte) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return false
		}
		if err != nil {
			return true
		}
		if text, ok := token.(string); ok && openRouterHasForbiddenControl(text) {
			return true
		}
	}
}

func openRouterRawPresent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && string(trimmed) != openRouterJSONNull
}

func parseOpenRouterNullableString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return "", true
	}
	var value string
	if json.Unmarshal(trimmed, &value) != nil {
		return "", false
	}
	return value, true
}

func parseOpenRouterOptionalString(raw json.RawMessage) (*string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return nil, true
	}
	var value string
	if json.Unmarshal(trimmed, &value) != nil {
		return nil, false
	}
	return &value, true
}

// --- Usage and reported cost decoding ---

type openRouterUsageWire struct {
	PromptTokens      json.RawMessage `json:"prompt_tokens"`
	CompletionTokens  json.RawMessage `json:"completion_tokens"`
	TotalTokens       json.RawMessage `json:"total_tokens"`
	Cost              json.RawMessage `json:"cost"`
	IsBYOK            json.RawMessage `json:"is_byok"`
	PromptDetails     json.RawMessage `json:"prompt_tokens_details"`
	CompletionDetails json.RawMessage `json:"completion_tokens_details"`
	CostDetails       json.RawMessage `json:"cost_details"`
	CacheDiscount     json.RawMessage `json:"cache_discount"`
}

func decodeOpenRouterUsage(raw json.RawMessage) (CompatibleChatUsage, *ReportedCost, error) {
	if !openRouterRawPresent(raw) {
		return CompatibleChatUsage{}, nil, nil
	}
	var wire openRouterUsageWire
	if json.Unmarshal(raw, &wire) != nil {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	usage, cost, err := parseOpenRouterUsageWire(wire)
	if err != nil {
		return CompatibleChatUsage{}, nil, err
	}
	return usage, cost, nil
}

func parseOpenRouterUsageWire(wire openRouterUsageWire) (CompatibleChatUsage, *ReportedCost, error) {
	prompt, ok := parseOpenRouterTokenCount(wire.PromptTokens, true)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	completion, ok := parseOpenRouterTokenCount(wire.CompletionTokens, true)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	total, ok := parseOpenRouterTotalTokens(wire.TotalTokens, prompt, completion)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	cacheRead, cacheWrite, ok := parseOpenRouterPromptDetails(wire.PromptDetails, prompt)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	reasoning, ok := parseOpenRouterCompletionDetails(wire.CompletionDetails, completion)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	cost, ok := parseOpenRouterCostFields(wire)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	usage := CompatibleChatUsage{
		PromptTokens: prompt, CompletionTokens: completion, TotalTokens: total,
		CacheReadTokens: cacheRead, CacheCreationTokens: cacheWrite, ReasoningTokens: reasoning,
	}
	cost.CacheWriteTokens = cacheWrite
	cost.ReasoningTokens = reasoning
	return usage, cost, nil
}

func parseOpenRouterTokenCount(raw json.RawMessage, required bool) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return 0, !required
	}
	value, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || value < 0 || value > maxCompatibleSafeInteger {
		return 0, false
	}
	return value, true
}

func parseOpenRouterTotalTokens(raw json.RawMessage, prompt, completion int64) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		total := prompt + completion
		return total, total <= maxCompatibleSafeInteger
	}
	total, ok := parseOpenRouterTokenCount(raw, true)
	if !ok || total != prompt+completion {
		return 0, false
	}
	return total, true
}

func parseOpenRouterDetailsMap(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return nil, true
	}
	var details map[string]json.RawMessage
	if json.Unmarshal(trimmed, &details) != nil {
		return nil, false
	}
	return details, true
}

func parseOpenRouterTokenDetail(details map[string]json.RawMessage, key string, parent int64) (*int64, bool) {
	raw, ok := details[key]
	if !ok {
		return nil, true
	}
	value, parsed := parseOpenRouterTokenCount(raw, false)
	if !parsed || value > parent {
		return nil, false
	}
	if !openRouterRawPresent(raw) {
		return nil, true
	}
	return &value, true
}

func parseOpenRouterPromptDetails(
	raw json.RawMessage, prompt int64,
) (cacheRead, cacheWrite *int64, ok bool) {
	details, ok := parseOpenRouterDetailsMap(raw)
	if !ok {
		return nil, nil, false
	}
	if details == nil {
		return nil, nil, true
	}
	read, ok := parseOpenRouterTokenDetail(details, "cached_tokens", prompt)
	if !ok {
		return nil, nil, false
	}
	write, ok := parseOpenRouterTokenDetail(details, "cache_write_tokens", prompt)
	if !ok || (read != nil && write != nil && *read+*write > prompt) {
		return nil, nil, false
	}
	return read, write, true
}

func parseOpenRouterCompletionDetails(raw json.RawMessage, completion int64) (*int64, bool) {
	details, ok := parseOpenRouterDetailsMap(raw)
	if !ok {
		return nil, false
	}
	if details == nil {
		return nil, true
	}
	return parseOpenRouterTokenDetail(details, compatibleReasoningCount, completion)
}

func parseOpenRouterCostFields(wire openRouterUsageWire) (*ReportedCost, bool) {
	cost := &ReportedCost{}
	var ok bool
	if cost.CreditsUSD, ok = parseOpenRouterOptionalFloat(wire.Cost); !ok {
		return nil, false
	}
	if cost.IsBYOK, ok = parseOpenRouterOptionalBool(wire.IsBYOK); !ok {
		return nil, false
	}
	if cost.CacheDiscountUSD, ok = parseOpenRouterOptionalFloat(wire.CacheDiscount); !ok {
		return nil, false
	}
	if cost.UpstreamInferenceCostUSD, ok = parseOpenRouterUpstreamCost(wire.CostDetails); !ok {
		return nil, false
	}
	return cost, true
}

func parseOpenRouterOptionalFloat(raw json.RawMessage) (*float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return nil, true
	}
	var value float64
	if json.Unmarshal(trimmed, &value) != nil || !validReportedCostValue(&value) {
		return nil, false
	}
	return &value, true
}

func parseOpenRouterOptionalBool(raw json.RawMessage) (value, ok bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return false, true
	}
	var parsed bool
	if json.Unmarshal(trimmed, &parsed) != nil {
		return false, false
	}
	return parsed, true
}

func parseOpenRouterUpstreamCost(raw json.RawMessage) (*float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return nil, true
	}
	var details map[string]json.RawMessage
	if json.Unmarshal(trimmed, &details) != nil {
		return nil, false
	}
	var upstream *float64
	for key, rawValue := range details {
		value, ok := parseOpenRouterOptionalFloat(rawValue)
		if !ok {
			return nil, false
		}
		if key == "upstream_inference_cost" {
			upstream = value
		}
	}
	return upstream, true
}

// --- Error decoding ---

type openRouterErrorEnvelopeWire struct {
	Error *struct {
		Code     json.RawMessage            `json:"code"`
		Message  json.RawMessage            `json:"message"`
		Metadata map[string]json.RawMessage `json:"metadata"`
	} `json:"error"`
}

type openRouterErrorDetail struct {
	message            string
	errorType          string
	providerName       string
	providerCode       string
	routingStep        string
	limitSource        string
	hasGuardrailMarker bool
	hasRoutingMarker   bool
}

// DecodeOpenRouterError maps one OpenRouter error response to the typed failure taxonomy.
func DecodeOpenRouterError(status int, retryAfter time.Duration, raw []byte) OpenRouterFailure {
	detail := parseOpenRouterErrorDetail(raw)
	message := describeOpenRouterError(status, detail)
	wait := normalizeOpenRouterRetryAfter(retryAfter)
	class, reason, retryable := classifyOpenRouterError(status, detail)
	if status == openRouterHTTPTooManyRequests {
		if wait <= 0 {
			wait = CircuitDefaultPlain429Cooldown
		}
	} else {
		wait = 0
	}
	return OpenRouterFailure{
		Class: class, Reason: reason, Retryable: retryable, RetryAfter: wait, Message: message,
		routingRefusal: status == openRouterHTTPNotFound && openRouterIsRoutingRefusal(detail),
	}
}

func normalizeOpenRouterRetryAfter(retryAfter time.Duration) time.Duration {
	maxWait := time.Duration(OpenRouterRetryAfterMaxMs) * time.Millisecond
	if retryAfter <= 0 {
		return 0
	}
	if retryAfter > maxWait {
		return maxWait
	}
	return retryAfter
}

func classifyOpenRouterError(
	status int, detail *openRouterErrorDetail,
) (OpenRouterFailureClass, leaf.ProviderReason, bool) {
	switch status {
	case openRouterHTTPBadRequest:
		return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false
	case openRouterHTTPUnauthorized:
		return OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, false
	case openRouterHTTPPaymentRequired:
		return OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, false
	case openRouterHTTPForbidden:
		return classifyOpenRouterForbidden(detail)
	case openRouterHTTPNotFound:
		return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false
	case openRouterHTTPRequestTimeout:
		return OpenRouterFailureCountedFailure, leaf.ProviderErrorReason, true
	case openRouterHTTPPayloadTooLarge:
		return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false
	case openRouterHTTPTooManyRequests:
		return OpenRouterFailureCooldown, leaf.ProviderErrorReason, true
	case openRouterHTTPServiceUnavailable:
		if detail != nil && openRouterIsRoutingRefusal(detail) {
			return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, true
		}
		return OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, false
	default:
		if status >= openRouterHTTPMinServerError && status <= openRouterHTTPMaxServerError {
			return OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, false
		}
		return OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false
	}
}

func classifyOpenRouterForbidden(
	detail *openRouterErrorDetail,
) (OpenRouterFailureClass, leaf.ProviderReason, bool) {
	if detail != nil && detail.hasGuardrailMarker {
		return OpenRouterFailureNotCounted, leaf.ProviderModerationBlocked, false
	}
	if detail != nil && detail.limitSource != "" {
		return OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, false
	}
	return OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, false
}

func openRouterIsRoutingRefusal(detail *openRouterErrorDetail) bool {
	if detail == nil {
		return false
	}
	if detail.hasRoutingMarker {
		return true
	}
	return strings.Contains(strings.ToLower(detail.message), "no endpoints found")
}

func parseOpenRouterErrorDetail(raw []byte) *openRouterErrorDetail {
	var wire openRouterErrorEnvelopeWire
	if json.Unmarshal(raw, &wire) != nil || wire.Error == nil {
		return nil
	}
	message, _ := parseOpenRouterOptionalString(wire.Error.Message)
	detail := &openRouterErrorDetail{message: cleanOpenRouterErrorField(derefString(message))}
	meta := wire.Error.Metadata
	if meta == nil {
		return detail
	}
	detail.errorType = cleanOpenRouterErrorField(stringFieldRaw(meta["error_type"]))
	detail.providerName = cleanOpenRouterErrorField(stringFieldRaw(meta["provider_name"]))
	detail.providerCode = cleanOpenRouterErrorField(scalarFieldRaw(meta["provider_code"]))
	detail.routingStep = cleanOpenRouterErrorField(stringFieldRaw(meta["failed_routing_step"]))
	detail.limitSource = cleanOpenRouterErrorField(stringFieldRaw(meta["limit_source"]))
	detail.hasGuardrailMarker = anyOpenRouterMarkerPresent(meta, "reasons", "flagged_input", "patterns")
	detail.hasRoutingMarker = anyOpenRouterMarkerPresent(meta, "failed_routing_step", "routing_funnel")
	return detail
}

func stringFieldRaw(raw json.RawMessage) string {
	value, ok := parseOpenRouterOptionalString(raw)
	if !ok || value == nil {
		return ""
	}
	return *value
}

func scalarFieldRaw(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 || !openRouterRawPresent(raw) {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}

func anyOpenRouterMarkerPresent(meta map[string]json.RawMessage, keys ...string) bool {
	for _, key := range keys {
		raw, ok := meta[key]
		if ok && openRouterRawPresent(raw) {
			return true
		}
	}
	return false
}

func cleanOpenRouterErrorField(raw string) string {
	if raw == "" {
		return ""
	}
	return CleanOpenRouterUpstreamText(raw, OpenRouterErrorFieldMaxChars)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func describeOpenRouterError(status int, detail *openRouterErrorDetail) string {
	head := openRouterErrorHead(status, detail)
	if detail == nil {
		return head
	}
	origin := openRouterErrorOrigin(detail)
	if origin != "" {
		return head + " (" + origin + ")"
	}
	return head
}

func openRouterErrorHead(status int, detail *openRouterErrorDetail) string {
	head := "HTTP " + strconv.Itoa(status)
	if detail == nil {
		return head
	}
	if detail.errorType != "" {
		head += " " + detail.errorType
		if detail.message != "" {
			head += ": " + detail.message
		}
		return head
	}
	if detail.message != "" {
		head += " " + detail.message
	}
	return head
}

func openRouterErrorOrigin(detail *openRouterErrorDetail) string {
	var parts []string
	if detail.providerName != "" {
		parts = append(parts, "provider="+detail.providerName)
	}
	if detail.providerCode != "" {
		parts = append(parts, "provider_code="+detail.providerCode)
	}
	if detail.routingStep != "" {
		parts = append(parts, "routing_step="+detail.routingStep)
	}
	return strings.Join(parts, ", ")
}

// --- Structured output helpers ---

func isOpenRouterSupportedSchemaKeyword(key string) bool {
	switch key {
	case openRouterKeywordType, openRouterKeywordProperties, openRouterKeywordRequired,
		openRouterKeywordAdditionalProperties, openRouterKeywordItems, openRouterKeywordEnum,
		openRouterKeywordConst, openRouterKeywordAnyOf, openRouterKeywordDefs, openRouterKeywordRef,
		openRouterKeywordTitle, openRouterKeywordDescription, openRouterKeywordMinimum,
		openRouterKeywordMaximum, openRouterKeywordExclusiveMinimum, openRouterKeywordExclusiveMaximum,
		openRouterKeywordMultipleOf, openRouterKeywordMinLength, openRouterKeywordMaxLength,
		openRouterKeywordMinItems, openRouterKeywordMaxItems:
		return true
	default:
		return false
	}
}

// PlanOpenRouterOutput plans the strongest structured-output mode for a schema.
func PlanOpenRouterOutput(schema json.RawMessage) (OpenRouterStructuredPlan, error) {
	value, err := parseOpenRouterSchema(schema)
	if err != nil {
		return OpenRouterStructuredPlan{}, err
	}
	if isOpenRouterStrictRepresentable(value) {
		strict := toOpenRouterStrictSchema(value, value)
		if strictObject, ok := strict.(map[string]any); ok {
			if defs, hasDefs := value[openRouterKeywordDefs].(map[string]any); hasDefs {
				strictDefs := make(map[string]any, len(defs))
				for name, definition := range defs {
					strictDefs[name] = toOpenRouterStrictSchema(definition, value)
				}
				strictObject[openRouterKeywordDefs] = strictDefs
			}
		}
		format, err := json.Marshal(map[string]any{
			openRouterKeywordType: openRouterStructuredModeJSONSchema,
			"json_schema": map[string]any{
				openRouterKeywordName: openRouterStructuredSchemaName, "strict": true, "schema": strict,
			},
		})
		if err != nil {
			return OpenRouterStructuredPlan{}, ErrCompatibleResponseInvalid
		}
		return OpenRouterStructuredPlan{Mode: openRouterStructuredModeJSONSchema, ResponseFormat: format}, nil
	}
	return planOpenRouterJSONObject(schema, openRouterStructuredReasonNotStrict)
}

// PlanOpenRouterRouteFallback plans the single json_object retry after a json_schema refusal.
func PlanOpenRouterRouteFallback(schema json.RawMessage) (OpenRouterStructuredPlan, error) {
	if _, err := parseOpenRouterSchema(schema); err != nil {
		return OpenRouterStructuredPlan{}, err
	}
	return planOpenRouterJSONObject(schema, openRouterStructuredReasonRouteRefused)
}

func planOpenRouterJSONObject(schema json.RawMessage, reason string) (OpenRouterStructuredPlan, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, schema); err != nil {
		return OpenRouterStructuredPlan{}, ErrCompatibleResponseInvalid
	}
	instruction := openRouterJSONModeInstruction + "\n" + openRouterJSONSchemaInstructionPrefix + compact.String()
	return OpenRouterStructuredPlan{
		Mode: openRouterStructuredModeJSONObject, Reason: reason,
		ResponseFormat:    json.RawMessage(`{"type":"json_object"}`),
		PromptInstruction: instruction,
	}, nil
}

// ApplyJSONModeInstruction appends the json_object instruction to the prompt.
func ApplyJSONModeInstruction(prompt, instruction string) (string, error) {
	if !leaf.ValidPlanningPrompt(prompt) || instruction == "" || !utf8.ValidString(instruction) {
		return "", ErrCompatiblePromptInvalid
	}
	return prompt + openRouterJSONInstructionSeparator + instruction, nil
}

// CompleteOpenRouterStructuredOutput validates and normalizes a structured reply.
func CompleteOpenRouterStructuredOutput(
	result OpenRouterResult, schema json.RawMessage, _ OpenRouterStructuredPlan,
) (OpenRouterResult, error) {
	if len(result.ToolCalls) > 0 {
		return result, nil
	}
	root, err := parseOpenRouterSchema(schema)
	if err != nil {
		return OpenRouterResult{}, err
	}
	decoded, ok := decodeOpenRouterStructuredContent(result.Content)
	if !ok {
		return OpenRouterResult{}, ErrCompatibleResponseInvalid
	}
	normalized := stripOpenRouterIntroducedNulls(decoded, root)
	if !validateOpenRouterSchemaValue(normalized, root, root) {
		return OpenRouterResult{}, ErrCompatibleResponseInvalid
	}
	content, err := encodeOpenRouterStructuredContent(result.Content, decoded, normalized)
	if err != nil {
		return OpenRouterResult{}, err
	}
	result.Content = content
	return result, nil
}

func encodeOpenRouterStructuredContent(original string, decoded, normalized any) (string, error) {
	if reflect.DeepEqual(decoded, normalized) {
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(original)); err != nil {
			return "", ErrCompatibleResponseInvalid
		}
		return compact.String(), nil
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return "", ErrCompatibleResponseInvalid
	}
	return string(encoded), nil
}

func decodeOpenRouterStructuredContent(content string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil, false
	}
	var extra any
	if decoder.Decode(&extra) == nil {
		return nil, false
	}
	return value, true
}

func parseOpenRouterSchema(schema json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(schema)) == 0 || len(schema) > openRouterStructuredSchemaMaxBytes {
		return nil, ErrCompatibleResponseInvalid
	}
	var value any
	if json.Unmarshal(schema, &value) != nil {
		return nil, ErrCompatibleResponseInvalid
	}
	root, ok := value.(map[string]any)
	if !ok {
		return nil, ErrCompatibleResponseInvalid
	}
	defs, _ := openRouterSchemaDefs(root)
	if err := assertOpenRouterSchemaNode(root, defs, map[string]bool{}, 0); err != nil {
		return nil, err
	}
	for name, definition := range defs {
		if err := assertOpenRouterSchemaNode(definition, defs, map[string]bool{name: true}, 1); err != nil {
			return nil, err
		}
	}
	return root, nil
}

func openRouterSchemaDefs(schema map[string]any) (map[string]any, bool) {
	defs, ok := schema[openRouterKeywordDefs].(map[string]any)
	return defs, ok
}

func assertOpenRouterSchemaNode(
	node any, defs map[string]any, visiting map[string]bool, depth int,
) error {
	if depth > openRouterStructuredSchemaMaxNesting {
		return ErrCompatibleResponseInvalid
	}
	object, ok := node.(map[string]any)
	if !ok {
		return ErrCompatibleResponseInvalid
	}
	for key := range object {
		if !isOpenRouterSupportedSchemaKeyword(key) {
			return ErrCompatibleResponseInvalid
		}
	}
	if ref, ok := object[openRouterKeywordRef]; ok {
		refText, isString := ref.(string)
		if !isString {
			return ErrCompatibleResponseInvalid
		}
		return assertOpenRouterSchemaRef(refText, defs, visiting, depth)
	}
	if err := assertOpenRouterSchemaRequiredAndDefs(object); err != nil {
		return err
	}
	if err := assertOpenRouterSchemaProperties(object, defs, visiting, depth); err != nil {
		return err
	}
	if err := assertOpenRouterSchemaChildren(object, defs, visiting, depth); err != nil {
		return err
	}
	return assertOpenRouterSchemaAnyOf(object, defs, visiting, depth)
}

func assertOpenRouterSchemaRequiredAndDefs(object map[string]any) error {
	if required, exists := object[openRouterKeywordRequired]; exists {
		if _, isArray := required.([]any); !isArray {
			return ErrCompatibleResponseInvalid
		}
	}
	if defs, exists := object[openRouterKeywordDefs]; exists {
		if _, isObject := defs.(map[string]any); !isObject {
			return ErrCompatibleResponseInvalid
		}
	}
	return nil
}

func assertOpenRouterSchemaProperties(
	object, defs map[string]any, visiting map[string]bool, depth int,
) error {
	properties, ok := object[openRouterKeywordProperties]
	if !ok {
		return nil
	}
	props, isObject := properties.(map[string]any)
	if !isObject {
		return ErrCompatibleResponseInvalid
	}
	for _, prop := range props {
		if err := assertOpenRouterSchemaNode(prop, defs, visiting, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func assertOpenRouterSchemaChildren(
	object, defs map[string]any, visiting map[string]bool, depth int,
) error {
	for _, key := range []string{openRouterKeywordAdditionalProperties, openRouterKeywordItems} {
		child, ok := object[key]
		if !ok {
			continue
		}
		if _, isBool := child.(bool); key == openRouterKeywordAdditionalProperties && isBool {
			continue
		}
		if err := assertOpenRouterSchemaNode(child, defs, visiting, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func assertOpenRouterSchemaAnyOf(
	object, defs map[string]any, visiting map[string]bool, depth int,
) error {
	anyOf, ok := object[openRouterKeywordAnyOf]
	if !ok {
		return nil
	}
	branches, isArray := anyOf.([]any)
	if !isArray {
		return ErrCompatibleResponseInvalid
	}
	for _, branch := range branches {
		if err := assertOpenRouterSchemaNode(branch, defs, visiting, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func assertOpenRouterSchemaRef(
	ref string, defs map[string]any, visiting map[string]bool, depth int,
) error {
	name, ok := openRouterLocalRefName(ref)
	if !ok || visiting[name] {
		return ErrCompatibleResponseInvalid
	}
	target, ok := defs[name]
	if !ok {
		return ErrCompatibleResponseInvalid
	}
	visiting[name] = true
	err := assertOpenRouterSchemaNode(target, defs, visiting, depth+1)
	delete(visiting, name)
	return err
}

func openRouterLocalRefName(ref string) (string, bool) {
	name, ok := strings.CutPrefix(ref, "#/$defs/")
	if !ok || name == "" || strings.Contains(name, "/") {
		return "", false
	}
	return name, true
}

type openRouterStrictChecker struct {
	defs map[string]any
	seen map[string]bool
}

func isOpenRouterStrictRepresentable(schema map[string]any) bool {
	defs, _ := openRouterSchemaDefs(schema)
	checker := openRouterStrictChecker{defs: defs, seen: make(map[string]bool, len(defs))}
	if !checker.checkNode(schema) {
		return false
	}
	for name := range defs {
		if !checker.checkDefinition(name) {
			return false
		}
	}
	return true
}

func (c *openRouterStrictChecker) checkDefinition(name string) bool {
	if c.seen[name] {
		return true
	}
	definition, exists := c.defs[name]
	if !exists {
		return false
	}
	c.seen[name] = true
	return c.checkNode(definition)
}

func (c *openRouterStrictChecker) checkNode(node any) bool {
	object, ok := node.(map[string]any)
	if !ok {
		return true
	}
	if ref, ok := object[openRouterKeywordRef].(string); ok {
		name, local := openRouterLocalRefName(ref)
		return local && c.checkDefinition(name)
	}
	if _, isObject := object[openRouterKeywordAdditionalProperties].(map[string]any); isObject {
		return false
	}
	return c.checkProperties(object) && c.checkItems(object) && c.checkAnyOf(object)
}

func (c *openRouterStrictChecker) checkProperties(object map[string]any) bool {
	properties, ok := object[openRouterKeywordProperties].(map[string]any)
	if !ok {
		return true
	}
	for _, prop := range properties {
		if !c.checkNode(prop) {
			return false
		}
	}
	return true
}

func (c *openRouterStrictChecker) checkItems(object map[string]any) bool {
	items, ok := object[openRouterKeywordItems]
	return !ok || c.checkNode(items)
}

func (c *openRouterStrictChecker) checkAnyOf(object map[string]any) bool {
	branches, ok := object[openRouterKeywordAnyOf].([]any)
	if !ok {
		return true
	}
	for _, branch := range branches {
		if !c.checkNode(branch) {
			return false
		}
	}
	return true
}

func toOpenRouterStrictSchema(node any, root map[string]any) any {
	object, ok := node.(map[string]any)
	if !ok {
		return node
	}
	out := make(map[string]any, len(object))
	maps.Copy(out, object)
	if properties, ok := object[openRouterKeywordProperties].(map[string]any); ok {
		strictProps, requiredList := strictOpenRouterProperties(object, properties, root)
		out[openRouterKeywordProperties] = strictProps
		out[openRouterKeywordRequired] = requiredList
	}
	typeName, _ := object[openRouterKeywordType].(string)
	if _, isBool := object[openRouterKeywordAdditionalProperties].(bool); isBool || typeName == "object" {
		out[openRouterKeywordAdditionalProperties] = false
	}
	if items, ok := object[openRouterKeywordItems]; ok {
		out[openRouterKeywordItems] = toOpenRouterStrictSchema(items, root)
	}
	if branches, ok := object[openRouterKeywordAnyOf].([]any); ok {
		strictBranches := make([]any, 0, len(branches))
		for _, branch := range branches {
			strictBranches = append(strictBranches, toOpenRouterStrictSchema(branch, root))
		}
		out[openRouterKeywordAnyOf] = strictBranches
	}
	return out
}

func strictOpenRouterProperties(
	object, properties, root map[string]any,
) (strictProps map[string]any, requiredList []string) {
	required := openRouterSchemaRequiredSet(object[openRouterKeywordRequired])
	strictProps = make(map[string]any, len(properties))
	for key, prop := range properties {
		strictProp := toOpenRouterStrictSchema(prop, root)
		if required[key] || validateOpenRouterSchemaValue(nil, prop, root) {
			strictProps[key] = strictProp
		} else {
			strictProps[key] = map[string]any{
				openRouterKeywordAnyOf: []any{strictProp, map[string]any{openRouterKeywordType: openRouterJSONNull}},
			}
		}
	}
	requiredList = make([]string, 0, len(properties))
	for key := range properties {
		requiredList = append(requiredList, key)
	}
	sliceSort(requiredList)
	return strictProps, requiredList
}

func openRouterSchemaRequiredSet(raw any) map[string]bool {
	set := map[string]bool{}
	if items, ok := raw.([]any); ok {
		for _, item := range items {
			if name, ok := item.(string); ok {
				set[name] = true
			}
		}
	}
	return set
}

type openRouterNullStripper struct {
	root map[string]any
	defs map[string]any
}

func stripOpenRouterIntroducedNulls(data any, originalSchema map[string]any) any {
	defs, _ := openRouterSchemaDefs(originalSchema)
	stripper := openRouterNullStripper{root: originalSchema, defs: defs}
	return stripper.strip(data, originalSchema)
}

func (s openRouterNullStripper) strip(value, node any) any {
	object, ok := node.(map[string]any)
	if !ok {
		return value
	}
	if ref, ok := object[openRouterKeywordRef].(string); ok {
		return s.stripRef(value, ref)
	}
	if branches, ok := object[openRouterKeywordAnyOf].([]any); ok {
		return s.stripAnyOf(value, object, branches)
	}
	if items, ok := object[openRouterKeywordItems]; ok {
		return s.stripItems(value, items)
	}
	if properties, ok := object[openRouterKeywordProperties].(map[string]any); ok {
		return s.stripObject(value, properties, object[openRouterKeywordRequired])
	}
	return value
}

func (s openRouterNullStripper) stripRef(value any, ref string) any {
	name, local := openRouterLocalRefName(ref)
	if !local {
		return value
	}
	target, exists := s.defs[name]
	if !exists {
		return value
	}
	return s.strip(value, target)
}

func (s openRouterNullStripper) stripAnyOf(value any, node map[string]any, branches []any) any {
	if validateOpenRouterSchemaValue(value, node, s.root) {
		return value
	}
	for _, branch := range branches {
		normalized := s.strip(value, branch)
		if validateOpenRouterSchemaValue(normalized, node, s.root) {
			return normalized
		}
	}
	return value
}

func (s openRouterNullStripper) stripItems(value, items any) any {
	arrayValue, ok := value.([]any)
	if !ok {
		return value
	}
	out := make([]any, len(arrayValue))
	for index, item := range arrayValue {
		out[index] = s.strip(item, items)
	}
	return out
}

func (s openRouterNullStripper) stripObject(value any, properties map[string]any, rawRequired any) any {
	objectValue, ok := value.(map[string]any)
	if !ok {
		return value
	}
	required := openRouterSchemaRequiredSet(rawRequired)
	out := make(map[string]any, len(objectValue))
	for key, fieldValue := range objectValue {
		propSchema, known := properties[key]
		optional := known && !required[key]
		if fieldValue == nil && optional && !validateOpenRouterSchemaValue(nil, propSchema, s.root) {
			continue
		}
		if known {
			out[key] = s.strip(fieldValue, propSchema)
		} else {
			out[key] = fieldValue
		}
	}
	return out
}

func sliceSort(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func validateOpenRouterSchemaValue(value, schema, root any) bool {
	object, ok := schema.(map[string]any)
	if !ok {
		return false
	}
	if ref, ok := object[openRouterKeywordRef].(string); ok {
		definition, found := lookupOpenRouterSchemaRef(ref, root)
		return found && validateOpenRouterSchemaValue(value, definition, root)
	}
	if branches, ok := object[openRouterKeywordAnyOf].([]any); ok &&
		!slices.ContainsFunc(branches, func(branch any) bool {
			return validateOpenRouterSchemaValue(value, branch, root)
		}) {
		return false
	}
	return validateOpenRouterSchemaTypedValue(value, object, root)
}

func validateOpenRouterSchemaTypedValue(value any, object map[string]any, root any) bool {
	if !validateOpenRouterSchemaType(value, object[openRouterKeywordType]) ||
		!validateOpenRouterSchemaEnumConst(value, object) {
		return false
	}
	switch typed := value.(type) {
	case map[string]any:
		return validateOpenRouterSchemaObject(typed, object, root)
	case []any:
		return validateOpenRouterSchemaArray(typed, object, root)
	case string:
		return validateOpenRouterSchemaString(typed, object)
	case json.Number, float64:
		return validateOpenRouterSchemaNumber(value, object)
	default:
		return true
	}
}

func validateOpenRouterSchemaNumber(value any, object map[string]any) bool {
	number, ok := openRouterSchemaNumberValue(value)
	if !ok {
		return false
	}
	return openRouterSchemaMinimumHolds(number, object) &&
		openRouterSchemaMaximumHolds(number, object) &&
		openRouterSchemaNumberMultipleOf(number, object)
}

func openRouterSchemaMinimumHolds(number float64, object map[string]any) bool {
	if bound, ok := openRouterSchemaBound(object, openRouterKeywordMinimum); ok && number < bound {
		return false
	}
	if bound, ok := openRouterSchemaBound(object, openRouterKeywordExclusiveMinimum); ok {
		return number > bound
	}
	if flag, ok := object[openRouterKeywordExclusiveMinimum].(bool); ok && flag {
		if bound, hasBound := openRouterSchemaBound(object, openRouterKeywordMinimum); hasBound {
			return number > bound
		}
	}
	return true
}

func openRouterSchemaMaximumHolds(number float64, object map[string]any) bool {
	if bound, ok := openRouterSchemaBound(object, openRouterKeywordMaximum); ok && number > bound {
		return false
	}
	if bound, ok := openRouterSchemaBound(object, openRouterKeywordExclusiveMaximum); ok {
		return number < bound
	}
	if flag, ok := object[openRouterKeywordExclusiveMaximum].(bool); ok && flag {
		if bound, hasBound := openRouterSchemaBound(object, openRouterKeywordMaximum); hasBound {
			return number < bound
		}
	}
	return true
}

func openRouterSchemaNumberMultipleOf(number float64, object map[string]any) bool {
	step, ok := openRouterSchemaBound(object, openRouterKeywordMultipleOf)
	return !ok || openRouterFloatMultipleOf(number, step)
}

func openRouterSchemaNumberValue(value any) (float64, bool) {
	var number float64
	switch typed := value.(type) {
	case json.Number:
		parsed, err := strconv.ParseFloat(typed.String(), 64)
		if err != nil {
			return 0, false
		}
		number = parsed
	case float64:
		number = typed
	default:
		return 0, false
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	return number, true
}

func openRouterSchemaBound(object map[string]any, key string) (float64, bool) {
	bound, ok := object[key].(float64)
	if !ok || math.IsNaN(bound) || math.IsInf(bound, 0) {
		return 0, false
	}
	return bound, true
}

func openRouterFloatMultipleOf(value, step float64) bool {
	if step == 0 {
		return false
	}
	ratio := value / step
	rounded := math.Round(ratio)
	tolerance := math.Nextafter(1, math.Inf(1)) - 1
	return math.Abs(ratio-rounded) < tolerance*math.Max(math.Abs(ratio), 1)
}

func validateOpenRouterSchemaEnumConst(value any, object map[string]any) bool {
	if enum, ok := object[openRouterKeywordEnum].([]any); ok && !openRouterSchemaInList(value, enum) {
		return false
	}
	if expected, ok := object[openRouterKeywordConst]; ok && !openRouterSchemaValuesEqual(value, expected) {
		return false
	}
	return true
}

func openRouterSchemaValuesEqual(left, right any) bool {
	switch typed := left.(type) {
	case json.Number, float64:
		leftNumber, ok := openRouterSchemaNumberValue(left)
		if !ok {
			return false
		}
		rightNumber, ok := openRouterSchemaNumberValue(right)
		return ok && leftNumber == rightNumber
	case map[string]any:
		return openRouterSchemaObjectsEqual(typed, right)
	case []any:
		return openRouterSchemaArraysEqual(typed, right)
	default:
		return reflect.DeepEqual(left, right)
	}
}

func openRouterSchemaObjectsEqual(left map[string]any, right any) bool {
	rightObject, ok := right.(map[string]any)
	if !ok || len(left) != len(rightObject) {
		return false
	}
	for key, leftValue := range left {
		rightValue, exists := rightObject[key]
		if !exists || !openRouterSchemaValuesEqual(leftValue, rightValue) {
			return false
		}
	}
	return true
}

func openRouterSchemaArraysEqual(left []any, right any) bool {
	rightArray, ok := right.([]any)
	if !ok || len(left) != len(rightArray) {
		return false
	}
	for index, leftValue := range left {
		if !openRouterSchemaValuesEqual(leftValue, rightArray[index]) {
			return false
		}
	}
	return true
}

func lookupOpenRouterSchemaRef(ref string, root any) (any, bool) {
	name, ok := openRouterLocalRefName(ref)
	if !ok {
		return nil, false
	}
	rootObject, ok := root.(map[string]any)
	if !ok {
		return nil, false
	}
	defs, ok := openRouterSchemaDefs(rootObject)
	if !ok {
		return nil, false
	}
	definition, ok := defs[name]
	return definition, ok
}

func validateOpenRouterSchemaType(value, rawType any) bool {
	if rawType == nil {
		return true
	}
	if types, ok := rawType.([]any); ok {
		return slices.ContainsFunc(types, func(item any) bool {
			return validateOpenRouterSchemaType(value, item)
		})
	}
	name, ok := rawType.(string)
	if !ok {
		return false
	}
	return openRouterSchemaTypeMatches(value, name)
}

func openRouterSchemaTypeMatches(value any, name string) bool {
	switch name {
	case "object":
		_, is := value.(map[string]any)
		return is
	case "array":
		_, is := value.([]any)
		return is
	case "string":
		_, is := value.(string)
		return is
	case "boolean":
		_, is := value.(bool)
		return is
	case openRouterJSONNull:
		return value == nil
	case "number":
		_, ok := openRouterSchemaNumberValue(value)
		return ok
	case "integer":
		number, ok := value.(json.Number)
		if !ok || strings.ContainsAny(number.String(), ".eE") {
			return false
		}
		_, err := strconv.ParseInt(number.String(), 10, 64)
		return err == nil
	default:
		return false
	}
}

func openRouterSchemaInList(value any, list []any) bool {
	for _, item := range list {
		if openRouterSchemaValuesEqual(value, item) {
			return true
		}
	}
	return false
}

func validateOpenRouterSchemaObject(object, schema map[string]any, root any) bool {
	if !validateOpenRouterSchemaRequired(object, schema) {
		return false
	}
	properties, _ := schema[openRouterKeywordProperties].(map[string]any)
	for key, value := range object {
		if !validateOpenRouterSchemaObjectField(key, value, properties, schema, root) {
			return false
		}
	}
	return true
}

func validateOpenRouterSchemaRequired(object, schema map[string]any) bool {
	required, ok := schema[openRouterKeywordRequired].([]any)
	if !ok {
		return true
	}
	for _, item := range required {
		name, isString := item.(string)
		if !isString {
			return false
		}
		if _, present := object[name]; !present {
			return false
		}
	}
	return true
}

func validateOpenRouterSchemaObjectField(
	key string, value any, properties, schema map[string]any, root any,
) bool {
	if propSchema, known := properties[key]; known {
		return validateOpenRouterSchemaValue(value, propSchema, root)
	}
	additional, ok := schema[openRouterKeywordAdditionalProperties]
	if !ok {
		return true
	}
	if allowed, isBool := additional.(bool); isBool {
		return allowed
	}
	return validateOpenRouterSchemaValue(value, additional, root)
}

func validateOpenRouterSchemaArray(array []any, schema map[string]any, root any) bool {
	if minItems, ok := openRouterSchemaBound(schema, openRouterKeywordMinItems); ok &&
		float64(len(array)) < minItems {
		return false
	}
	if maxItems, ok := openRouterSchemaBound(schema, openRouterKeywordMaxItems); ok &&
		float64(len(array)) > maxItems {
		return false
	}
	items, ok := schema[openRouterKeywordItems]
	if !ok {
		return true
	}
	for _, item := range array {
		if !validateOpenRouterSchemaValue(item, items, root) {
			return false
		}
	}
	return true
}

func validateOpenRouterSchemaString(text string, schema map[string]any) bool {
	if minLength, ok := schema[openRouterKeywordMinLength].(float64); ok &&
		float64(len([]rune(text))) < minLength {
		return false
	}
	if maxLength, ok := schema[openRouterKeywordMaxLength].(float64); ok &&
		float64(len([]rune(text))) > maxLength {
		return false
	}
	return true
}
