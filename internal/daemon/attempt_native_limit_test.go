package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// nativeDefaultTokenLimit is the default token limit: 90% of the prompt budget of 128000 tokens.
const nativeDefaultTokenLimit = 115200

// nativeLimitTokenizer counts one token for three bytes, so its count is not equal to the length estimate.
type nativeLimitTokenizer struct{}

func (nativeLimitTokenizer) CountTokens(text, _ string) (int, error) { return (len(text) + 2) / 3, nil }

// nativeLimitSender keeps the bodies that the provider broker sends.
type nativeLimitSender struct {
	executionTestSender
	bodies [][]byte
}

func (s *nativeLimitSender) SendRound(
	_ context.Context, permit broker.EgressPermit,
) (ProviderRoundHTTPResult, error) {
	s.bodies = append(s.bodies, permit.Body())
	content := "ok"
	return ProviderRoundHTTPResult{StatusCode: httpStatusOKMin, Result: l0.CompatibleChatToolRoundResult{
		Model: "compat-fixture-v1", Content: &content, FinishReason: leaf.ProviderFinishStop,
	}}, nil
}

// nativeLimitAttempt is an attempt over the real provider broker. The broker gives an answer and the fixture
// replaces it with reply, so each turn can ask for tool calls.
type nativeLimitAttempt struct {
	nativeTestAttempt

	sender   *nativeLimitSender
	answered int
	reply    func(turn int) l0.ProviderRoundResponse
}

func newNativeLimitAttempt(t *testing.T, replay l0.ReplayMode) *nativeLimitAttempt {
	t.Helper()
	a := &nativeLimitAttempt{nativeTestAttempt: newNativeTestAttempt(t, replay), sender: &nativeLimitSender{}}
	spec := a.handler.run.req.ExecuteStep
	spec.Task.MaxIterations, spec.Native.PromptTokenLimit = 100, nativeDefaultTokenLimit
	provider := newNativeLimitBroker(t, replay, a.sender)
	a.provider.onRound = func(ctx context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error) {
		if _, err := provider.CompleteRound(ctx, call); err != nil {
			return l0.ProviderRoundResponse{}, err
		}
		a.answered++
		return a.reply(call.Request.CallIndex), nil
	}
	return a
}

