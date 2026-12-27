package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func nativeTestPolicy() ToolsRoundPolicy {
	return ToolsRoundPolicy{
		Mode: leaf.ToolsRoundModeAuto, ExecutionCap: leaf.DefaultToolsMaxCallsPerTurn,
		MaxResponseCalls: leaf.DefaultToolsMaxResponseCalls,
		MaxArgumentBytes: leaf.DefaultToolsMaxCallArgumentBytes,
		MaxReplayBytes:   leaf.DefaultToolsMaxRoundReplayBytes, ResultTokenCap: leaf.DefaultToolsMaxResultTokens,
	}
}

func nativeTestCall(id, path string) ProviderToolCall {
	return ProviderToolCall{
		ID: id, Name: "read_file", Input: ToolParams{{Key: "path", Value: stringParamValue(path)}},
	}
}

func nativeTestCalls(count int) []ProviderToolCall {
	calls := make([]ProviderToolCall, count)
	for index := range calls {
		calls[index] = nativeTestCall(fmt.Sprintf("call-%d", index), "a.txt")
	}
	return calls
}

func successResult(id, data string) ToolCallResult {
	return ToolCallResult{ID: id, Success: true, Data: json.RawMessage(data)}
}

func TestNativeRoundLifecycle(t *testing.T) {
	t.Run("valid round completes", assertNativeRoundCompletes)
	t.Run("invalid provider rounds refuse", assertNativeRoundRefusals)
	t.Run("results must match the round", assertNativeResultRefusals)
	t.Run("whitespace of arguments is not kept", assertNativeArgumentsCompact)
}

