package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func TestMockScriptedFailingSlowMatchReference(t *testing.T) {
	fixture := loadMockReference(t)
	for _, test := range fixture.Constructed {
		t.Run(test.ID, func(t *testing.T) {
			settings := MockSettings{Strategy: leaf.MockStrategy(test.Strategy), ErrorMessage: DefaultMockErrorMessage}
			if test.ErrorMessage != nil {
				settings.ErrorMessage = *test.ErrorMessage
			}
			responses := DefaultMockResponses()
			if test.Responses != nil {
				responses = test.Responses
			}
			reason := ""
			if test.Go != nil {
				reason = test.Go.Reason
			}
			replayMockCalls(t, settings, responses, test.Calls, reason)
		})
	}
	for _, test := range fixture.Strategies {
		if test.Strategy == string(leaf.MockStrategyRecorded) || test.Strategy == string(leaf.MockStrategyPattern) {
			continue
		}
		t.Run("factory-"+test.Strategy, func(t *testing.T) {
			settings := MockSettings{Strategy: leaf.MockStrategy(test.Strategy), ErrorMessage: DefaultMockErrorMessage}
			replayMockCalls(t, settings, DefaultMockResponses(), test.Calls, "")
		})
	}
}

func replayMockCalls(
	t *testing.T, settings MockSettings, responses []string, calls []mockCallReference, reason string,
) {
	t.Helper()
	provider, err := NewMockProvider(settings, nil, responses)
	if err != nil {
		t.Fatal(err)
	}
	for index, want := range calls {
		reply, err := provider.Reply(MockRequest{Prompt: "Hello there."})
		if checkErr := checkMockCall(reply, err, want, reason); checkErr != nil {
			t.Fatalf("call %d: %v", index, checkErr)
		}
		if settings.Strategy == leaf.MockStrategySlow && err == nil && reply.Wait != settings.Delay {
			t.Fatalf("slow wait = %v, want %v", reply.Wait, settings.Delay)
		}
	}
}

type mockReplayCall struct {
	Prompt   string          `json:"prompt"`
	CallSite json.RawMessage `json:"callSite"`
	Contract []string        `json:"contract"`
	mockCallReference
}

type mockReplayScenario struct {
	ID       string `json:"id"`
	Strict   bool   `json:"strict"`
	Patterns bool   `json:"patterns"`
	Fixtures []struct {
		Name   string          `json:"name"`
		Record json.RawMessage `json:"record"`
	} `json:"fixtures"`
	Calls []mockReplayCall `json:"calls"`
	Drift []struct {
		CallSite     json.RawMessage `json:"callSite"`
		ExpectedHash string          `json:"expectedHash"`
		ActualHash   string          `json:"actualHash"`
	} `json:"drift"`
	Summary *struct {
		TotalCallSiteLookups int      `json:"totalCallSiteLookups"`
		DriftedCalls         int      `json:"driftedCalls"`
		DriftRate            float64  `json:"driftRate"`
		OverThreshold        bool     `json:"overThreshold"`
		Fixtures             []string `json:"fixtures"`
	} `json:"summary"`
	Construct *mockOutcomeReference `json:"construct"`
}

// recordedReplayReasons maps the start of each kept replay error to its Go refusal reason.
func recordedReplayReasons() map[string]MockReason {
	return map[string]MockReason{
		"No recording for ":                 MockReasonNoRecording,
		"Recorded provider failure at ":     MockReasonRecordedFailure,
		"Fixture input expectation failed ": MockReasonExpectationFailed,
		"Recording at call site ":           MockReasonContractFailed,
	}
}

func loadMockReplays(t *testing.T) []mockReplayScenario {
	t.Helper()
	var fixture struct {
		Replays []mockReplayScenario `json:"replays"`
	}
	loadMockProviderReference(t, mockFixture, &fixture)
	if len(fixture.Replays) == 0 {
		t.Fatal("mock reference lacks replay scenarios")
	}
	return fixture.Replays
}

// newReplayProvider builds the recorded mock of one scenario. Go always installs the default patterns.
// So a scenario without patterns and without strict mode has no Go counterpart.
func newReplayProvider(t *testing.T, scenario mockReplayScenario) (*MockProvider, error) {
	t.Helper()
	if !scenario.Patterns && !scenario.Strict {
		t.Skip("Go always installs the default patterns, so a lenient miss falls back to them")
	}
	fixtures := make([]MockFixture, 0, len(scenario.Fixtures))
	for _, entry := range scenario.Fixtures {
		fixture, err := DecodeMockFixture(entry.Record, entry.Name)
		if err != nil {
			t.Fatalf("decode %s: %s", entry.Name, errText(err))
		}
		fixtures = append(fixtures, fixture)
	}
	return NewMockProvider(MockSettings{Strategy: leaf.MockStrategyRecorded, Strict: scenario.Strict}, fixtures, nil)
}

