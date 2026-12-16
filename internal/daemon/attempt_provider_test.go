package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

type testCompletionBroker func(context.Context, AdmittedCompletion) (attempt.ProviderCompletion, error)

func (b testCompletionBroker) Complete(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	return b(ctx, call)
}

func (testCompletionBroker) CompleteRound(
	context.Context, AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderProfileUnsupported)
}

func TestAttemptCompletionScope(t *testing.T) {
	prompt := "admitted prompt"
	called := make(chan AdmittedCompletion, 1)
	release := make(chan struct{})
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	broker := testCompletionBroker(func(ctx context.Context, call AdmittedCompletion) (
		attempt.ProviderCompletion, error,
	) {
		called <- call
		select {
		case <-release:
			return attempt.ProviderCompletion{
				Model: "fixture", Content: "reply", FinishReason: leaf.ProviderFinishStop,
			}, nil
		case <-ctx.Done():
			return attempt.ProviderCompletion{}, ctx.Err()
		}
	})
	h := &attemptHandler{
		coordinator: &AttemptCoordinator{startup: Startup{Provider: broker}},
		run: &attemptRun{
			req: AttemptRunRequest{Task: AttemptTaskProbe, Prompt: &prompt}, attemptID: "a", traceID: "t",
		},
	}
	assertScope := func(ctx context.Context, value string, want leaf.ProviderReason) {
		t.Helper()
		_, err := h.Complete(ctx, value, nil)
		refusal, ok := errors.AsType[*attempt.ProviderError](err)
		if !ok || refusal.Reason() != want {
			t.Fatalf("got %v, want %s", err, want)
		}
	}
	assertScope(ctx, prompt, leaf.ProviderScopeDenied)
	h.run.req.Task = AttemptTaskComplete
	assertScope(ctx, "substituted", leaf.ProviderScopeDenied)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	assertScope(canceled, prompt, leaf.ProviderCancelled)

	done := make(chan error, 1)
	go func() {
		_, err := h.Complete(ctx, prompt, nil)
		done <- err
	}()
	var call AdmittedCompletion
	select {
	case call = <-called:
	case <-ctx.Done():
		t.Fatal("admitted call did not reach provider")
	}
	assertScope(ctx, prompt, leaf.ProviderScopeDenied)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	assertScope(ctx, prompt, leaf.ProviderScopeDenied)
	want := AdmittedCompletion{
		AttemptID: "a", TraceID: "t", Mode: attempt.WorkerModeSandboxed, Prompt: prompt,
		Task: AttemptTaskComplete, Classification: leaf.DataClassificationInternal,
	}
	if call != want {
		t.Fatalf("unexpected trusted call: %+v", call)
	}
}

// TestMockReplayUsesAdmittedCallSite checks the worker echo against the admitted call site.
// A changed echo is denied before the provider, which does the fixture lookup, is called.
func TestMockReplayUsesAdmittedCallSite(t *testing.T) {
	prompt := "admitted prompt"
	admitted := attempt.CallSite{ScenarioID: "smoke", StepID: "plan", CallIndex: 1}
	calls := make(chan AdmittedCompletion, 1)
	reply := attempt.ProviderCompletion{Model: "fixture", Content: "reply", FinishReason: leaf.ProviderFinishStop}
	complete := func(_ context.Context, call AdmittedCompletion) (attempt.ProviderCompletion, error) {
		calls <- call
		return reply, nil
	}
	broker := testCompletionBroker(complete)
	newHandler := func(site *attempt.CallSite) *attemptHandler {
		return &attemptHandler{
			coordinator: &AttemptCoordinator{startup: Startup{Provider: broker}},
			run: &attemptRun{
				req:       AttemptRunRequest{Task: AttemptTaskComplete, Prompt: &prompt, CallSite: site},
				attemptID: "a", traceID: "t",
			},
		}
	}
	changed := admitted
	changed.CallIndex = 2
	for name, tc := range map[string]struct{ admitted, echo *attempt.CallSite }{
		"changed index":     {admitted: &admitted, echo: &changed},
		"missing echo":      {admitted: &admitted},
		"echo not admitted": {echo: &admitted},
	} {
		_, err := newHandler(tc.admitted).Complete(t.Context(), prompt, tc.echo)
		refusal, ok := errors.AsType[*attempt.ProviderError](err)
		if !ok || refusal.Reason() != leaf.ProviderScopeDenied {
			t.Fatalf("%s: got %v, want scope_denied", name, err)
		}
		if len(calls) != 0 {
			t.Fatalf("%s: the provider was called before the call site check", name)
		}
	}
	echo := admitted
	if _, err := newHandler(&admitted).Complete(t.Context(), prompt, &echo); err != nil {
		t.Fatal(err)
	}
	if call := <-calls; call.CallSite == nil || *call.CallSite != admitted || call.CallSite == &echo {
		t.Fatalf("admitted call site = %+v, want the admitted record", call.CallSite)
	}
}
