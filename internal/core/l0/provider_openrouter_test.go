package l0

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	openRouterFixturePath = "testdata/reference/openrouter.json"
	capabilityFixturePath = "testdata/reference/openrouter_capabilities.json"
	openRouterSuite       = "openrouter-v1"
	capabilitiesSuite     = "openrouter-capabilities-v1"
	openRouterLockSHA256  = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
)

type openRouterFixture struct {
	Suite           string                      `json:"suite"`
	ReferenceParent string                      `json:"reference_parent"`
	LockSHA256      string                      `json:"lock_sha256"`
	RequestCases    []openRouterRequestCase     `json:"request_cases"`
	ResponseCases   []openRouterResponseCase    `json:"response_cases"`
	ErrorCases      []openRouterErrorCase       `json:"error_cases"`
	CostCases       []openRouterCostCase        `json:"cost_cases"`
	ToolSupport     []openRouterToolSupportCase `json:"tool_support_cases"`
}

type openRouterRequestCase struct {
	ID         string                   `json:"id"`
	Model      string                   `json:"model"`
	Prompt     string                   `json:"prompt"`
	Config     openRouterConfigFixture  `json:"config"`
	Capability *openRouterCapabilityRef `json:"capability"`
	Options    openRouterOptionsRef     `json:"options"`
	Body       string                   `json:"body"`
}

type openRouterConfigFixture struct {
	SiteName     string                    `json:"site_name"`
	SiteURL      string                    `json:"site_url"`
	CacheControl bool                      `json:"cache_control"`
	Routing      *openRouterRoutingFixture `json:"routing"`
}

type openRouterRoutingFixture struct {
	Provider       *openRouterProviderRoutingFixture `json:"provider"`
	ZDR            *bool                             `json:"zdr"`
	DataCollection *string                           `json:"data_collection"`
}

type openRouterProviderRoutingFixture struct {
	Order             []string                   `json:"order"`
	Only              []string                   `json:"only"`
	Ignore            []string                   `json:"ignore"`
	Sort              *string                    `json:"sort"`
	RequireParameters *bool                      `json:"require_parameters"`
	AllowFallbacks    *bool                      `json:"allow_fallbacks"`
	Quantizations     []string                   `json:"quantizations"`
	MaxPrice          *openRouterMaxPriceFixture `json:"max_price"`
}

type openRouterMaxPriceFixture struct {
	Prompt     *float64 `json:"prompt"`
	Completion *float64 `json:"completion"`
	Request    *float64 `json:"request"`
	Image      *float64 `json:"image"`
}

type openRouterCapabilityRef struct {
	ID                  string                  `json:"id"`
	SupportedParameters []string                `json:"supported_parameters"`
	Reasoning           *openRouterReasoningRef `json:"reasoning"`
	Tokenizer           string                  `json:"tokenizer"`
}

type openRouterOptionsRef struct {
	MaxTokens          int64                    `json:"max_tokens"`
	Temperature        *float64                 `json:"temperature"`
	TopP               *float64                 `json:"top_p"`
	Stop               []string                 `json:"stop"`
	Tools              []openRouterFixtureTool  `json:"tools"`
	ToolChoice         string                   `json:"tool_choice"`
	ForcedToolName     string                   `json:"forced_tool_name"`
	DisableParallel    bool                     `json:"disable_parallel"`
	TraceID            string                   `json:"trace_id"`
	Effort             string                   `json:"effort"`
	Thinking           *bool                    `json:"thinking"`
	ThinkingBudget     *int64                   `json:"thinking_budget"`
	NativeConversation *openRouterNativeRef     `json:"native_conversation"`
	PriorRound         *openRouterPriorRoundRef `json:"prior_round"`
	JSONSchema         json.RawMessage          `json:"json_schema"`
}

type openRouterFixtureTool struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	InputSchema ToolSchema `json:"inputSchema"`
}

type openRouterNativeRef struct {
	InitialPrompt    string               `json:"initialPrompt"`
	Rounds           []openRouterRoundRef `json:"rounds"`
	RoundInstruction string               `json:"roundInstruction"`
}

type openRouterPriorRoundRef struct {
	Assistant openRouterAssistantRef `json:"assistant"`
	Calls     []openRouterCallRef    `json:"calls"`
}

type openRouterRoundRef struct {
	Assistant openRouterAssistantRef `json:"assistant"`
	Calls     []openRouterCallRef    `json:"calls"`
}

type openRouterAssistantRef struct {
	Provider         string            `json:"provider"`
	AssistantContent *string           `json:"assistantContent"`
	ReasoningContent *string           `json:"reasoningContent"`
	ReasoningDetails []json.RawMessage `json:"reasoningDetails"`
	ToolCalls        []json.RawMessage `json:"toolCalls"`
}

type openRouterCallRef struct {
	ToolUseID         string          `json:"toolUseId"`
	Index             int             `json:"index"`
	ToolName          string          `json:"toolName"`
	ToolInput         json.RawMessage `json:"toolInput"`
	ToolResultContent json.RawMessage `json:"toolResultContent"`
	ToolResultIsError bool            `json:"toolResultIsError"`
}

type openRouterResponseCase struct {
	ID              string                `json:"id"`
	Raw             string                `json:"raw"`
	ConfiguredModel string                `json:"configured_model"`
	MaxBytes        int                   `json:"max_bytes"`
	Reference       openRouterResponseRef `json:"reference"`
	GoError         string                `json:"go_error"`
}

type openRouterResponseRef struct {
	TokenMap      *openRouterTokenMapRef  `json:"token_map"`
	Content       *string                 `json:"content"`
	StopReason    *string                 `json:"stop_reason"`
	ToolCalls     []openRouterToolCallRef `json:"tool_calls"`
	ParseError    bool                    `json:"parse_error"`
	ValidateError *string                 `json:"validate_error"`
}

type openRouterToolCallRef struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type openRouterTokenMapRef struct {
	PromptTokens          *int64   `json:"prompt_tokens"`
	CompletionTokens      *int64   `json:"completion_tokens"`
	TotalTokens           *int64   `json:"total_tokens"`
	Model                 *string  `json:"model"`
	CostUSD               *float64 `json:"cost_usd"`
	ReasoningTokens       *int64   `json:"reasoning_tokens"`
	CacheReadTokens       *int64   `json:"cache_read_tokens"`
	CacheCreationTokens   *int64   `json:"cache_creation_tokens"`
	UpstreamInferenceCost *float64 `json:"upstream_inference_cost"`
	CacheDiscount         *float64 `json:"cache_discount"`
}

type openRouterErrorCase struct {
	ID        string            `json:"id"`
	Status    int               `json:"status"`
	Headers   map[string]string `json:"headers"`
	Body      string            `json:"body"`
	Reference struct {
		Name       string `json:"name"`
		Message    string `json:"message"`
		Retryable  bool   `json:"retryable"`
		RetryAfter *int64 `json:"retry_after_ms"`
	} `json:"reference"`
}

type openRouterCostCase struct {
	ID              string                 `json:"id"`
	ConfiguredModel string                 `json:"configured_model"`
	ResponseRaw     string                 `json:"response_raw"`
	Reference       *openRouterTokenMapRef `json:"reference"`
}

type openRouterToolSupportCase struct {
	ID        string                   `json:"id"`
	Entry     *openRouterCapabilityRef `json:"entry"`
	HasTools  bool                     `json:"has_tools"`
	Reference struct {
		ErrorName string `json:"error_name"`
		Reason    string `json:"reason"`
	} `json:"reference"`
}

type openRouterCapabilitiesFile struct {
	Suite           string                        `json:"suite"`
	ReferenceParent string                        `json:"reference_parent"`
	LockSHA256      string                        `json:"lock_sha256"`
	RecordedAt      string                        `json:"recorded_at"`
	Entries         []openRouterCapabilityFixture `json:"entries"`
}

type openRouterCapabilityFixture struct {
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

func loadOpenRouterFixture(t *testing.T) openRouterFixture {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, openRouterFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture openRouterFixture
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Suite != openRouterSuite || fixture.ReferenceParent != pinnedParent ||
		fixture.LockSHA256 != openRouterLockSHA256 {
		t.Fatalf("unexpected openrouter provenance: %q %q %q",
			fixture.Suite, fixture.ReferenceParent, fixture.LockSHA256)
	}
	if len(fixture.RequestCases) == 0 || len(fixture.ResponseCases) == 0 || len(fixture.ErrorCases) == 0 ||
		len(fixture.CostCases) == 0 || len(fixture.ToolSupport) == 0 {
		t.Fatal("openrouter fixture lacks required sections")
	}
	return fixture
}

func loadCapabilitiesFixture(t *testing.T) openRouterCapabilitiesFile {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, capabilityFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture openRouterCapabilitiesFile
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Suite != capabilitiesSuite || fixture.ReferenceParent != pinnedParent ||
		fixture.LockSHA256 != openRouterLockSHA256 || len(fixture.Entries) == 0 {
		t.Fatalf("unexpected capability provenance: %+v", fixture)
	}
	return fixture
}

func routingFromFixture(ref *openRouterRoutingFixture) *schemas.OpenRouterRoutingConfig {
	if ref == nil {
		return nil
	}
	out := &schemas.OpenRouterRoutingConfig{
		ZDR:            fieldFromPtr(ref.ZDR),
		DataCollection: fieldFromPtr(ref.DataCollection),
	}
	if ref.Provider != nil {
		p := ref.Provider
		prov := &schemas.OpenRouterProviderRouting{
			Order: p.Order, Only: p.Only, Ignore: p.Ignore,
			Sort: fieldFromPtr(p.Sort), RequireParameters: fieldFromPtr(p.RequireParameters),
			AllowFallbacks: fieldFromPtr(p.AllowFallbacks), Quantizations: p.Quantizations,
		}
		if p.MaxPrice != nil {
			prov.MaxPrice = &schemas.OpenRouterMaxPrice{
				Prompt: fieldFromPtr(p.MaxPrice.Prompt), Completion: fieldFromPtr(p.MaxPrice.Completion),
				Request: fieldFromPtr(p.MaxPrice.Request), Image: fieldFromPtr(p.MaxPrice.Image),
			}
		}
		out.Provider = prov
	}
	return out
}

func fieldFromPtr[T any](ptr *T) schemas.Field[T] {
	if ptr == nil {
		return schemas.Absent[T]()
	}
	return schemas.Set(*ptr)
}

func capabilityFromFixture(ref *openRouterCapabilityRef) *OpenRouterCapability {
	if ref == nil {
		return nil
	}
	out := &OpenRouterCapability{
		ID: ref.ID, SupportedParameters: ref.SupportedParameters, Tokenizer: ref.Tokenizer,
	}
	if ref.Reasoning != nil {
		out.Reasoning = &OpenRouterReasoningCapability{
			Mandatory: ref.Reasoning.Mandatory, SupportedEfforts: ref.Reasoning.SupportedEfforts,
			DefaultEffort: ref.Reasoning.DefaultEffort, SupportsMaxTokens: ref.Reasoning.SupportsMaxTokens,
		}
	}
	return out
}

func toolsFromFixture(refs []openRouterFixtureTool) []Tool {
	if len(refs) == 0 {
		return nil
	}
	out := make([]Tool, 0, len(refs))
	for _, ref := range refs {
		out = append(out, Tool{Name: ref.Name, Description: ref.Description, Parameters: ref.InputSchema})
	}
	return out
}

func assistantFromFixture(ref openRouterAssistantRef) (ProviderAssistantReplay, error) {
	rawCalls, err := json.Marshal(ref.ToolCalls)
	if err != nil {
		return ProviderAssistantReplay{}, err
	}
	return ProviderAssistantReplay{
		Provider: ref.Provider, AssistantContent: ref.AssistantContent,
		ReasoningContent: ref.ReasoningContent, ReasoningDetails: ref.ReasoningDetails,
		RawToolCalls: rawCalls,
	}, nil
}

func callsFromFixture(refs []openRouterCallRef) []ProviderToolResultEntry {
	if len(refs) == 0 {
		return nil
	}
	out := make([]ProviderToolResultEntry, 0, len(refs))
	for _, ref := range refs {
		out = append(out, ProviderToolResultEntry{
			ToolUseID: ref.ToolUseID, Index: ref.Index, ToolName: ref.ToolName,
			ToolResultContent: ref.ToolResultContent, ToolResultIsError: ref.ToolResultIsError,
		})
	}
	return out
}

func nativeConversationFromFixture(ref *openRouterNativeRef) (*NativeConversation, error) {
	if ref == nil {
		//nolint:nilnil // An absent conversation is a valid request.
		return nil, nil
	}
	out := &NativeConversation{InitialPrompt: ref.InitialPrompt, RoundInstruction: ref.RoundInstruction}
	for _, round := range ref.Rounds {
		assistant, err := assistantFromFixture(round.Assistant)
		if err != nil {
			return nil, err
		}
		out.Rounds = append(out.Rounds, ProviderToolRound{
			Assistant: assistant, Calls: callsFromFixture(round.Calls),
		})
	}
	return out, nil
}

func priorRoundFromFixture(ref *openRouterPriorRoundRef) (*ProviderToolRound, error) {
	if ref == nil {
		//nolint:nilnil // An absent prior round is a valid request.
		return nil, nil
	}
	assistant, err := assistantFromFixture(ref.Assistant)
	if err != nil {
		return nil, err
	}
	return &ProviderToolRound{Assistant: assistant, Calls: callsFromFixture(ref.Calls)}, nil
}

func requestFromFixture(t *testing.T, tc openRouterRequestCase) OpenRouterRequest {
	t.Helper()
	native, err := nativeConversationFromFixture(tc.Options.NativeConversation)
	if err != nil {
		t.Fatal(err)
	}
	prior, err := priorRoundFromFixture(tc.Options.PriorRound)
	if err != nil {
		t.Fatal(err)
	}
	choice := tc.Options.ToolChoice
	if choice == "any" || choice == "tool" {
		choice = ""
	}
	cfg := schemas.AIOpenRouterConfig{
		SiteName: tc.Config.SiteName, SiteURL: tc.Config.SiteURL,
		CacheControl: tc.Config.CacheControl, Routing: routingFromFixture(tc.Config.Routing),
	}
	return OpenRouterRequest{
		Model: tc.Model, Prompt: tc.Prompt, MaxTokens: tc.Options.MaxTokens,
		Temperature: fieldFromPtr(tc.Options.Temperature), TopP: fieldFromPtr(tc.Options.TopP),
		Stop: tc.Options.Stop, TraceID: tc.Options.TraceID,
		Config: cfg, Classification: leaf.DataClassificationInternal,
		Capability: capabilityFromFixture(tc.Capability), Tools: toolsFromFixture(tc.Options.Tools),
		ToolChoice: choice, ForcedToolName: tc.Options.ForcedToolName,
		DisableParallel: tc.Options.DisableParallel, NativeConversation: native, PriorRound: prior,
		JSONSchema: tc.Options.JSONSchema, Effort: tc.Options.Effort, Thinking: tc.Options.Thinking,
		ThinkingBudget: tc.Options.ThinkingBudget,
	}
}

func assertOpenRouterRequestMatches(t *testing.T, tc openRouterRequestCase) {
	t.Helper()
	req := requestFromFixture(t, tc)
	got, err := EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatalf("EncodeOpenRouterRequest(%s): %v", tc.ID, err)
	}
	if string(got.Body) != tc.Body {
		t.Fatalf("%s body:\n got %s\nwant %s", tc.ID, got.Body, tc.Body)
	}
	sum := sha256.Sum256(got.Body)
	if got.SHA256.String() != hex.EncodeToString(sum[:]) {
		t.Fatalf("%s digest = %s", tc.ID, got.SHA256)
	}
}

func responseErrorFor(name string) error {
	switch name {
	case "response_invalid":
		return ErrCompatibleResponseInvalid
	case "response_too_large":
		return ErrCompatibleResponseTooLarge
	default:
		return nil
	}
}

func assertTokenMapMatches(
	t *testing.T, id string, result OpenRouterResult, cost *ReportedCost, ref *openRouterTokenMapRef,
) {
	t.Helper()
	if ref == nil {
		if cost != nil {
			t.Fatalf("%s: reported cost = %+v, want nil", id, cost)
		}
		return
	}
	if cost == nil {
		t.Fatalf("%s: reported cost is nil, want %+v", id, ref)
	}
	assertTokenUsageMatches(t, id, result, ref)
	assertTokenCostMatches(t, id, cost, ref)
}

func assertTokenUsageMatches(t *testing.T, id string, result OpenRouterResult, ref *openRouterTokenMapRef) {
	t.Helper()
	assertOptionalToken(t, id+" prompt", result.Usage.PromptTokens, ref.PromptTokens)
	assertOptionalToken(t, id+" completion", result.Usage.CompletionTokens, ref.CompletionTokens)
	assertOptionalToken(t, id+" total", result.Usage.TotalTokens, ref.TotalTokens)
	if ref.Model != nil && result.Model != *ref.Model {
		t.Fatalf("%s: model = %q, want %q", id, result.Model, *ref.Model)
	}
	assertOptionalTokenPointer(t, id+" cache read", result.Usage.CacheReadTokens, ref.CacheReadTokens)
	assertOptionalTokenPointer(t, id+" cache creation", result.Usage.CacheCreationTokens, ref.CacheCreationTokens)
	assertOptionalTokenPointer(t, id+" reasoning", result.Usage.ReasoningTokens, ref.ReasoningTokens)
}

func assertTokenCostMatches(t *testing.T, id string, cost *ReportedCost, ref *openRouterTokenMapRef) {
	t.Helper()
	assertOptionalFloat(t, id+" cost_usd", cost.CreditsUSD, ref.CostUSD)
	assertOptionalFloat(t, id+" upstream", cost.UpstreamInferenceCostUSD, ref.UpstreamInferenceCost)
	assertOptionalFloat(t, id+" cache_discount", cost.CacheDiscountUSD, ref.CacheDiscount)
}

