package l0

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	mockFixturePathPrefix = "fixtures/"
	mockFixturePathSuffix = ".json"
	invalidJSONMarker     = ": invalid JSON ("
	minimalFixtureBody    = `"promptHash":"0011223344556677","promptPreview":"p","response":"r","model":"m",` +
		`"tokens":{"input":1,"output":2},"recordedAt":"2026-12-01T00:00:00.000Z"`
)

type mockOutcomeReference struct {
	ErrorName string `json:"error_name"`
	Error     string `json:"error"`
}

type mockFixtureReference struct {
	Hashes []struct {
		Prompt string `json:"prompt"`
		Hash   string `json:"hash"`
	} `json:"hashes"`
	Contract []struct {
		ID        string `json:"id"`
		Raw       string `json:"raw"`
		Valid     bool   `json:"valid"`
		Error     string `json:"error"`
		JSONError bool   `json:"json_error"`
	} `json:"contract"`
	Assertions struct {
		Where     string          `json:"where"`
		JudgeSite json.RawMessage `json:"judge_site"`
		CallSites []struct {
			Raw         string `json:"raw"`
			Key         string `json:"key"`
			Description string `json:"description"`
		} `json:"call_sites"`
		Unique []struct {
			ID      string                `json:"id"`
			Sites   []json.RawMessage     `json:"sites"`
			Outcome *mockOutcomeReference `json:"outcome"`
		} `json:"unique"`
		Expectations []struct {
			ID            string                `json:"id"`
			ExpectedInput json.RawMessage       `json:"expectedInput"`
			Prompt        string                `json:"prompt"`
			Outcome       *mockOutcomeReference `json:"outcome"`
		} `json:"expectations"`
		Judge []struct {
			ID       string                `json:"id"`
			Response string                `json:"response"`
			Criteria []string              `json:"criteria"`
			Outcome  *mockOutcomeReference `json:"outcome"`
		} `json:"judge"`
	} `json:"assertions"`
}

func loadMockFixtureReference(t *testing.T) mockFixtureReference {
	t.Helper()
	var fixture mockFixtureReference
	loadMockProviderReference(t, mockFixture, &fixture)
	if len(fixture.Hashes) == 0 || len(fixture.Contract) == 0 || len(fixture.Assertions.CallSites) == 0 ||
		len(fixture.Assertions.Unique) == 0 || len(fixture.Assertions.Expectations) == 0 ||
		len(fixture.Assertions.Judge) == 0 {
		t.Fatal("mock reference lacks hash, contract or assertion cases")
	}
	return fixture
}

// decodeMinimalFixture decodes the minimal valid fixture with extra members appended.
func decodeMinimalFixture(t *testing.T, extra string) MockFixture {
	t.Helper()
	fixture, err := DecodeMockFixture([]byte("{"+minimalFixtureBody+extra+"}"), "fixtures/case.json")
	if err != nil {
		t.Fatalf("decode %s: %v", extra, err)
	}
	return fixture
}

// checkMockRefusal compares a nil error or a refusal with the recorded outcome.
func checkMockRefusal(err error, want *mockOutcomeReference, reason MockReason) error {
	if want == nil {
		return err
	}
	refusal, ok := errors.AsType[*MockRefusalError](err)
	if !ok || refusal.Reason != reason || refusal.Message != want.Error {
		return errors.New("got " + errText(err) + ", want " + string(reason) + ": " + want.Error)
	}
	return nil
}

func errText(err error) string {
	if refusal, ok := errors.AsType[*MockRefusalError](err); ok {
		return string(refusal.Reason) + ": " + refusal.Message
	}
	if err == nil {
		return "no error"
	}
	return err.Error()
}

func TestHashMockPromptMatchesReference(t *testing.T) {
	for _, test := range loadMockFixtureReference(t).Hashes {
		if got := HashMockPrompt(test.Prompt); got != test.Hash {
			t.Errorf("HashMockPrompt(%.20q) = %s, want %s", test.Prompt, got, test.Hash)
		}
	}
}

