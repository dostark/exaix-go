package l0

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"

	"github.com/dostark/exaix-go/internal/leaf"
)

// ErrNativeResults reports tool results that do not answer each call of the open round once and in order.
var ErrNativeResults = errors.New("tool results do not match the calls of the open round")

var (
	errNativeCallID       = errors.New("tool call ID exceeds the byte ceiling")
	errNativeArguments    = errors.New("tool call arguments are not strict JSON")
	errNativeRequestBytes = errors.New("native request is over the byte limit")
	errCallCeiling        = errors.New(planningLoopCallCeilingText)
	errArgumentCeiling    = errors.New(planningLoopArgumentCeilingText)
	errReplayCeiling      = errors.New(planningLoopReplayCeilingText)
	errResultCeiling      = errors.New(planningLoopResultCeilingText)
)

// NativeRefusalCause names why the daemon refused a native round. It has no text of the provider or the worker.
type NativeRefusalCause string

// The causes of a refused native round. Each of the first three has its own setting in [tools].
const (
	NativeRefusalCalls     NativeRefusalCause = "too_many_calls"
	NativeRefusalArguments NativeRefusalCause = "arguments_too_large"
	NativeRefusalReplay    NativeRefusalCause = "round_too_large"
	// NativeRefusalInvalidCall is a call that the round cannot carry, such as a repeated ID. No setting permits it.
	NativeRefusalInvalidCall NativeRefusalCause = "invalid_call"
)

// NativeRefusalCauseOf returns the cause of an error of AdmitNativeRound or CompleteNativeRound.
func NativeRefusalCauseOf(err error) NativeRefusalCause {
	switch {
	case errors.Is(err, errCallCeiling):
		return NativeRefusalCalls
	case errors.Is(err, errArgumentCeiling):
		return NativeRefusalArguments
	case errors.Is(err, errReplayCeiling), errors.Is(err, errResultCeiling):
		return NativeRefusalReplay
	default:
		return NativeRefusalInvalidCall
	}
}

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
	for index, call := range resp.ToolCalls {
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
		if err := compactToolParams(pending.calls[index].original.Input); err != nil {
			return NativeRound{}, err
		}
	}
	return NativeRound{pending: pending}, nil
}

// compactToolParams removes the whitespace between JSON tokens, because the argument limit does not count it and a
// conversation keeps its arguments.
func compactToolParams(params ToolParams) error {
	for index := range params {
		compact, err := jsonNoEscape(params[index].Value)
		if err != nil {
			return err
		}
		params[index].Value = json.RawMessage(compact)
	}
	return nil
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

// byteLimitWriter counts the bytes that it gets and fails over its limit.
type byteLimitWriter struct{ free int64 }

func (w *byteLimitWriter) Write(data []byte) (int, error) {
	w.free -= int64(len(data))
	if w.free < 0 {
		return 0, errNativeRequestBytes
	}
	return len(data), nil
}

// NativeRequestOverBytes reports whether the messages of a request are over limit bytes in provider wire form. It
// stops at the limit, so it does not hold the complete body. A request that has no wire form is not over it.
func NativeRequestOverBytes(request ProviderRoundRequest, limit int64) bool {
	messages, err := buildCompatibleToolMessages(request)
	if err != nil {
		return false
	}
	return errors.Is(jsonv2.MarshalWrite(&byteLimitWriter{free: limit}, messages), errNativeRequestBytes)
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
