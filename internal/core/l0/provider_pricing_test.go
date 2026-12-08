package l0

import (
	"encoding/json"
	"io/fs"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	pricingFixturePath     = "testdata/reference/provider_pricing.json"
	mockProviderSuiteID    = "mock-provider-v1"
	mockProviderLockSHA256 = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
	goOnlyDeepSeekKey      = "deepseek:deepseek-flash"
	wantDeepSeekPricingURL = "https://api-docs.deepseek.com/quick_start/pricing"
	deepSeekFlashVerified  = int64(1796601600000)
)

type pricingOverlayEntryRef struct {
	InputPerMtok         *float64 `json:"inputPerMtok"`
	OutputPerMtok        *float64 `json:"outputPerMtok"`
	CacheReadPerMtok     *float64 `json:"cacheReadPerMtok"`
	CacheCreationPerMtok *float64 `json:"cacheCreationPerMtok"`
	VerifiedAt           *int64   `json:"verifiedAt"`
	SourceURL            *string  `json:"sourceUrl"`
}

type pricingCaseRef struct {
	Profile schemas.CompatibleChatProfile `json:"profile"`
	Model   string                        `json:"model"`
	Lookup  string                        `json:"lookup"`
	Usage   struct {
		PromptTokens        int64  `json:"promptTokens"`
		CompletionTokens    int64  `json:"completionTokens"`
		TotalTokens         int64  `json:"totalTokens"`
		CacheReadTokens     *int64 `json:"cacheReadTokens"`
		CacheCreationTokens *int64 `json:"cacheCreationTokens"`
	} `json:"usage"`
	Pricing ModelPricing `json:"pricing"`
	Result  struct {
		CostStatus string   `json:"costStatus"`
		CostUSD    *float64 `json:"cost_usd"`
	} `json:"result"`
}

type tracedPricingRowRef struct {
	Action           string          `json:"action"`
	Target           string          `json:"target"`
	Payload          json.RawMessage `json:"payload"`
	TraceID          string          `json:"traceId"`
	PromptTokens     *int64          `json:"promptTokens"`
	CompletionTokens *int64          `json:"completionTokens"`
	CostUSD          *float64        `json:"costUsd"`
	CacheReadTokens  *int64          `json:"cacheReadTokens"`
}

type pricingReferenceFixture struct {
	Suite            string                            `json:"suite"`
	ReferenceParent  string                            `json:"reference_parent"`
	LockSHA256       string                            `json:"lock_sha256"`
	UnpricedProfiles []string                          `json:"unpriced_profiles"`
	Overlay          map[string]pricingOverlayEntryRef `json:"overlay"`
	Prices           []pricingCaseRef                  `json:"prices"`
	Traced           struct {
		Priced  []tracedPricingRowRef `json:"priced"`
		Unknown []tracedPricingRowRef `json:"unknown"`
	} `json:"traced"`
}

func loadPricingReference(t *testing.T) pricingReferenceFixture {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, pricingFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture pricingReferenceFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Suite != mockProviderSuiteID || fixture.ReferenceParent != pinnedParent ||
		fixture.LockSHA256 != mockProviderLockSHA256 {
		t.Fatalf("unexpected pricing provenance: suite=%q parent=%q lock=%q",
			fixture.Suite, fixture.ReferenceParent, fixture.LockSHA256)
	}
	if len(fixture.Overlay) == 0 || len(fixture.Prices) == 0 ||
		len(fixture.Traced.Priced) == 0 || len(fixture.Traced.Unknown) == 0 {
		t.Fatal("pricing reference lacks required sections")
	}
	return fixture
}

func TestPriceCompatibleUsageMatchesReference(t *testing.T) {
	t.Parallel()
	fixture := loadPricingReference(t)
	if !slices.Equal(fixture.UnpricedProfiles, leaf.OpenaiCompatibleUnpricedProfiles()) {
		t.Fatalf("unpriced profiles = %v, want %v",
			leaf.OpenaiCompatibleUnpricedProfiles(), fixture.UnpricedProfiles)
	}
	assertOverlayMatchesReference(t, fixture.Overlay)
	assertRecordedPriceCases(t, fixture.Prices)
	assertDeepSeekFlashPricing(t)
	assertPriceCompatibleUsageFailsClosed(t)
}

