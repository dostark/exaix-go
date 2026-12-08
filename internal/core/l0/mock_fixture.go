package l0

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

// Fixture refusal reasons.
const (
	MockReasonFixtureInvalid    MockReason = "mock_fixture_invalid"
	MockReasonExpectationFailed MockReason = "mock_expectation_failed"
	MockReasonContractFailed    MockReason = "mock_contract_failed"
)

const (
	mockHashSeed       = 5381
	mockHashMultiplier = 33
	mockHashShift      = 5
	callSiteKeyJoin    = "::"

	fieldPromptHash      = "promptHash"
	fieldPromptPreview   = "promptPreview"
	fieldResponse        = "response"
	fieldModel           = "model"
	fieldTokens          = "tokens"
	fieldCostUSD         = "cost_usd"
	fieldRecordedAt      = "recordedAt"
	fieldCallSite        = "callSite"
	fieldToolCalls       = "toolCalls"
	fieldError           = "error"
	fieldCapture         = "capture"
	fieldExpectedInput   = "expectedInput"
	fieldTokensInput     = "input"
	fieldTokensOutput    = "output"
	fieldScenarioID      = "scenarioId"
	fieldStepID          = "stepId"
	fieldFlowStepID      = "flowStepId"
	fieldCallIndex       = "callIndex"
	fieldToolCallID      = "id"
	fieldToolCallName    = "name"
	fieldToolCallInput   = "input"
	fieldPromptIncludes  = "promptIncludes"
	fieldPromptExcludes  = "promptExcludes"
	fieldPriorIncludes   = "priorTurnResultIncludes"
	fieldPriorExcludes   = "priorTurnResultExcludes"
	fieldRoundCalls      = "priorRoundCalls"
	fieldArtifactIDs     = "priorRoundArtifactIds"
	fieldParallelOff     = "expectedParallelDisabled"
	fieldRoundToolUseID  = "toolUseId"
	fieldRoundIndex      = "index"
	fieldRoundToolName   = "toolName"
	fieldRoundInput      = "input"
	fieldRoundResultHint = "resultIncludes"

	reasonNotObject     = "not a JSON object"
	reasonMissingString = "missing string field "
	//nolint:gosec // Refusal text, not a credential.
	reasonTokens   = "missing or malformed tokens: { input: number, output: number }"
	reasonCallSite = "callSite is present but malformed — expected " +
		"{ scenarioId, stepId, callIndex, flowStepId? }"
	reasonError           = "error must be a non-empty string when present"
	reasonCost            = "cost_usd must be a finite non-negative number"
	reasonToolCallsArray  = "toolCalls is present but not an array"
	reasonToolCallShape   = "toolCalls[%d] is malformed — expected { id: string, name: string, input: object }"
	reasonExpectedObject  = "expectedInput is present but not an object"
	reasonExpectedUnknown = "expectedInput has unknown field %q"
	reasonExpectedBoolean = "expectedInput.%s must be a boolean"
	reasonExpectedStrings = "expectedInput.%s must be an array of strings"
	reasonRoundCallsArray = "expectedInput.priorRoundCalls must be an array of round calls"
	reasonRoundCallShape  = "expectedInput.priorRoundCalls[%d] needs " +
		"toolUseId, index, toolName, input and resultIncludes"
	reasonNoPriorTurn      = "the call has no priorTurn tool result"
	reasonNoRound          = "the call replays no round"
	reasonNoArtifact       = "the call replays no round, so there is no assistant artifact"
	reasonParallelRequired = "the request must disable parallel tool calls"
	expectationPromptLabel = "prompt"
)

// CallSite addresses one recorded call. A fixture may hold any number as its index.
type CallSite struct {
	ScenarioID string
	StepID     string
	FlowStepID schemas.Field[string]
	CallIndex  float64
}

// MockFixtureTokens holds the recorded token counts. They are any JSON number.
type MockFixtureTokens struct {
	Input  float64
	Output float64
}

// MockToolCall is one recorded native tool call. Input is an object or an array.
type MockToolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// MockRoundCall is one expected call of a replayed round.
type MockRoundCall struct {
	ToolUseID      string
	Index          float64
	ToolName       string
	Input          json.RawMessage
	ResultIncludes string
}

// MockInputExpectation holds the checks on the request input. An empty set list still counts as present.
type MockInputExpectation struct {
	PromptIncludes           []string
	PromptExcludes           []string
	PriorTurnResultIncludes  []string
	PriorTurnResultExcludes  []string
	PriorRoundCalls          schemas.Field[[]MockRoundCall]
	PriorRoundArtifactIDs    schemas.Field[[]string]
	ExpectedParallelDisabled schemas.Field[bool]
}

