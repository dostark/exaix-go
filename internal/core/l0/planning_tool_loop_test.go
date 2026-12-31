package l0

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const planningLoopFixturePath = "testdata/reference/planning_loop.json"

type loopFixtureBaseOptions struct {
	TraceID    string          `json:"traceId"`
	JSONSchema json.RawMessage `json:"jsonSchema"`
}

type loopFixtureCallSite struct {
	ScenarioID string `json:"scenarioId"`
	StepID     string `json:"stepId"`
	CallIndex  int    `json:"callIndex"`
}

type loopFixtureToolChoice struct {
	Type                   string `json:"type"`
	DisableParallelToolUse bool   `json:"disable_parallel_tool_use"`
}

type loopFixtureUsage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	TotalTokens      int `json:"totalTokens"`
}

type loopFixtureToolCall struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Input            json.RawMessage `json:"input"`
	ReasoningContent *string         `json:"reasoningContent"`
}

type loopFixtureReply struct {
	Content    string                `json:"content"`
	Model      string                `json:"model"`
	Provider   string                `json:"provider"`
	StopReason string                `json:"stop_reason"`
	Usage      loopFixtureUsage      `json:"usage"`
	ToolCalls  []loopFixtureToolCall `json:"toolCalls"`
}

type loopFixturePriorCall struct {
	ToolUseID         string          `json:"toolUseId"`
	Index             int             `json:"index"`
	ToolName          string          `json:"toolName"`
	ToolInput         json.RawMessage `json:"toolInput"`
	ToolResultContent json.RawMessage `json:"toolResultContent"`
	ToolResultIsError bool            `json:"toolResultIsError"`
}

type loopFixtureAssistant struct {
	Provider         string            `json:"provider"`
	AssistantContent *string           `json:"assistantContent"`
	ReasoningContent *string           `json:"reasoningContent"`
	ReasoningDetails []json.RawMessage `json:"reasoningDetails"`
	ToolCalls        json.RawMessage   `json:"toolCalls"`
}

type loopFixturePriorRound struct {
	Calls     []loopFixturePriorCall `json:"calls"`
	Assistant loopFixtureAssistant   `json:"assistant"`
}

type loopFixtureOptions struct {
	TraceID            string                  `json:"traceId"`
	CallSite           loopFixtureCallSite     `json:"callSite"`
	Tools              []recordedNativeToolDef `json:"tools"`
	ToolChoice         loopFixtureToolChoice   `json:"toolChoice"`
	JSONSchema         json.RawMessage         `json:"jsonSchema"`
	PriorRound         *loopFixturePriorRound  `json:"priorRound"`
	NativeConversation json.RawMessage         `json:"nativeConversation"`
}

type loopFixtureObservedRound struct {
	Prompt  string             `json:"prompt"`
	Options loopFixtureOptions `json:"options"`
}

type loopFixtureNativeTurn struct {
	ToolUseID         string          `json:"toolUseId"`
	ToolName          string          `json:"toolName"`
	ToolInput         json.RawMessage `json:"toolInput"`
	ToolResultContent json.RawMessage `json:"toolResultContent"`
	ToolResultIsError bool            `json:"toolResultIsError"`
	ReasoningContent  *string         `json:"reasoningContent"`
}

type loopFixtureNativeConversation struct {
	InitialPrompt    string                  `json:"initialPrompt"`
	Turns            []loopFixtureNativeTurn `json:"turns"`
	Rounds           json.RawMessage         `json:"rounds"`
	RoundInstruction string                  `json:"roundInstruction"`
}

type loopFixtureResult struct {
	Final            loopFixtureReply `json:"final"`
	Rounds           int              `json:"rounds"`
	ToolCalls        int              `json:"toolCalls"`
	StopReason       string           `json:"stopReason"`
	PromptTokens     int              `json:"promptTokens"`
	CompletionTokens int              `json:"completionTokens"`
}

type loopFixtureJournalRow struct {
	Level   string          `json:"level"`
	Action  string          `json:"action"`
	Target  string          `json:"target"`
	Payload json.RawMessage `json:"payload"`
	TraceID string          `json:"traceId"`
}

type loopFixtureScenario struct {
	ID                   string                     `json:"id"`
	ProviderID           string                     `json:"provider_id"`
	MaxRounds            int                        `json:"max_rounds"`
	MaxToolCallsPerRound int                        `json:"max_tool_calls_per_round"`
	BaseOptions          loopFixtureBaseOptions     `json:"base_options"`
	ScriptedReplies      []loopFixtureReply         `json:"scripted_replies"`
	ObservedRounds       []loopFixtureObservedRound `json:"observed_rounds"`
	Result               loopFixtureResult          `json:"result"`
	JournalRows          []loopFixtureJournalRow    `json:"journal_rows"`
}