func assertOptionalToken(t *testing.T, label string, got int64, want *int64) {
	t.Helper()
	if want != nil && got != *want {
		t.Fatalf("%s = %d, want %d", label, got, *want)
	}
}

func assertOptionalTokenPointer(t *testing.T, label string, got, want *int64) {
	t.Helper()
	if want != nil && got != nil && *got != *want {
		t.Fatalf("%s = %d, want %d", label, *got, *want)
	}
}

func assertOptionalFloat(t *testing.T, label string, got, want *float64) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("%s = %v, want nil", label, *got)
		}
		return
	}
	if got == nil || math.Abs(*got-*want) > 1e-15 {
		t.Fatalf("%s = %v, want %v", label, got, *want)
	}
}

func assertResponseReference(t *testing.T, tc openRouterResponseCase, result OpenRouterResult, cost *ReportedCost) {
	t.Helper()
	ref := tc.Reference
	if ref.Content != nil && result.Content != *ref.Content {
		t.Fatalf("%s: content = %q, want %q", tc.ID, result.Content, *ref.Content)
	}
	if ref.StopReason != nil && result.FinishReason != *ref.StopReason {
		t.Fatalf("%s: finish = %q, want %q", tc.ID, result.FinishReason, *ref.StopReason)
	}
	if len(result.ToolCalls) != len(ref.ToolCalls) {
		t.Fatalf("%s: tool calls = %d, want %d", tc.ID, len(result.ToolCalls), len(ref.ToolCalls))
	}
	for index, want := range ref.ToolCalls {
		got := result.ToolCalls[index]
		if got.ID != want.ID || got.Name != want.Name {
			t.Fatalf("%s: tool[%d] = %s/%s, want %s/%s", tc.ID, index, got.ID, got.Name, want.ID, want.Name)
		}
		if !openRouterToolInputMatches(got.Input, want.Input) {
			raw, err := json.Marshal(got.Input)
			if err != nil {
				t.Fatalf("%s: tool[%d] input marshal: %v", tc.ID, index, err)
			}
			t.Fatalf("%s: tool[%d] input = %s, want %s", tc.ID, index, raw, want.Input)
		}
	}
	assertTokenMapMatches(t, tc.ID, result, cost, ref.TokenMap)
}

func openRouterToolInputMatches(got ToolParams, want json.RawMessage) bool {
	if len(bytes.TrimSpace(want)) == 0 {
		return true
	}
	gotJSON, err := json.Marshal(got)
	if err != nil {
		return false
	}
	var gotValue, wantValue any
	if json.Unmarshal(gotJSON, &gotValue) != nil || json.Unmarshal(want, &wantValue) != nil {
		return false
	}
	return reflect.DeepEqual(gotValue, wantValue)
}

