package daemon

import (
	"context"
	"errors"
	"testing"
)

// Both channels are ready here, so repeated runs take each branch of the select.
func TestWaitLifecycleIgnoresTheCancellationOfASignal(t *testing.T) {
	const runs = 200
	for range runs {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		watchErr := make(chan error, 1)
		watchErr <- &detectionAppendError{cause: context.Canceled}
		reason, err := waitLifecycle(ctx, nil, nil, watchErr)
		if reason != StopReasonSignal || err != nil {
			t.Fatalf("reason=%q err=%v, want signal", reason, err)
		}
	}
}

func TestWaitLifecycleKeepsAFailureThatNoSignalCaused(t *testing.T) {
	watchErr := make(chan error, 1)
	watchErr <- &detectionAppendError{cause: errors.New("write refused")}
	reason, err := waitLifecycle(t.Context(), nil, nil, watchErr)
	if reason != StopReasonJournalFailed || err == nil {
		t.Fatalf("reason=%q err=%v, want journal_failed", reason, err)
	}
}
