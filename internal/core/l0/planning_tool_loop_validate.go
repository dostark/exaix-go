package l0

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

func refusalEvents(resp ProviderRoundResponse, round int) ([]PlanningLoopEvent, error) {
	if resp.StopReason != leaf.ResponseStopReasonRefusal {
		return nil, nil
	}
	payload, err := json.Marshal(responseRefusedPayload{
		Model: resp.Model, Round: round, StopReason: resp.StopReason,
		ResponseLength: utf8.RuneCountInString(resp.Content),
	})
	if err != nil {
		return nil, err
	}
	return []PlanningLoopEvent{{
		Type: EventAgentResponseRefused, Target: resp.Model, Payload: payload,
	}}, nil
}

func (l *PlanningToolLoop) admitRound(resp ProviderRoundResponse) (*pendingRound, error) {
	assistant, err := buildAssistantReplay(resp)
	if err != nil {
		return nil, err
	}
	limits := roundLimits{
		maxResponseCalls: l.cfg.Policy.MaxResponseCalls,
		maxArgumentBytes: l.cfg.Policy.MaxArgumentBytes,
		maxReplayBytes:   l.cfg.Policy.MaxReplayBytes,
	}
	return validateProviderRound(resp.ToolCalls, assistant, limits, l.consumedIDs)
}

func (l *PlanningToolLoop) admitNativeRound(resp ProviderRoundResponse) (*pendingRound, error) {
	limits := roundLimits{
		maxResponseCalls: l.cfg.Policy.MaxResponseCalls,
		maxArgumentBytes: l.cfg.Policy.MaxArgumentBytes,
		maxReplayBytes:   l.cfg.Policy.MaxReplayBytes,
	}
	pending, err := validateProviderRound(resp.ToolCalls, ProviderAssistantReplay{}, limits, l.consumedIDs)
	if err != nil {
		return nil, err
	}
	pending.reasoningContent = cloneStringPointer(resp.ReasoningContent)
	return pending, nil
}

func buildAssistantReplay(resp ProviderRoundResponse) (ProviderAssistantReplay, error) {
	rawCalls := resp.RawToolCalls
	if len(rawCalls) == 0 {
		built, err := synthesizeRawToolCalls(resp.ToolCalls)
		if err != nil {
			return ProviderAssistantReplay{}, err
		}
		rawCalls = built
	}
	var assistantContent *string
	if resp.Content != "" {
		content := resp.Content
		assistantContent = &content
	}
	calls := make([]ProviderToolCall, len(resp.ToolCalls))
	for index, call := range resp.ToolCalls {
		calls[index] = cloneProviderToolCall(call)
	}
	return ProviderAssistantReplay{
		Provider:         planningLoopAssistantProvider,
		AssistantContent: assistantContent,
		ReasoningContent: cloneStringPointer(resp.ReasoningContent),
		ReasoningDetails: slices.Clone(resp.ReasoningDetails),
		ToolCalls:        calls,
		RawToolCalls:     cloneRawMessage(rawCalls),
	}, nil
}

func synthesizeRawToolCalls(calls []ProviderToolCall) (json.RawMessage, error) {
	raw := make([]rawOpenAIToolCall, 0, len(calls))
	for _, call := range calls {
		arguments := call.RawArguments
		if arguments == "" {
			encoded, err := json.Marshal(call.Input)
			if err != nil {
				return nil, err
			}
			arguments = string(encoded)
		}
		raw = append(raw, rawOpenAIToolCall{
			ID: call.ID, Type: planningLoopOpenAIFunctionType,
			Function: rawOpenAIFunction{Name: call.Name, Arguments: arguments},
		})
	}
	return json.Marshal(raw)
}

func validateProviderRound(
	calls []ProviderToolCall,
	assistant ProviderAssistantReplay,
	limits roundLimits,
	earlier map[string]struct{},
) (*pendingRound, error) {
	if len(calls) == 0 {
		return nil, errors.New(planningLoopEmptyRoundText)
	}
	if len(calls) > limits.maxResponseCalls {
		return nil, errors.New(planningLoopCallCeilingText)
	}
	assistantBytes, err := marshalAssistantReplay(assistant)
	if err != nil {
		return nil, err
	}
	if len(assistantBytes) > limits.maxReplayBytes {
		return nil, errors.New(planningLoopReplayCeilingText)
	}
	seen := make(map[string]struct{}, len(calls))
	pending := &pendingRound{
		calls:     make([]validatedCall, 0, len(calls)),
		assistant: assistant,
		outcomes:  make([]roundOutcome, len(calls)),
		completed: make([]bool, len(calls)),
	}
	for index, call := range calls {
		if err := validateCallIdentity(call, seen, earlier); err != nil {
			return nil, err
		}
		if err := validateCallArgumentBounds(call, limits.maxArgumentBytes); err != nil {
			return nil, err
		}
		pending.calls = append(pending.calls, validatedCall{
			id: call.ID, index: index, original: cloneProviderToolCall(call),
			invalidArguments: call.Input == nil,
		})
	}
	return pending, nil
}

