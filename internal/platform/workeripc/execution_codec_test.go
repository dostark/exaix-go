package workeripc

import (
	"bytes"
	"encoding/json"
	"errors"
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
	if _, err := Send(t.Context(), "/nonexistent/worker.sock", Request{
		Op: attempt.IPCOpPing, Token: strings.Repeat("a", MaxLineBytes),
	}); err == nil {
		t.Fatal("Send accepted a small op over 16 KiB")
	}
}

func resultsLine(t *testing.T, op, results string) []byte {
	t.Helper()
	line := `{"v":1,"op":"` + op + `","token":"` + executionTestToken + `","tool_results":` + results
	if op == attempt.IPCOpExecutionComplete {
		line += `,"execution":{"prompt":"p","call_index":2}`
	}
	return []byte(line + "}\n")
}

func TestExecutionToolResultsCodec(t *testing.T) {
	entry := func(id, content string) string {
		return `{"id":"` + id + `","content":"` + content + `","is_error":false}`
	}
	list := func(count int) string {
		return "[" + strings.Repeat(entry("a", "")+",", count-1) + entry("a", "") + "]"
	}
	for name, results := range map[string]string{
		"128 entries":       list(attempt.MaxToolResultEntries),
		"ID of 512 bytes":   "[" + entry(strings.Repeat("i", leaf.MaxToolCallIDBytes), "x") + "]",
		"content of 64 KiB": "[" + entry("a", strings.Repeat("x", attempt.MaxToolResultBytes)) + "]",
	} {
		if _, refused, ok := decodeRequest(resultsLine(t, "execution_complete", results), executionTestToken); !ok {
			t.Errorf("%s refused: %+v", name, refused)
		}
	}
	for name, results := range map[string]string{
		"129 entries": list(attempt.MaxToolResultEntries + 1), "null": "null", "no array": entry("a", "x"),
		"empty ID":                "[" + entry("", "x") + "]",
		"ID of 513 bytes":         "[" + entry(strings.Repeat("i", leaf.MaxToolCallIDBytes+1), "x") + "]",
		"content over 64 KiB":     "[" + entry("a", strings.Repeat("x", attempt.MaxToolResultBytes+1)) + "]",
		"invalid UTF-8 content":   "[" + entry("a", "\xff") + "]",
		"invalid UTF-8 ID":        "[" + entry("\xff", "x") + "]",
		"unknown member":          `[{"id":"a","content":"x","is_error":false,"name":"read_file"}]`,
		"missing is_error":        `[{"id":"a","content":"x"}]`,
		"missing content":         `[{"id":"a","is_error":false}]`,
		"null content":            `[{"id":"a","content":null,"is_error":false}]`,
		"repeated member":         `[{"id":"a","id":"b","content":"x","is_error":false}]`,
		"line of more than 2 MiB": "[" + entry("a", strings.Repeat("x", MaxExecutionRequestBytes)) + "]",
	} {
		t.Run(name, func(t *testing.T) {
			assertExecutionRequestRefusal(t, resultsLine(t, "execution_complete", results))
		})
	}
	for _, op := range []string{attempt.IPCOpPing, attempt.IPCOpReportResult} {
		assertExecutionRequestRefusal(t, resultsLine(t, op, "[]"))
	}
	for _, member := range []string{
		`"tools":[]`, `"tool_choice":"auto"`, `"prior_round":{}`, `"native_conversation":{}`, `"disable_parallel":true`,
	} {
		assertExecutionRequestRefusal(t, executionRequestLine(t, `{"prompt":"p","call_index":2,`+member+`}`, ""))
	}
	assertToolResultsSend(t)
	assertToolCallInputRoundTrip(t)
}

func assertToolResultsSend(t *testing.T) {
	t.Helper()
	raw := json.RawMessage(`{"prompt":"p","call_index":2}`)
	request := Request{
		Version: ProtocolVersion, Op: attempt.IPCOpExecutionComplete, Token: executionTestToken, Execution: &raw,
		ToolResults: []attempt.ToolResultEntry{{ID: "a", Content: "<\"é\n"}, {ID: "b", Content: "no", IsError: true}},
	}
	line, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	got, _, ok := decodeRequest(append(line, '\n'), executionTestToken)
	if !ok || !reflect.DeepEqual(got.ToolResults, request.ToolResults) {
		t.Errorf("round trip = %+v, %t, want %+v", got.ToolResults, ok, request.ToolResults)
	}
	request.ToolResults[0].Content = strings.Repeat("x", MaxExecutionRequestBytes)
	if _, err = Send(t.Context(), "/nonexistent/worker.sock", request); !errors.Is(err, ErrExecutionFrame) {
		t.Errorf("Send of a line over 2 MiB = %v, want %v", err, ErrExecutionFrame)
	}
}