func assertResponseCases(t *testing.T, fixture openRouterFixture) {
	t.Helper()
	for _, tc := range fixture.ResponseCases {
		t.Run(tc.ID, func(t *testing.T) {
			result, cost, err := DecodeOpenRouterResponse([]byte(tc.Raw), tc.MaxBytes, tc.ConfiguredModel)
			if tc.GoError != "" {
				want := responseErrorFor(tc.GoError)
				if want == nil || !errors.Is(err, want) {
					t.Fatalf("error = %v, want %v", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertResponseReference(t, tc, result, cost)
		})
	}
}

func assertCostCases(t *testing.T, fixture openRouterFixture) {
	t.Helper()
	for _, tc := range fixture.CostCases {
		t.Run(tc.ID, func(t *testing.T) {
			result, cost, err := DecodeOpenRouterResponse(
				[]byte(tc.ResponseRaw), OpenRouterDefaultResponseBytes, tc.ConfiguredModel)
			if err != nil {
				t.Fatal(err)
			}
			assertTokenMapMatches(t, tc.ID, result, cost, tc.Reference)
		})
	}
}

func assertToolSupportCases(t *testing.T, fixture openRouterFixture) {
	t.Helper()
	for _, tc := range fixture.ToolSupport {
		t.Run(tc.ID, func(t *testing.T) {
			req := OpenRouterRequest{
				Model: "qwen/qwen3.7-flash", Prompt: "hi",
				Classification: leaf.DataClassificationInternal,
				Capability:     capabilityFromFixture(tc.Entry),
			}
			if tc.HasTools {
				req.Tools = []Tool{{Name: "read_file", Parameters: ToolSchema{Type: "object"}}}
			}
			_, err := EncodeOpenRouterRequest(req)
			if tc.Reference.Reason == string(leaf.ProviderUnsupportedCallOption) {
				if !errors.Is(err, ErrOpenRouterToolsUnsupported) {
					t.Fatalf("error = %v, want ErrOpenRouterToolsUnsupported", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOpenRouterReferenceCases(t *testing.T) {
	fixture := loadOpenRouterFixture(t)
	for _, tc := range fixture.RequestCases {
		t.Run("request/"+tc.ID, func(t *testing.T) { assertOpenRouterRequestMatches(t, tc) })
	}
	assertResponseCases(t, fixture)
	assertCostCases(t, fixture)
	assertToolSupportCases(t, fixture)
}

func TestOpenRouterCodecMatchesKept(t *testing.T) {
	fixture := loadOpenRouterFixture(t)
	for _, tc := range fixture.RequestCases {
		t.Run(tc.ID, func(t *testing.T) {
			assertOpenRouterRequestMatches(t, tc)
			if strings.Contains(tc.Body, `"models"`) {
				t.Fatalf("%s: body must never carry a models array", tc.ID)
			}
		})
	}
	if OpenRouterDefaultModel != "openai/gpt-4o-mini" || OpenRouterOrigin != "https://openrouter.ai" ||
		OpenRouterChatPath != "/api/v1/chat/completions" ||
		OpenRouterDefaultTimeoutMs != 60_000 ||
		OpenRouterDefaultRetryMaxAttempts != 3 || OpenRouterDefaultRetryBackoffMs != 1000 ||
		OpenRouterDefaultResponseBytes != leaf.OpenaiCompatibleMaxResponseBytes {
		t.Fatal("OpenRouter defaults differ from the pinned values")
	}
}

func TestOpenRouterNativeRefusalFinishReason(t *testing.T) {
	cases := []struct {
		name       string
		native     string
		wantFinish string
		wantNative string
	}{
		{name: "native refusal", native: `"refusal"`, wantFinish: "refusal", wantNative: "refusal"},
		{name: "absent native", native: "", wantFinish: "content_filter", wantNative: ""},
		{name: "null native", native: `null`, wantFinish: "content_filter", wantNative: ""},
		{name: "moderation native", native: `"moderation"`, wantFinish: "content_filter", wantNative: "moderation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"choices":[{"message":{"role":"assistant","content":null},"finish_reason":"content_filter"}]}`
			if tc.native != "" {
				raw = `{"choices":[{"message":{"role":"assistant","content":null},` +
					`"finish_reason":"content_filter","native_finish_reason":` + tc.native + `}]}`
			}
			result, _, err := DecodeOpenRouterResponse([]byte(raw), OpenRouterDefaultResponseBytes, "vendor/model")
			if err != nil {
				t.Fatal(err)
			}
			if result.NativeFinishReason != tc.wantNative || result.FinishReason != tc.wantFinish ||
				result.Content != "" || len(result.ToolCalls) != 0 {
				t.Fatalf("got %+v", result)
			}
		})
	}
}

func TestOpenRouterToolRequestRefusedWithoutToolsSupport(t *testing.T) {
	lacking := &OpenRouterCapability{ID: "qwen/qwen3.7-flash", SupportedParameters: []string{"response_format"}}
	tool := []Tool{{Name: "read_file", Parameters: ToolSchema{Type: "object"}}}
	req := OpenRouterRequest{
		Model: "qwen/qwen3.7-flash", Prompt: "hi", Tools: tool,
		Classification: leaf.DataClassificationInternal, Capability: lacking,
	}
	got, err := EncodeOpenRouterRequest(req)
	if !errors.Is(err, ErrOpenRouterToolsUnsupported) || len(got.Body) != 0 {
		t.Fatalf("got (%q, %v), want ErrOpenRouterToolsUnsupported with no body", got.Body, err)
	}
	req.Capability = &OpenRouterCapability{ID: "qwen/qwen3.7-flash", SupportedParameters: []string{"tools"}}
	if _, err = EncodeOpenRouterRequest(req); err != nil {
		t.Fatalf("tools-supporting capability refused: %v", err)
	}
	req.Capability = nil
	if _, err = EncodeOpenRouterRequest(req); err != nil {
		t.Fatalf("absent capability refused: %v", err)
	}
	req.Tools = nil
	req.Capability = lacking
	if _, err = EncodeOpenRouterRequest(req); err != nil {
		t.Fatalf("no-tools request refused: %v", err)
	}
}

func TestOpenRouterShapingRoutingAndHints(t *testing.T) {
	if got := RequireParameters(nil, false); got != nil {
		t.Fatalf("no feature created provider %+v", got)
	}
	changed := RequireParameters(nil, true)
	if changed == nil || !changed.RequireParameters.IsSet() || !changed.RequireParameters.Value {
		t.Fatalf("routed feature provider = %+v", changed)
	}
	explicit := RequireParameters(&schemas.OpenRouterProviderRouting{RequireParameters: schemas.Set(false)}, true)
	if explicit.RequireParameters.Value {
		t.Fatal("operator require_parameters false was overwritten")
	}
	hints := OpenRouterHints{
		Temperature: new(float64), TopP: new(float64), Stop: []string{"END"}, ParallelToolCalls: new(bool),
	}
	capability := &OpenRouterCapability{SupportedParameters: []string{"tools", "max_tokens"}}
	DropUnlistedHints(&hints, capability)
	if hints.Temperature != nil || hints.TopP != nil || hints.Stop != nil || hints.ParallelToolCalls != nil {
		t.Fatalf("unlisted hints survived: %+v", hints)
	}
	kept := OpenRouterHints{Temperature: new(float64), ParallelToolCalls: new(bool)}
	DropUnlistedHints(&kept, nil)
	if kept.Temperature == nil || kept.ParallelToolCalls == nil {
		t.Fatalf("hints without an entry were dropped: %+v", kept)
	}
	listed := OpenRouterHints{Temperature: new(float64), ParallelToolCalls: new(bool)}
	DropUnlistedHints(&listed, &OpenRouterCapability{
		SupportedParameters: []string{"temperature", "parallel_tool_calls"},
	})
	if listed.Temperature == nil || listed.ParallelToolCalls == nil {
		t.Fatalf("listed hints were dropped: %+v", listed)
	}
	assertOpenRouterRoutingMerge(t)
}

func assertOpenRouterRoutingMerge(t *testing.T) {
	t.Helper()
	routing := &schemas.OpenRouterRoutingConfig{
		Provider: &schemas.OpenRouterProviderRouting{
			Only: []string{"openai"}, Sort: schemas.Set("cost"), RequireParameters: schemas.Set(false),
			Quantizations: []string{"fp8"},
			MaxPrice:      &schemas.OpenRouterMaxPrice{Prompt: schemas.Set(1.0)},
		},
		ZDR: schemas.Set(true), DataCollection: schemas.Set("deny"),
	}
	req := OpenRouterRequest{
		Model: "openai/gpt-4o-mini", Prompt: "route",
		Config:         schemas.AIOpenRouterConfig{CacheControl: true, Routing: routing},
		Classification: leaf.DataClassificationInternal,
	}
	got, err := EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Provider map[string]json.RawMessage `json:"provider"`
	}
	if err = json.Unmarshal(got.Body, &body); err != nil {
		t.Fatal(err)
	}
	keys := []string{"only", "sort", "require_parameters", "quantizations", "max_price", "zdr", "data_collection"}
	for _, key := range keys {
		if _, ok := body.Provider[key]; !ok {
			t.Fatalf("provider field %q missing from %s", key, got.Body)
		}
	}
	req.Tools = []Tool{{Name: "read_file", Parameters: ToolSchema{Type: "object"}}}
	got, err = EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(got.Body, &body); err != nil {
		t.Fatal(err)
	}
	var require bool
	if err = json.Unmarshal(body.Provider["require_parameters"], &require); err != nil || require {
		t.Fatalf("operator require_parameters false changed: %v %v", require, err)
	}
}

func TestOpenRouterSessionKeyRules(t *testing.T) {
	one := strings.Repeat("a", 1)
	maxKey := strings.Repeat("b", OpenRouterSessionMaxChars)
	tooLong := strings.Repeat("c", OpenRouterSessionMaxChars+1)
	if got := SessionKey(one, nil); got != one {
		t.Fatalf("session key = %q, want %q", got, one)
	}
	if got := SessionKey(maxKey, &schemas.OpenRouterProviderRouting{}); got != maxKey {
		t.Fatalf("max session key = %q, want %q", got, maxKey)
	}
	for name, trace := range map[string]string{"absent": "", "too long": tooLong} {
		if got := SessionKey(trace, nil); got != "" {
			t.Fatalf("%s trace produced session key %q", name, got)
		}
	}
	if got := SessionKey(one, &schemas.OpenRouterProviderRouting{Order: []string{"OpenAI"}}); got != "" {
		t.Fatalf("provider order produced session key %q", got)
	}
}

func TestOpenRouterStructuredOutputRetryAndValidation(t *testing.T) {
	strict := json.RawMessage(`{"type":"object","properties":{"files":{"type":"array",` +
		`"items":{"type":"string"}},"count":{"type":"integer"}},"required":["files","count"],` +
		`"additionalProperties":false}`)
	plan := assertOpenRouterStructuredPlans(t, strict)
	assertOpenRouterStructuredValidation(t, strict, plan)
	assertOpenRouterStructuredRequest(t, strict)
	assertOpenRouterStructuredOptionalNulls(t)
	assertOpenRouterStructuredDefsStrict(t)
	assertOpenRouterStructuredConstraints(t)
	assertOpenRouterStructuredNumericEnumConst(t)
	assertOpenRouterStructuredSchemaRejections(t)
}

func assertOpenRouterStructuredOptionalNulls(t *testing.T) {
	t.Helper()
	assertOpenRouterOptionalNullStrips(t)
	assertOpenRouterLegalNullPreserves(t)
}

func assertOpenRouterOptionalNullStrips(t *testing.T) {
	t.Helper()
	schema := json.RawMessage(`{"type":"object","properties":{"a":{"type":"string"},` +
		`"b":{"type":"string"},"c":{"anyOf":[{"type":"string"},{"type":"null"}]}},` +
		`"required":["a","c"]}`)
	plan, err := PlanOpenRouterOutput(schema)
	if err != nil || plan.Mode != "json_schema" {
		t.Fatalf("optional-null schema plan = %+v, %v", plan, err)
	}
	result, err := CompleteOpenRouterStructuredOutput(OpenRouterResult{
		Content: `{"a":"x","b":null,"c":null}`, FinishReason: "stop",
	}, schema, plan)
	if err != nil {
		t.Fatalf("optional-null reply refused: %v", err)
	}
	var got map[string]any
	if err = json.Unmarshal([]byte(result.Content), &got); err != nil {
		t.Fatalf("normalized content = %q: %v", result.Content, err)
	}
	if _, hasB := got["b"]; hasB {
		t.Fatalf("introduced optional null was not stripped: %s", result.Content)
	}
	if _, hasC := got["c"]; !hasC || got["c"] != nil || got["a"] != "x" {
		t.Fatalf("legal fields changed: %s", result.Content)
	}
}

func assertOpenRouterLegalNullPreserves(t *testing.T) {
	t.Helper()
	legal := json.RawMessage(`{"type":"object","properties":{"enumValue":{"enum":["x",null]},` +
		`"constValue":{"const":null},"unionValue":{"type":["string","null"]},` +
		`"nested":{"$ref":"#/$defs/Nullable"},"choice":{"anyOf":[{"type":"null"},{"type":"string"}]}},` +
		`"$defs":{"Nullable":{"type":"object","properties":{"value":{"enum":["y",null]}}}}}`)
	legalPlan, err := PlanOpenRouterOutput(legal)
	if err != nil || legalPlan.Mode != "json_schema" {
		t.Fatalf("legal-null schema plan = %+v, %v", legalPlan, err)
	}
	legalResult, err := CompleteOpenRouterStructuredOutput(OpenRouterResult{
		Content: `{"enumValue":null,"constValue":null,"unionValue":null,` +
			`"nested":{"value":null},"choice":null}`,
		FinishReason: "stop",
	}, legal, legalPlan)
	if err != nil {
		t.Fatalf("legal null reply refused: %v", err)
	}
	var legalGot map[string]any
	if err = json.Unmarshal([]byte(legalResult.Content), &legalGot); err != nil {
		t.Fatalf("legal normalized content = %q: %v", legalResult.Content, err)
	}
	for _, key := range []string{"enumValue", "constValue", "unionValue", "choice"} {
		if value, present := legalGot[key]; !present || value != nil {
			t.Fatalf("legal null %s changed: %s", key, legalResult.Content)
		}
	}
}

func openRouterDefsTestSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"child":{"$ref":"#/$defs/Child"},` +
		`"choice":{"anyOf":[{"type":"object","properties":{"kind":{"const":"a"},"note":{"type":"string"}},` +
		`"required":["kind"]},{"type":"object","properties":{"kind":{"const":"b"},"count":{"type":"number"}},` +
		`"required":["kind"]}]}},"required":["child","choice"],"$defs":{"Child":{"type":"object",` +
		`"properties":{"title":{"type":"string"},"optional":{"type":"string"}},"required":["title"]}}}`)
}

func assertOpenRouterStructuredDefsStrict(t *testing.T) {
	t.Helper()
	schema := openRouterDefsTestSchema()
	plan, err := PlanOpenRouterOutput(schema)
	if err != nil || plan.Mode != "json_schema" {
		t.Fatalf("defs schema plan = %+v, %v", plan, err)
	}
	assertOpenRouterDefsStrictSchema(t, plan)
	assertOpenRouterDefsStripsNulls(t, schema, plan)
	assertOpenRouterDefsNonStrictPlan(t)
}

func assertOpenRouterDefsStrictSchema(t *testing.T, plan OpenRouterStructuredPlan) {
	t.Helper()
	strict := openRouterStrictSchema(t, plan)
	defs, ok := strict["$defs"].(map[string]any)
	if !ok {
		t.Fatalf("strict schema lost $defs: %v", strict)
	}
	child, ok := defs["Child"].(map[string]any)
	if !ok {
		t.Fatalf("strict schema lost Child: %v", defs)
	}
	if allowed, isBool := child["additionalProperties"].(bool); !isBool || allowed {
		t.Fatalf("strict $defs Child did not close additionalProperties: %v", child)
	}
	required, ok := child["required"].([]any)
	if !ok || len(required) != 2 || !slicesContainAny(required, "title") || !slicesContainAny(required, "optional") {
		t.Fatalf("strict $defs Child required = %v", child["required"])
	}
	props, ok := child["properties"].(map[string]any)
	if !ok {
		t.Fatalf("strict $defs Child lacks properties: %v", child)
	}
	optional, _ := props["optional"].(map[string]any)
	if _, wrapped := optional["anyOf"]; !wrapped {
		t.Fatalf("strict $defs optional property was not made nullable: %v", props)
	}
}

func assertOpenRouterDefsStripsNulls(t *testing.T, schema json.RawMessage, plan OpenRouterStructuredPlan) {
	t.Helper()
	result, err := CompleteOpenRouterStructuredOutput(OpenRouterResult{
		Content:      `{"child":{"title":"t","optional":null},"choice":{"kind":"a","note":null}}`,
		FinishReason: "stop",
	}, schema, plan)
	if err != nil {
		t.Fatalf("refs/anyOf optional-null reply refused: %v", err)
	}
	var got struct {
		Child  map[string]any `json:"child"`
		Choice map[string]any `json:"choice"`
	}
	if err = json.Unmarshal([]byte(result.Content), &got); err != nil {
		t.Fatalf("refs normalized content = %q: %v", result.Content, err)
	}
	if _, present := got.Child["optional"]; present {
		t.Fatalf("optional child null was not stripped: %s", result.Content)
	}
	if _, present := got.Choice["note"]; present {
		t.Fatalf("optional anyOf branch null was not stripped: %s", result.Content)
	}
}

func assertOpenRouterDefsNonStrictPlan(t *testing.T) {
	t.Helper()
	for _, raw := range []string{
		`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],` +
			`"$defs":{"Record":{"type":"object","additionalProperties":{"type":"string"}}}}`,
		`{"$ref":"#/$defs/Record","$defs":{"Record":{"type":"object",` +
			`"additionalProperties":{"type":"string"}}}}`,
	} {
		nestedPlan, err := PlanOpenRouterOutput(json.RawMessage(raw))
		if err != nil || nestedPlan.Mode != "json_object" ||
			nestedPlan.Reason != "schema_not_strict_representable" {
			t.Fatalf("non-strict $defs schema plan = %+v, %v", nestedPlan, err)
		}
	}
}

func slicesContainAny(values []any, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func openRouterStrictSchema(t *testing.T, plan OpenRouterStructuredPlan) map[string]any {
	t.Helper()
	var format struct {
		Type       string `json:"type"`
		JSONSchema struct {
			Strict bool           `json:"strict"`
			Schema map[string]any `json:"schema"`
		} `json:"json_schema"`
	}
	if err := json.Unmarshal(plan.ResponseFormat, &format); err != nil {
		t.Fatalf("response format = %s: %v", plan.ResponseFormat, err)
	}
	if format.Type != "json_schema" || !format.JSONSchema.Strict || format.JSONSchema.Schema == nil {
		t.Fatalf("response format is not strict json_schema: %s", plan.ResponseFormat)
	}
	return format.JSONSchema.Schema
}

func assertOpenRouterStructuredConstraints(t *testing.T) {
	t.Helper()
	schema := json.RawMessage(`{"type":"object","properties":{` +
		`"min":{"type":"number","minimum":0},"max":{"type":"number","maximum":10},` +
		`"exMin":{"type":"number","exclusiveMinimum":0},"exMax":{"type":"number","exclusiveMaximum":10},` +
		`"mult":{"type":"number","multipleOf":0.1},` +
		`"steps":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":2}},` +
		`"required":["min","max","exMin","exMax","mult","steps"]}`)
	plan, err := PlanOpenRouterOutput(schema)
	if err != nil || plan.Mode != "json_schema" {
		t.Fatalf("constraint schema plan = %+v, %v", plan, err)
	}
	valid := `{"min":0,"max":10,"exMin":0.1,"exMax":9.9,"mult":0.3,"steps":["a"]}`
	if _, err := CompleteOpenRouterStructuredOutput(OpenRouterResult{
		Content: valid, FinishReason: "stop",
	}, schema, plan); err != nil {
		t.Fatalf("valid constrained content %s refused: %v", valid, err)
	}
	invalid := map[string]string{
		"minimum":           `{"min":-0.1,"max":10,"exMin":0.1,"exMax":9.9,"mult":0.3,"steps":["a"]}`,
		"maximum":           `{"min":0,"max":10.1,"exMin":0.1,"exMax":9.9,"mult":0.3,"steps":["a"]}`,
		"exclusive minimum": `{"min":0,"max":10,"exMin":0,"exMax":9.9,"mult":0.3,"steps":["a"]}`,
		"exclusive maximum": `{"min":0,"max":10,"exMin":0.1,"exMax":10,"mult":0.3,"steps":["a"]}`,
		"multiple of":       `{"min":0,"max":10,"exMin":0.1,"exMax":9.9,"mult":2.33,"steps":["a"]}`,
		"empty steps":       `{"min":0,"max":10,"exMin":0.1,"exMax":9.9,"mult":0.3,"steps":[]}`,
		"too many steps":    `{"min":0,"max":10,"exMin":0.1,"exMax":9.9,"mult":0.3,"steps":["a","b","c"]}`,
	}
	for name, content := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := CompleteOpenRouterStructuredOutput(OpenRouterResult{
				Content: content, FinishReason: "stop",
			}, schema, plan); !errors.Is(err, ErrCompatibleResponseInvalid) {
				t.Fatalf("invalid constrained content %s error = %v", content, err)
			}
		})
	}
}

func assertOpenRouterStructuredNumericEnumConst(t *testing.T) {
	t.Helper()
	schema := json.RawMessage(`{"type":"object","properties":{` +
		`"enumNumber":{"enum":[1,2]},"constNumber":{"const":3},` +
		`"zero":{"enum":[0]},"negative":{"const":-2},"fraction":{"enum":[1.5,2.5]},` +
		`"nestedEnum":{"enum":[{"a":[1,{"b":2}]}]},"nestedConst":{"const":[0,-1.5,{"k":4}]},` +
		`"label":{"enum":["one","two"]},"flag":{"const":true}},` +
		`"required":["enumNumber","constNumber","zero","negative","fraction",` +
		`"nestedEnum","nestedConst","label","flag"]}`)
	plan, err := PlanOpenRouterOutput(schema)
	if err != nil || plan.Mode != "json_schema" {
		t.Fatalf("numeric enum/const schema plan = %+v, %v", plan, err)
	}
	valid := map[string]string{
		"values": `{"enumNumber":1,"constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},` +
			`"nestedConst":[0,-1.5,{"k":4}],"label":"one","flag":true}`,
		"numeric lexical forms": `{"enumNumber":2.0,"constNumber":3.0,"zero":0e0,` +
			`"negative":-2.0,"fraction":1.50,"nestedEnum":{"a":[1.0,{"b":2.0}]},` +
			`"nestedConst":[0.0,-1.5,{"k":4.0}],"label":"two","flag":true}`,
	}
	for name, content := range valid {
		t.Run("valid "+name, func(t *testing.T) {
			result, err := CompleteOpenRouterStructuredOutput(OpenRouterResult{
				Content: content, FinishReason: "stop",
			}, schema, plan)
			if err != nil {
				t.Fatalf("valid numeric enum/const content %s refused: %v", content, err)
			}
			if result.Content != content {
				t.Fatalf("normalized content = %q, want %q", result.Content, content)
			}
		})
	}
	invalid := map[string]string{
		"enum mismatch": `{"enumNumber":3,"constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":true}`,
		"const mismatch": `{"enumNumber":1,"constNumber":4,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":true}`,
		"zero mismatch": `{"enumNumber":1,"constNumber":3,"zero":1,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":true}`,
		"negative mismatch": `{"enumNumber":1,"constNumber":3,"zero":0,"negative":2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":true}`,
		"fraction mismatch": `{"enumNumber":1,"constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.6,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":true}`,
		"nested enum mismatch": `{"enumNumber":1,"constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":3}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":true}`,
		"nested const mismatch": `{"enumNumber":1,"constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":5}],` +
			`"label":"one","flag":true}`,
		"numeric enum as string": `{"enumNumber":"1","constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":true}`,
		"numeric const as string": `{"enumNumber":1,"constNumber":"3","zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":true}`,
		"nested number as string": `{"enumNumber":1,"constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":"4"}],` +
			`"label":"one","flag":true}`,
		"string enum mismatch": `{"enumNumber":1,"constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"three","flag":true}`,
		"boolean const mismatch": `{"enumNumber":1,"constNumber":3,"zero":0,"negative":-2,` +
			`"fraction":1.5,"nestedEnum":{"a":[1,{"b":2}]},"nestedConst":[0,-1.5,{"k":4}],` +
			`"label":"one","flag":false}`,
	}
	for name, content := range invalid {
		t.Run("invalid "+name, func(t *testing.T) {
			if _, err := CompleteOpenRouterStructuredOutput(OpenRouterResult{
				Content: content, FinishReason: "stop",
			}, schema, plan); !errors.Is(err, ErrCompatibleResponseInvalid) {
				t.Fatalf("invalid numeric enum/const content %s error = %v", content, err)
			}
		})
	}
}

func assertOpenRouterStructuredSchemaRejections(t *testing.T) {
	t.Helper()
	cases := map[string]string{
		"malformed required":       `{"type":"object","properties":{"a":{"type":"string"}},"required":"a"}`,
		"malformed nested require": `{"type":"object","properties":{"a":{"type":"object","required":1}}}`,
		"malformed defs":           `{"type":"object","$defs":[]}`,
		"malformed nested defs":    `{"type":"object","properties":{"a":{"type":"object","$defs":"none"}}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := PlanOpenRouterOutput(json.RawMessage(raw)); !errors.Is(err, ErrCompatibleResponseInvalid) {
				t.Fatalf("PlanOpenRouterOutput(%s) error = %v", name, err)
			}
		})
	}
}

func assertOpenRouterStructuredPlans(t *testing.T, strict json.RawMessage) OpenRouterStructuredPlan {
	t.Helper()
	plan, err := PlanOpenRouterOutput(strict)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != "json_schema" || plan.Reason != "" ||
		!strings.Contains(string(plan.ResponseFormat), `"strict":true`) {
		t.Fatalf("strict plan = %+v", plan)
	}
	record := json.RawMessage(`{"type":"object","additionalProperties":{"type":"string"}}`)
	fallbackPlan, err := PlanOpenRouterOutput(record)
	if err != nil {
		t.Fatal(err)
	}
	if fallbackPlan.Mode != "json_object" || fallbackPlan.Reason != "schema_not_strict_representable" ||
		fallbackPlan.PromptInstruction == "" {
		t.Fatalf("json_object plan = %+v", fallbackPlan)
	}
	prompt, err := ApplyJSONModeInstruction("list files", fallbackPlan.PromptInstruction)
	if err != nil || !strings.HasPrefix(prompt, "list files\n\n") {
		t.Fatalf("json mode prompt = %q, %v", prompt, err)
	}
	routePlan, err := PlanOpenRouterRouteFallback(strict)
	if err != nil || routePlan.Mode != "json_object" || routePlan.Reason != "route_refused_json_schema" {
		t.Fatalf("route fallback plan = %+v, %v", routePlan, err)
	}
	if _, err = PlanOpenRouterOutput(json.RawMessage(`{"type":"string","pattern":"^a"}`)); err == nil {
		t.Fatal("unsupported schema keyword accepted")
	}
	return plan
}

func assertOpenRouterStructuredValidation(
	t *testing.T, strict json.RawMessage, plan OpenRouterStructuredPlan,
) {
	t.Helper()
	result, err := CompleteOpenRouterStructuredOutput(
		OpenRouterResult{Content: `{"files":["a.txt"],"count":1}`, FinishReason: "stop"}, strict, plan)
	if err != nil || result.Content != `{"files":["a.txt"],"count":1}` {
		t.Fatalf("valid structured output = %+v, %v", result, err)
	}
	invalid := OpenRouterResult{Content: `{"files":"a.txt","count":"two"}`, FinishReason: "stop"}
	if _, err = CompleteOpenRouterStructuredOutput(
		invalid, strict, plan,
	); !errors.Is(err, ErrCompatibleResponseInvalid) {
		t.Fatalf("invalid structured output error = %v", err)
	}
	truncated := OpenRouterResult{Content: `{"files":["a`, FinishReason: "length"}
	if _, err = CompleteOpenRouterStructuredOutput(
		truncated, strict, plan,
	); !errors.Is(err, ErrCompatibleResponseInvalid) {
		t.Fatalf("truncated structured output error = %v", err)
	}
	toolResult, err := CompleteOpenRouterStructuredOutput(
		OpenRouterResult{Content: "", FinishReason: "tool_calls", ToolCalls: []ProviderToolCall{{ID: "c1"}}},
		strict, plan)
	if err != nil || len(toolResult.ToolCalls) != 1 {
		t.Fatalf("tool structured output = %+v, %v", toolResult, err)
	}
}

func assertOpenRouterStructuredRequest(t *testing.T, strict json.RawMessage) {
	t.Helper()
	req := OpenRouterRequest{
		Model: "openai/gpt-4o-mini", Prompt: "list files", JSONSchema: strict,
		Classification: leaf.DataClassificationInternal,
	}
	body, err := EncodeOpenRouterRequest(req)
	if err != nil || !strings.Contains(string(body.Body), `"response_format"`) ||
		!strings.Contains(string(body.Body), `"require_parameters":true`) {
		t.Fatalf("structured request body = %s, %v", body.Body, err)
	}
}

func TestOpenRouterReasoningShaping(t *testing.T) {
	efforts := &OpenRouterCapability{
		Reasoning: &OpenRouterReasoningCapability{SupportedEfforts: []string{"high", "low"}},
	}
	budget := &OpenRouterCapability{Reasoning: &OpenRouterReasoningCapability{SupportsMaxTokens: true}}
	mandatory := &OpenRouterCapability{Reasoning: &OpenRouterReasoningCapability{
		Mandatory: true, SupportedEfforts: []string{"max", "high", "low"},
	}}
	both := &OpenRouterCapability{Reasoning: &OpenRouterReasoningCapability{
		SupportedEfforts: []string{"high"}, SupportsMaxTokens: true,
	}}
	budgetValue := int64(512)
	thinkingOff, thinkingOn := false, true
	cases := []struct {
		name       string
		effort     string
		thinking   *bool
		budget     *int64
		capability *OpenRouterCapability
		want       *OpenRouterReasoningBody
	}{
		{"supported effort", "high", nil, nil, efforts, &OpenRouterReasoningBody{Effort: "high"}},
		{"unsupported effort", "medium", nil, nil, efforts, nil},
		{"supported budget", "", nil, &budgetValue, budget, &OpenRouterReasoningBody{MaxTokens: &budgetValue}},
		{"unsupported budget", "", nil, &budgetValue, efforts, nil},
		{"effort precedence", "high", &thinkingOff, &budgetValue, both, &OpenRouterReasoningBody{Effort: "high"}},
		{"mandatory thinking off", "", &thinkingOff, nil, mandatory, &OpenRouterReasoningBody{Effort: "low"}},
		{"thinking off enabled false", "", &thinkingOff, nil, efforts, &OpenRouterReasoningBody{Enabled: &thinkingOff}},
		{"thinking on sends nothing", "", &thinkingOn, nil, budget, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertReasoningBody(t, ReasoningFor(tc.effort, tc.thinking, tc.budget, tc.capability), tc.want)
		})
	}
}

func assertReasoningBody(t *testing.T, got, want *OpenRouterReasoningBody) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Fatalf("reasoning = %+v, want %+v", got, want)
		}
		return
	}
	if got.Effort != want.Effort || !equalTokenPointer(got.MaxTokens, want.MaxTokens) ||
		!equalBoolPointer(got.Enabled, want.Enabled) {
		t.Fatalf("reasoning = %+v, want %+v", got, want)
	}
}