type planningLoopFixture struct {
	SchemaVersion int                   `json:"schema_version"`
	Suite         string                `json:"suite"`
	Reference     string                `json:"reference"`
	Lockfile      string                `json:"lockfile"`
	Scenarios     []loopFixtureScenario `json:"scenarios"`
}

func loadPlanningLoopReferenceFixture(t *testing.T) planningLoopFixture {
	t.Helper()
	raw, err := fs.ReadFile(referenceTree, planningLoopFixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", planningLoopFixturePath, err)
	}
	var fixture planningLoopFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode %s: %v", planningLoopFixturePath, err)
	}
	if fixture.SchemaVersion != 1 || len(fixture.Scenarios) == 0 {
		t.Fatalf("unexpected fixture provenance: version=%d ref=%q scenarios=%d",
			fixture.SchemaVersion, fixture.Reference, len(fixture.Scenarios))
	}
	for index := range fixture.Scenarios {
		scenario := &fixture.Scenarios[index]
		encoded, err := json.Marshal(scenario.ObservedRounds)
		if err != nil {
			t.Fatal(err)
		}
		corrected := correctedRaw(t, "planning_loop.json", "scenarios", index, "observed_rounds", encoded)
		if err = json.Unmarshal(corrected, &scenario.ObservedRounds); err != nil {
			t.Fatalf("scenario %d observed_rounds correction: %v", index, err)
		}
	}
	return fixture
}

func assertJSONBytesEqual(t *testing.T, label string, got, want []byte) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("%s: invalid got JSON %q: %v", label, got, err)
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatalf("%s: invalid want JSON %q: %v", label, want, err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("%s mismatch:\n got: %s\nwant: %s", label, got, want)
	}
}

func pointerStringsEqual(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func toolParamsFromFixture(t *testing.T, raw json.RawMessage) ToolParams {
	t.Helper()
	var params ToolParams
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatalf("decode tool parameters %s: %v", raw, err)
	}
	return params
}

func providerResponseFromFixture(t *testing.T, reply loopFixtureReply) ProviderRoundResponse {
	t.Helper()
	resp := ProviderRoundResponse{
		Model: reply.Model, Content: reply.Content, StopReason: reply.StopReason,
		PromptTokens: reply.Usage.PromptTokens, CompletionTokens: reply.Usage.CompletionTokens,
	}
	for _, call := range reply.ToolCalls {
		resp.ToolCalls = append(resp.ToolCalls, ProviderToolCall{
			ID: call.ID, Name: call.Name, Input: toolParamsFromFixture(t, call.Input),
		})
		if resp.ReasoningContent == nil && call.ReasoningContent != nil {
			reasoning := *call.ReasoningContent
			resp.ReasoningContent = &reasoning
		}
	}
	return resp
}

func readFileCall(t *testing.T, id string) ProviderToolCall {
	t.Helper()
	return ProviderToolCall{
		ID: id, Name: string(leaf.ToolReadFile),
		Input: ToolParams{{Key: "path", Value: json.RawMessage(`"src/alpha.ts"`)}},
	}
}

func referencePolicy(executionCap int) ToolsRoundPolicy {
	return ToolsRoundPolicy{
		Mode:             leaf.ToolsRoundModeAuto,
		ExecutionCap:     executionCap,
		Concurrency:      1,
		MaxResponseCalls: leaf.DefaultToolsMaxResponseCalls,
		MaxArgumentBytes: leaf.DefaultToolsMaxCallArgumentBytes,
		MaxReplayBytes:   leaf.DefaultToolsMaxRoundReplayBytes,
		ResultTokenCap:   leaf.DefaultPlanningMaxToolResultTokens,
	}
}

func referenceLoopConfigReplay(executionCap, maxRounds int, jsonSchema bool, replay ReplayMode) PlanningLoopConfig {
	ported := []string{
		string(leaf.ToolReadFile),
		string(leaf.ToolListDirectory),
		string(leaf.ToolSearchFiles),
		string(leaf.ToolGrepSearch),
	}
	access := append(append([]string{}, ported...), string(leaf.ToolGitInfo), string(leaf.ToolSearchMemory))
	offer := ResolvePlanningToolOffer(access, nil, ported)
	return PlanningLoopConfig{
		BasePrompt:  "Plan a change to src/alpha.ts.",
		Offered:     offer.Offered,
		MaxRounds:   maxRounds,
		Policy:      referencePolicy(executionCap),
		PortalAlias: "docs",
		Replay:      replay,
		JSONSchema:  jsonSchema,
	}
}

func newReferenceTestLoop(t *testing.T, maxRounds int, jsonSchema bool) *PlanningToolLoop {
	t.Helper()
	return newReferenceTestLoopReplay(t, 3, maxRounds, jsonSchema, ReplayGroupedRound)
}

