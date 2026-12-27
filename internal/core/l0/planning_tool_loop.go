package l0

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventAgentResponseRefused is the Go-only action of a planning round stopped by a refusal.
	EventAgentResponseRefused = "agent.response_refused"
	// ToolChoiceAuto lets the model choose between a tool call and a final answer.
	ToolChoiceAuto = "auto"
	// ToolCallInvalidArgumentsText is the result of a call whose arguments are not a JSON object.
	ToolCallInvalidArgumentsText = "tool call arguments are not a valid JSON object; call skipped"
	// ToolCallLimitText is the result of a call above the call limit of its round.
	ToolCallLimitText = "tool call limit reached for this round; call skipped"

	eventDynamicToolCall          = "dynamic_tool_call"
	eventToolAliasRewritten       = "tool.alias.rewritten"
	eventSecurityPathAccessDenied = "security.path_access_denied"

	planningLogPhase               = "planning"
	planningLoopToolChoiceNone     = "none"
	planningLoopAssistantProvider  = "openai-chat"
	planningLoopTranscriptFormat   = "\n<%s tool=\"%s\" round=\"%d\">\n%s\n</%s>\n"
	planningLoopSegmentSeparator   = "\n\n"
	planningLoopNotInCatalogFormat = "Tool '%s' is not in the planning catalog"

	planningLoopCallCeilingText       = "Tool round exceeds the accepted call ceiling"
	planningLoopArgumentCeilingText   = "Tool call arguments exceed the byte ceiling"
	planningLoopReplayCeilingText     = "Tool round assistant content exceeds the replay ceiling"
	planningLoopResultCeilingText     = "Tool round with its results exceeds the replay ceiling"
	planningLoopEmptyCallIDText       = "Tool call id is empty"
	planningLoopEmptyCallNameText     = "Tool call name is empty"
	planningLoopDuplicateCallIDText   = "Tool call id is duplicated in the round"
	planningLoopReusedCallIDText      = "Tool call id was used by an earlier round"
	planningLoopEmptyRoundText        = "tool round has no calls"
	planningLoopEmptyRoundBuildText   = "a tool round with no calls cannot be built"
	planningLoopOpenAIFunctionType    = "function"
	planningLoopEmptyToolResultObject = "{}"
	planningLoopJSONNullText          = "null"
)

// errReplayModeUnsupported reports a replay mode that this loop does not implement yet.
var errReplayModeUnsupported = errors.New("planning tool loop replay mode is unsupported")

// ReplayMode names the replay protocol of one provider route.
type ReplayMode string

// The replay modes of the planning tool loop.
const (
	// ReplayGroupedRound replays the latest completed round whole as priorRound.
	ReplayGroupedRound ReplayMode = "grouped_round"
	// ReplayNativeConversation replays the immutable native conversation snapshot.
	ReplayNativeConversation ReplayMode = "native_conversation"
)

// ProviderToolCall is one tool call returned by a provider.
type ProviderToolCall struct {
	ID           string
	Name         string
	Input        ToolParams
	RawArguments string
}

// ProviderTurn is one legacy native tool exchange kept for the conversation snapshot.
type ProviderTurn struct {
	ToolUseID         string
	ToolName          string
	AssistantContent  *string
	ToolInput         ToolParams
	ToolResultContent json.RawMessage
	ToolResultIsError bool
	ThoughtSignature  *string
	ReasoningContent  *string
}

// ProviderToolResultEntry is one tool result of a completed round.
type ProviderToolResultEntry struct {
	ToolUseID         string
	ToolName          string
	Index             int
	ToolInput         ToolParams
	ThoughtSignature  *string
	ToolResultContent json.RawMessage
	ToolResultIsError bool
}

// ProviderAssistantReplay carries the assistant content of one round verbatim.
type ProviderAssistantReplay struct {
	Provider         string
	AssistantContent *string
	ReasoningContent *string
	ReasoningDetails []json.RawMessage
	ToolCalls        []ProviderToolCall
	RawToolCalls     json.RawMessage
}

