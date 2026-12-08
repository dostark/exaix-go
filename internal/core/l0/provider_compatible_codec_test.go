package l0

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type codecReference struct {
	Requests []struct {
		Profile schemas.CompatibleChatProfile `json:"profile"`
		Prompt  string                        `json:"prompt"`
		Body    string                        `json:"body"`
		Options *struct {
			MaxTokens   float64 `json:"max_tokens"`
			Temperature float64 `json:"temperature"`
		} `json:"options"`
	} `json:"requests"`
	Responses []codecResponseReference `json:"responses"`
	Traces    codecTraces              `json:"traces"`
}

type codecResponseReference struct {
	ID   string `json:"id"`
	Raw  string `json:"raw"`
	Go   string `json:"go"`
	Cap  int    `json:"maxResponseBytes"`
	Want struct {
		Value json.RawMessage `json:"value"`
	} `json:"reference"`
}

type codecTraces struct {
	Success struct {
		Events []codecEvent `json:"events"`
	} `json:"success"`
	Failure struct {
		Events []codecEvent `json:"events"`
	} `json:"failure"`
}

type codecEvent struct {
	Action  string          `json:"action"`
	Payload json.RawMessage `json:"payload"`
}

const (
	fixtureModel    = "compat-fixture-v1"
	fixtureEndpoint = "http://127.0.0.1:43210/v1/chat/completions"
	fixtureTraceID  = "compatible-chat-reference"
)

func loadCodecReference(t *testing.T) codecReference {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(referenceTree, compatibleFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var ref codecReference
	if err := json.Unmarshal(data, &ref); err != nil {
		t.Fatal(err)
	}
	if len(ref.Requests) < 2 || len(ref.Responses) == 0 || len(ref.Traces.Success.Events) != 3 ||
		len(ref.Traces.Failure.Events) != 2 {
		t.Fatal("incomplete codec reference")
	}
	return ref
}

func localCodecConfig() schemas.AiConfig {
	return schemas.AiConfig{
		Provider: string(leaf.ProviderOpenAIChat),
		Compatible: &schemas.CompatibleChatOverride{
			Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
			Endpoint:              schemas.Set(fixtureEndpoint),
			AllowInsecureLoopback: schemas.Set(true),
		},
	}
}

func TestBuildCompatibleChatRequestMatchesReference(t *testing.T) {
	ref := loadCodecReference(t)
	profiles := make(map[schemas.CompatibleChatProfile]int)
	for _, tc := range ref.Requests {
		profiles[tc.Profile]++
		name := string(tc.Profile) + "/defaults"
		if tc.Options != nil {
			name = string(tc.Profile) + "/explicit-options"
		}
		t.Run(name, func(t *testing.T) {
			ai := codecConfig(tc.Profile)
			ai.Model = schemas.Set(recordedRequestModel(t, tc.Body))
			if tc.Options != nil {
				ai.MaxTokens = schemas.Set(tc.Options.MaxTokens)
				ai.Temperature = schemas.Set(tc.Options.Temperature)
			}
			route, err := ResolveCompatibleRoute(&ai)
			if err != nil {
				t.Fatal(err)
			}
			assertCompatibleRequestBytes(t, route, tc.Prompt, tc.Body)
		})
	}
	for _, profile := range []schemas.CompatibleChatProfile{
		schemas.CompatibleProfileLocalTest, schemas.CompatibleProfileOpenAI, schemas.CompatibleProfileDeepSeek,
	} {
		if profiles[profile] != 2 {
			t.Fatalf("%s request cases = %d, want unset and explicit options", profile, profiles[profile])
		}
	}
	testCompatiblePromptBound(t)
}

// recordedRequestModel returns the model of a recorded body, because the deepseek default model differs on purpose.
func recordedRequestModel(t *testing.T, body string) string {
	t.Helper()
	var request struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal([]byte(body), &request); err != nil || request.Model == "" {
		t.Fatalf("recorded request body has no model: %v", err)
	}
	return request.Model
}

func codecConfig(profile schemas.CompatibleChatProfile) schemas.AiConfig {
	ai := localCodecConfig()
	if profile != schemas.CompatibleProfileLocalTest {
		ai.Compatible = &schemas.CompatibleChatOverride{Profile: schemas.Set(profile)}
	}
	return ai
}

func assertCompatibleRequestBytes(t *testing.T, route CompatibleRoute, prompt, body string) {
	t.Helper()
	request, err := BuildCompatibleChatRequest(route, prompt)
	if err != nil || string(request.Body) != body {
		t.Fatalf("BuildCompatibleChatRequest: got %q, %v; want %q", request.Body, err, body)
	}
	want := sha256.Sum256([]byte(body))
	if request.SHA256.String() != hex.EncodeToString(want[:]) {
		t.Fatalf("wrong digest: %s", request.SHA256)
	}
}

func testCompatiblePromptBound(t *testing.T) {
	t.Helper()
	ai := localCodecConfig()
	route, err := ResolveCompatibleRoute(&ai)
	if err != nil {
		t.Fatal(err)
	}
	maxPrompt := strings.Repeat("é", leaf.MaxCompletionPromptBytes/len("é"))
	if _, err = BuildCompatibleChatRequest(route, maxPrompt); err != nil {
		t.Fatalf("exact UTF-8 prompt limit: %v", err)
	}
	route.Temperature = schemas.Set(math.Copysign(0, -1))
	request, err := BuildCompatibleChatRequest(route, "fixture")
	if err != nil || !bytes.HasSuffix(request.Body, []byte(`,"temperature":0}`)) {
		t.Fatalf("explicit negative zero temperature = %s, %v", request.Body, err)
	}
	for name, prompt := range map[string]string{
		"empty": "", "invalid UTF-8": "\xff", "over limit": strings.Repeat("x", leaf.MaxCompletionPromptBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := BuildCompatibleChatRequest(route, prompt); err == nil {
				t.Fatal("invalid prompt accepted")
			}
		})
	}
	ai.MaxTokens = schemas.Set(1.5)
	if _, err := ResolveCompatibleRoute(&ai); !errors.Is(err, ErrCompatibleProfileMismatch) {
		t.Fatalf("fractional token limit: %v", err)
	}
}

