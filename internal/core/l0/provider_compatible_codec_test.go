package l0

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	fixtureProvider = "openai-chat-compat-fixture-v1"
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
	var localCases int
	for _, tc := range ref.Requests {
		if tc.Profile != schemas.CompatibleProfileLocalTest {
			continue
		}
		localCases++
		ai := localCodecConfig()
		if tc.Options != nil {
			ai.MaxTokens = schemas.Set(tc.Options.MaxTokens)
			ai.Temperature = schemas.Set(tc.Options.Temperature)
		}
		route, err := ResolveCompatibleRoute(&ai)
		if err != nil {
			t.Fatal(err)
		}
		request, err := BuildCompatibleChatRequest(route, tc.Prompt)
		if err != nil || string(request.Body) != tc.Body {
			t.Fatalf("BuildCompatibleChatRequest: got %q, %v; want %q", request.Body, err, tc.Body)
		}
		want := sha256.Sum256([]byte(tc.Body))
		if request.SHA256.String() != hex.EncodeToString(want[:]) {
			t.Fatalf("wrong digest: %s", request.SHA256)
		}
	}
	if localCases != 2 {
		t.Fatalf("local request cases = %d, want unset and explicit options", localCases)
	}
	testCompatiblePromptBound(t)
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
	for _, tc := range ref.Responses {
		t.Run(tc.ID, func(t *testing.T) {
			assertCompatibleResponseCase(t, tc)
		})
	}
	testCompatibleStrictResponse(t, ref.Responses[0].Raw)
}

func assertCompatibleResponseCase(t *testing.T, tc codecResponseReference) {
	t.Helper()
	capBytes := len(tc.Raw)
	if tc.Cap != 0 {
		capBytes = tc.Cap
	}
	result, err := ParseCompatibleChatResponse([]byte(tc.Raw), CompatibleRoute{MaxResponseBytes: capBytes})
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

func testCompatibleStrictResponse(t *testing.T, valid string) {
	t.Helper()
	const assistant = `"role":"assistant"`
	tests := map[string]string{
		"null cached count":  strings.Replace(valid, `"cached_tokens":2`, `"cached_tokens":null`, 1),
		"null token details": strings.Replace(valid, `{"cached_tokens":2}`, "null", 1),
		"rounded fraction":   strings.Replace(valid, `"prompt_tokens":11`, `"prompt_tokens":11.0000000000000001`, 1),
		"exponent count":     strings.Replace(valid, `"prompt_tokens":11`, `"prompt_tokens":11e0`, 1),
		"null tools":         strings.Replace(valid, assistant, assistant+`,"tool_calls":null`, 1),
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
	ref := loadCodecReference(t)
	route := CompatibleRoute{
		ProviderID: fixtureProvider, Model: fixtureModel, MaxResponseBytes: len(ref.Responses[0].Raw),
	}
	result, err := ParseCompatibleChatResponse([]byte(ref.Responses[0].Raw), route)
	if err != nil {
		t.Fatal(err)
	}
	success := ref.Traces.Success.Events
	if success[0].Action != CompatibleCallStarted || success[1].Action != CompatibleCallCompleted ||
		success[2].Action != CompatibleUsageRecorded || ref.Traces.Failure.Events[1].Action != CompatibleCallFailed {
		t.Fatal("event actions differ from the frozen trace")
	}
	if got := BuildCompatibleCallStarted(route, "a🙂", fixtureTraceID).PromptLength; got != 3 {
		t.Fatalf("UTF-16 prompt length = %d, want 3", got)
	}
	assertJSONValues(t, BuildCompatibleCallStarted(route, ref.Requests[0].Prompt, fixtureTraceID), success[0].Payload)
	assertJSONValues(t, BuildCompatibleCallCompleted(route, result, fixtureTraceID, 0), success[1].Payload)
	assertJSONValues(t, BuildCompatibleUsage(route, result), success[2].Payload)
	var failure map[string]json.RawMessage
	if err := json.Unmarshal(ref.Traces.Failure.Events[1].Payload, &failure); err != nil {
		t.Fatal(err)
	}
	failure["error"] = json.RawMessage(`"response_invalid"`)
	failure["error_type"] = json.RawMessage(`"ProviderError"`)
	failure["providerReasonCode"] = json.RawMessage(`"response_invalid"`)
	assertJSONValues(t, BuildCompatibleCallFailed(route, leaf.ProviderResponseInvalid, fixtureTraceID, 0), failure)
	got := BuildCompatibleCallFailed(route, leaf.ProviderReason("opaque remote error"), fixtureTraceID, 0)
	if got.Error != leaf.ProviderErrorReason {
		t.Fatalf("non-vocabulary error escaped redaction: %v", got)
	}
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