// ProviderToolRound is one completed provider response with every tool result it requested.
type ProviderToolRound struct {
	Calls     []ProviderToolResultEntry
	Assistant ProviderAssistantReplay
}

// NativeConversation is the immutable conversation state of the native replay mode.
type NativeConversation struct {
	InitialPrompt    string
	Turns            []ProviderTurn
	Rounds           []ProviderToolRound
	RoundInstruction string
}

// ProviderRoundRequest is one round request that the daemon sends to a provider.
type ProviderRoundRequest struct {
	Prompt             string
	Tools              []Tool
	ToolChoice         string
	ForcedToolName     string
	DisableParallel    bool
	NativeConversation *NativeConversation
	PriorRound         *ProviderToolRound
	JSONSchema         json.RawMessage
	Effort             string
	Thinking           *bool
	ThinkingBudget     *int64
	CallIndex          int
	MaxTokens          *int64
	Temperature        *float64
}

// ProviderRoundResponse is one provider reply with its usage and exact replay fields.
type ProviderRoundResponse struct {
	Model            string
	Content          string
	FinishReason     string
	StopReason       string
	ReasoningContent *string
	ReasoningDetails []json.RawMessage
	RawToolCalls     json.RawMessage
	ToolCalls        []ProviderToolCall
	PromptTokens     int
	CompletionTokens int
}

// ToolCallResult is one broker tool result that answers a dispatched call.
type ToolCallResult struct {
	ID      string
	Success bool
	Data    json.RawMessage
	Error   *string
}

// PlanningLoopConfig holds the trusted inputs of one planning tool loop.
type PlanningLoopConfig struct {
	BasePrompt  string
	Offered     []Tool
	MaxRounds   int
	Policy      ToolsRoundPolicy
	PortalAlias string
	Replay      ReplayMode
	JSONSchema  bool
}

// PlanningLoopEvent is one journal row that the loop returns for the daemon to append.
type PlanningLoopEvent struct {
	Type    string
	Target  string
	Payload json.RawMessage
}

// RoundStep is the loop outcome after one accepted provider response.
type RoundStep struct {
	Done       bool
	Final      ProviderRoundResponse
	StopReason leaf.PlanningToolLoopStopReason
	Dispatch   []ProviderToolCall
	Events     []PlanningLoopEvent
}

type loopPhase int

const (
	loopPhaseReady loopPhase = iota
	loopPhaseAwaitingResponse
	loopPhaseAwaitingResults
	loopPhaseDone
	loopPhaseFailed
)

type validatedCall struct {
	id               string
	index            int
	original         ProviderToolCall
	invalidArguments bool
}

type roundOutcome struct {
	toolUseID string
	content   string
	isError   bool
}

type pendingDispatch struct {
	callIndex      int
	original       ProviderToolCall
	canonicalName  string
	canonicalInput ToolParams
	dispatch       ProviderToolCall
}

type pendingRound struct {
	round            int
	model            string
	calls            []validatedCall
	assistant        ProviderAssistantReplay
	reasoningContent *string
	outcomes         []roundOutcome
	completed        []bool
	dispatch         []pendingDispatch
}

type roundLimits struct {
	maxResponseCalls int
	maxArgumentBytes int
	maxReplayBytes   int
}

type dynamicToolCallPayload struct {
	Tool          string     `json:"tool"`
	Args          ToolParams `json:"args"`
	ResultSummary string     `json:"resultSummary"`
	Iteration     int        `json:"iteration"`
	Phase         string     `json:"phase"`
}

type pathAccessDeniedPayload struct {
	Tool   string     `json:"tool"`
	Params ToolParams `json:"params"`
	Error  string     `json:"error"`
}

type responseRefusedPayload struct {
	Model          string `json:"model"`
	Round          int    `json:"round"`
	StopReason     string `json:"stop_reason"`
	ResponseLength int    `json:"response_length"`
}

type aliasRewrittenPayload struct {
	RequestedName string         `json:"requestedName"`
	CanonicalName string         `json:"canonicalName"`
	RenamedParams []RenamedParam `json:"renamedParams"`
	DroppedParams []string       `json:"droppedParams"`
	EntryPoint    string         `json:"entryPoint"`
	Model         string         `json:"model"`
	ModelCallID   string         `json:"modelCallId,omitempty"`
}

type rawOpenAIFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type rawOpenAIToolCall struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Function rawOpenAIFunction `json:"function"`
}

type assistantReplayWire struct {
	Provider         string            `json:"provider"`
	AssistantContent *string           `json:"assistantContent"`
	ReasoningContent *string           `json:"reasoningContent,omitempty"`
	ReasoningDetails []json.RawMessage `json:"reasoningDetails,omitempty"`
	ToolCalls        json.RawMessage   `json:"toolCalls"`
}

// PathAccessDeniedMessage is the kept refusal text for a broker path denial.
const PathAccessDeniedMessage = "Access denied: path is outside allowed roots"

// PlanningToolLoop is the pure grouped-round planning tool loop state machine.
type PlanningToolLoop struct {
	cfg              PlanningLoopConfig
	tokenizer        Tokenizer
	basePrompt       string
	allowedTools     map[string]struct{}
	toolDefs         []Tool
	acceptedParams   map[string]map[string]struct{}
	finalRound       int
	nextRound        int
	round            int
	callIndex        int
	transcript       string
	priorRound       *ProviderToolRound
	priorRoundNumber int
	nativeTurns      []ProviderTurn
	consumedIDs      map[string]struct{}
	rounds           int
	toolCallCount    int
	promptTokens     int
	completionTokens int
	phase            loopPhase
	pending          *pendingRound
}

// NewPlanningToolLoop validates cfg and returns a grouped-round planning tool loop.
func NewPlanningToolLoop(cfg PlanningLoopConfig, tok Tokenizer) (*PlanningToolLoop, error) {
	switch cfg.Replay {
	case ReplayGroupedRound, ReplayNativeConversation:
	default:
		return nil, errReplayModeUnsupported
	}
	if cfg.MaxRounds < 1 {
		return nil, errors.New("planning tool loop needs at least one round")
	}
	if cfg.Policy.ExecutionCap < 1 {
		return nil, errors.New("planning tool loop needs a positive execution cap")
	}
	allowed, defs := offeredToolSet(cfg.Offered)
	basePrompt := cfg.BasePrompt
	if cfg.MaxRounds > 1 {
		basePrompt += planningLoopSegmentSeparator + leaf.PlanningToolsUntrustedDataNotice
	}
	return &PlanningToolLoop{
		cfg: cfg, tokenizer: tok, basePrompt: basePrompt,
		allowedTools: allowed, toolDefs: defs,
		acceptedParams: buildAcceptedParams(cfg.Offered),
		finalRound:     cfg.MaxRounds, nextRound: 1,
		consumedIDs: map[string]struct{}{}, phase: loopPhaseReady,
	}, nil
}

func offeredToolSet(offered []Tool) (map[string]struct{}, []Tool) {
	allowed := make(map[string]struct{}, len(offered))
	defs := make([]Tool, 0, len(offered))
	for _, tool := range offered {
		name := CanonicalizeToolName(tool.Name)
		if IsRejectedNativeToolName(name) {
			continue
		}
		if _, exists := allowed[name]; exists {
			continue
		}
		allowed[name] = struct{}{}
		defs = append(defs, tool)
	}
	return allowed, defs
}

func buildAcceptedParams(offered []Tool) map[string]map[string]struct{} {
	authOnly := leaf.ToolAuthOnlyParams()
	out := map[string]map[string]struct{}{}
	sources := append(slices.Clone(PlanningToolCatalog()), offered...)
	for _, tool := range sources {
		name := CanonicalizeToolName(tool.Name)
		if _, exists := out[name]; exists {
			continue
		}
		accepted := make(map[string]struct{}, len(tool.Parameters.Properties))
		for key := range tool.Parameters.Properties {
			if slices.Contains(authOnly, key) {
				continue
			}
			accepted[key] = struct{}{}
		}
		out[name] = accepted
	}
	return out
}

// SetPolicy replaces the round policy used by subsequent rounds.
func (l *PlanningToolLoop) SetPolicy(policy ToolsRoundPolicy) {
	l.cfg.Policy = policy
}

