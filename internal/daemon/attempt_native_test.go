package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const nativeTestPrompt = "execution prompt"

func nativeTestSpec(replay l0.ReplayMode) *NativeExecutionSpec {
	return &NativeExecutionSpec{
		Policy: l0.ToolsRoundPolicy{
			Mode: leaf.ToolsRoundModeAuto, ExecutionCap: leaf.DefaultToolsMaxCallsPerTurn,
			MaxResponseCalls: leaf.DefaultToolsMaxResponseCalls,
			MaxArgumentBytes: leaf.DefaultToolsMaxCallArgumentBytes,
			MaxReplayBytes:   leaf.DefaultToolsMaxRoundReplayBytes, ResultTokenCap: leaf.DefaultToolsMaxResultTokens,
		},
		Replay: replay, PromptTokenLimit: 20000,
	}
}

func nativeTestReply(ids ...string) l0.ProviderRoundResponse {
	reasoning := "because"
	reply := l0.ProviderRoundResponse{
		Model: "fixture", Content: "text", FinishReason: "tool_calls", StopReason: "tool_use",
		ReasoningContent: &reasoning, ReasoningDetails: []json.RawMessage{json.RawMessage(`{"why":"because"}`)},
		PromptTokens: 11, CompletionTokens: 7,
	}
	for _, id := range ids {
		reply.ToolCalls = append(reply.ToolCalls, l0.ProviderToolCall{
			ID: id, Name: "read_file", RawArguments: `{"path":"a.txt"}`,
			Input: l0.ToolParams{{Key: "path", Value: json.RawMessage(`"a.txt"`)}},
		})
	}
	raw := make([]map[string]any, len(ids))
	for index, id := range ids {
		raw[index] = map[string]any{"id": id, "type": "function", "function": map[string]string{
			"name": "read_file", "arguments": `{"path":"a.txt"}`,
		}}
	}
	reply.RawToolCalls, _ = json.Marshal(raw)
	return reply
}

func nativeTestResults(ids ...string) []attempt.ToolResultEntry {
	results := make([]attempt.ToolResultEntry, len(ids))
	for index, id := range ids {
		results[index] = attempt.ToolResultEntry{ID: id, Content: `{"of":"` + id + `"}`}
	}
	return results
}

// nativeTestAttempt is one attempt whose provider asks for the calls <turn>a and <turn>b in each turn.
type nativeTestAttempt struct {
	provider *executionTestProvider
	journal  *executionTestJournal
	handler  *attemptHandler
}

func newNativeTestAttempt(t *testing.T, replay l0.ReplayMode) nativeTestAttempt {
	t.Helper()
	a := nativeTestAttempt{provider: &executionTestProvider{}, journal: &executionTestJournal{}}
	a.provider.onRound = func(_ context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error) {
		turn := call.Request.CallIndex
		return nativeTestReply(fmt.Sprintf("%da", turn), fmt.Sprintf("%db", turn)), nil
	}
	a.handler = newExecutionTestHandler(t, a.journal, a.provider, 10)
	a.handler.run.req.ExecuteStep.Native = nativeTestSpec(replay)
	return a
}

func (a nativeTestAttempt) turn(
	ctx context.Context, index int, prompt string, results ...attempt.ToolResultEntry,
) (l0.ProviderRoundResponse, error) {
	call := executionTestRoundCall()
	call.CallIndex, call.Prompt = index, prompt
	return a.handler.ExecutionTurn(ctx, call, nil, results)
}

func (a nativeTestAttempt) mustTurn(
	t *testing.T, index int, prompt string, results ...attempt.ToolResultEntry,
) l0.ProviderRoundResponse {
	t.Helper()
	reply, err := a.turn(t.Context(), index, prompt, results...)
	if err != nil {
		t.Fatalf("turn %d: %v", index, err)
	}
	return reply
}

func nativeTestTurn(id string) l0.ProviderTurn {
	call, reasoning := nativeTestReply(id).ToolCalls[0], "because"
	content, _ := json.Marshal(`{"of":"` + id + `"}`)
	return l0.ProviderTurn{
		ToolUseID: id, ToolName: call.Name, ToolInput: call.Input, ToolResultContent: content,
		ReasoningContent: &reasoning,
	}
}