func assertOverlayMatchesReference(t *testing.T, recorded map[string]pricingOverlayEntryRef) {
	t.Helper()
	overlay := PricingOverlay()
	wantKeys := append(slices.Collect(maps.Keys(recorded)), goOnlyDeepSeekKey)
	slices.Sort(wantKeys)
	gotKeys := slices.Sorted(maps.Keys(overlay))
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("PricingOverlay keys = %v, want %v", gotKeys, wantKeys)
	}
	for key, want := range recorded {
		provider, model, ok := strings.Cut(key, ":")
		if !ok {
			t.Fatalf("invalid recorded key %q", key)
		}
		got := overlay[key]
		wantEntry := ModelPricing{
			Provider:             provider,
			Model:                model,
			InputPerMtok:         want.InputPerMtok,
			OutputPerMtok:        want.OutputPerMtok,
			CacheReadPerMtok:     want.CacheReadPerMtok,
			CacheCreationPerMtok: want.CacheCreationPerMtok,
			Provenance:           PricingProvenanceStatic,
			VerifiedAt:           want.VerifiedAt,
			SourceURL:            want.SourceURL,
		}
		assertJSONValues(t, got, wantEntry)
	}
	delete(overlay, goOnlyDeepSeekKey)
	if _, present := PricingOverlay()[goOnlyDeepSeekKey]; !present {
		t.Fatal("PricingOverlay returned an aliased map that callers can mutate")
	}
}

func assertRecordedPriceCases(t *testing.T, cases []pricingCaseRef) {
	t.Helper()
	overlay := PricingOverlay()
	for index, tc := range cases {
		usage := CompatibleChatUsage{
			PromptTokens:        tc.Usage.PromptTokens,
			CompletionTokens:    tc.Usage.CompletionTokens,
			TotalTokens:         tc.Usage.TotalTokens,
			CacheReadTokens:     tc.Usage.CacheReadTokens,
			CacheCreationTokens: tc.Usage.CacheCreationTokens,
		}
		if fromOverlay, ok := overlay[string(tc.Profile)+":"+tc.Lookup]; ok {
			assertJSONValues(t, fromOverlay, tc.Pricing)
		}
		cost, priced := PriceCompatibleUsage(tc.Profile, tc.Model, usage, &tc.Pricing)
		switch tc.Result.CostStatus {
		case "estimated":
			if tc.Result.CostUSD == nil || !priced || cost != *tc.Result.CostUSD {
				t.Fatalf("case %d (%s/%s): got (%v, %v), want (%v, true)",
					index, tc.Profile, tc.Model, cost, priced, tc.Result.CostUSD)
			}
		case "unknown":
			if priced || cost != 0 {
				t.Fatalf("case %d (%s/%s): got (%v, %v), want (0, false)",
					index, tc.Profile, tc.Model, cost, priced)
			}
		default:
			t.Fatalf("case %d: unexpected costStatus %q", index, tc.Result.CostStatus)
		}
	}
}

func assertDeepSeekFlashPricing(t *testing.T) {
	t.Helper()
	entry, ok := PricingOverlay()[goOnlyDeepSeekKey]
	if !ok {
		t.Fatalf("missing %s in PricingOverlay", goOnlyDeepSeekKey)
	}
	if entry.Provider != string(schemas.CompatibleProfileDeepSeek) || entry.Model != deepSeekFlashModel ||
		entry.Provenance != PricingProvenanceStatic ||
		entry.VerifiedAt == nil || *entry.VerifiedAt != deepSeekFlashVerified ||
		entry.SourceURL == nil || *entry.SourceURL != wantDeepSeekPricingURL {
		t.Fatalf("deepseek-flash metadata = %+v", entry)
	}
	cacheRead := int64(400)
	usage := CompatibleChatUsage{
		PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1500, CacheReadTokens: &cacheRead,
	}
	cost, priced := PriceCompatibleUsage(schemas.CompatibleProfileDeepSeek, deepSeekFlashModel, usage, &entry)
	const wantCost = 0.0007824
	if !priced || math.Abs(cost-wantCost) > 1e-15 {
		t.Fatalf("deepseek-flash cost = (%v, %v), want (%v, true)", cost, priced, wantCost)
	}
	cacheCreate := int64(1)
	withWrite := usage
	withWrite.CacheCreationTokens = &cacheCreate
	if gotCost, gotPriced := PriceCompatibleUsage(
		schemas.CompatibleProfileDeepSeek, deepSeekFlashModel, withWrite, &entry,
	); gotPriced || gotCost != 0 {
		t.Fatalf("deepseek-flash with cacheCreation = (%v, %v), want (0, false)", gotCost, gotPriced)
	}
	if gotCost, gotPriced := PriceCompatibleUsage(
		schemas.CompatibleProfileDeepSeek, "deepseek-flash-2026", usage, &entry,
	); gotPriced || gotCost != 0 {
		t.Fatalf("deepseek-flash snapshot mismatch = (%v, %v), want (0, false)", gotCost, gotPriced)
	}
}