func equalTokenPointer(left, right *int64) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func equalBoolPointer(left, right *bool) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func TestOpenRouterCacheBreakpointsByModel(t *testing.T) {
	cached := []string{
		"anthropic/claude-sonnet-4", "google/gemini-2.5-flash", "deepseek/deepseek-v3.2", "qwen/qwen3-max",
	}
	plain := []string{
		"qwen/qwen3.7-flash", "deepseek/deepseek-flash-latest", "openai/gpt-4o-mini", "vendor/unlisted-model",
	}
	for _, model := range cached {
		part, ok := ApplyCacheControl("Stable prompt prefix", model, true).([]OpenRouterCacheControlPart)
		if !ok || len(part) != 1 || part[0].Text != "Stable prompt prefix" ||
			part[0].CacheControl.Type != "ephemeral" {
			t.Fatalf("%s cache content = %#v", model, part)
		}
		if got := ApplyCacheControl("Stable prompt prefix", model, false); got != "Stable prompt prefix" {
			t.Fatalf("%s disabled cache content = %#v", model, got)
		}
	}
	for _, model := range plain {
		if got := ApplyCacheControl("Stable prompt prefix", model, true); got != "Stable prompt prefix" {
			t.Fatalf("%s unlisted cache content = %#v", model, got)
		}
	}
	fixture := loadOpenRouterFixture(t)
	byID := map[string]openRouterRequestCase{}
	for _, tc := range fixture.RequestCases {
		byID[tc.ID] = tc
	}
	cachedReq := requestFromFixture(t, byID["native-replay-cache"])
	cachedBody, err := EncodeOpenRouterRequest(cachedReq)
	if err != nil {
		t.Fatal(err)
	}
	cachedReq.Config.CacheControl = false
	plainBody, err := EncodeOpenRouterRequest(cachedReq)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cachedBody.Body), `"cache_control":{"type":"ephemeral"}`) ||
		strings.Contains(string(plainBody.Body), `"cache_control"`) {
		t.Fatalf("cache replay bodies differ unexpectedly: %s / %s", cachedBody.Body, plainBody.Body)
	}
}

func TestOpenRouterResponseScreeningRejectsHostileInput(t *testing.T) {
	assertRejected := func(t *testing.T, name string, raw []byte) {
		t.Helper()
		if _, _, err := DecodeOpenRouterResponse(
			raw, OpenRouterDefaultResponseBytes, "vendor/model",
		); !errors.Is(err, ErrCompatibleResponseInvalid) {
			t.Fatalf("%s: error = %v, want ErrCompatibleResponseInvalid", name, err)
		}
	}
	assertRejected(t, "invalid utf8",
		[]byte("{\"model\":\"vendor/model\",\"choices\":[{\"message\":{\"content\":\"\xff\"}}]}"))
	for _, tc := range openRouterHostileFieldCases() {
		t.Run(tc.name, func(t *testing.T) { assertRejected(t, tc.name, []byte(tc.raw)) })
	}
	assertRejected(t, "error in 200", []byte(`{"error":{"code":402,"message":"no credits"}}`))
	assertRejected(t, "finish reason error",
		[]byte(`{"model":"vendor/model","choices":[{"message":{"content":"x"},"finish_reason":"error"}]}`))
	assertRejected(t, "model mismatch",
		[]byte(`{"model":"other/model","choices":[{"message":{"content":"x"},"finish_reason":"stop"}]}`))
	cleaned := CleanOpenRouterUpstreamText("bad\x1b[31m\u202e"+strings.Repeat("A", 500), OpenRouterErrorFieldMaxChars)
	if strings.ContainsAny(cleaned, "\x1b\u202e") || len(cleaned) > OpenRouterErrorFieldMaxChars {
		t.Fatalf("cleaned text = %q", cleaned)
	}
	fixture := loadOpenRouterFixture(t)
	assertOpenRouterScreeningFixtureResponses(t, fixture)
	assertOpenRouterScreeningFixtureErrors(t, fixture)
}

func openRouterHostileFieldCases() []struct {
	name string
	raw  string
} {
	return []struct {
		name string
		raw  string
	}{
		{"content nul control", `{"model":"vendor/model","choices":[{"message":{"content":"a\u0000b"}}]}`},
		{"content bidi control", `{"model":"vendor/model","choices":[{"message":{"content":"a\u202eb"}}]}`},
		{"reasoning content bidi", `{"model":"vendor/model","choices":[{"message":{"content":"ok",` +
			`"reasoning_content":"a\u202eb"},"finish_reason":"stop"}]}`},
		{"finish reason control", `{"model":"vendor/model","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop\u001b[31m"}]}`},
		{"native finish reason bidi", `{"model":"vendor/model","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop","native_finish_reason":"moderation\u202e"}]}`},
		{"tool call id control", `{"model":"vendor/model","choices":[{"message":{"content":"ok",` +
			`"tool_calls":[{"id":"call\u0000_1","type":"function",` +
			`"function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},` +
			`"finish_reason":"tool_calls"}]}`},
		{"tool call name bidi", `{"model":"vendor/model","choices":[{"message":{"content":"ok",` +
			`"tool_calls":[{"id":"call_1","type":"function",` +
			`"function":{"name":"read\u202e_file","arguments":"{\"path\":\"a.txt\"}"}}]},` +
			`"finish_reason":"tool_calls"}]}`},
		{"tool call arguments control", `{"model":"vendor/model","choices":[{"message":{"content":"ok",` +
			`"tool_calls":[{"id":"call_1","type":"function",` +
			`"function":{"name":"read_file","arguments":"{\"path\":\"a\\u001b[31m.txt\"}"}}]},` +
			`"finish_reason":"tool_calls"}]}`},
		{"tool call input key bidi", `{"model":"vendor/model","choices":[{"message":{"content":"ok",` +
			`"tool_calls":[{"id":"call_1","type":"function",` +
			`"function":{"name":"read_file","arguments":"{\"pa\\u202eth\":\"a.txt\"}"}}]},` +
			`"finish_reason":"tool_calls"}]}`},
		{"raw tool call extra control", `{"model":"vendor/model","choices":[{"message":{"content":"ok",` +
			`"tool_calls":[{"id":"call_1","type":"function","audit":"notice\u001b[31m",` +
			`"function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},` +
			`"finish_reason":"tool_calls"}]}`},
		{"reasoning details control", `{"model":"vendor/model","choices":[{"message":{"content":"ok",` +
			`"reasoning_details":[{"type":"reasoning.text","text":"think\u001b[31m"}]},` +
			`"finish_reason":"stop"}]}`},
		{"reasoning details key bidi", `{"model":"vendor/model","choices":[{"message":{"content":"ok",` +
			`"reasoning_details":[{"type":"reasoning.text","text":"think","sig\u202e":"x"}]},` +
			`"finish_reason":"stop"}]}`},
	}
}

func assertOpenRouterScreeningFixtureResponses(t *testing.T, fixture openRouterFixture) {
	t.Helper()
	for _, tc := range fixture.ResponseCases {
		if tc.ID != "reflected-secret-response" {
			continue
		}
		result, _, err := DecodeOpenRouterResponse([]byte(tc.Raw), tc.MaxBytes, tc.ConfiguredModel)
		if err != nil {
			t.Fatalf("reflected-secret response should decode for transport screening: %v", err)
		}
		assertOpenRouterReflectedSecretDecoded(t, result)
	}
}

func assertOpenRouterScreeningFixtureErrors(t *testing.T, fixture openRouterFixture) {
	t.Helper()
	for _, tc := range fixture.ErrorCases {
		switch tc.ID {
		case "400-hostile-message-and-raw":
			failure := DecodeOpenRouterError(tc.Status, 0, []byte(tc.Body))
			if strings.Contains(failure.Message, "RAW-UPSTREAM-PAYLOAD-SENTINEL") ||
				strings.Contains(failure.Message, "FLAGGED-USER-INPUT-SENTINEL") ||
				strings.Contains(failure.Message, strings.Repeat("A", OpenRouterErrorFieldMaxChars+1)) {
				t.Fatalf("hostile error message leaked or exceeded cap: %q", failure.Message)
			}
		case "400-reflected-secret-message":
			failure := DecodeOpenRouterError(tc.Status, 0, []byte(tc.Body))
			if !strings.Contains(failure.Message, openRouterReflectedSecretSentinel) {
				t.Fatalf("reflected-secret error message was dropped: %q", failure.Message)
			}
		}
	}
}

const openRouterReflectedSecretSentinel = "REFLECTED-SECRET-SENTINEL-272"

func assertOpenRouterReflectedSecretDecoded(t *testing.T, result OpenRouterResult) {
	t.Helper()
	input, err := json.Marshal(result.ToolCalls)
	if err != nil {
		t.Fatal(err)
	}
	if result.ReasoningContent == nil || len(result.ReasoningDetails) == 0 || len(result.ToolCalls) == 0 {
		t.Fatalf("reflected-secret response fields are missing: %+v", result)
	}
	for _, field := range []string{
		result.Model, result.Content, *result.ReasoningContent,
		string(result.ReasoningDetails[0]), string(input),
	} {
		if !strings.Contains(field, openRouterReflectedSecretSentinel) {
			t.Fatalf("reflected secret missing from decoded field %q", field)
		}
	}
}

type openRouterFailureExpectation struct {
	class      OpenRouterFailureClass
	reason     leaf.ProviderReason
	retryable  bool
	retryAfter time.Duration
}

func openRouterFailureExpectations() map[string]openRouterFailureExpectation {
	const default429 = 60 * time.Second
	return map[string]openRouterFailureExpectation{
		"400-bad-request":               {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false, 0},
		"401-unauthorized":              {OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, false, 0},
		"402-payment-required":          {OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, false, 0},
		"403-guardrail-reasons":         {OpenRouterFailureNotCounted, leaf.ProviderModerationBlocked, false, 0},
		"403-guardrail-flagged-input":   {OpenRouterFailureNotCounted, leaf.ProviderModerationBlocked, false, 0},
		"403-guardrail-patterns":        {OpenRouterFailureNotCounted, leaf.ProviderModerationBlocked, false, 0},
		"403-billing-limit-source":      {OpenRouterFailureOpenNow, leaf.ProviderBillingFailed, false, 0},
		"403-auth-other":                {OpenRouterFailureOpenNow, leaf.ProviderAuthFailed, false, 0},
		"404-routing-message":           {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false, 0},
		"404-routing-marker":            {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false, 0},
		"404-other":                     {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false, 0},
		"408-timeout":                   {OpenRouterFailureCountedFailure, leaf.ProviderErrorReason, true, 0},
		"413-too-large":                 {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false, 0},
		"429-plain-retry-after-seconds": {OpenRouterFailureCooldown, leaf.ProviderErrorReason, true, 2 * time.Second},
		"429-plain-retry-after-capped": {
			OpenRouterFailureCooldown, leaf.ProviderErrorReason, true, 3600 * time.Second,
		},
		"429-plain-retry-after-invalid": {OpenRouterFailureCooldown, leaf.ProviderErrorReason, true, default429},
		"429-plain-absent":              {OpenRouterFailureCooldown, leaf.ProviderErrorReason, true, default429},
		"500-server":                    {OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, false, 0},
		"502-bad-gateway":               {OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, false, 0},
		"503-routing-refusal-message":   {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, true, 0},
		"503-routing-refusal-marker":    {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, true, 0},
		"503-generic":                   {OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, false, 0},
		"504-gateway-timeout":           {OpenRouterFailureCountedFailure, leaf.ProviderOutcomeUnknown, false, 0},
		"400-hostile-message-and-raw":   {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false, 0},
		"400-reflected-secret-message":  {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false, 0},
		"400-non-json-body":             {OpenRouterFailureNotCounted, leaf.ProviderErrorReason, false, 0},
	}
}

func TestOpenRouterErrorEnvelopeStatusMatrix(t *testing.T) {
	expectations := openRouterFailureExpectations()
	fixture := loadOpenRouterFixture(t)
	if len(fixture.ErrorCases) != len(expectations) {
		t.Fatalf("error cases = %d, expectations = %d", len(fixture.ErrorCases), len(expectations))
	}
	for _, tc := range fixture.ErrorCases {
		t.Run(tc.ID, func(t *testing.T) {
			want, ok := expectations[tc.ID]
			if !ok {
				t.Fatalf("no expectation for %s", tc.ID)
			}
			assertOpenRouterErrorCase(t, tc, want)
		})
	}
	failure := DecodeOpenRouterError(400, 0, []byte(fixture.ErrorCases[0].Body))
	if failure.Message != "HTTP 400 invalid_request: bad" {
		t.Fatalf("message = %q", failure.Message)
	}
}

func assertOpenRouterErrorCase(
	t *testing.T, tc openRouterErrorCase, want openRouterFailureExpectation,
) {
	t.Helper()
	got := DecodeOpenRouterError(tc.Status, fixtureRetryAfter(tc.Headers["Retry-After"]), []byte(tc.Body))
	if got.Class != want.class || got.Reason != want.reason || got.Retryable != want.retryable ||
		got.RetryAfter != want.retryAfter {
		t.Fatalf("failure = %+v, want %+v", got, want)
	}
	if strings.Contains(got.Message, "RAW-UPSTREAM-PAYLOAD-SENTINEL") ||
		strings.Contains(got.Message, "FLAGGED-USER-INPUT-SENTINEL") ||
		strings.Contains(got.Message, "not-json") {
		t.Fatalf("message leaked raw input: %q", got.Message)
	}
}

func fixtureRetryAfter(raw string) time.Duration {
	switch raw {
	case "2":
		return 2 * time.Second
	case "999999":
		return 999999 * time.Second
	default:
		return 0
	}
}

func TestOpenRouterCapabilityTableLookupAndDigest(t *testing.T) {
	fixture := loadCapabilitiesFixture(t)
	table := DefaultOpenRouterCapabilities()
	if len(fixture.Entries) == 0 {
		t.Fatal("capability fixture is empty")
	}
	for _, want := range fixture.Entries {
		got, ok := table.Lookup(want.ID)
		if !ok {
			t.Fatalf("%s missing from the capability table", want.ID)
		}
		if got.ContextLength != want.ContextLength || got.Tokenizer != want.Tokenizer ||
			strings.Join(got.SupportedParameters, ",") != strings.Join(want.SupportedParameters, ",") {
			t.Fatalf("%s capability = %+v, want %+v", want.ID, got, want)
		}
		assertCapabilityReasoning(t, want, got)
		assertCapabilityPricing(t, want, got)
	}
	if _, ok := table.Lookup("nobody/no-such-model"); ok {
		t.Fatal("unknown model found in the capability table")
	}
	if got := (OpenRouterCapability{Tokenizer: "GPT"}).EstimatorModel("vendor/model"); got != "gpt-4o" {
		t.Fatalf("GPT estimator = %q", got)
	}
	if got := (OpenRouterCapability{Tokenizer: "Claude"}).EstimatorModel("vendor/model"); got != "claude-sonnet-4" {
		t.Fatalf("Claude estimator = %q", got)
	}
	if got := (OpenRouterCapability{Tokenizer: "Gemini"}).EstimatorModel("vendor/model"); got != "gemini-2.5-flash" {
		t.Fatalf("Gemini estimator = %q", got)
	}
	if got := (OpenRouterCapability{Tokenizer: "Qwen"}).EstimatorModel("vendor/model"); got != "vendor/model" {
		t.Fatalf("unknown family estimator = %q", got)
	}
	tampered := cloneReferenceTree(t)
	capabilityPath := referenceFolder + "/openrouter_capabilities.json"
	tampered[capabilityPath].Data = append(tampered[capabilityPath].Data, ' ')
	if err := verifyReferenceManifest(tampered); err == nil {
		t.Fatal("tampered capability fixture passed manifest verification")
	}
}

func assertCapabilityReasoning(t *testing.T, want openRouterCapabilityFixture, got OpenRouterCapability) {
	t.Helper()
	if want.Reasoning == nil {
		if got.Reasoning != nil {
			t.Fatalf("%s reasoning = %+v, want nil", want.ID, got.Reasoning)
		}
		return
	}
	if got.Reasoning == nil || got.Reasoning.Mandatory != want.Reasoning.Mandatory ||
		got.Reasoning.DefaultEffort != want.Reasoning.DefaultEffort ||
		got.Reasoning.SupportsMaxTokens != want.Reasoning.SupportsMaxTokens ||
		strings.Join(got.Reasoning.SupportedEfforts, ",") != strings.Join(want.Reasoning.SupportedEfforts, ",") {
		t.Fatalf("%s reasoning = %+v, want %+v", want.ID, got.Reasoning, want.Reasoning)
	}
}

func assertCapabilityPricing(t *testing.T, want openRouterCapabilityFixture, got OpenRouterCapability) {
	t.Helper()
	wantInput, wantInputOK := parseCapabilityPrice(want.Pricing.PromptPerToken)
	wantOutput, wantOutputOK := parseCapabilityPrice(want.Pricing.CompletionPerToken)
	if (got.InputPerMtok != nil) != wantInputOK || (wantInputOK && *got.InputPerMtok != wantInput) {
		t.Fatalf("%s input price = %v, want %v (%v)", want.ID, got.InputPerMtok, wantInput, wantInputOK)
	}
	if (got.OutputPerMtok != nil) != wantOutputOK || (wantOutputOK && *got.OutputPerMtok != wantOutput) {
		t.Fatalf("%s output price = %v, want %v (%v)", want.ID, got.OutputPerMtok, wantOutput, wantOutputOK)
	}
}

func parseCapabilityPrice(raw string) (float64, bool) {
	if strings.TrimSpace(raw) == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false
	}
	return value * leaf.TokensPerMtok, true
}

func TestOpenRouterRouteNeverFetchesCatalog(t *testing.T) {
	first := DefaultOpenRouterCapabilities()
	second := DefaultOpenRouterCapabilities()
	for _, model := range []string{"openai/gpt-4o-mini", "qwen/qwen3.7-flash", "nvidia/switchyard"} {
		a, okA := first.Lookup(model)
		b, okB := second.Lookup(model)
		if !okA || !okB || a.ID != b.ID || a.ContextLength != b.ContextLength {
			t.Fatalf("repeated lookup for %s = (%+v,%v) (%+v,%v)", model, a, okA, b, okB)
		}
	}
	if bytes.Contains(openRouterCapabilitiesJSON, []byte("capability_lookup")) {
		t.Fatal("embedded capability table names a lookup-failure event")
	}
	fixture := loadOpenRouterFixture(t)
	req := requestFromFixture(t, fixture.RequestCases[0])
	one, err := EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	two, err := EncodeOpenRouterRequest(req)
	if err != nil || !bytes.Equal(one.Body, two.Body) {
		t.Fatalf("repeated encode differed: %v", err)
	}
}