// MockFixture is one recorded response file. Error is empty when the file records no failure.
type MockFixture struct {
	PromptHash    string
	PromptPreview string
	Response      string
	Model         string
	Tokens        MockFixtureTokens
	CostUSD       *float64
	RecordedAt    string
	CallSite      *CallSite
	ToolCalls     []MockToolCall
	Error         string
	Capture       json.RawMessage
	ExpectedInput *MockInputExpectation
}

// HashMockPrompt returns the kept 16-digit prompt hash. It uses wrapping 32-bit arithmetic on the UTF-8 bytes.
func HashMockPrompt(prompt string) string {
	var first, second int32 = 0, mockHashSeed
	for index := range len(prompt) {
		value := int32(prompt[index])
		first = first<<mockHashShift - first + value
		second = int32(int64(second)*mockHashMultiplier) ^ value
	}
	return fmt.Sprintf("%08x%08x", uint32(first), uint32(second))
}

// CallSiteKey returns the kept lookup key. An absent flow step id and an empty one give the same key.
func CallSiteKey(site CallSite) string {
	return strings.Join([]string{
		site.ScenarioID, site.StepID, site.FlowStepID.Value, jsNumberText(site.CallIndex),
	}, callSiteKeyJoin)
}

// DescribeCallSite returns the kept readable form, such as smoke/plan/draft#0.
func DescribeCallSite(site CallSite) string {
	flow := ""
	if site.FlowStepID.Value != "" {
		flow = "/" + site.FlowStepID.Value
	}
	return site.ScenarioID + "/" + site.StepID + flow + "#" + jsNumberText(site.CallIndex)
}

// DecodeMockFixture checks one fixture file against the kept contract. A refusal names the file.
// Unknown top-level members are allowed, as in the kept contract.
func DecodeMockFixture(raw []byte, name string) (MockFixture, error) {
	value, err := parseJSValue(raw)
	if err != nil {
		return MockFixture{}, fixtureRefusal(name, "invalid JSON ("+err.Error()+")")
	}
	if !jsTypeofObject(value) {
		return MockFixture{}, fixtureRefusal(name, reasonNotObject)
	}
	fields := jsFieldsOf(value)
	for _, check := range []func(map[string]json.RawMessage) string{
		requiredFieldError, recordedErrorError, recordedCostError, toolCallsError, expectedInputError,
	} {
		if reason := check(fields); reason != "" {
			return MockFixture{}, fixtureRefusal(name, reason)
		}
	}
	return buildMockFixture(fields), nil
}

func fixtureRefusal(name, reason string) error {
	return &MockRefusalError{
		Reason: MockReasonFixtureInvalid, Message: "Corrupt fixture file \"" + name + "\": " + reason + ".",
	}
}

func requiredFieldError(fields map[string]json.RawMessage) string {
	for _, field := range []string{fieldPromptHash, fieldPromptPreview, fieldResponse, fieldRecordedAt, fieldModel} {
		if _, ok := jsStringOf(fields[field], fields[field] != nil); !ok {
			return reasonMissingString + field
		}
	}
	tokens, present := fields[fieldTokens]
	if !present || !jsTypeofObject(tokens) {
		return reasonTokens
	}
	counts := jsFieldsOf(tokens)
	if _, ok := jsNumberOf(counts[fieldTokensInput], counts[fieldTokensInput] != nil); !ok {
		return reasonTokens
	}
	if _, ok := jsNumberOf(counts[fieldTokensOutput], counts[fieldTokensOutput] != nil); !ok {
		return reasonTokens
	}
	if site, present := fields[fieldCallSite]; present && !validCallSite(site) {
		return reasonCallSite
	}
	return ""
}

func validCallSite(value json.RawMessage) bool {
	if !jsTypeofObject(value) {
		return false
	}
	fields := jsFieldsOf(value)
	if flow, present := fields[fieldFlowStepID]; present {
		if _, ok := jsStringOf(flow, true); !ok {
			return false
		}
	}
	_, scenario := jsStringOf(fields[fieldScenarioID], fields[fieldScenarioID] != nil)
	_, step := jsStringOf(fields[fieldStepID], fields[fieldStepID] != nil)
	_, index := jsNumberOf(fields[fieldCallIndex], fields[fieldCallIndex] != nil)
	return scenario && step && index
}

func recordedErrorError(fields map[string]json.RawMessage) string {
	value, present := fields[fieldError]
	if !present {
		return ""
	}
	if text, ok := jsStringOf(value, true); !ok || text == "" {
		return reasonError
	}
	return ""
}

func recordedCostError(fields map[string]json.RawMessage) string {
	value, present := fields[fieldCostUSD]
	if !present {
		return ""
	}
	if cost, ok := jsNumberOf(value, true); !ok || math.IsInf(cost, 0) || cost < 0 {
		return reasonCost
	}
	return ""
}

