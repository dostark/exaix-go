package workeripc

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const executionTestToken = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"

func executionRequestLine(t *testing.T, execution, parseErrors string) []byte {
	t.Helper()
	line := `{"v":1,"op":"execution_complete","token":"` + executionTestToken + `","execution":` + execution
	if parseErrors != "" {
		line += `,"parse_errors":` + parseErrors
	}
	return []byte(line + "}\n")
}

func assertExecutionRequestRefusal(t *testing.T, line []byte) {
	t.Helper()
	if _, refused, ok := decodeRequest(line, executionTestToken); ok ||
		refused.Reason != attempt.IPCReasonBadRequest {
		t.Fatalf("request accepted or wrong refusal: %+v", refused)
	}
}

func TestExecutionFrameBounds(t *testing.T) {
	t.Run("valid request and response round trip", testExecutionRoundTrip)
	t.Run("request over 2 MiB refuses", testExecutionRequestOverLimit)
	t.Run("response over 1 MiB refuses", testExecutionResponseOverLimit)
	t.Run("unknown members refuse", testExecutionUnknownMembers)
	t.Run("wrong call index refuses", testExecutionWrongCallIndex)
	t.Run("bad JSON refuses", testExecutionBadJSON)
	t.Run("invalid temperature and max tokens refuse", testExecutionInvalidOptions)
	t.Run("oversized parse errors refuse", testExecutionOversizedParseErrors)
	t.Run("small ops keep 16 KiB bound", testExecutionSmallOpBound)
}

func testExecutionRoundTrip(t *testing.T) {
	maxTokens := int64(leaf.ReactDefaultMaxTokens)
	temperature := leaf.ReactDefaultTemperature
	call := l0.ProviderRoundRequest{
		Prompt: "execution prompt", CallIndex: 1, MaxTokens: &maxTokens, Temperature: &temperature,
	}
	raw, err := EncodeExecutionRequest(call)
	if err != nil {
		t.Fatalf("EncodeExecutionRequest: %v", err)
	}
	decoded, err := DecodeExecutionRequest(raw)
	if err != nil || !reflect.DeepEqual(decoded, call) {
		t.Fatalf("DecodeExecutionRequest = %+v, %v; want %+v", decoded, err, call)
	}
	response := l0.ProviderRoundResponse{
		Model: "fixture", Content: "done", FinishReason: leaf.ProviderFinishStop,
		PromptTokens: 11, CompletionTokens: 7,
	}
	encoded, err := EncodeExecutionResponse(response)
	if err != nil {
		t.Fatalf("EncodeExecutionResponse: %v", err)
	}
	got, err := DecodeExecutionResponse(encoded)
	if err != nil || !reflect.DeepEqual(got, response) {
		t.Fatalf("DecodeExecutionResponse = %+v, %v; want %+v", got, err, response)
	}
}

func testExecutionRequestOverLimit(t *testing.T) {
	line := bytes.Repeat([]byte("x"), MaxExecutionRequestBytes+1)
	assertExecutionRequestRefusal(t, line)
	huge := json.RawMessage(bytes.Repeat([]byte("x"), MaxExecutionRequestBytes+1))
	if _, err := Send(t.Context(), "/nonexistent/worker.sock", Request{
		Op: attempt.IPCOpExecutionComplete, Token: executionTestToken, Execution: &huge,
	}); err == nil {
		t.Fatal("Send accepted an execution request over 2 MiB")
	}
}

func testExecutionResponseOverLimit(t *testing.T) {
	response := l0.ProviderRoundResponse{
		Model: "fixture", Content: strings.Repeat("x", MaxExecutionResponseBytes+1),
		FinishReason: leaf.ProviderFinishStop,
	}
	if _, err := EncodeExecutionResponse(response); err == nil {
		t.Fatal("EncodeExecutionResponse accepted a response over 1 MiB")
	}
	raw := []byte(`{"model":"fixture","content":"` + strings.Repeat("x", MaxExecutionResponseBytes+1) +
		`","finish_reason":"stop","prompt_tokens":0,"completion_tokens":0}`)
	if _, err := DecodeExecutionResponse(raw); err == nil {
		t.Fatal("DecodeExecutionResponse accepted a response over 1 MiB")
	}
	line := append([]byte(`{"v":1,"ok":true,"execution":`), raw...)
	line = append(line, '}', '\n')
	if _, ok := decodeExecutionResponseLine(line); ok {
		t.Fatal("decodeExecutionResponseLine accepted a response over 1 MiB")
	}
}