// NextRequest builds the provider request for the next planning round.
func (l *PlanningToolLoop) NextRequest() (ProviderRoundRequest, error) {
	if l.phase != loopPhaseReady {
		return ProviderRoundRequest{}, errors.New("planning tool loop is not ready for a new round")
	}
	round := l.nextRound
	if round > l.finalRound {
		return ProviderRoundRequest{}, errors.New("planning tool loop has no rounds left")
	}
	l.round = round
	l.nextRound++
	l.rounds = round
	l.phase = loopPhaseAwaitingResponse
	isFinal := round == l.finalRound
	req := ProviderRoundRequest{CallIndex: l.callIndex}
	l.callIndex++
	if l.cfg.MaxRounds > 1 && l.cfg.Replay == ReplayNativeConversation {
		req.Prompt = l.basePrompt
		req.NativeConversation = l.buildNativeConversation(isFinal)
		if !isFinal {
			req.Tools = slices.Clone(l.toolDefs)
			req.ToolChoice = ToolChoiceAuto
			req.DisableParallel = l.cfg.Policy.Mode == leaf.ToolsRoundModeOff
		} else {
			req.ToolChoice = planningLoopToolChoiceNone
		}
		return req, nil
	}
	req.Prompt = l.buildRoundPrompt(l.transcript, isFinal)
	if l.cfg.MaxRounds > 1 {
		req.Tools = slices.Clone(l.toolDefs)
		if isFinal {
			req.ToolChoice = planningLoopToolChoiceNone
		} else {
			req.ToolChoice = ToolChoiceAuto
			req.DisableParallel = l.cfg.Policy.Mode == leaf.ToolsRoundModeOff
		}
		if l.priorRound != nil {
			prior := cloneProviderToolRound(*l.priorRound)
			req.PriorRound = &prior
		}
	}
	return req, nil
}

func (l *PlanningToolLoop) buildNativeConversation(isFinal bool) *NativeConversation {
	instruction := leaf.PlanningToolsExploreRoundInstruction
	if isFinal {
		instruction = leaf.PlanningToolsFinalRoundInstruction
	} else if len(l.nativeTurns) > 0 {
		instruction = leaf.PlanningToolsContinueRoundInstruction
	}
	turns := make([]ProviderTurn, len(l.nativeTurns))
	for index, turn := range l.nativeTurns {
		turns[index] = cloneProviderTurn(turn)
	}
	return &NativeConversation{
		InitialPrompt: l.basePrompt, Turns: turns, RoundInstruction: instruction,
	}
}

func (l *PlanningToolLoop) buildRoundPrompt(transcript string, isFinal bool) string {
	if l.cfg.MaxRounds <= 1 {
		return l.basePrompt
	}
	prompt := l.basePrompt + transcript
	if isFinal {
		return prompt + planningLoopSegmentSeparator + leaf.PlanningToolsFinalRoundInstruction
	}
	if transcript == "" {
		return prompt + planningLoopSegmentSeparator + leaf.PlanningToolsExploreRoundInstruction
	}
	return prompt
}

// AcceptResponse validates one provider response and returns the calls that the broker must run.
func (l *PlanningToolLoop) AcceptResponse(resp ProviderRoundResponse) (RoundStep, error) {
	if l.phase != loopPhaseAwaitingResponse {
		return RoundStep{}, errors.New("planning tool loop has no open round")
	}
	round := l.round
	l.promptTokens += resp.PromptTokens
	l.completionTokens += resp.CompletionTokens
	events, err := refusalEvents(resp, round)
	if err != nil {
		l.fail()
		return RoundStep{}, err
	}
	if round == l.finalRound {
		l.phase = loopPhaseDone
		return RoundStep{
			Done: true, Final: resp, StopReason: finalStopReason(resp), Events: events,
		}, nil
	}
	if len(resp.ToolCalls) == 0 {
		return l.acceptEmptyRound(resp, round, events), nil
	}
	var pending *pendingRound
	if l.cfg.Replay == ReplayNativeConversation {
		pending, err = l.admitNativeRound(resp)
	} else {
		pending, err = l.admitRound(resp)
	}
	if err != nil {
		l.fail()
		return RoundStep{}, err
	}
	pending.round, pending.model = round, resp.Model
	if err := l.processCalls(pending, &events); err != nil {
		l.fail()
		return RoundStep{}, err
	}
	if len(pending.dispatch) == 0 {
		if err := l.finishRound(pending); err != nil {
			l.fail()
			return RoundStep{}, err
		}
		l.phase = loopPhaseReady
		return RoundStep{Events: events}, nil
	}
	l.pending = pending
	l.phase = loopPhaseAwaitingResults
	dispatch := make([]ProviderToolCall, 0, len(pending.dispatch))
	for _, item := range pending.dispatch {
		dispatch = append(dispatch, item.dispatch)
	}
	return RoundStep{Dispatch: dispatch, Events: events}, nil
}