// replayRequest builds the request of one recorded call.
func replayRequest(t *testing.T, call mockReplayCall) MockRequest {
	t.Helper()
	req := MockRequest{Prompt: call.Prompt}
	if len(call.CallSite) > 0 {
		req.CallSite = decodeMinimalFixture(t, `,"callSite":`+string(call.CallSite)).CallSite
	}
	if call.Contract != nil {
		req.Contract = &ResponseContract{Criteria: call.Contract}
	}
	return req
}

// checkReplayCall compares one reply or refusal with the recorded call and returns the drift it reported.
func checkReplayCall(reply MockReply, err error, want mockReplayCall) (*MockDrift, error) {
	if want.Result == nil {
		// The frozen JS reference sliced a supplementary-plane rune mid-surrogate (\ud83d).
		// Go truncates on Unicode rune boundaries and preserves the full rune cleanly.
		expectedMsg := want.Error
		if preview := truncateRunes(want.Prompt, strictPreviewRunes); len(preview) >= strictPreviewRunes {
			expectedMsg = strings.Replace(expectedMsg, "\uFFFD...", preview[strictPreviewRunes-1:]+"...", 1)
		}
		refusal, ok := errors.AsType[*MockRefusalError](err)
		if !ok || refusal.Message != expectedMsg || refusal.Reason != replayReasonOf(expectedMsg) {
			return nil, fmt.Errorf("got %+v, %s; want %s", reply, errText(err), expectedMsg)
		}
		return refusal.Drift, nil
	}
	if checkErr := checkMockCall(reply, err, want.mockCallReference, ""); checkErr != nil {
		return nil, checkErr
	}
	if wantCost := want.Result.CostUSD; (wantCost == nil) == reply.CostUSD.IsSet() ||
		(wantCost != nil && *wantCost != reply.CostUSD.Value) {
		return nil, fmt.Errorf("cost = %+v, want %v", reply.CostUSD, wantCost)
	}
	return reply.Drift, nil
}

func replayReasonOf(message string) MockReason {
	for prefix, reason := range recordedReplayReasons() {
		if strings.HasPrefix(message, prefix) {
			return reason
		}
	}
	return ""
}

// replayScenario runs every recorded call and returns the provider and the drift of each call in order.
func replayScenario(t *testing.T, scenario mockReplayScenario) (*MockProvider, []MockDrift) {
	t.Helper()
	provider, err := newReplayProvider(t, scenario)
	if scenario.Construct != nil {
		if checkErr := checkMockRefusal(err, scenario.Construct, MockReasonFixtureInvalid); checkErr != nil {
			t.Fatal(checkErr)
		}
		return nil, nil
	}
	if err != nil {
		t.Fatal(errText(err))
	}
	var drifts []MockDrift
	for index, call := range scenario.Calls {
		reply, replyErr := provider.Reply(replayRequest(t, call))
		drift, checkErr := checkReplayCall(reply, replyErr, call)
		if checkErr != nil {
			t.Fatalf("call %d (%.40q): %v", index, call.Prompt, checkErr)
		}
		if drift != nil {
			drifts = append(drifts, *drift)
		}
	}
	return provider, drifts
}

func TestMockRecordedReplayMatchesReference(t *testing.T) {
	for _, scenario := range loadMockReplays(t) {
		t.Run(scenario.ID, func(t *testing.T) {
			_, drifts := replayScenario(t, scenario)
			if len(drifts) != len(scenario.Drift) {
				t.Fatalf("drift = %+v, want %d reports", drifts, len(scenario.Drift))
			}
			for index, want := range scenario.Drift {
				site := decodeMinimalFixture(t, `,"callSite":`+string(want.CallSite)).CallSite
				if got := drifts[index]; got.CallSite != *site || got.ExpectedHash != want.ExpectedHash ||
					got.ActualHash != want.ActualHash {
					t.Errorf("drift %d = %+v, want %s", index, got, want.ExpectedHash+" to "+want.ActualHash)
				}
			}
		})
	}
}

func TestMockDriftSummaryMatchesReference(t *testing.T) {
	for _, scenario := range loadMockReplays(t) {
		t.Run(scenario.ID, func(t *testing.T) {
			provider, _ := replayScenario(t, scenario)
			if provider == nil {
				return
			}
			want := scenario.Summary
			got := provider.DriftSummary()
			if got.TotalCallSiteLookups != want.TotalCallSiteLookups || got.DriftedCalls != want.DriftedCalls ||
				got.DriftRate != want.DriftRate || got.OverThreshold != want.OverThreshold ||
				!slices.Equal(got.Fixtures, want.Fixtures) {
				t.Fatalf("summary = %+v, want %+v", got, *want)
			}
		})
	}
}