func testExecutionUnknownMembers(t *testing.T) {
	if _, err := DecodeExecutionRequest([]byte(`{"prompt":"p","call_index":1,"extra":1}`)); err == nil {
		t.Fatal("DecodeExecutionRequest accepted an unknown member")
	}
	rawResponse := `{"model":"m","content":"c","finish_reason":"stop","extra":1}`
	if _, err := DecodeExecutionResponse([]byte(rawResponse)); err == nil {
		t.Fatal("DecodeExecutionResponse accepted an unknown member")
	}
	assertExecutionRequestRefusal(t, executionRequestLine(t,
		`{"prompt":"p","call_index":1,"extra":1}`, ""))
}

func testExecutionWrongCallIndex(t *testing.T) {
	for _, execution := range []string{
		`{"prompt":"p","call_index":0}`,
		`{"prompt":"p","call_index":-1}`,
		`{"prompt":"p","call_index":101}`,
		`{"prompt":"p","call_index":1.5}`,
		`{"prompt":"p"}`,
		`{"prompt":"p","call_index":"1"}`,
	} {
		if _, err := DecodeExecutionRequest([]byte(execution)); err == nil {
			t.Errorf("DecodeExecutionRequest accepted %s", execution)
		}
	}
}

func testExecutionBadJSON(t *testing.T) {
	if _, err := DecodeExecutionRequest([]byte(`{"prompt":`)); err == nil {
		t.Fatal("DecodeExecutionRequest accepted bad JSON")
	}
	assertExecutionRequestRefusal(t, executionRequestLine(t, `{"prompt":`, ""))
}

func testExecutionInvalidOptions(t *testing.T) {
	for _, execution := range []string{
		`{"prompt":"p","call_index":1,"temperature":-0.1}`,
		`{"prompt":"p","call_index":1,"temperature":2.1}`,
		`{"prompt":"p","call_index":1,"temperature":"0.1"}`,
		`{"prompt":"p","call_index":1,"temperature":null}`,
		`{"prompt":"p","call_index":1,"max_tokens":99}`,
		`{"prompt":"p","call_index":1,"max_tokens":100001}`,
		`{"prompt":"p","call_index":1,"max_tokens":0}`,
		`{"prompt":"p","call_index":1,"max_tokens":1.5}`,
		`{"prompt":"p","call_index":1,"max_tokens":"8192"}`,
		`{"prompt":"p","call_index":1,"max_tokens":null}`,
	} {
		if _, err := DecodeExecutionRequest([]byte(execution)); err == nil {
			t.Errorf("DecodeExecutionRequest accepted %s", execution)
		}
	}
}

func testExecutionOversizedParseErrors(t *testing.T) {
	many := make([]string, attempt.MaxReportedParseErrors+1)
	for index := range many {
		many[index] = `{"iteration":1,"error":"parse error"}`
	}
	cases := map[string]string{
		"count":        "[" + strings.Join(many, ",") + "]",
		"iteration0":   `[{"iteration":0,"error":"parse error"}]`,
		"iteration101": `[{"iteration":101,"error":"parse error"}]`,
		"empty":        `[{"iteration":1,"error":""}]`,
		"too long":     `[{"iteration":1,"error":"` + strings.Repeat("x", attempt.MaxParseErrorBytes+1) + `"}]`,
		"control":      `[{"iteration":1,"error":"bad\nline"}]`,
		"duplicate":    `[{"iteration":1,"error":"same"},{"iteration":1,"error":"same"}]`,
		"unknown":      `[{"iteration":1,"error":"same","extra":1}]`,
		"null":         `null`,
	}
	for name, parseErrors := range cases {
		t.Run(name, func(t *testing.T) {
			assertExecutionRequestRefusal(t, executionRequestLine(t,
				`{"prompt":"p","call_index":1}`, parseErrors))
		})
	}
	valid := executionRequestLine(t, `{"prompt":"p","call_index":1}`,
		`[{"iteration":1,"error":"invalid TOML action block"}]`)
	req, refused, ok := decodeRequest(valid, executionTestToken)
	if !ok || len(req.ParseErrors) != 1 || req.ParseErrors[0].Error != "invalid TOML action block" {
		t.Fatalf("valid parse errors refused: %+v", refused)
	}
}

func testExecutionSmallOpBound(t *testing.T) {
	line := []byte(`{"v":1,"op":"ping","token":"` + executionTestToken + `","prompt":"` +
		strings.Repeat("x", MaxLineBytes) + `"}` + "\n")
	assertExecutionRequestRefusal(t, line)
	prompt := strings.Repeat("x", MaxLineBytes)
	if _, err := Send(t.Context(), "/nonexistent/worker.sock", Request{
		Op: attempt.IPCOpProviderComplete, Token: executionTestToken, Prompt: &prompt,
	}); err == nil {
		t.Fatal("Send accepted a small op over 16 KiB")
	}
}