func TestParseCompatibleChatResponseMatchesReference(t *testing.T) {
	ref := loadCodecReference(t)
	for _, profile := range []schemas.CompatibleChatProfile{
		schemas.CompatibleProfileLocalTest, schemas.CompatibleProfileOpenAI, schemas.CompatibleProfileDeepSeek,
	} {
		t.Run(string(profile), func(t *testing.T) {
			for _, tc := range ref.Responses {
				t.Run(tc.ID, func(t *testing.T) {
					assertCompatibleResponseCase(t, profile, tc)
				})
			}
		})
	}
}

func assertCompatibleResponseCase(
	t *testing.T, profile schemas.CompatibleChatProfile, tc codecResponseReference,
) {
	t.Helper()
	capBytes := len(tc.Raw)
	if tc.Cap != 0 {
		capBytes = tc.Cap
	}
	ai := codecConfig(profile)
	ai.Compatible.MaxResponseBytes = schemas.Set(capBytes)
	route, err := ResolveCompatibleRoute(&ai)
	if err != nil || route.MaxResponseBytes != capBytes {
		t.Fatalf("response cap = %d, want %d, error %v", route.MaxResponseBytes, capBytes, err)
	}
	result, err := ParseCompatibleChatResponse([]byte(tc.Raw), route)
	switch tc.Go {
	case "accepted":
		if err != nil {
			t.Fatal(err)
		}
		assertCompatibleParsedValue(t, result, tc.Want.Value)
	case "response_invalid":
		if !errors.Is(err, ErrCompatibleResponseInvalid) {
			t.Fatalf("expected invalid response, got %v", err)
		}
	case "response_too_large":
		if !errors.Is(err, ErrCompatibleResponseTooLarge) {
			t.Fatalf("expected oversized response, got %v", err)
		}
	default:
		t.Fatalf("unrecognized expected outcome: %q", tc.Go)
	}
}

