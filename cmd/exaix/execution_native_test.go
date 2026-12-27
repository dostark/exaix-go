package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
)

const (
	nativeScenarioCallID = "call_write_1"
	nativeScenarioFinal  = "The file is written."
)

type nativeScenarioMessage struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCallID string `json:"tool_call_id"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tool_calls"`
}

type nativeScenarioRequest struct {
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
	ToolChoice string                  `json:"tool_choice"`
	Messages   []nativeScenarioMessage `json:"messages"`
}

// nativeWriteReply asks for the approved write of the one-step plan with a provider tool call.
func nativeWriteReply(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model": "local-test",
		"choices": []map[string]any{{
			"finish_reason": "tool_calls",
			"message": map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{
				"id": nativeScenarioCallID, "type": "function",
				"function": map[string]string{
					"name": "write_file", "arguments": `{"path":"src/a.txt","content":"step one"}`,
				},
			}}},
		}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func newNativeScenario(
	t *testing.T, before func(int, *http.Request) bool, replies ...string,
) *execScenarioFixture {
	t.Helper()
	return newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: scenarioOneStepPlanJSON(t), before: before, replies: replies,
		config: "[execution]\nnative_tools_enabled = true\n",
	})
}

// TestExecutionNativeParityScenario runs an approved step with provider tool calls through the built binaries.
func TestExecutionNativeParityScenario(t *testing.T) {
	t.Parallel()
	t.Run("write and completion", func(t *testing.T) {
		t.Parallel()
		f := newNativeScenario(t, nil, nativeWriteReply(t), scenarioChatReply(nativeScenarioFinal))
		d := f.start(t)
		defer d.stop()
		f.activatePortal(t)
		f.approveRun(t, execScenarioRunID, "approve-native", f.planRun(t, execScenarioRunID, execScenarioAlias))
		f.waitCommittedAndParked(t)
		assertNativeScenarioCommit(t, f)
		bodies := f.server.recorded()
		if len(bodies) != 3 {
			t.Fatalf("provider calls = %d, want the plan and two native turns", len(bodies))
		}
		assertNativeFirstCall(t, bodies[1])
		assertNativeSecondCall(t, bodies[1], bodies[2])
	})
	t.Run("restart in the second turn", func(t *testing.T) {
		t.Parallel()
		before, entered := blockProviderCall(providerCallStepOne + 1)
		write := nativeWriteReply(t)
		f := newNativeScenario(t, before, write, "blocked", write, scenarioChatReply(nativeScenarioFinal))
		f.killInterrupted(t, entered)
		_, prevRowID := f.restartWaiting(t, execScenarioRunID)
		f.activatePortal(t)
		f.waitRunParked(t, execScenarioRunID, prevRowID)
		assertNativeScenarioCommit(t, f)
		if started := scenarioStartedRows(t, f.runRows(t)); len(started) != 2 ||
			started[0].AttemptID == started[1].AttemptID {
			t.Fatalf("started rows = %+v, want two attempts", started)
		}
		bodies := f.server.recorded()
		if len(bodies) != 5 {
			t.Fatalf("provider calls = %d, want the plan and two attempts of two turns", len(bodies))
		}
		// The new attempt repeats the first call without the round of the old attempt.
		assertNativeFirstCall(t, bodies[3])
		assertNativeSecondCall(t, bodies[3], bodies[4])
	})
}

func assertNativeScenarioCommit(t *testing.T, f *execScenarioFixture) {
	t.Helper()
	commits := scenarioCommitRows(t, f.runRows(t))
	ref := "refs/heads/factory/" + string(execScenarioRunID)
	if len(commits) != 1 || testGitOutput(t, f.repo, "rev-list", f.head+".."+ref) != commits[0].Commit {
		t.Fatalf("commit rows = %+v, want the one commit of %s", commits, ref)
	}
	if want := scenarioExpectedTree(t, f.repo, map[string]string{"src/a.txt": "step one"}); commits[0].Tree != want {
		t.Fatalf("committed tree = %s, want %s", commits[0].Tree, want)
	}
}

func decodeNativeRequest(t *testing.T, body string) nativeScenarioRequest {
	t.Helper()
	for _, prose := range []string{"FORMAT:", "[[actions]]", "```toml"} {
		if strings.Contains(body, prose) {
			t.Fatalf("native request has the text format %q: %s", prose, body)
		}
	}
	var request nativeScenarioRequest
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(request.Tools))
	for index, tool := range request.Tools {
		names[index] = tool.Function.Name
	}
	if !slices.Equal(names, l0.CoreExecutionToolNames()) || request.ToolChoice != "auto" {
		t.Fatalf("tools = %v with choice %q", names, request.ToolChoice)
	}
	return request
}

func assertNativeFirstCall(t *testing.T, body string) {
	t.Helper()
	request := decodeNativeRequest(t, body)
	for _, message := range request.Messages {
		if message.Role == "assistant" || message.Role == "tool" {
			t.Fatalf("first request replays %+v", message)
		}
	}
	if len(request.Messages) == 0 || !strings.Contains(request.Messages[0].Content, "AVAILABLE TOOLS:") {
		t.Fatalf("first request = %s", body)
	}
}

func assertNativeSecondCall(t *testing.T, firstBody, body string) {
	t.Helper()
	first, request := decodeNativeRequest(t, firstBody), decodeNativeRequest(t, body)
	var called, answered bool
	for _, message := range request.Messages {
		called = called || (message.Role == "assistant" && len(message.ToolCalls) == 1 &&
			message.ToolCalls[0].ID == nativeScenarioCallID && message.ToolCalls[0].Function.Name == "write_file")
		answered = answered || (message.Role == "tool" && message.ToolCallID == nativeScenarioCallID &&
			strings.Contains(message.Content, "src/a.txt"))
	}
	const instruction = "Iteration 2 of 5. Continue with the next permitted tool call or return the final answer."
	if !called || !answered || request.Messages[0].Content != first.Messages[0].Content ||
		!strings.Contains(body, instruction) {
		t.Fatalf("second request = %s, want the first prompt, the call, its result and the instruction", body)
	}
}
