package l0

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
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