func newReferenceTestLoopReplay(
	t *testing.T, executionCap, maxRounds int, jsonSchema bool, replay ReplayMode,
) *PlanningToolLoop {
	t.Helper()
	cfg := referenceLoopConfigReplay(executionCap, maxRounds, jsonSchema, replay)
	loop, err := NewPlanningToolLoop(cfg, fixtureTokenizer{})
	if err != nil {
		t.Fatalf("NewPlanningToolLoop: %v", err)
	}
	return loop
}

func nextRequestOrFatal(t *testing.T, loop *PlanningToolLoop) ProviderRoundRequest {
	t.Helper()
	req, err := loop.NextRequest()
	if err != nil {
		t.Fatalf("NextRequest: %v", err)
	}
	return req
}

func acceptResponseOrFatal(t *testing.T, loop *PlanningToolLoop, resp ProviderRoundResponse) RoundStep {
	t.Helper()
	step, err := loop.AcceptResponse(resp)
	if err != nil {
		t.Fatalf("AcceptResponse: %v", err)
	}
	return step
}

func acceptResultsOrFatal(
	t *testing.T,
	loop *PlanningToolLoop,
	results []ToolCallResult,
) []PlanningLoopEvent {
	t.Helper()
	events, err := loop.AcceptResults(results)
	if err != nil {
		t.Fatalf("AcceptResults: %v", err)
	}
	return events
}

func fixtureDispatchResults(t *testing.T, dispatch []ProviderToolCall) []ToolCallResult {
	t.Helper()
	data := json.RawMessage(`{"content":"export const alpha = 1;\nexport const beta = 2;\n"}`)
	results := make([]ToolCallResult, 0, len(dispatch))
	for _, call := range dispatch {
		if call.Name != string(leaf.ToolReadFile) {
			t.Fatalf("unexpected dispatched tool %q", call.Name)
		}
		path, ok := paramString(call.Input, "path")
		if !ok || path != "src/alpha.ts" {
			t.Fatalf("unexpected dispatched path %q", path)
		}
		results = append(results, ToolCallResult{ID: call.ID, Success: true, Data: data})
	}
	return results
}

func assertObservedToolsMatch(t *testing.T, got []Tool, want []recordedNativeToolDef) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("tool definition count = %d, want %d", len(got), len(want))
	}
	for i := range want {
		description := got[i].Description
		if got[i].NativeDescription != nil {
			description = *got[i].NativeDescription
		}
		if got[i].Name != want[i].Name || description != want[i].Description {
			t.Fatalf("tool[%d] = (%q, %q), want (%q, %q)",
				i, got[i].Name, description, want[i].Name, want[i].Description)
		}
		assertToolSchemaEqual(t, want[i].Name, got[i].Parameters, want[i].InputSchema)
	}
}

func assertPriorRoundMatches(t *testing.T, got *ProviderToolRound, want *loopFixturePriorRound) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Fatalf("priorRound presence = %t, want %t", got != nil, want != nil)
	}
	if got == nil {
		return
	}
	if got.Assistant.Provider != want.Assistant.Provider {
		t.Fatalf("assistant provider = %q, want %q", got.Assistant.Provider, want.Assistant.Provider)
	}
	if !pointerStringsEqual(got.Assistant.AssistantContent, want.Assistant.AssistantContent) {
		t.Fatalf("assistantContent mismatch")
	}
	if !pointerStringsEqual(got.Assistant.ReasoningContent, want.Assistant.ReasoningContent) {
		t.Fatalf("reasoningContent mismatch")
	}
	if len(got.Assistant.ReasoningDetails) != len(want.Assistant.ReasoningDetails) {
		t.Fatalf("reasoningDetails count = %d, want %d",
			len(got.Assistant.ReasoningDetails), len(want.Assistant.ReasoningDetails))
	}
	if len(want.Assistant.ToolCalls) > 0 {
		assertJSONBytesEqual(t, "assistant toolCalls", got.Assistant.RawToolCalls, want.Assistant.ToolCalls)
	}
	if len(got.Calls) != len(want.Calls) {
		t.Fatalf("priorRound call count = %d, want %d", len(got.Calls), len(want.Calls))
	}
	for i := range want.Calls {
		assertPriorCallMatches(t, got.Calls[i], want.Calls[i])
	}
}

func assertPriorCallMatches(t *testing.T, got ProviderToolResultEntry, want loopFixturePriorCall) {
	t.Helper()
	if got.ToolUseID != want.ToolUseID || got.Index != want.Index ||
		got.ToolName != want.ToolName || got.ToolResultIsError != want.ToolResultIsError {
		t.Fatalf("prior call = (%q, %d, %q, %t), want (%q, %d, %q, %t)",
			got.ToolUseID, got.Index, got.ToolName, got.ToolResultIsError,
			want.ToolUseID, want.Index, want.ToolName, want.ToolResultIsError)
	}
	encodedInput, err := json.Marshal(got.ToolInput)
	if err != nil {
		t.Fatal(err)
	}
	assertJSONBytesEqual(t, "prior call input", encodedInput, want.ToolInput)
	assertJSONBytesEqual(t, "prior call result content", got.ToolResultContent, want.ToolResultContent)
}