func TestOpenRouterPrivacyPlanForcedAndRefused(t *testing.T) {
	pin := &schemas.OpenRouterRoutingConfig{
		Provider: &schemas.OpenRouterProviderRouting{Only: []string{"openai"}},
	}
	assertOpenRouterPrivacyForced(t, pin)
	assertOpenRouterPrivacyConflicts(t, pin)
	assertOpenRouterPrivacyManaged(t, pin)
}

func assertOpenRouterPrivacyForced(t *testing.T, pin *schemas.OpenRouterRoutingConfig) {
	t.Helper()
	for _, classification := range []leaf.DataClassification{
		leaf.DataClassificationConfidential, leaf.DataClassificationRestricted,
	} {
		got, err := OpenRouterPrivacyPlan(schemas.AIOpenRouterConfig{Routing: pin}, classification, false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Provider == nil || !got.Provider.AllowFallbacks.IsSet() || got.Provider.AllowFallbacks.Value ||
			!got.ZDR.IsSet() || !got.ZDR.Value || !got.DataCollection.IsSet() || got.DataCollection.Value != "deny" {
			t.Fatalf("%s privacy plan = %+v", classification, got)
		}
		if len(got.Provider.Only) != 1 || got.Provider.Only[0] != "openai" {
			t.Fatalf("%s pin = %+v", classification, got.Provider)
		}
	}
}

func assertOpenRouterPrivacyConflicts(t *testing.T, pin *schemas.OpenRouterRoutingConfig) {
	t.Helper()
	conflicts := map[string]schemas.AIOpenRouterConfig{
		"missing pin": {Routing: &schemas.OpenRouterRoutingConfig{}},
		"both pins": {Routing: &schemas.OpenRouterRoutingConfig{
			Provider: &schemas.OpenRouterProviderRouting{
				Only: []string{"a"}, Order: []string{"a"},
			},
		}},
		"zdr conflict": {Routing: &schemas.OpenRouterRoutingConfig{
			Provider: &schemas.OpenRouterProviderRouting{Only: []string{"a"}}, ZDR: schemas.Set(false),
		}},
		"collection conflict": {Routing: &schemas.OpenRouterRoutingConfig{
			Provider:       &schemas.OpenRouterProviderRouting{Only: []string{"a"}},
			DataCollection: schemas.Set("allow"),
		}},
		"allow fallbacks conflict": {Routing: &schemas.OpenRouterRoutingConfig{
			Provider: &schemas.OpenRouterProviderRouting{
				Only: []string{"a"}, AllowFallbacks: schemas.Set(true),
			},
		}},
		"blank only": {Routing: &schemas.OpenRouterRoutingConfig{
			Provider: &schemas.OpenRouterProviderRouting{Only: []string{"  "}},
		}},
		"blank order": {Routing: &schemas.OpenRouterRoutingConfig{
			Provider: &schemas.OpenRouterProviderRouting{Order: []string{""}},
		}},
		"blank only entry": {Routing: &schemas.OpenRouterRoutingConfig{
			Provider: &schemas.OpenRouterProviderRouting{Only: []string{"openai", "\t"}},
		}},
		"blank ignore": {Routing: &schemas.OpenRouterRoutingConfig{
			Provider: &schemas.OpenRouterProviderRouting{
				Only: []string{"openai"}, Ignore: []string{"  "},
			},
		}},
	}
	for name, cfg := range conflicts {
		_, err := OpenRouterPrivacyPlan(cfg, leaf.DataClassificationRestricted, false)
		if !errors.Is(err, ErrOpenRouterPrivacyUnenforceable) {
			t.Fatalf("%s: error = %v", name, err)
		}
	}
	internal, err := OpenRouterPrivacyPlan(schemas.AIOpenRouterConfig{Routing: pin},
		leaf.DataClassificationInternal, false)
	if err != nil || internal.ZDR.IsSet() {
		t.Fatalf("internal plan = %+v, %v", internal, err)
	}
}

func assertOpenRouterPrivacyManaged(t *testing.T, _ *schemas.OpenRouterRoutingConfig) {
	t.Helper()
	managed := schemas.AIOpenRouterConfig{Routing: &schemas.OpenRouterRoutingConfig{
		Provider: &schemas.OpenRouterProviderRouting{Only: []string{"openai"}, Order: []string{"openai"}},
	}}
	if _, err := OpenRouterPrivacyPlan(managed, leaf.DataClassificationRestricted, true); err != nil {
		t.Fatalf("managed pin refused: %v", err)
	}
	managed.Routing.Provider.Ignore = []string{"other"}
	if _, err := OpenRouterPrivacyPlan(
		managed, leaf.DataClassificationRestricted, true,
	); !errors.Is(err, ErrOpenRouterPrivacyUnenforceable) {
		t.Fatalf("managed ignore error = %v", err)
	}
	blankManaged := map[string]*schemas.OpenRouterProviderRouting{
		"blank singleton":  {Only: []string{" "}, Order: []string{" "}},
		"blank order":      {Only: []string{"openai"}, Order: []string{""}},
		"whitespace order": {Only: []string{"openai"}, Order: []string{" openai "}},
		"multi only":       {Only: []string{"openai", "other"}, Order: []string{"openai"}},
	}
	for name, provider := range blankManaged {
		cfg := schemas.AIOpenRouterConfig{Routing: &schemas.OpenRouterRoutingConfig{Provider: provider}}
		if _, err := OpenRouterPrivacyPlan(
			cfg, leaf.DataClassificationRestricted, true,
		); !errors.Is(err, ErrOpenRouterPrivacyUnenforceable) {
			t.Fatalf("managed %s error = %v", name, err)
		}
	}
}

func TestOpenRouterPricingHelpers(t *testing.T) {
	claude := map[string]bool{
		"claude-sonnet-4-6":           false,
		"claude-sonnet-4-7":           true,
		"claude-opus-4-8":             true,
		"claude-sonnet-5":             true,
		"anthropic/claude-sonnet-5-5": true,
		"anthropic/claude-sonnet-4-6": false,
		"gpt-4o":                      false,
	}
	for model, want := range claude {
		if got := IsClaude47OrLater(model); got != want {
			t.Fatalf("IsClaude47OrLater(%q) = %v, want %v", model, got, want)
		}
	}
	nano, priced := EstimateOpenRouterCost("openai/gpt-4o-mini", 1000, 500)
	if !priced || nano <= 0 {
		t.Fatalf("default model estimate = (%d, %v)", nano, priced)
	}
	if _, priced = EstimateOpenRouterCost("anthropic/claude-sonnet-5", 1000, 500); priced {
		t.Fatal("absent Claude model was priced")
	}
	cost, priced := PriceOpenRouterUsage("openai/gpt-4o-mini", CompatibleChatUsage{
		PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1500,
	})
	if !priced || math.Abs(cost-0.00045) > 1e-12 {
		t.Fatalf("PriceOpenRouterUsage = (%v, %v)", cost, priced)
	}
	if _, priced = PriceOpenRouterUsage("nvidia/switchyard", CompatibleChatUsage{
		PromptTokens: 10, CompletionTokens: 10, TotalTokens: 20,
	}); priced {
		t.Fatal("unpriced model returned a price")
	}
	const deepSeekModel = "~deepseek/deepseek-flash-latest"
	if _, priced = PriceOpenRouterUsage(deepSeekModel, CompatibleChatUsage{
		CompletionTokens: maxCompatibleSafeInteger, TotalTokens: maxCompatibleSafeInteger,
	}); priced {
		t.Fatal("estimated cost above the nano-USD int64 bound was priced")
	}
	if deepSeekCost, deepSeekPriced := PriceOpenRouterUsage(deepSeekModel, CompatibleChatUsage{
		CompletionTokens: 1_000, TotalTokens: 1_000,
	}); !deepSeekPriced || math.Abs(deepSeekCost-0.001188) > 1e-12 {
		t.Fatalf("deepseek usage price = (%v, %v), want 0.001188", deepSeekCost, deepSeekPriced)
	}
	claudeCapability := OpenRouterCapability{
		InputPerMtok: new(float64(3)), OutputPerMtok: new(float64(15)),
	}
	withFactor, priced := EstimateOpenRouterCostForCapability("claude-sonnet-4-7", claudeCapability, 1000, 1000)
	if !priced {
		t.Fatal("synthetic Claude estimate was unpriced")
	}
	withoutFactor, _ := EstimateOpenRouterCostForCapability("claude-sonnet-4-6", claudeCapability, 1000, 1000)
	if withFactor <= withoutFactor {
		t.Fatalf("Claude 4.7 factor did not raise estimate: %d <= %d", withFactor, withoutFactor)
	}
}

func decodeTestConfig(t *testing.T, raw string) schemas.Config {
	t.Helper()
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg
}

//nolint:gocyclo // The test checks route resolution, base URL variants and the compatible override refusal.
func TestResolveOpenRouterRoutePinsOriginAndPath(t *testing.T) {
	t.Parallel()
	cfg := decodeTestConfig(t, "[system]\nroot=\"/w\"\n[ai]\nprovider=\"openrouter\"\n"+
		"[ai_openrouter]\napi_key_env=\"MY_OPENROUTER_KEY\"\nsite_name=\"Exaix Test\"\n"+
		"site_url=\"https://example.test\"\n")
	route, err := ResolveOpenRouterRoute(cfg, ProviderSelection{Provider: leaf.ProviderOpenRouter})
	if err != nil {
		t.Fatalf("ResolveOpenRouterRoute: %v", err)
	}
	if route.Kind != RouteKindOpenRouter || route.Profile != schemas.CompatibleProfileOpenRouter ||
		route.Origin != OpenRouterOrigin || route.Endpoint != OpenRouterOrigin+OpenRouterChatPath ||
		route.ProviderID != "openrouter-"+OpenRouterDefaultModel || route.Model != OpenRouterDefaultModel ||
		route.KeyEnv != "MY_OPENROUTER_KEY" || route.OpenRouterSiteName != "Exaix Test" ||
		route.OpenRouterSiteURL != "https://example.test" ||
		route.MaxResponseBytes != OpenRouterDefaultResponseBytes {
		t.Fatalf("resolved route = %+v", route)
	}
	for name, baseURL := range map[string]string{
		"http origin":      "http://openrouter.ai",
		"lookalike origin": "https://openrouter.ai.evil",
		"altered path":     "https://openrouter.ai/api/v1/other",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := "[system]\nroot=\"/w\"\n[ai]\nprovider=\"openrouter\"\nbase_url=\"" + baseURL + "\"\n"
			bad := decodeTestConfig(t, raw)
			got, err := ResolveOpenRouterRoute(bad, ProviderSelection{Provider: leaf.ProviderOpenRouter})
			if !errors.Is(err, ErrCompatibleProfileMismatch) || got != (CompatibleRoute{}) {
				t.Fatalf("base URL %q route = %+v, %v; want ErrCompatibleProfileMismatch", baseURL, got, err)
			}
		})
	}
	t.Run("compatible override rejected", func(t *testing.T) {
		t.Parallel()
		bad := decodeTestConfig(t, "[system]\nroot=\"/w\"\n[ai]\nprovider=\"openrouter\"\n"+
			"[ai.compatible]\nprofile=\"openai\"\n")
		got, err := ResolveOpenRouterRoute(bad, ProviderSelection{Provider: leaf.ProviderOpenRouter})
		if !errors.Is(err, ErrCompatibleProfileMismatch) || got != (CompatibleRoute{}) {
			t.Fatalf("compatible override route = %+v, %v", got, err)
		}
	})
}

//nolint:gocyclo // The test checks every pinned default, route plan target, selection and resolved route field.
func TestOpenRouterRouteDefaults(t *testing.T) {
	t.Parallel()
	if OpenRouterDefaultModel != "openai/gpt-4o-mini" || OpenRouterOrigin != "https://openrouter.ai" ||
		OpenRouterChatPath != "/api/v1/chat/completions" || OpenRouterDefaultTimeoutMs != 60_000 ||
		OpenRouterDefaultRetryMaxAttempts != 3 || OpenRouterDefaultRetryBackoffMs != 1_000 ||
		OpenRouterDefaultSiteName != "Exaix" || OpenRouterDefaultSiteURL != "https://exaix.dev" ||
		OpenRouterDefaultResponseBytes != 8<<20 {
		t.Fatal("OpenRouter defaults differ from the pinned values")
	}
	cfg := decodeTestConfig(t, "[system]\nroot=\"/w\"\n[ai]\nprovider=\"openrouter\"\n")
	plan, err := ResolveProviderRoutePlan(cfg, SelectionEnv{})
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	wantRouteID := RouteID{Provider: leaf.ProviderOpenRouter, Model: OpenRouterDefaultModel}
	if len(plan.Chain) != 1 || plan.Chain[0] != wantRouteID || plan.ActiveChain ||
		plan.Source != SelectionSourceConfig {
		t.Fatalf("route plan = %+v", plan)
	}
	target, ok := plan.Targets[wantRouteID]
	if !ok || target.Provider != leaf.ProviderOpenRouter || target.Model != OpenRouterDefaultModel ||
		target.OpenRouter.APIKeyEnv != "OPENROUTER_API_KEY" || target.OpenRouter.SiteName != "Exaix" ||
		target.OpenRouter.SiteURL != "https://exaix.dev" || !target.OpenRouter.CacheControl {
		t.Fatalf("route target = %+v, present=%t", target, ok)
	}
	selection := PrimarySelection(plan, cfg.AI, SelectionEnv{})
	if selection.Provider != leaf.ProviderOpenRouter || selection.Model != OpenRouterDefaultModel ||
		selection.ID != "openrouter-"+OpenRouterDefaultModel || selection.RouteID != wantRouteID ||
		selection.Source != SelectionSourceConfig || selection.FellBack {
		t.Fatalf("primary selection = %+v", selection)
	}
	route, err := ResolveRouteForSelection(cfg, plan, selection)
	if err != nil {
		t.Fatalf("ResolveRouteForSelection: %v", err)
	}
	if route.ProviderID != "openrouter-"+OpenRouterDefaultModel || route.Model != OpenRouterDefaultModel ||
		route.Origin != OpenRouterOrigin || route.Endpoint != OpenRouterOrigin+OpenRouterChatPath ||
		route.KeyEnv != "OPENROUTER_API_KEY" || route.OpenRouterSiteName != OpenRouterDefaultSiteName ||
		route.OpenRouterSiteURL != OpenRouterDefaultSiteURL ||
		route.MaxResponseBytes != OpenRouterDefaultResponseBytes {
		t.Fatalf("default route = %+v", route)
	}
}

func decodeOpenRouterTestBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func requireTestMap(t *testing.T, parent map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := parent[key].(map[string]any)
	if !ok {
		t.Fatalf("%s = %#v, want object", key, parent[key])
	}
	return value
}

func requireTestSlice(t *testing.T, parent map[string]any, key string) []any {
	t.Helper()
	value, ok := parent[key].([]any)
	if !ok {
		t.Fatalf("%s = %#v, want array", key, parent[key])
	}
	return value
}

func requireTestBool(t *testing.T, parent map[string]any, key string, want bool) {
	t.Helper()
	value, ok := parent[key].(bool)
	if !ok || value != want {
		t.Fatalf("%s = %#v, want %t", key, parent[key], want)
	}
}

func assertForcedPrivacyProvider(t *testing.T, provider map[string]any) {
	t.Helper()
	requireTestBool(t, provider, "zdr", true)
	if provider["data_collection"] != "deny" {
		t.Fatalf("data_collection = %#v, want deny", provider["data_collection"])
	}
	requireTestBool(t, provider, "allow_fallbacks", false)
}

func TestNoModelsArrayAndPrivacyForced(t *testing.T) {
	t.Parallel()
	for _, classification := range []leaf.DataClassification{
		leaf.DataClassificationConfidential, leaf.DataClassificationRestricted,
	} {
		t.Run(string(classification), func(t *testing.T) {
			t.Parallel()
			req := OpenRouterRequest{
				Model: OpenRouterDefaultModel, Prompt: "hello", MaxTokens: 100, TraceID: "trace-1",
				Config: schemas.AIOpenRouterConfig{
					CacheControl: true,
					Routing: &schemas.OpenRouterRoutingConfig{
						Provider: &schemas.OpenRouterProviderRouting{Only: []string{"openai"}},
					},
				},
				Classification: classification,
			}
			got, err := EncodeOpenRouterRequest(req)
			if err != nil {
				t.Fatalf("EncodeOpenRouterRequest: %v", err)
			}
			body := decodeOpenRouterTestBody(t, got.Body)
			if _, hasModels := body["models"]; hasModels || strings.Contains(string(got.Body), `"models"`) {
				t.Fatalf("OpenRouter body carries models: %s", got.Body)
			}
			provider := requireTestMap(t, body, "provider")
			assertForcedPrivacyProvider(t, provider)
			only := requireTestSlice(t, provider, "only")
			if len(only) != 1 || only[0] != "openai" {
				t.Fatalf("provider.only = %#v", only)
			}
		})
	}
}

