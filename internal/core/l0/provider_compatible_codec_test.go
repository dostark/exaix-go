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
	if got := BuildCompatibleCallStarted(route, "a🙂", fixtureTraceID).PromptLength; got != 2 {
		t.Fatalf("rune prompt length = %d, want 2", got)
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

type chatToolsFixture struct {
	SchemaVersion int    `json:"schema_version"`
	Suite         string `json:"suite"`
	Reference     string `json:"reference"`
	Lockfile      string `json:"lockfile"`
	Messages      []struct {
		ID       string          `json:"id"`
		Messages json.RawMessage `json:"messages"`
	} `json:"messages"`
	Requests []struct {
		ID      string          `json:"id"`
		Profile string          `json:"profile"`
		Model   string          `json:"model"`
		Body    json.RawMessage `json:"body"`
	} `json:"requests"`
	Responses []struct {
		ID        string          `json:"id"`
		Profile   string          `json:"profile"`
		Input     json.RawMessage `json:"input"`
		Validated json.RawMessage `json:"validated"`
		Error     *string         `json:"error"`
	} `json:"responses"`
}

func loadChatToolsFixture(t *testing.T) chatToolsFixture {
	t.Helper()
	raw, err := fs.ReadFile(referenceTree, referenceFolder+"/compatible_chat_tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture chatToolsFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SchemaVersion != 1 || fixture.Reference != pinnedParent || len(fixture.Requests) == 0 ||
		len(fixture.Responses) == 0 || len(fixture.Messages) == 0 {
		t.Fatal("incomplete compatible tools fixture")
	}
	return fixture
}

func sampleToolRoundFixture() ProviderToolRound {
	rawCalls := json.RawMessage(`[{"id":"call_1","type":"function","function":` +
		`{"name":"read_file","arguments":"{\"path\":\"src/alpha.ts\"}"}}]`)
	return ProviderToolRound{
		Assistant: ProviderAssistantReplay{
			Provider:         string(leaf.ProviderOpenAIChat),
			AssistantContent: new("Checking the file."),
			ReasoningContent: new("Inspect alpha first."),
			ReasoningDetails: []json.RawMessage{json.RawMessage(`{"type":"reasoning","text":"step 1"}`)},
			ToolCalls: []ProviderToolCall{{
				ID: "call_1", Name: "read_file",
				Input:        ToolParams{{Key: "path", Value: json.RawMessage(`"src/alpha.ts"`)}},
				RawArguments: `{"path":"src/alpha.ts"}`,
			}},
			RawToolCalls: rawCalls,
		},
		Calls: []ProviderToolResultEntry{{
			ToolUseID: "call_1", ToolName: "read_file", Index: 0,
			ToolInput:         ToolParams{{Key: "path", Value: json.RawMessage(`"src/alpha.ts"`)}},
			ToolResultContent: json.RawMessage(`"{\"content\":\"export const alpha = 1;\\n\"}"`),
		}},
	}
}

func sampleNativeConversationFixture() NativeConversation {
	return NativeConversation{
		InitialPrompt:    "Plan alpha.",
		Rounds:           []ProviderToolRound{sampleToolRoundFixture()},
		Turns:            []ProviderTurn{},
		RoundInstruction: "Return final plan.",
	}
}

func toolRequestFixture(id string) (ProviderRoundRequest, CompatibleRoute) {
	defs := PlanningToolCatalog()[:2]
	switch id {
	case "deepseek_round_1_auto":
		return ProviderRoundRequest{
			Prompt: "Plan alpha.", Tools: defs, ToolChoice: "auto", DisableParallel: true,
		}, CompatibleRoute{Profile: schemas.CompatibleProfileDeepSeek, Model: "deepseek-chat"}
	case "openai_round_1_auto_disable_parallel":
		return ProviderRoundRequest{
			Prompt: "Plan alpha.", Tools: defs, ToolChoice: "auto", DisableParallel: true,
		}, CompatibleRoute{Profile: schemas.CompatibleProfileOpenAI, Model: "gpt-5.2-pro"}
	case "deepseek_native_round_2_none":
		conversation := sampleNativeConversationFixture()
		return ProviderRoundRequest{
			Prompt: "Plan alpha.", Tools: defs, ToolChoice: "none", NativeConversation: &conversation,
		}, CompatibleRoute{Profile: schemas.CompatibleProfileDeepSeek, Model: "deepseek-chat"}
	default:
		return ProviderRoundRequest{}, CompatibleRoute{}
	}
}

//nolint:gocyclo,gocognit // The reference test checks requests, message projections and refusals in one flow.
func TestCompatibleChatToolRequestMatchesReference(t *testing.T) {
	fixture := loadChatToolsFixture(t)
	if len(fixture.Requests) != 3 {
		t.Fatalf("request cases = %d, want 3", len(fixture.Requests))
	}
	for _, tc := range fixture.Requests {
		t.Run(tc.ID, func(t *testing.T) {
			request, route := toolRequestFixture(tc.ID)
			if route.Model == "" {
				t.Fatalf("no input fixture for %s", tc.ID)
			}
			built, err := BuildCompatibleChatToolRequest(route, request)
			if err != nil {
				t.Fatal(err)
			}
			assertJSONBytesEqual(t, "request body "+tc.ID, built.Body, tc.Body)
			want := sha256.Sum256(built.Body)
			if built.SHA256.String() != hex.EncodeToString(want[:]) {
				t.Fatalf("request digest = %s, want %s", built.SHA256, hex.EncodeToString(want[:]))
			}
		})
	}
	t.Run("messages projections", func(t *testing.T) {
		for _, tc := range fixture.Messages {
			if tc.ID == "prior_turn" {
				continue // The legacy single priorTurn path is not ported (D-263-9).
			}
			t.Run(tc.ID, func(t *testing.T) {
				var request ProviderRoundRequest
				switch tc.ID {
				case "plain_prompt":
					request.Prompt = "Plan alpha."
				case "prior_round":
					round := sampleToolRoundFixture()
					request = ProviderRoundRequest{Prompt: "Plan alpha.", PriorRound: &round}
				case "native_rounds":
					conversation := sampleNativeConversationFixture()
					request = ProviderRoundRequest{Prompt: "Plan alpha.", NativeConversation: &conversation}
				case "native_turns":
					conversation := NativeConversation{
						InitialPrompt: "Plan alpha.",
						Turns: []ProviderTurn{{
							ToolUseID: "turn_1", ToolName: "read_file",
							ToolInput:         ToolParams{{Key: "path", Value: json.RawMessage(`"src/alpha.ts"`)}},
							ToolResultContent: json.RawMessage(`"{\"content\":\"ok\"}"`),
							ReasoningContent:  new("Checking."),
						}},
						RoundInstruction: "Continue.",
					}
					request = ProviderRoundRequest{Prompt: "Plan alpha.", NativeConversation: &conversation}
				default:
					t.Fatalf("unexpected message case %s", tc.ID)
				}
				route := CompatibleRoute{Profile: schemas.CompatibleProfileDeepSeek, Model: "deepseek-chat"}
				built, err := BuildCompatibleChatToolRequest(route, request)
				if err != nil {
					t.Fatal(err)
				}
				var decoded struct {
					Messages json.RawMessage `json:"messages"`
				}
				if err := json.Unmarshal(built.Body, &decoded); err != nil {
					t.Fatal(err)
				}
				assertJSONBytesEqual(t, "messages "+tc.ID, decoded.Messages, tc.Messages)
			})
		}
	})
	t.Run("refuses mismatched initial prompt and replayed ids", func(t *testing.T) {
		conversation := sampleNativeConversationFixture()
		route := CompatibleRoute{Profile: schemas.CompatibleProfileDeepSeek, Model: "deepseek-chat"}
		if _, err := BuildCompatibleChatToolRequest(route, ProviderRoundRequest{
			Prompt: "Plan beta.", NativeConversation: &conversation,
		}); !errors.Is(err, ErrCompatibleRequestInvalid) {
			t.Fatalf("mismatched initial prompt error = %v", err)
		}
		duplicate := conversation
		duplicate.Rounds = []ProviderToolRound{sampleToolRoundFixture(), sampleToolRoundFixture()}
		if _, err := BuildCompatibleChatToolRequest(route, ProviderRoundRequest{
			Prompt: "Plan alpha.", NativeConversation: &duplicate,
		}); !errors.Is(err, ErrCompatibleRequestInvalid) {
			t.Fatalf("duplicate replay id error = %v", err)
		}
		blank := conversation
		blank.Rounds = []ProviderToolRound{sampleToolRoundFixture()}
		blank.Rounds[0].Calls[0].ToolUseID = " "
		if _, err := BuildCompatibleChatToolRequest(route, ProviderRoundRequest{
			Prompt: "Plan alpha.", NativeConversation: &blank,
		}); !errors.Is(err, ErrCompatibleRequestInvalid) {
			t.Fatalf("blank replay id error = %v", err)
		}
	})
}

//nolint:gocognit // The reference test checks accepted, structural-error and option-dependent cases.
func TestCompatibleChatToolResponseMatchesReference(t *testing.T) {
	fixture := loadChatToolsFixture(t)
	structuralErrors := map[string]bool{
		"refusal_rejected": true, "mismatch_calls_with_stop_finish": true,
		"mismatch_no_calls_with_tool_calls_finish": true,
	}
	optionDependent := map[string]bool{
		"unadvertised_tool_rejected": true, "tool_choice_none_with_call_rejected": true,
	}
	verified := 0
	for _, tc := range fixture.Responses {
		t.Run(tc.ID, func(t *testing.T) {
			route := CompatibleRoute{
				Profile: schemas.CompatibleChatProfile(tc.Profile), MaxResponseBytes: len(tc.Input),
			}
			result, err := ParseCompatibleChatToolRoundResponse(tc.Input, route)
			if optionDependent[tc.ID] {
				// These two reference cases depend on offered tools and tool choice; the body-only parser
				// cannot see those options.
				if err != nil {
					t.Fatalf("structural parse of %s failed: %v", tc.ID, err)
				}
				verified++
				return
			}
			if structuralErrors[tc.ID] {
				if !errors.Is(err, ErrCompatibleResponseInvalid) {
					t.Fatalf("error = %v, want invalid response", err)
				}
				verified++
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertCompatibleToolRoundValue(t, result, tc.Validated)
			verified++
		})
	}
	if verified != len(fixture.Responses) {
		t.Fatalf("verified %d response cases, want %d", verified, len(fixture.Responses))
	}
	t.Run("strict single-call parser stays strict", func(t *testing.T) {
		var raw string
		for _, tc := range fixture.Responses {
			if tc.ID == "valid_tool_calls_with_raw_args_and_reasoning" {
				raw = string(tc.Input)
			}
		}
		route := CompatibleRoute{MaxResponseBytes: len(raw)}
		if _, err := ParseCompatibleChatResponse([]byte(raw), route); !errors.Is(err, ErrCompatibleResponseInvalid) {
			t.Fatalf("strict parser error = %v", err)
		}
	})
}

//nolint:gocyclo,gocognit // The projection assertion compares every decoded response field.
func assertCompatibleToolRoundValue(t *testing.T, got CompatibleChatToolRoundResult, raw json.RawMessage) {
	t.Helper()
	var want struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content          *string         `json:"content"`
				Refusal          *string         `json:"refusal"`
				ReasoningContent *string         `json:"reasoning_content"`
				ReasoningDetails json.RawMessage `json:"reasoning_details"`
				ToolCalls        json.RawMessage `json:"tool_calls"`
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
		t.Fatalf("invalid validated response: %s, %v", raw, err)
	}
	choice := want.Choices[0]
	if got.Model != want.Model || got.FinishReason != choice.FinishReason {
		t.Fatalf("model/finish = (%q, %q), want (%q, %q)",
			got.Model, got.FinishReason, want.Model, choice.FinishReason)
	}
	wantRefusal := ""
	if choice.Message.Refusal != nil {
		wantRefusal = *choice.Message.Refusal
	}
	if got.Refusal != wantRefusal {
		t.Fatalf("refusal = %q, want %q", got.Refusal, wantRefusal)
	}
	if !pointerStringsEqual(got.Content, choice.Message.Content) {
		t.Fatalf("content = %v, want %v", got.Content, choice.Message.Content)
	}
	if !pointerStringsEqual(got.ReasoningContent, choice.Message.ReasoningContent) {
		t.Fatalf("reasoning_content = %v, want %v", got.ReasoningContent, choice.Message.ReasoningContent)
	}
	if len(choice.Message.ReasoningDetails) == 0 {
		if len(got.ReasoningDetails) != 0 {
			t.Fatalf("unexpected reasoning details: %s", got.ReasoningDetails)
		}
	} else {
		gotDetails, err := json.Marshal(got.ReasoningDetails)
		if err != nil {
			t.Fatal(err)
		}
		assertJSONBytesEqual(t, "reasoning details", gotDetails, choice.Message.ReasoningDetails)
	}
	assertCompatibleToolCallsMatch(t, got.ToolCalls, got.RawToolCalls, choice.Message.ToolCalls)
	wantUsage := CompatibleChatUsage{
		PromptTokens: want.Usage.PromptTokens, CompletionTokens: want.Usage.CompletionTokens,
		TotalTokens: want.Usage.TotalTokens, CacheReadTokens: want.Usage.PromptDetails.CachedTokens,
		ReasoningTokens: want.Usage.CompletionDetails.ReasoningTokens,
	}
	if got.Usage.PromptTokens != wantUsage.PromptTokens ||
		got.Usage.CompletionTokens != wantUsage.CompletionTokens ||
		got.Usage.TotalTokens != wantUsage.TotalTokens ||
		!sameInt64Pointer(got.Usage.CacheReadTokens, wantUsage.CacheReadTokens) ||
		!sameInt64Pointer(got.Usage.ReasoningTokens, wantUsage.ReasoningTokens) {
		t.Fatalf("usage = %+v, want %+v", got.Usage, wantUsage)
	}
}

func assertCompatibleToolCallsMatch(
	t *testing.T, gotCalls []ProviderToolCall, gotRaw, wantRaw json.RawMessage,
) {
	t.Helper()
	if len(wantRaw) == 0 || string(wantRaw) == planningLoopJSONNullText {
		if len(gotRaw) != 0 && string(gotRaw) != planningLoopJSONNullText {
			t.Fatalf("unexpected raw tool calls: %s", gotRaw)
		}
		return
	}
	assertJSONBytesEqual(t, "raw tool calls", gotRaw, wantRaw)
	var calls []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	if err := json.Unmarshal(wantRaw, &calls); err != nil {
		t.Fatal(err)
	}
	if len(gotCalls) != len(calls) {
		t.Fatalf("tool calls = %d, want %d", len(gotCalls), len(calls))
	}
	for index, wantCall := range calls {
		gotCall := gotCalls[index]
		if gotCall.ID != wantCall.ID || gotCall.Name != wantCall.Function.Name ||
			gotCall.RawArguments != wantCall.Function.Arguments {
			t.Fatalf("tool call %d = %+v, want id=%q name=%q args=%q", index,
				gotCall, wantCall.ID, wantCall.Function.Name, wantCall.Function.Arguments)
		}
		encoded, err := json.Marshal(gotCall.Input)
		if err != nil {
			t.Fatal(err)
		}
		assertJSONBytesEqual(t, "tool call input", encoded, json.RawMessage(wantCall.Function.Arguments))
	}
}

func sameInt64Pointer(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

//nolint:gocyclo // The compatibility test checks old usage and completion payload fields together.
func TestExistingUsagePayloadsStayDecodableAndByteStable(t *testing.T) {
	t.Parallel()
	route := CompatibleRoute{
		Profile: schemas.CompatibleProfileDeepSeek, ProviderID: "deepseek", Model: "deepseek-flash",
	}
	result := CompatibleChatResult{
		Model: "deepseek-flash", Content: "ok", FinishReason: leaf.ProviderFinishStop,
		Usage: CompatibleChatUsage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18},
	}
	const (
		oldUsageJSON = `{"provider":"deepseek","model":"deepseek-flash","input_tokens":11,` +
			`"output_tokens":7,"total_tokens":18,"cost_status":"unknown"}`
		oldCompletedJSON = `{"duration_ms":0,"prompt_tokens":11,"completion_tokens":7,` +
			`"total_tokens":18,"cache_read_tokens":0,"cache_creation_tokens":0,` +
			`"cost_status":"unknown","model":"deepseek-flash","trace_id":"trace-1"}`
	)
	var usage CompatibleUsagePayload
	if err := json.Unmarshal([]byte(oldUsageJSON), &usage); err != nil {
		t.Fatalf("old llm.usage decode: %v", err)
	}
	if usage.Provider != "deepseek" || usage.Model != "deepseek-flash" || usage.InputTokens != 11 ||
		usage.OutputTokens != 7 || usage.TotalTokens != 18 || usage.CostUSD != nil ||
		usage.CostStatus != "unknown" || usage.CostSource != "" ||
		usage.ReportedCreditsUSD != nil || usage.UpstreamInferenceCostUSD != nil ||
		usage.CacheDiscountUSD != nil || usage.EstimatedUSD != nil || usage.DeltaUSD != nil {
		t.Fatalf("old llm.usage decoded to %+v", usage)
	}
	var completed CompatibleCallCompletedPayload
	if err := json.Unmarshal([]byte(oldCompletedJSON), &completed); err != nil {
		t.Fatalf("old llm.call.completed decode: %v", err)
	}
	if completed.Model != "deepseek-flash" || completed.TraceID != "trace-1" ||
		completed.PromptTokens != 11 || completed.CompletionTokens != 7 ||
		completed.TotalTokens != 18 || completed.CostUSD != nil ||
		completed.CostStatus != "unknown" || completed.CostSource != "" ||
		completed.ReservedNUSD != nil {
		t.Fatalf("old llm.call.completed decoded to %+v", completed)
	}
	usageRaw, err := json.Marshal(BuildCompatibleUsage(route, result, nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(usageRaw) != oldUsageJSON {
		t.Fatalf("llm.usage bytes = %s, want %s", usageRaw, oldUsageJSON)
	}
	completedRaw, err := json.Marshal(BuildCompatibleCallCompleted(route, result, "trace-1", 0, nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(completedRaw) != oldCompletedJSON {
		t.Fatalf("llm.call.completed bytes = %s, want %s", completedRaw, oldCompletedJSON)
	}
}

// TestFixReplayedArgumentsKeepMarkup checks that the replayed arguments have the text that the TypeScript replay
// sends, without an HTML escape of a key or a value.
func TestFixReplayedArgumentsKeepMarkup(t *testing.T) {
	const arguments = `{"path":"a.html","<k&>":"<p>1 & 2</p>"}`
	var input ToolParams
	if err := json.Unmarshal([]byte(arguments), &input); err != nil {
		t.Fatal(err)
	}
	call := ProviderToolCall{ID: "a", Name: "write_file", Input: input}
	assistant, err := buildAssistantReplay(ProviderRoundResponse{ToolCalls: []ProviderToolCall{call}})
	if err != nil {
		t.Fatal(err)
	}
	for name, request := range map[string]ProviderRoundRequest{
		"turn": {Prompt: "p", NativeConversation: &NativeConversation{InitialPrompt: "p", Turns: []ProviderTurn{{
			ToolUseID: "a", ToolName: "write_file", ToolInput: input, ToolResultContent: json.RawMessage(`"ok"`),
		}}}},
		"round": {Prompt: "p", PriorRound: &ProviderToolRound{Assistant: assistant}},
	} {
		built, err := BuildCompatibleChatToolRequest(
			CompatibleRoute{Profile: schemas.CompatibleProfileOpenAI, Model: "m"}, request)
		if err != nil {
			t.Fatal(err)
		}
		if want := `"arguments":` + encodeJSONString(arguments); !strings.Contains(string(built.Body), want) {
			t.Errorf("%s: body = %s, want %s", name, built.Body, want)
		}
	}
}
