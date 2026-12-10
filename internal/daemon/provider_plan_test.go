package daemon_test

import (
	"context"
	"encoding/json"
	"slices"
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

// allowedClassifications returns the ordinals of the allowed egress rows and checks that each row has class want.
func allowedClassifications(t *testing.T, journal *providerTestJournal, want leaf.DataClassification) []int {
	t.Helper()
	journal.mu.Lock()
	records := slices.Clone(journal.records)
	journal.mu.Unlock()
	var ordinals []int
	for _, rec := range records {
		if rec.ActionType != daemon.EventEgressAllowed {
			continue
		}
		var payload struct {
			Ordinal        int                     `json:"ordinal"`
			Classification leaf.DataClassification `json:"classification"`
		}
		if err := json.Unmarshal([]byte(rec.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Classification != want {
			t.Errorf("ordinal %d allowed row class = %q, want %q", payload.Ordinal, payload.Classification, want)
		}
		ordinals = append(ordinals, payload.Ordinal)
	}
	return ordinals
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

// TestClassificationSurvivesTransportRetry sends a restricted plan prompt twice after a retryable dial failure.
// Both permits and both allowed rows keep the admitted class.
func TestClassificationSurvivesTransportRetry(t *testing.T) {
	journal := &providerTestJournal{}
	sender := &fakeProviderSender{
		onSend: func(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
			if permit.Ordinal() == 1 {
				return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
					Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
				}
			}
			return planCompletion("reply")(ctx, permit)
		},
	}
	cfg := validProviderConfig(journal, sender, &logBuffer{})
	cfg.Config.Security.Egress.Destinations[0].MaxClassification = leaf.DataClassificationRestricted
	cfg.Wait = (&recordedWait{}).wait
	cfg.Jitter = func() float64 { return 0 }
	provider, err := daemon.NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	completion, err := provider.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-plan", TraceID: "trace-plan", Mode: "sandboxed", Prompt: "plan",
		Task: daemon.AttemptTaskPlan, Classification: leaf.DataClassificationRestricted,
	})
	if err != nil || completion.Content != "reply" || sender.count() != 2 {
		t.Fatalf("completion = %q, %v after %d sends, want 2", completion.Content, err, sender.count())
	}
	sender.mu.Lock()
	for _, permit := range sender.permits {
		if permit.Classification() != leaf.DataClassificationRestricted {
			t.Errorf("ordinal %d permit class = %q", permit.Ordinal(), permit.Classification())
		}
	}
	sender.mu.Unlock()
	ordinals := allowedClassifications(t, journal, leaf.DataClassificationRestricted)
	if !slices.Equal(ordinals, []int{1, 2}) {
		t.Fatalf("allowed ordinals = %v, want [1 2]", ordinals)
	}
}