func assertCompatibleParsedValue(t *testing.T, got CompatibleChatResult, raw json.RawMessage) {
	t.Helper()
	var want struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			TotalTokens      int64 `json:"total_tokens"`
			PromptDetails    struct {
				CachedTokens *int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionDetails struct {
				ReasoningTokens *int64 `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &want); err != nil || len(want.Choices) != 1 {
		t.Fatalf("invalid expected response: %s, %v", raw, err)
	}
	wantResult := CompatibleChatResult{
		Model: want.Model, Content: want.Choices[0].Message.Content, FinishReason: want.Choices[0].FinishReason,
		Usage: CompatibleChatUsage{
			PromptTokens: want.Usage.PromptTokens, CompletionTokens: want.Usage.CompletionTokens,
			TotalTokens: want.Usage.TotalTokens, CacheReadTokens: want.Usage.PromptDetails.CachedTokens,
			ReasoningTokens: want.Usage.CompletionDetails.ReasoningTokens,
		},
	}
	assertJSONValues(t, got, wantResult)
}

func TestCompatibleJSONParityEdges(t *testing.T) {
	ref := loadCodecReference(t)
	valid := ref.Responses[0].Raw
	t.Run("strict response", func(t *testing.T) { testCompatibleStrictResponse(t, valid) })
	t.Run("optional usage counts", func(t *testing.T) { testCompatibleOptionalCounts(t, valid) })
	t.Run("configured cap", func(t *testing.T) { testCompatibleConfiguredCap(t, valid) })
}

func testCompatibleStrictResponse(t *testing.T, valid string) {
	t.Helper()
	const assistant = `"role":"assistant"`
	tests := map[string]string{
		"null cached count":  strings.Replace(valid, `"cached_tokens":2`, `"cached_tokens":null`, 1),
		"null token details": strings.Replace(valid, `{"cached_tokens":2}`, "null", 1),
		"rounded fraction":   strings.Replace(valid, `"prompt_tokens":11`, `"prompt_tokens":11.0000000000000001`, 1),
		"exponent count":     strings.Replace(valid, `"prompt_tokens":11`, `"prompt_tokens":11e0`, 1),
		"null tools":         strings.Replace(valid, assistant, assistant+`,"tool_calls":null`, 1),
		"null reasoning":     strings.Replace(valid, assistant, assistant+`,"reasoning_content":null`, 1),
		"non-object detail":  strings.Replace(valid, assistant, assistant+`,"reasoning_details":[null]`, 1),
		"blank BOM content":  strings.Replace(valid, "fixture answer", "\ufeff", 1),
		"invalid UTF-8":      strings.Replace(valid, "fixture answer", "\xff", 1),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := ParseCompatibleChatResponse([]byte(body), CompatibleRoute{MaxResponseBytes: len(body)})
			if !errors.Is(err, ErrCompatibleResponseInvalid) {
				t.Fatalf("expected invalid response, got %v", err)
			}
		})
	}
	const optionalMetadata = `,"refusal":null,"reasoning_details":[{}],"tool_calls":[]`
	metadata := strings.Replace(valid, assistant, assistant+optionalMetadata, 1)
	route := CompatibleRoute{MaxResponseBytes: len(metadata)}
	if _, err := ParseCompatibleChatResponse([]byte(metadata), route); err != nil {
		t.Fatalf("valid optional metadata: %v", err)
	}
}

func TestCompatibleEventPayloadsMatchReference(t *testing.T) {
	fixture := loadCompatibleReference(t, referenceTree)
	ref := loadCodecReference(t)
	events := ref.Traces.Success.Events
	failed := ref.Traces.Failure.Events
	if events[0].Action != CompatibleCallStarted || events[1].Action != CompatibleCallCompleted ||
		events[2].Action != CompatibleUsageRecorded || failed[0].Action != CompatibleCallStarted ||
		failed[1].Action != CompatibleCallFailed {
		t.Fatal("event actions differ from the frozen trace")
	}
	chosen := map[string]bool{"local-defaults": true, "openai-endpoint-0": true, "deepseek-endpoint-0": true}
	for _, tc := range fixture.Routes {
		if chosen[tc.ID] {
			t.Run(tc.ID, func(t *testing.T) { assertCompatibleEvents(t, tc, ref) })
			delete(chosen, tc.ID)
		}
	}
	if len(chosen) != 0 {
		t.Fatalf("missing trace routes: %v", chosen)
	}
}

func assertCompatibleEvents(t *testing.T, tc compatibleRouteCase, ref codecReference) {
	t.Helper()
	cfg, err := schemas.DecodeConfig([]byte(tc.Config), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	route, err := ResolveCompatibleRoute(cfg.AI)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := tc.expectedRoute()
	if err != nil {
		t.Fatal(err)
	}
	result, err := ParseCompatibleChatResponse([]byte(ref.Responses[0].Raw), route)
	if err != nil || result.Model != fixtureModel {
		t.Fatalf("returned model = %q, want %q (error %v)", result.Model, fixtureModel, err)
	}
	assertCompatibleTracePayloads(t, route, result, expected, ref)
}

func assertCompatibleTracePayloads(
	t *testing.T, route CompatibleRoute, result CompatibleChatResult,
	expected compatibleRouteProjection, ref codecReference,
) {
	t.Helper()
	events := ref.Traces.Success.Events
	failed := ref.Traces.Failure.Events
	started := BuildCompatibleCallStarted(route, ref.Requests[0].Prompt, fixtureTraceID)
	if got := BuildCompatibleCallStarted(route, "a🙂", fixtureTraceID).PromptLength; got != 3 {
		t.Fatalf("UTF-16 prompt length = %d, want 3", got)
	}
	assertJSONValues(t, started, replaceTraceModel(t, events[0].Payload, expected.ProviderID))
	assertJSONValues(t, started, replaceTraceModel(t, failed[0].Payload, expected.ProviderID))
	completed := BuildCompatibleCallCompleted(route, result, fixtureTraceID, 0, nil)
	assertJSONValues(t, completed, replaceTraceModel(t, events[1].Payload, expected.Model))
	usage := replaceTraceModel(t, events[2].Payload, expected.Model)
	usage["provider"] = traceString(t, expected.ProviderID)
	assertJSONValues(t, BuildCompatibleUsage(route, result, nil), usage)
	failure := replaceTraceModel(t, failed[1].Payload, expected.ProviderID)
	failure["error"] = json.RawMessage(`"response_invalid"`)
	failure["error_type"] = json.RawMessage(`"ProviderError"`)
	failure["providerReasonCode"] = json.RawMessage(`"response_invalid"`)
	assertJSONValues(t, BuildCompatibleCallFailed(route, leaf.ProviderResponseInvalid, fixtureTraceID, 0), failure)
	got := BuildCompatibleCallFailed(route, leaf.ProviderReason("opaque remote error"), fixtureTraceID, 0)
	if got.Error != leaf.ProviderErrorReason {
		t.Fatalf("non-vocabulary error escaped redaction: %v", got)
	}
}

func replaceTraceModel(t *testing.T, raw json.RawMessage, model string) map[string]json.RawMessage {
	t.Helper()
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["model"]; !ok {
		t.Fatal("frozen trace lacks model")
	}
	payload["model"] = traceString(t, model)
	return payload
}

func traceString(t *testing.T, value string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertJSONValues(t *testing.T, got, want any) {
	t.Helper()
	normalize := func(value any) []byte {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var object map[string]json.RawMessage
		if decodeErr := json.Unmarshal(data, &object); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		data, err = json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if actual, expected := normalize(got), normalize(want); !bytes.Equal(actual, expected) {
		t.Fatalf("got %s; want %s", actual, expected)
	}
}

func testCompatibleOptionalCounts(t *testing.T, valid string) {
	t.Helper()
	details := []string{
		`,"prompt_tokens_details":{"cached_tokens":2}`,
		`,"completion_tokens_details":{"reasoning_tokens":3}`,
	}
	withoutDetails := strings.ReplaceAll(valid, details[0], "")
	withoutDetails = strings.ReplaceAll(withoutDetails, details[1], "")
	absent, err := ParseCompatibleChatResponse([]byte(withoutDetails), CompatibleRoute{MaxResponseBytes: len(valid)})
	if err != nil || absent.Usage.CacheReadTokens != nil || absent.Usage.ReasoningTokens != nil {
		t.Fatalf("omitted counts = %+v, %v", absent.Usage, err)
	}
	zeroDetails := strings.Replace(valid, `"cached_tokens":2`, `"cached_tokens":0`, 1)
	zeroDetails = strings.Replace(zeroDetails, `"reasoning_tokens":3`, `"reasoning_tokens":0`, 1)
	zero, err := ParseCompatibleChatResponse([]byte(zeroDetails), CompatibleRoute{MaxResponseBytes: len(valid)})
	if err != nil || zero.Usage.CacheReadTokens == nil || *zero.Usage.CacheReadTokens != 0 ||
		zero.Usage.ReasoningTokens == nil || *zero.Usage.ReasoningTokens != 0 {
		t.Fatalf("explicit zero counts = %+v, %v", zero.Usage, err)
	}
}

func testCompatibleConfiguredCap(t *testing.T, valid string) {
	t.Helper()
	const config = "[system]\n[ai]\nprovider = \"openai-chat\"\n[ai.compatible]\n" +
		"profile = \"deepseek\"\nmax_response_bytes = %d\n"
	raw := []byte(valid)
	for _, capBytes := range []int{len(raw), len(raw) - 1} {
		cfg, err := schemas.DecodeConfig(fmt.Appendf(nil, config, capBytes), schemas.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		route, err := ResolveCompatibleRoute(cfg.AI)
		if err != nil || route.MaxResponseBytes != capBytes {
			t.Fatalf("decoded cap = %d, want %d, error %v", route.MaxResponseBytes, capBytes, err)
		}
		_, err = ParseCompatibleChatResponse(raw, route)
		if capBytes == len(raw) && err != nil {
			t.Fatalf("exact cap: %v", err)
		}
		if capBytes != len(raw) && !errors.Is(err, ErrCompatibleResponseTooLarge) {
			t.Fatalf("one byte over cap: %v", err)
		}
	}
}

func TestPricedEventPayloadsMatchReference(t *testing.T) {
	t.Parallel()
	fixture := loadPricingReference(t)
	route := CompatibleRoute{
		Profile:    schemas.CompatibleProfileDeepSeek,
		ProviderID: "openai-chat-deepseek-v4-pro",
		Model:      deepSeekProModel,
	}
	cacheRead := int64(400)
	result := CompatibleChatResult{
		Model: deepSeekProModel, Content: "ok", FinishReason: leaf.ProviderFinishStop,
		Usage: CompatibleChatUsage{
			PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1500, CacheReadTokens: &cacheRead,
		},
	}
	pricedCost := 0.0012345
	assertTracedPricingCase(t, "priced", route, result, "Priced prompt", &pricedCost, fixture.Traced.Priced)
	assertTracedPricingCase(t, "unknown", route, result, "Unknown prompt", nil, fixture.Traced.Unknown)
	assertZeroCostAndCacheCreationPayloads(t, route, result)
}

func assertTracedPricingCase(
	t *testing.T, name string, route CompatibleRoute, result CompatibleChatResult, prompt string,
	cost *float64, rows []tracedPricingRowRef,
) {
	t.Helper()
	if len(rows) != 3 {
		t.Fatalf("%s rows = %d, want 3", name, len(rows))
	}
	traceID := rows[0].TraceID
	built := []any{
		BuildCompatibleCallStarted(route, prompt, traceID),
		BuildCompatibleCallCompleted(route, result, traceID, 0, cost),
		BuildCompatibleUsage(route, result, cost),
	}
	wantActions := []string{CompatibleCallStarted, CompatibleCallCompleted, CompatibleUsageRecorded}
	for index, row := range rows {
		if row.Action != wantActions[index] || row.Target != route.ProviderID {
			t.Fatalf("%s row %d = (%s, %s), want (%s, %s)",
				name, index, row.Action, row.Target, wantActions[index], route.ProviderID)
		}
		assertSameJSON(t, built[index], row.Payload)
	}
	if (rows[1].CostUSD == nil) != (cost == nil) || (cost != nil && *rows[1].CostUSD != *cost) {
		t.Fatalf("%s completed costUsd column = %v, want %v", name, rows[1].CostUSD, cost)
	}
}

func assertZeroCostAndCacheCreationPayloads(
	t *testing.T, route CompatibleRoute, result CompatibleChatResult,
) {
	t.Helper()
	zeroCost := 0.0
	cacheWrite := int64(300)
	result.Usage.CacheCreationTokens = &cacheWrite
	completedRaw, err := json.Marshal(BuildCompatibleCallCompleted(route, result, "trace-zero", 0, &zeroCost))
	if err != nil {
		t.Fatal(err)
	}
	usageRaw, err := json.Marshal(BuildCompatibleUsage(route, result, &zeroCost))
	if err != nil {
		t.Fatal(err)
	}
	for label, raw := range map[string][]byte{"completed": completedRaw, "usage": usageRaw} {
		var fields map[string]any
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if _, hasStatus := fields["cost_status"]; hasStatus {
			t.Fatalf("%s zero-cost payload unexpectedly contains cost_status: %s", label, raw)
		}
		if gotCost, hasCost := fields["cost_usd"]; !hasCost || gotCost != float64(0) {
			t.Fatalf("%s zero-cost payload = %s, want cost_usd 0", label, raw)
		}
	}
	if !bytes.Contains(completedRaw, []byte(`"cache_creation_tokens":300`)) {
		t.Fatalf("completed payload lacks cache_creation_tokens: %s", completedRaw)
	}
}