//nolint:gocognit // The test checks the privacy forcing and refusal matrix through the codec.
func TestOpenRouterPrivacyForcedAtConfidentialAndRestricted(t *testing.T) {
	t.Parallel()
	for _, classification := range []leaf.DataClassification{
		leaf.DataClassificationConfidential, leaf.DataClassificationRestricted,
	} {
		for name, pin := range map[string]*schemas.OpenRouterProviderRouting{
			"only pin":  {Only: []string{"openai"}},
			"order pin": {Order: []string{"openai"}},
		} {
			t.Run(string(classification)+"/"+name, func(t *testing.T) {
				t.Parallel()
				req := OpenRouterRequest{
					Model: OpenRouterDefaultModel, Prompt: "hello", MaxTokens: 10,
					Config: schemas.AIOpenRouterConfig{
						Routing: &schemas.OpenRouterRoutingConfig{Provider: pin},
					},
					Classification: classification,
				}
				got, err := EncodeOpenRouterRequest(req)
				if err != nil {
					t.Fatalf("EncodeOpenRouterRequest: %v", err)
				}
				provider := requireTestMap(t, decodeOpenRouterTestBody(t, got.Body), "provider")
				assertForcedPrivacyProvider(t, provider)
				_, hasOnly := provider["only"]
				_, hasOrder := provider["order"]
				if hasOnly == hasOrder {
					t.Fatalf("provider pin must be only XOR order: %#v", provider)
				}
			})
		}
		t.Run(string(classification)+"/refusals", func(t *testing.T) {
			t.Parallel()
			refusals := map[string]*schemas.OpenRouterRoutingConfig{
				"missing pin": {},
				"both pins": {
					Provider: &schemas.OpenRouterProviderRouting{Only: []string{"a"}, Order: []string{"a"}},
				},
				"zdr conflict": {
					Provider: &schemas.OpenRouterProviderRouting{Only: []string{"a"}}, ZDR: schemas.Set(false),
				},
				"collection conflict": {
					Provider:       &schemas.OpenRouterProviderRouting{Only: []string{"a"}},
					DataCollection: schemas.Set("allow"),
				},
				"allow fallbacks conflict": {
					Provider: &schemas.OpenRouterProviderRouting{
						Only: []string{"a"}, AllowFallbacks: schemas.Set(true),
					},
				},
				"blank pin": {Provider: &schemas.OpenRouterProviderRouting{Only: []string{"  "}}},
			}
			for name, routing := range refusals {
				got, err := EncodeOpenRouterRequest(OpenRouterRequest{
					Model: OpenRouterDefaultModel, Prompt: "hello", MaxTokens: 10,
					Config: schemas.AIOpenRouterConfig{Routing: routing}, Classification: classification,
				})
				if !errors.Is(err, ErrOpenRouterPrivacyUnenforceable) || len(got.Body) != 0 {
					t.Fatalf("%s: got (%q, %v), want privacy refusal", name, got.Body, err)
				}
			}
		})
	}
	t.Run("internal keeps operator routing", func(t *testing.T) {
		t.Parallel()
		operator := &schemas.OpenRouterProviderRouting{Only: []string{"openai"}, Sort: schemas.Set("latency")}
		got, err := EncodeOpenRouterRequest(OpenRouterRequest{
			Model: OpenRouterDefaultModel, Prompt: "hello", MaxTokens: 10,
			Config:         schemesAIOpenRouterWithRouting(operator),
			Classification: leaf.DataClassificationInternal,
		})
		if err != nil {
			t.Fatalf("EncodeOpenRouterRequest: %v", err)
		}
		provider := requireTestMap(t, decodeOpenRouterTestBody(t, got.Body), "provider")
		for _, field := range []string{"zdr", "data_collection", "allow_fallbacks"} {
			if _, present := provider[field]; present {
				t.Fatalf("internal route got forced %s: %#v", field, provider)
			}
		}
		only := requireTestSlice(t, provider, "only")
		if len(only) != 1 || only[0] != "openai" {
			t.Fatalf("internal operator routing changed: %#v", provider)
		}
	})
}

func schemesAIOpenRouterWithRouting(provider *schemas.OpenRouterProviderRouting) schemas.AIOpenRouterConfig {
	return schemas.AIOpenRouterConfig{Routing: &schemas.OpenRouterRoutingConfig{Provider: provider}}
}

func TestOpenRouterPricingEstimateAndUnknownModel(t *testing.T) {
	t.Parallel()
	nano, priced := EstimateOpenRouterCost("openai/gpt-4o-mini", 1000, 500)
	if !priced || nano != 450_000 {
		t.Fatalf("EstimateOpenRouterCost = (%d, %t), want 450000 nano-USD", nano, priced)
	}
	for _, model := range []string{
		"vendor/unknown", "anthropic/claude-sonnet-5", "claude-sonnet-4-7", "nvidia/switchyard",
	} {
		value, ok := EstimateOpenRouterCost(model, 1000, 500)
		if ok || value != 0 {
			t.Fatalf("EstimateOpenRouterCost(%q) = (%d, %t), want unpriced", model, value, ok)
		}
	}
	if _, ok := PriceOpenRouterUsage("vendor/unknown", CompatibleChatUsage{
		PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15,
	}); ok {
		t.Fatal("unknown model returned a price")
	}
}

func openRouterCostTestFloat(t *testing.T, label string, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %v", label, want)
	}
	if math.Abs(*got-want) > 1e-12 {
		t.Fatalf("%s = %v, want %v", label, *got, want)
	}
}

//nolint:gocognit,gocyclo // The overlay matrix checks reported, estimated and unknown cost paths together.
func TestOpenRouterOverlayFallbackOnlyWithoutReportedCost(t *testing.T) {
	t.Parallel()
	const (
		staticModel  = "openai/gpt-4o-mini"
		reservedNUSD = int64(62_701)
		staticCost   = 0.00045
		reportedCost = 0.0123
	)
	reservedUSD := float64(reservedNUSD) / 1e9
	route := CompatibleRoute{ProviderID: "openrouter-" + staticModel, Model: staticModel}

	t.Run("absent cost uses static estimate", func(t *testing.T) {
		t.Parallel()
		raw := []byte(`{"model":"` + staticModel + `","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, staticModel)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		if reported == nil || reported.CreditsUSD != nil {
			t.Fatalf("reported cost = %+v, want absent credits", reported)
		}
		cost := ResolveOpenRouterUsageCost(staticModel, result.Usage, reported, reservedNUSD)
		if cost.CostSource != UsageCostSourceEstimated || cost.Status != "" {
			t.Fatalf("cost source/status = %q/%q, want estimated/empty", cost.CostSource, cost.Status)
		}
		openRouterCostTestFloat(t, "resolved cost usd", cost.CostUSD, staticCost)
		openRouterCostTestFloat(t, "resolved estimated usd", cost.EstimatedUSD, reservedUSD)
		openRouterCostTestFloat(t, "resolved delta usd", cost.DeltaUSD, staticCost-reservedUSD)
		payload := BuildOpenRouterUsage(route, CompatibleChatResult{Usage: result.Usage}, cost)
		if payload.Provider != route.ProviderID || payload.Model != staticModel ||
			payload.CostSource != UsageCostSourceEstimated || payload.CostStatus != "" {
			t.Fatalf("usage payload = %+v, want estimated static cost", payload)
		}
		openRouterCostTestFloat(t, "usage cost usd", payload.CostUSD, staticCost)
		openRouterCostTestFloat(t, "usage estimated usd", payload.EstimatedUSD, reservedUSD)
		openRouterCostTestFloat(t, "usage delta usd", payload.DeltaUSD, staticCost-reservedUSD)
		if payload.ReportedCreditsUSD != nil || payload.UpstreamInferenceCostUSD != nil ||
			payload.CacheDiscountUSD != nil {
			t.Fatalf("estimated usage carries reported fields: %+v", payload)
		}
	})

	t.Run("present cost never adds static estimate", func(t *testing.T) {
		t.Parallel()
		raw := []byte(`{"model":"` + staticModel + `","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,` +
			`"total_tokens":1500,"cost":0.0123}}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, staticModel)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		cost := ResolveOpenRouterUsageCost(staticModel, result.Usage, reported, reservedNUSD)
		if cost.CostSource != UsageCostSourceProviderReported || cost.Status != "" {
			t.Fatalf("cost source/status = %q/%q, want provider_reported/empty", cost.CostSource, cost.Status)
		}
		openRouterCostTestFloat(t, "reported cost usd", cost.CostUSD, reportedCost)
		openRouterCostTestFloat(t, "reported estimated usd", cost.EstimatedUSD, reservedUSD)
		openRouterCostTestFloat(t, "reported delta usd", cost.DeltaUSD, reportedCost-reservedUSD)
		payload := BuildOpenRouterUsage(route, CompatibleChatResult{Usage: result.Usage}, cost)
		if payload.CostSource != UsageCostSourceProviderReported {
			t.Fatalf("usage cost source = %q, want provider_reported", payload.CostSource)
		}
		openRouterCostTestFloat(t, "usage reported cost usd", payload.CostUSD, reportedCost)
		if payload.CostUSD != nil && math.Abs(*payload.CostUSD-(reportedCost+staticCost)) < 1e-9 {
			t.Fatalf("reported usage added the static estimate: %v", *payload.CostUSD)
		}
		openRouterCostTestFloat(t, "usage reported credits", payload.ReportedCreditsUSD, reportedCost)
		openRouterCostTestFloat(t, "usage estimated usd", payload.EstimatedUSD, reservedUSD)
		openRouterCostTestFloat(t, "usage delta usd", payload.DeltaUSD, reportedCost-reservedUSD)
	})

	t.Run("malformed cost after valid estimate is rejected", func(t *testing.T) {
		t.Parallel()
		raw := []byte(`{"model":"` + staticModel + `","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,` +
			`"total_tokens":1500,"cost":"0.0123"}}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, staticModel)
		if !errors.Is(err, ErrCompatibleResponseInvalid) {
			t.Fatalf("error = %v, want ErrCompatibleResponseInvalid", err)
		}
		if reported != nil || result.Usage.TotalTokens != 0 || result.Content != "" {
			t.Fatalf("malformed cost returned result=%+v reported=%+v", result, reported)
		}
	})

	t.Run("absent cost and absent price yields unknown", func(t *testing.T) {
		t.Parallel()
		const unknownModel = "vendor/model"
		raw := []byte(`{"model":"` + unknownModel + `","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":200,"total_tokens":300}}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, unknownModel)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		cost := ResolveOpenRouterUsageCost(unknownModel, result.Usage, reported, reservedNUSD)
		if cost.CostSource != UsageCostSourceUnknown || cost.Status != UsageCostSourceUnknown ||
			cost.CostUSD != nil || cost.DeltaUSD != nil {
			t.Fatalf("unknown cost = %+v, want nil cost and delta", cost)
		}
		openRouterCostTestFloat(t, "unknown estimated usd", cost.EstimatedUSD, reservedUSD)
		payload := BuildOpenRouterUsage(
			CompatibleRoute{ProviderID: "openrouter-" + unknownModel, Model: unknownModel},
			CompatibleChatResult{Usage: result.Usage}, cost,
		)
		if payload.CostUSD != nil || payload.CostSource != UsageCostSourceUnknown ||
			payload.CostStatus != UsageCostSourceUnknown || payload.DeltaUSD != nil {
			t.Fatalf("unknown usage = %+v, want unknown without cost", payload)
		}
		openRouterCostTestFloat(t, "unknown usage estimated usd", payload.EstimatedUSD, reservedUSD)
	})

	t.Run("max-safe completion tokens above nano-USD bound resolves unknown", func(t *testing.T) {
		t.Parallel()
		const deepSeekModel = "~deepseek/deepseek-flash-latest"
		tokens := strconv.FormatInt(maxCompatibleSafeInteger, 10)
		raw := []byte(`{"model":"` + deepSeekModel + `","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":` + tokens +
			`,"total_tokens":` + tokens + `}}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, deepSeekModel)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		if reported == nil || reported.CreditsUSD != nil {
			t.Fatalf("reported cost = %+v, want absent credits", reported)
		}
		if _, priced := PriceOpenRouterUsage(deepSeekModel, result.Usage); priced {
			t.Fatal("max-safe completion usage was priced above the nano-USD bound")
		}
		cost := ResolveOpenRouterUsageCost(deepSeekModel, result.Usage, reported, reservedNUSD)
		if cost.CostSource != UsageCostSourceUnknown || cost.Status != UsageCostSourceUnknown ||
			cost.CostUSD != nil || cost.DeltaUSD != nil {
			t.Fatalf("overflow estimated cost = %+v, want unknown without cost or delta", cost)
		}
		openRouterCostTestFloat(t, "overflow unknown estimated usd", cost.EstimatedUSD, reservedUSD)
		deepSeekRoute := CompatibleRoute{ProviderID: "openrouter-" + deepSeekModel, Model: deepSeekModel}
		payload := BuildOpenRouterUsage(
			deepSeekRoute, CompatibleChatResult{Usage: result.Usage}, cost,
		)
		if payload.CostUSD != nil || payload.CostSource != UsageCostSourceUnknown ||
			payload.CostStatus != UsageCostSourceUnknown || payload.DeltaUSD != nil {
			t.Fatalf("overflow usage = %+v, want consistent unknown without cost or delta", payload)
		}
	})
}

//nolint:gocognit,gocyclo // The validation matrix checks malformed cost inputs and boundary values together.
func TestOpenRouterCostValidation(t *testing.T) {
	t.Parallel()
	const model = "vendor/model"
	reply := func(usage string) []byte {
		return []byte(`{"model":"` + model + `","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop"}],"usage":` + usage + `}`)
	}
	validCost := func(cost string) []byte {
		return reply(`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"cost":` + cost + `}`)
	}
	cases := []struct {
		name    string
		raw     []byte
		wantErr bool
	}{
		{name: "zero cost is valid", raw: validCost("0")},
		{name: "negative cost rejected", raw: validCost("-0.1"), wantErr: true},
		{name: "nan cost rejected", raw: validCost("NaN"), wantErr: true},
		{name: "infinity cost rejected", raw: validCost("1e309"), wantErr: true},
		{name: "string cost rejected", raw: validCost(`"0.1"`), wantErr: true},
		{name: "object cost rejected", raw: validCost(`{"usd":0.1}`), wantErr: true},
		{name: "array cost rejected", raw: validCost(`[0.1]`), wantErr: true},
		{
			name: "missing total computes sum",
			raw:  reply(`{"prompt_tokens":100,"completion_tokens":200}`),
		},
		{
			name:    "mismatched total rejected",
			raw:     reply(`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":999}`),
			wantErr: true,
		},
		{
			name:    "invalid is_byok rejected",
			raw:     reply(`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"is_byok":"yes"}`),
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			result, reported, err := DecodeOpenRouterResponse(tc.raw, OpenRouterDefaultResponseBytes, model)
			if tc.wantErr {
				if !errors.Is(err, ErrCompatibleResponseInvalid) {
					t.Fatalf("error = %v, want ErrCompatibleResponseInvalid", err)
				}
				if result.Usage.TotalTokens != 0 || reported != nil {
					t.Fatalf("rejected response returned result=%+v reported=%+v", result, reported)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeOpenRouterResponse: %v", err)
			}
			if tc.name == "zero cost is valid" {
				if reported == nil || reported.CreditsUSD == nil || *reported.CreditsUSD != 0 {
					t.Fatalf("zero cost = %+v, want explicit zero", reported)
				}
				cost := ResolveOpenRouterUsageCost(model, result.Usage, reported, 1000)
				if cost.CostSource != UsageCostSourceProviderReported || cost.CostUSD == nil || *cost.CostUSD != 0 {
					t.Fatalf("zero resolved cost = %+v, want provider_reported zero", cost)
				}
				zero := 0.0
				openRouterCostTestFloat(t, "zero delta", cost.DeltaUSD, zero-0.000001)
			}
			if tc.name == "missing total computes sum" && result.Usage.TotalTokens != 300 {
				t.Fatalf("total = %d, want 300", result.Usage.TotalTokens)
			}
		})
	}
	t.Run("empty response model maps to configured model", func(t *testing.T) {
		t.Parallel()
		raw := []byte(`{"model":"","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
		result, _, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, model)
		if err != nil || result.Model != model {
			t.Fatalf("empty model decode = %q, %v, want %q", result.Model, err, model)
		}
	})
	t.Run("hostile finite costs above the nano-USD bound are rejected", func(t *testing.T) {
		t.Parallel()
		usages := []struct {
			name  string
			usage string
		}{
			{
				name:  "cost at 1e300",
				usage: `{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"cost":1e300}`,
			},
			{
				name: "cost just above nano-USD limit",
				usage: `{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,` +
					`"cost":9223372036.854776}`,
			},
			{
				name: "upstream inference cost at 1e300",
				usage: `{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,` +
					`"cost_details":{"upstream_inference_cost":1e300}}`,
			},
			{
				name: "upstream inference cost just above nano-USD limit",
				usage: `{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,` +
					`"cost_details":{"upstream_inference_cost":9223372036.854776}}`,
			},
			{
				name: "cache discount at 1e300",
				usage: `{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,` +
					`"cache_discount":1e300}`,
			},
			{
				name: "cache discount just above nano-USD limit",
				usage: `{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,` +
					`"cache_discount":9223372036.854776}`,
			},
		}
		for _, tc := range usages {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				result, reported, err := DecodeOpenRouterResponse(
					reply(tc.usage), OpenRouterDefaultResponseBytes, model,
				)
				if !errors.Is(err, ErrCompatibleResponseInvalid) {
					t.Fatalf("error = %v, want ErrCompatibleResponseInvalid", err)
				}
				if result.Usage.TotalTokens != 0 || reported != nil {
					t.Fatalf("rejected response returned result=%+v reported=%+v", result, reported)
				}
			})
		}
	})
	t.Run("largest convertible reported cost stays valid", func(t *testing.T) {
		t.Parallel()
		raw := reply(`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"cost":9223372036.854775,` +
			`"cost_details":{"upstream_inference_cost":9223372036.854775},"cache_discount":9223372036.854775}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, model)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		const boundaryCost = 9223372036.854775
		if reported == nil || reported.CreditsUSD == nil || *reported.CreditsUSD != boundaryCost {
			t.Fatalf("reported cost = %+v, want boundary value %v", reported, boundaryCost)
		}
		cost := ResolveOpenRouterUsageCost(model, result.Usage, reported, 1000)
		if cost.CostSource != UsageCostSourceProviderReported || cost.CostUSD == nil ||
			*cost.CostUSD != boundaryCost {
			t.Fatalf("boundary cost = %+v, want provider_reported %v", cost, boundaryCost)
		}
	})
	t.Run("direct invalid reported cost resolves unknown without the static estimate", func(t *testing.T) {
		t.Parallel()
		const (
			reservedNUSD = int64(75_000)
			staticModel  = "openai/gpt-4o-mini"
		)
		reservedUSD := float64(reservedNUSD) / 1e9
		usage := CompatibleChatUsage{PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1500}
		route := CompatibleRoute{ProviderID: "openrouter-" + staticModel, Model: staticModel}
		cases := []struct {
			name     string
			reported *ReportedCost
		}{
			{"negative credits", &ReportedCost{CreditsUSD: new(-0.1)}},
			{"NaN credits", &ReportedCost{CreditsUSD: new(math.NaN())}},
			{"infinite credits", &ReportedCost{CreditsUSD: new(math.Inf(1))}},
			{"overflowing credits", &ReportedCost{CreditsUSD: new(1e300)}},
			{"credits just above nano-USD limit", &ReportedCost{CreditsUSD: new(9223372036.854776)}},
			{"BYOK negative credits", &ReportedCost{CreditsUSD: new(-0.1), IsBYOK: true}},
			{"BYOK NaN credits", &ReportedCost{CreditsUSD: new(math.NaN()), IsBYOK: true}},
			{"BYOK infinite credits", &ReportedCost{CreditsUSD: new(math.Inf(1)), IsBYOK: true}},
			{"invalid upstream inference cost", &ReportedCost{
				CreditsUSD: new(0.01), UpstreamInferenceCostUSD: new(math.Inf(1)),
			}},
			{"invalid cache discount", &ReportedCost{
				CreditsUSD: new(0.01), CacheDiscountUSD: new(-0.01),
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				cost := ResolveOpenRouterUsageCost(staticModel, usage, tc.reported, reservedNUSD)
				if cost.CostSource != UsageCostSourceUnknown || cost.Status != UsageCostSourceUnknown ||
					cost.CostUSD != nil || cost.DeltaUSD != nil || cost.ReportedCreditsUSD != nil ||
					cost.UpstreamInferenceCostUSD != nil || cost.CacheDiscountUSD != nil {
					t.Fatalf("cost = %+v, want unknown without reported or static values", cost)
				}
				openRouterCostTestFloat(t, "unknown estimated usd", cost.EstimatedUSD, reservedUSD)
				payload := BuildOpenRouterUsage(
					route, CompatibleChatResult{Usage: usage}, cost,
				)
				if payload.CostUSD != nil || payload.CostSource != UsageCostSourceUnknown ||
					payload.CostStatus != UsageCostSourceUnknown || payload.DeltaUSD != nil ||
					payload.ReportedCreditsUSD != nil || payload.UpstreamInferenceCostUSD != nil ||
					payload.CacheDiscountUSD != nil {
					t.Fatalf("usage payload = %+v, want consistent unknown values", payload)
				}
				openRouterCostTestFloat(t, "usage unknown estimated usd", payload.EstimatedUSD, reservedUSD)
			})
		}
	})
	t.Run("absent cost stays distinct from explicit zero", func(t *testing.T) {
		t.Parallel()
		absent := reply(`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}`)
		zero := validCost("0")
		_, absentReported, err := DecodeOpenRouterResponse(absent, OpenRouterDefaultResponseBytes, model)
		if err != nil || absentReported == nil || absentReported.CreditsUSD != nil {
			t.Fatalf("absent cost = %+v, %v, want nil credits", absentReported, err)
		}
		result, zeroReported, err := DecodeOpenRouterResponse(zero, OpenRouterDefaultResponseBytes, model)
		if err != nil || zeroReported == nil || zeroReported.CreditsUSD == nil || *zeroReported.CreditsUSD != 0 {
			t.Fatalf("zero cost = %+v, %v, want pointer zero", zeroReported, err)
		}
		usage := CompatibleChatUsage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}
		absentCost := ResolveOpenRouterUsageCost(model, usage, absentReported, 1000)
		zeroCost := ResolveOpenRouterUsageCost(model, result.Usage, zeroReported, 1000)
		if absentCost.CostSource == zeroCost.CostSource || absentCost.CostUSD != nil || zeroCost.CostUSD == nil {
			t.Fatalf("absent=%+v zero=%+v, want distinct cost sources", absentCost, zeroCost)
		}
	})
}