func TestDecodeMockFixtureMatchesReference(t *testing.T) {
	for _, test := range loadMockFixtureReference(t).Contract {
		t.Run(test.ID, func(t *testing.T) {
			name := mockFixturePathPrefix + test.ID + mockFixturePathSuffix
			fixture, err := DecodeMockFixture([]byte(test.Raw), name)
			switch {
			case test.Valid:
				checkDecodedStrings(t, fixture, err, test.Raw)
			case test.JSONError:
				checkInvalidJSON(t, err, test.Error)
			default:
				want := &mockOutcomeReference{Error: test.Error}
				if checkErr := checkMockRefusal(err, want, MockReasonFixtureInvalid); checkErr != nil {
					t.Fatal(checkErr)
				}
			}
		})
	}
}

// checkInvalidJSON compares the message around the parser detail, which is an authored divergence.
func checkInvalidJSON(t *testing.T, err error, want string) {
	t.Helper()
	prefix, _, _ := strings.Cut(want, invalidJSONMarker)
	refusal, ok := errors.AsType[*MockRefusalError](err)
	if !ok || refusal.Reason != MockReasonFixtureInvalid ||
		!strings.HasPrefix(refusal.Message, prefix+invalidJSONMarker) || !strings.HasSuffix(refusal.Message, ").") {
		t.Fatalf("got %s, want the invalid JSON message of %s", errText(err), want)
	}
}

func checkDecodedStrings(t *testing.T, fixture MockFixture, err error, raw string) {
	t.Helper()
	if err != nil {
		t.Fatalf("decode: %s", errText(err))
	}
	var want struct {
		PromptHash    string `json:"promptHash"`
		PromptPreview string `json:"promptPreview"`
		Response      string `json:"response"`
		Model         string `json:"model"`
		RecordedAt    string `json:"recordedAt"`
	}
	if err := json.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatal(err)
	}
	if fixture.PromptHash != want.PromptHash || fixture.PromptPreview != want.PromptPreview ||
		fixture.Response != want.Response || fixture.Model != want.Model || fixture.RecordedAt != want.RecordedAt {
		t.Fatalf("decoded %+v from %s", fixture, raw)
	}
}

func TestDecodeMockFixtureKeepsOptionalValues(t *testing.T) {
	full := decodeMinimalFixture(t, `,"callSite":{"scenarioId":"smoke","stepId":"plan","flowStepId":"draft",`+
		`"callIndex":0.5},"cost_usd":0.5,"error":1,"error":"later","toolCalls":[{"id":"c","name":"n","input":[]}],`+
		`"capture":5,"expectedInput":{"promptIncludes":["a"],"priorRoundCalls":[],"expectedParallelDisabled":false}`)
	wantSite := CallSite{ScenarioID: "smoke", StepID: "plan", FlowStepID: schemas.Set("draft"), CallIndex: 0.5}
	if full.CallSite == nil || *full.CallSite != wantSite || full.CostUSD == nil || *full.CostUSD != 0.5 ||
		full.Error != "later" || string(full.Capture) != "5" {
		t.Fatalf("full fixture = %+v", full)
	}
	if len(full.ToolCalls) != 1 || full.ToolCalls[0].ID != "c" || string(full.ToolCalls[0].Input) != "[]" {
		t.Fatalf("tool calls = %+v", full.ToolCalls)
	}
	checkKeptExpectation(t, full.ExpectedInput)
	overflow := decodeMinimalFixture(t, `,"tokens":{"input":1e400,"output":-2.5}`)
	if !math.IsInf(overflow.Tokens.Input, 1) || overflow.Tokens.Output != -2.5 || overflow.CallSite != nil ||
		overflow.CostUSD != nil || overflow.ExpectedInput != nil {
		t.Fatalf("overflow fixture = %+v", overflow)
	}
}