func assertObservedRoundsMatch(t *testing.T, got []ProviderRoundRequest, want []loopFixtureObservedRound) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("round count = %d, want %d", len(got), len(want))
	}
	for i := range want {
		assertObservedRoundMatches(t, i, got[i], want[i])
	}
}

func assertObservedRoundMatches(t *testing.T, index int, req ProviderRoundRequest, expected loopFixtureObservedRound) {
	t.Helper()
	if req.Prompt != expected.Prompt {
		t.Fatalf("round %d prompt\n got: %q\nwant: %q", index, req.Prompt, expected.Prompt)
	}
	if req.CallIndex != expected.Options.CallSite.CallIndex {
		t.Fatalf("round %d call index = %d, want %d", index, req.CallIndex, expected.Options.CallSite.CallIndex)
	}
	assertObservedToolsMatch(t, req.Tools, expected.Options.Tools)
	if req.ToolChoice != expected.Options.ToolChoice.Type {
		t.Fatalf("round %d tool choice = %q, want %q", index, req.ToolChoice, expected.Options.ToolChoice.Type)
	}
	if req.DisableParallel != expected.Options.ToolChoice.DisableParallelToolUse {
		t.Fatalf("round %d disable parallel = %t, want %t",
			index, req.DisableParallel, expected.Options.ToolChoice.DisableParallelToolUse)
	}
	if len(expected.Options.NativeConversation) > 0 {
		if req.NativeConversation == nil {
			t.Fatalf("round %d native mode carried no native conversation", index)
		}
		assertNativeConversationMatches(t, index, req.NativeConversation, expected.Options.NativeConversation)
		if req.PriorRound != nil {
			t.Fatalf("round %d native mode carried a prior round", index)
		}
		return
	}
	if req.NativeConversation != nil {
		t.Fatalf("round %d grouped mode carried a native conversation", index)
	}
	assertPriorRoundMatches(t, req.PriorRound, expected.Options.PriorRound)
}

func assertNativeConversationMatches(
	t *testing.T, index int, got *NativeConversation, raw json.RawMessage,
) {
	t.Helper()
	var want loopFixtureNativeConversation
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("decode native conversation: %v", err)
	}
	if got.InitialPrompt != want.InitialPrompt {
		t.Fatalf("round %d initial prompt = %q, want %q", index, got.InitialPrompt, want.InitialPrompt)
	}
	if len(want.Rounds) > 0 && string(want.Rounds) != "null" {
		t.Fatalf("round %d expected rounds in native conversation, not ported", index)
	}
	if len(got.Rounds) != 0 {
		t.Fatalf("round %d carried %d rounds", index, len(got.Rounds))
	}
	if len(got.Turns) != len(want.Turns) {
		t.Fatalf("round %d native turns = %d, want %d", index, len(got.Turns), len(want.Turns))
	}
	for turnIndex, wantTurn := range want.Turns {
		gotTurn := got.Turns[turnIndex]
		if gotTurn.ToolUseID != wantTurn.ToolUseID || gotTurn.ToolName != wantTurn.ToolName ||
			gotTurn.ToolResultIsError != wantTurn.ToolResultIsError ||
			!pointerStringsEqual(gotTurn.ReasoningContent, wantTurn.ReasoningContent) {
			t.Fatalf("round %d turn %d = %+v, want %+v", index, turnIndex, gotTurn, wantTurn)
		}
		if gotTurn.AssistantContent != nil {
			t.Fatalf("round %d turn %d carried assistant content", index, turnIndex)
		}
		encodedInput, err := json.Marshal(gotTurn.ToolInput)
		if err != nil {
			t.Fatal(err)
		}
		assertJSONBytesEqual(t, "native turn input", encodedInput, wantTurn.ToolInput)
		assertJSONBytesEqual(t, "native turn result", gotTurn.ToolResultContent, wantTurn.ToolResultContent)
	}
	if got.RoundInstruction != want.RoundInstruction {
		t.Fatalf("round %d round instruction = %q, want %q", index, got.RoundInstruction, want.RoundInstruction)
	}
}