//nolint:gocognit,gocyclo // The cost scope matrix checks vendor, own-key and malformed field cases together.
func TestOpenRouterCostScopesDoNotDoubleCount(t *testing.T) {
	t.Parallel()
	const model = "vendor/model"
	const reservedNUSD = int64(50_000)
	reservedUSD := float64(reservedNUSD) / 1e9
	route := CompatibleRoute{ProviderID: "openrouter-" + model, Model: model}
	reply := func(usage string) []byte {
		return []byte(`{"model":"` + model + `","choices":[{"message":{"content":"ok"},` +
			`"finish_reason":"stop"}],"usage":` + usage + `}`)
	}

	t.Run("vendor spend does not double count", func(t *testing.T) {
		t.Parallel()
		raw := reply(`{"prompt_tokens":100,"completion_tokens":50,"total_tokens":150,"cost":0.0123,` +
			`"is_byok":false,"cost_details":{"upstream_inference_cost":0.02},"cache_discount":0.001}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, model)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		openRouterCostTestFloat(t, "reported credits", reported.CreditsUSD, 0.0123)
		openRouterCostTestFloat(t, "reported upstream", reported.UpstreamInferenceCostUSD, 0.02)
		openRouterCostTestFloat(t, "reported cache discount", reported.CacheDiscountUSD, 0.001)
		cost := ResolveOpenRouterUsageCost(model, result.Usage, reported, reservedNUSD)
		if cost.CostSource != UsageCostSourceProviderReported || cost.Status != "" {
			t.Fatalf("cost = %+v, want provider_reported", cost)
		}
		openRouterCostTestFloat(t, "vendor cost usd", cost.CostUSD, 0.0123)
		openRouterCostTestFloat(t, "vendor reported credits", cost.ReportedCreditsUSD, 0.0123)
		openRouterCostTestFloat(t, "vendor upstream", cost.UpstreamInferenceCostUSD, 0.02)
		openRouterCostTestFloat(t, "vendor cache discount", cost.CacheDiscountUSD, 0.001)
		openRouterCostTestFloat(t, "vendor estimated", cost.EstimatedUSD, reservedUSD)
		payload := BuildOpenRouterUsage(route, CompatibleChatResult{Usage: result.Usage}, cost)
		openRouterCostTestFloat(t, "payload cost", payload.CostUSD, 0.0123)
		openRouterCostTestFloat(t, "payload reported credits", payload.ReportedCreditsUSD, 0.0123)
		if payload.CostSource != UsageCostSourceProviderReported || payload.CostStatus != "" {
			t.Fatalf("vendor payload source/status = %q/%q", payload.CostSource, payload.CostStatus)
		}
	})

	t.Run("own-key is partial without exact cost", func(t *testing.T) {
		t.Parallel()
		raw := reply(`{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.0002,` +
			`"is_byok":true,"cost_details":{"upstream_inference_cost":0.00021},"cache_discount":0.00003}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, model)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		if !reported.IsBYOK {
			t.Fatal("reported cost did not preserve is_byok")
		}
		cost := ResolveOpenRouterUsageCost(model, result.Usage, reported, reservedNUSD)
		if cost.CostSource != UsageCostSourcePartial || cost.Status != UsageCostSourcePartial ||
			cost.CostUSD != nil || cost.DeltaUSD != nil {
			t.Fatalf("own-key cost = %+v, want partial without cost or delta", cost)
		}
		openRouterCostTestFloat(t, "own-key reported credits", cost.ReportedCreditsUSD, 0.0002)
		openRouterCostTestFloat(t, "own-key upstream", cost.UpstreamInferenceCostUSD, 0.00021)
		openRouterCostTestFloat(t, "own-key cache discount", cost.CacheDiscountUSD, 0.00003)
		openRouterCostTestFloat(t, "own-key estimated", cost.EstimatedUSD, reservedUSD)
		payload := BuildOpenRouterUsage(route, CompatibleChatResult{Usage: result.Usage}, cost)
		if payload.CostUSD != nil || payload.CostSource != UsageCostSourcePartial ||
			payload.CostStatus != UsageCostSourcePartial || payload.DeltaUSD != nil {
			t.Fatalf("own-key payload = %+v, want partial without cost", payload)
		}
		openRouterCostTestFloat(t, "own-key payload credits", payload.ReportedCreditsUSD, 0.0002)
		openRouterCostTestFloat(t, "own-key payload upstream", payload.UpstreamInferenceCostUSD, 0.00021)
		openRouterCostTestFloat(t, "own-key payload cache discount", payload.CacheDiscountUSD, 0.00003)
	})

	t.Run("missing upstream and cache values stay absent", func(t *testing.T) {
		t.Parallel()
		raw := reply(`{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.0005}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, model)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		if reported.UpstreamInferenceCostUSD != nil || reported.CacheDiscountUSD != nil {
			t.Fatalf("missing reported values = %+v, want nil", reported)
		}
		cost := ResolveOpenRouterUsageCost(model, result.Usage, reported, reservedNUSD)
		openRouterCostTestFloat(t, "missing upstream cost usd", cost.CostUSD, 0.0005)
		if cost.UpstreamInferenceCostUSD != nil || cost.CacheDiscountUSD != nil ||
			cost.CostSource != UsageCostSourceProviderReported {
			t.Fatalf("missing upstream cost = %+v", cost)
		}
	})

	t.Run("zero cost stays zero", func(t *testing.T) {
		t.Parallel()
		raw := reply(`{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0}`)
		result, reported, err := DecodeOpenRouterResponse(raw, OpenRouterDefaultResponseBytes, model)
		if err != nil {
			t.Fatalf("DecodeOpenRouterResponse: %v", err)
		}
		cost := ResolveOpenRouterUsageCost(model, result.Usage, reported, reservedNUSD)
		if cost.CostSource != UsageCostSourceProviderReported || cost.CostUSD == nil || *cost.CostUSD != 0 {
			t.Fatalf("zero cost = %+v, want provider_reported zero", cost)
		}
		openRouterCostTestFloat(t, "zero delta", cost.DeltaUSD, -reservedUSD)
	})

	t.Run("malformed scoped cost fields are rejected", func(t *testing.T) {
		t.Parallel()
		usages := []string{
			`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,` +
				`"cost_details":{"upstream_inference_cost":-0.1}}`,
			`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,` +
				`"cost_details":{"upstream_inference_cost":"0.1"}}`,
			`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,` +
				`"cost_details":{"upstream_inference_prompt_cost":1e309}}`,
			`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"cost_details":[]}`,
			`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"cache_discount":-0.0001}`,
			`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"cache_discount":"0.1"}`,
			`{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"cost":-0.1}`,
		}
		for _, usage := range usages {
			if _, _, err := DecodeOpenRouterResponse(
				reply(usage), OpenRouterDefaultResponseBytes, model,
			); !errors.Is(err, ErrCompatibleResponseInvalid) {
				t.Fatalf("usage %s error = %v, want ErrCompatibleResponseInvalid", usage, err)
			}
		}
	})
}

func openRouterRoutingRefusalBody() []byte {
	return []byte(`{"error":{"code":404,"message":"No endpoints found that support the provided value.",` +
		`"metadata":{"failed_routing_step":"Filter by Parameters"}}}`)
}

func openRouterReplayTool(name string) Tool {
	return Tool{
		Name: name, Description: "Read a file.",
		Parameters: ToolSchema{
			Type:       "object",
			Properties: map[string]ToolParameterSchema{"path": {Type: "string"}},
			Required:   []string{"path"},
		},
	}
}

func decodeOpenRouterChatBody(t *testing.T, body CompatibleChatRequest) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(body.Body, &decoded); err != nil {
		t.Fatalf("decode body %s: %v", body.Body, err)
	}
	return decoded
}

func requireOpenRouterObject(t *testing.T, value any, label string) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s = %#v, want object", label, value)
	}
	return object
}

func requireOpenRouterArray(t *testing.T, value any, label string) []any {
	t.Helper()
	array, ok := value.([]any)
	if !ok {
		t.Fatalf("%s = %#v, want array", label, value)
	}
	return array
}

func requireOpenRouterText(t *testing.T, value any, label string) string {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("%s = %#v, want string", label, value)
	}
	return text
}

func openRouterReplayRound() ProviderToolRound {
	content := "Checking the file."
	return ProviderToolRound{
		Assistant: ProviderAssistantReplay{
			Provider:         string(leaf.ProviderOpenRouter),
			AssistantContent: &content,
			ReasoningContent: new("reasoning content must not replay"),
			ReasoningDetails: []json.RawMessage{
				json.RawMessage(`{"type":"reasoning.text","text":"details kept","signature":"sig-1"}`),
			},
			ToolCalls: []ProviderToolCall{{
				ID: "call_1", Name: "read_file", RawArguments: `{"path":"a.txt"}`,
			}},
		},
		Calls: []ProviderToolResultEntry{{
			ToolUseID: "call_1", Index: 0, ToolName: "read_file",
			ToolResultContent: json.RawMessage(`"BODY"`),
		}},
	}
}

//nolint:gocyclo // The replay test checks message order and every wire field together.
func TestOpenRouterRoundUsesKeptReplay(t *testing.T) {
	t.Parallel()
	round := openRouterReplayRound()
	req := OpenRouterRequest{
		Model: "openai/gpt-4o-mini", Prompt: "Plan.", Classification: leaf.DataClassificationInternal,
		Tools: []Tool{openRouterReplayTool("read_file")}, ToolChoice: "auto", DisableParallel: true,
		NativeConversation: &NativeConversation{
			InitialPrompt: "Plan.", Rounds: []ProviderToolRound{round}, RoundInstruction: "Continue.",
		},
	}
	first, err := EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if string(first.Body) != string(second.Body) || first.SHA256 != second.SHA256 {
		t.Fatalf("identical rounds differed: %s %s / %s", first.Body, first.SHA256, second.SHA256)
	}
	body := string(first.Body)
	if strings.Contains(body, "reasoning_content") || !strings.Contains(body, `"reasoning_details"`) ||
		!strings.Contains(body, `"tool_calls"`) {
		t.Fatalf("replay body = %s", body)
	}
	decoded := decodeOpenRouterChatBody(t, first)
	messages := requireOpenRouterArray(t, decoded["messages"], "messages")
	if len(messages) != 4 {
		t.Fatalf("messages = %#v", decoded["messages"])
	}
	roles := make([]string, 0, len(messages))
	for _, raw := range messages {
		message := requireOpenRouterObject(t, raw, "message")
		roles = append(roles, requireOpenRouterText(t, message["role"], "role"))
	}
	if strings.Join(roles, ",") != "user,assistant,tool,user" {
		t.Fatalf("roles = %v", roles)
	}
	toolMessage := requireOpenRouterObject(t, messages[2], "tool message")
	if toolMessage["tool_call_id"] != "call_1" || toolMessage["content"] != "BODY" {
		t.Fatalf("tool message = %#v", toolMessage)
	}
	if _, ok := decoded["tools"]; !ok {
		t.Fatalf("tools missing from %s", body)
	}
	if _, ok := decoded["tool_choice"]; !ok {
		t.Fatalf("tool_choice missing from %s", body)
	}
	if parallel, ok := decoded["parallel_tool_calls"].(bool); !ok || parallel {
		t.Fatalf("parallel_tool_calls = %#v, want false", decoded["parallel_tool_calls"])
	}
}

//nolint:gocognit,gocyclo // The retry matrix checks forced, auto, any and several-tool requests together.
func TestOpenRouterForcedToolChoiceAutoRetry(t *testing.T) {
	t.Parallel()
	single := OpenRouterRequest{
		Model: "openai/gpt-4o-mini", Prompt: "Read.", Classification: leaf.DataClassificationInternal,
		Tools: []Tool{openRouterReplayTool("read_file")}, ForcedToolName: "read_file",
	}
	initial, err := EncodeOpenRouterRequest(single)
	if err != nil {
		t.Fatal(err)
	}
	choice := decodeOpenRouterChatBody(t, initial)["tool_choice"]
	if function, ok := choice.(map[string]any); !ok || function["type"] != "function" {
		t.Fatalf("forced tool_choice = %#v", choice)
	}
	failure := DecodeOpenRouterError(404, 0, openRouterRoutingRefusalBody())
	if failure.Retryable || failure.Class != OpenRouterFailureNotCounted {
		t.Fatalf("routing refusal = %+v", failure)
	}
	next, ok, err := OpenRouterRetryRequest(single, failure)
	if err != nil || !ok {
		t.Fatalf("retry request = (%v, %v), want ok", ok, err)
	}
	autoBody, err := EncodeOpenRouterRequest(next)
	if err != nil {
		t.Fatal(err)
	}
	if decodeOpenRouterChatBody(t, autoBody)["tool_choice"] != "auto" {
		t.Fatalf("auto retry body = %s", autoBody.Body)
	}
	if _, again, retryErr := OpenRouterRetryRequest(next, failure); retryErr != nil || again {
		t.Fatalf("second routing refusal retried: %v, %v", again, retryErr)
	}
	for _, choice := range []string{"auto", "none"} {
		req := single
		req.ForcedToolName = ""
		req.ToolChoice = choice
		if _, retried, retryErr := OpenRouterRetryRequest(req, failure); retryErr != nil || retried {
			t.Fatalf("%s request retried: %v, %v", choice, retried, retryErr)
		}
	}
	anyRequest := single
	anyRequest.ForcedToolName = ""
	anyRequest.ToolChoice = "any"
	anyBody, err := EncodeOpenRouterRequest(anyRequest)
	if err != nil {
		t.Fatal(err)
	}
	choice = decodeOpenRouterChatBody(t, anyBody)["tool_choice"]
	function := requireOpenRouterObject(t, choice, "any choice")
	if function["type"] != "function" {
		t.Fatalf("any with one tool = %#v", choice)
	}
	nested := requireOpenRouterObject(t, function["function"], "function")
	if nested["name"] != "read_file" {
		t.Fatalf("named tool = %#v", nested["name"])
	}
	several := anyRequest
	several.Tools = []Tool{openRouterReplayTool("read_file"), openRouterReplayTool("list_directory")}
	severalBody, err := EncodeOpenRouterRequest(several)
	if err != nil {
		t.Fatal(err)
	}
	if decodeOpenRouterChatBody(t, severalBody)["tool_choice"] != "auto" {
		t.Fatalf("any with several tools = %s", severalBody.Body)
	}
	if _, retried, retryErr := OpenRouterRetryRequest(several, failure); retryErr != nil || retried {
		t.Fatalf("auto several-tool choice retried: %v, %v", retried, retryErr)
	}
	nonRouting := DecodeOpenRouterError(400, 0, []byte(`{"error":{"code":400,"message":"bad"}}`))
	if _, retried, retryErr := OpenRouterRetryRequest(single, nonRouting); retryErr != nil || retried {
		t.Fatalf("non-routing refusal retried: %v, %v", retried, retryErr)
	}
}

//nolint:gocognit,gocyclo // The mapping test covers strict, json_object and local validation together.
func TestOpenRouterStructuredOutputMapping(t *testing.T) {
	t.Parallel()
	strict := json.RawMessage(`{"type":"object","properties":{"files":{"type":"array",` +
		`"items":{"type":"string"}},"count":{"type":"integer"}},"required":["files","count"],` +
		`"additionalProperties":false}`)
	record := json.RawMessage(`{"type":"object","additionalProperties":{"type":"string"}}`)
	plan, err := PlanOpenRouterOutput(strict)
	if err != nil || plan.Mode != "json_schema" {
		t.Fatalf("strict plan = %+v, %v", plan, err)
	}
	req := OpenRouterRequest{
		Model: "openai/gpt-4o-mini", Prompt: "List files.", Classification: leaf.DataClassificationInternal,
		JSONSchema: strict,
	}
	first, err := EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	firstFormat := requireTestMap(t, decodeOpenRouterChatBody(t, first), "response_format")
	if firstFormat["type"] != "json_schema" {
		t.Fatalf("response_format = %#v", firstFormat)
	}
	failure := DecodeOpenRouterError(404, 0, openRouterRoutingRefusalBody())
	fallbackRequest, ok, err := OpenRouterRetryRequest(req, failure)
	if err != nil || !ok {
		t.Fatalf("structured fallback = (%v, %v)", ok, err)
	}
	fallbackBody, err := EncodeOpenRouterRequest(fallbackRequest)
	if err != nil {
		t.Fatal(err)
	}
	decoded := decodeOpenRouterChatBody(t, fallbackBody)
	format := requireTestMap(t, decoded, "response_format")
	if format["type"] != "json_object" {
		t.Fatalf("fallback response_format = %#v", format)
	}
	messages := requireTestSlice(t, decoded, "messages")
	firstMessage := requireOpenRouterObject(t, messages[0], "first message")
	content := firstMessage["content"]
	text, ok := content.(string)
	if !ok || !strings.Contains(text, "JSON schema: ") || !strings.HasPrefix(text, "List files.\n\n") {
		t.Fatalf("fallback instruction = %#v", content)
	}
	if _, again, retryErr := OpenRouterRetryRequest(fallbackRequest, failure); retryErr != nil || again {
		t.Fatalf("second structured refusal retried: %v, %v", again, retryErr)
	}
	recordRequest := req
	recordRequest.JSONSchema = record
	if _, retried, retryErr := OpenRouterRetryRequest(recordRequest, failure); retryErr != nil || retried {
		t.Fatalf("json_object plan retried: %v, %v", retried, retryErr)
	}
	valid, err := CompleteOpenRouterStructuredOutput(OpenRouterResult{
		Content: `{"files":["a.txt"],"count":1}`, FinishReason: "stop",
	}, strict, plan)
	if err != nil || valid.Content != `{"files":["a.txt"],"count":1}` {
		t.Fatalf("valid structured output = %+v, %v", valid, err)
	}
	if _, err = CompleteOpenRouterStructuredOutput(OpenRouterResult{
		Content: `{"files":"a.txt","count":"two"}`, FinishReason: "stop",
	}, strict, plan); !errors.Is(err, ErrCompatibleResponseInvalid) {
		t.Fatalf("invalid structured output error = %v", err)
	}
	if _, err = CompleteOpenRouterStructuredOutput(OpenRouterResult{
		Content: `{"files":["a`, FinishReason: "length",
	}, strict, plan); !errors.Is(err, ErrCompatibleResponseInvalid) {
		t.Fatalf("truncated structured output error = %v", err)
	}
}