func assertPriceCompatibleUsageFailsClosed(t *testing.T) {
	t.Helper()
	base := PricingOverlay()["openai:gpt-6-luna"]
	validUsage := CompatibleChatUsage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150}
	negRate := -0.1
	nanRate := math.NaN()
	infRate := math.Inf(1)
	maxRate := math.MaxFloat64
	zeroTime := int64(0)
	emptyURL := ""
	negTokens := int64(-1)
	maxTokens := int64(math.MaxInt64)
	oneToken := int64(1)

	cases := []struct {
		name    string
		profile schemas.CompatibleChatProfile
		model   string
		usage   CompatibleChatUsage
		mutate  func(*ModelPricing)
		nilPtr  bool
	}{
		{
			name: "nil pricing", profile: schemas.CompatibleProfileOpenAI,
			model: "gpt-6-luna", usage: validUsage, nilPtr: true,
		},
		{
			name: "self-hosted unpriced", profile: schemas.CompatibleProfileSelfHosted,
			model: "gpt-6-luna", usage: validUsage,
			mutate: func(p *ModelPricing) { p.Provider = string(schemas.CompatibleProfileSelfHosted) },
		},
		{
			name: "unknown provenance", profile: schemas.CompatibleProfileOpenAI,
			model: "gpt-6-luna", usage: validUsage,
			mutate: func(p *ModelPricing) { p.Provenance = PricingProvenanceUnknown },
		},
		{
			name: "zero verifiedAt", profile: schemas.CompatibleProfileOpenAI, model: "gpt-6-luna", usage: validUsage,
			mutate: func(p *ModelPricing) { p.VerifiedAt = &zeroTime },
		},
		{
			name: "empty sourceUrl", profile: schemas.CompatibleProfileOpenAI, model: "gpt-6-luna", usage: validUsage,
			mutate: func(p *ModelPricing) { p.SourceURL = &emptyURL },
		},
		{
			name: "negative input rate", profile: schemas.CompatibleProfileOpenAI,
			model: "gpt-6-luna", usage: validUsage,
			mutate: func(p *ModelPricing) { p.InputPerMtok = &negRate },
		},
		{
			name: "NaN output rate", profile: schemas.CompatibleProfileOpenAI, model: "gpt-6-luna", usage: validUsage,
			mutate: func(p *ModelPricing) { p.OutputPerMtok = &nanRate },
		},
		{
			name: "Inf cache read rate", profile: schemas.CompatibleProfileOpenAI, model: "gpt-6-luna",
			usage:  CompatibleChatUsage{PromptTokens: 100, CompletionTokens: 50, CacheReadTokens: &oneToken},
			mutate: func(p *ModelPricing) { p.CacheReadPerMtok = &infRate },
		},
		{
			name: "negative prompt tokens", profile: schemas.CompatibleProfileOpenAI, model: "gpt-6-luna",
			usage: CompatibleChatUsage{PromptTokens: -1, CompletionTokens: 50},
		},
		{
			name: "negative cache read tokens", profile: schemas.CompatibleProfileOpenAI, model: "gpt-6-luna",
			usage: CompatibleChatUsage{PromptTokens: 100, CompletionTokens: 50, CacheReadTokens: &negTokens},
		},
		{
			name: "cache sum int64 overflow", profile: schemas.CompatibleProfileOpenAI, model: "gpt-6-luna",
			usage: CompatibleChatUsage{
				PromptTokens: maxTokens, CompletionTokens: 1,
				CacheReadTokens: &maxTokens, CacheCreationTokens: &oneToken,
			},
		},
		{
			name: "cost float64 overflow", profile: schemas.CompatibleProfileOpenAI, model: "gpt-6-luna",
			usage:  CompatibleChatUsage{PromptTokens: maxTokens, CompletionTokens: maxTokens},
			mutate: func(p *ModelPricing) { p.InputPerMtok = &maxRate; p.OutputPerMtok = &maxRate },
		},
	}
	for _, tc := range cases {
		var pricePtr *ModelPricing
		if !tc.nilPtr {
			copyPrice := base
			if tc.mutate != nil {
				tc.mutate(&copyPrice)
			}
			pricePtr = &copyPrice
		}
		if cost, priced := PriceCompatibleUsage(tc.profile, tc.model, tc.usage, pricePtr); priced || cost != 0 {
			t.Errorf("%s: got (%v, %v), want (0, false)", tc.name, cost, priced)
		}
	}
}