// assertNativeArgumentsCompact completes a round whose arguments are below the byte limit only without whitespace.
func assertNativeArgumentsCompact(t *testing.T) {
	t.Helper()
	call := nativeTestCall("a", "")
	call.Input[0].Value = json.RawMessage(`{"x":` + strings.Repeat(" ", 1<<20) + `["a  <b", 1.50]}`)
	sent := len(call.Input[0].Value)
	round, err := AdmitNativeRound(ProviderRoundResponse{ToolCalls: []ProviderToolCall{call}}, nativeTestPolicy(), nil)
	if err != nil {
		t.Fatal(err)
	}
	done, err := CompleteNativeRound(round, []ToolCallResult{successResult("a", `{}`)}, nativeTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	kept := done.Turns()[0].ToolInput[0].Value
	if string(kept) != `{"x":["a  <b",1.50]}` || cap(round.pending.calls[0].original.Input[0].Value) > 1024 {
		t.Fatalf("kept %d bytes of the arguments: %.100s", len(kept), kept)
	}
	if len(call.Input[0].Value) != sent {
		t.Fatal("the reply for the worker changed")
	}
}

func assertNativeRoundCompletes(t *testing.T) {
	t.Helper()
	reasoning, failure := "because", `no "file"`
	resp := ProviderRoundResponse{
		Content: "text", ReasoningContent: &reasoning,
		ToolCalls: []ProviderToolCall{nativeTestCall("a", "1.txt"), nativeTestCall("b", "2.txt")},
	}
	round, err := AdmitNativeRound(resp, nativeTestPolicy(), map[string]struct{}{"earlier": {}})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 3*4*leaf.DefaultToolsMaxResultTokens)
	done, err := CompleteNativeRound(round, []ToolCallResult{
		successResult("a", long), {ID: "b", Error: &failure},
	}, nativeTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	cut := long[:4*leaf.DefaultToolsMaxResultTokens] + leaf.PlanningToolResultTruncatedSuffix
	turn := func(id, path, result string, failed bool) ProviderTurn {
		return ProviderTurn{
			ToolUseID: id, ToolName: "read_file", ToolInput: nativeTestCall(id, path).Input,
			ToolResultContent: json.RawMessage(encodeJSONString(result)), ToolResultIsError: failed,
			ReasoningContent: &reasoning,
		}
	}
	want := []ProviderTurn{turn("a", "1.txt", cut, false), turn("b", "2.txt", `"no \"file\""`, true)}
	if got := done.Turns(); !reflect.DeepEqual(got, want) {
		t.Fatalf("turns = %.500v, want %.500v", got, want)
	}
	if done.Assistant.AssistantContent == nil || *done.Assistant.AssistantContent != "text" ||
		!strings.Contains(string(done.Assistant.RawToolCalls), `"id":"b"`) {
		t.Fatalf("assistant replay = %+v", done.Assistant)
	}
	assertNativeRequestBytes(t, done)
}

// assertNativeRequestBytes compares the early byte check with the messages of the built request.
func assertNativeRequestBytes(t *testing.T, round ProviderToolRound) {
	t.Helper()
	for name, request := range map[string]ProviderRoundRequest{
		"first request": {Prompt: "p"},
		"grouped round": {Prompt: "p", PriorRound: &round},
		"native conversation": {Prompt: "p", NativeConversation: &NativeConversation{
			InitialPrompt: "p", Turns: round.Turns(), RoundInstruction: "next",
		}},
	} {
		built, err := BuildCompatibleChatToolRequest(
			CompatibleRoute{Profile: schemas.CompatibleProfileOpenAI, Model: "m"}, request)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var body struct {
			Messages json.RawMessage `json:"messages"`
		}
		if err = json.Unmarshal(built.Body, &body); err != nil {
			t.Fatal(err)
		}
		size := int64(len(body.Messages))
		if NativeRequestOverBytes(request, size) || !NativeRequestOverBytes(request, size-1) {
			t.Errorf("%s: the byte check does not agree with the %d bytes of the messages", name, size)
		}
	}
}

func assertNativeRoundRefusals(t *testing.T) {
	t.Helper()
	argument := func(size int) []ProviderToolCall {
		call := nativeTestCall("a", "")
		call.Input[0].Value = stringParamValue(strings.Repeat("x", size-len(`{"path":""}`)))
		return []ProviderToolCall{call}
	}
	markup := func(size int) []ProviderToolCall {
		call := nativeTestCall("a", "")
		call.Input[0] = ToolParam{Key: "<", Value: stringParamValue(strings.Repeat("<", size-len(`{"<":""}`)))}
		return []ProviderToolCall{call}
	}
	raw := func(id, value string) []ProviderToolCall {
		return []ProviderToolCall{{ID: id, Name: "read_file", Input: ToolParams{
			{Key: "path", Value: json.RawMessage(value)},
		}}}
	}
	double := raw("a", `"x"`)
	double[0].Input = append(double[0].Input, double[0].Input[0])
	for name, tt := range map[string]struct {
		calls   []ProviderToolCall
		content string
		valid   bool
	}{
		"64 calls":              {calls: nativeTestCalls(64), valid: true},
		"65 calls":              {calls: nativeTestCalls(65)},
		"no call":               {},
		"empty ID":              {calls: raw("", `"x"`)},
		"blank ID":              {calls: raw(" ", `"x"`)},
		"repeated ID":           {calls: append(nativeTestCalls(1), nativeTestCalls(1)...)},
		"earlier ID":            {calls: raw("earlier", `"x"`)},
		"ID of 512 bytes":       {calls: raw(strings.Repeat("i", 512), `"x"`), valid: true},
		"ID of 513 bytes":       {calls: raw(strings.Repeat("i", 513), `"x"`)},
		"arguments of 65536":    {calls: argument(65536), valid: true},
		"arguments of 65537":    {calls: argument(65537)},
		"65536 bytes of <":      {calls: markup(65536), valid: true},
		"65537 bytes of <":      {calls: markup(65537)},
		"no JSON object":        {calls: []ProviderToolCall{{ID: "a", Name: "read_file"}}, valid: true},
		"repeated argument":     {calls: double},
		"repeated inner member": {calls: raw("a", `{"x":1,"x":2}`)},
		"half surrogate":        {calls: raw("a", `"\ud800"`)},
		"replay over 1 MiB":     {calls: raw("a", `"x"`), content: strings.Repeat("x", 1<<20)},
	} {
		resp := ProviderRoundResponse{Content: tt.content, ToolCalls: tt.calls}
		_, err := AdmitNativeRound(resp, nativeTestPolicy(), map[string]struct{}{"earlier": {}})
		if (err == nil) != tt.valid {
			t.Errorf("%s: error = %v, want valid %t", name, err, tt.valid)
		}
	}
}

func assertNativeResultRefusals(t *testing.T) {
	t.Helper()
	round, err := AdmitNativeRound(ProviderRoundResponse{ToolCalls: nativeTestCalls(2)}, nativeTestPolicy(), nil)
	if err != nil {
		t.Fatal(err)
	}
	first, second := successResult("call-0", `{}`), successResult("call-1", `{}`)
	for name, results := range map[string][]ToolCallResult{
		"none": nil, "missing": {first}, "extra": {first, second, successResult("call-2", `{}`)},
		"swapped": {second, first}, "unknown": {first, successResult("other", `{}`)}, "repeated": {first, first},
	} {
		if _, err = CompleteNativeRound(round, results, nativeTestPolicy()); !errors.Is(err, ErrNativeResults) {
			t.Errorf("%s: error = %v, want ErrNativeResults", name, err)
		}
	}
	small := nativeTestPolicy()
	small.MaxReplayBytes = 1000
	large := successResult("call-1", `"`+strings.Repeat("x", 1000)+`"`)
	if _, err = CompleteNativeRound(round, []ToolCallResult{first, large}, small); err == nil ||
		errors.Is(err, ErrNativeResults) {
		t.Errorf("results over the replay limit: error = %v", err)
	}
	if _, err = CompleteNativeRound(round, []ToolCallResult{first, second}, nativeTestPolicy()); err != nil {
		t.Errorf("the refusals changed the round: %v", err)
	}
}

func TestParseNativeToolResponse(t *testing.T) {
	calls := []ProviderToolCall{nativeTestCall("a", "1.txt"), {ID: "b", Name: "unknown"}}
	const complete = "THOUGHT: done\nSTATUS: COMPLETE\nSUMMARY: done"
	got := ParseNativeToolResponse(ProviderRoundResponse{Content: complete, ToolCalls: calls})
	want := ReactResponse{Actions: []ReactAction{
		{Tool: "read_file", Params: calls[0].Input}, {Tool: "unknown"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reply with calls = %+v, want %+v", got, want)
	}
	got = ParseNativeToolResponse(ProviderRoundResponse{Content: "The step is finished."})
	if !reflect.DeepEqual(got, ReactResponse{IsComplete: true}) {
		t.Errorf("reply without calls = %+v, want a complete reply", got)
	}
}
