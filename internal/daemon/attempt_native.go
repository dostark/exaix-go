package daemon

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const nativeRoundInstructionFmt = "Iteration %d of %d. " +
	"Continue with the next permitted tool call or return the final answer."

// NativeExecutionSpec holds the native limits of one attempt. It stays in the daemon.
type NativeExecutionSpec struct {
	Policy l0.ToolsRoundPolicy
	Replay l0.ReplayMode
	// PromptTokenLimit bounds the estimate of the prompt and the replayed rounds of one call.
	PromptTokenLimit int64
}

// nativeTurns is the conversation of one attempt. The mutex of the attempt handler guards it.
type nativeTurns struct {
	open    *l0.NativeRound     // the round that waits for the results of the worker
	usedIDs map[string]struct{} // the call IDs of all rounds
	turns   []l0.ProviderTurn   // the completed rounds, for the native conversation only
}

// claim checks the results of the worker and builds the provider request. A refusal changes nothing.
func (n *nativeTurns) claim(
	call l0.ProviderRoundRequest, results []attempt.ToolResultEntry, spec *ExecuteStepSpec,
) (l0.ProviderRoundRequest, leaf.ProviderReason) {
	policy, conversation := spec.Native.Policy, spec.Native.Replay == l0.ReplayNativeConversation
	first := call.CallIndex == 1
	if first == (n.open != nil) || (first && len(results) != 0) || (conversation && call.Prompt != spec.Prompt) {
		return call, leaf.ProviderScopeDenied
	}
	if conversation {
		call.NativeConversation = &l0.NativeConversation{InitialPrompt: call.Prompt, Turns: n.turns}
	}
	if !first {
		round, err := l0.CompleteNativeRound(*n.open, nativeResults(results), policy)
		if err != nil {
			return call, nativeResultsReason(err)
		}
		replayRound(&call, round, spec.Task.MaxIterations)
	}
	tokens, err := l0.EstimateNativeRequestTokens(call)
	if err != nil {
		return call, leaf.ProviderResponseInvalid
	}
	if tokens > spec.Native.PromptTokenLimit {
		return call, leaf.ProviderContextBudgetExceeded
	}
	call.Tools, call.ToolChoice = l0.CoreExecutionTools(), l0.ToolChoiceAuto
	call.DisableParallel = policy.Mode == leaf.ToolsRoundModeOff
	n.open = nil
	if conversation {
		n.turns = call.NativeConversation.Turns
	}
	return call, ""
}

func nativeResultsReason(err error) leaf.ProviderReason {
	if errors.Is(err, l0.ErrNativeResults) {
		return leaf.ProviderScopeDenied
	}
	return leaf.ProviderResponseInvalid
}

// replayRound adds the completed round to the request. Only a native conversation keeps the earlier rounds.
func replayRound(call *l0.ProviderRoundRequest, round l0.ProviderToolRound, maxIterations int) {
	conversation := call.NativeConversation
	if conversation == nil {
		call.PriorRound = &round
		return
	}
	conversation.Turns = append(conversation.Turns, round.Turns()...)
	conversation.RoundInstruction = fmt.Sprintf(nativeRoundInstructionFmt, call.CallIndex, maxIterations)
}

func nativeResults(entries []attempt.ToolResultEntry) []l0.ToolCallResult {
	results := make([]l0.ToolCallResult, len(entries))
	for index, entry := range entries {
		results[index] = l0.ToolCallResult{ID: entry.ID, Success: !entry.IsError}
		if entry.IsError {
			results[index].Error = &entry.Content
		} else {
			results[index].Data = json.RawMessage(entry.Content)
		}
	}
	return results
}

// admit opens the round of a provider reply. A reply without tool calls opens no round, so no turn can follow it.
func (n *nativeTurns) admit(response l0.ProviderRoundResponse, policy l0.ToolsRoundPolicy) error {
	if len(response.ToolCalls) == 0 {
		return nil
	}
	round, err := l0.AdmitNativeRound(response, policy, n.usedIDs)
	if err != nil {
		return err
	}
	if n.usedIDs == nil {
		n.usedIDs = make(map[string]struct{})
	}
	for _, call := range response.ToolCalls {
		n.usedIDs[call.ID] = struct{}{}
	}
	n.open = &round
	return nil
}

// admitNativeReply opens the round of the reply and returns the members that the worker uses.
func (h *attemptHandler) admitNativeReply(
	response l0.ProviderRoundResponse, spec *NativeExecutionSpec,
) (l0.ProviderRoundResponse, error) {
	h.mu.Lock()
	err := h.native.admit(response, spec.Policy)
	h.mu.Unlock()
	if err != nil {
		return l0.ProviderRoundResponse{}, h.recordRoundRefusal(providerReasonErr(leaf.ProviderResponseInvalid))
	}
	reply := l0.ProviderRoundResponse{
		Model: response.Model, Content: response.Content,
		FinishReason: response.FinishReason, StopReason: response.StopReason,
		PromptTokens: response.PromptTokens, CompletionTokens: response.CompletionTokens,
	}
	for _, call := range response.ToolCalls {
		reply.ToolCalls = append(reply.ToolCalls, l0.ProviderToolCall{ID: call.ID, Name: call.Name, Input: call.Input})
	}
	return reply, nil
}
