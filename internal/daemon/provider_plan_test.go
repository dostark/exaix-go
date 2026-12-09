package daemon_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

func planCompletion(reply string) func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
	return func(context.Context, broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
		return daemon.ProviderHTTPResult{
			StatusCode: providerTestStatusOK,
			Result: l0.CompatibleChatResult{
				Model: "compat-fixture-v1", Content: reply, FinishReason: leaf.ProviderFinishStop,
			},
		}, nil
	}
}

func TestPlanTaskUsesCompatibleProviderLimits(t *testing.T) {
	journal := &providerTestJournal{}
	prompt := strings.Repeat("p", 2000)
	reply := strings.Repeat("r", 3000)
	sender := &fakeProviderSender{onSend: planCompletion(reply)}
	provider, err := daemon.NewProviderBroker(validProviderConfig(journal, sender, &logBuffer{}))
	if err != nil {
		t.Fatal(err)
	}
	completion, err := provider.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-plan", TraceID: "trace-plan", Mode: "sandboxed", Prompt: prompt,
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
	})
	if err != nil || completion.Content != reply {
		t.Fatalf("plan completion = %q, %v", completion.Content, err)
	}
	if sender.count() != 1 {
		t.Fatalf("sends = %d, want 1", sender.count())
	}
	oversized := strings.Repeat("p", leaf.MaxPlanningPromptBytes+1)
	_, err = provider.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-plan", TraceID: "trace-plan", Mode: "sandboxed", Prompt: oversized,
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationInternal,
	})
	assertProviderReason(t, err, leaf.ProviderScopeDenied)
	_, err = provider.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-complete", TraceID: "trace-complete", Mode: "sandboxed", Prompt: prompt,
		Task: daemon.AttemptTaskComplete, Classification: leaf.DataClassificationInternal,
	})
	assertProviderReason(t, err, leaf.ProviderScopeDenied)
	if sender.count() != 1 {
		t.Fatalf("a refused prompt reached the transport")
	}
}

func TestRestrictedPromptIsDeniedAtInternalDestination(t *testing.T) {
	assertRestrictedPromptDenied(t)
}

func TestPlannerClassificationCannotBeLowered(t *testing.T) {
	assertRestrictedPromptDenied(t)
}

func assertRestrictedPromptDenied(t *testing.T) {
	t.Helper()
	journal := &providerTestJournal{}
	sender := &fakeProviderSender{onSend: planCompletion("reply")}
	provider, err := daemon.NewProviderBroker(validProviderConfig(journal, sender, &logBuffer{}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-plan", TraceID: "trace-plan", Mode: "sandboxed", Prompt: "plan",
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationRestricted,
	})
	assertProviderReason(t, err, leaf.ProviderClassificationDenied)
	if sender.count() != 0 {
		t.Fatalf("a restricted prompt reached the transport")
	}
	found := false
	for _, input := range journal.inputs {
		if input.ActionType != daemon.EventEgressDenied {
			continue
		}
		var payload struct {
			Classification leaf.DataClassification `json:"classification"`
		}
		if err := json.Unmarshal(input.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Classification != leaf.DataClassificationRestricted {
			t.Fatalf("denial classification = %q", payload.Classification)
		}
		found = true
	}
	if !found {
		t.Fatal("the denial row is missing")
	}
}

func TestClassificationSurvivesTransportRetry(t *testing.T) {
	journal := &providerTestJournal{}
	sender := &fakeProviderSender{onSend: planCompletion("reply")}
	provider, err := daemon.NewProviderBroker(validProviderConfig(journal, sender, &logBuffer{}))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err = provider.Complete(t.Context(), daemon.AdmittedCompletion{
			AttemptID: "attempt-plan", TraceID: "trace-plan", Mode: "sandboxed", Prompt: "plan",
			Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationRestricted,
		})
		assertProviderReason(t, err, leaf.ProviderClassificationDenied)
	}
	if sender.count() != 0 {
		t.Fatal("a restricted prompt reached the transport")
	}
	denials := 0
	for _, input := range journal.inputs {
		if input.ActionType != daemon.EventEgressDenied {
			continue
		}
		var payload struct {
			Classification leaf.DataClassification `json:"classification"`
		}
		if err := json.Unmarshal(input.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Classification != leaf.DataClassificationRestricted {
			t.Fatalf("denial classification = %q", payload.Classification)
		}
		denials++
	}
	if denials != 2 {
		t.Fatalf("denial rows = %d, want 2", denials)
	}
}
