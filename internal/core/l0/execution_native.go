package l0

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"

	"github.com/dostark/exaix-go/internal/leaf"
)

// ErrNativeResults reports tool results that do not answer each call of the open round once and in order.
var ErrNativeResults = errors.New("tool results do not match the calls of the open round")

var (
	errNativeCallID    = errors.New("tool call ID exceeds the byte ceiling")
	errNativeArguments = errors.New("tool call arguments are not strict JSON")
)

// NativeRound is one validated provider round that waits for its tool results.
type NativeRound struct{ pending *pendingRound }

func (p ToolsRoundPolicy) roundLimits() roundLimits {
	return roundLimits{
		maxResponseCalls: p.MaxResponseCalls, maxArgumentBytes: p.MaxArgumentBytes, maxReplayBytes: p.MaxReplayBytes,
	}
}

// AdmitNativeRound validates the tool calls of an execution reply against the call IDs of the earlier rounds.
// A worker must be able to receive and answer each call, so a long ID and arguments that are not strict JSON refuse.
func AdmitNativeRound(
	resp ProviderRoundResponse, policy ToolsRoundPolicy, usedIDs map[string]struct{},
) (NativeRound, error) {
	assistant, err := buildAssistantReplay(resp)
	if err != nil {
		return NativeRound{}, err
	}
	pending, err := validateProviderRound(resp.ToolCalls, assistant, policy.roundLimits(), usedIDs)
	if err != nil {
		return NativeRound{}, err
	}
	for _, call := range resp.ToolCalls {
		if len(call.ID) > leaf.MaxToolCallIDBytes {
			return NativeRound{}, errNativeCallID
		}
		arguments, err := json.Marshal(call.Input)
		if err != nil {
			return NativeRound{}, err
		}
		if !jsontext.Value(arguments).IsValid() {
			return NativeRound{}, errNativeArguments
		}
	}
	return NativeRound{pending: pending}, nil
}

// CompleteNativeRound joins the round with one result for each call, in call order, and cuts long results.
// It does not change the round, so a refused set of results leaves it open.
func CompleteNativeRound(
	round NativeRound, results []ToolCallResult, policy ToolsRoundPolicy,
) (ProviderToolRound, error) {
	if round.pending == nil || len(results) != len(round.pending.calls) {
		return ProviderToolRound{}, ErrNativeResults
	}
	done := *round.pending
	done.outcomes = make([]roundOutcome, len(results))
	done.completed = make([]bool, len(results))
	for index, result := range results {
		if result.ID != done.calls[index].id {
			return ProviderToolRound{}, ErrNativeResults
		}
		done.outcomes[index] = roundOutcome{
			toolUseID: result.ID, content: CapToolResultTokens(toolResultText(result), policy.ResultTokenCap, nil),
			isError: !result.Success,
		}
		done.completed[index] = true
	}
	return buildProviderToolRound(&done, policy.roundLimits())
}

// Turns returns the round as one native conversation turn for each call.
func (r ProviderToolRound) Turns() []ProviderTurn {
	turns := make([]ProviderTurn, len(r.Calls))
	for index, call := range r.Calls {
		turns[index] = ProviderTurn{
			ToolUseID: call.ToolUseID, ToolName: call.ToolName, ToolInput: call.ToolInput,
			ToolResultContent: call.ToolResultContent, ToolResultIsError: call.ToolResultIsError,
			ReasoningContent: r.Assistant.ReasoningContent,
		}
	}
	return turns
}

// EstimateNativeRequestTokens estimates the tokens of the prompt and the replayed tool turns of a request.
func EstimateNativeRequestTokens(request ProviderRoundRequest) (int64, error) {
	tokens := EstimateTokens(request.Prompt)
	var turns []ProviderTurn
	if round := request.PriorRound; round != nil {
		turns = round.Turns()
		if text := round.Assistant.AssistantContent; text != nil {
			tokens += EstimateTokens(*text)
		}
	}
	if conversation := request.NativeConversation; conversation != nil {
		turns = conversation.Turns
		tokens += EstimateTokens(conversation.RoundInstruction)
	}
	for _, turn := range turns {
		arguments, err := json.Marshal(turn.ToolInput)
		if err != nil {
			return 0, err
		}
		tokens += EstimateTokens(turn.ToolName) + EstimateTokens(string(arguments)) +
			EstimateTokens(string(turn.ToolResultContent))
		if turn.ReasoningContent != nil {
			tokens += EstimateTokens(*turn.ReasoningContent)
		}
	}
	return int64(tokens), nil
}

// ParseNativeToolResponse maps the tool calls of a reply to actions. A reply without tool calls is complete, and
// its text does not matter.
func ParseNativeToolResponse(resp ProviderRoundResponse) ReactResponse {
	if len(resp.ToolCalls) == 0 {
		return ReactResponse{IsComplete: true}
	}
	actions := make([]ReactAction, len(resp.ToolCalls))
	for index, call := range resp.ToolCalls {
		actions[index] = ReactAction{Tool: call.Name, Params: call.Input}
	}
	return ReactResponse{Actions: actions}
}