func assertNativeToolChoice(t *testing.T, request l0.ProviderRoundRequest, parallelOff bool) {
	t.Helper()
	names := make([]string, len(request.Tools))
	for index, tool := range request.Tools {
		names[index] = tool.Name
	}
	if len(names) != 10 || !slices.Equal(names, l0.CoreExecutionToolNames()) || request.ToolChoice != "auto" ||
		request.DisableParallel != parallelOff {
		t.Fatalf("tools = %v, choice %q, parallel off %t", names, request.ToolChoice, request.DisableParallel)
	}
}

func TestNativeTurnReplay(t *testing.T) {
	t.Run("grouped round", assertGroupedReplay)
	t.Run("native conversation", assertConversationReplay)
	t.Run("parallel calls off", func(t *testing.T) {
		a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
		a.handler.run.req.ExecuteStep.Native.Policy.Mode = leaf.ToolsRoundModeOff
		a.mustTurn(t, 1, nativeTestPrompt)
		assertNativeToolChoice(t, a.provider.lastCall().Request, true)
	})
	t.Run("long result", func(t *testing.T) {
		a := newNativeTestAttempt(t, l0.ReplayNativeConversation)
		a.mustTurn(t, 1, nativeTestPrompt)
		results := nativeTestResults("1a", "1b")
		results[0] = attempt.ToolResultEntry{
			ID: "1a", IsError: true, Content: strings.Repeat("x", 5*leaf.DefaultToolsMaxResultTokens),
		}
		a.mustTurn(t, 2, nativeTestPrompt, results...)
		got := a.provider.lastCall().Request.NativeConversation.Turns[0]
		var text string
		if err := json.Unmarshal(got.ToolResultContent, &text); err != nil {
			t.Fatal(err)
		}
		// A failure text is replayed as a JSON string, so its first character is a quotation mark.
		want := `"` + strings.Repeat("x", 4*leaf.DefaultToolsMaxResultTokens-1) + leaf.PlanningToolResultTruncatedSuffix
		if text != want || !got.ToolResultIsError {
			t.Fatalf("result = %d characters, error %t, want %d", len(text), got.ToolResultIsError, len(want))
		}
	})
}

func assertGroupedReplay(t *testing.T) {
	t.Helper()
	a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
	reply := a.mustTurn(t, 1, nativeTestPrompt)
	first := a.provider.lastCall().Request
	assertNativeToolChoice(t, first, false)
	if first.PriorRound != nil || first.NativeConversation != nil || first.Prompt != nativeTestPrompt {
		t.Fatalf("first request = %+v, want no replay", first)
	}
	call := func(id string) l0.ProviderToolCall {
		return l0.ProviderToolCall{ID: id, Name: "read_file", Input: nativeTestReply(id).ToolCalls[0].Input}
	}
	if want := (l0.ProviderRoundResponse{
		Model: "fixture", Content: "text", FinishReason: "tool_calls", StopReason: "tool_use",
		ToolCalls: []l0.ProviderToolCall{call("1a"), call("1b")}, PromptTokens: 11, CompletionTokens: 7,
	}); !reflect.DeepEqual(reply, want) {
		t.Fatalf("reply to the worker = %+v, want only %+v", reply, want)
	}
	a.mustTurn(t, 2, "prompt with history", nativeTestResults("1a", "1b")...)
	a.mustTurn(t, 3, "prompt with more history", nativeTestResults("2a", "2b")...)
	last := a.provider.lastCall().Request
	assertNativeToolChoice(t, last, false)
	if last.Prompt != "prompt with more history" || last.NativeConversation != nil || last.PriorRound == nil {
		t.Fatalf("third request = %+v, want the last round", last)
	}
	if want := []l0.ProviderTurn{nativeTestTurn("2a"), nativeTestTurn("2b")}; !reflect.DeepEqual(
		last.PriorRound.Turns(), want) {
		t.Fatalf("replayed round = %+v, want %+v", last.PriorRound.Turns(), want)
	}
}