func assertJournalRowsMatch(
	t *testing.T,
	events []PlanningLoopEvent,
	progress [4]int,
	stopReason leaf.PlanningToolLoopStopReason,
	rows []loopFixtureJournalRow,
) {
	t.Helper()
	completedPayload, err := json.Marshal(struct {
		Rounds           int    `json:"rounds"`
		ToolCalls        int    `json:"toolCalls"`
		StopReason       string `json:"stopReason"`
		PromptTokens     int    `json:"promptTokens"`
		CompletionTokens int    `json:"completionTokens"`
	}{progress[0], progress[1], string(stopReason), progress[2], progress[3]})
	if err != nil {
		t.Fatal(err)
	}
	completed := loopFixtureJournalRow{
		Action: "planning.tools.completed", Target: "planning", Payload: completedPayload,
	}
	actual := make([]loopFixtureJournalRow, 0, len(events)+1)
	for _, event := range events {
		actual = append(actual, loopFixtureJournalRow{
			Action: event.Type, Target: event.Target, Payload: event.Payload,
		})
	}
	actual = append(actual, completed)
	if len(actual) != len(rows) {
		t.Fatalf("journal row count = %d, want %d", len(actual), len(rows))
	}
	for i := range rows {
		want := rows[i]
		got := actual[i]
		if got.Action != want.Action || got.Target != want.Target {
			t.Fatalf("journal row %d = (%q, %q), want (%q, %q)",
				i, got.Action, got.Target, want.Action, want.Target)
		}
		assertJSONBytesEqual(t, "journal payload "+want.Action, got.Payload, want.Payload)
	}
}

type scriptedOutcome struct {
	observed   []ProviderRoundRequest
	events     []PlanningLoopEvent
	final      RoundStep
	dispatches int
}

func driveScriptedLoop(
	t *testing.T,
	loop *PlanningToolLoop,
	replies []loopFixtureReply,
) scriptedOutcome {
	t.Helper()
	outcome := scriptedOutcome{}
	replyIndex := 0
	for {
		if len(outcome.observed) > len(replies)+1 {
			t.Fatal("loop did not finish in bounded requests")
		}
		outcome.observed = append(outcome.observed, nextRequestOrFatal(t, loop))
		if replyIndex >= len(replies) {
			t.Fatalf("missing scripted reply %d", replyIndex)
		}
		step := acceptResponseOrFatal(t, loop, providerResponseFromFixture(t, replies[replyIndex]))
		replyIndex++
		outcome.events = append(outcome.events, step.Events...)
		if len(step.Dispatch) > 0 {
			outcome.dispatches += len(step.Dispatch)
			results := fixtureDispatchResults(t, step.Dispatch)
			outcome.events = append(outcome.events, acceptResultsOrFatal(t, loop, results)...)
		}
		if step.Done {
			outcome.final = step
			break
		}
	}
	if replyIndex != len(replies) {
		t.Fatalf("used %d replies, want %d", replyIndex, len(replies))
	}
	return outcome
}

func expectedDispatchCount(id string) int {
	switch id {
	case "mock_two_rounds_success":
		return 1
	case "mock_duplicate_calls_in_one_round":
		return 2
	case "mock_empty_final_and_refusal":
		return 1
	case "openai_chat_native_conversation_two_rounds":
		return 1
	default:
		return 0
	}
}

func progressArray(loop *PlanningToolLoop) [4]int {
	rounds, toolCalls, promptTokens, completionTokens := loop.Progress()
	return [4]int{rounds, toolCalls, promptTokens, completionTokens}
}

func assertFixtureResult(
	t *testing.T,
	progress [4]int,
	stopReason leaf.PlanningToolLoopStopReason,
	final ProviderRoundResponse,
	result loopFixtureResult,
) {
	t.Helper()
	wantProgress := [4]int{result.Rounds, result.ToolCalls, result.PromptTokens, result.CompletionTokens}
	if progress != wantProgress {
		t.Fatalf("progress = %v, want %v", progress, wantProgress)
	}
	if string(stopReason) != result.StopReason {
		t.Fatalf("stop reason = %q, want %q", stopReason, result.StopReason)
	}
	if final.Content != result.Final.Content || final.Model != result.Final.Model ||
		final.StopReason != result.Final.StopReason ||
		final.PromptTokens != result.Final.Usage.PromptTokens ||
		final.CompletionTokens != result.Final.Usage.CompletionTokens {
		t.Fatal("final response does not match the recorded result")
	}
}

func runFixtureScenario(t *testing.T, scenario loopFixtureScenario) {
	t.Helper()
	replay := ReplayGroupedRound
	if scenario.ProviderID == string(leaf.ProviderOpenAIChat) {
		replay = ReplayNativeConversation
	}
	runFixtureScenarioWithReplay(t, scenario, replay)
}

