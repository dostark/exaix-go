package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// RecordExecutionNativeRefused is the warn log record of the cause of a refused native round.
	RecordExecutionNativeRefused = "execution.native.refused"

	nativeRoundInstructionFmt = "Iteration %d of %d. " +
		"Continue with the next permitted tool call or return the final answer."
	fieldCallIndex = "call_index"

	// A conversation with more bytes than this for each token of the limit is refused before the daemon builds the
	// complete request and counts its tokens. Usual text and source code have 3 to 12 bytes for each token. Indented
	// code and tables can have up to 16. Text with long runs of one character can have more.
	maxNativeBytesPerToken = 16
)

// NativeExecutionSpec holds the native limits of one attempt. It stays in the daemon.
type NativeExecutionSpec struct {
	Policy l0.ToolsRoundPolicy
	Replay l0.ReplayMode
	// PromptTokenLimit bounds the measured input tokens of one provider request.
	PromptTokenLimit int64
}

// nativeTurns is the conversation of one attempt. The mutex of the attempt handler guards it.
type nativeTurns struct {
	open    *l0.NativeRound     // the round that waits for the results of the worker
	usedIDs map[string]struct{} // the call IDs of all rounds
	turns   []l0.ProviderTurn   // the completed rounds, for the native conversation only
	// logged holds the recorded causes, so a worker that repeats a refused turn does not fill the log.
	logged map[l0.NativeRefusalCause]struct{}
}

// claim checks the results of the worker and builds the provider request. A refusal changes nothing. The provider
// broker measures the tokens of the built request; claim refuses only a conversation that is far over the limit.
func (n *nativeTurns) claim(
	call l0.ProviderRoundRequest, results []attempt.ToolResultEntry, spec *ExecuteStepSpec,
) (l0.ProviderRoundRequest, error) {
	// The provider broker has no limit for a value below 1, so such a limit refuses here.
	if spec.Native.PromptTokenLimit < 1 {
		return call, providerReasonErr(leaf.ProviderContextBudgetExceeded)
	}
	policy, conversation := spec.Native.Policy, spec.Native.Replay == l0.ReplayNativeConversation
	first := call.CallIndex == 1
	if first == (n.open != nil) || (first && len(results) != 0) || (conversation && call.Prompt != spec.Prompt) {
		return call, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if conversation {
		call.NativeConversation = &l0.NativeConversation{InitialPrompt: call.Prompt, Turns: n.turns}
	}
	if !first {
		round, err := l0.CompleteNativeRound(*n.open, nativeResults(results), policy)
		if err != nil {
			return call, err
		}
		replayRound(&call, round, spec.Task.MaxIterations)
	}
	limit := min(spec.Native.PromptTokenLimit, math.MaxInt64/maxNativeBytesPerToken)
	if l0.NativeRequestOverBytes(call, limit*maxNativeBytesPerToken) {
		return call, providerReasonErr(leaf.ProviderContextBudgetExceeded)
	}
	call.Tools, call.ToolChoice = l0.CoreExecutionTools(l0.CoreExecutionOptions{
		RunCommandEnabled: runCommandTaskEnabled(spec.Task),
	}), l0.ToolChoiceAuto
	call.DisableParallel = policy.Mode == leaf.ToolsRoundModeOff
	n.open = nil
	if conversation {
		n.turns = call.NativeConversation.Turns
	}
	return call, nil
}

// refuseNativeRound maps an error of the native turns to its provider reason and records the cause of an invalid
// round one time for each attempt. The caller holds the mutex.
func (h *attemptHandler) refuseNativeRound(callIndex int, err error) error {
	reason := leaf.ProviderResponseInvalid
	if refusal, ok := errors.AsType[*attempt.ProviderError](err); ok {
		reason = refusal.Reason()
	} else if errors.Is(err, l0.ErrNativeResults) {
		reason = leaf.ProviderScopeDenied
	}
	if reason == leaf.ProviderScopeDenied {
		return providerReasonErr(reason)
	}
	h.providerRefusal = reason
	if reason == leaf.ProviderResponseInvalid {
		h.recordNativeRefusal(callIndex, l0.NativeRefusalCauseOf(err))
	}
	return providerReasonErr(reason)
}

func (h *attemptHandler) recordNativeRefusal(callIndex int, cause l0.NativeRefusalCause) {
	if _, repeated := h.native.logged[cause]; repeated {
		return
	}
	if h.native.logged == nil {
		h.native.logged = make(map[l0.NativeRefusalCause]struct{})
	}
	h.native.logged[cause] = struct{}{}
	h.coordinator.logger.Warn(RecordExecutionNativeRefused,
		fieldAttemptID, h.run.attemptID, fieldRunID, string(h.run.req.RunID), fieldStep, h.run.req.Step,
		fieldCallIndex, callIndex, fieldCause, string(cause))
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
	defer h.mu.Unlock()
	if err := h.native.admit(response, spec.Policy); err != nil {
		return l0.ProviderRoundResponse{}, h.refuseNativeRound(h.executionCall, err)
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