func toolCallsError(fields map[string]json.RawMessage) string {
	value, present := fields[fieldToolCalls]
	if !present {
		return ""
	}
	if jsKindOf(value) != jsKindArray {
		return reasonToolCallsArray
	}
	for index, item := range jsItemsOf(value) {
		if !jsTypeofObject(item) {
			return fmt.Sprintf(reasonToolCallShape, index)
		}
		call := jsFieldsOf(item)
		_, id := jsStringOf(call[fieldToolCallID], call[fieldToolCallID] != nil)
		_, name := jsStringOf(call[fieldToolCallName], call[fieldToolCallName] != nil)
		input, hasInput := call[fieldToolCallInput]
		if !id || !name || !hasInput || !jsTypeofObject(input) {
			return fmt.Sprintf(reasonToolCallShape, index)
		}
	}
	return ""
}

func expectationFields() []string {
	return []string{
		fieldPromptIncludes, fieldPromptExcludes, fieldPriorIncludes, fieldPriorExcludes, fieldRoundCalls,
		fieldArtifactIDs, fieldParallelOff,
	}
}

func expectedInputError(fields map[string]json.RawMessage) string {
	value, present := fields[fieldExpectedInput]
	if !present {
		return ""
	}
	if jsKindOf(value) != jsKindObject {
		return reasonExpectedObject
	}
	members := jsFieldsOf(value)
	for _, key := range jsOwnKeys(value) {
		if !slices.Contains(expectationFields(), key) {
			return fmt.Sprintf(reasonExpectedUnknown, key)
		}
		if reason := expectationFieldError(key, members[key]); reason != "" {
			return reason
		}
	}
	return ""
}

func expectationFieldError(key string, value json.RawMessage) string {
	switch key {
	case fieldParallelOff:
		if jsKindOf(value) != jsKindBoolean {
			return fmt.Sprintf(reasonExpectedBoolean, key)
		}
	case fieldRoundCalls:
		return roundCallsError(value)
	default:
		if _, ok := jsStringsOf(value); !ok {
			return fmt.Sprintf(reasonExpectedStrings, key)
		}
	}
	return ""
}

func roundCallsError(value json.RawMessage) string {
	if jsKindOf(value) != jsKindArray {
		return reasonRoundCallsArray
	}
	for index, item := range jsItemsOf(value) {
		if !completeRoundCall(item) {
			return fmt.Sprintf(reasonRoundCallShape, index)
		}
	}
	return ""
}

func completeRoundCall(item json.RawMessage) bool {
	if jsKindOf(item) != jsKindObject {
		return false
	}
	call := jsFieldsOf(item)
	_, toolUseID := jsStringOf(call[fieldRoundToolUseID], call[fieldRoundToolUseID] != nil)
	_, toolName := jsStringOf(call[fieldRoundToolName], call[fieldRoundToolName] != nil)
	_, hint := jsStringOf(call[fieldRoundResultHint], call[fieldRoundResultHint] != nil)
	index, isNumber := jsNumberOf(call[fieldRoundIndex], call[fieldRoundIndex] != nil)
	input, hasInput := call[fieldRoundInput]
	return toolUseID && toolName && hint && isNumber && jsIsInteger(index) && index >= 0 &&
		hasInput && jsKindOf(input) == jsKindObject
}

// buildMockFixture reads the values of a fixture that the checks accepted.
func buildMockFixture(fields map[string]json.RawMessage) MockFixture {
	text := func(member map[string]json.RawMessage, name string) string {
		value, _ := jsStringOf(member[name], member[name] != nil)
		return value
	}
	number := func(member map[string]json.RawMessage, name string) float64 {
		value, _ := jsNumberOf(member[name], member[name] != nil)
		return value
	}
	tokens := jsFieldsOf(fields[fieldTokens])
	fixture := MockFixture{
		PromptHash: text(fields, fieldPromptHash), PromptPreview: text(fields, fieldPromptPreview),
		Response: text(fields, fieldResponse), Model: text(fields, fieldModel),
		RecordedAt: text(fields, fieldRecordedAt),
		Tokens: MockFixtureTokens{
			Input: number(tokens, fieldTokensInput), Output: number(tokens, fieldTokensOutput),
		},
		Error: text(fields, fieldError), Capture: fields[fieldCapture],
	}
	if _, present := fields[fieldCostUSD]; present {
		cost := number(fields, fieldCostUSD)
		fixture.CostUSD = &cost
	}
	if value, present := fields[fieldCallSite]; present {
		site := jsFieldsOf(value)
		fixture.CallSite = &CallSite{
			ScenarioID: text(site, fieldScenarioID), StepID: text(site, fieldStepID),
			CallIndex: number(site, fieldCallIndex),
		}
		if _, present := site[fieldFlowStepID]; present {
			fixture.CallSite.FlowStepID = schemas.Set(text(site, fieldFlowStepID))
		}
	}
	if value, present := fields[fieldToolCalls]; present {
		fixture.ToolCalls = []MockToolCall{}
		for _, item := range jsItemsOf(value) {
			call := jsFieldsOf(item)
			fixture.ToolCalls = append(fixture.ToolCalls, MockToolCall{
				ID: text(call, fieldToolCallID), Name: text(call, fieldToolCallName), Input: call[fieldToolCallInput],
			})
		}
	}
	if value, present := fields[fieldExpectedInput]; present {
		fixture.ExpectedInput = buildExpectation(jsFieldsOf(value))
	}
	return fixture
}