func runFixtureScenarioWithReplay(t *testing.T, scenario loopFixtureScenario, replay ReplayMode) {
	t.Helper()
	jsonSchema := len(scenario.BaseOptions.JSONSchema) > 0
	loop := newReferenceTestLoopReplay(t, scenario.MaxToolCallsPerRound, scenario.MaxRounds, jsonSchema, replay)
	outcome := driveScriptedLoop(t, loop, scenario.ScriptedReplies)
	if want := expectedDispatchCount(scenario.ID); outcome.dispatches != want {
		t.Fatalf("dispatched %d calls, want %d", outcome.dispatches, want)
	}
	progress := progressArray(loop)
	assertFixtureResult(t, progress, outcome.final.StopReason, outcome.final.Final, scenario.Result)
	assertObservedRoundsMatch(t, outcome.observed, scenario.ObservedRounds)
	assertJournalRowsMatch(t, outcome.events, progress, outcome.final.StopReason, scenario.JournalRows)
}

func TestGroupedRoundLoopMatchesReference(t *testing.T) {
	fixture := loadPlanningLoopReferenceFixture(t)
	mockScenarios, nativeScenarios := 0, 0
	for _, scenario := range fixture.Scenarios {
		if scenario.ProviderID != string(leaf.ProviderMock) {
			nativeScenarios++
			continue
		}
		mockScenarios++
		t.Run(scenario.ID, func(t *testing.T) {
			runFixtureScenario(t, scenario)
		})
	}
	if mockScenarios == 0 || nativeScenarios == 0 {
		t.Fatalf("fixture scenario split: mock=%d native=%d", mockScenarios, nativeScenarios)
	}
}

//nolint:gocyclo // The native loop test checks the recorded scenario and final/continue round shapes.
func TestNativeConversationLoopMatchesReference(t *testing.T) {
	fixture := loadPlanningLoopReferenceFixture(t)
	ran := 0
	for _, scenario := range fixture.Scenarios {
		if scenario.ProviderID != string(leaf.ProviderOpenAIChat) {
			continue
		}
		ran++
		t.Run(scenario.ID, func(t *testing.T) {
			runFixtureScenarioWithReplay(t, scenario, ReplayNativeConversation)
		})
	}
	if ran == 0 {
		t.Fatal("no native-conversation scenario recorded")
	}
	t.Run("final round drops tools and uses the final instruction", func(t *testing.T) {
		loop := newReferenceTestLoopReplay(t, 3, 2, true, ReplayNativeConversation)
		first := nextRequestOrFatal(t, loop)
		if first.NativeConversation == nil || len(first.NativeConversation.Turns) != 0 ||
			first.NativeConversation.RoundInstruction != leaf.PlanningToolsExploreRoundInstruction ||
			len(first.Tools) != 4 || first.ToolChoice != "auto" {
			t.Fatalf("round 1 request = %+v", first)
		}
		step := acceptResponseOrFatal(t, loop, ProviderRoundResponse{
			Model: "deepseek-chat", ToolCalls: []ProviderToolCall{readFileCall(t, "native-1")},
		})
		if len(step.Dispatch) != 1 {
			t.Fatalf("round 1 dispatch = %d", len(step.Dispatch))
		}
		acceptResultsOrFatal(t, loop, fixtureDispatchResults(t, step.Dispatch))
		second := nextRequestOrFatal(t, loop)
		if second.Prompt != first.Prompt ||
			second.NativeConversation == nil ||
			second.NativeConversation.InitialPrompt != first.Prompt ||
			second.NativeConversation.RoundInstruction != leaf.PlanningToolsFinalRoundInstruction ||
			len(second.NativeConversation.Turns) != 1 ||
			len(second.Tools) != 0 || second.ToolChoice != "none" || second.DisableParallel {
			t.Fatalf("final request = %+v", second)
		}
	})
	t.Run("continue instruction after prior turns", func(t *testing.T) {
		loop := newReferenceTestLoopReplay(t, 3, 3, true, ReplayNativeConversation)
		first := nextRequestOrFatal(t, loop)
		step := acceptResponseOrFatal(t, loop, ProviderRoundResponse{
			Model: "deepseek-chat", ToolCalls: []ProviderToolCall{readFileCall(t, "native-1")},
		})
		acceptResultsOrFatal(t, loop, fixtureDispatchResults(t, step.Dispatch))
		second := nextRequestOrFatal(t, loop)
		if second.NativeConversation == nil ||
			second.NativeConversation.RoundInstruction != leaf.PlanningToolsContinueRoundInstruction ||
			second.Prompt != first.Prompt || len(second.Tools) != 4 {
			t.Fatalf("continue request = %+v", second)
		}
	})
}

