package l0

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

// OpenRouterStructuredPlan carries one structured-output wire mode.
type OpenRouterStructuredPlan struct {
	Mode              string
	Reason            string
	ResponseFormat    json.RawMessage
	PromptInstruction string
}

// PlanOpenRouterOutput validates a bounded JSON Schema object and wraps it as an OpenRouter json_schema request.
func PlanOpenRouterOutput(schema json.RawMessage) (OpenRouterStructuredPlan, error) {
	value, err := parseOpenRouterSchema(schema)
	if err != nil {
		return OpenRouterStructuredPlan{}, err
	}
	format, err := json.Marshal(map[string]any{
		openRouterKeywordType: openRouterStructuredModeJSONSchema,
		"json_schema": map[string]any{
			openRouterKeywordName: openRouterStructuredSchemaName, "strict": true, "schema": value,
		},
	})
	if err != nil {
		return OpenRouterStructuredPlan{}, ErrCompatibleResponseInvalid
	}
	return OpenRouterStructuredPlan{Mode: openRouterStructuredModeJSONSchema, ResponseFormat: format}, nil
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

// CompleteOpenRouterStructuredOutput checks that a structured reply is valid JSON and compacts it.
func CompleteOpenRouterStructuredOutput(
	result OpenRouterResult, schema json.RawMessage, _ OpenRouterStructuredPlan,
) (OpenRouterResult, error) {
	if len(result.ToolCalls) > 0 {
		return result, nil
	}
	if _, err := parseOpenRouterSchema(schema); err != nil {
		return OpenRouterResult{}, err
	}
	if !isSingleValidJSON(result.Content) {
		return OpenRouterResult{}, ErrCompatibleResponseInvalid
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(result.Content)); err != nil {
		return OpenRouterResult{}, ErrCompatibleResponseInvalid
	}
	result.Content = compact.String()
	return result, nil
}

func isSingleValidJSON(content string) bool {
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return false
	}
	var extra any
	return decoder.Decode(&extra) != nil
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
	return root, nil
}
