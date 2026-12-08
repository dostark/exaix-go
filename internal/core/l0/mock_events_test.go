package l0

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestMockEventPayloadsMatchReference(t *testing.T) {
	fixture := loadMockReference(t)
	rows := fixture.Traced["pattern"]
	if len(rows) != len([]string{CompatibleCallStarted, CompatibleCallCompleted, CompatibleUsageRecorded}) {
		t.Fatalf("traced pattern rows = %d", len(rows))
	}
	var started CompatibleCallStartedPayload
	if err := json.Unmarshal(rows[0].Payload, &started); err != nil {
		t.Fatal(err)
	}
	const prompt = "Implement the login page with tests."
	provider, err := NewMockProvider(MockSettings{Strategy: leaf.MockStrategyPattern}, nil, DefaultMockResponses())
	if err != nil {
		t.Fatal(err)
	}
	reply, err := provider.Reply(MockRequest{Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	providerID := rows[0].Target
	built := []any{
		BuildMockCallStarted(providerID, prompt, started.TraceID),
		BuildMockCallCompleted(providerID, reply, started.TraceID, 0),
		BuildMockUsage(providerID, reply),
	}
	for index, row := range rows {
		if row.Target != providerID || row.Action != []string{
			CompatibleCallStarted, CompatibleCallCompleted, CompatibleUsageRecorded,
		}[index] {
			t.Fatalf("row %d = %s %s", index, row.Action, row.Target)
		}
		assertSameJSON(t, built[index], row.Payload)
	}
}

func assertSameJSON(t *testing.T, value any, want json.RawMessage) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var got, expected any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("payload = %s, want %s", encoded, want)
	}
}

// TestMockRecordedCostRowsMatchReference checks the three recorded cost cases: a cost, a zero cost and no cost.
func TestMockRecordedCostRowsMatchReference(t *testing.T) {
	const prompt = "Traced prompt"
	fixture := loadMockReference(t)
	for name, cost := range map[string]*float64{
		"recorded_cost": new(0.0123), "recorded_zero_cost": new(0.0), "recorded_no_cost": nil,
	} {
		t.Run(name, func(t *testing.T) {
			rows := fixture.Traced[name]
			reply := replyRecordedCost(t, prompt, cost)
			var started CompatibleCallStartedPayload
			if err := json.Unmarshal(rows[0].Payload, &started); err != nil {
				t.Fatal(err)
			}
			providerID := rows[0].Target
			built := []any{
				BuildMockCallStarted(providerID, prompt, started.TraceID),
				BuildMockCallCompleted(providerID, reply, started.TraceID, 0),
				BuildMockUsage(providerID, reply),
			}
			if len(rows) != len(built) {
				t.Fatalf("traced rows = %d", len(rows))
			}
			for index, row := range rows {
				assertSameJSON(t, built[index], row.Payload)
			}
		})
	}
}

func replyRecordedCost(t *testing.T, prompt string, cost *float64) MockReply {
	t.Helper()
	recording := MockFixture{PromptHash: HashMockPrompt(prompt), Response: "costed", CostUSD: cost}
	provider, err := NewMockProvider(MockSettings{Strategy: leaf.MockStrategyRecorded}, []MockFixture{recording}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := provider.Reply(MockRequest{Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestMockDriftAndFailureRows(t *testing.T) {
	flow := "draft"
	drift := MockDrift{
		CallSite:     CallSite{ScenarioID: "smoke", StepID: "plan", FlowStepID: schemas.Set(flow), CallIndex: 2},
		ExpectedHash: "0011223344556677", ActualHash: "8899aabbccddeeff",
	}
	assertSameJSON(t, BuildMockFixtureDrift("attempt-1", drift), json.RawMessage(
		`{"attempt_id":"attempt-1","call_site":"smoke/plan/draft#2",`+
			`"expected_hash":"0011223344556677","actual_hash":"8899aabbccddeeff"}`,
	))
	failed := BuildMockCallFailed("mock-recorded-mock-model", string(MockReasonNoRecording),
		leaf.ProviderErrorReason, "trace-1", 1500*time.Microsecond)
	assertSameJSON(t, failed, json.RawMessage(
		`{"duration_ms":2,"error":"mock_no_recording","error_type":"MockLLMError",`+
			`"providerReasonCode":"provider_error","model":"mock-recorded-mock-model","trace_id":"trace-1"}`,
	))
}
