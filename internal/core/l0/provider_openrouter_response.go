package l0

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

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