func TestRequireParametersDefaultAndOverride(t *testing.T) {
	t.Parallel()
	if got := RequireParameters(nil, false); got != nil {
		t.Fatalf("unrouted requirement = %+v", got)
	}
	routed := RequireParameters(nil, true)
	if routed == nil || !routed.RequireParameters.IsSet() || !routed.RequireParameters.Value {
		t.Fatalf("routed requirement = %+v", routed)
	}
	explicit := RequireParameters(&schemas.OpenRouterProviderRouting{
		Only: []string{"openai"}, RequireParameters: schemas.Set(false),
	}, true)
	if explicit.RequireParameters.Value || len(explicit.Only) != 1 {
		t.Fatalf("operator false was overwritten: %+v", explicit)
	}
	for _, route := range []struct {
		name  string
		req   OpenRouterRequest
		check string
	}{
		{
			name: "tools routed",
			req: OpenRouterRequest{
				Model: "openai/gpt-4o-mini", Prompt: "read", Classification: leaf.DataClassificationInternal,
				Tools: []Tool{openRouterReplayTool("read_file")},
			},
			check: "tools",
		},
		{
			name: "schema routed",
			req: OpenRouterRequest{
				Model: "openai/gpt-4o-mini", Prompt: "read", Classification: leaf.DataClassificationInternal,
				JSONSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`),
			},
			check: "response_format",
		},
	} {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			body, err := EncodeOpenRouterRequest(route.req)
			if err != nil {
				t.Fatal(err)
			}
			provider := requireTestMap(t, decodeOpenRouterChatBody(t, body), "provider")
			requireTestBool(t, provider, "require_parameters", true)
		})
	}
	bare := OpenRouterRequest{
		Model: "openai/gpt-4o-mini", Prompt: "hello", Classification: leaf.DataClassificationInternal,
		Tools: []Tool{},
	}
	body, err := EncodeOpenRouterRequest(bare)
	if err != nil {
		t.Fatal(err)
	}
	if _, present := decodeOpenRouterChatBody(t, body)["provider"]; present {
		t.Fatalf("bare request carries provider: %s", body.Body)
	}
	override := OpenRouterRequest{
		Model: "openai/gpt-4o-mini", Prompt: "hello", Classification: leaf.DataClassificationInternal,
		Tools: []Tool{openRouterReplayTool("read_file")},
		Config: schemas.AIOpenRouterConfig{Routing: &schemas.OpenRouterRoutingConfig{
			Provider: &schemas.OpenRouterProviderRouting{RequireParameters: schemas.Set(false)},
		}},
	}
	body, err = EncodeOpenRouterRequest(override)
	if err != nil {
		t.Fatal(err)
	}
	provider := requireTestMap(t, decodeOpenRouterChatBody(t, body), "provider")
	requireTestBool(t, provider, "require_parameters", false)
}

func TestErrorIn200BodyIsFailure(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"billing":      `{"error":{"code":402,"message":"Credits exhausted","metadata":{"limit_source":"account"}}}`,
		"model error":  `{"error":{"code":200,"message":"Upstream failure"}}`,
		"nested error": `{"id":"gen-1","error":{"code":500,"message":"upstream"}}`,
		"with choices": `{"error":{"code":402,"message":"Credits exhausted"},"choices":[{"message":` +
			`{"content":"should not pass"},"finish_reason":"stop"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			result, cost, err := DecodeOpenRouterResponse(
				[]byte(raw), OpenRouterDefaultResponseBytes, "vendor/model",
			)
			if !errors.Is(err, ErrCompatibleResponseInvalid) || cost != nil ||
				result.Content != "" || len(result.ToolCalls) != 0 {
				t.Fatalf("200 error body result = (%+v, %+v, %v), want response_invalid", result, cost, err)
			}
		})
	}
}

//nolint:gocognit // The replay test covers prior rounds and native conversations together.
func TestOpenRouterCodecPreservesNativeReplay(t *testing.T) {
	t.Parallel()
	round := openRouterReplayRound()
	rawCalls := json.RawMessage(`[{"id":"call_1","type":"function",` +
		`"function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]`)
	round.Assistant.RawToolCalls = rawCalls
	for _, route := range []struct {
		name string
		req  OpenRouterRequest
	}{
		{
			name: "prior round",
			req: OpenRouterRequest{
				Model: "openai/gpt-4o-mini", Prompt: "Plan.", Classification: leaf.DataClassificationInternal,
				PriorRound: &round,
			},
		},
		{
			name: "native conversation",
			req: OpenRouterRequest{
				Model: "openai/gpt-4o-mini", Prompt: "Plan.", Classification: leaf.DataClassificationInternal,
				NativeConversation: &NativeConversation{
					InitialPrompt: "Plan.", Rounds: []ProviderToolRound{round},
				},
			},
		},
	} {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			body, err := EncodeOpenRouterRequest(route.req)
			if err != nil {
				t.Fatal(err)
			}
			text := string(body.Body)
			if strings.Contains(text, "reasoning_content") {
				t.Fatalf("reasoning_content replayed: %s", text)
			}
			if !strings.Contains(text, `"signature":"sig-1"`) ||
				!strings.Contains(text, `"id":"call_1"`) ||
				!strings.Contains(text, `a.txt`) {
				t.Fatalf("native replay dropped fields: %s", text)
			}
			messages := requireTestSlice(t, decodeOpenRouterChatBody(t, body), "messages")
			assistant := requireOpenRouterObject(t, messages[1], "assistant message")
			if assistant["role"] != "assistant" {
				t.Fatalf("assistant message = %#v", assistant)
			}
			if details, ok := assistant["reasoning_details"].([]any); !ok || len(details) != 1 {
				t.Fatalf("reasoning_details = %#v", assistant["reasoning_details"])
			}
			calls, ok := assistant["tool_calls"].([]any)
			if !ok || len(calls) != 1 {
				t.Fatalf("tool_calls = %#v", assistant["tool_calls"])
			}
			firstCall := requireOpenRouterObject(t, calls[0], "tool call")
			if firstCall["id"] != "call_1" {
				t.Fatalf("tool call = %#v", firstCall)
			}
			toolMessage := requireOpenRouterObject(t, messages[2], "tool message")
			if toolMessage["role"] != "tool" || toolMessage["tool_call_id"] != "call_1" {
				t.Fatalf("tool message = %#v", toolMessage)
			}
		})
	}
}

func TestOpenRouterDropsUnlistedHints(t *testing.T) {
	t.Parallel()
	capability := &OpenRouterCapability{ID: "vendor/model", SupportedParameters: []string{"tools", "max_tokens"}}
	req := OpenRouterRequest{
		Model: "vendor/model", Prompt: "Read.", Classification: leaf.DataClassificationInternal,
		Temperature: schemas.Set(0.2), TopP: schemas.Set(0.9), Stop: []string{"END"},
		Tools: []Tool{openRouterReplayTool("read_file")}, DisableParallel: true, ToolChoice: "auto",
		Capability: capability,
	}
	body, err := EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	decoded := decodeOpenRouterChatBody(t, body)
	for _, key := range []string{"temperature", "top_p", "stop", "parallel_tool_calls"} {
		if _, present := decoded[key]; present {
			t.Fatalf("unlisted hint %s survived: %s", key, body.Body)
		}
	}
	listed := req
	listed.Capability = &OpenRouterCapability{
		ID: "vendor/model",
		SupportedParameters: []string{
			"tools", "max_tokens", "temperature", "top_p", "stop", "parallel_tool_calls",
		},
	}
	body, err = EncodeOpenRouterRequest(listed)
	if err != nil {
		t.Fatal(err)
	}
	decoded = decodeOpenRouterChatBody(t, body)
	for _, key := range []string{"temperature", "top_p", "stop", "parallel_tool_calls"} {
		if _, present := decoded[key]; !present {
			t.Fatalf("listed hint %s dropped: %s", key, body.Body)
		}
	}
	absent := req
	absent.Capability = nil
	body, err = EncodeOpenRouterRequest(absent)
	if err != nil {
		t.Fatal(err)
	}
	decoded = decodeOpenRouterChatBody(t, body)
	for _, key := range []string{"temperature", "top_p", "stop", "parallel_tool_calls"} {
		if _, present := decoded[key]; !present {
			t.Fatalf("hint %s dropped without an entry: %s", key, body.Body)
		}
	}
}

func TestOpenRouterRoutingFieldMerge(t *testing.T) {
	t.Parallel()
	routing := &schemas.OpenRouterRoutingConfig{
		Provider: &schemas.OpenRouterProviderRouting{
			Order: []string{"OpenAI"}, Only: []string{"openai"}, Ignore: []string{"bad"},
			Sort: schemas.Set("cost"), RequireParameters: schemas.Set(false),
			AllowFallbacks: schemas.Set(false), Quantizations: []string{"fp8"},
			MaxPrice: &schemas.OpenRouterMaxPrice{Prompt: schemas.Set(1.0), Completion: schemas.Set(2.0)},
		},
		ZDR: schemas.Set(true), DataCollection: schemas.Set("deny"),
	}
	req := OpenRouterRequest{
		Model: "openai/gpt-4o-mini", Prompt: "Route.", Classification: leaf.DataClassificationInternal,
		Config: schemas.AIOpenRouterConfig{CacheControl: true, Routing: routing},
	}
	body, err := EncodeOpenRouterRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body.Body), `"models"`) {
		t.Fatalf("body carries models: %s", body.Body)
	}
	decoded := decodeOpenRouterChatBody(t, body)
	provider := requireTestMap(t, decoded, "provider")
	for _, key := range []string{
		"order", "only", "ignore", "sort", "require_parameters", "allow_fallbacks",
		"quantizations", "max_price",
	} {
		if _, present := provider[key]; !present {
			t.Fatalf("operator routing field %s missing: %#v", key, provider)
		}
	}
	requireTestBool(t, provider, "zdr", true)
	if provider["data_collection"] != "deny" {
		t.Fatalf("privacy fields = %#v", provider)
	}
	forcedReq := req
	forcedReq.Classification = leaf.DataClassificationRestricted
	forcedReq.Config.Routing = &schemas.OpenRouterRoutingConfig{
		Provider: &schemas.OpenRouterProviderRouting{
			Only: []string{"openai"}, Sort: schemas.Set("cost"),
		},
	}
	body, err = EncodeOpenRouterRequest(forcedReq)
	if err != nil {
		t.Fatal(err)
	}
	decoded = decodeOpenRouterChatBody(t, body)
	provider = requireTestMap(t, decoded, "provider")
	requireTestBool(t, provider, "zdr", true)
	requireTestBool(t, provider, "allow_fallbacks", false)
	if provider["data_collection"] != "deny" || provider["sort"] != "cost" {
		t.Fatalf("forced privacy merge = %#v", provider)
	}
	only := requireTestSlice(t, provider, "only")
	if len(only) != 1 || only[0] != "openai" {
		t.Fatalf("merged pin = %#v", provider["only"])
	}
}

func TestOpenRouterCacheControlPreservesReplay(t *testing.T) {
	t.Parallel()
	round := openRouterReplayRound()
	base := OpenRouterRequest{
		Model: "anthropic/claude-sonnet-4", Prompt: "Plan.", Classification: leaf.DataClassificationInternal,
		NativeConversation: &NativeConversation{
			InitialPrompt: "Plan.", Rounds: []ProviderToolRound{round}, RoundInstruction: "Continue.",
		},
		Config: schemas.AIOpenRouterConfig{CacheControl: true},
	}
	enabled, err := EncodeOpenRouterRequest(base)
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := EncodeOpenRouterRequest(base)
	if err != nil {
		t.Fatal(err)
	}
	if string(enabled.Body) != string(repeat.Body) {
		t.Fatalf("repeated cached bodies differ: %s vs %s", enabled.Body, repeat.Body)
	}
	if count := strings.Count(string(enabled.Body), `"cache_control"`); count != 1 {
		t.Fatalf("cache_control count = %d in %s", count, enabled.Body)
	}
	disabledReq := base
	disabledReq.Config.CacheControl = false
	disabled, err := EncodeOpenRouterRequest(disabledReq)
	if err != nil {
		t.Fatal(err)
	}
	enabledMessages := requireTestSlice(t, decodeOpenRouterChatBody(t, enabled), "messages")
	disabledMessages := requireTestSlice(t, decodeOpenRouterChatBody(t, disabled), "messages")
	if len(enabledMessages) != len(disabledMessages) {
		t.Fatalf("message counts differ: %d vs %d", len(enabledMessages), len(disabledMessages))
	}
	for index := 1; index < len(enabledMessages); index++ {
		left, _ := json.Marshal(enabledMessages[index])
		right, _ := json.Marshal(disabledMessages[index])
		if string(left) != string(right) {
			t.Fatalf("replay message %d changed with cache control: %s vs %s", index, left, right)
		}
	}
	first := requireOpenRouterObject(t, enabledMessages[0], "first message")
	firstContent := requireOpenRouterArray(t, first["content"], "first content")
	if len(firstContent) != 1 {
		t.Fatalf("first user content = %#v", first)
	}
	part := requireOpenRouterObject(t, firstContent[0], "cache part")
	cacheControl := requireOpenRouterObject(t, part["cache_control"], "cache_control")
	if part["type"] != "text" || part["text"] != "Plan." || cacheControl["type"] != "ephemeral" {
		t.Fatalf("cache part = %#v", part)
	}
}