func (l *PlanningToolLoop) acceptEmptyRound(
	resp ProviderRoundResponse,
	round int,
	events []PlanningLoopEvent,
) RoundStep {
	if l.cfg.JSONSchema {
		if nextFinal := round + 1; nextFinal < l.finalRound {
			l.finalRound = nextFinal
		}
		l.phase = loopPhaseReady
		return RoundStep{Events: events}
	}
	l.phase = loopPhaseDone
	return RoundStep{
		Done: true, Final: resp, StopReason: leaf.PlanningToolLoopStopReasonNoToolCalls, Events: events,
	}
}

func finalStopReason(resp ProviderRoundResponse) leaf.PlanningToolLoopStopReason {
	if jsTrim(resp.Content) == "" {
		return leaf.PlanningToolLoopStopReasonEmptyFinal
	}
	return leaf.PlanningToolLoopStopReasonRoundCap
}

// AcceptResults records the broker results of the dispatched calls and advances the loop.
func (l *PlanningToolLoop) AcceptResults(results []ToolCallResult) ([]PlanningLoopEvent, error) {
	if l.phase != loopPhaseAwaitingResults || l.pending == nil {
		return nil, errors.New("planning tool loop has no dispatched calls")
	}
	pending := l.pending
	if len(results) != len(pending.dispatch) {
		l.fail()
		return nil, errors.New("planning tool results do not match the dispatched calls")
	}
	events := make([]PlanningLoopEvent, 0, len(results))
	for index, result := range results {
		entry := pending.dispatch[index]
		if result.ID != entry.original.ID {
			l.fail()
			return nil, errors.New("planning tool results are out of order")
		}
		capped := CapToolResultTokens(toolResultText(result), l.cfg.Policy.ResultTokenCap, l.tokenizer)
		pending.outcomes[entry.callIndex] = roundOutcome{
			toolUseID: entry.original.ID, content: capped, isError: !result.Success,
		}
		pending.completed[entry.callIndex] = true
		event, err := l.dynamicToolCallEvent(pending.round, entry.canonicalName, entry.canonicalInput, capped)
		if err != nil {
			l.fail()
			return nil, err
		}
		events = append(events, event)
	}
	if err := l.finishRound(pending); err != nil {
		l.fail()
		return nil, err
	}
	l.pending = nil
	l.phase = loopPhaseReady
	return events, nil
}

func toolResultText(result ToolCallResult) string {
	data := bytes.TrimSpace(result.Data)
	if len(data) > 0 && string(data) != planningLoopJSONNullText {
		var compact bytes.Buffer
		if err := json.Compact(&compact, data); err == nil {
			return compact.String()
		}
		return string(data)
	}
	if result.Error != nil {
		return encodeJSONString(*result.Error)
	}
	return planningLoopEmptyToolResultObject
}

func (l *PlanningToolLoop) finishRound(pending *pendingRound) error {
	if l.cfg.Replay == ReplayNativeConversation {
		return l.finishNativeRound(pending)
	}
	round, err := buildProviderToolRound(pending, l.cfg.Policy.roundLimits())
	if err != nil {
		return err
	}
	l.recordRound(pending.round, round)
	return nil
}