func buildExpectation(members map[string]json.RawMessage) *MockInputExpectation {
	texts := func(name string) []string {
		values, _ := jsStringsOf(members[name])
		return values
	}
	expected := &MockInputExpectation{
		PromptIncludes: texts(fieldPromptIncludes), PromptExcludes: texts(fieldPromptExcludes),
		PriorTurnResultIncludes: texts(fieldPriorIncludes), PriorTurnResultExcludes: texts(fieldPriorExcludes),
	}
	if _, present := members[fieldArtifactIDs]; present {
		expected.PriorRoundArtifactIDs = schemas.Set(texts(fieldArtifactIDs))
	}
	if value, present := members[fieldParallelOff]; present {
		expected.ExpectedParallelDisabled = schemas.Set(string(value) == strconv.FormatBool(true))
	}
	if value, present := members[fieldRoundCalls]; present {
		items := jsItemsOf(value)
		calls := make([]MockRoundCall, 0, len(items))
		for _, item := range items {
			call := jsFieldsOf(item)
			toolUseID, _ := jsStringOf(call[fieldRoundToolUseID], true)
			toolName, _ := jsStringOf(call[fieldRoundToolName], true)
			hint, _ := jsStringOf(call[fieldRoundResultHint], true)
			index, _ := jsNumberOf(call[fieldRoundIndex], true)
			calls = append(calls, MockRoundCall{
				ToolUseID: toolUseID, Index: index, ToolName: toolName, Input: call[fieldRoundInput],
				ResultIncludes: hint,
			})
		}
		expected.PriorRoundCalls = schemas.Set(calls)
	}
	return expected
}

// AssertUniqueCallSites refuses two recordings for one call site, which strict replay cannot tell apart.
func AssertUniqueCallSites(fixtures []MockFixture) error {
	seen := map[string]bool{}
	for _, fixture := range fixtures {
		if fixture.CallSite == nil {
			continue
		}
		key := CallSiteKey(*fixture.CallSite)
		if seen[key] {
			return &MockRefusalError{
				Reason:  MockReasonFixtureInvalid,
				Message: "Duplicate keyed recording for call site " + DescribeCallSite(*fixture.CallSite) + ".",
			}
		}
		seen[key] = true
	}
	return nil
}

// AssertExpectedInput checks the recorded input expectation against the prompt. Where names the lookup in the message.
// A Go completion carries no prior turn, no replayed round and no tool choice.
// So a prior-turn substring, a round or an artifact fails, and parallel calls stay enabled.
func AssertExpectedInput(fixture MockFixture, prompt, where string) error {
	expected := fixture.ExpectedInput
	if expected == nil {
		return nil
	}
	reason := substringMismatch(expectationPromptLabel, prompt, expected.PromptIncludes, expected.PromptExcludes)
	switch {
	case reason != "":
	case len(expected.PriorTurnResultIncludes) > 0:
		reason = reasonNoPriorTurn
	case expected.PriorRoundCalls.IsSet():
		reason = reasonNoRound
	case expected.PriorRoundArtifactIDs.IsSet():
		reason = reasonNoArtifact
	case expected.ExpectedParallelDisabled.IsSet() && expected.ExpectedParallelDisabled.Value:
		reason = reasonParallelRequired
	default:
		return nil
	}
	return &MockRefusalError{
		Reason:  MockReasonExpectationFailed,
		Message: "Fixture input expectation failed at " + where + ": " + reason + ".",
	}
}

func substringMismatch(label, text string, includes, excludes []string) string {
	for _, needle := range includes {
		if !strings.Contains(text, needle) {
			return label + " does not include \"" + needle + "\""
		}
	}
	for _, needle := range excludes {
		if strings.Contains(text, needle) {
			return label + " includes the excluded \"" + needle + "\""
		}
	}
	return ""
}