func runCommandLine(t *testing.T, token, body string) []byte {
	t.Helper()
	line := `{"v":1,"op":"run_command","token":"` + token + `"`
	if body != "" {
		line += `,"run_command":` + body
	}
	return []byte(line + "}\n")
}

func TestRunCommandCodec(t *testing.T) {
	t.Run("request round trip", testRunCommandRequestRoundTrip)
	t.Run("authenticated request accepted", testRunCommandAuthenticatedDecode)
	t.Run("refuses unauthorized bad and oversized requests", testRunCommandRequestRefusals)
	t.Run("response round trip and bounds", testRunCommandResponseCodec)
	assertRunCommandClientEncode(t)
}

func testRunCommandRequestRoundTrip(t *testing.T) {
	request := RunCommandRequest{Command: "go", Args: []string{"test", "./..."}, Cwd: "pkg/sub"}
	raw, err := EncodeRunCommandRequest(request)
	if err != nil {
		t.Fatalf("EncodeRunCommandRequest: %v", err)
	}
	decoded, err := DecodeRunCommandRequest(raw)
	if err != nil || !reflect.DeepEqual(decoded, request) {
		t.Fatalf("DecodeRunCommandRequest = %+v, %v; want %+v", decoded, err, request)
	}
}

func testRunCommandAuthenticatedDecode(t *testing.T) {
	line := runCommandLine(t, executionTestToken, `{"command":"go","args":["test","./..."],"cwd":"pkg"}`)
	req, refused, ok := decodeRequest(line, executionTestToken)
	if !ok || req.RunCommand == nil || req.RunCommand.Command != "go" ||
		!reflect.DeepEqual(req.RunCommand.Args, []string{"test", "./..."}) || req.RunCommand.Cwd != "pkg" {
		t.Fatalf("decodeRequest = %+v, refused %+v, ok %t", req.RunCommand, refused, ok)
	}
}

func assertRunCommandRequestRefused(t *testing.T, line []byte, wantReason string) {
	t.Helper()
	if _, refused, ok := decodeRequest(line, executionTestToken); ok || refused.Reason != wantReason {
		t.Fatalf("request accepted or wrong refusal: ok=%t refused=%+v, want %s", ok, refused, wantReason)
	}
}

func testRunCommandRequestRefusals(t *testing.T) {
	assertRunCommandRequestRefused(t, runCommandLine(t, strings.Repeat("b", 64), `{"command":"go"}`),
		attempt.IPCReasonUnauthorized)
	assertRunCommandBadRequestBodyRefusals(t)
	assertRunCommandStrayMemberRefusals(t)
}

func assertRunCommandBadRequestBodyRefusals(t *testing.T) {
	t.Helper()
	for name, body := range map[string]string{
		"missing":       "",
		"null":          "null",
		"empty command": `{"command":""}`,
		"unknown field": `{"command":"go","extra":true}`,
		"bad args":      `{"command":"go","args":"test"}`,
		"null cwd":      `{"command":"go","cwd":null}`,
		"null body":     `{"command":null}`,
		"invalid utf8":  "{\"command\":\"go\",\"args\":[\"\xff\"]}",
	} {
		t.Run(name, func(t *testing.T) {
			assertRunCommandRequestRefused(t, runCommandLine(t, executionTestToken, body),
				attempt.IPCReasonBadRequest)
		})
	}
	overLimit := runCommandLine(t, executionTestToken,
		`{"command":"go","args":["`+strings.Repeat("x", MaxRunCommandRequestBytes)+`"]}`)
	assertRunCommandRequestRefused(t, overLimit, attempt.IPCReasonBadRequest)
}

func assertRunCommandStrayMemberRefusals(t *testing.T) {
	t.Helper()
	for _, member := range []string{
		`"execution":{"prompt":"p","call_index":1}`, `"report":{"assets":[]}`,
		`"parse_errors":[]`, `"tool_results":[]`,
	} {
		line := runCommandLine(t, executionTestToken, `{"command":"go"}`)
		line = append(line[:len(line)-2], []byte(","+member+"}\n")...)
		assertRunCommandRequestRefused(t, line, attempt.IPCReasonBadRequest)
	}
	small := []byte(`{"v":1,"op":"ping","token":"` + executionTestToken +
		`","run_command":{"command":"go"}}` + "\n")
	assertRunCommandRequestRefused(t, small, attempt.IPCReasonBadRequest)
	execution := []byte(`{"v":1,"op":"execution_complete","token":"` + executionTestToken +
		`","execution":{"prompt":"p","call_index":1},"run_command":{"command":"go"}}` + "\n")
	assertRunCommandRequestRefused(t, execution, attempt.IPCReasonBadRequest)
}