func assertConversationReplay(t *testing.T) {
	t.Helper()
	a := newNativeTestAttempt(t, l0.ReplayNativeConversation)
	a.mustTurn(t, 1, nativeTestPrompt)
	first := a.provider.lastCall().Request
	if conversation := first.NativeConversation; first.PriorRound != nil || conversation == nil ||
		conversation.InitialPrompt != nativeTestPrompt || len(conversation.Turns) != 0 ||
		conversation.RoundInstruction != "" {
		t.Fatalf("first request = %+v, want the first prompt only", first)
	}
	a.mustTurn(t, 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
	a.mustTurn(t, 3, nativeTestPrompt, nativeTestResults("2a", "2b")...)
	last := a.provider.lastCall().Request
	assertNativeToolChoice(t, last, false)
	want := l0.NativeConversation{
		InitialPrompt: nativeTestPrompt,
		Turns: []l0.ProviderTurn{
			nativeTestTurn("1a"), nativeTestTurn("1b"), nativeTestTurn("2a"), nativeTestTurn("2b"),
		},
		RoundInstruction: "Iteration 3 of 10. Continue with the next permitted tool call or return the final answer.",
	}
	if last.PriorRound != nil || last.NativeConversation == nil || !reflect.DeepEqual(*last.NativeConversation, want) {
		t.Fatalf("third request = %+v, want %+v", last.NativeConversation, want)
	}
	if last.MaxTokens == nil || last.Temperature == nil || last.CallIndex != 3 {
		t.Fatalf("third request options = %+v", last)
	}
}

func TestNativeTurnRefusesHostileWorker(t *testing.T) {
	t.Run("results on the first call", func(t *testing.T) {
		a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
		_, err := a.turn(t.Context(), 1, nativeTestPrompt, nativeTestResults("1a")...)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if a.provider.count() != 0 {
			t.Fatal("a refused turn called the provider")
		}
	})
	t.Run("results in text mode", func(t *testing.T) {
		a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
		a.handler.run.req.ExecuteStep.Native = nil
		_, err := a.turn(t.Context(), 1, nativeTestPrompt, nativeTestResults("1a")...)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		a.mustTurn(t, 1, nativeTestPrompt)
		if got := a.provider.lastCall().Request; len(got.Tools) != 0 || got.ToolChoice != "" ||
			got.NativeConversation != nil || a.provider.lastCall().InputTokenLimit != 0 || a.provider.count() != 1 {
			t.Fatalf("text request = %+v", got)
		}
	})
	for _, replay := range []l0.ReplayMode{l0.ReplayGroupedRound, l0.ReplayNativeConversation} {
		t.Run(string(replay), func(t *testing.T) { assertHostileResults(t, replay) })
	}
	t.Run("changed first prompt", func(t *testing.T) {
		a := newNativeTestAttempt(t, l0.ReplayNativeConversation)
		_, err := a.turn(t.Context(), 1, "other prompt")
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		a.mustTurn(t, 1, nativeTestPrompt)
		_, err = a.turn(t.Context(), 2, nativeTestPrompt+" ", nativeTestResults("1a", "1b")...)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if a.provider.count() != 1 {
			t.Fatalf("provider calls = %d, want 1", a.provider.count())
		}
	})
	t.Run("two turns at once", assertOneOpenTurn)
	t.Run("turn after the final reply", func(t *testing.T) {
		a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
		a.provider.onRound = nil
		a.mustTurn(t, 1, nativeTestPrompt)
		_, err := a.turn(t.Context(), 2, nativeTestPrompt)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if a.provider.count() != 1 {
			t.Fatalf("provider calls = %d, want 1", a.provider.count())
		}
	})
	t.Run("turn after cancellation", assertLateTurnRefuses)
	t.Run("attempts are separate", assertAttemptsAreSeparate)
}

func assertHostileResults(t *testing.T, replay l0.ReplayMode) {
	t.Helper()
	a := newNativeTestAttempt(t, replay)
	a.mustTurn(t, 1, nativeTestPrompt)
	for name, tt := range map[string]struct {
		index int
		ids   []string
	}{
		"no results": {index: 2}, "missing": {index: 2, ids: []string{"1a"}},
		"extra": {index: 2, ids: []string{"1a", "1b", "1c"}}, "swapped": {index: 2, ids: []string{"1b", "1a"}},
		"unknown": {index: 2, ids: []string{"1a", "9z"}}, "repeated": {index: 2, ids: []string{"1a", "1a"}},
		"repeated index": {index: 1, ids: []string{"1a", "1b"}}, "repeated first call": {index: 1},
		"skipped index": {index: 3, ids: []string{"1a", "1b"}},
	} {
		_, err := a.turn(t.Context(), tt.index, nativeTestPrompt, nativeTestResults(tt.ids...)...)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if a.provider.count() != 1 || len(a.journal.actions()) != 0 {
			t.Fatalf("%s: provider calls = %d, rows = %v", name, a.provider.count(), a.journal.actions())
		}
	}
	// The refusals keep the round open for its correct results. Then the results of the first round are old.
	a.mustTurn(t, 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
	_, err := a.turn(t.Context(), 3, nativeTestPrompt, nativeTestResults("1a", "1b")...)
	assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
	if a.provider.count() != 2 {
		t.Fatalf("provider calls = %d, want 2", a.provider.count())
	}
}

// assertOneOpenTurn sends turns while the provider answers one, and then the same turn from many connections.
func assertOneOpenTurn(t *testing.T) {
	t.Helper()
	a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
	reply := a.provider.onRound
	a.provider.onRound = func(ctx context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error) {
		if call.Request.CallIndex == 1 {
			for _, index := range []int{1, 2} {
				_, err := a.turn(ctx, index, nativeTestPrompt)
				assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
			}
		} else {
			// The results of the first round do not answer a second time while the provider makes the next round.
			_, err := a.turn(ctx, 3, nativeTestPrompt, nativeTestResults("1a", "1b")...)
			assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		}
		return reply(ctx, call)
	}
	a.mustTurn(t, 1, nativeTestPrompt)
	var group sync.WaitGroup
	errs := make([]error, 8)
	for index := range errs {
		group.Go(func() {
			_, errs[index] = a.turn(t.Context(), 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
		})
	}
	group.Wait()
	accepted := 0
	for _, err := range errs {
		if err == nil {
			accepted++
			continue
		}
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
	}
	if accepted != 1 || a.provider.count() != 2 {
		t.Fatalf("accepted turns = %d, provider calls = %d, want 1 and 2", accepted, a.provider.count())
	}
}

func assertLateTurnRefuses(t *testing.T) {
	t.Helper()
	a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
	ctx, cancel := context.WithCancel(t.Context())
	reply := a.provider.onRound
	a.provider.onRound = func(ctx context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error) {
		cancel()
		return reply(ctx, call)
	}
	_, err := a.turn(ctx, 1, nativeTestPrompt)
	assertExecutionProviderReason(t, err, leaf.ProviderCancelled)
	for _, late := range []struct {
		ctx  context.Context
		want leaf.ProviderReason
	}{{ctx, leaf.ProviderCancelled}, {t.Context(), leaf.ProviderScopeDenied}} {
		_, err = a.turn(late.ctx, 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
		assertExecutionProviderReason(t, err, late.want)
	}
	if a.provider.count() != 1 {
		t.Fatalf("provider calls = %d, want 1", a.provider.count())
	}
}

// assertAttemptsAreSeparate interleaves two attempts. Each one starts at call 1 and has only its own rounds.
func assertAttemptsAreSeparate(t *testing.T) {
	t.Helper()
	first := newNativeTestAttempt(t, l0.ReplayNativeConversation)
	second := newNativeTestAttempt(t, l0.ReplayNativeConversation)
	first.mustTurn(t, 1, nativeTestPrompt)
	_, err := second.turn(t.Context(), 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
	assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
	second.provider.onRound = func(context.Context, AdmittedRound) (l0.ProviderRoundResponse, error) {
		return nativeTestReply("other"), nil
	}
	second.mustTurn(t, 1, nativeTestPrompt)
	_, err = second.turn(t.Context(), 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
	assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
	first.mustTurn(t, 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
	if turns := first.provider.lastCall().Request.NativeConversation.Turns; len(turns) != 2 {
		t.Fatalf("turns of the first attempt = %+v, want its own two", turns)
	}
}

func TestNativeTurnRefusesInvalidRound(t *testing.T) {
	for name, tt := range map[string]struct {
		second l0.ProviderRoundResponse
	}{
		"repeated call ID": {second: nativeTestReply("x", "x")},
		"earlier call ID":  {second: nativeTestReply("1a")},
	} {
		t.Run(name, func(t *testing.T) {
			a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
			a.mustTurn(t, 1, nativeTestPrompt)
			a.provider.onRound = func(context.Context, AdmittedRound) (l0.ProviderRoundResponse, error) {
				return tt.second, nil
			}
			reply, err := a.turn(t.Context(), 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
			assertExecutionProviderReason(t, err, leaf.ProviderResponseInvalid)
			if !reflect.DeepEqual(reply, l0.ProviderRoundResponse{}) ||
				a.handler.providerRefusal != leaf.ProviderResponseInvalid {
				t.Fatalf("reply = %+v, recorded reason %q", reply, a.handler.providerRefusal)
			}
			_, err = a.turn(t.Context(), 3, nativeTestPrompt, nativeTestResults("x", "x")...)
			assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
			if a.provider.count() != 2 {
				t.Fatalf("provider calls = %d, want 2", a.provider.count())
			}
		})
	}
	t.Run("replay over the byte limit", func(t *testing.T) {
		a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
		a.handler.run.req.ExecuteStep.Native.Policy.MaxReplayBytes = 1000
		a.mustTurn(t, 1, nativeTestPrompt)
		results := nativeTestResults("1a", "1b")
		results[1].Content = strings.Repeat("x", 1000)
		_, err := a.turn(t.Context(), 2, nativeTestPrompt, results...)
		assertExecutionProviderReason(t, err, leaf.ProviderResponseInvalid)
		if a.provider.count() != 1 {
			t.Fatalf("provider calls = %d, want 1", a.provider.count())
		}
	})
}

type nativeRefusalRecord struct {
	Level     string `json:"level"`
	Msg       string `json:"msg"`
	AttemptID string `json:"attempt_id"`
	RunID     string `json:"run_id"`
	Step      int    `json:"step"`
	CallIndex int    `json:"call_index"`
	Cause     string `json:"cause"`
}

// logTo sends the records of the attempt to a buffer.
func (a nativeTestAttempt) logTo(logs *bytes.Buffer) {
	a.handler.coordinator.logger = slog.New(slog.NewJSONHandler(logs, nil))
}

// assertNativeRefusalRecord checks that the log has exactly one record, and only with the declared fields.
func assertNativeRefusalRecord(t *testing.T, logs *bytes.Buffer, callIndex int, cause string) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil || decoder.More() || len(fields) != 8 {
		t.Fatalf("log = %.500q, %v, want one record with seven fields and its time", logs, err)
	}
	var got nativeRefusalRecord
	if err := json.Unmarshal(logs.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := nativeRefusalRecord{
		Level: "WARN", Msg: "execution.native.refused", AttemptID: "attempt-1", RunID: "run-1", Step: 1,
		CallIndex: callIndex, Cause: cause,
	}
	if got != want {
		t.Fatalf("record = %+v, want %+v", got, want)
	}
}

// TestFixNativeRefusalNamesCause checks the record of each cause of an invalid provider round.
func TestFixNativeRefusalNamesCause(t *testing.T) {
	many := make([]string, 65)
	for index := range many {
		many[index] = fmt.Sprintf("secret-%d", index)
	}
	large, text, double := nativeTestReply("secret"), nativeTestReply("secret"), nativeTestReply("secret")
	large.ToolCalls[0].Input[0].Value = json.RawMessage(`"` + strings.Repeat("s", 65536) + `"`)
	text.Content = strings.Repeat("s", 1<<20)
	double.ToolCalls[0].Input = append(double.ToolCalls[0].Input, double.ToolCalls[0].Input[0])
	for name, tt := range map[string]struct {
		reply l0.ProviderRoundResponse
		cause string
	}{
		"65 calls":              {nativeTestReply(many...), "too_many_calls"},
		"arguments over 64 KiB": {large, "arguments_too_large"},
		"text over 1 MiB":       {text, "round_too_large"},
		"repeated ID":           {nativeTestReply("secret", "secret"), "invalid_call"},
		"empty ID":              {nativeTestReply(""), "invalid_call"},
		"long ID":               {nativeTestReply(strings.Repeat("s", 513)), "invalid_call"},
		"repeated argument":     {double, "invalid_call"},
	} {
		t.Run(name, func(t *testing.T) {
			a, logs := newNativeTestAttempt(t, l0.ReplayNativeConversation), &bytes.Buffer{}
			a.logTo(logs)
			a.provider.onRound = func(context.Context, AdmittedRound) (l0.ProviderRoundResponse, error) {
				return tt.reply, nil
			}
			_, err := a.turn(t.Context(), 1, nativeTestPrompt)
			assertExecutionProviderReason(t, err, leaf.ProviderResponseInvalid)
			assertNativeRefusalRecord(t, logs, 1, tt.cause)
		})
	}
	t.Run("results over the byte limit, many times", func(t *testing.T) {
		a, logs := newNativeTestAttempt(t, l0.ReplayGroupedRound), &bytes.Buffer{}
		a.logTo(logs)
		a.handler.run.req.ExecuteStep.Native.Policy.MaxReplayBytes = 1000
		a.mustTurn(t, 1, nativeTestPrompt)
		results := nativeTestResults("1a", "1b")
		results[1].Content = strings.Repeat("s", 1000)
		for range 50 {
			_, err := a.turn(t.Context(), 2, nativeTestPrompt, results...)
			assertExecutionProviderReason(t, err, leaf.ProviderResponseInvalid)
		}
		assertNativeRefusalRecord(t, logs, 2, "round_too_large")
	})
	t.Run("no record", func(t *testing.T) {
		a, logs := newNativeTestAttempt(t, l0.ReplayGroupedRound), &bytes.Buffer{}
		a.logTo(logs)
		a.mustTurn(t, 1, nativeTestPrompt)
		_, err := a.turn(t.Context(), 2, nativeTestPrompt, nativeTestResults("1b", "1a")...)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		a.mustTurn(t, 2, nativeTestPrompt, nativeTestResults("1a", "1b")...)
		if logs.Len() != 0 {
			t.Fatalf("log = %s, want none for results out of order and for accepted turns", logs)
		}
	})
}

// TestNativeTurnsStayBounded gives one attempt 50 rounds of about 900 KB. The handler must keep only the open
// round, so its live heap stays small.
func TestNativeTurnsStayBounded(t *testing.T) {
	const turns, limit = 50, 8 << 20
	a := newNativeTestAttempt(t, l0.ReplayGroupedRound)
	spec := a.handler.run.req.ExecuteStep
	spec.Task.MaxIterations, spec.Native.PromptTokenLimit = turns, math.MaxInt64
	ids := make([]string, 15)
	a.provider.onRound = func(_ context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error) {
		a.provider.mu.Lock()
		a.provider.calls = nil
		a.provider.mu.Unlock()
		for index := range ids {
			ids[index] = fmt.Sprintf("%d-%d", call.Request.CallIndex, index)
		}
		reply := nativeTestReply(ids...)
		for index := range reply.ToolCalls {
			reply.ToolCalls[index].Input[0].Value = json.RawMessage(`"` + strings.Repeat("a", 60000) + `"`)
		}
		return reply, nil
	}
	heap := func() uint64 {
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}
	before := heap()
	for turn := 1; turn <= turns; turn++ {
		var results []attempt.ToolResultEntry
		if turn > 1 {
			results = nativeTestResults(ids...)
		}
		a.mustTurn(t, turn, nativeTestPrompt, results...)
	}
	if after := heap(); after > before+limit {
		t.Fatalf("live heap grew by %d bytes, want at most %d", after-before, limit)
	}
	runtime.KeepAlive(a.handler)
}