func validateCallIdentity(call ProviderToolCall, seen, earlier map[string]struct{}) error {
	if jsTrim(call.ID) == "" {
		return errors.New(planningLoopEmptyCallIDText)
	}
	if jsTrim(call.Name) == "" {
		return errors.New(planningLoopEmptyCallNameText)
	}
	if _, duplicate := seen[call.ID]; duplicate {
		return errors.New(planningLoopDuplicateCallIDText)
	}
	if _, used := earlier[call.ID]; used {
		return errors.New(planningLoopReusedCallIDText)
	}
	seen[call.ID] = struct{}{}
	return nil
}

func validateCallArgumentBounds(call ProviderToolCall, maxBytes int) error {
	encoded, err := json.Marshal(call.Input)
	if err != nil {
		return err
	}
	if len(encoded) > maxBytes {
		return errors.New(planningLoopArgumentCeilingText)
	}
	return nil
}

func marshalAssistantReplay(replay ProviderAssistantReplay) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(assistantReplayWire{
		Provider: replay.Provider, AssistantContent: replay.AssistantContent,
		ReasoningContent: replay.ReasoningContent, ReasoningDetails: replay.ReasoningDetails,
		ToolCalls: replay.RawToolCalls,
	})
	if err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

func (l *PlanningToolLoop) processCalls(pending *pendingRound, events *[]PlanningLoopEvent) error {
	for index := range pending.calls {
		dispatch, callEvents, err := l.processCall(pending, index, pending.calls[index])
		if err != nil {
			return err
		}
		*events = append(*events, callEvents...)
		if dispatch != nil {
			pending.dispatch = append(pending.dispatch, *dispatch)
		}
	}
	return nil
}

func (l *PlanningToolLoop) processCall(
	pending *pendingRound,
	index int,
	call validatedCall,
) (*pendingDispatch, []PlanningLoopEvent, error) {
	original := call.original
	if index >= l.cfg.Policy.ExecutionCap {
		events, err := l.recordDaemonFailure(pending, index, original.Name, original.Input,
			planningLoopCallLimitText)
		return nil, events, err
	}
	if call.invalidArguments {
		events, err := l.recordDaemonFailure(pending, index, original.Name, original.Input,
			planningLoopInvalidArgumentsText)
		return nil, events, err
	}
	l.toolCallCount++
	canonical := l.canonicalizeCall(original)
	var events []PlanningLoopEvent
	if canonical.Rewritten {
		event, err := aliasRewriteEvent(canonical, pending.model, original.ID)
		if err != nil {
			return nil, nil, err
		}
		events = append(events, event)
	}
	if _, allowed := l.allowedTools[canonical.Name]; !allowed {
		message := fmt.Sprintf(planningLoopNotInCatalogFormat, canonical.Name)
		callEvents, err := l.recordDaemonFailure(pending, index, canonical.Name, canonical.Params, message)
		return nil, append(events, callEvents...), err
	}
	enriched := enrichPortalPathParam(canonical.Name, canonical.Params, l.cfg.PortalAlias)
	relative, denied := CheckToolConfinement(canonical.Name, enriched, l.cfg.PortalAlias)
	if denied != "" {
		event, err := PathAccessDeniedEvent(canonical.Name, enriched, denied)
		if err != nil {
			return nil, nil, err
		}
		events = append(events, event)
		callEvents, err := l.recordDaemonFailure(pending, index, canonical.Name, canonical.Params, denied)
		return nil, append(events, callEvents...), err
	}
	return &pendingDispatch{
		callIndex:      index,
		original:       original,
		canonicalName:  canonical.Name,
		canonicalInput: canonical.Params,
		dispatch: ProviderToolCall{
			ID: original.ID, Name: canonical.Name, Input: relative, RawArguments: original.RawArguments,
		},
	}, events, nil
}

func (l *PlanningToolLoop) canonicalizeCall(call ProviderToolCall) CanonicalizedToolCall {
	canonicalName := CanonicalizeToolName(call.Name)
	return CanonicalizeToolCall(call.Name, call.Input, l.acceptedParams[canonicalName])
}

func enrichPortalPathParam(tool string, params ToolParams, portalAlias string) ToolParams {
	if tool == string(leaf.ToolGetModuleDependencies) || portalAlias == "" {
		return params
	}
	for _, param := range params {
		if param.Key != toolParamPath {
			continue
		}
		value, ok := jsonStringValue(param.Value)
		if !ok || value == "" || strings.HasPrefix(value, "@") {
			return params
		}
		enriched := cloneToolParams(params)
		for index := range enriched {
			if enriched[index].Key == toolParamPath {
				enriched[index].Value = stringParamValue("@" + portalAlias + "/" + value)
			}
		}
		return enriched
	}
	return params
}