func (l *PlanningToolLoop) finishNativeRound(pending *pendingRound) error {
	if len(pending.calls) == 0 {
		return errors.New(planningLoopEmptyRoundBuildText)
	}
	for _, call := range pending.calls {
		l.consumedIDs[call.id] = struct{}{}
	}
	lastIndex := len(pending.calls) - 1
	if !pending.completed[lastIndex] {
		return fmt.Errorf("missing outcome for tool call %s", pending.calls[lastIndex].id)
	}
	lastCall := pending.calls[lastIndex]
	outcome := pending.outcomes[lastIndex]
	l.nativeTurns = append(l.nativeTurns, ProviderTurn{
		ToolUseID: lastCall.id, ToolName: lastCall.original.Name,
		ToolInput:         cloneToolParams(lastCall.original.Input),
		ToolResultContent: json.RawMessage(encodeJSONString(outcome.content)),
		ToolResultIsError: outcome.isError,
		ReasoningContent:  cloneStringPointer(pending.reasoningContent),
	})
	return nil
}

func buildProviderToolRound(pending *pendingRound, limits roundLimits) (ProviderToolRound, error) {
	if len(pending.calls) == 0 {
		return ProviderToolRound{}, errors.New(planningLoopEmptyRoundBuildText)
	}
	outcomes := make(map[string]roundOutcome, len(pending.calls))
	for index, outcome := range pending.outcomes {
		if !pending.completed[index] {
			return ProviderToolRound{}, fmt.Errorf("missing outcome for tool call %s",
				pending.calls[index].id)
		}
		if _, duplicate := outcomes[outcome.toolUseID]; duplicate {
			return ProviderToolRound{}, fmt.Errorf("duplicate outcome for tool call %s", outcome.toolUseID)
		}
		outcomes[outcome.toolUseID] = outcome
	}
	requested := make(map[string]struct{}, len(pending.calls))
	for _, call := range pending.calls {
		requested[call.id] = struct{}{}
	}
	for id := range outcomes {
		if _, ok := requested[id]; !ok {
			return ProviderToolRound{}, fmt.Errorf("outcome for an unrequested tool call %s", id)
		}
	}
	entries := make([]ProviderToolResultEntry, 0, len(pending.calls))
	resultBytes := 0
	for _, call := range pending.calls {
		outcome, ok := outcomes[call.id]
		if !ok {
			return ProviderToolRound{}, fmt.Errorf("missing outcome for tool call %s", call.id)
		}
		resultBytes += len(encodeJSONString(outcome.content))
		entries = append(entries, ProviderToolResultEntry{
			ToolUseID: call.id, ToolName: call.original.Name, Index: call.index,
			ToolInput:         cloneToolParams(call.original.Input),
			ToolResultContent: json.RawMessage(encodeJSONString(outcome.content)),
			ToolResultIsError: outcome.isError,
		})
	}
	assistantBytes, err := marshalAssistantReplay(pending.assistant)
	if err != nil {
		return ProviderToolRound{}, err
	}
	if len(assistantBytes)+resultBytes > limits.maxReplayBytes {
		return ProviderToolRound{}, errors.New(planningLoopResultCeilingText)
	}
	return ProviderToolRound{Calls: entries, Assistant: pending.assistant}, nil
}

func (l *PlanningToolLoop) recordRound(round int, built ProviderToolRound) {
	for _, call := range built.Calls {
		l.consumedIDs[call.ToolUseID] = struct{}{}
	}
	if l.priorRound != nil {
		l.transcript += buildRoundTranscript(*l.priorRound, l.priorRoundNumber)
	}
	cloned := cloneProviderToolRound(built)
	l.priorRound = &cloned
	l.priorRoundNumber = round
}

func (l *PlanningToolLoop) fail() {
	l.pending = nil
	l.phase = loopPhaseFailed
}

// Progress returns the accumulated round, call and token counts.
//
//nolint:revive // The interface keeps the four-counter Progress signature.
func (l *PlanningToolLoop) Progress() (rounds, toolCalls, promptTokens, completionTokens int) {
	return l.rounds, l.toolCallCount, l.promptTokens, l.completionTokens
}