func TestLoopNeverDispatchesOnFinalRound(t *testing.T) {
	loop := newReferenceTestLoop(t, 2, false)
	_ = nextRequestOrFatal(t, loop)
	first := ProviderRoundResponse{
		Model: "gpt-5.2-pro", PromptTokens: 10, CompletionTokens: 5,
		ToolCalls: []ProviderToolCall{readFileCall(t, "first")},
	}
	firstStep := acceptResponseOrFatal(t, loop, first)
	if len(firstStep.Dispatch) != 1 || firstStep.Done {
		t.Fatalf("round 1 step = done:%t dispatch:%d", firstStep.Done, len(firstStep.Dispatch))
	}
	acceptResultsOrFatal(t, loop, fixtureDispatchResults(t, firstStep.Dispatch))
	req := nextRequestOrFatal(t, loop)
	if req.ToolChoice != "none" || len(req.Tools) == 0 {
		t.Fatalf("final request tool choice = %q, tools = %d", req.ToolChoice, len(req.Tools))
	}
	final := ProviderRoundResponse{
		Model: "gpt-5.2-pro", Content: `{"description":"Plan ready"}`,
		PromptTokens: 20, CompletionTokens: 7,
		ToolCalls: []ProviderToolCall{readFileCall(t, "late")},
	}
	finalStep := acceptResponseOrFatal(t, loop, final)
	if !finalStep.Done || finalStep.StopReason != leaf.PlanningToolLoopStopReasonRoundCap {
		t.Fatalf("final step done=%t stop=%q", finalStep.Done, finalStep.StopReason)
	}
	if len(finalStep.Dispatch) != 0 || len(finalStep.Events) != 0 {
		t.Fatalf("final round dispatched %d calls with %d events",
			len(finalStep.Dispatch), len(finalStep.Events))
	}
	assertProgress(t, loop, 2, 1, 30, 12)
}

func assertProgress(t *testing.T, loop *PlanningToolLoop, rounds, toolCalls, promptTokens, completionTokens int) {
	t.Helper()
	got := progressArray(loop)
	want := [4]int{rounds, toolCalls, promptTokens, completionTokens}
	if got != want {
		t.Fatalf("progress = %v, want %v", got, want)
	}
}

func TestLoopRefusesReusedCallIDs(t *testing.T) {
	t.Run("id reused by an earlier round", checkReusedAcrossRounds)
	t.Run("duplicate id in one round", checkDuplicateIDWithinRound)
}

func checkReusedAcrossRounds(t *testing.T) {
	t.Helper()
	loop := newReferenceTestLoop(t, 3, false)
	_ = nextRequestOrFatal(t, loop)
	step := acceptResponseOrFatal(t, loop, ProviderRoundResponse{
		Model: "gpt-5.2-pro", ToolCalls: []ProviderToolCall{readFileCall(t, "dup")},
	})
	acceptResultsOrFatal(t, loop, fixtureDispatchResults(t, step.Dispatch))
	_ = nextRequestOrFatal(t, loop)
	_, acceptErr := loop.AcceptResponse(ProviderRoundResponse{
		Model: "gpt-5.2-pro", ToolCalls: []ProviderToolCall{readFileCall(t, "dup")},
	})
	if acceptErr == nil || !strings.Contains(acceptErr.Error(), "earlier round") {
		t.Fatalf("reused id error = %v", acceptErr)
	}
	if _, nextErr := loop.NextRequest(); nextErr == nil {
		t.Fatal("NextRequest succeeded after a refused round")
	}
}

func checkDuplicateIDWithinRound(t *testing.T) {
	t.Helper()
	loop := newReferenceTestLoop(t, 3, false)
	_ = nextRequestOrFatal(t, loop)
	_, acceptErr := loop.AcceptResponse(ProviderRoundResponse{
		Model: "gpt-5.2-pro",
		ToolCalls: []ProviderToolCall{
			readFileCall(t, "dup"), readFileCall(t, "dup"),
		},
	})
	if acceptErr == nil || !strings.Contains(acceptErr.Error(), "duplicated in the round") {
		t.Fatalf("duplicate id error = %v", acceptErr)
	}
}

func TestLoopForcesFinalRoundUnderJSONSchema(t *testing.T) {
	t.Run("json schema forces one final round", checkJSONSchemaForcesFinalRound)
	t.Run("without schema an empty tool round ends the loop", checkEmptyToolRoundEndsWithoutSchema)
}

