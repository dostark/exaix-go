package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/leaf"
)

type testCompletionBroker func(context.Context, AdmittedCompletion) (attempt.ProviderCompletion, error)

func (b testCompletionBroker) Complete(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	return b(ctx, call)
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
		_, err := h.Complete(ctx, value)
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
		_, err := h.Complete(ctx, prompt)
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
	if call != (AdmittedCompletion{AttemptID: "a", TraceID: "t", Mode: attempt.WorkerModeSandboxed, Prompt: prompt}) {
		t.Fatalf("unexpected trusted call: %+v", call)
	}
}