func testRunCommandResponseCodec(t *testing.T) {
	result := RunCommandResult{ExitCode: 7, Stdout: "out", Stderr: "err", Truncated: true}
	raw, err := EncodeRunCommandResult(result)
	if err != nil {
		t.Fatalf("EncodeRunCommandResult: %v", err)
	}
	decoded, err := DecodeRunCommandResult(raw)
	if err != nil || !reflect.DeepEqual(decoded, result) {
		t.Fatalf("DecodeRunCommandResult = %+v, %v; want %+v", decoded, err, result)
	}
	line := append([]byte(`{"v":1,"ok":true,"run_command":`), raw...)
	line = append(line, '}', '\n')
	resp, ok := decodeRunCommandResponseLine(line)
	if !ok || !resp.OK || resp.RunCommand == nil {
		t.Fatalf("decodeRunCommandResponseLine = %+v, ok=%t", resp, ok)
	}
	assertRunCommandBadResultRefusals(t)
	assertRunCommandBadResponseLines(t, string(raw))
	unauthorized := []byte(`{"v":1,"ok":false,"error":"unauthorized"}` + "\n")
	resp, ok = decodeRunCommandResponseLine(unauthorized)
	if !ok || resp.OK || resp.Error != attempt.IPCReasonUnauthorized {
		t.Fatalf("unauthorized response = %+v, ok=%t", resp, ok)
	}
}

func assertRunCommandBadResultRefusals(t *testing.T) {
	t.Helper()
	for name, bad := range map[string]string{
		"unknown member": `{"exit_code":0,"stdout":"","stderr":"","truncated":false,"extra":1}`,
		"missing exit":   `{"stdout":"","stderr":"","truncated":false}`,
		"missing stdout": `{"exit_code":0,"stderr":"","truncated":false}`,
		"missing stderr": `{"exit_code":0,"stdout":"","truncated":false}`,
		"missing trunc":  `{"exit_code":0,"stdout":"","stderr":""}`,
		"bad exit":       `{"exit_code":-2,"stdout":"","stderr":"","truncated":false}`,
		"bad exit high":  `{"exit_code":256,"stdout":"","stderr":"","truncated":false}`,
		"wrong type":     `{"exit_code":"0","stdout":"","stderr":"","truncated":false}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeRunCommandResult([]byte(bad)); !errors.Is(err, ErrRunCommandFrame) {
				t.Fatalf("DecodeRunCommandResult error = %v, want ErrRunCommandFrame", err)
			}
		})
	}
	oversized := RunCommandResult{ExitCode: 0, Stdout: strings.Repeat("x", MaxRunCommandResponseBytes+1)}
	if _, err := EncodeRunCommandResult(oversized); !errors.Is(err, ErrRunCommandFrame) {
		t.Fatalf("EncodeRunCommandResult oversized error = %v, want ErrRunCommandFrame", err)
	}
}

func assertRunCommandBadResponseLines(t *testing.T, raw string) {
	t.Helper()
	for name, line := range map[string]string{
		"wrong version":   `{"v":2,"ok":true,"run_command":` + raw + `}` + "\n",
		"missing body":    `{"v":1,"ok":true}` + "\n",
		"ok with error":   `{"v":1,"ok":true,"error":"bad_request","run_command":` + raw + `}` + "\n",
		"error with body": `{"v":1,"ok":false,"error":"bad_request","run_command":` + raw + `}` + "\n",
		"unknown error":   `{"v":1,"ok":false,"error":"other"}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, handled := decodeRunCommandResponseLine([]byte(line)); handled {
				t.Fatalf("decodeRunCommandResponseLine accepted %s", name)
			}
		})
	}
}

func assertRunCommandClientEncode(t *testing.T) {
	t.Helper()
	request := Request{
		Version: ProtocolVersion, Op: attempt.IPCOpRunCommand, Token: executionTestToken,
		RunCommand: &RunCommandRequest{Command: "go", Args: []string{strings.Repeat("x", MaxRunCommandRequestBytes)}},
	}
	if _, err := Send(t.Context(), "/nonexistent/worker.sock", request); !errors.Is(err, ErrRunCommandFrame) {
		t.Fatalf("Send oversized run_command error = %v, want ErrRunCommandFrame", err)
	}
}

// assertToolCallInputRoundTrip checks that the worker can tell invalid arguments from an empty object.
func assertToolCallInputRoundTrip(t *testing.T) {
	t.Helper()
	response := l0.ProviderRoundResponse{ToolCalls: []l0.ProviderToolCall{
		{ID: "a", Name: "read_file"},
		{ID: "b", Name: "read_file", Input: l0.ToolParams{}},
		{ID: "c", Name: "read_file", Input: l0.ToolParams{{Key: "path", Value: json.RawMessage(`"a.txt"`)}}},
	}}
	raw, err := EncodeExecutionResponse(response)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeExecutionResponse(raw)
	if err != nil || !reflect.DeepEqual(got, response) {
		t.Errorf("tool calls = %+v, %v, want %+v", got, err, response)
	}
}