// checkKeptExpectation checks that an empty round list stays present and an absent artifact list stays absent.
func checkKeptExpectation(t *testing.T, expected *MockInputExpectation) {
	t.Helper()
	if expected == nil || !slices.Equal(expected.PromptIncludes, []string{"a"}) ||
		!expected.PriorRoundCalls.IsSet() || len(expected.PriorRoundCalls.Value) != 0 ||
		expected.PriorRoundArtifactIDs.IsSet() || expected.ExpectedParallelDisabled != schemas.Set(false) {
		t.Fatalf("expected input = %+v", expected)
	}
}

func TestMockFixtureAssertionsMatchReference(t *testing.T) {
	assertions := loadMockFixtureReference(t).Assertions
	for _, test := range assertions.CallSites {
		site := decodeMinimalFixture(t, `,"callSite":`+test.Raw).CallSite
		if site == nil || CallSiteKey(*site) != test.Key || DescribeCallSite(*site) != test.Description {
			t.Errorf("call site %s = %v, want %s and %s", test.Raw, site, test.Key, test.Description)
		}
	}
	for _, test := range assertions.Unique {
		err := AssertUniqueCallSites(fixturesAt(t, test.Sites))
		if checkErr := checkMockRefusal(err, test.Outcome, MockReasonFixtureInvalid); checkErr != nil {
			t.Errorf("unique %s: %v", test.ID, checkErr)
		}
	}
	for _, test := range assertions.Expectations {
		fixture := decodeMinimalFixture(t, `,"expectedInput":`+string(test.ExpectedInput))
		err := AssertExpectedInput(fixture, test.Prompt, assertions.Where)
		if checkErr := checkMockRefusal(err, test.Outcome, MockReasonExpectationFailed); checkErr != nil {
			t.Errorf("expectation %s: %v", test.ID, checkErr)
		}
	}
	site := decodeMinimalFixture(t, `,"callSite":`+string(assertions.JudgeSite)).CallSite
	for _, test := range assertions.Judge {
		if err := checkJudgeCase(t, test.Response, test.Criteria, *site, test.Outcome); err != nil {
			t.Errorf("judge %s: %v", test.ID, err)
		}
	}
}

// fixturesAt decodes one fixture per recorded site. A null site gives a fixture without a call site.
func fixturesAt(t *testing.T, sites []json.RawMessage) []MockFixture {
	t.Helper()
	fixtures := make([]MockFixture, 0, len(sites))
	for _, site := range sites {
		extra := ""
		if string(site) != "null" {
			extra = `,"callSite":` + string(site)
		}
		fixtures = append(fixtures, decodeMinimalFixture(t, extra))
	}
	return fixtures
}

func checkJudgeCase(
	t *testing.T, response string, criteria []string, site CallSite, want *mockOutcomeReference,
) error {
	t.Helper()
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	fixture := decodeMinimalFixture(t, `,"response":`+string(encoded))
	if err := AssertResponseContract(fixture, nil, site); err != nil {
		return err
	}
	return checkMockRefusal(
		AssertResponseContract(fixture, &ResponseContract{Criteria: criteria}, site), want, MockReasonContractFailed,
	)
}

func TestJSNumberTextMatchesJavaScript(t *testing.T) {
	for value, want := range map[float64]string{
		1e-7: "1e-7", -1e-7: "-1e-7", 1e-6: "0.000001", 1.5e-7: "1.5e-7", 9.999999999999999e20: "999999999999999900000",
		1e21: "1e+21", 123456789012345680000: "123456789012345680000", 5e-324: "5e-324", 0.1: "0.1",
		math.Copysign(0, -1): "0", math.MaxFloat64: "1.7976931348623157e+308", 2.5: "2.5",
		math.Inf(1): "Infinity", math.Inf(-1): "-Infinity",
	} {
		if got := jsNumberText(value); got != want {
			t.Errorf("jsNumberText(%v) = %s, want %s", value, got, want)
		}
	}
}