func checkJSONSchemaForcesFinalRound(t *testing.T) {
	t.Helper()
	loop := newReferenceTestLoop(t, 3, true)
	firstReq := nextRequestOrFatal(t, loop)
	if !strings.Contains(firstReq.Prompt, leaf.PlanningToolsExploreRoundInstruction) {
		t.Fatalf("first prompt lacks the explore instruction: %q", firstReq.Prompt)
	}
	step := acceptResponseOrFatal(t, loop, ProviderRoundResponse{
		Model: "gpt-5.2-pro", Content: "Draft without tool calls",
		PromptTokens: 30, CompletionTokens: 10,
	})
	if step.Done || len(step.Dispatch) != 0 {
		t.Fatalf("draft step = done:%t dispatch:%d", step.Done, len(step.Dispatch))
	}
	secondReq := nextRequestOrFatal(t, loop)
	if secondReq.ToolChoice != "none" ||
		!strings.Contains(secondReq.Prompt, leaf.PlanningToolsFinalRoundInstruction) {
		t.Fatalf("second request tool choice = %q prompt = %q", secondReq.ToolChoice, secondReq.Prompt)
	}
	if secondReq.PriorRound != nil || secondReq.CallIndex != 1 {
		t.Fatalf("second request priorRound = %v callIndex = %d", secondReq.PriorRound, secondReq.CallIndex)
	}
	finalStep := acceptResponseOrFatal(t, loop, ProviderRoundResponse{
		Model: "gpt-5.2-pro", Content: `{"description":"Plan ready"}`,
		PromptTokens: 50, CompletionTokens: 22,
	})
	if !finalStep.Done || finalStep.StopReason != leaf.PlanningToolLoopStopReasonRoundCap {
		t.Fatalf("final step done=%t stop=%q", finalStep.Done, finalStep.StopReason)
	}
	assertProgress(t, loop, 2, 0, 80, 32)
}

func checkEmptyToolRoundEndsWithoutSchema(t *testing.T) {
	t.Helper()
	loop := newReferenceTestLoop(t, 3, false)
	_ = nextRequestOrFatal(t, loop)
	step := acceptResponseOrFatal(t, loop, ProviderRoundResponse{Model: "gpt-5.2-pro", Content: "Draft"})
	if !step.Done || step.StopReason != leaf.PlanningToolLoopStopReasonNoToolCalls {
		t.Fatalf("plain step done=%t stop=%q", step.Done, step.StopReason)
	}
}

func TestLoopRefusesInvalidArguments(t *testing.T) {
	loop := newReferenceTestLoop(t, 3, false)
	_ = nextRequestOrFatal(t, loop)
	valid := readFileCall(t, "valid")
	valid.RawArguments = `{"path":"src/alpha.ts"}`
	step := acceptResponseOrFatal(t, loop, ProviderRoundResponse{
		Model: "gpt-5.2-pro",
		ToolCalls: []ProviderToolCall{
			{ID: "invalid", Name: string(leaf.ToolReadFile), RawArguments: "not-json"},
			valid,
		},
	})
	if len(step.Dispatch) != 1 || step.Dispatch[0].ID != "valid" {
		t.Fatalf("dispatch = %+v, want the valid raw-arguments call only", step.Dispatch)
	}
	if len(step.Events) != 1 || step.Events[0].Type != eventDynamicToolCall {
		t.Fatalf("events = %d, want one invalid-arguments row", len(step.Events))
	}
	events := acceptResultsOrFatal(t, loop, fixtureDispatchResults(t, step.Dispatch))
	if len(events) != 1 {
		t.Fatalf("dispatched call events = %d, want 1", len(events))
	}
	next := nextRequestOrFatal(t, loop)
	if next.PriorRound == nil || len(next.PriorRound.Calls) != 2 {
		t.Fatalf("priorRound = %+v, want two call results", next.PriorRound)
	}
	if !next.PriorRound.Calls[0].ToolResultIsError || next.PriorRound.Calls[1].ToolResultIsError {
		t.Fatal("invalid arguments call was not marked as an error result")
	}
}

func TestLoopExecutesDuplicateCallsSeparately(t *testing.T) {
	loop := newReferenceTestLoop(t, 3, false)
	_ = nextRequestOrFatal(t, loop)
	step := acceptResponseOrFatal(t, loop, ProviderRoundResponse{
		Model: "gpt-5.2-pro", PromptTokens: 40, CompletionTokens: 16,
		ToolCalls: []ProviderToolCall{
			readFileCall(t, "dup_1"), readFileCall(t, "dup_2"),
		},
	})
	if len(step.Dispatch) != 2 {
		t.Fatalf("dispatched %d duplicate calls, want 2", len(step.Dispatch))
	}
	if step.Dispatch[0].ID != "dup_1" || step.Dispatch[1].ID != "dup_2" {
		t.Fatalf("dispatch order = %q, %q", step.Dispatch[0].ID, step.Dispatch[1].ID)
	}
	events := acceptResultsOrFatal(t, loop, fixtureDispatchResults(t, step.Dispatch))
	if len(events) != 2 {
		t.Fatalf("duplicate calls produced %d events, want 2", len(events))
	}
	assertProgress(t, loop, 1, 2, 40, 16)
	next := nextRequestOrFatal(t, loop)
	if next.PriorRound == nil || len(next.PriorRound.Calls) != 2 {
		t.Fatalf("priorRound calls = %v", next.PriorRound)
	}
	if next.PriorRound.Calls[0].ToolUseID != "dup_1" ||
		next.PriorRound.Calls[1].ToolUseID != "dup_2" {
		t.Fatal("duplicate calls collapsed into one result")
	}
}
