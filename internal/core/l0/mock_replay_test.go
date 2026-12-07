package l0

import (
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
	provider, err := NewMockProvider(settings, responses)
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
