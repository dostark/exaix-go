package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

func execTestNativeTask(replay string) attempt.ExecutionTask {
	task := execTestTask()
	task.NativeReplay, task.MaxCallsPerTurn = replay, 4
	return task
}

func execTestWriteCall(id string) l0.ProviderToolCall {
	return l0.ProviderToolCall{ID: id, Name: "write_file", Input: l0.ToolParams{
		{Key: "path", Value: json.RawMessage(`"src/` + id + `.txt"`)},
		{Key: "content", Value: json.RawMessage(`"hello"`)},
	}}
}

// newNativeWorkerFixture runs the worker against replies with these tool calls and then a final answer.
func newNativeWorkerFixture(
	t *testing.T, task attempt.ExecutionTask, rounds ...[]l0.ProviderToolCall,
) *execTestFixture {
	t.Helper()
	handler := &execTestHandler{onTurn: func(
		call l0.ProviderRoundRequest, _ []attempt.ParseErrorEntry,
	) (l0.ProviderRoundResponse, error) {
		if call.CallIndex > len(rounds) {
			return l0.ProviderRoundResponse{Model: "fixture", Content: "All files are written."}, nil
		}
		return l0.ProviderRoundResponse{
			Model: "fixture", Content: "STATUS: COMPLETE", ToolCalls: rounds[call.CallIndex-1],
		}, nil
	}}
	fixture := newExecTestFixture(t, execTestTaskFiles(t, task), handler)
	if err := os.Mkdir(filepath.Join(fixture.work, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestNativeTurnLimitsCalls(t *testing.T) {
	for _, replay := range []string{attempt.NativeReplayConversation, attempt.NativeReplayGroupedRound} {
		t.Run(replay, func(t *testing.T) { assertNativeCallLimit(t, replay) })
	}
	t.Run("refused calls are results", assertNativeCallErrors)
	t.Run("attempt call budget", assertNativeCallBudget)
	t.Run("exactly 100 calls", assertNativeFullCallBudget)
	t.Run("long results", assertNativeResultCut)
	t.Run("request line over 2 MiB", assertNativeRequestLimit)
}

func TestNativeLongFinalAnswerKeepsStepResult(t *testing.T) {
	for _, replay := range []string{attempt.NativeReplayConversation, attempt.NativeReplayGroupedRound} {
		t.Run(replay, func(t *testing.T) {
			fixture := newNativeWorkerFixture(t, execTestNativeTask(replay),
				[]l0.ProviderToolCall{execTestWriteCall("a"), execTestWriteCall("denied")})
			rounds, reply := fixture.handler.onTurn, strings.Repeat("漢", 90<<10)
			fixture.handler.onTurn = func(
				call l0.ProviderRoundRequest, parseErrors []attempt.ParseErrorEntry,
			) (l0.ProviderRoundResponse, error) {
				response, err := rounds(call, parseErrors)
				if len(response.ToolCalls) == 0 {
					response.Content = reply
				}
				return response, err
			}
			run := fixture.run()
			assertLongAnswerKept(t, fixture, run, reply)
			if run.result.ToolCalls != 2 || !slices.Equal(run.result.Files, []string{"src/a.txt"}) ||
				!slices.Equal(run.report.RefusedCalls,
					[]attempt.RefusedCall{{Tool: "write_file", Path: "src/denied.txt"}}) {
				t.Fatalf("result = %+v, report = %+v", run.result, run.report)
			}
		})
	}
}

func assertNativeCallLimit(t *testing.T, replay string) {
	t.Helper()
	task := execTestNativeTask(replay)
	task.Actions = nil
	calls := make([]l0.ProviderToolCall, 6)
	for index := range calls {
		calls[index] = execTestWriteCall(fmt.Sprintf("f%d", index+1))
		params, err := json.Marshal(calls[index].Input)
		if err != nil {
			t.Fatal(err)
		}
		task.Actions = append(task.Actions, attempt.ExecutionAction{Tool: "write_file", Params: params})
	}
	fixture := newNativeWorkerFixture(t, task, calls)
	run := fixture.run()
	files := []string{"src/f1.txt", "src/f2.txt", "src/f3.txt", "src/f4.txt"}
	if run.code != exitOK || run.result.ToolCalls != 4 || run.result.Iterations != 2 ||
		run.result.Answer != "All files are written." || !slices.Equal(run.result.Files, files) {
		t.Fatalf("code %d, result %+v, stderr %q", run.code, run.result, fixture.stderr.String())
	}
	entries, err := os.ReadDir(filepath.Join(fixture.work, "src"))
	if err != nil || len(entries) != len(files) {
		t.Fatalf("files = %v, %v, want none of a call above the turn limit", entries, err)
	}
	turns := fixture.handler.turnsSnapshot()
	if len(turns) != 2 || len(turns[0].results) != 0 || len(turns[1].results) != 6 {
		t.Fatalf("turns = %+v, want two with 0 and 6 results", turns)
	}
	assertSkippedResults(t, calls, turns[1].results)
	assertNativePrompts(t, task, turns[0].call.Prompt, turns[1].call.Prompt)
}

func assertSkippedResults(t *testing.T, calls []l0.ProviderToolCall, results []attempt.ToolResultEntry) {
	t.Helper()
	for index, result := range results {
		skipped := index >= 4
		if result.ID != calls[index].ID || result.IsError != skipped ||
			(result.Content == "tool call limit reached for this round; call skipped") != skipped {
			t.Errorf("result %d = %+v, want skipped %t", index+1, result, skipped)
		}
	}
}

func assertNativePrompts(t *testing.T, task attempt.ExecutionTask, first, second string) {
	t.Helper()
	if first != execTestPrompt(t, task) || strings.Contains(first, "[[actions]]") {
		t.Fatalf("first prompt = %q", first)
	}
	if task.NativeReplay == attempt.NativeReplayConversation {
		if second != first {
			t.Fatalf("second prompt = %q, want the first", second)
		}
		return
	}
	if !strings.Contains(second, "CALLING TOOL: write_file(") || !strings.Contains(second, "src/f4.txt") ||
		strings.Contains(second, "src/f5.txt") {
		t.Fatalf("second prompt = %q, want the history of the four calls", second)
	}
}

func assertNativeCallErrors(t *testing.T) {
	t.Helper()
	for _, replay := range []string{attempt.NativeReplayConversation, attempt.NativeReplayGroupedRound} {
		fixture := newNativeWorkerFixture(t, execTestNativeTask(replay), []l0.ProviderToolCall{
			{ID: "shell", Name: "run_command", Input: l0.ToolParams{}},
			{ID: "invalid", Name: "write_file"},
			execTestWriteCall("denied"),
		}, []l0.ProviderToolCall{{ID: "list", Name: "list_directory", Input: l0.ToolParams{
			{Key: "path", Value: json.RawMessage(`"src"`)},
		}}})
		run := fixture.run()
		if run.code != exitOK || run.result.ToolCalls != 4 || run.result.Iterations != 3 ||
			len(run.result.Files) != 0 || len(run.report.ParseErrors) != 0 || len(run.report.RefusedCalls) != 1 {
			t.Fatalf("code %d, result %+v, report %+v", run.code, run.result, run.report)
		}
		turns := fixture.handler.turnsSnapshot()
		want := []attempt.ToolResultEntry{
			{ID: "shell", IsError: true, Content: "Tool 'run_command' is not offered in execute-step"},
			{ID: "invalid", IsError: true, Content: "tool call arguments are not a valid JSON object; call skipped"},
			{ID: "denied", IsError: true, Content: "Tool 'write_file' call denied: confirmation_required"},
		}
		if len(turns) != 3 || !slices.Equal(turns[1].results, want) {
			t.Fatalf("turns = %+v, want the results %+v", turns, want)
		}
		if last := turns[2].results; len(last) != 1 || last[0].ID != "list" || last[0].IsError {
			t.Fatalf("results after the errors = %+v, want one success", last)
		}
	}
}

// assertNativeCallBudget asks for 3, then 64 calls in each turn. Each turn counts at most 4 of the 100 calls.
func assertNativeCallBudget(t *testing.T) {
	t.Helper()
	task := execTestNativeTask(attempt.NativeReplayConversation)
	task.MaxIterations = 40
	rounds := make([][]l0.ProviderToolCall, 30)
	for round := range rounds {
		calls := make([]l0.ProviderToolCall, 64)
		for index := range calls {
			calls[index] = l0.ProviderToolCall{ID: fmt.Sprintf("%d-%d", round, index), Name: "run_command"}
		}
		rounds[round] = calls
	}
	rounds[0] = rounds[0][:3]
	run := newNativeWorkerFixture(t, task, rounds...).run()
	if run.code != exitFailure || run.result.ToolCalls != 99 || run.result.Iterations != 26 ||
		run.result.Answer != "Exceeded maximum tool calls (100)" {
		t.Fatalf("code %d, result %+v, want 99 calls and the call budget failure", run.code, run.result)
	}
}

// assertNativeFullCallBudget asks for 25 rounds of 4 calls. The hundredth call is permitted and the step completes.
func assertNativeFullCallBudget(t *testing.T) {
	t.Helper()
	task := execTestNativeTask(attempt.NativeReplayConversation)
	task.MaxIterations = 40
	rounds := make([][]l0.ProviderToolCall, 25)
	for round := range rounds {
		for index := range 4 {
			rounds[round] = append(rounds[round],
				l0.ProviderToolCall{ID: fmt.Sprintf("%d-%d", round, index), Name: "run_command"})
		}
	}
	run := newNativeWorkerFixture(t, task, rounds...).run()
	if run.code != exitOK || run.result.ToolCalls != 100 || run.result.Iterations != 26 {
		t.Fatalf("code %d, result %+v, want a completed step after 100 calls", run.code, run.result)
	}
}

func assertNativeResultCut(t *testing.T) {
	t.Helper()
	read := []l0.ProviderToolCall{{ID: "read", Name: "read_file", Input: l0.ToolParams{
		{Key: "path", Value: json.RawMessage(`"wide.txt"`)},
	}}}
	fixture := newNativeWorkerFixture(t, execTestNativeTask(attempt.NativeReplayConversation), read)
	text := []byte(strings.Repeat("漢", 64<<10))
	if err := os.WriteFile(filepath.Join(fixture.work, "wide.txt"), text, 0o600); err != nil {
		t.Fatal(err)
	}
	if run := fixture.run(); run.code != exitOK {
		t.Fatalf("code %d, result %+v", run.code, run.result)
	}
	content := fixture.handler.turnsSnapshot()[1].results[0].Content
	if len(content) > 64<<10 || len(content) < 64<<10-3 || !strings.HasSuffix(content, "漢 [truncated]") {
		t.Fatalf("result has %d bytes and ends with %q", len(content), content[max(0, len(content)-4):])
	}
}

func assertNativeRequestLimit(t *testing.T) {
	t.Helper()
	loop := &reactLoop{
		ctx: t.Context(), socket: "/nonexistent/worker.sock",
		task: execTestNativeTask(attempt.NativeReplayConversation),
	}
	for range 20 {
		loop.results = append(loop.results, attempt.ToolResultEntry{
			ID: "a", Content: strings.Repeat("\x01", attempt.MaxToolResultBytes),
		})
	}
	_, failure := loop.requestTurn(2)
	if failure == nil || failure.Outcome != execOutcomeFailed ||
		failure.Answer != workeripc.ErrExecutionFrame.Error() {
		t.Fatalf("failure = %+v, want %v", failure, workeripc.ErrExecutionFrame)
	}
}