func newNativeLimitBroker(t *testing.T, replay l0.ReplayMode, sender ProviderSender) ProviderBroker {
	t.Helper()
	cfg := executionTestProviderConfig(ackTestJournal{&executionTestJournal{}}, sender)
	cfg.Tokenizer = nativeLimitTokenizer{}
	selection, mock := l0.ProviderSelection{Provider: leaf.ProviderOpenAIChat, ID: "chat"}, (*l0.MockProvider)(nil)
	if replay == l0.ReplayGroupedRound {
		selection = l0.ProviderSelection{Provider: leaf.ProviderMock, ID: "mock", Model: "mock-model"}
		var err error
		settings := l0.MockSettings{Strategy: leaf.MockStrategyPattern}
		mock, err = l0.NewMockProvider(settings, nil, l0.DefaultMockResponses())
		if err != nil {
			t.Fatal(err)
		}
	}
	provider, err := NewSelectedProviderBroker(selection, mock, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

// nativeWideReply asks for count calls with IDs of idBytes bytes.
func nativeWideReply(turn, count, idBytes int) l0.ProviderRoundResponse {
	reply := l0.ProviderRoundResponse{Model: "fixture", FinishReason: "tool_calls"}
	for index := range count {
		id := fmt.Sprintf("call_%d_%d_", turn, index)
		id += strings.Repeat("aB3x", idBytes)[:idBytes-len(id)]
		reply.ToolCalls = append(reply.ToolCalls, l0.ProviderToolCall{ID: id, Name: "a", Input: l0.ToolParams{}})
	}
	return reply
}

// runUntilRefused answers each call with content until a turn fails, and returns the number of accepted turns.
func (a *nativeLimitAttempt) runUntilRefused(t *testing.T, content string) (int, error) {
	t.Helper()
	var results []attempt.ToolResultEntry
	for turn := 1; turn <= a.handler.run.req.ExecuteStep.Task.MaxIterations; turn++ {
		reply, err := a.turn(t.Context(), turn, nativeTestPrompt, results...)
		if err != nil {
			return turn - 1, err
		}
		results = nativeResultsFor(reply, content)
	}
	return a.answered, nil
}

func nativeResultsFor(reply l0.ProviderRoundResponse, content string) []attempt.ToolResultEntry {
	results := make([]attempt.ToolResultEntry, len(reply.ToolCalls))
	for index, call := range reply.ToolCalls {
		results[index] = attempt.ToolResultEntry{ID: call.ID, IsError: true, Content: content}
	}
	return results
}

// TestFixNativeTurnCountsCompleteRequest gives an attempt conversations whose size is in the call IDs and the
// message frames. The token limit must refuse them before the provider call.
func TestFixNativeTurnCountsCompleteRequest(t *testing.T) {
	for name, tt := range map[string]struct{ idBytes, most int }{
		"usual IDs": {idBytes: 29, most: 25}, "IDs of 512 bytes": {idBytes: 512, most: 12},
	} {
		t.Run(name, func(t *testing.T) {
			a := newNativeLimitAttempt(t, l0.ReplayNativeConversation)
			a.reply = func(turn int) l0.ProviderRoundResponse { return nativeWideReply(turn, 64, tt.idBytes) }
			accepted, err := a.runUntilRefused(t, "x")
			assertExecutionProviderReason(t, err, leaf.ProviderContextBudgetExceeded)
			if accepted < 2 || accepted > tt.most || len(a.sender.bodies) != accepted ||
				a.handler.providerRefusal != leaf.ProviderContextBudgetExceeded {
				t.Fatalf("accepted turns = %d, sends = %d, reason %q, want at most %d turns",
					accepted, len(a.sender.bodies), a.handler.providerRefusal, tt.most)
			}
			last := a.sender.bodies[accepted-1]
			if tokens := nativeBodyTokens(t, nativeLimitTokenizer{}, last); tokens > nativeDefaultTokenLimit {
				t.Fatalf("last sent request has %d tokens", tokens)
			}
		})
	}
	t.Run("grouped round", func(t *testing.T) {
		a := newNativeLimitAttempt(t, l0.ReplayGroupedRound)
		a.handler.run.req.ExecuteStep.Native.PromptTokenLimit = 10000
		a.reply = func(turn int) l0.ProviderRoundResponse { return nativeWideReply(turn, 64, 512) }
		accepted, err := a.runUntilRefused(t, "x")
		assertExecutionProviderReason(t, err, leaf.ProviderContextBudgetExceeded)
		if accepted != 1 || a.answered != 1 {
			t.Fatalf("accepted turns = %d, provider answers = %d, want 1", accepted, a.answered)
		}
	})
	t.Run("usual conversation runs", func(t *testing.T) {
		a := newNativeLimitAttempt(t, l0.ReplayNativeConversation)
		a.handler.run.req.ExecuteStep.Task.MaxIterations = 20
		a.reply = func(turn int) l0.ProviderRoundResponse { return nativeWideReply(turn, 4, 29) }
		accepted, err := a.runUntilRefused(t, strings.Repeat("func main() { return }\n", 100))
		if err != nil || accepted != 20 || len(a.sender.bodies) != 20 {
			t.Fatalf("accepted turns = %d, sends = %d, %v, want 20", accepted, len(a.sender.bodies), err)
		}
	})
}

func nativeBodyTokens(t *testing.T, tok l0.Tokenizer, body []byte) int64 {
	t.Helper()
	measure, err := l0.MeasureCompatibleInput(tok, "compat-fixture-v1", nativeTestPrompt, body)
	if err != nil {
		t.Fatal(err)
	}
	return measure.Tokens
}

// TestNativeTokenLimitIsExact runs a second turn at the token count of its complete request, and one token below
// it. An omitted part of the request gives a smaller count, so the second turn would then run below the limit.
func TestNativeTokenLimitIsExact(t *testing.T) {
	for replay, own := range map[l0.ReplayMode]string{
		l0.ReplayGroupedRound: "part-text", l0.ReplayNativeConversation: "Iteration 2 of 100.",
	} {
		t.Run(string(replay), func(t *testing.T) { assertExactTokenLimit(t, replay, own) })
	}
}

func assertExactTokenLimit(t *testing.T, replay l0.ReplayMode, own string) {
	t.Helper()
	a, err := nativeSecondTurn(t, replay, math.MaxInt64)
	if err != nil {
		t.Fatal(err)
	}
	body, tok := nativeRequestBody(t, a, replay)
	for _, part := range []string{
		nativeTestPrompt, "part-id", "write_file", "part-argument", "part-reasoning", "part-result",
		`"tool_calls"`, `"tool_call_id"`, `"tools"`, own,
	} {
		if !strings.Contains(string(body), part) {
			t.Errorf("request has no %q: %s", part, body)
		}
	}
	tokens := nativeBodyTokens(t, tok, body)
	if _, err = nativeSecondTurn(t, replay, tokens); err != nil {
		t.Errorf("turn at the limit of %d tokens: %v", tokens, err)
	}
	a, err = nativeSecondTurn(t, replay, tokens-1)
	assertExecutionProviderReason(t, err, leaf.ProviderContextBudgetExceeded)
	if a.answered != 1 {
		t.Errorf("provider answers = %d, want 1", a.answered)
	}
}

// nativeSecondTurn runs a turn with one call and then a second turn at the token limit.
func nativeSecondTurn(t *testing.T, replay l0.ReplayMode, limit int64) (*nativeLimitAttempt, error) {
	t.Helper()
	a := newNativeLimitAttempt(t, replay)
	a.reply = func(turn int) l0.ProviderRoundResponse {
		if turn > 1 {
			return l0.ProviderRoundResponse{Model: "fixture", Content: "done"}
		}
		return nativePartsReply()
	}
	a.mustTurn(t, 1, nativeTestPrompt)
	a.handler.run.req.ExecuteStep.Native.PromptTokenLimit = limit
	_, err := a.turn(t.Context(), 2, nativeTestPrompt, attempt.ToolResultEntry{ID: "part-id", Content: `"part-result"`})
	return a, err
}

func nativePartsReply() l0.ProviderRoundResponse {
	reasoning := "part-reasoning"
	return l0.ProviderRoundResponse{
		Model: "fixture", Content: "part-text", FinishReason: "tool_calls", ReasoningContent: &reasoning,
		ToolCalls: []l0.ProviderToolCall{{ID: "part-id", Name: "write_file", Input: l0.ToolParams{
			{Key: "content", Value: json.RawMessage(`"part-argument"`)},
		}}},
	}
}

// nativeRequestBody returns the body of the last request and the tokenizer that measures it. The mock sends no
// body and has no tokenizer.
func nativeRequestBody(t *testing.T, a *nativeLimitAttempt, replay l0.ReplayMode) ([]byte, l0.Tokenizer) {
	t.Helper()
	if replay == l0.ReplayNativeConversation {
		return a.sender.bodies[len(a.sender.bodies)-1], nativeLimitTokenizer{}
	}
	route := l0.CompatibleRoute{Profile: schemas.CompatibleProfileOpenAI, Model: "mock-model"}
	request, err := l0.BuildCompatibleChatToolRequest(route, a.provider.lastCall().Request)
	if err != nil {
		t.Fatal(err)
	}
	return request.Body, nil
}

// TestNativeTurnRefusesHugeRequestEarly checks that a very large conversation does not reach the provider broker,
// which builds the complete body and counts its tokens.
func TestNativeTurnRefusesHugeRequestEarly(t *testing.T) {
	a := newNativeTestAttempt(t, l0.ReplayNativeConversation)
	a.handler.run.req.ExecuteStep.Native.PromptTokenLimit = nativeDefaultTokenLimit
	reasoning := strings.Repeat("r", 900_000)
	a.provider.onRound = func(context.Context, AdmittedRound) (l0.ProviderRoundResponse, error) {
		reply := nativeWideReply(1, 64, 29)
		reply.ReasoningContent = &reasoning
		return reply, nil
	}
	reply := a.mustTurn(t, 1, nativeTestPrompt)
	_, err := a.turn(t.Context(), 2, nativeTestPrompt, nativeResultsFor(reply, "x")...)
	assertExecutionProviderReason(t, err, leaf.ProviderContextBudgetExceeded)
	if a.provider.count() != 1 || a.handler.providerRefusal != leaf.ProviderContextBudgetExceeded {
		t.Fatalf("provider calls = %d, recorded reason %q", a.provider.count(), a.handler.providerRefusal)
	}
}

// TestNativeByteLimitPermitsUsualText holds the byte limit between usual text, which the token limit must judge,
// and a request that is far over it.
func TestNativeByteLimitPermitsUsualText(t *testing.T) {
	t.Run("Chinese text near the token limit", func(t *testing.T) {
		const turns = 11
		a := newNativeTestAttempt(t, l0.ReplayNativeConversation)
		spec := a.handler.run.req.ExecuteStep
		spec.Task.MaxIterations, spec.Native.PromptTokenLimit = turns, nativeDefaultTokenLimit
		a.provider.onRound = func(_ context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error) {
			return nativeWideReply(call.Request.CallIndex, 5, 29), nil
		}
		reply := a.mustTurn(t, 1, nativeTestPrompt)
		for turn := 2; turn <= turns; turn++ {
			reply = a.mustTurn(t, turn, nativeTestPrompt, nativeResultsFor(reply, strings.Repeat("文件", 5000))...)
		}
		route := l0.CompatibleRoute{Profile: schemas.CompatibleProfileOpenAI, Model: "compat-fixture-v1"}
		request, err := l0.BuildCompatibleChatToolRequest(route, a.provider.lastCall().Request)
		if err != nil {
			t.Fatal(err)
		}
		if tokens := nativeBodyTokens(t, nil, request.Body); tokens < 100_000 || tokens > nativeDefaultTokenLimit {
			t.Fatalf("last request has %d tokens, want a count near the limit", tokens)
		}
	})
	for name, tt := range map[string]struct {
		limit int64
		bytes int
		want  leaf.ProviderReason
	}{
		"below 16 bytes a token": {limit: 1000, bytes: 15_900},
		"over 16 bytes a token":  {limit: 1000, bytes: 16_001, want: leaf.ProviderContextBudgetExceeded},
		"limit zero":             {limit: 0, bytes: 1, want: leaf.ProviderContextBudgetExceeded},
		"limit that wraps":       {limit: math.MinInt64/16 - 1, bytes: 1, want: leaf.ProviderContextBudgetExceeded},
		"smallest limit":         {limit: math.MinInt64, bytes: 1, want: leaf.ProviderContextBudgetExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			a := newNativeTestAttempt(t, l0.ReplayNativeConversation)
			spec := a.handler.run.req.ExecuteStep
			spec.Prompt, spec.Native.PromptTokenLimit = strings.Repeat("x", tt.bytes), tt.limit
			if tt.want == "" {
				a.mustTurn(t, 1, spec.Prompt)
				return
			}
			_, err := a.turn(t.Context(), 1, spec.Prompt)
			assertExecutionProviderReason(t, err, tt.want)
			if a.provider.count() != 0 {
				t.Fatal("the refused turn reached the provider broker")
			}
		})
	}
}