func (l *PlanningToolLoop) recordDaemonFailure(
	pending *pendingRound,
	index int,
	tool string,
	args ToolParams,
	message string,
) ([]PlanningLoopEvent, error) {
	content := encodeJSONString(message)
	capped := CapToolResultTokens(content, l.cfg.Policy.ResultTokenCap, l.tokenizer)
	pending.outcomes[index] = roundOutcome{
		toolUseID: pending.calls[index].id, content: capped, isError: true,
	}
	pending.completed[index] = true
	event, err := l.dynamicToolCallEvent(pending.round, tool, args, capped)
	if err != nil {
		return nil, err
	}
	return []PlanningLoopEvent{event}, nil
}

func (l *PlanningToolLoop) dynamicToolCallEvent(
	round int,
	tool string,
	args ToolParams,
	content string,
) (PlanningLoopEvent, error) {
	payload, err := json.Marshal(dynamicToolCallPayload{
		Tool: tool, Args: args, ResultSummary: truncateRunes(content, leaf.ReactToolResultSummaryMax),
		Iteration: round, Phase: planningLogPhase,
	})
	if err != nil {
		return PlanningLoopEvent{}, err
	}
	return PlanningLoopEvent{Type: eventDynamicToolCall, Target: planningLogPhase, Payload: payload}, nil
}

func aliasRewriteEvent(
	canonical CanonicalizedToolCall,
	model, callID string,
) (PlanningLoopEvent, error) {
	payload, err := json.Marshal(aliasRewrittenPayload{
		RequestedName: canonical.RequestedName,
		CanonicalName: canonical.Name,
		RenamedParams: canonical.RenamedParams,
		DroppedParams: canonical.DroppedParams,
		EntryPoint:    string(leaf.ToolCallEntryPointPlanningLoop),
		Model:         model,
		ModelCallID:   callID,
	})
	if err != nil {
		return PlanningLoopEvent{}, err
	}
	return PlanningLoopEvent{Type: eventToolAliasRewritten, Target: canonical.Name, Payload: payload}, nil
}

// PathAccessDeniedEvent builds the kept security.path_access_denied event for a refused tool call.
func PathAccessDeniedEvent(tool string, params ToolParams, message string) (PlanningLoopEvent, error) {
	payload, err := json.Marshal(pathAccessDeniedPayload{Tool: tool, Params: params, Error: message})
	if err != nil {
		return PlanningLoopEvent{}, err
	}
	return PlanningLoopEvent{Type: eventSecurityPathAccessDenied, Target: tool, Payload: payload}, nil
}

func buildRoundTranscript(round ProviderToolRound, roundNumber int) string {
	var out strings.Builder
	for _, call := range round.Calls {
		fmt.Fprintf(&out, planningLoopTranscriptFormat,
			leaf.PlanningToolResultTag, call.ToolName, roundNumber,
			toolResultContentText(call.ToolResultContent), leaf.PlanningToolResultTag)
	}
	return out.String()
}

func toolResultContentText(raw json.RawMessage) string {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	return string(raw)
}

func cloneToolParams(params ToolParams) ToolParams {
	if params == nil {
		return nil
	}
	out := make(ToolParams, len(params))
	for index, param := range params {
		out[index] = ToolParam{Key: param.Key, Value: slices.Clone(param.Value)}
	}
	return out
}

func cloneRawMessage(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	return slices.Clone(raw)
}

func cloneStringPointer(value *string) *string {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func cloneProviderToolCall(call ProviderToolCall) ProviderToolCall {
	call.Input = cloneToolParams(call.Input)
	return call
}

func cloneProviderTurn(turn ProviderTurn) ProviderTurn {
	turn.AssistantContent = cloneStringPointer(turn.AssistantContent)
	turn.ToolInput = cloneToolParams(turn.ToolInput)
	turn.ToolResultContent = cloneRawMessage(turn.ToolResultContent)
	turn.ThoughtSignature = cloneStringPointer(turn.ThoughtSignature)
	turn.ReasoningContent = cloneStringPointer(turn.ReasoningContent)
	return turn
}

func cloneProviderToolRound(round ProviderToolRound) ProviderToolRound {
	calls := make([]ProviderToolResultEntry, len(round.Calls))
	for index, entry := range round.Calls {
		entry.ToolInput = cloneToolParams(entry.ToolInput)
		entry.ToolResultContent = cloneRawMessage(entry.ToolResultContent)
		calls[index] = entry
	}
	return ProviderToolRound{Calls: calls, Assistant: cloneAssistantReplay(round.Assistant)}
}

func cloneAssistantReplay(replay ProviderAssistantReplay) ProviderAssistantReplay {
	replay.AssistantContent = cloneStringPointer(replay.AssistantContent)
	replay.ReasoningContent = cloneStringPointer(replay.ReasoningContent)
	replay.ReasoningDetails = slices.Clone(replay.ReasoningDetails)
	replay.RawToolCalls = cloneRawMessage(replay.RawToolCalls)
	toolCalls := make([]ProviderToolCall, len(replay.ToolCalls))
	for index, call := range replay.ToolCalls {
		toolCalls[index] = cloneProviderToolCall(call)
	}
	replay.ToolCalls = toolCalls
	return replay
}
